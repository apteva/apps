package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// appDataProviderPlatform plays a provider app (e.g. Database) bound to
// Backup's app_data_provider role, speaking the app_backup_* contract.
type appDataProviderPlatform struct {
	tk.BasePlatformClient
	bound      bool
	archiveURL string
	uploadURL  string
	calls      []string
}

func (p *appDataProviderPlatform) WhoAmI() (*sdk.InstallIdentity, error) {
	bindings := map[string]any{}
	if p.bound {
		bindings[appDataProviderRole] = map[string]any{"ids": []any{float64(31)}, "default": float64(31)}
	}
	return &sdk.InstallIdentity{InstallID: 12, Bindings: bindings}, nil
}
func (p *appDataProviderPlatform) CallAppResultContext(ctx context.Context, app, tool string, input map[string]any, out any) error {
	return p.CallAppResult(app, tool, input, out)
}
func (p *appDataProviderPlatform) CallAppContext(context.Context, string, string, map[string]any) (json.RawMessage, error) {
	return nil, fmt.Errorf("unused")
}
func (p *appDataProviderPlatform) CallAppBatchContext(context.Context, string, []sdk.AppCall, sdk.AppBatchOptions) ([]sdk.AppCallResult, error) {
	return nil, fmt.Errorf("unused")
}
func (p *appDataProviderPlatform) CallAppResult(app, tool string, input map[string]any, out any) error {
	p.calls = append(p.calls, app+"."+tool)
	if input["scope_kind"] != appDataScopeKind || input["scope_id"] != app {
		return fmt.Errorf("unexpected args %#v", input)
	}
	var result map[string]any
	switch tool {
	case appDataSnapshotTool:
		result = map[string]any{"archive_url": p.archiveURL, "manifest": map[string]any{"app": app}}
	case appDataRestoreTool:
		result = map[string]any{"upload_url": p.uploadURL}
	default:
		return fmt.Errorf("unexpected tool %s", tool)
	}
	raw, _ := json.Marshal(result)
	return json.Unmarshal(raw, out)
}

func TestAppDataBackupAndRestoreThroughProviderContract(t *testing.T) {
	archive := makeSnapshotArchive(t, true)
	var restored []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/archive":
			_, _ = w.Write(archive)
		case "/upload":
			restored, _ = io.ReadAll(r.Body)
			_, _ = w.Write([]byte(`{"restored":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	platform := &appDataProviderPlatform{bound: true, archiveURL: server.URL + "/archive", uploadURL: server.URL + "/upload"}
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, openTestDB(t), sdk.Config{}, platform, silentLogger{})

	scope := Scope{Kind: appDataScopeKind, SourceApp: "database"}
	if err := validateScope(scope); err != nil {
		t.Fatal(err)
	}
	if err := prepareScope(ctx, &scope); err != nil {
		t.Fatal(err)
	}
	if scope.ID != "database" {
		t.Fatalf("scope id = %q", scope.ID)
	}
	run, err := runBackup(ctx, auditDestination(t, ctx), nil, scope)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "success" || !strings.HasPrefix(run.RemoteKey, "app_data/database/adhoc/") {
		t.Fatalf("run = %+v", run)
	}
	report, err := restoreFromRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if report["restored"] != true || !bytes.Equal(restored, archive) {
		t.Fatalf("report=%v restored %d bytes, want %d", report, len(restored), len(archive))
	}
	want := []string{"database." + appDataSnapshotTool, "database." + appDataRestoreTool}
	if strings.Join(platform.calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v", platform.calls)
	}

	// Unbinding the provider stops restores of its existing backups too.
	platform.bound = false
	if _, err := restoreFromRun(ctx, run.ID); err == nil || !strings.Contains(err.Error(), "not bound") {
		t.Fatalf("restore after unbinding: %v", err)
	}
}

func TestAppDataScopeRequiresBoundListedProvider(t *testing.T) {
	platform := &appDataProviderPlatform{bound: true}
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, openTestDB(t), sdk.Config{}, platform, silentLogger{})
	for _, scope := range []Scope{
		{Kind: appDataScopeKind, SourceApp: "storage"},               // not in compatible_app_names
		{Kind: appDataScopeKind},                                     // no app
		{Kind: appDataScopeKind, SourceApp: "database", ID: "other"}, // mismatched id
		{Kind: appDataScopeKind, SourceApp: "database", Config: InstanceSource{Method: "folders"}},
	} {
		s := scope
		if err := prepareScope(ctx, &s); err == nil {
			t.Fatalf("accepted %+v", scope)
		}
	}
	platform.bound = false
	s := Scope{Kind: appDataScopeKind, SourceApp: "database"}
	if err := prepareScope(ctx, &s); err == nil {
		t.Fatal("accepted an unbound provider")
	}
	out := map[string]any{}
	addAppDataScopes(ctx, out)
	if out["app_data_bound"] != false {
		t.Fatalf("scopes = %v", out)
	}
}

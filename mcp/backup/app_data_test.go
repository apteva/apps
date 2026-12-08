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
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// appDataProviderPlatform plays a provider app bound to Backup's
// app_data_provider role. As "database" it tags its own tools the way
// Database's apteva.yaml does (db_backup starts, db_backups_list reports,
// db_backup_restore takes an upload); any other app tags nothing and answers
// the default app_backup_* contract.
type appDataProviderPlatform struct {
	tk.BasePlatformClient
	bound      bool
	archiveURL string
	uploadURL  string
	calls      []string
	inputs     []map[string]any
	// polls before db_backups_list reports the backup done; failState makes
	// it report that state instead; noLink drops the download link.
	polls     int
	failState string
	noLink    bool
	// noRestoreTag drops the restore tag; toolsErr fails tools/list.
	noRestoreTag bool
	toolsErr     error
	listed       []string
}

func (p *appDataProviderPlatform) ListAppTools(_ context.Context, app string) ([]providerTool, error) {
	p.listed = append(p.listed, app)
	if p.toolsErr != nil {
		return nil, p.toolsErr
	}
	if app != "database" {
		return []providerTool{{Name: "files_list"}}, nil
	}
	tools := []providerTool{
		{Name: "db_backup", Meta: map[string]any{appDataMetaRole: "start", appDataMetaArgs: map[string]any{"install_wide": true}}},
		{Name: "db_backups_list", Meta: map[string]any{appDataMetaRole: "status"}},
		{Name: "db_query"},
	}
	if !p.noRestoreTag {
		tools = append(tools, providerTool{Name: "db_backup_restore", Meta: map[string]any{appDataMetaRole: "restore", appDataMetaArgs: map[string]any{}}})
	}
	return tools, nil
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
	p.inputs = append(p.inputs, input)
	var result any
	switch app + "." + tool {
	case "database.db_backup":
		if input["install_wide"] != true || input["scope_kind"] != nil {
			return fmt.Errorf("unexpected db_backup args %#v", input)
		}
		result = map[string]any{"id": "20261208T030000Z-abc123", "state": "running", "bytesDone": 0}
	case "database.db_backups_list":
		if input["id"] != "20261208T030000Z-abc123" || input["download"] != true {
			return fmt.Errorf("unexpected db_backups_list args %#v", input)
		}
		entry := map[string]any{"id": "20261208T030000Z-abc123", "state": "running", "bytesDone": 100 - p.polls}
		p.polls--
		if p.polls < 0 {
			entry["state"] = "done"
			if !p.noLink {
				entry["downloadUrl"] = p.archiveURL
			}
		}
		if p.failState != "" {
			entry["state"], entry["error"] = p.failState, "the backup disk is full"
		}
		other := map[string]any{"id": "20261207T030000Z-old000", "state": "done"}
		result = map[string]any{"backups": []any{other, entry}, "keep": 2}
	case "database.db_backup_restore":
		if input["prepare_stream"] != true || input["scope_kind"] != nil {
			return fmt.Errorf("unexpected db_backup_restore args %#v", input)
		}
		result = map[string]any{"upload_url": p.uploadURL}
	default:
		if input["scope_kind"] != appDataScopeKind || input["scope_id"] != app {
			return fmt.Errorf("unexpected args %#v", input)
		}
		switch tool {
		case appDataSnapshotTool:
			result = map[string]any{"archive_url": p.archiveURL, "manifest": map[string]any{"app": app}}
		case appDataRestoreTool:
			result = map[string]any{"upload_url": p.uploadURL}
		default:
			return fmt.Errorf("unexpected tool %s.%s", app, tool)
		}
	}
	raw, _ := json.Marshal(result)
	return json.Unmarshal(raw, out)
}

func fastAppDataPolls(t *testing.T) {
	old := appDataPollInterval
	appDataPollInterval = time.Millisecond
	t.Cleanup(func() { appDataPollInterval = old })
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
	fastAppDataPolls(t)
	platform := &appDataProviderPlatform{bound: true, archiveURL: server.URL + "/archive", uploadURL: server.URL + "/upload", polls: 2}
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
	want := []string{"database.db_backup", "database.db_backups_list", "database.db_backups_list", "database.db_backups_list", "database.db_backup_restore"}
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

func TestAppDataDefaultContractForAppsWithoutTags(t *testing.T) {
	archive := makeSnapshotArchive(t, true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(archive) }))
	defer server.Close()
	platform := &appDataProviderPlatform{bound: true, archiveURL: server.URL}
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, openTestDB(t), sdk.Config{}, platform, silentLogger{})
	var out bytes.Buffer
	n, man, err := streamAppDataSnapshot(context.Background(), ctx, &out, Scope{Kind: appDataScopeKind, SourceApp: "storage", ID: "storage"})
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(len(archive)) || man != `{"app":"storage"}` {
		t.Fatalf("n=%d manifest=%s", n, man)
	}
	if strings.Join(platform.calls, ",") != "storage."+appDataSnapshotTool || platform.inputs[0]["supports_streaming"] != true {
		t.Fatalf("calls=%v inputs=%v", platform.calls, platform.inputs)
	}
	tools, err := appDataToolsFor(context.Background(), ctx, "storage")
	if err != nil || tools.Restore != appDataRestoreTool || tools.RestoreArgs != nil {
		t.Fatalf("tools = %+v, %v", tools, err)
	}
}

func TestAppDataProviderBackupFailures(t *testing.T) {
	fastAppDataPolls(t)
	manifest := (&App{}).Manifest()
	for name, platform := range map[string]*appDataProviderPlatform{
		"failed":  {bound: true, archiveURL: "https://example.test/a", polls: 1, failState: "failed"},
		"no link": {bound: true, polls: 0, noLink: true},
	} {
		ctx := sdk.NewAppCtxForTest(&manifest, openTestDB(t), sdk.Config{}, platform, silentLogger{})
		_, _, err := streamProviderSnapshot(context.Background(), ctx, io.Discard, Scope{Kind: appDataScopeKind, SourceApp: "database"})
		want := map[string]string{"failed": "the backup disk is full", "no link": "no download link"}[name]
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
}

func TestAppDataStatusReplyShapes(t *testing.T) {
	single := json.RawMessage(`{"state":"done","download_url":"https://x.test/a","bytes_done":5}`)
	e, ok, err := decodeAppDataEntry(single, "b1")
	if err != nil || !ok || e.link() != "https://x.test/a" {
		t.Fatalf("single: %+v %v %v", e, ok, err)
	}
	if n, has := e.progress(); !has || n != 5 {
		t.Fatalf("progress = %d %v", n, has)
	}
	list := json.RawMessage(`{"backups":[{"id":"b0","state":"done"}]}`)
	if _, ok, _ := decodeAppDataEntry(list, "b1"); ok {
		t.Fatal("found a backup that is not listed")
	}
}

func TestAppDataToolTagErrors(t *testing.T) {
	tag := func(name, role string, args any) providerTool {
		meta := map[string]any{appDataMetaRole: role}
		if args != nil {
			meta[appDataMetaArgs] = args
		}
		return providerTool{Name: name, Meta: meta}
	}
	for name, c := range map[string]struct {
		tools []providerTool
		want  string
	}{
		"two starts":   {[]providerTool{tag("a", "start", nil), tag("b", "start", nil)}, "two \"start\""},
		"unknown role": {[]providerTool{tag("a", "begin", nil)}, "unknown"},
		"args shape":   {[]providerTool{tag("a", "start", "install_wide")}, "must be an object"},
		"no start":     {[]providerTool{tag("a", "status", nil)}, "none as start"},
	} {
		if _, err := appDataToolsFromList("x", c.tools); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
}

func TestAppDataToolListFailuresStopTheRun(t *testing.T) {
	manifest := (&App{}).Manifest()
	platform := &appDataProviderPlatform{bound: true, toolsErr: fmt.Errorf("http 403: target app is not bound")}
	ctx := sdk.NewAppCtxForTest(&manifest, openTestDB(t), sdk.Config{}, platform, silentLogger{})
	_, _, err := streamProviderSnapshot(context.Background(), ctx, io.Discard, Scope{Kind: appDataScopeKind, SourceApp: "database"})
	if err == nil || !strings.Contains(err.Error(), "read database's backup tools") || len(platform.calls) != 0 {
		t.Fatalf("err = %v calls = %v", err, platform.calls)
	}

	platform = &appDataProviderPlatform{bound: true, noRestoreTag: true}
	ctx = sdk.NewAppCtxForTest(&manifest, openTestDB(t), sdk.Config{}, platform, silentLogger{})
	run := &Run{Scope: Scope{Kind: appDataScopeKind, SourceApp: "database"}}
	if _, err := restoreProviderRunStream(context.Background(), ctx, run, strings.NewReader("x")); err == nil || !strings.Contains(err.Error(), "tags no restore tool") {
		t.Fatalf("restore err = %v", err)
	}
}

func TestListProviderToolsThroughAppProxy(t *testing.T) {
	var gotPath, gotAuth, gotInstall, gotMethod string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth, gotInstall = r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("X-Apteva-App-Install-ID")
		var body struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotMethod = body.Method
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"db_backup","_meta":{"io.apteva/backup":"start","io.apteva/backupArgs":{"install_wide":true}}},{"name":"db_query"}]}}`))
	}))
	defer server.Close()
	t.Setenv("APTEVA_GATEWAY_URL", server.URL)
	t.Setenv("APTEVA_OUTBOUND_TOKEN", "")
	t.Setenv("APTEVA_APP_TOKEN", "app-token")
	t.Setenv("APTEVA_INSTALL_ID", "12")
	list, err := listProviderTools(context.Background(), "database")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/apps/callback/apps/database/proxy/mcp" || gotAuth != "Bearer app-token" || gotInstall != "12" || gotMethod != "tools/list" {
		t.Fatalf("path=%q auth=%q install=%q method=%q", gotPath, gotAuth, gotInstall, gotMethod)
	}
	tools, err := appDataToolsFromList("database", list)
	if err != nil || tools.Start != "db_backup" || tools.StartArgs["install_wide"] != true || tools.Restore != "" {
		t.Fatalf("tools = %+v, %v", tools, err)
	}

	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "project_id required for global app installs", http.StatusBadRequest)
	}))
	defer refused.Close()
	t.Setenv("APTEVA_GATEWAY_URL", refused.URL)
	if _, err := listProviderTools(context.Background(), "database"); err == nil || !strings.Contains(err.Error(), "http 400") {
		t.Fatalf("refused: %v", err)
	}
}

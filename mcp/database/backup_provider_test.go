package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/apteva/apps/mcp/database/enginehost/engine"
)

var backupApp = &sdk.Caller{ProjectID: "p1", AppInstallID: 99, AppName: "backup"}

// providerFixture is a backup fixture wired as a mounted app, with its
// transfer links served by a local test server.
func providerFixture(t *testing.T) *backupFixture {
	t.Helper()
	f := newBackupFixture(t, 2, 0)
	f.a.dataDir = f.data
	f.a.options = engine.ManagerOptions{SQLiteDurability: "durable"}
	f.a.providerApps = providerAppsFrom(map[string]string{})
	mux := http.NewServeMux()
	mux.HandleFunc(transferPath, f.a.handleTransfer)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	t.Setenv("APTEVA_PUBLIC_URL", "")
	t.Setenv("APTEVA_APP_PORT", port)
	// The fixture closes the first manager; a restore opens a new one.
	t.Cleanup(func() {
		if f.a.manager != nil {
			f.a.manager.Close()
		}
	})
	return f
}

// providerBackup runs Backup's start/status sequence and returns the archive.
func providerBackup(t *testing.T, f *backupFixture) []byte {
	t.Helper()
	started := asMap(t, must(t)(invoke(f.a, backupApp, "backup", map[string]any{"install_wide": true})))
	id, _ := started["id"].(string)
	if started["state"] != "running" || id == "" {
		t.Fatalf("start reply %v", started)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		entry := asMap(t, must(t)(invoke(f.a, backupApp, "backups_list", map[string]any{"id": id, "download": true})))
		if entry["state"] == "done" {
			link, _ := entry["download_url"].(string)
			if !strings.HasPrefix(link, "http://127.0.0.1:") {
				t.Fatalf("download_url %q", link)
			}
			resp, err := http.Get(link)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatalf("download %d %s", resp.StatusCode, body)
			}
			again, err := http.Get(link)
			if err != nil {
				t.Fatal(err)
			}
			again.Body.Close()
			if again.StatusCode != 404 {
				t.Fatalf("second download %d, want 404", again.StatusCode)
			}
			return body
		}
		if entry["state"] != "running" || time.Now().After(deadline) {
			t.Fatalf("backup entry %v", entry)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func providerRestore(t *testing.T, f *backupFixture, caller *sdk.Caller, archive []byte) (map[string]any, int) {
	t.Helper()
	prepared := asMap(t, must(t)(invoke(f.a, caller, "backup_restore", map[string]any{"install_wide": true, "prepare_stream": true})))
	link, _ := prepared["upload_url"].(string)
	if link == "" {
		t.Fatalf("prepare reply %v", prepared)
	}
	if resp, err := http.Get(link); err != nil || resp.StatusCode != 404 {
		t.Fatalf("GET of an upload link should be refused without spending it: %v %v", resp, err)
	}
	resp, err := http.Post(link, "application/gzip", bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	report := map[string]any{}
	if err := json.NewDecoder(resp.Body).Decode(&report); err != nil {
		t.Fatal(err)
	}
	return report, resp.StatusCode
}

func must(t *testing.T) func(any, error) any {
	return func(v any, err error) any {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func archiveNames(t *testing.T, archive []byte) []string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	names := []string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
}

func TestBackupProviderRoundTrip(t *testing.T) {
	f := providerFixture(t)
	f.seed(t, "p1", "crm", "sqlite", 120)
	f.seed(t, "p1", "events", "aptevadb", 700)
	f.seed(t, "p1", "kv", "pebble", 50)
	private := scope("p1", &sdk.Caller{AppInstallID: 7})
	if _, err := f.a.run(context.Background(), private, "database_create", engine.Request{Database: "own"}); err != nil {
		t.Fatal(err)
	}

	archive := providerBackup(t, f)
	names := archiveNames(t, archive)
	if names[0] != "manifest.json" {
		t.Fatalf("manifest.json must come first, got %v", names[:3])
	}
	joined := strings.Join(names, "\n")
	if !strings.Contains(joined, "control.db") || !strings.Contains(joined, "registry.json") {
		t.Fatalf("archive entries %v", names)
	}

	// Change everything after the backup.
	f.seed(t, "p1", "later", "sqlite", 5)
	f.call(t, "p1", "database_drop", map[string]any{"database": "events", "confirm": true})
	f.call(t, "p1", "insert", map[string]any{"database": "crm", "collection": "items", "records": []any{map[string]any{"n": "9999", "label": "after"}}})

	report, status := providerRestore(t, f, backupApp, archive)
	if status != 200 || report["status"] != "ok" || report["partial_failure"] != false {
		t.Fatalf("restore %d %v", status, report)
	}
	if got := f.count(t, "p1", "crm"); got != 120 {
		t.Fatalf("crm count %d, want 120", got)
	}
	if got := f.count(t, "p1", "events"); got != 700 {
		t.Fatalf("events count %d, want 700", got)
	}
	if got := f.count(t, "p1", "kv"); got != 50 {
		t.Fatalf("kv count %d, want 50", got)
	}
	if _, err := f.try("p1", "database_describe", map[string]any{"database": "later"}); err == nil {
		t.Fatal("a database created after the backup should be gone")
	}
	if _, err := f.a.run(context.Background(), private, "database_describe", engine.Request{Database: "own"}); err != nil {
		t.Fatalf("app-private database: %v", err)
	}
	previous, _ := report["previous_data"].(string)
	if _, err := os.Stat(filepath.Join(previous, "control.db")); err != nil {
		t.Fatalf("previous data kept at %q: %v", previous, err)
	}
	// New backups use the new engine.
	_ = providerBackup(t, f)
}

func TestBackupProviderRestoreIntoAnotherProject(t *testing.T) {
	f := providerFixture(t)
	f.seed(t, "p1", "crm", "sqlite", 10)
	archive := providerBackup(t, f)
	moved := &sdk.Caller{ProjectID: "p2", AppInstallID: 99, AppName: "backup"}
	report, status := providerRestore(t, f, moved, archive)
	if status != 200 || report["status"] != "ok" {
		t.Fatalf("restore %d %v", status, report)
	}
	if got := f.count(t, "p2", "crm"); got != 10 {
		t.Fatalf("crm in p2: %d", got)
	}
}

func TestBackupProviderIsOnlyForNamedApps(t *testing.T) {
	f := providerFixture(t)
	agent := &sdk.Caller{ProjectID: "p1", AgentID: 1}
	other := &sdk.Caller{ProjectID: "p1", AppInstallID: 5, AppName: "crm"}
	for _, c := range []*sdk.Caller{agent, other} {
		for op, args := range map[string]map[string]any{
			"backup":         {"install_wide": true},
			"backups_list":   {"id": "20261208T000000Z-abcdef", "download": true},
			"backup_restore": {"prepare_stream": true},
		} {
			_, err := invoke(f.a, c, op, args)
			var known *engine.Error
			if err == nil || !asEngineError(err, &known) || known.Code != "permission_denied" {
				t.Fatalf("%s by %+v: %v", op, c, err)
			}
		}
	}
	if _, err := f.try("p1", "backup_restore", map[string]any{"prepare_stream": true}); err == nil {
		t.Fatal("dashboard restore should be refused")
	}
	f.a.providerApps = providerAppsFrom(map[string]string{"backup_provider_apps": ""})
	if _, err := invoke(f.a, backupApp, "backup", map[string]any{"install_wide": true}); err == nil {
		t.Fatal("an empty backup_provider_apps allows no app")
	}
}

func asEngineError(err error, out **engine.Error) bool {
	e, ok := err.(*engine.Error)
	*out = e
	return ok
}

func TestBackupProviderRejectsBadArchives(t *testing.T) {
	f := providerFixture(t)
	f.seed(t, "p1", "crm", "sqlite", 3)
	// A project backup has no control.db.
	f.call(t, "p1", "backup", map[string]any{"database": "crm"})
	info := f.wait(t, "p1")
	var buf bytes.Buffer
	if err := writeBackupArchive(context.Background(), &buf, filepath.Join(f.data, "backups", info.ID)); err != nil {
		t.Fatal(err)
	}
	report, status := providerRestore(t, f, backupApp, buf.Bytes())
	if status != 400 || !strings.Contains(report["error"].(string), "only full backups") {
		t.Fatalf("project backup restore %d %v", status, report)
	}

	var evil bytes.Buffer
	gz := gzip.NewWriter(&evil)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "databases/x/../../../escape", Typeflag: tar.TypeReg, Size: 1, Mode: 0600})
	_, _ = tw.Write([]byte("x"))
	tw.Close()
	gz.Close()
	report, status = providerRestore(t, f, backupApp, evil.Bytes())
	if status != 400 {
		t.Fatalf("unsafe archive %d %v", status, report)
	}
	if got := f.count(t, "p1", "crm"); got != 3 {
		t.Fatalf("live data changed by a refused restore: %d", got)
	}
}

func TestTransferURL(t *testing.T) {
	t.Setenv("APTEVA_INSTALL_ID", "42")
	got, err := transferURL("https://agents.example.com/", "tok")
	if err != nil || got != "https://agents.example.com/api/apps/database/backup-transfers/tok?install_id=42" {
		t.Fatal(got, err)
	}
	if got, err = transferURL("http://localhost:5280", "tok"); err != nil || !strings.HasPrefix(got, "http://localhost:5280/api/apps/database/") {
		t.Fatal(got, err)
	}
	if _, err = transferURL("http://10.0.0.5:5280", "tok"); err == nil {
		t.Fatal("plain HTTP off loopback must be refused")
	}
	t.Setenv("APTEVA_APP_PORT", "9123")
	if got, _ = transferURL("", "tok"); got != "http://127.0.0.1:9123/backup-transfers/tok" {
		t.Fatal(got)
	}
}

func TestBackupToolTags(t *testing.T) {
	m := (&App{}).Manifest()
	roles := map[string]string{}
	for _, tool := range m.Provides.MCPTools {
		role, _ := tool.Meta["io.apteva/backup"].(string)
		if role == "" {
			continue
		}
		if prev := roles[role]; prev != "" {
			t.Fatalf("role %s tagged on %s and %s", role, prev, tool.Name)
		}
		if tool.Exposure == sdk.ToolExposureAppOnly {
			t.Fatalf("%s is app_only; Backup would not see it", tool.Name)
		}
		roles[role] = tool.Name
	}
	want := map[string]string{"start": "db_backup", "status": "db_backups_list", "restore": "db_backup_restore"}
	for role, name := range want {
		if roles[role] != name {
			t.Fatalf("roles %v", roles)
		}
	}
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func TestRestoreToolIsAppOnly(t *testing.T) {
	a := &App{}
	for _, tool := range a.MCPTools() {
		if tool.Name == "backup_restore" && tool.Exposure != sdk.ToolExposureAppOnly {
			t.Fatal("backup_restore must not be on the agent MCP surface")
		}
	}
	for _, manifest := range []string{"embedded", "apteva.yaml"} {
		m := a.Manifest()
		if manifest == "apteva.yaml" {
			raw, err := os.ReadFile("apteva.yaml")
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := sdk.ParseManifest(raw)
			if err != nil {
				t.Fatal(err)
			}
			m = *parsed
		}
		found := false
		for _, spec := range m.Provides.MCPTools {
			if spec.Name == "backup_restore" {
				found = true
				if spec.Exposure != sdk.ToolExposureAppOnly {
					t.Fatalf("%s manifest exposes backup_restore to agents", manifest)
				}
			}
		}
		if !found {
			t.Fatalf("%s manifest lacks backup_restore", manifest)
		}
	}
}

func withFastDeadline(t *testing.T, idle time.Duration) {
	t.Helper()
	oldIdle, oldCheck := transferIdleTimeout, progressCheckEvery
	transferIdleTimeout, progressCheckEvery = idle, idle/5
	t.Cleanup(func() { transferIdleTimeout, progressCheckEvery = oldIdle, oldCheck })
}

func TestTransferDeadlineCancelsOnlyWhenIdle(t *testing.T) {
	withFastDeadline(t, 100*time.Millisecond)
	ctx, cancel := withTransferDeadline(context.Background())
	defer cancel()
	// Steady progress well past the idle window keeps the transfer alive.
	for i := 0; i < 10; i++ {
		time.Sleep(40 * time.Millisecond)
		progressFrom(ctx).touch()
	}
	if ctx.Err() != nil {
		t.Fatal("transfer with steady progress was cancelled")
	}
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("stalled transfer was not cancelled")
	}
	if !errors.Is(context.Cause(ctx), errTransferStalled) {
		t.Fatalf("cause = %v", context.Cause(ctx))
	}
	if msg := transferError(ctx, context.Canceled).Error(); !strings.Contains(msg, "no progress") {
		t.Fatalf("error does not explain the stall: %s", msg)
	}
}

func TestTransferDeadlineSkipsServerWaitPhases(t *testing.T) {
	withFastDeadline(t, 100*time.Millisecond)
	ctx, cancel := withTransferDeadline(context.Background())
	defer cancel()
	done := progressFrom(ctx).wait()
	time.Sleep(400 * time.Millisecond)
	if ctx.Err() != nil {
		t.Fatal("server preparation phase counted as a stall")
	}
	done()
	done() // idempotent
	if progressFrom(ctx).waiting.Load() != 0 {
		t.Fatal("wait counter leaked")
	}
}

func TestContextReaderAndDiskWriterReportProgress(t *testing.T) {
	withFastDeadline(t, time.Hour)
	ctx, cancel := withTransferDeadline(context.Background())
	defer cancel()
	p := progressFrom(ctx)
	p.last.Store(0)
	if _, err := (contextReader{ctx: ctx, r: strings.NewReader("abc")}).Read(make([]byte, 3)); err != nil {
		t.Fatal(err)
	}
	if p.last.Load() == 0 {
		t.Fatal("read did not report progress")
	}
	p.last.Store(0)
	w := &archiveDiskWriter{ctx: ctx, out: &countWriter{}, path: t.TempDir(), remaining: 1 << 20}
	if _, err := w.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if p.last.Load() == 0 {
		t.Fatal("write did not report progress")
	}
}

func TestRunPassphraseIsPinnedPerOperation(t *testing.T) {
	calls := 0
	read := func() string { calls++; return "changed-mid-run" }
	ctx := withPassphrase(context.Background(), "original-secret")
	if got := runPassphrase(ctx, read); got != "original-secret" || calls != 0 {
		t.Fatalf("got %q after %d config reads", got, calls)
	}
	if got := runPassphrase(context.Background(), read); got != "changed-mid-run" {
		t.Fatalf("fallback = %q", got)
	}
	if got := runPassphrase(withPassphrase(context.Background(), ""), read); got != "" {
		t.Fatal("an empty pinned passphrase must stay empty")
	}
}

func TestPrepareTempDirRemovesLeftovers(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	oldAge := legacyTempAge
	legacyTempAge = time.Hour
	t.Cleanup(func() { legacyTempAge = oldAge; backupTempRoot.Store("") })
	own := filepath.Join(tmp, "apteva-backup-install-9")
	os.MkdirAll(own, 0o700)
	os.WriteFile(filepath.Join(own, "apteva-snapshot-1.tar.gz"), []byte("x"), 0o600)
	oldLegacy := filepath.Join(tmp, "apteva-snapshot-2.tar.gz")
	freshLegacy := filepath.Join(tmp, "apteva-restore-object-3")
	other := filepath.Join(tmp, "apteva-backup-install-10", "apteva-snapshot-4.tar.gz")
	os.MkdirAll(filepath.Dir(other), 0o700)
	for _, f := range []string{oldLegacy, freshLegacy, other} {
		os.WriteFile(f, []byte("x"), 0o600)
	}
	past := time.Now().Add(-2 * time.Hour)
	os.Chtimes(oldLegacy, past, past)
	removed, err := prepareTempDir("install-9")
	if err != nil {
		t.Fatal(err)
	}
	if removed != 2 {
		t.Fatalf("removed %d files, want 2", removed)
	}
	if entries, _ := os.ReadDir(own); len(entries) != 0 {
		t.Fatal("own temp dir was not emptied")
	}
	if _, err := os.Stat(oldLegacy); !os.IsNotExist(err) {
		t.Fatal("old legacy temp file survived")
	}
	for _, keep := range []string{freshLegacy, other} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("removed %s, which may belong to a running operation", keep)
		}
	}
	if backupTempDir() != own {
		t.Fatalf("temp dir = %s", backupTempDir())
	}
}

func TestLocalPutRemovesOnlyStalePartialObjects(t *testing.T) {
	dir := t.TempDir()
	d := &localDest{cfg: localConfig{Path: dir}}
	stale := filepath.Join(dir, "a", "old.tar.gz.tmp")
	fresh := filepath.Join(dir, "a", "inflight.tar.gz.tmp")
	os.MkdirAll(filepath.Dir(stale), 0o755)
	os.WriteFile(stale, []byte("x"), 0o600)
	os.WriteFile(fresh, []byte("x"), 0o600)
	past := time.Now().Add(-3 * transferIdleTimeout)
	os.Chtimes(stale, past, past)
	if err := d.Put(context.Background(), "a/new.tar.gz", strings.NewReader("data"), 4); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("stale partial object survived")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("in-flight partial object was removed")
	}
}

func TestQueueTickDoesNotHoldOperationLockWhenIdle(t *testing.T) {
	ctx := newTestCtx(t)
	held := make(chan struct{})
	go func() {
		for i := 0; i < 200; i++ {
			_ = processQueuedBackup(context.Background(), ctx)
		}
		close(held)
	}()
	for {
		select {
		case <-held:
			return
		default:
		}
		release, err := acquireOperation("restore")
		if err != nil {
			t.Fatalf("idle queue tick blocked a restore: %v", err)
		}
		release()
	}
}

func TestInterruptedScheduledPlatformRunIsRequeued(t *testing.T) {
	ctx := newTestCtx(t)
	dest, _ := dbCreateDestination(ctx.AppDB(), &Destination{Name: "local", Kind: "local", Config: json.RawMessage(`{"path":"/tmp"}`)})
	policy := &Policy{ID: 5, StorageID: "s", Scope: Scope{Kind: "platform"}}
	run, err := enqueueBackup(ctx, dest, policy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.AppDB().Exec(`UPDATE runs SET status='running' WHERE id=?`, run.ID); err != nil {
		t.Fatal(err)
	}
	if err := reconcileInterruptedRuns(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := dbGetRun(ctx.AppDB(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "queued" || got.Stage != "queued after restart" {
		t.Fatalf("scheduled platform run lost on restart: %+v", got)
	}
	var queued int
	ctx.AppDB().QueryRow(`SELECT COUNT(1) FROM backup_queue WHERE run_id=?`, run.ID).Scan(&queued)
	if queued != 1 {
		t.Fatal("queue row was dropped")
	}
}

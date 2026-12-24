package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// hookPlatform lets a test act (or fail) at the moment a runtime call is made.
type hookPlatform struct {
	platformStub
	mu   sync.Mutex
	hook func(tool string, input map[string]any) error
}

func (p *hookPlatform) CallAppResult(app, tool string, input map[string]any, out any) error {
	p.mu.Lock()
	hook := p.hook
	p.mu.Unlock()
	if hook != nil {
		if err := hook(tool, input); err != nil {
			p.mu.Lock()
			p.calls = append(p.calls, appCall{App: app, Tool: tool, Input: input})
			p.mu.Unlock()
			return err
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.platformStub.CallAppResult(app, tool, input, out)
}

func (p *hookPlatform) on(hook func(tool string, input map[string]any) error) {
	p.mu.Lock()
	p.hook = hook
	p.mu.Unlock()
}

func hookFixture(t *testing.T) (*App, *sdk.AppCtx, *sql.DB, *Workspace, *hookPlatform) {
	t.Helper()
	p := &hookPlatform{}
	ctx, db := newTestContext(t, p)
	app := &App{}
	created, err := app.toolCreate(agentContext("p", 4, "t", "create"), ctx, map[string]any{"name": "Work"})
	if err != nil {
		t.Fatal(err)
	}
	return app, ctx, db, created.(map[string]any)["workspace"].(*Workspace), p
}

func rowOf(t *testing.T, db *sql.DB, id string) *Workspace {
	t.Helper()
	w, err := requireWorkspace(db, "p", id)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func startTestCommand(t *testing.T, app *App, ctx *sdk.AppCtx, w *Workspace, call string, extra map[string]any) *Command {
	t.Helper()
	args := map[string]any{"workspace_id": w.ID, "argv": []any{"go", "test"}}
	for k, v := range extra {
		args[k] = v
	}
	out, err := app.toolCommandStart(agentContext("p", 4, "t", call), ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	return out.(map[string]any)["command"].(*Command)
}

func countEvents(t *testing.T, db *sql.DB, prefix string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM workspace_activity WHERE event_type LIKE ?`, prefix+"%").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

var testActor = Actor{Kind: "user", ID: "operator", ProjectID: "p"}

func TestSlowRefreshCannotUndoAnExpiryOrDestroy(t *testing.T) {
	app, ctx, db, w, p := hookFixture(t)
	// The workspace expires while a refresh is waiting for the runtime.
	p.on(func(tool string, _ map[string]any) error {
		if tool == "containers_get" {
			_ = updateWorkspace(db, w.ID, map[string]any{"lifecycle_status": statusExpired})
		}
		return nil
	})
	if _, err := app.refreshWorkspace(ctx, rowOf(t, db, w.ID)); err != nil {
		t.Fatal(err)
	}
	if got := rowOf(t, db, w.ID).LifecycleStatus; got != statusExpired {
		t.Fatalf("refresh turned expired into %s", got)
	}
	p.on(nil)
	stale := rowOf(t, db, w.ID)
	if _, err := app.destroyWorkspace(ctx, testActor, stale); err != nil {
		t.Fatal(err)
	}
	p.workloadStatus = "running"
	if _, err := app.refreshWorkspace(ctx, stale); err != nil {
		t.Fatal(err)
	}
	if got := rowOf(t, db, w.ID).LifecycleStatus; got != statusDestroyed {
		t.Fatalf("refresh turned destroyed into %s", got)
	}
	if _, err := app.toolCreate(agentContext("p", 4, "t", "again"), ctx, map[string]any{"name": "Work"}); err != nil {
		t.Fatalf("name not released: %v", err)
	}
}

func TestLifecycleActionsRefuseADestroyedWorkspace(t *testing.T) {
	app, ctx, db, w, p := hookFixture(t)
	stale := rowOf(t, db, w.ID)
	// Destroyed while a resume is waiting for the runtime.
	if _, err := app.stopWorkspace(ctx, testActor, stale, "workspace.suspended"); err != nil {
		t.Fatal(err)
	}
	p.on(func(tool string, _ map[string]any) error {
		if tool == "containers_start" {
			_ = updateWorkspace(db, w.ID, map[string]any{"lifecycle_status": statusDestroyed})
		}
		return nil
	})
	if _, err := app.resumeWorkspace(ctx, testActor, stale); err == nil {
		t.Fatal("resumed a destroyed workspace")
	}
	if _, err := app.extendWorkspace(ctx, testActor, stale, 30); err == nil {
		t.Fatal("extended a destroyed workspace")
	}
	if _, err := app.stopWorkspace(ctx, testActor, stale, "workspace.suspended"); err == nil {
		t.Fatal("stopped a destroyed workspace")
	}
	if got := rowOf(t, db, w.ID).LifecycleStatus; got != statusDestroyed {
		t.Fatalf("status = %s", got)
	}
}

func TestExtendDuringExpiryPassIsHonoured(t *testing.T) {
	app, ctx, db, w, _ := hookFixture(t)
	past := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	_ = updateWorkspace(db, w.ID, map[string]any{"expires_at": past})
	stale := rowOf(t, db, w.ID) // what the worker read
	if _, err := app.extendWorkspace(ctx, testActor, stale, 60); err != nil {
		t.Fatal(err)
	}
	if _, err := app.stopWorkspace(ctx, testActor, stale, eventExpired); err != nil {
		t.Fatal(err)
	}
	if got := rowOf(t, db, w.ID); got.LifecycleStatus != statusRunning {
		t.Fatalf("extended workspace expired anyway: %s", got.LifecycleStatus)
	}
}

func TestInterruptedDestroyIsFinished(t *testing.T) {
	app, ctx, db, w, p := hookFixture(t)
	_ = updateWorkspace(db, w.ID, map[string]any{"lifecycle_status": statusDestroying})
	if err := app.reconcile(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if got := rowOf(t, db, w.ID).LifecycleStatus; got != statusDestroyed || countCalls(p.calls, "containers_destroy") != 1 {
		t.Fatalf("status %s after %d destroy calls", got, countCalls(p.calls, "containers_destroy"))
	}
}

func TestExpiryOfAWorkspaceWhoseContainerIsGone(t *testing.T) {
	for _, how := range []string{"not found", "destroyed"} {
		app, ctx, db, w, p := hookFixture(t)
		p.on(func(tool string, _ map[string]any) error {
			switch tool {
			case "containers_stop":
				p.workloadStatus = "destroyed"
				return errors.New("workload operation conflict")
			case "containers_get", "containers_destroy":
				if how == "not found" {
					return errors.New(`workload "wrk_test" not found`)
				}
			}
			return nil
		})
		past := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
		_ = updateWorkspace(db, w.ID, map[string]any{"expires_at": past, "delete_at": past})
		if err := app.expire(context.Background(), ctx); err != nil {
			t.Fatalf("%s: %v", how, err)
		}
		if err := app.expire(context.Background(), ctx); err != nil {
			t.Fatalf("%s: %v", how, err)
		}
		if got := rowOf(t, db, w.ID).LifecycleStatus; got != statusDestroyed {
			t.Fatalf("%s: still %s", how, got)
		}
	}
}

func TestLostExecutionEndsTheCommandAndLetsTheWorkspaceExpire(t *testing.T) {
	app, ctx, db, w, p := hookFixture(t)
	c := startTestCommand(t, app, ctx, w, "c1", nil)
	p.on(func(tool string, _ map[string]any) error {
		if strings.HasPrefix(tool, "containers_exec_") {
			return errors.New("execution not found")
		}
		return nil
	})
	past := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	_ = updateWorkspace(db, w.ID, map[string]any{"expires_at": past})
	if err := app.expire(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if got := rowOf(t, db, w.ID).LifecycleStatus; got != statusExpired {
		t.Fatalf("workspace is %s", got)
	}
	c, _ = requireCommand(db, "p", w.ID, c.ID)
	if c.Status != "cancelled" {
		t.Fatalf("command is %s", c.Status)
	}
	// Seen by a plain refresh instead, it is reported as lost.
	app, ctx, db, w, p = hookFixture(t)
	c = startTestCommand(t, app, ctx, w, "c1", nil)
	p.on(func(tool string, _ map[string]any) error {
		if tool == "containers_exec_get" {
			return errors.New("execution not found")
		}
		return nil
	})
	if c, _ = app.refreshCommand(ctx, c); c.Status != "failed" || c.ErrorCode != "execution_lost" {
		t.Fatalf("command = %+v", c)
	}
}

func TestCommandCompletionIsRecordedExactlyOnce(t *testing.T) {
	app, ctx, db, w, p := hookFixture(t)
	db.SetMaxOpenConns(1) // the test database has no busy timeout
	c := startTestCommand(t, app, ctx, w, "c1", nil)
	p.executionStatus = "succeeded"
	zero := 0
	p.exitCode = &zero
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		stale := *c
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = app.refreshCommand(ctx, &stale) }()
	}
	wg.Wait()
	if n := countEvents(t, db, "command.succeeded"); n != 1 {
		t.Fatalf("%d completion records", n)
	}
	// A cancel that ends the command is a completion too.
	p.executionStatus, p.exitCode = "running", nil
	c = startTestCommand(t, app, ctx, w, "c2", nil)
	if _, err := app.cancelCommand(ctx, testActor, w, c); err != nil {
		t.Fatal(err)
	}
	if n := countEvents(t, db, "command.cancelled"); n != 1 {
		t.Fatalf("%d records for the cancelled command", n)
	}
	// And a late refresh cannot change it.
	p.executionStatus = "succeeded"
	if c, _ = app.refreshCommand(ctx, c); c.Status != "cancelled" {
		t.Fatalf("finished command changed to %s", c.Status)
	}
}

func TestCommandIdempotencyKeyIsHonoured(t *testing.T) {
	app, ctx, _, w, p := hookFixture(t)
	first := startTestCommand(t, app, ctx, w, "call-1", map[string]any{"idempotency_key": "build"})
	again := startTestCommand(t, app, ctx, w, "call-2", map[string]any{"idempotency_key": "build"})
	if first.ID != again.ID || countCalls(p.calls, "containers_exec_start") != 1 {
		t.Fatalf("key ignored: %s, %s", first.ID, again.ID)
	}
}

func TestCommandInterruptedWhileStartingIsFailed(t *testing.T) {
	app, ctx, db, w, _ := hookFixture(t)
	c := startTestCommand(t, app, ctx, w, "c1", nil)
	if _, err := db.Exec(`UPDATE workspace_commands SET status='queued', execution_id='' WHERE id=?`, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := app.reconcile(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if c, _ = requireCommand(db, "p", w.ID, c.ID); c.Status != "failed" || c.ErrorCode != "start_interrupted" {
		t.Fatalf("command = %+v", c)
	}
	if err := ensureNoActiveCommand(db, w.ID); err != nil {
		t.Fatal(err)
	}
}

func TestWorkloadIsRecordedBeforeTheRestOfACreate(t *testing.T) {
	p := &hookPlatform{}
	ctx, db := newTestContext(t, p)
	app := &App{}
	seen := ""
	p.on(func(tool string, _ map[string]any) error {
		if tool == "containers_volume_import" {
			_ = db.QueryRow(`SELECT workload_id FROM workspaces`).Scan(&seen)
		}
		return nil
	})
	c := sdk.WithCaller(context.Background(), &sdk.Caller{ProjectID: "p", AppName: "code", AppInstallID: 9})
	if _, err := app.createWorkspace(c, ctx, map[string]any{
		"name": "With source", "source_archive_base64": sourceArchiveForTest(t, map[string]string{"a.txt": "a"}),
		"source_digest": "r1", "source_paths": []any{"a.txt"},
	}, true); err != nil {
		t.Fatal(err)
	}
	if seen != "wrk_test" {
		t.Fatalf("workload id during import = %q", seen)
	}
}

func TestDestroyDuringCreateLeavesNoContainer(t *testing.T) {
	p := &hookPlatform{}
	ctx, db := newTestContext(t, p)
	app := &App{}
	p.on(func(tool string, _ map[string]any) error {
		if tool == "containers_run" {
			_, _ = db.Exec(`UPDATE workspaces SET lifecycle_status='destroyed', destroyed_at=?`, nowUTC())
		}
		return nil
	})
	if _, err := app.toolCreate(agentContext("p", 4, "t", "create"), ctx, map[string]any{"name": "Gone"}); err == nil {
		t.Fatal("create reported success")
	}
	if countCalls(p.calls, "containers_destroy") == 0 {
		t.Fatal("container left behind")
	}
}

func TestCreateKeyOfADestroyedWorkspace(t *testing.T) {
	app, ctx, db, w, _ := hookFixture(t)
	if _, err := app.destroyWorkspace(ctx, testActor, rowOf(t, db, w.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolCreate(agentContext("p", 4, "t", "create"), ctx, map[string]any{"name": "Work"}); err == nil || !strings.Contains(err.Error(), "destroyed") {
		t.Fatalf("a destroyed workspace was returned as created: %v", err)
	}
}

func TestAgentListIsFilteredBeforeTheLimit(t *testing.T) {
	app, ctx, db, w, _ := hookFixture(t)
	for i := 0; i < 120; i++ {
		other := *w
		other.ID, other.Name = fmt.Sprintf("wsp_other_%d", i), fmt.Sprintf("Other %d", i)
		other.OwnerAgentID, other.UpdatedAt = 99, time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
		if err := insertWorkspace(db, &other, ""); err != nil {
			t.Fatal(err)
		}
	}
	out, err := app.toolList(agentContext("p", 4, "t", "list"), ctx, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	rows := out.(map[string]any)["workspaces"].([]*Workspace)
	if len(rows) != 1 || rows[0].ID != w.ID {
		t.Fatalf("agent saw %d workspaces", len(rows))
	}
}

func TestAccessClauseAgreesWithCanAccess(t *testing.T) {
	_, _, db, base, _ := hookFixture(t)
	_, _ = db.Exec(`DELETE FROM workspaces`)
	var all []*Workspace
	i := 0
	for _, kind := range []string{"dev", kindTest} {
		for _, agent := range []int64{0, 4, 5} {
			for _, thread := range []string{"", "t", "u"} {
				for _, install := range []int64{0, 9} {
					w := *base
					i++
					w.ID, w.Name, w.Kind = fmt.Sprintf("wsp_%d", i), fmt.Sprintf("W %d", i), kind
					w.OwnerAgentID, w.OwnerThreadID, w.ConsumerInstallID = agent, thread, install
					if err := insertWorkspace(db, &w, ""); err != nil {
						t.Fatal(err)
					}
					all = append(all, &w)
				}
			}
		}
	}
	for _, actor := range []Actor{
		{Kind: "user", ProjectID: "p"}, {Kind: "system", ProjectID: "p"}, {Kind: "agent", AgentID: 4, ThreadID: "t", ProjectID: "p"},
		{Kind: "agent", AgentID: 4, ProjectID: "p"}, {Kind: "app", InstallID: 9, ProjectID: "p"}, {Kind: "app", InstallID: 8, AgentID: 4, ProjectID: "p"}, {Kind: "other", ProjectID: "p"},
	} {
		rows, err := listWorkspacesFiltered(db, "p", workspaceFilter{Actor: &actor, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, w := range rows {
			got[w.ID] = true
		}
		for _, w := range all {
			if got[w.ID] != canAccess(actor, w) {
				t.Errorf("%+v on %+v: list %v, canAccess %v", actor, w, got[w.ID], canAccess(actor, w))
			}
		}
	}
}

func TestListsCarryNoSourcePaths(t *testing.T) {
	app, ctx, db, w, _ := hookFixture(t)
	paths := []string{"secret/one.go", "two.go"}
	_ = updateWorkspace(db, w.ID, map[string]any{"source_manifest_json": mustJSON(paths), "source_path_count": 2})
	out, err := app.toolList(agentContext("p", 4, "t", "list"), ctx, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if text := mustJSON(out); strings.Contains(text, "secret/one.go") || !strings.Contains(text, `"source_path_count":2`) {
		t.Fatalf("list = %s", text)
	}
	if got, err := getSourceManifest(db, w.ID); err != nil || len(got) != 2 {
		t.Fatalf("manifest = %v, %v", got, err)
	}
}

func TestReconcileAsksRarelyAndWritesOnlyChanges(t *testing.T) {
	app, ctx, db, w, p := hookFixture(t)
	if _, err := app.stopWorkspace(ctx, testActor, rowOf(t, db, w.ID), "workspace.suspended"); err != nil {
		t.Fatal(err)
	}
	if err := app.reconcile(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	_ = updateWorkspace(db, w.ID, map[string]any{"updated_at": "marker"})
	before := len(p.calls)
	for i := 0; i < 5; i++ {
		if err := app.reconcile(context.Background(), ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(p.calls) - before; n != 0 {
		t.Fatalf("%d runtime calls for a stopped workspace", n)
	}
	app.syncedAt.Delete(w.ID) // due again, but nothing changed
	if err := app.reconcile(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if len(p.calls) == before {
		t.Fatal("a due workspace was not checked")
	}
	if got := rowOf(t, db, w.ID).UpdatedAt; got != "marker" {
		t.Fatal("an unchanged workspace was written")
	}
}

func TestReconcileSkipsABusyWorkspace(t *testing.T) {
	app, ctx, db, w, _ := hookFixture(t)
	db.SetMaxOpenConns(1)
	release := app.lockWorkspace(w.ID) // a long export
	defer release()
	done := make(chan error, 2)
	go func() { done <- app.reconcile(context.Background(), ctx) }()
	go func() { done <- app.expire(context.Background(), ctx) }()
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a worker waits for the busy workspace")
		}
	}
}

func TestContainerModeHostLabelIsKept(t *testing.T) {
	if got := workspaceHostLabel(driverLocal, string(sandboxContainer), 0); got != "This container (own user)" {
		t.Fatal(got)
	}
	if got := workspaceHostLabel(driverLocal, string(sandboxBwrap), 0); got != "This machine (sandbox)" {
		t.Fatal(got)
	}
}

func TestHistoryOfLongDestroyedWorkspacesIsPruned(t *testing.T) {
	app, ctx, db, w, _ := hookFixture(t)
	startTestCommand(t, app, ctx, w, "c1", nil)
	cutoff := time.Now().UTC().AddDate(0, 0, -90)
	if err := pruneHistory(db, cutoff); err != nil || countEvents(t, db, "") == 0 {
		t.Fatalf("live history pruned (%v)", err)
	}
	_ = updateWorkspace(db, w.ID, map[string]any{"lifecycle_status": statusDestroyed, "destroyed_at": cutoff.Add(-time.Hour).Format(time.RFC3339)})
	if err := pruneHistory(db, cutoff); err != nil {
		t.Fatal(err)
	}
	if n := countEvents(t, db, ""); n != 0 {
		t.Fatalf("%d records left", n)
	}
	rowOf(t, db, w.ID)
}

func TestNullBodyIsAnEmptyObject(t *testing.T) {
	var args map[string]any
	if err := decodeBody(httptest.NewRequest(http.MethodPost, "/", strings.NewReader("null")), &args); err != nil || args == nil {
		t.Fatalf("args=%v err=%v", args, err)
	}
	args["ok"] = true
}

func TestSlowPreviewServerIsLive(t *testing.T) {
	a, ctx, c, w, p := previewFixture(t)
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { time.Sleep(1500 * time.Millisecond) }))
	defer slow.Close()
	if _, err := fmt.Sscanf(slow.URL, "http://127.0.0.1:%d", &p.port); err != nil {
		t.Fatal(err)
	}
	if _, err := a.toolPreviewStart(c, ctx, map[string]any{"workspace_id": w.ID, "argv": []string{"serve"}}); err != nil {
		t.Fatal(err)
	}
	preview, err := a.refreshPreview(ctx, w)
	if err != nil || preview.Status != "live" {
		t.Fatalf("slow server is %v, %v", preview, err)
	}
}

func TestPreviewExitCodeIsReadable(t *testing.T) {
	code := 7
	if got := previewExitText(ContainerExecution{Status: "failed", ExitCode: &code}); got != "preview exited (failed, exit code 7)" {
		t.Fatal(got)
	}
}

func TestLocalPreviewRefusesAPortInUse(t *testing.T) {
	a, ctx, _ := localWorkspaceFixture(t, true)
	call := agentContext("p", 5, "t1", "tc")
	w, err := a.createWorkspace(call, ctx, map[string]any{"name": "laptop", "driver": "local"}, false)
	if err != nil {
		t.Fatal(err)
	}
	other := httptest.NewServer(http.NotFoundHandler())
	defer other.Close()
	var port int
	_, _ = fmt.Sscanf(other.URL, "http://127.0.0.1:%d", &port)
	if _, err := a.toolPreviewStart(call, ctx, map[string]any{"workspace_id": w.ID, "argv": []any{"sleep", "1"}, "port": port}); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Fatalf("another service would be published: %v", err)
	}
}

func TestOutputCursorKeepsRepeatedLinesAndCharacters(t *testing.T) {
	read := func(output, cursor string, total int) (string, string, bool) {
		t.Helper()
		out, next, gap, err := incrementalCommandOutput("cmd_a", output, cursor, false, total)
		if err != nil {
			t.Fatal(err)
		}
		return out, next, gap
	}
	_, cursor, _ := read("ok\n", "", 3)
	if out, _, _ := read("ok\nok\nok\n", cursor, 9); out != "ok\nok\n" {
		t.Fatalf("repeated lines: %q", out)
	}
	// The window moved: old lines are gone from its start.
	_, cursor, _ = read("a\nok\nok\n", "", 100)
	if out, _, gap := read("ok\nok\nok\n", cursor, 103); out != "ok\n" || gap {
		t.Fatalf("moved window: %q gap=%v", out, gap)
	}
	if out, _, gap := read("ok\nok\nok\n", cursor, 400); out != "ok\nok\nok\n" || !gap {
		t.Fatalf("missed output: %q gap=%v", out, gap)
	}
	long := strings.Repeat("é<b>&</b>\"\\", 100)
	_, cursor, _ = read(long, "", len(long))
	if len(cursor) > 1024 {
		t.Fatalf("cursor is %d characters", len(cursor))
	}
	if out, _, _ := read(long+"x", cursor, len(long)+1); out != "x" {
		t.Fatalf("after non-ASCII: %q", out)
	}
	// Cursors from 0.13.x stay valid.
	old, _ := json.Marshal(map[string]any{"command_id": "cmd_a", "length": 2, "digest": sha256Hex([]byte("a\n")), "tail": "a\n"})
	if out, _, _ := read("a\nb\n", base64.RawURLEncoding.EncodeToString(old), 4); out != "b\n" {
		t.Fatalf("old cursor: %q", out)
	}
	if got := trimPartialRune("ab\xc3"); got != "ab" {
		t.Fatalf("partial character kept: %q", got)
	}
	if got := trimPartialRune("abé"); got != "abé" {
		t.Fatalf("whole character dropped: %q", got)
	}
}

func TestFileWriteStopsWhenTheCheckFails(t *testing.T) {
	platform := &platformStub{exportErr: errors.New("workload operation conflict")}
	app, ctx, w := newAgentWorkspace(t, platform, nil)
	if _, err := app.toolFileWrite(agentContext("p", 4, "thread", "w"), ctx, map[string]any{"workspace_id": w.ID, "path": "a.txt", "content": "x", "create_only": true}); err == nil {
		t.Fatal("wrote without knowing whether the file exists")
	}
	if countCalls(platform.calls, "containers_volume_import") != 0 {
		t.Fatal("file was replaced")
	}
	for text, missing := range map[string]bool{
		"docker run --rm alpine: exit status 1":                             true,
		"export remote volume archive: Process exited with status 1":        true,
		"export remote volume archive: remote command exited with status 1": true,
		"a/b: path not found":                     true,
		"docker run: source symlink rejected":     false,
		"docker run: exit status 125":             false,
		"export remote volume archive: timed out": false,
	} {
		if got := exportMissing(errors.New(text)); got != missing {
			t.Errorf("%q: missing=%v", text, got)
		}
	}
}

package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
	backends "github.com/apteva/apps/mcp/computer/internal/browser"
)

// One database serving two projects, as a global install does.
func globalInstallCtxs(t *testing.T) (base, a, b *sdk.AppCtx) {
	t.Helper()
	base = tk.NewAppCtx(t, "apteva.yaml")
	if base.CurrentProject() != "" {
		t.Fatalf("test install unexpectedly has project %q", base.CurrentProject())
	}
	return base, base.WithProject("proj-a"), base.WithProject("proj-b")
}

func createTestContext(t *testing.T, app *App, ctx *sdk.AppCtx, args map[string]any) *ComputerContext {
	t.Helper()
	out, err := app.toolContextCreate(ctx, args)
	if err != nil {
		t.Fatalf("create context %v: %v", args, err)
	}
	return out.(map[string]any)["context"].(*ComputerContext)
}

func TestGlobalInstallKeepsContextsInTheirProject(t *testing.T) {
	base, a, b := globalInstallCtxs(t)
	app := &App{reg: &registry{m: map[string]*session{}}}

	ctxA := createTestContext(t, app, a, map[string]any{"name": "Facebook", "backend": "local"})
	ctxB := createTestContext(t, app, b, map[string]any{"name": "Facebook", "backend": "local"})
	if ctxA.ProjectID != "proj-a" || ctxB.ProjectID != "proj-b" {
		t.Fatalf("browser contexts not stamped: a=%q b=%q", ctxA.ProjectID, ctxB.ProjectID)
	}
	if _, err := app.toolContextCreate(a, map[string]any{"name": "Facebook", "backend": "local"}); !errors.Is(err, errContextNameTaken) {
		t.Fatalf("duplicate name in one project = %v", err)
	}

	listed, err := app.toolContextList(a, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	rows := listed.(map[string]any)["contexts"].([]*ComputerContext)
	if len(rows) != 1 || rows[0].ID != ctxA.ID {
		t.Fatalf("project A list = %+v", rows)
	}
	noProject, err := app.toolContextList(base, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if rows := noProject.(map[string]any)["contexts"].([]*ComputerContext); len(rows) != 0 {
		t.Fatalf("call without a project sees project rows: %+v", rows)
	}

	got, err := app.toolContextGet(a, map[string]any{"name": "Facebook", "backend": "local"})
	if err != nil || got.(map[string]any)["context"].(*ComputerContext).ID != ctxA.ID {
		t.Fatalf("get by name = %#v, %v", got, err)
	}
	got, err = app.toolContextGet(a, map[string]any{"name": "Facebook"})
	if err != nil || got.(map[string]any)["context"].(*ComputerContext).ID != ctxA.ID {
		t.Fatalf("get by name without backend = %#v, %v", got, err)
	}
	if got, err := app.toolContextGet(a, map[string]any{"id": ctxB.ID}); err != nil || got.(map[string]any)["found"] != false {
		t.Fatalf("get other project's id = %#v, %v", got, err)
	}
	if _, err := app.toolContextUpdate(a, map[string]any{"id": ctxB.ID, "name": "Mine"}); !errors.Is(err, errContextNotFound) {
		t.Fatalf("update other project's id = %v", err)
	}
	if _, err := app.toolContextDelete(a, map[string]any{"id": ctxB.ID}); !errors.Is(err, errContextNotFound) {
		t.Fatalf("delete other project's id = %v", err)
	}
	if rec, err := dbGetContext(a.AppDB(), ctxB.ID); err != nil || rec.Name != "Facebook" {
		t.Fatalf("project B context changed: %+v, %v", rec, err)
	}

	// Provider ids stay unique install-wide, without naming the other project.
	createTestContext(t, app, a, map[string]any{"name": "Shop", "backend": "browserbase", "provider_context_id": "bb-shared", "auto_create_provider": false})
	_, err = app.toolContextCreate(b, map[string]any{"name": "Shop", "backend": "browserbase", "provider_context_id": "bb-shared", "auto_create_provider": false})
	if !errors.Is(err, errProviderContextTaken) || strings.Contains(err.Error(), "proj-a") {
		t.Fatalf("provider id clash = %v", err)
	}
}

func TestGlobalInstallKeepsSessionsInTheirProject(t *testing.T) {
	previousBackend, previousGlobal := newBackend, globalCtx
	t.Cleanup(func() { newBackend, globalCtx = previousBackend, previousGlobal })
	base, a, b := globalInstallCtxs(t)
	globalCtx = base
	app := &App{reg: &registry{m: map[string]*session{}}}
	newBackend = func(backends.Config) (backends.Computer, error) {
		return &historyFakeComp{sessionID: "provider-a", url: "https://a.test/"}, nil
	}

	opened, err := app.toolBrowserSession(a, map[string]any{
		"action": "open", "backend": "browserbase", "url": "https://a.test/",
		"context_name": "Facebook", "provider_context_id": "bb-a", "auto_create_context": true,
	})
	if err != nil {
		t.Fatalf("open in A: %v", err)
	}
	id := opened.(map[string]any)["session_id"].(string)
	rec, err := dbGetContextByProviderID(a.AppDB(), "browserbase", "bb-a")
	if err != nil || rec.ProjectID != "proj-a" {
		t.Fatalf("auto-created context = %+v, %v", rec, err)
	}
	if row, err := dbGetSessionMetadata(a.AppDB(), id); err != nil || row.ProjectID != "proj-a" {
		t.Fatalf("browser session not stamped: %+v, %v", row, err)
	}

	for name, args := range map[string]map[string]any{
		"context id":   {"action": "open", "backend": "browserbase", "url": "https://b.test/", "context_id": rec.ID, "auto_create_context": false},
		"provider id":  {"action": "open", "backend": "browserbase", "url": "https://b.test/", "provider_context_id": "bb-a"},
		"context name": {"action": "open", "backend": "browserbase", "url": "https://b.test/", "context_name": "Facebook", "auto_create_context": false},
	} {
		out, err := app.toolBrowserSession(b, args)
		if err == nil {
			if m, ok := out.(map[string]any); ok && m["app_context_id"] == rec.ID {
				t.Fatalf("project B opened A's context by %s", name)
			}
			if m, ok := out.(map[string]any); ok {
				_, _ = app.toolBrowserClose(b, map[string]any{"session_id": m["session_id"]})
			}
			continue
		}
		if name != "context name" && !errors.Is(err, errContextNotFound) {
			t.Fatalf("project B open by %s = %v", name, err)
		}
	}

	listB, err := app.toolBrowserSession(b, map[string]any{"action": "list"})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range listB.(map[string]any)["sessions"].([]sessionInfo) {
		if row.SessionID == id {
			t.Fatal("project B lists A's active session")
		}
	}
	if _, err := app.toolBrowserSession(b, map[string]any{"action": "status", "session_id": id}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("B status of A's session = %v", err)
	}
	if _, err := app.toolBrowserRecording(b, map[string]any{"session_id": id}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("B recording of A's session = %v", err)
	}
	callCtx := sdk.WithCaller(context.Background(), &sdk.Caller{ProjectID: "proj-b", AgentID: 7})
	if _, err := app.toolBrowserDownload(callCtx, b, map[string]any{"action": "list", "session_id": id}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("B downloads of A's session = %v", err)
	}
	if _, err := app.toolBrowserClose(b, map[string]any{"session_id": id}); err == nil {
		t.Fatal("project B closed A's session")
	}

	if _, err := app.toolBrowserClose(a, map[string]any{"session_id": id}); err != nil {
		t.Fatalf("close in A: %v", err)
	}
	for _, c := range []struct {
		ctx  *sdk.AppCtx
		want int
	}{{a, 1}, {b, 0}, {base, 0}} {
		rows, err := app.listUISessionsPage(c.ctx, 50, 0)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, row := range rows {
			if row.SessionID == id {
				n++
			}
		}
		if n != c.want {
			t.Fatalf("history for %q has A's session %d times, want %d", c.ctx.CurrentProject(), n, c.want)
		}
	}
	if _, err := app.toolBrowserRecording(a, map[string]any{"session_id": id}); err != nil && strings.Contains(err.Error(), "not found") {
		t.Fatalf("A recording of its own session = %v", err)
	}
}

func TestStartupClaimGivesUnscopedRowsToTheInstallProject(t *testing.T) {
	base, projectInstall, other := globalInstallCtxs(t)
	db := base.AppDB()
	legacy, err := dbCreateContext(db, contextCreateInput{Name: "Facebook", Backend: "local", ProviderContextID: "p-1"})
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	if err := dbPutSession(db, &ComputerSession{ID: "br_legacy", Backend: "local", Status: "closed", OpenedAt: stamp, UpdatedAt: stamp}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO computer_provider_leases(session_id,backend,provider_id) VALUES('br_legacy','local','p-1')`); err != nil {
		t.Fatal(err)
	}

	// A global install has no project of its own and never claims.
	if err := claimUnscopedRows(base); err != nil {
		t.Fatal(err)
	}
	if rec, _ := dbGetContext(db, legacy.ID); rec.ProjectID != "" {
		t.Fatalf("global install claimed a row for %q", rec.ProjectID)
	}

	if err := claimUnscopedRows(projectInstall); err != nil {
		t.Fatal(err)
	}
	var leaseProject string
	if err := db.QueryRow(`SELECT project_id FROM computer_provider_leases WHERE session_id='br_legacy'`).Scan(&leaseProject); err != nil {
		t.Fatal(err)
	}
	rec, _ := dbGetContext(db, legacy.ID)
	row, _ := dbGetSessionMetadata(db, "br_legacy")
	if rec.ProjectID != "proj-a" || row.ProjectID != "proj-a" || leaseProject != "proj-a" {
		t.Fatalf("claim = context %q, session %q, lease %q", rec.ProjectID, row.ProjectID, leaseProject)
	}
	again, err := claimRowsForProject(db, "proj-a")
	if err != nil {
		t.Fatal(err)
	}
	for table, n := range again {
		if n != 0 {
			t.Fatalf("second claim changed %d rows in %s", n, table)
		}
	}

	// After the move to global, only the original project sees its rows.
	if !contextVisible(projectInstall, rec) || contextVisible(other, rec) || contextVisible(base, rec) {
		t.Fatal("claimed context visible outside its project")
	}
	if !projectVisible(projectInstall, row.ProjectID) || projectVisible(other, row.ProjectID) || projectVisible(base, row.ProjectID) {
		t.Fatal("claimed session visible outside its project")
	}
}

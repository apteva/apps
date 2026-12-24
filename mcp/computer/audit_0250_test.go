package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tk "github.com/apteva/app-sdk/testkit"
	backends "github.com/apteva/apps/mcp/computer/internal/browser"
)

type extractComp struct{ historyFakeComp }

func (*extractComp) ExtractDOM(backends.ExtractOptions) (backends.ExtractResult, error) {
	return backends.ExtractResult{URL: "https://a.test/", Text: "private to A", Rendered: true}, nil
}

type leaseComp struct {
	historyFakeComp
	expires time.Time
}

func (c *leaseComp) ProviderSessionState(context.Context) (backends.ProviderSessionState, error) {
	return backends.ProviderSessionState{Status: "active", ExpiresAt: c.expires.UTC().Format(time.RFC3339)}, nil
}

func scopedTestSession(project, backend string, comp backends.Computer) *session {
	return &session{comp: comp, backend: backend, projectID: project, openedAt: time.Now(), lastUsed: time.Now()}
}

func testApp(sessions map[string]*session) *App {
	return &App{reg: &registry{m: sessions}}
}

func TestExtractStaysInItsProject(t *testing.T) {
	_, a, b := globalInstallCtxs(t)
	app := testApp(map[string]*session{"br_a": scopedTestSession("proj-a", "local", &extractComp{})})
	if out, err := app.toolBrowserExtract(b, map[string]any{"session_id": "br_a"}); err == nil {
		t.Fatalf("project B read project A's page: %v", out)
	} else if !strings.Contains(err.Error(), "not found") {
		t.Fatalf("error reveals more than an unknown session: %v", err)
	}
	out, err := app.toolBrowserExtract(a, map[string]any{"session_id": "br_a"})
	if err != nil || out.(map[string]any)["text"] != "private to A" {
		t.Fatalf("owner extract = %v, %v", out, err)
	}
}

func TestListDoesNotWaitForBusySessions(t *testing.T) {
	_, a, b := globalInstallCtxs(t)
	busy := scopedTestSession("proj-a", "local", &historyFakeComp{url: "https://a.test/"})
	app := testApp(map[string]*session{"br_a": busy, "br_b": scopedTestSession("proj-b", "local", &historyFakeComp{})})
	app.sessionInfo("br_a", busy)
	busy.actionMu.Lock()
	defer busy.actionMu.Unlock()

	start := time.Now()
	rows := app.listProjectSessions(b)
	if wait := time.Since(start); len(rows) != 1 || rows[0].SessionID != "br_b" || rows[0].Busy || wait >= sessionSnapshotLockWait {
		t.Fatalf("project B list = %+v after %v", rows, wait)
	}
	start = time.Now()
	rows = app.listProjectSessions(a)
	if len(rows) != 1 || !rows[0].Busy || rows[0].CurrentURL != "https://a.test/" {
		t.Fatalf("busy session row = %+v", rows)
	}
	if wait := time.Since(start); wait > 5*time.Second {
		t.Fatalf("list waited %v on a running action", wait)
	}
	never := scopedTestSession("proj-a", "local", nil)
	if info := never.busyInfo("br_new"); info.SessionID != "br_new" || !info.Busy || info.Status != "active" {
		t.Fatalf("busy session with no snapshot = %+v", info)
	}
}

func TestReaperKeepsSessionsInUse(t *testing.T) {
	old := time.Now().Add(-2 * time.Hour)
	phone := func(expires time.Time) *session {
		s := scopedTestSession("p", "mobile", &leaseComp{expires: expires})
		s.timeout, s.openedAt = 900, old
		return s
	}
	busy := scopedTestSession("p", "local", &historyFakeComp{})
	busy.lastUsed = old
	busy.actionMu.Lock()
	idle := scopedTestSession("p", "local", &historyFakeComp{})
	idle.lastUsed = old
	r := &registry{m: map[string]*session{
		"renewed": phone(time.Now().Add(10 * time.Minute)), "ended": phone(time.Now().Add(-time.Minute)),
		"busy": busy, "idle": idle,
	}}
	done := make(chan []string, 1)
	go func() { done <- r.reapIdle(30 * time.Minute) }()
	select {
	case got := <-done:
		reaped := map[string]bool{}
		for _, id := range got {
			reaped[id] = true
		}
		if len(got) != 2 || !reaped["ended"] || !reaped["idle"] {
			t.Fatalf("reaped %v, want the ended lease and the idle session", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("one running action stalled the reaper")
	}
	busy.actionMu.Unlock()
}

func TestReapedEventCarriesItsProject(t *testing.T) {
	rec := tk.NewEmitRecorder()
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithEmitter(rec))
	s := scopedTestSession("proj-a", "local", &historyFakeComp{})
	s.lastUsed = time.Now().Add(-2 * time.Hour)
	testApp(map[string]*session{"br_a": s}).reapIdleSessions(ctx, 30*time.Minute)
	assertLastEventProject(t, rec, "session.reaped", "proj-a")
}

func TestCloseKeepsBusySessionVisible(t *testing.T) {
	_, a, _ := globalInstallCtxs(t)
	s := scopedTestSession("proj-a", "local", &historyFakeComp{})
	app := testApp(map[string]*session{"br_a": s})
	s.actionMu.Lock()
	callCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if out, err := app.closeSession(callCtx, a, map[string]any{"session_id": "br_a"}); err == nil {
		t.Fatalf("close of a busy session returned %v", out)
	}
	if _, ok := app.reg.peek("br_a"); !ok {
		t.Fatal("abandoned close lost the session")
	}
	s.actionMu.Unlock()
	closed := 0
	results := make(chan any, 2)
	for range 2 {
		go func() {
			out, _ := app.toolBrowserClose(a, map[string]any{"session_id": "br_a"})
			results <- out
		}()
	}
	for range 2 {
		if out, ok := (<-results).(map[string]any); ok && out["closed"] == true {
			closed++
		}
	}
	if closed != 1 {
		t.Fatalf("two concurrent closes reported %d closes, want 1", closed)
	}
}

func TestActionEventsOmitTypedValues(t *testing.T) {
	rec := tk.NewEmitRecorder()
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithEmitter(rec))
	s := scopedTestSession("p", "local", &historyFakeComp{})
	app := testApp(map[string]*session{"br": s})
	for _, act := range []backends.Action{
		{Type: "type", Text: "hunter2"}, {Type: "set_text", Text: "hunter2"}, {Type: "set_text", Value: "hunter2"},
		{Type: "set_temporal", Value: "hunter2"}, {Type: "select_option", Text: "hunter2"},
		{Type: "select_option", Texts: []string{"hunter2"}, Values: []string{"hunter2"}},
	} {
		payload := app.sessionActionPayload("br", s, act, nil)
		for _, key := range privateActionKeys {
			payload[key] = "hunter2"
		}
		emitEvent(ctx, "session.action", payload)
		event, _ := json.Marshal(lastEventData(t, rec, "session.action"))
		if strings.Contains(string(event), "hunter2") {
			t.Fatalf("%s event contains the typed value: %s", act.Type, event)
		}
		if payload["value"] != "hunter2" {
			t.Fatal("redaction changed the caller's own result")
		}
	}
}

func TestViewsDoNotQueueBehindActions(t *testing.T) {
	s := scopedTestSession("", "local", &historyFakeComp{url: "https://a.test/"})
	app := testApp(map[string]*session{"br_a": s})
	s.actionMu.Lock()
	defer s.actionMu.Unlock()
	for path, handler := range map[string]http.HandlerFunc{
		"/sessions/br_a/presentation": app.handleSessionPresentation, "/sessions/br_a/stream": app.handleSessionStream,
	} {
		w := httptest.NewRecorder()
		start := time.Now()
		handler(w, httptest.NewRequest("GET", path, nil))
		if w.Code != http.StatusOK || time.Since(start) > 5*time.Second {
			t.Fatalf("%s: HTTP %d after %v: %s", path, w.Code, time.Since(start), w.Body)
		}
	}
	// A screenshot needs the browser, but stops waiting when the viewer leaves.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() {
		app.handleSessionScreenshot(httptest.NewRecorder(), httptest.NewRequest("GET", "/sessions/br_a/screenshot", nil).WithContext(ctx))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("abandoned screenshot request still waits")
	}
}

func TestHistoryPageUsesProjectIndex(t *testing.T) {
	db := tk.NewAppCtx(t, "apteva.yaml").AppDB()
	rows, err := db.Query(`EXPLAIN QUERY PLAN SELECT id FROM computer_sessions
		WHERE status <> 'active' AND project_id = ? ORDER BY opened_at DESC, id DESC LIMIT 21 OFFSET 0`, "p")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	plan := ""
	for rows.Next() {
		var a, b, c int
		var detail string
		if err := rows.Scan(&a, &b, &c, &detail); err != nil {
			t.Fatal(err)
		}
		plan += fmt.Sprintln(detail)
	}
	if !strings.Contains(plan, "idx_computer_sessions_project_opened") || strings.Contains(plan, "TEMP B-TREE") {
		t.Fatalf("history page sorts the table:\n%s", plan)
	}
}

func TestShutdownEventsCarryTheirProject(t *testing.T) {
	rec := tk.NewEmitRecorder()
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithEmitter(rec))
	app := testApp(map[string]*session{"br": scopedTestSession("p", "local", &historyFakeComp{})})
	if err := app.OnUnmount(ctx); err != nil {
		t.Fatal(err)
	}
	for _, event := range rec.Events() {
		if event.Topic == "session.closed" && event.ProjectID == "p" {
			return
		}
	}
	t.Fatal("no session.closed event for the session's project")
}

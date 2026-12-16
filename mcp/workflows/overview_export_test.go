package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

func overviewRequest(t *testing.T, want int, change func(*http.Request)) *sdk.AutomationOverview {
	t.Helper()
	r := httptest.NewRequest("GET", "/exports/overview", nil)
	r.Header.Set("Authorization", "Bearer test-token")
	r.Header.Set("X-Apteva-Project-ID", testProj)
	r.Header.Set("X-User-ID", "7")
	r.Header.Set("X-Apteva-Operator-ID", "7")
	if change != nil {
		change(r)
	}
	w := httptest.NewRecorder()
	mux := http.NewServeMux()
	for _, route := range (&App{}).HTTPRoutes() {
		mux.HandleFunc(route.Pattern, route.Handler)
	}
	mux.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("overview returned %d, want %d: %.300s", w.Code, want, w.Body.String())
	}
	if want != 200 {
		return nil
	}
	if w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "private-") {
		t.Fatal("cacheable or sensitive overview")
	}
	value, err := sdk.ParseAppExport(w.Body.Bytes(), sdk.SummaryExportContract)
	if err != nil {
		t.Fatal(err)
	}
	summary := value.(*sdk.SummaryExport)
	o := summary.Automation
	if o == nil || o.Rows == nil || fmt.Sprint(summary.Sections[0].Metrics[0].Value) != fmt.Sprint(o.Enabled) {
		t.Fatalf("bad summary: %+v", summary)
	}
	return o
}

func TestAutomationOverviewAccess(t *testing.T) {
	app, _ := newStageCtx(t)
	workflowHTTP(t, app)
	overviewRequest(t, 401, func(r *http.Request) { r.Header.Del("Authorization") })
	overviewRequest(t, 405, func(r *http.Request) { r.Method = "POST" })
	for k, v := range map[string]string{
		"X-Apteva-Project-ID": "", "X-User-ID": "0", "X-Apteva-Operator-ID": "8",
		"X-Apteva-Issuer-Install-ID": "1", "X-Apteva-Issuer-App": "other", "X-Apteva-Caller-Agent": "1",
	} {
		overviewRequest(t, 403, func(r *http.Request) { r.Header.Set(k, v) })
	}
	overviewRequest(t, 403, func(r *http.Request) { r.Header.Set("X-Apteva-Project-ID", "another") })
	overviewRequest(t, 403, func(r *http.Request) { r.URL.RawQuery = "project_id=" + testProj + "&project_id=another" })
	overviewRequest(t, 403, func(r *http.Request) { r.URL.RawQuery = "scope=global" })
	o := overviewRequest(t, 200, func(r *http.Request) {
		r.Header.Del("X-Apteva-Operator-ID")
		r.Header.Set(sdk.HeaderBoundCallerInstallID, "2")
		r.Header.Set(sdk.HeaderBoundCallerAppName, "reports")
	})
	if o.Enabled != 0 || len(o.Rows) != 0 {
		t.Fatal(o)
	}
}

func TestAutomationOverviewVersionsAndScope(t *testing.T) {
	t.Setenv("APTEVA_PROJECT_ID", "")
	t.Setenv("APTEVA_APP_TOKEN", "test-token")
	app := tk.NewAppCtx(t, "apteva.yaml", tk.WithEmitter(tk.NewEmitRecorder()))
	workflowHTTP(t, app)
	db := app.AppDB()
	for _, other := range []struct{ pid, status string }{{"other", "active"}, {testProj, "disabled"}} {
		if _, err := dbCreateWorkflow(db, other.pid, &Workflow{Name: "private-hidden", Source: stagedEventV1, Status: other.status}); err != nil {
			t.Fatal(err)
		}
	}
	wf := createWF(t, app, "staged", stagedEventV1)
	wf = updateWF(t, app, wf, `name: staged
trigger: {kind: http}
steps:
 - {id: task, kind: app, app: tasks, tool: private-tool, input: {key: private-secret}}
 - {id: send, kind: integration, connection_id: 7, tool: private-send}
 - {id: external, kind: http, url: 'https://private-url.invalid'}
 - {id: local, kind: http, app: bookings, path: /private-path}
 - {id: finish, kind: function, name: private-function}
`)
	set := func(name string, v int, status string) {
		t.Helper()
		if _, _, err := stageSet(app, "workflow", wf.Name, "stage", name, "version", float64(v), "status", status, "vars", map[string]any{"url": "private-stage"}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() sdk.AutomationRow {
		t.Helper()
		o := overviewRequest(t, 200, nil)
		if o.Enabled != 1 || len(o.Rows) != 1 || o.Rows[0].Name != "staged" || o.Rows[0].ID != fmt.Sprint(wf.ID) {
			t.Fatal(o)
		}
		return o.Rows[0]
	}
	set("production", 1, "active")
	set("preview", 2, "active")
	if r := read(); r.Running || r.Trigger != "event" || len(r.Steps) != 1 || r.Steps[0].ID != "out" {
		t.Fatal(r)
	}
	set("production", 1, "paused")
	if r := read(); r.Trigger != "http" || len(r.Steps) != 5 || r.Steps[0].App != "tasks" || r.Steps[1].ConnectionID != 7 || r.Steps[2].App != "" || r.Steps[3].App != "bookings" || r.Steps[4].App != "functions" {
		t.Fatal(r)
	}
	insert := func(version int, step string) int64 {
		id, err := dbInsertRun(db, testProj, &Run{WorkflowID: wf.ID, WorkflowName: wf.Name, WorkflowVersion: version, CurrentStepID: step, Status: "running", StageVarsJSON: "private-vars", InputJSON: "private-input"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	older := insert(2, "send")
	newer := insert(1, "out")
	for _, id := range []int64{older, newer} {
		r := read()
		if !r.Running || r.RunID != fmt.Sprint(newer) || r.Trigger != "event" || r.CurrentStep != "out" || len(r.Steps) != 1 {
			t.Fatal(r)
		}
		if err := dbUpdateRunState(db, testProj, id, "failed", "", "private-error", true); err != nil {
			t.Fatal(err)
		}
	}
	if r := read(); r.Running || r.CurrentStep != "" || r.RunID != "" || r.Trigger != "http" {
		t.Fatal(r)
	}
}

func assertWorkflowActivity(t *testing.T, rec *tk.EmitRecorder, want string) {
	t.Helper()
	m := (&App{}).Manifest()
	var actions []string
	for _, e := range rec.Events() {
		data, err := json.Marshal(e.Data)
		if err != nil {
			t.Fatal(err)
		}
		projected, err := m.Provides.ProjectActivity(m.Name, e.Topic, data)
		if err != nil {
			t.Fatal(err)
		}
		if projected == nil {
			continue
		}
		w := projected.Metadata.Workflow
		if e.ProjectID != testProj || w == nil || w.WorkflowID != "1" || w.RunID != "1" || projected.Type != "workflow."+w.Action {
			t.Fatalf("bad activity %+v, %+v", e, w)
		}
		out, _ := json.Marshal(projected)
		if strings.Contains(string(out), "private-") {
			t.Fatal("sensitive activity")
		}
		actions = append(actions, strings.TrimSpace(w.Action+" "+w.StepID))
	}
	if got := strings.Join(actions, ", "); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestAutomationActivityBranchAndRetry(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("fail=%t", fail), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 || fail {
					w.WriteHeader(503)
				}
				fmt.Fprint(w, "private-output")
			}))
			defer server.Close()
			app, rec := newStageCtx(t)
			workflowHTTP(t, app)
			wf := createWF(t, app, "test", `name: test
steps:
 - {id: gate, kind: branch, when: "input.go == true", else: {goto: send}}
 - {id: skip, kind: emit, topic: skipped}
 - {id: send, kind: http, url: '`+server.URL+`/private-path', retry: {max: 1}}
`)
			run, err := RunWorkflow(context.Background(), app, testProj, wf, map[string]any{"go": false, "key": "private-input"}, runOptions{})
			if err != nil || calls.Load() != 2 {
				t.Fatal(run, err)
			}
			want := "started, step_started gate, step_completed gate, step_started send, step_started send, "
			if fail {
				want += "step_failed send, failed"
			} else {
				want += "step_completed send, completed"
			}
			assertWorkflowActivity(t, rec, want)
			if r := overviewRequest(t, 200, nil).Rows[0]; r.Running || len(r.Steps) != 3 || r.Steps[0].Kind != "branch" {
				t.Fatal(r)
			}
		})
	}
}

func TestAutomationOverviewLimits(t *testing.T) {
	app, _ := newStageCtx(t)
	workflowHTTP(t, app)
	db := app.AppDB()
	n := sdk.AppExportMaxItems + 1
	if _, err := db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?)
 INSERT INTO workflows(id,project_id,name,source_kind,source_hash,status)
 SELECT i,?,'wf-'||i,'repo','x','active' FROM n`, n, testProj); err != nil {
		t.Fatal(err)
	}
	def := WorkflowDef{Name: "test"}
	for i := 1; i <= n; i++ {
		def.Steps = append(def.Steps, StepDef{ID: fmt.Sprintf("step-%055d", i), Kind: "app", App: strings.Repeat("a", 60), Tool: "x"})
	}
	last := def.Steps[n-1].ID
	if _, err := dbInsertRun(db, testProj, &Run{WorkflowID: int64(n), WorkflowName: fmt.Sprintf("wf-%d", n), WorkflowVersion: 1, CurrentStepID: last, Status: "running"}); err != nil {
		t.Fatal(err)
	}
	// An old repository workflow may have no frozen source.
	o := overviewRequest(t, 200, nil)
	if o.Enabled != n || len(o.Rows) != sdk.AppExportMaxItems || o.Rows[0].CurrentStep != last || len(o.Rows[0].Steps) != 1 || len(o.Rows[1].Steps) != 0 {
		t.Fatal("missing snapshot fallback or ordering")
	}
	source, err := json.Marshal(def)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO workflow_versions(workflow_id,version,source,source_hash) SELECT id,1,?,'x' FROM workflows`, string(source)); err != nil {
		t.Fatal(err)
	}
	o = overviewRequest(t, 200, nil)
	if o.Enabled != n || len(o.Rows) == 0 || len(o.Rows) >= sdk.AppExportMaxItems {
		t.Fatal("byte limit or enabled total", len(o.Rows), o.Enabled)
	}
	r := o.Rows[0]
	if r.CurrentStep != last || len(r.Steps) != sdk.AppExportMaxItems || r.Steps[len(r.Steps)-1].ID != last {
		t.Fatal("current step missing", len(r.Steps))
	}
}

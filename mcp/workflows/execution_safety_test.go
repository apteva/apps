package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

func TestTransitionValidation(t *testing.T) {
	for _, step := range []string{
		"kind: branch, when: 'false', else: {}",
		"kind: branch, when: 'false', else: {goto: first}",
		"kind: branch, when: 'false', else: {fail: true, end: true}",
		"kind: branch, when: 'input.a =='",
		"kind: emit, topic: t, on_error: {goto: ''}",
		"kind: emit, topic: t, on_error: {goto: later, fail: true}",
		"kind: emit, topic: t, on_error: {end: false}",
		"kind: emit, topic: t, else: {end: true}",
	} {
		src := "name: test\nsteps:\n - {id: first, " + step + "}\n - {id: later, kind: emit, topic: next}\n"
		if _, err := ParseDefinition([]byte(src)); err == nil {
			t.Errorf("accepted %s", step)
		}
	}
}

func TestRunBoundsCycle(t *testing.T) {
	app := newRunCtx(t, nil)
	wf := mustCreateWorkflow(t, app, `name: cycle
steps:
 - {id: start, kind: branch, when: 'true'}
 - {id: again, kind: branch, when: 'false', else: {goto: start}}
`)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r, err := RunWorkflow(ctx, app, testProj, wf, nil, runOptions{})
	if err != nil || r.Status != "failed" || !strings.Contains(r.Error, "step visits") || len(r.Steps) != maxStepVisits {
		t.Fatalf("cycle did not terminate at visit limit: %v / %v", r, err)
	}
}

type runResult struct {
	run *Run
	err error
}

func startTestRun(app *sdk.AppCtx, wf *Workflow) <-chan runResult {
	done := make(chan runResult, 1)
	go func() {
		r, err := RunWorkflow(context.Background(), app, testProj, wf, nil, runOptions{triggerKind: "manual"})
		done <- runResult{r, err}
	}()
	return done
}
func awaitTestRun(t *testing.T, done <-chan runResult) *Run {
	t.Helper()
	select {
	case result := <-done:
		if result.err != nil || result.run == nil {
			t.Fatalf("run error %v", result.err)
		}
		return result.run
	case <-time.After(4 * time.Second):
		t.Fatal("run did not stop")
	}
	return nil
}

func TestCancelDuringRetryBackoff(t *testing.T) {
	p := &stubPlatform{results: map[string]any{"functions:functions_invoke": map[string]any{"status": "error", "error": "unavailable"}}}
	app := newRunCtx(t, p)
	wf := mustCreateWorkflow(t, app, `name: retry
steps:
 - {id: send, kind: function, name: send, retry: {max: 2, backoff_seconds: 30}}
`)
	done := startTestRun(app, wf)
	var id int64
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if app.AppDB().QueryRow("SELECT run_id FROM workflow_step_executions").Scan(&id) == nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if id == 0 {
		t.Fatal("no attempt recorded")
	}
	if ok, err := requestRunCancellation(app.AppDB(), testProj, id); err != nil || !ok {
		t.Fatalf("cancel: %v %v", ok, err)
	}
	r := awaitTestRun(t, done)
	if r.Status != "cancelled" || len(p.calls) != 1 || len(r.Steps) != 1 {
		t.Fatalf("calls=%d run=%+v", len(p.calls), r)
	}
	if _, err := requestRunCancellation(app.AppDB(), testProj, id); err == nil {
		t.Error("cancelled a terminal run")
	}
}

// Simulate a provider that needs time to acknowledge cancellation.
type waitingPlatform struct {
	stubPlatform
	started chan struct{}
	stopped chan struct{}
	release chan struct{}
}

func (p *waitingPlatform) wait(ctx context.Context) error {
	close(p.started)
	select {
	case <-ctx.Done():
	case <-p.release:
		return errors.New("test released early")
	}
	close(p.stopped)
	<-p.release
	return ctx.Err()
}
func (p *waitingPlatform) CallAppResultContext(ctx context.Context, _ string, _ string, _ map[string]any, _ any) error {
	return p.wait(ctx)
}
func (p *waitingPlatform) ExecuteIntegrationToolContext(ctx context.Context, _ int64, _ string, _ map[string]any) (*sdk.ExecuteResult, error) {
	return nil, p.wait(ctx)
}

func waitSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for signal")
	}
}

func TestCancelAndDeleteDuringProviderCall(t *testing.T) {
	t.Setenv("APTEVA_APP_TOKEN", "test-token")
	for _, step := range []string{"kind: function, name: send", "kind: app, app: tasks, tool: add", "kind: integration, connection_id: 7, tool: send"} {
		t.Run(step, func(t *testing.T) {
			p := &waitingPlatform{started: make(chan struct{}), stopped: make(chan struct{}), release: make(chan struct{})}
			defer func() {
				select {
				case <-p.release:
				default:
					close(p.release)
				}
			}()
			rec := tk.NewEmitRecorder()
			app := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProj), tk.WithPlatform(p), tk.WithEmitter(rec))
			serve := workflowHTTP(t, app)
			wf := createWF(t, app, "job", "name: job\nsteps:\n - {id: call, "+step+", retry: {max: 1}}\n - {id: next, kind: emit, topic: after}\n")
			done := startTestRun(app, wf)
			waitSignal(t, p.started)
			checkRunning := func() {
				t.Helper()
				row := overviewRequest(t, 200, nil).Rows[0]
				if !row.Running || row.RunID != "1" || row.CurrentStep != "call" {
					t.Fatal(row)
				}
				assertWorkflowActivity(t, rec, "started, step_started call")
			}
			checkRunning()
			serve("DELETE", "/workflows/1", "", 409)
			serve("POST", "/runs/1/cancel", "", 200)
			waitSignal(t, p.stopped)
			checkRunning()
			status := serve("GET", "/runs/1", "", 200)
			if !strings.Contains(status, `"status":"cancelling"`) {
				t.Fatal(status)
			}
			serve("DELETE", "/workflows/1", "", 409)
			close(p.release)
			r := awaitTestRun(t, done)
			if r.Status != "cancelled" || len(r.Steps) != 1 || len(rec.EventsByTopic("after")) != 0 {
				t.Fatalf("run %+v", r)
			}
			assertWorkflowActivity(t, rec, "started, step_started call, cancelled")
			if row := overviewRequest(t, 200, nil).Rows[0]; row.Running || row.RunID != "" || row.CurrentStep != "" {
				t.Fatal(row)
			}
			serve("DELETE", "/workflows/1", "", 200)
			serve("GET", "/runs/1", "", 404)
			if _, err := RunWorkflow(context.Background(), app, testProj, wf, nil, runOptions{}); err == nil {
				t.Error("started deleted workflow")
			}
		})
	}
}

func TestMCPDeadlineStopsStep(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer s.Close()
	app, rec := newStageCtx(t)
	wf := createWF(t, app, "slow", "name: slow\nsteps:\n - {id: wait, kind: http, url: '"+s.URL+"'}\n - {id: next, kind: emit, topic: after}")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	out, err := (&App{}).toolRunContext(ctx, app, pargs("name", wf.Name))
	if err != nil {
		t.Fatal(err)
	}
	r := out.(map[string]any)["run"].(*Run)
	if r.Status != "failed" || !strings.Contains(r.Error, "deadline") || len(r.Steps) != 1 || r.Steps[0].DurationMS <= 0 || len(rec.EventsByTopic("after")) != 0 {
		t.Fatalf("run %+v", r)
	}
	assertWorkflowActivity(t, rec, "started, step_started wait, step_failed wait, failed")
}

func TestMissingFinalRunReturnsError(t *testing.T) {
	app := newRunCtx(t, nil)
	wf := mustCreateWorkflow(t, app, validYAML)
	_, err := app.AppDB().Exec(`CREATE TRIGGER remove_finished AFTER UPDATE OF status ON workflow_runs WHEN NEW.status='completed' BEGIN DELETE FROM workflow_runs WHERE id=NEW.id; END`)
	if err != nil {
		t.Fatal(err)
	}
	r, err := RunWorkflow(context.Background(), app, testProj, wf, map[string]any{"go": true}, runOptions{})
	if err == nil || r != nil {
		t.Fatalf("missing row: %v / %v", r, err)
	}
}

const replaySource = `name: example
steps:
 - {id: first, kind: emit, topic: original, input: '{{ input }}'}
 - {id: second, kind: emit, topic: result, input: '{{ steps.first.data }}'}
`

func TestReplayGuardrails(t *testing.T) {
	app, rec := newStageCtx(t)
	wf := createWF(t, app, "example", replaySource)
	run := func(input any) *Run {
		r, e := RunWorkflow(context.Background(), app, testProj, wf, input, runOptions{})
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	big := run(strings.Repeat("x", maxInputJSON+1))
	r := run(map[string]any{"ok": true})
	wf = updateWF(t, app, wf, strings.Replace(replaySource, "original", "edited", 1))
	rec.Reset()
	for _, from := range []string{"", "second"} {
		again, e := replayWorkflowRun(context.Background(), app, testProj, r.ID, from)
		if e != nil || again.WorkflowVersion != 1 || again.Steps[1].OutputJSON != r.Steps[1].OutputJSON {
			t.Fatalf("replay %+v: %v", again, e)
		}
	}
	if len(rec.EventsByTopic("original")) != 1 || len(rec.EventsByTopic("edited")) != 0 {
		t.Fatal("wrong version or repeated effect")
	}
	rec.Reset()
	reject := func(id int64, from string) {
		t.Helper()
		if _, e := replayWorkflowRun(context.Background(), app, testProj, id, from); e == nil {
			t.Error("unsafe replay accepted")
		}
	}
	reject(big.ID, "")
	db := app.AppDB()
	for _, query := range []string{
		"UPDATE workflow_step_executions SET output_json='{' WHERE step_id='first'",
		"DELETE FROM workflow_step_executions WHERE step_id='first'",
		"DELETE FROM workflow_versions WHERE version=1",
	} {
		if _, e := db.Exec(query); e != nil {
			t.Fatal(e)
		}
		reject(r.ID, "second")
	}
	reject(r.ID, "")
	if len(rec.Events()) != 0 {
		t.Fatal("unsafe replay started")
	}
}

func TestScopeRelativeHTTP(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("project_id") != testProj || q.Get("keep") != "1" {
			t.Errorf("query %v", q)
		}
		fmt.Fprint(w, "{}")
	}))
	defer s.Close()
	t.Setenv("APTEVA_GATEWAY_URL", s.URL)
	app := newRunCtx(t, nil)
	result := runStep(context.Background(), app.WithProject(testProj), &StepDef{Kind: "http", App: "tasks", Path: "/run?keep=1"}, nil)
	if result.Status != "ok" {
		t.Fatalf("http %+v", result)
	}
}

func TestRepositorySnapshot(t *testing.T) {
	code := map[string]any{"content": replaySource}
	p := &stubPlatform{results: map[string]any{"code:code_read_file": code}}
	app := newRunCtx(t, p)
	wf, e := buildAndCreateWorkflow(app, testProj, pargs("name", "example", "repo_id", float64(44), "repo_path", "wf.yaml"))
	if e != nil {
		t.Fatal(e)
	}
	code["content"] = strings.Replace(replaySource, "original", "changed", 1)
	r, e := RunWorkflow(context.Background(), app, testProj, wf, nil, runOptions{})
	if e != nil || !strings.Contains(r.Steps[0].OutputJSON, "original") || len(p.calls) != 1 {
		t.Fatalf("snapshot: %+v %v", r, e)
	}
	if _, e := app.AppDB().Exec("DELETE FROM workflow_versions"); e != nil {
		t.Fatal(e)
	}
	if _, e := RunWorkflow(context.Background(), app, testProj, wf, nil, runOptions{}); e == nil {
		t.Fatal("accepted repository drift")
	}
}

func workflowHTTP(t *testing.T, ctx *sdk.AppCtx) func(string, string, string, int) string {
	t.Helper()
	old := globalCtx
	globalCtx = ctx
	t.Cleanup(func() { globalCtx = old })
	mux := http.NewServeMux()
	for _, route := range (&App{}).HTTPRoutes() {
		mux.HandleFunc(route.Pattern, route.Handler)
	}
	return func(method, path, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if w.Code != want || !json.Valid(w.Body.Bytes()) {
			t.Fatalf("%s %s: %d want %d %s", method, path, w.Code, want, w.Body.String())
		}
		return w.Body.String()
	}
}

func TestGlobalHTTPProjectAndEditConflicts(t *testing.T) {
	t.Setenv("APTEVA_PROJECT_ID", "")
	p := &stubPlatform{results: map[string]any{"code:code_read_file": map[string]any{"content": "name: repo\nsteps:\n - {id: act, kind: app, app: tasks, tool: add}\n - {id: notify, kind: emit, topic: done}"}}}
	rec := tk.NewEmitRecorder()
	app := tk.NewAppCtx(t, "apteva.yaml", tk.WithPlatform(p), tk.WithEmitter(rec))
	serve := workflowHTTP(t, app)
	serve("GET", "/workflows", "", 400)
	serve("GET", "/runs?project_id=alpha", "", 400)
	for i, pid := range []string{"alpha", "beta"} {
		rec.Reset()
		p.calls = nil
		query := "?project_id=" + pid
		path := fmt.Sprintf("/workflows/%d", i+1)
		serve("POST", "/workflows"+query, `{"name":"repo","repo_id":2,"repo_path":"wf.yaml"}`, 200)
		serve("GET", "/workflows"+query, "", 200)
		serve("GET", path+query, "", 200)
		serve("GET", path+"/stages"+query, "", 200)
		serve("GET", path+"/stages?project_id=other", "", 404)
		serve("GET", "/stages"+query, "", 200)
		serve("POST", path+"/run"+query, "false", 200)
		serve("POST", "/wf/repo"+query, "{}", 200)
		serve("GET", path+"/runs"+query, "", 200)
		if len(rec.EventsByTopic("done")) != 2 || len(p.calls) != 3 {
			t.Fatalf("events=%v calls=%v", rec.Events(), p.calls)
		}
		for _, ev := range rec.Events() {
			if ev.ProjectID != pid {
				t.Errorf("%s emitted in %q", ev.Topic, ev.ProjectID)
			}
		}
		for _, c := range p.calls {
			if c.input["_project_id"] != pid {
				t.Errorf("%s scoped to %v", c.tool, c.input)
			}
		}
		serve("PATCH", path+query, `{"expected_version":1,"repo_path":"v2.yaml"}`, 200)
		serve("PATCH", path+query, `{"expected_version":1,"repo_path":"stale.yaml"}`, 409)
		if body := serve("GET", path+query, "", 200); !strings.Contains(body, "v2.yaml") {
			t.Fatal(body)
		}
	}
	serve("POST", "/runs/1/replay?project_id=beta", "{}", 400)
	serve("POST", "/runs/1/replay?project_id=alpha", "{", 400)
	serve("POST", "/runs/1/replay?project_id=alpha", "{}", 200)
}

func TestErrorsStopBeforeNextAction(t *testing.T) {
	for _, kind := range []string{"emit, topic: first", "branch, when: 'true'"} {
		app, rec := newStageCtx(t)
		wf := createWF(t, app, "test", "name: test\nsteps:\n - {id: first, kind: "+kind+"}\n - {id: second, kind: emit, topic: after}")
		if _, err := app.AppDB().Exec(`CREATE TRIGGER break_trace BEFORE INSERT ON workflow_step_executions BEGIN SELECT RAISE(FAIL,'trace unavailable'); END`); err != nil {
			t.Fatal(err)
		}
		r, err := RunWorkflow(context.Background(), app, testProj, wf, nil, runOptions{})
		if err != nil || r.Status != "failed" || !strings.Contains(r.Error, "trace unavailable") || len(rec.EventsByTopic("after")) != 0 {
			t.Fatalf("%s: %+v %v", kind, r, err)
		}
	}
}

func TestHTTPSizeLimits(t *testing.T) {
	app, rec := newStageCtx(t)
	serve := workflowHTTP(t, app)
	createWF(t, app, "example", replaySource)
	serve("POST", "/wf/example", strings.Repeat("x", (1<<20)+1), 413)
	if len(rec.EventsByTopic("original")) != 0 {
		t.Fatal("oversized request executed")
	}
	for _, incomplete := range []bool{false, true} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if incomplete {
				w.Header().Set("Content-Length", "50")
				fmt.Fprint(w, "short")
				return
			}
			fmt.Fprint(w, strings.Repeat("x", (256<<10)+1))
		}))
		wf := createWF(t, app, fmt.Sprintf("size-%t", incomplete), "name: large\nsteps:\n - {id: load, kind: http, url: '"+s.URL+"', retry: {max: 2}}\n - {id: next, kind: emit, topic: after}")
		r, e := RunWorkflow(context.Background(), app, testProj, wf, nil, runOptions{})
		s.Close()
		if e != nil || r.Status != "failed" || len(r.Steps) != 1 || len(rec.EventsByTopic("after")) != 0 {
			t.Fatalf("incomplete %t: %+v / %v", incomplete, r, e)
		}
	}
}

func TestProjectSubscriberDiagnostics(t *testing.T) {
	app, _ := newStageCtx(t)
	t.Setenv("APTEVA_PROJECT_ID", "")
	serve := workflowHTTP(t, app)
	mgr := newEventTrigger(app)
	old := globalEventTrigger
	globalEventTrigger = mgr
	defer func() { globalEventTrigger = old }()
	for _, pid := range []string{"alpha", "beta"} {
		key := laneKey{projectID: pid, source: "tables"}
		mgr.lanes[key] = &eventLane{key: key, state: "connected"}
	}
	got := serve("GET", "/subscriber/status?project_id=alpha", "", 200)
	if !strings.Contains(got, "alpha") || strings.Contains(got, "beta") || !strings.Contains(got, `"lane_count":1`) {
		t.Fatal(got)
	}
	if health := serve("GET", "/subscriber/health", "", 200); strings.Contains(health, "alpha") || strings.Contains(health, "beta") {
		t.Fatal(health)
	}
}

func TestOnlyOneConcurrentEditorWins(t *testing.T) {
	app, _ := newStageCtx(t)
	wf := createWF(t, app, "example", replaySource)
	results := make(chan error, 2)
	for _, topic := range []string{"one", "two"} {
		go func() {
			_, err := updateAndRehashWorkflow(app, testProj, wf.ID, pargs("expected_version", 1, "source", strings.Replace(replaySource, "original", topic, 1)))
			results <- err
		}()
	}
	a, b := <-results, <-results
	if !(a == nil && errors.Is(b, errVersionConflict) || b == nil && errors.Is(a, errVersionConflict)) {
		t.Fatalf("concurrent saves: %v and %v", a, b)
	}
	head, e := dbGetWorkflow(app.AppDB(), testProj, wf.ID, "")
	if e != nil || head.Version != 2 {
		t.Fatalf("head=%+v error=%v", head, e)
	}
}

func TestEmitFallbackTemplates(t *testing.T) {
	app, rec := newStageCtx(t)
	wf := createWF(t, app, "notify", `name: notify
steps:
 - {id: first, kind: emit, topic: first, data: {value: '{{ input.amount }}'}}
 - {id: next, kind: emit, topic: next, input: false, data: true}
`)
	r, e := RunWorkflow(context.Background(), app, testProj, wf, map[string]any{"amount": 42}, runOptions{})
	if e != nil || r.Status != "completed" {
		t.Fatalf("run %+v / %v", r, e)
	}
	if rec.EventsByTopic("first")[0].Data.(map[string]any)["value"] != 42 || rec.EventsByTopic("next")[0].Data != false {
		t.Fatal("wrong event payload")
	}
}

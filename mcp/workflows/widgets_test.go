package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

func TestHomeComponents(t *testing.T) {
	m := (&App{}).Manifest()
	if len(m.Provides.UIComponents) != 2 {
		t.Fatal(m.Provides.UIComponents)
	}
	for _, c := range m.Provides.UIComponents {
		if strings.Join(c.Slots, ",") != "dashboard.home" || strings.Join(c.DashboardScopes, ",") != "project,global" || strings.Join(c.SupportedSizes, ",") != "half,full" {
			t.Fatal(c)
		}
		if _, err := os.Stat("." + c.Entry); err != nil {
			t.Fatal(err)
		}
	}
}
func TestOverviewWindow(t *testing.T) {
	ctx := newRunCtx(t, nil)
	wf := mustCreateWorkflow(t, ctx, validYAML)
	now := time.Now().UTC().Truncate(time.Second)
	for i, status := range []string{"completed", "failed", "cancelled", "running", "pending", "cancelling", "failed"} {
		start := now.Add(-time.Duration(i) * time.Minute)
		if i == 6 {
			start = now.Add(-24 * time.Hour)
		}
		if i == 1 {
			start = now.Add(-24*time.Hour + 2*time.Second)
		}
		_, err := dbInsertRun(ctx.AppDB(), testProj, &Run{WorkflowID: wf.ID, WorkflowName: wf.Name, WorkflowVersion: 1, Status: status, StartedAt: start.Format(time.RFC3339Nano)})
		if err != nil {
			t.Fatal(err)
		}
	}
	body, err := widgetOverview(ctx.AppDB(), &widgetScope{ids: []string{testProj}}, now)
	if err != nil {
		t.Fatal(err)
	}
	h := body["hours"].([]map[string]int)
	if len(h) != 24 || body["active"] != 1 || h[0]["failed"] != 1 || h[23]["running"] != 3 || h[23]["completed"] != 1 || h[23]["cancelled"] != 1 {
		t.Fatalf("%+v", body)
	}
	for _, ids := range [][]string{nil, {"no-access"}} {
		body, err := widgetOverview(ctx.AppDB(), &widgetScope{ids: ids}, now)
		if err != nil || body["active"] != 0 {
			t.Fatal(body, err)
		}
		for _, hour := range body["hours"].([]map[string]int) {
			if len(hour) > 0 {
				t.Fatal(hour)
			}
		}
	}
}
func TestLiveWidgetDuringRun(t *testing.T) {
	app := newRunCtx(t, nil)
	get := workflowHTTP(t, app)
	started, finish := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-finish
		w.Write([]byte("private-output"))
	}))
	defer server.Close()
	defer func() {
		select {
		case <-finish:
		default:
			close(finish)
		}
	}()
	wf := mustCreateWorkflow(t, app, fmt.Sprintf(`name: live
steps:
 - {id: first, kind: emit, topic: private-topic}
 - {id: wait, kind: http, url: %q}
 - {id: choose, kind: branch, when: 'false', else: {end: true}}
 - {id: skipped, kind: app, app: tasks, tool: tasks_list}`, server.URL))
	done := startTestRun(app, wf)
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("step did not start")
	}
	var feed struct {
		Live   []widgetRun
		Recent []widgetRun
	}
	raw := get("GET", "/widgets/runs", "", 200)
	if err := json.Unmarshal([]byte(raw), &feed); err != nil || len(feed.Live) != 1 {
		t.Fatal(raw, err)
	}
	run := feed.Live[0]
	if run.Current != "wait" || len(run.Steps) != 3 || run.Steps[0].Status != "ok" || run.Steps[1].Status != "running" || run.Steps[2].ID != "choose" || run.Steps[2].Status != "waiting" || strings.Contains(raw, "private-") {
		t.Fatal(raw)
	}
	close(finish)
	r := awaitTestRun(t, done)
	if r.Status != "completed" {
		t.Fatal(r)
	}
	raw = get("GET", fmt.Sprintf("/widgets/runs?run_id=%d", r.ID), "", 200)
	if !strings.Contains(raw, `"status":"completed"`) || strings.Contains(raw, "private-") || strings.Contains(raw, "skipped") {
		t.Fatal(raw)
	}
	get("GET", "/widgets/runs?run_id=0", "", 400)
	get("GET", "/widgets/runs?run_id=9999", "", 404)
	get("POST", "/widgets/runs", "", 405)
}
func TestWidgetFrozenSteps(t *testing.T) {
	app := newRunCtx(t, nil)
	wf := mustCreateWorkflow(t, app, `name: sample
steps:
 - {id: sync, kind: app, app: crm, tool: crm_list}
 - {id: after, kind: function, name: send}`)
	db := app.AppDB()
	id, err := dbInsertRun(db, testProj, &Run{WorkflowID: wf.ID, WorkflowName: wf.Name, WorkflowVersion: 1, CurrentStepID: "sync", Status: "running", StageVarsJSON: "secret-stage", InputJSON: "secret-input"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbUpdateWorkflow(db, testProj, wf.ID, map[string]any{"source": validYAML}, hashSource([]byte(validYAML))); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 6; i++ {
		if _, err := dbInsertStepExecution(db, id, &StepExecution{StepID: "sync", StepKind: "app", Status: "error", Attempt: i, InputJSON: "secret-in", OutputJSON: "secret-out", Error: "failure", StartedAt: time.Now().Format(time.RFC3339Nano)}); err != nil {
			t.Fatal(err)
		}
	}
	s := &widgetScope{ids: []string{testProj}}
	data, err := widgetRuns(db, s, id)
	if err != nil {
		t.Fatal(err)
	}
	r := data["run"].(widgetRun)
	if len(r.Steps) != 8 || r.Steps[0].App != "crm" || r.Steps[5].Attempt != 6 || r.Steps[7].App != "functions" {
		t.Fatalf("%+v", r)
	}
	raw, _ := json.Marshal(data)
	if strings.Contains(string(raw), "secret") {
		t.Fatal(string(raw))
	}
	if _, err := widgetRuns(db, &widgetScope{ids: []string{"other"}}, id); err == nil {
		t.Fatal("foreign run")
	}
	data, err = widgetRuns(db, s, 0)
	if err != nil || !data["live"].([]widgetRun)[0].Truncated {
		t.Fatal(data, err)
	}
}

type homePlatform struct{ stubPlatform }

func (*homePlatform) ListProjects() ([]sdk.PlatformProject, error) {
	return []sdk.PlatformProject{{ID: "a", Name: "Alpha"}, {ID: "b", Name: "Beta"}, {ID: "a"}}, nil
}
func (*homePlatform) CallAppResultContext(ctx context.Context, app, tool string, args map[string]any, out any) error {
	if app != "jobs" || tool != "jobs_list" || args["status"] != "pending" {
		return errors.New("bad call")
	}
	if args["_project_id"] != "a" {
		return errors.New("Jobs not installed")
	}
	if args["before"] == int64(20) {
		return json.Unmarshal([]byte(`{"jobs":[{"id":10,"name":"Next","project_id":"a","next_run_at":"2027-01-02T03:30:01+02:00","attempt":1,"status":"pending","target":{"kind":"app_tool","app":"workflows","tool":"workflows_run","input":"[redacted]"}}]}`), out)
	}
	return json.Unmarshal([]byte(`{"has_more":true,"next_cursor":20,"jobs":[
 {"id":25,"name":"Later","status":"pending","next_run_at":"2027-01-02T02:00:00Z","target":{"kind":"app_tool","app":"workflows","tool":"workflows_run"}},
 {"id":24,"name":"ignore","status":"pending","next_run_at":"2027-01-02T00:01:00Z","target":{"kind":"http"}},
 {"id":23,"name":"ignore","status":"pending","paused":true,"next_run_at":"2027-01-02T00:01:00Z","target":{"kind":"app_tool","app":"workflows","tool":"workflows_run"}},
 {"id":22,"name":"ignore","project_id":"b","status":"pending","next_run_at":"2027-01-02T00:01:00Z","target":{"kind":"app_tool","app":"workflows","tool":"workflows_run"}},
 {"id":21,"name":"ignore","status":"pending","next_run_at":"invalid","target":{"kind":"app_tool","app":"workflows","tool":"workflows_run"}},
 {"id":20,"name":"ignore","status":"pending","next_run_at":"2027-01-02T00:01:00Z","target":{"kind":"app_tool","app":"workflows","tool":"workflows_get"}}]}`), out)
}
func TestHomeScopeAndSchedules(t *testing.T) {
	t.Setenv("APTEVA_PROJECT_ID", "")
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(""), tk.WithPlatform(&homePlatform{}))
	get := workflowHTTP(t, ctx)
	get("GET", "/widgets/runs", "", 400)
	get("GET", "/widgets/upcoming?scope=global", "", 401)
	get("GET", "/widgets/overview?scope=bad", "", 400)
	call := func(extra, header string, want int) string {
		req := httptest.NewRequest("GET", "/widgets/upcoming?scope=global"+extra, nil)
		req.Header.Set("X-User-ID", "17")
		if header != "" {
			req.Header.Set(header, "a")
		}
		w := httptest.NewRecorder()
		(&App{}).handleWidget(w, req)
		if w.Code != want {
			t.Fatalf("%d: %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	call("&selected=hidden", "", 403)
	call("", "X-Apteva-Issuer-App", 403)
	raw := call("", "", 200)
	var data struct {
		Upcoming    []upcomingJob
		Unavailable int
		Projects    []widgetProject
	}
	if err := json.Unmarshal([]byte(raw), &data); err != nil || len(data.Projects) != 2 || len(data.Upcoming) != 2 || !data.Upcoming[0].Retry || data.Upcoming[0].Name != "Next" || data.Unavailable != 1 || strings.Contains(raw, "redacted") {
		t.Fatal(raw, err)
	}
	if raw := call("", "X-Apteva-Project-ID", 200); strings.Contains(raw, "Beta") || !strings.Contains(raw, `"unavailable":0`) {
		t.Fatal(raw)
	}
	if raw := call("&selected=b", "", 200); strings.Contains(raw, "Next") {
		t.Fatal(raw)
	}
}

type jobsFixture struct {
	stubPlatform
	legacy  bool
	lookups int
}

func (f *jobsFixture) CallAppResultContext(_ context.Context, app, tool string, args map[string]any, out any) error {
	if app != "jobs" || args["_project_id"] != testProj {
		return errors.New("wrong scope")
	}
	if tool == "jobs_list" {
		return json.Unmarshal([]byte(`{"jobs":[
   {"id":2,"name":"Other","status":"pending","next_run_at":"2027-01-02T03:00:00Z","target":{"kind":"app_tool"}},
   {"id":1,"name":"Sync","status":"pending","next_run_at":"2027-01-02T02:00:00Z","target":{"kind":"app_tool"}}]}`), out)
	}
	if tool != "jobs_get" {
		return errors.New("wrong tool")
	}
	f.lookups++
	id := args["id"].(int64)
	toolName := "workflows_run"
	if id == 2 {
		toolName = "workflows_list"
	}
	return json.Unmarshal([]byte(fmt.Sprintf(`{"found":true,"job":{"id":%d,"project_id":"test-proj","name":"Sync","status":"pending","next_run_at":"2027-01-02T02:00:00Z","target":{"kind":"app_tool","app":"workflows","tool":"%s","input":"[redacted]"}}}`, id, toolName)), out)
}

func (f *jobsFixture) CallAppBatchContext(ctx context.Context, app string, calls []sdk.AppCall, _ sdk.AppBatchOptions) ([]sdk.AppCallResult, error) {
	if f.legacy {
		return nil, errors.New("old platform")
	}
	var out []sdk.AppCallResult
	for _, call := range calls {
		var raw json.RawMessage
		if err := f.CallAppResultContext(ctx, app, call.Tool, call.Input, &raw); err != nil {
			return nil, err
		}
		out = append(out, sdk.AppCallResult{ID: call.ID, Format: "json", Result: raw})
	}
	return out, nil
}

func TestJobsKindOnlyList(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		f := &jobsFixture{legacy: legacy}
		app := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProj), tk.WithPlatform(f))
		items, ok := scheduledJobs(context.Background(), app, testProj)
		if !ok || len(items) != 1 || items[0].ID != 1 || f.lookups != 2 {
			t.Fatalf("legacy=%v items=%+v complete=%v lookups=%d", legacy, items, ok, f.lookups)
		}
	}
}

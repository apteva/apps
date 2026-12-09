package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// sharedApp is a global (project-less) Mobile install over a local engine.
func sharedApp(t *testing.T, policy string, rec *tk.EmitRecorder) (*App, *engine, *sdk.AppCtx) {
	t.Helper()
	t.Setenv("APTEVA_PROJECT_ID", "")
	e, _ := fixture(t)
	opts := []tk.Option{tk.WithConfig(map[string]string{"device_projects_json": policy})}
	if rec != nil {
		opts = append(opts, tk.WithEmitter(rec))
	}
	ctx := tk.NewAppCtx(t, "apteva.yaml", opts...)
	if ctx.CurrentProject() != "" {
		t.Fatalf("expected a global context, got project %q", ctx.CurrentProject())
	}
	return &App{executor: e, local: e, ctx: ctx, global: true}, e, ctx
}

func sessionFrom(t *testing.T, v any) Session {
	t.Helper()
	var out struct {
		Session Session `json:"session"`
	}
	if err := decodeMap(v, &out); err != nil {
		t.Fatal(err)
	}
	return out.Session
}

func devicesFrom(t *testing.T, v any) []Device {
	t.Helper()
	var out struct {
		Devices []Device `json:"devices"`
	}
	if err := decodeMap(v, &out); err != nil {
		t.Fatal(err)
	}
	return out.Devices
}

func TestSharedPhoneBetweenProjects(t *testing.T) {
	app, _, _ := sharedApp(t, `{"android:phone":["p1","p2"]}`, nil)
	bg := context.Background()
	v, err := app.call(bg, "p1", "mobile_session", map[string]any{"action": "open", "device_id": "android:phone"})
	if err != nil {
		t.Fatal(err)
	}
	s1 := sessionFrom(t, v)
	if s1.ProjectID != "p1" {
		t.Fatalf("session project: %q", s1.ProjectID)
	}
	// p2 sees the phone as busy, cannot take it, and cannot see p1's session.
	v, err = app.call(bg, "p2", "mobile_devices", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if d := devicesFrom(t, v); len(d) != 1 || d[0].State != "busy" {
		t.Fatalf("p2 devices: %+v", d)
	}
	if _, err = app.call(bg, "p2", "mobile_session", map[string]any{"action": "open", "device_id": "android:phone"}); errorCode(err) != "device_busy" {
		t.Fatalf("p2 open while busy: %v", err)
	}
	v, _ = app.call(bg, "p2", "mobile_session", map[string]any{"action": "list"})
	if strings.Contains(mustJSON(t, v), s1.ID) {
		t.Fatal("p2 can list p1's session")
	}
	if _, err = app.call(bg, "p2", "mobile_observe", map[string]any{"session_id": s1.ID}); errorCode(err) != "not_found" {
		t.Fatalf("p2 used p1's session: %v", err)
	}
	if _, err = app.call(bg, "p2", "mobile_session", map[string]any{"action": "stop", "device_id": "android:phone"}); err != nil {
		t.Fatal(err)
	}
	if _, err = app.call(bg, "p1", "mobile_observe", map[string]any{"session_id": s1.ID}); err != nil {
		t.Fatalf("p2 stopped p1's session: %v", err)
	}
	// Once p1 lets go, p2 gets the phone.
	if _, err = app.call(bg, "p1", "mobile_session", map[string]any{"action": "close", "session_id": s1.ID}); err != nil {
		t.Fatal(err)
	}
	v, err = app.call(bg, "p2", "mobile_session", map[string]any{"action": "open", "device_id": "android:phone"})
	if err != nil {
		t.Fatal(err)
	}
	if sessionFrom(t, v).ProjectID != "p2" {
		t.Fatal("p2 did not get the phone")
	}
	// Both projects are remembered for background work.
	if got := app.projects(); len(got) != 2 || got[0] != "p1" || got[1] != "p2" {
		t.Fatalf("known projects: %v", got)
	}
}

func TestSharedPhoneHiddenFromOtherProjects(t *testing.T) {
	app, _, _ := sharedApp(t, `{"phone":["p1"]}`, nil) // serial key works too
	bg := context.Background()
	v, err := app.call(bg, "p1", "mobile_devices", map[string]any{})
	if err != nil || len(devicesFrom(t, v)) != 1 {
		t.Fatalf("p1 devices: %v %v", v, err)
	}
	v, err = app.call(bg, "p3", "mobile_devices", map[string]any{})
	if err != nil || len(devicesFrom(t, v)) != 0 {
		t.Fatalf("p3 sees a phone it may not use: %v %v", v, err)
	}
	_, hidden := app.call(bg, "p3", "mobile_session", map[string]any{"action": "open", "device_id": "android:phone"})
	_, missing := app.call(bg, "p1", "mobile_session", map[string]any{"action": "open", "device_id": "android:nope"})
	if hidden == nil || missing == nil || errorCode(hidden) != errorCode(missing) || hidden.Error() != missing.Error() {
		t.Fatalf("a disallowed phone must look missing: %v vs %v", hidden, missing)
	}
	if _, err = app.call(bg, "p3", "mobile_session", map[string]any{"action": "open"}); err == nil {
		t.Fatal("p3 opened a phone without naming one")
	}
	if _, err = app.call(bg, "p3", "mobile_test_run", map[string]any{"device_id": "android:phone", "steps": []any{map[string]any{"action": "screenshot"}}}); errorCode(err) != "device_unavailable" {
		t.Fatalf("p3 test run on a disallowed phone: %v", err)
	}
	if _, err = app.call(bg, "p3", "mobile_setup", map[string]any{"action": "select_team", "team_id": "ABCDE12345"}); errorCode(err) != "forbidden" {
		t.Fatalf("restricted project changed host setup: %v", err)
	}
}

func TestSharedInstallFailsClosed(t *testing.T) {
	app, _, _ := sharedApp(t, "", nil)
	v, err := app.call(context.Background(), "p1", "mobile_devices", map[string]any{})
	if err != nil || len(devicesFrom(t, v)) != 0 {
		t.Fatalf("empty policy must allow no phone: %v %v", v, err)
	}
	if _, err := parseDeviceProjects(`{"phone":"p1"}`); errorCode(err) != "invalid_configuration" {
		t.Fatalf("bad value accepted: %v", err)
	}
	if _, err := parseDeviceProjects(`[1]`); errorCode(err) != "invalid_configuration" {
		t.Fatalf("bad JSON accepted: %v", err)
	}
	all, _ := parseDeviceProjects(`{"android:phone":"*"}`)
	if !all.forProject("anyone").allowsID("android:phone") {
		t.Fatal(`"*" must allow every project`)
	}
}

func TestToolAndRouteProjectChecks(t *testing.T) {
	// Project install: today's checks, unchanged.
	pctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p"))
	proj := &App{project: "p", ctx: pctx}
	if pid, err := proj.toolProject(context.Background(), pctx); err != nil || pid != "p" {
		t.Fatalf("project install: %q %v", pid, err)
	}
	if _, err := proj.toolProject(context.Background(), pctx.WithProject("q")); errorCode(err) != "forbidden" {
		t.Fatalf("other project accepted by project install: %v", err)
	}
	r := httptest.NewRequest("GET", "/api/screen/x?project_id=q", nil)
	if _, err := proj.requestProject(r); errorCode(err) != "forbidden" {
		t.Fatalf("project install route accepted other project: %v", err)
	}
	r = httptest.NewRequest("GET", "/api/screen/x", nil)
	r.Header.Set("X-Apteva-Project-ID", "q") // ignored by a project install
	if pid, err := proj.requestProject(r); err != nil || pid != "p" {
		t.Fatalf("project install route: %q %v", pid, err)
	}

	// Shared install: project per call, from the platform only.
	app, _, gctx := sharedApp(t, `{"android:phone":"*"}`, nil)
	if _, err := app.toolProject(context.Background(), gctx); errorCode(err) != "forbidden" {
		t.Fatalf("call without a project accepted: %v", err)
	}
	if pid, err := app.toolProject(context.Background(), gctx.WithProject("p1")); err != nil || pid != "p1" {
		t.Fatalf("shared tool project: %q %v", pid, err)
	}
	spoof := sdk.WithCaller(context.Background(), &sdk.Caller{ProjectID: "p1"})
	if _, err := app.toolProject(spoof, gctx.WithProject("p2")); errorCode(err) != "forbidden" {
		t.Fatalf("_project_id differing from the caller's project accepted: %v", err)
	}
	r = httptest.NewRequest("GET", "/api/screen/x?project_id=p1", nil)
	if _, err := app.requestProject(r); errorCode(err) != "forbidden" {
		t.Fatalf("query project without platform header accepted: %v", err)
	}
	r.Header.Set("X-Apteva-Project-ID", "p2")
	if _, err := app.requestProject(r); errorCode(err) != "forbidden" {
		t.Fatalf("mismatched query project accepted: %v", err)
	}
	r = httptest.NewRequest("GET", "/api/screen/x", nil)
	r.Header.Set("X-Apteva-Project-ID", "p2")
	if pid, err := app.requestProject(r); err != nil || pid != "p2" {
		t.Fatalf("shared route project: %q %v", pid, err)
	}
	// The sidecar-only event tool is not reachable through /api/call.
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/call", strings.NewReader(`{"tool":"mobile_events_fetch","args":{"all_projects":true}}`))
	req.Header.Set("X-Apteva-Project-ID", "p2")
	app.handleCall(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("events fetch through /api/call: %d %s", w.Code, w.Body.String())
	}
}

func TestSharedEventsRoutePerProject(t *testing.T) {
	rec := tk.NewEmitRecorder()
	app, e, ctx := sharedApp(t, `{"android:phone":["p1","p2"]}`, rec)
	bg := context.Background()
	if err := app.eventsWorker(bg, ctx); err != nil { // start the cursor
		t.Fatal(err)
	}
	v, err := app.call(bg, "p1", "mobile_session", map[string]any{"action": "open", "device_id": "android:phone"})
	if err != nil {
		t.Fatal(err)
	}
	sid := sessionFrom(t, v).ID
	app.remember("p2")
	app.remember("p3") // known, but not allowed on the phone
	e.events.add("", "mobile.device.offline", map[string]any{"device_id": "android:phone"})
	if err := app.eventsWorker(bg, ctx); err != nil {
		t.Fatal(err)
	}
	started := rec.EventsByTopic("mobile.session.started")
	if len(started) != 1 || started[0].ProjectID != "p1" {
		t.Fatalf("session event routing: %+v", started)
	}
	offline := rec.EventsByTopic("mobile.device.offline")
	got := map[string]bool{}
	for _, ev := range offline {
		got[ev.ProjectID] = true
	}
	if len(offline) != 2 || !got["p1"] || !got["p2"] {
		t.Fatalf("device event routing: %+v", offline)
	}
	_ = sid
}

func TestRemoteRunnerReceivesAllowList(t *testing.T) {
	e, _ := fixture(t)
	server := httptest.NewServer(runnerHandler(e, testToken))
	defer server.Close()
	client, err := newRemote(server.URL, testToken)
	if err != nil {
		t.Fatal(err)
	}
	restricted := withDeviceAccess(context.Background(), accessFromList([]string{}))
	v, err := client.Execute(restricted, "p3", "mobile_devices", map[string]any{})
	if err != nil || len(devicesFrom(t, v)) != 0 {
		t.Fatalf("runner ignored the allow-list: %v %v", v, err)
	}
	if _, err = client.Execute(restricted, "p3", "mobile_session", map[string]any{"action": "open", "device_id": "android:phone"}); errorCode(err) != "device_unavailable" {
		t.Fatalf("runner opened a disallowed phone: %v", err)
	}
	allowed := withDeviceAccess(context.Background(), accessFromList([]string{"android:phone"}))
	if _, err = client.Execute(allowed, "p1", "mobile_session", map[string]any{"action": "open", "device_id": "android:phone"}); err != nil {
		t.Fatal(err)
	}

	// A pre-0.13.0 runner rejects the unknown field: fail closed, clearly.
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Mobile-Protocol", protocol)
		writeFailure(w, problem("invalid_argument", "invalid runner request"))
	}))
	defer old.Close()
	oldClient, _ := newRemote(old.URL, testToken)
	if _, err = oldClient.Execute(restricted, "p3", "mobile_devices", map[string]any{}); errorCode(err) != "invalid_configuration" || !strings.Contains(err.Error(), "too old") {
		t.Fatalf("old runner: %v", err)
	}
}

func TestProjectInstallSendsNoAllowList(t *testing.T) {
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 4096)
		n, _ := r.Body.Read(b)
		body = string(b[:n])
		w.Header().Set("X-Mobile-Protocol", protocol)
		writeJSON(w, map[string]any{"devices": []any{}})
	}))
	defer server.Close()
	client, _ := newRemote(server.URL, testToken)
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p"))
	app := &App{executor: client, project: "p", ctx: ctx}
	if _, err := app.call(context.Background(), "p", "mobile_devices", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body, "allowed_devices") {
		t.Fatalf("project install sent an allow-list: %s", body)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Busy is reported only to projects allowed on the phone; any other project
// still gets the missing-phone answer, so busy never reveals a hidden phone.
func TestBusyPhoneCodes(t *testing.T) {
	app, _, _ := sharedApp(t, `{"android:phone":["p1","p2"]}`, nil)
	bg := context.Background()
	if _, err := app.call(bg, "p1", "mobile_session", map[string]any{"action": "open", "device_id": "android:phone"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.call(bg, "p2", "mobile_session", map[string]any{"action": "open"}); errorCode(err) != "device_busy" {
		t.Fatalf("selector open with the only phone busy: %v", err)
	}
	if _, err := app.call(bg, "p2", "mobile_session", map[string]any{"action": "open", "device_id": "android:nope"}); errorCode(err) != "device_unavailable" {
		t.Fatalf("missing phone: %v", err)
	}
	_, hidden := app.call(bg, "p3", "mobile_session", map[string]any{"action": "open", "device_id": "android:phone"})
	if errorCode(hidden) != "device_unavailable" || !strings.Contains(hidden.Error(), "no matching device") {
		t.Fatalf("a disallowed busy phone must look missing: %v", hidden)
	}
	w := httptest.NewRecorder()
	writeFailure(w, problem("device_busy", "device already has an exclusive session"))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"device_busy"`) {
		t.Fatalf("HTTP mapping: %d %s", w.Code, w.Body.String())
	}
	// The code crosses the remote runner boundary unchanged.
	e, _ := fixture(t)
	_ = openFixture(t, e, "a")
	server := httptest.NewServer(runnerHandler(e, testToken))
	defer server.Close()
	client, _ := newRemote(server.URL, testToken)
	if _, err := client.Execute(bg, "b", "mobile_session", map[string]any{"action": "open", "device_id": "android:phone"}); errorCode(err) != "device_busy" {
		t.Fatalf("runner busy code: %v", err)
	}
}

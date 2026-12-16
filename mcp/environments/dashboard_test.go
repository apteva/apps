package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	sdk "github.com/apteva/app-sdk"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func checkErr(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type inventoryPlatform struct {
	*auditPlatform
	afterSnapshot         func()
	omit                  bool
	lookupErr             error
	edges, telemetryReads int
}

func (p *inventoryPlatform) ListRuntimes() ([]sdk.RuntimeSummary, error) {
	list, err := p.auditPlatform.ListRuntimes()
	if p.afterSnapshot != nil {
		p.afterSnapshot()
		p.afterSnapshot = nil
	}
	if p.omit {
		return nil, nil
	}
	return list, err
}
func (p *inventoryPlatform) GetRuntime(id string) (*sdk.RuntimeSummary, error) {
	if p.lookupErr != nil {
		return nil, p.lookupErr
	}
	return p.auditPlatform.GetRuntime(id)
}
func (p *inventoryPlatform) ListRuntimeEdgeCalls(string) ([]sdk.RuntimeEdgeCall, error) {
	p.edges++
	return nil, errors.New("edge history unavailable")
}
func (p *inventoryPlatform) ListRuntimeAgentTelemetry(string, string, time.Time, int) ([]sdk.RuntimeTelemetryEvent, error) {
	p.telemetryReads++
	return nil, errors.New("telemetry unavailable")
}
func inventoryService(t testing.TB) (*service, *inventoryPlatform) {
	s, p := auditService(t)
	q := &inventoryPlatform{auditPlatform: p}
	s.ctx = sdk.NewAppCtxForTest(nil, s.db.db, nil, q, nil).WithProject("audit")
	return s, q
}

func TestReconcileStartDuringInventory(t *testing.T) {
	s, p := inventoryService(t)
	_, err := s.saveDefinition(&Definition{ID: "first", Name: "First"})
	checkErr(t, err)
	var run *Run
	p.afterSnapshot = func() { run, err = s.startDefinition("first"); checkErr(t, err) }
	for _, stage := range []string{"concurrent start", "incomplete inventory", "lookup failure", "healthy"} {
		p.omit = stage == "incomplete inventory" || stage == "lookup failure"
		p.lookupErr = nil
		if stage == "lookup failure" {
			p.lookupErr = errors.New("platform /runtimes: http 503: upstream not found")
		}
		checkErr(t, s.reconcile(context.Background()))
		d, err := s.db.getDefinition("first")
		checkErr(t, err)
		if d.ActiveRun == nil || d.ActiveRun.ID != run.ID || d.ActiveRun.Status != "running" || d.ReconcileFailures != 0 || p.created != 1 || len(p.live) != 1 {
			t.Fatalf("%s: %+v, created=%d", stage, d, p.created)
		}
	}
}

func TestCreateConflictAndArrayReplacement(t *testing.T) {
	s, _ := auditService(t)
	a := &App{svc: s}
	create := func(data string) int {
		w := httptest.NewRecorder()
		a.handleEnvironments(w, httptest.NewRequest("POST", "/api/environments", strings.NewReader(data)))
		return w.Code
	}
	if create(`{"id":"fixed","name":"First","desired_state":"running","spec":{"ttl_seconds":800,"seeds":[{"app":"tasks","tool":"create","input":{"old":"stale"}}],"web_fixtures":[{"id":"w","pack":"patreon","seed":{"old":"stale"}}]}}`) != 201 {
		t.Fatal("create failed")
	}
	original, e := s.db.getDefinition("fixed")
	checkErr(t, e)
	if code := create(`{"id":"fixed","name":"Second"}`); code != 409 {
		t.Fatalf("duplicate HTTP %d", code)
	}
	if _, e = a.toolSave(false)(nil, map[string]any{"id": "fixed", "name": "Second"}); !errors.Is(e, errDefinitionExists) {
		t.Fatalf("duplicate MCP %v", e)
	}
	d, e := s.db.getDefinition("fixed")
	checkErr(t, e)
	if d.Name != "First" || d.SpecDigest != original.SpecDigest || d.DesiredState != "running" {
		t.Fatal(d)
	}
	for _, method := range []string{"PATCH", "PUT", "MCP"} {
		data := fmt.Sprintf(`{"id":"fixed","spec":{"seeds":[{"app":"contacts","tool":"add","input":{"%s":true}}],"web_fixtures":[{"id":"other","pack":"patreon"}]}}`, method)
		if method == "MCP" {
			var args map[string]any
			checkErr(t, json.Unmarshal([]byte(data), &args))
			_, e = a.toolSave(true)(nil, args)
			checkErr(t, e)
		} else {
			w := httptest.NewRecorder()
			a.handleEnvironment(w, httptest.NewRequest(method, "/api/environments/fixed", strings.NewReader(data)))
			if w.Code != 200 {
				t.Fatal(w.Body.String())
			}
		}
		d, e = s.db.getDefinition("fixed")
		checkErr(t, e)
		if d.Spec.TTLSeconds != 800 || len(d.Spec.Seeds) != 1 || len(d.Spec.Seeds[0].Input) != 1 || d.Spec.Seeds[0].Input[method] != true || d.Spec.WebFixtures[0].Seed != nil {
			t.Fatalf("%s leaked old data %+v", method, d.Spec)
		}
	}
	d, e = s.updateDefinition("fixed", map[string]any{"spec": map[string]any{"seeds": []any{}}})
	checkErr(t, e)
	if len(d.Spec.Seeds) != 0 {
		t.Fatal("explicit empty array ignored")
	}
	checkErr(t, s.db.deleteDefinition("fixed"))
	if err := s.db.writeDefinition(d, true); err == nil {
		t.Fatal("update resurrected deleted definition")
	}
}

func TestAssertionRequiresResolvedPath(t *testing.T) {
	s, _ := auditService(t)
	r, e := s.start("", "test", EnvironmentSpec{WebFixtures: []WebFixtureSpec{{ID: "web", Pack: "patreon"}}})
	checkErr(t, e)
	data := map[string]any{"present": nil, "zero": float64(0), "false": false}
	checkErr(t, s.db.updateWebFixtureState(r.ID, "web", data))
	checkErr(t, s.db.appendWebFixtureEvent(&WebFixtureEvent{RunID: r.ID, FixtureID: "web", Data: data, Type: "test"}))
	for _, kind := range []string{"web_state", "web_event"} {
		for _, path := range []string{"absent", "present", "zero", "false"} {
			result, e := s.assert(r.RuntimeID, Assertion{Type: kind, Fixture: "web", Path: path, Equals: data[path]})
			checkErr(t, e)
			if result.Passed != (path != "absent") {
				t.Fatalf("%s/%s: %+v", kind, path, result)
			}
		}
	}
}

func TestRetentionCleansRunMetadataOnlyAfterOperationsFinish(t *testing.T) {
	s, _ := auditService(t)
	r, e := s.start("", "test", EnvironmentSpec{})
	checkErr(t, e)
	checkErr(t, s.stopRun(r))
	_, e = s.db.db.Exec("INSERT INTO environment_voice_operations (id,run_id,status,started_at) VALUES ('op',?,'active','now')", r.ID)
	checkErr(t, e)
	for _, want := range []int{1, 0} {
		if want == 0 {
			_, e = s.db.db.Exec("UPDATE environment_voice_operations SET status='finished'")
			checkErr(t, e)
		}
		checkErr(t, s.pruneBefore(time.Now().Add(time.Hour)))
		for _, table := range []string{"environment_runs", "environment_run_shutdown", "environment_voice_operations"} {
			var count int
			checkErr(t, s.db.db.QueryRow("SELECT COUNT(*) FROM "+table).Scan(&count))
			if count != want {
				t.Fatalf("%s: got %d want %d", table, count, want)
			}
		}
	}
}

func populateCalls(t testing.TB, s *service, runID string, n int) {
	t.Helper()
	now := time.Now()
	for i := 0; i < n; i++ {
		c := VoiceCall{ID: fmt.Sprintf("call-%03d", i), RunID: runID, Status: "completed", StartedAt: now, Spec: VoiceFixtureSpec{CallerGoal: "test"}, Metrics: VoiceCallMetrics{DurationMS: 1200}, Transcript: []VoiceTranscriptTurn{{Speaker: "caller", Text: strings.Repeat("x", 8192)}}}
		checkErr(t, s.db.saveVoiceCall(&c))
	}
}
func TestDashboardInspectionAndHistory(t *testing.T) {
	s, p := inventoryService(t)
	r, e := s.start("", "test", EnvironmentSpec{})
	checkErr(t, e)
	populateCalls(t, s, r.ID, voicePageSize+1)
	a := App{svc: s}
	get := func(path string) string {
		t.Helper()
		w := httptest.NewRecorder()
		a.handleRun(w, httptest.NewRequest("GET", "/api/runs/"+r.ID+path, nil))
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		return w.Body.String()
	}
	if raw := get("/inspect?view=overview&agent=main"); len(raw) > 1024 || strings.Contains(raw, "voice_calls") || p.edges != 0 || p.telemetryReads != 0 {
		t.Fatal("overview queried history")
	}
	if !strings.Contains(get("/inspect?view=network&agent=main"), "edge_error") || p.edges != 1 || p.telemetryReads != 0 {
		t.Fatal("network view")
	}
	if !strings.Contains(get("/inspect?view=activity&agent=main"), "telemetry_error") || p.edges != 1 || p.telemetryReads != 1 {
		t.Fatal("activity view")
	}
	if !strings.Contains(get("/inspect"), "voice_calls") || !strings.Contains(get("/voice-calls"), "transcript") {
		t.Fatal("legacy response lost history")
	}
	var first, second voicePage
	raw := get("/voice-calls?view=summary")
	checkErr(t, json.Unmarshal([]byte(raw), &first))
	if len(first.Items) != voicePageSize || first.Next == "" || first.Items[0].DurationMS != 1200 || strings.Contains(raw, "transcript") {
		t.Fatal(raw)
	}
	checkErr(t, json.Unmarshal([]byte(get("/voice-calls?view=summary&before="+first.Next)), &second))
	if len(second.Items) != 1 || second.Items[0].ID != "call-000" || second.Next != "" {
		t.Fatal(second)
	}
	if !strings.Contains(get("/voice-calls/call-000"), "transcript") {
		t.Fatal("missing detail")
	}
	for i := 0; i < 2*protocolWindowSize+1; i++ {
		checkErr(t, s.db.addProtocolEvent(&ProtocolFixtureEvent{RunID: r.ID, FixtureID: "f", Type: "test"}))
	}
	events, e := s.db.protocolWindow(r.ID, "f", 0)
	checkErr(t, e)
	if len(events) != protocolWindowSize || events[0].ID != protocolWindowSize+2 {
		t.Fatal("initial window")
	}
	events, e = s.db.protocolWindow(r.ID, "f", 1)
	checkErr(t, e)
	if len(events) != protocolWindowSize || events[0].ID != 2 || events[len(events)-1].ID != protocolWindowSize+1 {
		t.Fatal("forward window")
	}
}
func BenchmarkDashboardInspection(b *testing.B) {
	for _, n := range []int{0, 100} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			s, _ := auditService(b)
			r, e := s.start("", "test", EnvironmentSpec{})
			checkErr(b, e)
			populateCalls(b, s, r.ID, n)
			for _, view := range []string{"full", "overview"} {
				b.Run(view, func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						var v map[string]any
						if view == "full" {
							v, e = s.inspectStoredRun(r)
							checkErr(b, e)
						} else {
							v = s.inspectLive(r)
						}
						raw, e := json.Marshal(v)
						checkErr(b, e)
						b.ReportMetric(float64(len(raw)), "bytes/response")
					}
				})
			}
		})
	}
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

const (
	testProject = "project-missions"
	helper      = int64(1)
	lead        = int64(10)
	judge       = int64(11)
	worker      = int64(12)
	outsider    = int64(13)
)

// platform is a project with a few agents, an event log and model-cost
// telemetry.
type platform struct {
	tk.BasePlatformClient
	mu      sync.Mutex
	agents  []sdk.PlatformAgent
	sent    []sentEvent
	sendErr error
	costs   []sdk.TelemetryStreamEvent
}

type sentEvent struct {
	Agent int64
	Text  string
}

func (p *platform) ListAgents(string) ([]sdk.PlatformAgent, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]sdk.PlatformAgent(nil), p.agents...), nil
}

func (p *platform) SendEvent(agentID int64, message string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sendErr != nil {
		return p.sendErr
	}
	p.sent = append(p.sent, sentEvent{agentID, message})
	return nil
}

func (p *platform) sentTo(agentID int64, contains string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, event := range p.sent {
		if event.Agent == agentID && strings.Contains(event.Text, contains) {
			n++
		}
	}
	return n
}

func (p *platform) spend(agentID int64, cost float64, at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	data, _ := json.Marshal(map[string]any{"cost_usd": cost})
	p.costs = append(p.costs, sdk.TelemetryStreamEvent{AgentID: agentID, Type: "llm.done", Time: at, Data: data})
}

func (p *platform) QueryTelemetry(_ context.Context, q sdk.TelemetryQuery) (*sdk.TelemetryPage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	page := &sdk.TelemetryPage{}
	for _, event := range p.costs {
		if event.AgentID == q.AgentID && !event.Time.Before(q.Since) && !event.Time.After(q.Until) {
			page.Events = append(page.Events, event)
		}
	}
	return page, nil
}

func (p *platform) SubscribeTelemetry(context.Context, sdk.TelemetrySubscription) (<-chan sdk.TelemetryStreamEvent, error) {
	return nil, nil
}
func (p *platform) WatchTelemetry(context.Context, sdk.TelemetryWatch) (<-chan sdk.TelemetryDelivery, error) {
	return nil, nil
}
func (p *platform) ListObservedAgents(context.Context, string) ([]sdk.ObservedAgent, error) {
	return nil, nil
}
func (p *platform) ListObservedRuntimes(context.Context, string) ([]sdk.ObservedRuntime, error) {
	return nil, nil
}
func (p *platform) GetObservedRuntime(context.Context, string, string) (*sdk.ObservedRuntime, error) {
	return nil, nil
}
func (p *platform) GetAgentTopology(context.Context, string, int64) (*sdk.AgentTopology, error) {
	return nil, nil
}

type fixture struct {
	t   *testing.T
	app *App
	ctx *sdk.AppCtx
	p   *platform
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	p := &platform{agents: []sdk.PlatformAgent{
		{ID: lead, Name: "Lead", Status: "running", ProjectID: testProject},
		{ID: judge, Name: "Judge", Status: "running", ProjectID: testProject},
		{ID: outsider, Name: "Outsider", Status: "running", ProjectID: testProject},
	}}
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProject), tk.WithPlatform(p))
	app := &App{}
	if err := app.OnMount(ctx); err != nil {
		t.Fatalf("OnMount: %v", err)
	}
	return &fixture{t: t, app: app, ctx: ctx, p: p}
}

func as(agentID int64) context.Context {
	return sdk.WithCaller(context.Background(), &sdk.Caller{AgentID: agentID, ThreadID: "main", ProjectID: testProject, ToolCallID: "call"})
}

func (f *fixture) call(agentID int64, tool string, args map[string]any) (map[string]any, error) {
	f.t.Helper()
	for _, each := range f.app.tools() {
		if each.Name != tool {
			continue
		}
		out, err := each.HandlerCtx(as(agentID), f.ctx, args)
		if err != nil {
			return nil, err
		}
		raw, _ := json.Marshal(out)
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			f.t.Fatal(err)
		}
		return decoded, nil
	}
	f.t.Fatalf("no tool %s", tool)
	return nil, nil
}

func (f *fixture) must(agentID int64, tool string, args map[string]any) map[string]any {
	f.t.Helper()
	out, err := f.call(agentID, tool, args)
	if err != nil {
		f.t.Fatalf("%s: %v", tool, err)
	}
	return out
}

// startMission starts a two-check mission led by lead and judged by judge.
func (f *fixture) startMission(extra map[string]any) int64 {
	f.t.Helper()
	args := map[string]any{
		"outcome": "Ship the pricing page", "lead_agent_id": lead, "judge_agent_id": judge,
		"checks": []any{map[string]any{"statement": "Page is live"}, map[string]any{"statement": "Copy approved", "weight": 3}},
	}
	for key, value := range extra {
		args[key] = value
	}
	out := f.must(helper, "mission_start", args)
	return int64(out["mission"].(map[string]any)["id"].(float64))
}

func (f *fixture) mission(id int64) *Mission {
	f.t.Helper()
	m, err := f.app.store.Get(testProject, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return m
}

func (f *fixture) addWorker(missionID int64) {
	f.p.mu.Lock()
	defer f.p.mu.Unlock()
	f.p.agents = append(f.p.agents, sdk.PlatformAgent{
		ID: worker, Name: "Worker", Status: "running", ProjectID: testProject,
		Labels: map[string]string{missionLabelKey: itoa(missionID)}, Origin: &sdk.AgentOrigin{Via: "agent", AgentID: lead},
	})
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestManifestMatchesRuntime(t *testing.T) {
	raw, err := os.ReadFile("apteva.yaml")
	if err != nil {
		t.Fatal(err)
	}
	onDisk, err := sdk.ParseManifest(raw)
	if err != nil {
		t.Fatalf("parse apteva.yaml: %v", err)
	}
	runtime := (&App{}).Manifest()
	if runtime.Name != "missions" || runtime.Version != appVersion || onDisk.Version != appVersion {
		t.Fatalf("identity = %s@%s, manifest %s, code %s", runtime.Name, runtime.Version, onDisk.Version, appVersion)
	}
	if len(runtime.Requires.Apps) != 0 {
		t.Fatalf("Missions must not require another app: %+v", runtime.Requires.Apps)
	}
	want := []string{"mission_start", "mission_get", "mission_report", "mission_check", "mission_finish", "mission_preview", "mission_list", "mission_launch", "mission_set_limits", "mission_resume", "mission_review", "mission_commitments", "mission_review_now", "mission_change_preview", "mission_change_apply"}
	var declared, served []string
	for _, tool := range runtime.Provides.MCPTools {
		declared = append(declared, tool.Name)
	}
	for _, tool := range (&App{}).MCPTools() {
		served = append(served, tool.Name)
	}
	if !reflect.DeepEqual(declared, want) || !reflect.DeepEqual(served, want) {
		t.Fatalf("declared %v, served %v, want %v", declared, served, want)
	}
	if len(runtime.Provides.Skills) != 1 || !strings.Contains(runtime.Provides.Skills[0].Body, "If you judge a mission") {
		t.Fatal("skill body is not embedded")
	}
	for _, other := range []string{"a2a", "tasks", "conversations", "builder"} {
		if strings.Contains(strings.ToLower(runtime.Provides.Skills[0].Body), other+"_") {
			t.Fatalf("the skill names another app's tools (%s)", other)
		}
	}
}

func TestStartBriefsTheLeadAndTheJudge(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"budget_usd": 5, "hours": 2, "approvals": []any{"sending email"}, "idempotency_key": "k1"})
	m := f.mission(id)
	if m.Status != statusRunning || m.LeadAgentID != lead || m.JudgeAgentID != judge || m.CreatedByAgent != helper || m.Percent != 0 || m.DeadlineAt == "" {
		t.Fatalf("mission = %+v", m)
	}
	if f.p.sentTo(lead, "you are the lead") != 1 || f.p.sentTo(lead, m.Label) != 1 || f.p.sentTo(lead, "sending email") != 1 || f.p.sentTo(lead, "$5.00") != 1 {
		t.Fatalf("lead brief: %+v", f.p.sent)
	}
	if f.p.sentTo(judge, "you are the judge") != 1 {
		t.Fatalf("judge was not told: %+v", f.p.sent)
	}
	// A retry returns the same mission and briefs nobody again.
	again := f.startMission(map[string]any{"idempotency_key": "k1"})
	if again != id || f.p.sentTo(lead, "you are the lead") != 1 {
		t.Fatalf("retry made mission %d and %d briefs", again, f.p.sentTo(lead, "you are the lead"))
	}
}

func TestStartValidatesItsInput(t *testing.T) {
	f := newFixture(t)
	for name, args := range map[string]map[string]any{
		"no outcome":    {"checks": []any{map[string]any{"statement": "x"}}},
		"no checks":     {"outcome": "x"},
		"empty checks":  {"outcome": "x", "checks": []any{map[string]any{"statement": " "}}},
		"unknown lead":  {"outcome": "x", "checks": []any{map[string]any{"statement": "x"}}, "lead_agent_id": 999},
		"unknown judge": {"outcome": "x", "checks": []any{map[string]any{"statement": "x"}}, "lead_agent_id": lead, "judge_agent_id": 999},
		"negative":      {"outcome": "x", "checks": []any{map[string]any{"statement": "x"}}, "lead_agent_id": lead, "budget_usd": -1},
	} {
		if _, err := f.call(helper, "mission_start", args); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// With no lead named, the caller leads and judges, even though the
	// directory does not list it.
	out := f.must(helper, "mission_start", map[string]any{"outcome": "x", "checks": []any{map[string]any{"statement": "x"}}})
	m := out["mission"].(map[string]any)
	if m["lead_agent_id"] != float64(helper) || m["judge_agent_id"] != float64(helper) {
		t.Fatalf("defaults: %v", m)
	}
}

func TestOnlyTheTeamActsAndOnlyTheJudgeSetsPercent(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(nil)
	args := func(extra map[string]any) map[string]any {
		out := map[string]any{"mission_id": id}
		for key, value := range extra {
			out[key] = value
		}
		return out
	}
	if _, err := f.call(outsider, "mission_get", args(nil)); err == nil || !strings.Contains(err.Error(), "not on mission") {
		t.Fatalf("an outsider read the mission: %v", err)
	}
	if _, err := f.call(worker, "mission_check", args(map[string]any{"check": 1, "evidence": "done"})); err == nil {
		t.Fatal("an unlabelled agent submitted evidence")
	}
	f.addWorker(id)
	f.must(worker, "mission_check", args(map[string]any{"check": 1, "evidence": "Deployed at /pricing"}))
	if f.p.sentTo(judge, "check 1") != 1 {
		t.Fatalf("judge was not told about the evidence: %+v", f.p.sent)
	}
	for _, agent := range []int64{worker, lead} {
		if _, err := f.call(agent, "mission_check", args(map[string]any{"check": 1, "percent": 100, "reason": "done"})); err == nil || !strings.Contains(err.Error(), "only the judge") {
			t.Fatalf("agent %d set a percent: %v", agent, err)
		}
	}
	if _, err := f.call(judge, "mission_check", args(map[string]any{"check": 2, "percent": 100, "reason": "fine"})); err == nil || !strings.Contains(err.Error(), "no evidence") {
		t.Fatalf("100 without evidence: %v", err)
	}
	if _, err := f.call(judge, "mission_check", args(map[string]any{"check": 1, "percent": 100})); err == nil || !strings.Contains(err.Error(), "reason") {
		t.Fatalf("percent without a reason: %v", err)
	}
	if _, err := f.call(judge, "mission_check", args(map[string]any{"check": 9, "evidence": "x"})); err == nil {
		t.Fatal("a check that does not exist was accepted")
	}
	out := f.must(judge, "mission_check", args(map[string]any{"check": 1, "percent": 100, "reason": "Page loads and shows the plans"}))
	// Weights are 1 and 3: one of four parts is done.
	if out["mission_percent"] != float64(25) {
		t.Fatalf("mission percent = %v, want 25", out["mission_percent"])
	}
	if f.p.sentTo(lead, "check 1 is now at 100%") != 1 {
		t.Fatalf("lead was not told the verdict: %+v", f.p.sent)
	}
	out = f.must(judge, "mission_check", args(map[string]any{"check": 2, "percent": 40, "reason": "Two of five sections approved"}))
	if out["mission_percent"] != float64(55) {
		t.Fatalf("mission percent = %v, want 55", out["mission_percent"])
	}
	// The team shows who created whom.
	got := f.must(lead, "mission_get", args(nil))
	team := got["team"].([]any)
	if len(team) != 3 {
		t.Fatalf("team = %v", team)
	}
	last := team[2].(map[string]any)
	if last["role"] != "member" || last["created_by"] != float64(lead) {
		t.Fatalf("worker row = %v", last)
	}
}

func TestFinishNeedsEveryCheckAtOneHundred(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"keep_team": false})
	args := func(extra map[string]any) map[string]any {
		out := map[string]any{"mission_id": id}
		for key, value := range extra {
			out[key] = value
		}
		return out
	}
	f.must(lead, "mission_report", args(map[string]any{"kind": "milestone", "text": "Draft page built"}))
	f.must(lead, "mission_check", args(map[string]any{"check": 1, "evidence": "Live at /pricing"}))
	f.must(judge, "mission_check", args(map[string]any{"check": 1, "percent": 100, "reason": "Verified"}))
	if _, err := f.call(lead, "mission_finish", args(nil)); err == nil || !strings.Contains(err.Error(), "2 (0%)") {
		t.Fatalf("finish with an unmet check: %v", err)
	}
	f.must(lead, "mission_check", args(map[string]any{"check": 2, "evidence": "Approval note from marketing"}))
	// 99 is not done: the mission percent must not round up to 100.
	f.must(judge, "mission_check", args(map[string]any{"check": 2, "percent": 99, "reason": "One typo left"}))
	if m := f.mission(id); m.Percent != 99 {
		t.Fatalf("percent = %d, want 99", m.Percent)
	}
	if _, err := f.call(lead, "mission_finish", args(nil)); err == nil {
		t.Fatal("finished at 99")
	}
	f.must(judge, "mission_check", args(map[string]any{"check": 2, "percent": 100, "reason": "Typo fixed"}))
	f.addWorker(id)
	if _, err := f.call(worker, "mission_finish", args(nil)); err == nil {
		t.Fatal("a worker finished the mission")
	}
	f.must(lead, "mission_finish", args(map[string]any{"summary": "Pricing page shipped."}))
	m := f.mission(id)
	if m.Status != statusDone || m.FinishedAt == "" || m.Percent != 100 {
		t.Fatalf("mission = %+v", m)
	}
	for _, part := range []string{"Pricing page shipped.", "Page is live: 100%", "Live at /pricing", "Draft page built"} {
		if !strings.Contains(m.Report, part) {
			t.Errorf("report lacks %q:\n%s", part, m.Report)
		}
	}
	if f.p.sentTo(lead, "stop and delete every agent") != 1 {
		t.Fatalf("lead was not asked to remove the team: %+v", f.p.sent)
	}
	if _, err := f.call(lead, "mission_report", args(map[string]any{"kind": "milestone", "text": "more"})); err == nil {
		t.Fatal("a finished mission took another report")
	}
}

func TestClarificationUsesAvailableApps(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"approvals": []any{"file changes"}})
	if f.p.sentTo(lead, "authorized communication apps") != 1 || f.p.sentTo(lead, "file changes") != 1 {
		t.Fatal("missing communication and approval instructions")
	}
	before := len(f.p.sent)
	args := map[string]any{"mission_id": id, "kind": "question", "text": "May I move the file?"}
	if _, err := f.call(lead, "mission_report", args); err == nil {
		t.Fatal("accepted retired question kind")
	}
	if code, _ := f.http(http.MethodPost, "/missions/"+itoa(id)+"/answer", map[string]string{"text": "yes"}); code < 400 {
		t.Fatal("answer action still available")
	}
	args["kind"] = "blocker"
	result := f.must(lead, "mission_report", args)
	if result["next"] != communicationGuidance || len(f.p.sent) != before || f.mission(id).Status != statusRunning {
		t.Fatal("a blocker should only record history and provide guidance")
	}
	if latest := f.review(id).Events[0]; latest.Kind != "blocker" {
		t.Fatal("missing blocker in history")
	}
	// With one open mission the lead does not need to pass its id.
	if _, err := f.call(lead, "mission_get", nil); err != nil {
		t.Fatalf("mission_get without an id: %v", err)
	}
}

func TestWatchHoldsTheMissionAtItsBudget(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"budget_usd": 1, "hard_stop": true})
	f.addWorker(id)
	now := time.Now().UTC()
	f.p.spend(lead, 0.30, now.Add(10*time.Second))
	f.p.spend(worker, 0.25, now.Add(20*time.Second))
	f.p.spend(outsider, 9, now.Add(20*time.Second)) // not on the team
	if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	m := f.mission(id)
	if m.Status != statusRunning || !m.SpendKnown || m.SpentUSD < 0.549 || m.SpentUSD > 0.551 {
		t.Fatalf("after the first pass: %+v", m)
	}
	// The same events are not counted twice.
	if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if m = f.mission(id); m.SpentUSD > 0.551 {
		t.Fatalf("spend counted twice: %v", m.SpentUSD)
	}
	f.p.spend(worker, 0.50, now.Add(150*time.Second))
	if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), now.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	m = f.mission(id)
	if m.Status != statusWaiting || m.WaitingReason != "budget" {
		t.Fatalf("over budget: %+v", m)
	}
	if f.p.sentTo(lead, "Pause every agent carrying the label "+m.Label) != 1 {
		t.Fatalf("lead was not told to pause: %+v", f.p.sent)
	}
	if err := f.app.control(f.ctx, m, "resume", controlBody{}); err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("resumed over budget: %v", err)
	}
	budget := 3.0
	if err := f.app.control(f.ctx, m, "limits", controlBody{BudgetUSD: &budget}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.control(f.ctx, f.mission(id), "resume", controlBody{}); err != nil {
		t.Fatalf("resume after raising the budget: %v", err)
	}
	if m = f.mission(id); m.Status != statusRunning || m.BudgetUSD != 3 {
		t.Fatalf("after resume: %+v", m)
	}
}

func TestWatchRemindsThenFlagsAStalledMission(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(nil)
	start := time.Now().UTC()
	pass := func(after time.Duration) *Mission {
		t.Helper()
		if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), start.Add(after)); err != nil {
			t.Fatal(err)
		}
		return f.mission(id)
	}
	if m := pass(10 * time.Minute); m.Status != statusRunning || f.p.sentTo(lead, "nothing has happened") != 0 {
		t.Fatal("reminded too early")
	}
	pass(21 * time.Minute)
	pass(25 * time.Minute)
	if f.p.sentTo(lead, "nothing has happened") != 1 {
		t.Fatalf("reminders = %d, want 1", f.p.sentTo(lead, "nothing has happened"))
	}
	// Activity resets the count.
	f.p.spend(lead, 0.01, start.Add(26*time.Minute))
	if m := pass(27 * time.Minute); m.Status != statusRunning || m.StallNudges != 0 {
		t.Fatalf("after activity: %+v", m)
	}
	pass(47 * time.Minute)
	if f.p.sentTo(lead, "nothing has happened") != 2 {
		t.Fatalf("no second reminder after a new quiet period")
	}
	if m := pass(70 * time.Minute); m.Status != statusWaiting || m.WaitingReason != "stalled" {
		t.Fatalf("stalled mission: %+v", m)
	}
	// A waiting mission is not reminded again.
	pass(120 * time.Minute)
	if f.p.sentTo(lead, "nothing has happened") != 2 {
		t.Fatal("a waiting mission was reminded")
	}
}

func TestWatchHoldsAtTheDeadlineAndTeamSize(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"hours": 1})
	if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), time.Now().UTC().Add(61*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if m := f.mission(id); m.Status != statusWaiting || m.WaitingReason != "deadline" {
		t.Fatalf("deadline: %+v", m)
	}
	if err := f.app.control(f.ctx, f.mission(id), "limits", controlBody{AddHours: 2}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.control(f.ctx, f.mission(id), "resume", controlBody{}); err != nil {
		t.Fatalf("resume after adding time: %v", err)
	}

	small := f.startMission(map[string]any{"max_agents": 0, "title": "Second"})
	f.addWorker(small)
	if _, err := f.app.store.db.Exec(`UPDATE missions SET max_agents=0 WHERE id=?`, small); err != nil {
		t.Fatal(err)
	}
	if err := f.app.watchOne(context.Background(), f.ctx, f.mission(small), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if m := f.mission(small); m.Status != statusRunning {
		t.Fatalf("no team limit, but: %+v", m)
	}
}

func (f *fixture) http(method, path string, body any) (int, map[string]any) {
	f.t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	rec := httptest.NewRecorder()
	if strings.HasPrefix(path, "/agents") {
		f.app.handleAgents(rec, req)
	} else {
		f.app.handleMissions(rec, req)
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestOperatorPageRoutes(t *testing.T) {
	f := newFixture(t)
	code, out := f.http(http.MethodPost, "/missions", map[string]any{
		"outcome": "Clean the CRM", "lead_agent_id": lead,
		"checks": []map[string]any{{"statement": "No duplicate contacts"}},
	})
	if code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, out)
	}
	id := int64(out["mission"].(map[string]any)["id"].(float64))
	if m := f.mission(id); m.JudgeAgentID != lead || m.CreatedByAgent != 0 || !m.KeepTeam {
		t.Fatalf("mission = %+v", m)
	}
	if code, out = f.http(http.MethodPost, "/missions", map[string]any{"outcome": "x"}); code != http.StatusBadRequest || out["error"] == nil {
		t.Fatalf("invalid create: %d %v", code, out)
	}
	code, out = f.http(http.MethodGet, "/missions", nil)
	if code != http.StatusOK || len(out["missions"].([]any)) != 1 {
		t.Fatalf("list: %d %v", code, out)
	}
	path := "/missions/" + itoa(id)
	if code, out = f.http(http.MethodGet, path, nil); code != http.StatusOK || len(out["checks"].([]any)) != 1 || len(out["team"].([]any)) != 1 {
		t.Fatalf("detail: %d %v", code, out)
	}
	if code, _ = f.http(http.MethodGet, "/missions/999", nil); code != http.StatusNotFound {
		t.Fatalf("missing mission: %d", code)
	}
	if code, out = f.http(http.MethodPost, path+"/pause", nil); code != http.StatusOK || out["mission"].(map[string]any)["status"] != statusPaused {
		t.Fatalf("pause: %d %v", code, out)
	}
	if f.p.sentTo(lead, "the operator paused the mission") != 1 {
		t.Fatal("lead was not told to pause")
	}
	if code, out = f.http(http.MethodPost, path+"/resume", nil); code != http.StatusOK || out["mission"].(map[string]any)["status"] != statusRunning {
		t.Fatalf("resume: %d %v", code, out)
	}
	// The operator overrules a check, but 100 still needs evidence.
	if code, out = f.http(http.MethodPost, path+"/verdict", map[string]any{"check": 1, "percent": 100, "reason": "I checked"}); code != http.StatusBadRequest {
		t.Fatalf("operator 100 without evidence: %d %v", code, out)
	}
	if code, out = f.http(http.MethodPost, path+"/verdict", map[string]any{"check": 1, "percent": 60, "reason": "Most are merged"}); code != http.StatusOK {
		t.Fatalf("operator verdict: %d %v", code, out)
	}
	check := out["checks"].([]any)[0].(map[string]any)
	if check["percent"] != float64(60) || check["judged_by_operator"] != true || out["mission"].(map[string]any)["percent"] != float64(60) {
		t.Fatalf("after the operator's verdict: %v", out)
	}
	if code, out = f.http(http.MethodPost, path+"/cancel", map[string]any{"text": "No longer needed"}); code != http.StatusOK || out["mission"].(map[string]any)["status"] != statusCancelled {
		t.Fatalf("cancel: %d %v", code, out)
	}
	if code, _ = f.http(http.MethodPost, path+"/pause", nil); code != http.StatusBadRequest {
		t.Fatalf("pause after cancel: %d", code)
	}
	if code, out = f.http(http.MethodGet, "/agents", nil); code != http.StatusOK || len(out["agents"].([]any)) != 3 {
		t.Fatalf("agents: %d %v", code, out)
	}
}

func TestSpendIsNotMeasuredWhenTheModelReportsNoCost(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"budget_usd": 1})
	now := time.Now().UTC()
	f.p.mu.Lock()
	f.p.costs = append(f.p.costs, sdk.TelemetryStreamEvent{AgentID: lead, Type: "llm.done", Time: now.Add(5 * time.Second), Data: json.RawMessage(`{"model":"free","tokens_in":10}`)})
	f.p.mu.Unlock()
	for _, after := range []time.Duration{time.Minute, 2 * time.Minute} {
		if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), now.Add(after)); err != nil {
			t.Fatal(err)
		}
	}
	m := f.mission(id)
	if m.SpendKnown || !m.SpendUnpriced || m.SpentUSD != 0 || m.Status != statusRunning {
		t.Fatalf("unpriced calls: %+v", m)
	}
	events, _ := f.app.store.Events(id, 0)
	notices := 0
	for _, event := range events {
		if event.Kind == "notice" && strings.Contains(event.Body, "set a token budget") {
			notices++
		}
	}
	if notices != 1 {
		t.Fatalf("notices = %d, want exactly 1", notices)
	}
	// A later priced call makes spend known; the unpriced mark stays.
	f.p.spend(lead, 0.2, now.Add(150*time.Second))
	if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), now.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if m = f.mission(id); !m.SpendKnown || !m.SpendUnpriced || m.SpentUSD < 0.19 {
		t.Fatalf("after a priced call: %+v", m)
	}
}

func TestASeparateJudgeCannotSupplyItsOwnEvidence(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(nil)
	if f.p.sentTo(lead, "never report a thread as an agent") != 1 || f.p.sentTo(judge, "verified yourself") != 1 {
		t.Fatalf("briefs lack the team and judging rules: %+v", f.p.sent)
	}
	f.must(judge, "mission_check", map[string]any{"mission_id": id, "check": 1, "evidence": "The lead told me it is done"})
	if _, err := f.call(judge, "mission_check", map[string]any{"mission_id": id, "check": 1, "percent": 100, "reason": "Accepted"}); err == nil || !strings.Contains(err.Error(), "judge's own evidence") {
		t.Fatalf("judge accepted its own evidence: %v", err)
	}
	// Below 100 the judge may still score, and team evidence unlocks 100.
	f.must(judge, "mission_check", map[string]any{"mission_id": id, "check": 1, "percent": 50, "reason": "Unverified"})
	f.must(lead, "mission_check", map[string]any{"mission_id": id, "check": 1, "evidence": "Live at /pricing"})
	f.must(judge, "mission_check", map[string]any{"mission_id": id, "check": 1, "percent": 100, "reason": "Loaded the page"})

	// When the lead is also the judge, its own evidence counts.
	out := f.must(helper, "mission_start", map[string]any{"outcome": "Solo", "lead_agent_id": lead, "checks": []any{map[string]any{"statement": "Done"}}})
	solo := int64(out["mission"].(map[string]any)["id"].(float64))
	f.must(lead, "mission_check", map[string]any{"mission_id": solo, "check": 1, "evidence": "Did it", "percent": 100, "reason": "Verified"})
}

func (p *platform) use(agentID int64, in, cached, out int, at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	data, _ := json.Marshal(map[string]any{"model": "plan", "tokens_in": in, "tokens_cached": cached, "tokens_out": out})
	p.costs = append(p.costs, sdk.TelemetryStreamEvent{AgentID: agentID, Type: "llm.done", Time: at, Data: data})
}

func TestTokenBudgetKeepsTheTeamAwareWithoutStopping(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"budget_tokens": 1000})
	if f.p.sentTo(lead, "1000 tokens in total") != 1 || f.p.sentTo(lead, "Nothing stops the mission at the budget") != 1 {
		t.Fatalf("the lead was not given the budget: %+v", f.p.sent)
	}
	f.addWorker(id)
	start := time.Now().UTC()
	pass := func(after time.Duration) *Mission {
		t.Helper()
		if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), start.Add(after)); err != nil {
			t.Fatal(err)
		}
		return f.mission(id)
	}
	// 300 in, of which 100 cached, plus 100 out: 300 tokens count.
	f.p.use(lead, 300, 100, 100, start.Add(10*time.Second))
	m := pass(time.Minute)
	if m.Budget.TokensUsed != 300 || m.Budget.TokensCached != 100 || m.Budget.UsedPercent != 30 || m.Budget.Over {
		t.Fatalf("after the first calls: %+v", m.Budget)
	}
	if f.p.sentTo(lead, "of the budget is used") != 0 {
		t.Fatal("told about the budget too early")
	}
	// Every reply carries the budget line, with the caller's own use.
	out := f.must(lead, "mission_report", map[string]any{"mission_id": id, "kind": "milestone", "text": "Plan made"})
	line, _ := out["budget"].(string)
	if !strings.Contains(line, "300 of 1000 tokens used (30%)") || !strings.Contains(line, "You have used 300 tokens") {
		t.Fatalf("budget line = %q", line)
	}
	f.p.use(worker, 250, 0, 50, start.Add(70*time.Second))
	pass(2 * time.Minute)
	pass(3 * time.Minute)
	if f.p.sentTo(lead, "60% of the budget is used") != 1 {
		t.Fatalf("half-way message: %+v", f.p.sent)
	}
	f.p.use(worker, 500, 0, 100, start.Add(190*time.Second))
	m = pass(4 * time.Minute)
	pass(5 * time.Minute)
	// 1200 of 1000: over, told once, and still running.
	if m.Status != statusRunning || !m.Budget.Over || m.Budget.UsedPercent != 120 {
		t.Fatalf("over budget: %s %+v", m.Status, m.Budget)
	}
	if f.p.sentTo(lead, "the budget is used up") != 1 || f.p.sentTo(lead, "It keeps running") != 1 {
		t.Fatalf("over-budget message: %+v", f.p.sent)
	}
	got := f.must(lead, "mission_get", map[string]any{"mission_id": id})
	for _, row := range got["team"].([]any) {
		member := row.(map[string]any)
		if member["id"] == float64(worker) && member["tokens"] != float64(900) {
			t.Fatalf("worker usage = %v", member["tokens"])
		}
	}
	if !strings.Contains(got["budget"].(map[string]any)["line"].(string), "over its budget") {
		t.Fatalf("budget block: %v", got["budget"])
	}
	// Raising the budget brings the mission back under it, and the marks
	// are told about again when the new budget reaches them.
	raised := int64(2000)
	if err := f.app.control(f.ctx, f.mission(id), "limits", controlBody{BudgetTokens: &raised}); err != nil {
		t.Fatal(err)
	}
	if m = f.mission(id); m.Budget.Over || m.Budget.UsedPercent != 60 {
		t.Fatalf("after raising: %+v", m.Budget)
	}
	f.p.use(worker, 500, 0, 0, start.Add(310*time.Second))
	pass(6 * time.Minute)
	if f.p.sentTo(lead, "85% of the budget is used") != 1 {
		t.Fatalf("no message at four fifths of the raised budget: %+v", f.p.sent)
	}
}

func TestHardStopHoldsATokenBudget(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"budget_tokens": 100, "hard_stop": true})
	start := time.Now().UTC()
	f.p.use(lead, 150, 0, 0, start.Add(5*time.Second))
	if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), start.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if m := f.mission(id); m.Status != statusWaiting || m.WaitingReason != "budget" {
		t.Fatalf("hard stop: %+v", m)
	}
	if err := f.app.control(f.ctx, f.mission(id), "resume", controlBody{}); err == nil {
		t.Fatal("resumed over a hard budget")
	}
}

// The hard stop used to be skipped when the message for a used-up budget had
// already been sent, so switching it on late never stopped anything.
func TestHardStopHoldsAMissionAlreadyOverItsBudget(t *testing.T) {
	yes, low := true, int64(100)
	for name, change := range map[string]controlBody{
		"switched on": {HardStop: &yes},
		"budget cut":  {HardStop: &yes, BudgetTokens: &low},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			budget := 100
			if change.BudgetTokens != nil {
				budget = 10000
			}
			id := f.startMission(map[string]any{"budget_tokens": budget})
			start := time.Now().UTC()
			f.p.use(lead, 150, 0, 0, start.Add(5*time.Second))
			if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), start.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			if m := f.mission(id); m.Status != statusRunning {
				t.Fatalf("before the hard stop: %s", m.Status)
			}
			if err := f.app.control(f.ctx, f.mission(id), "limits", change); err != nil {
				t.Fatal(err)
			}
			if m := f.mission(id); m.Status != statusWaiting || m.WaitingReason != "budget" {
				t.Fatalf("the hard stop did not hold: %s %s", m.Status, m.WaitingReason)
			}
			// Raising the budget lets it run, and the stop holds again.
			more := int64(300)
			if err := f.app.control(f.ctx, f.mission(id), "limits", controlBody{BudgetTokens: &more}); err != nil {
				t.Fatal(err)
			}
			if err := f.app.control(f.ctx, f.mission(id), "resume", controlBody{}); err != nil {
				t.Fatal(err)
			}
			f.p.use(lead, 500, 0, 0, start.Add(65*time.Second))
			if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), start.Add(2*time.Minute)); err != nil {
				t.Fatal(err)
			}
			if m := f.mission(id); m.Status != statusWaiting || m.WaitingReason != "budget" {
				t.Fatalf("the hard stop did not hold again: %s %s", m.Status, m.WaitingReason)
			}
		})
	}
}

// A mission saved as already told about its used-up budget must still stop.
func TestHardStopIgnoresMessagesAlreadySent(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"budget_tokens": 100, "hard_stop": true})
	if err := f.app.store.setBudgetMarks(id, 7, ""); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC()
	f.p.use(lead, 150, 0, 0, start.Add(5*time.Second))
	if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), start.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if m := f.mission(id); m.Status != statusWaiting || m.WaitingReason != "budget" {
		t.Fatalf("hard stop: %s %s", m.Status, m.WaitingReason)
	}
}

// A lead once finished a mission that was held at its hard stop.
func TestAHeldMissionCannotBeFinished(t *testing.T) {
	for _, held := range []struct{ status, reason string }{
		{statusPaused, ""}, {statusWaiting, "operator"}, {statusWaiting, "budget"}, {statusWaiting, "deadline"},
	} {
		f := newFixture(t)
		id := f.startMission(nil)
		checks, err := f.app.store.Checks(id)
		if err != nil {
			t.Fatal(err)
		}
		for _, check := range checks {
			f.must(lead, "mission_check", map[string]any{"mission_id": id, "check": check.Position, "evidence": "verified"})
			f.must(judge, "mission_check", map[string]any{"mission_id": id, "check": check.Position, "percent": 100, "reason": "met"})
		}
		if err := f.app.store.SetStatus(id, held.status, held.reason); err != nil {
			t.Fatal(err)
		}
		if _, err := f.call(lead, "mission_finish", map[string]any{"mission_id": id, "summary": "done"}); err == nil {
			t.Errorf("finished a mission that is %s %s", held.status, held.reason)
		}
		if err := f.app.store.SetStatus(id, statusRunning, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := f.call(lead, "mission_finish", map[string]any{"mission_id": id, "summary": "done"}); err != nil {
			t.Errorf("after the hold: %v", err)
		}
	}
}

func TestPaceRemindsOncePerWindowAndNeverStops(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"pace_amount": 500, "pace_window": "hour"})
	if f.p.sentTo(lead, "about 500 tokens per hour") != 1 {
		t.Fatalf("pace not in the start message: %+v", f.p.sent)
	}
	// Start at the top of an hour so the windows are known.
	hour := time.Now().UTC().Truncate(time.Hour).Add(time.Hour)
	if _, err := f.app.store.db.Exec(`UPDATE missions SET spend_scanned_at=?,last_activity_at=?,created_at=? WHERE id=?`,
		hour.Format(time.RFC3339), hour.Format(time.RFC3339), hour.Format(time.RFC3339), id); err != nil {
		t.Fatal(err)
	}
	pass := func(at time.Time) *Mission {
		t.Helper()
		if err := f.app.watchOne(context.Background(), f.ctx, f.mission(id), at); err != nil {
			t.Fatal(err)
		}
		return f.mission(id)
	}
	f.p.use(lead, 300, 0, 0, hour.Add(2*time.Minute))
	pass(hour.Add(3 * time.Minute))
	if f.p.sentTo(lead, "the pace for this hour is used up") != 0 {
		t.Fatal("reminded under the pace")
	}
	f.p.use(lead, 300, 0, 0, hour.Add(4*time.Minute))
	m := pass(hour.Add(5 * time.Minute))
	pass(hour.Add(6 * time.Minute))
	if f.p.sentTo(lead, "the pace for this hour is used up") != 1 || m.Status != statusRunning {
		t.Fatalf("pace reminder: status %s, %+v", m.Status, f.p.sent)
	}
	// The next hour starts empty, and is reminded about separately.
	next := hour.Add(time.Hour)
	if b, _ := f.app.store.budget(f.mission(id), next.Add(time.Minute)); b.PaceOver || b.PaceUsed != 0 {
		t.Fatalf("new window: %+v", b)
	}
	f.p.use(lead, 700, 0, 0, next.Add(2*time.Minute))
	pass(next.Add(3 * time.Minute))
	if f.p.sentTo(lead, "the pace for this hour is used up") != 2 {
		t.Fatalf("reminders = %d, want 2", f.p.sentTo(lead, "the pace for this hour is used up"))
	}
	for name, args := range map[string]map[string]any{
		"unit":   {"pace_amount": 1, "pace_unit": "credits"},
		"window": {"pace_amount": 1, "pace_window": "week"},
		"tokens": {"budget_tokens": -5},
	} {
		args["outcome"], args["lead_agent_id"], args["checks"] = "x", lead, []any{map[string]any{"statement": "x"}}
		if _, err := f.call(helper, "mission_start", args); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestAToolCallBringsUsageUpToDate(t *testing.T) {
	f := newFixture(t)
	id := f.startMission(map[string]any{"budget_tokens": 1000})
	// The last pass was a while ago and the team has used tokens since.
	past := time.Now().UTC().Add(-30 * time.Second)
	if _, err := f.app.store.db.Exec(`UPDATE missions SET spend_scanned_at=? WHERE id=?`, past.Format(time.RFC3339), id); err != nil {
		t.Fatal(err)
	}
	f.p.use(lead, 400, 0, 200, past.Add(10*time.Second))
	out := f.must(lead, "mission_report", map[string]any{"mission_id": id, "kind": "milestone", "text": "Half way"})
	if line, _ := out["budget"].(string); !strings.Contains(line, "600 of 1000 tokens used (60%)") {
		t.Fatalf("budget line was not refreshed: %q", line)
	}
	if f.p.sentTo(lead, "60% of the budget is used") != 1 {
		t.Fatalf("the half-way message did not go out on the refresh: %+v", f.p.sent)
	}
	// A second call straight after does not count the same calls again.
	out = f.must(lead, "mission_get", map[string]any{"mission_id": id})
	if used := out["budget"].(map[string]any)["tokens_used"]; used != float64(600) {
		t.Fatalf("tokens after a second call = %v", used)
	}
}

func TestRetireLegacyQuestions(t *testing.T) {
	migration, err := os.ReadFile("migrations/008_retire_questions.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{"budget", "question"} {
		t.Run(reason, func(t *testing.T) {
			f := newFixture(t)
			id := f.startMission(map[string]any{"approvals": []any{"file changes"}})
			before := len(f.p.sent)
			db := f.app.store.db
			if _, err := db.Exec("UPDATE missions SET status='waiting',waiting_reason=?,deadline_at='2025-01-01T00:00:00Z' WHERE id=?", reason, id); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("INSERT INTO mission_events (mission_id,kind,body,open,created_at) VALUES (?,'question','Original request',1,'2024-12-31T23:59:00Z')", id); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(string(migration)); err != nil {
				t.Fatal(err)
			}
			b := f.review(id)
			expected := reason
			if reason == "question" {
				expected = "operator"
			}
			var pending int
			if err := db.QueryRow("SELECT SUM(open) FROM mission_events WHERE mission_id=?", id).Scan(&pending); err != nil {
				t.Fatal(err)
			}
			if pending != 0 || b.Mission.Status != statusWaiting || b.Mission.WaitingReason != expected || b.Events[0].Body != "Original request" || len(f.p.sent) != before {
				t.Fatal("migration changed history, woke team or kept a pending question")
			}
			c := controlCaller()
			if _, err := f.chat(c, "mission_resume", id, b.ControlRevision, nil); err == nil || !strings.Contains(err.Error(), "deadline") {
				t.Fatal("deadline should still apply", err)
			}
			receipt, err := f.chat(c, "mission_set_limits", id, b.ControlRevision, map[string]any{"add_hours": 1})
			if err != nil {
				t.Fatal(err)
			}
			result, err := f.chat(c, "mission_resume", id, receipt["control_revision"].(int64), nil)
			if err != nil || result["status"] != statusRunning || len(f.p.sent) != before+1 {
				t.Fatal(result, err)
			}
			if !reflect.DeepEqual(f.mission(id).Approvals, []string{"file changes"}) || f.p.sentTo(lead, "resume never grants approval") != 2 {
				t.Fatal("approval instructions missing")
			}
		})
	}
}

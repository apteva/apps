package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/apteva/app-sdk/testkit"
)

func reviewService(t *testing.T) *service {
	t.Helper()
	p := &evalCampaignPlatformStub{t: t, definitions: map[string]EnvironmentDefinition{}}
	ctx := testkit.NewAppCtx(t, "apteva.yaml", testkit.WithProjectID("review"), testkit.WithPlatform(p))
	return newService(ctx, store{db: ctx.AppDB()})
}

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestPartialEditsAndEmptyCollections(t *testing.T) {
	s := reviewService(t)
	a := App{svc: s}
	suite, err := s.saveSuite(&Suite{ID: "suite", Name: "Initial", EnvironmentID: "env", ScheduleMinutes: 60, ContinuousTargets: []Target{{AgentID: 7}}, JudgeModel: "model"}, true)
	requireOK(t, err)
	b, err := json.Marshal(suite)
	requireOK(t, err)
	if !strings.Contains(string(b), `"cases":[]`) {
		t.Fatal(string(b))
	}
	_, err = a.toolSaveSuite(false)(s.ctx, map[string]any{"id": "suite", "name": "Edited"})
	requireOK(t, err)
	after, err := s.db.getSuite("suite")
	requireOK(t, err)
	if !after.Enabled || after.ScheduleMinutes != 60 || after.EnvironmentID != "env" || after.JudgeModel != "model" || len(after.ContinuousTargets) != 1 || after.Name != "Edited" {
		t.Fatal(after)
	}
	w := httptest.NewRecorder()
	a.handleSuite(w, httptest.NewRequest("PATCH", "/api/suites/suite", strings.NewReader(`{"enabled":false,"required_pass_rate":0}`)))
	after, err = s.db.getSuite("suite")
	requireOK(t, err)
	if w.Code != 200 || after.Enabled || after.RequiredPassRate != 0 || after.ScheduleMinutes != 60 || after.Name != "Edited" {
		t.Fatal(w.Code, after)
	}
	c, err := s.saveCase(&Case{ID: "voice", SuiteID: "suite", Name: "Voice", Prompt: "call", Mode: "voice", Voice: &VoiceCase{}, Goals: []Goal{{Text: "Resolve", Weight: 5, Critical: true}}}, true)
	requireOK(t, err)
	if c.TimeoutSeconds != 300 || c.Assertions == nil {
		t.Fatal(c)
	}
	_, err = s.saveCase(c, false)
	requireOK(t, err)
	w = httptest.NewRecorder()
	a.handleCase(w, httptest.NewRequest("PATCH", "/api/cases/voice", strings.NewReader(`{"name":"Edited"}`)))
	got, err := s.db.getCase("voice")
	requireOK(t, err)
	if w.Code != 200 || !reflect.DeepEqual(got.Goals, c.Goals) || got.Mode != "voice" || !got.Enabled || got.Name != "Edited" {
		t.Fatal(w.Code, got)
	}
}

func TestJudgePreflightAndExplicitOptOut(t *testing.T) {
	s := reviewService(t)
	suite, err := s.saveSuite(&Suite{ID: "suite", Name: "Suite"}, true)
	requireOK(t, err)
	c, err := s.saveCase(&Case{ID: "case", SuiteID: "suite", Name: "Only goals", Prompt: "Draft", Goals: []Goal{{Text: "Answer"}}}, true)
	requireOK(t, err)
	create := func(model string) (*Experiment, error) {
		return s.createExperiment("suite", "", "manual", []Target{{AgentID: 7}}, 1, 0, model)
	}
	if _, err = create(""); err == nil || !strings.Contains(err.Error(), "evaluation model") {
		t.Fatal(err)
	}
	rows, err := s.db.listExperiments(10)
	requireOK(t, err)
	if len(rows) > 0 {
		t.Fatal("ungradable work queued")
	}
	suite.JudgeModel = "unavailable"
	_, err = s.saveSuite(suite, false)
	requireOK(t, err)
	c.Assertions = []Assertion{{Name: "answer", Type: outputEqualsAssertionType, Equals: "hello"}}
	_, err = s.saveCase(c, false)
	requireOK(t, err)
	e, err := create("deterministic")
	requireOK(t, err)
	if e.JudgeModel != "" {
		t.Fatal(e.JudgeModel)
	}
}

func TestWorkersOverlapAndReserveSchedule(t *testing.T) {
	s := reviewService(t)
	a := App{svc: s}
	workers := a.Workers()
	ctx := s.ctx
	done := make(chan error, len(workers))
	for _, w := range workers {
		go func() { done <- w.Run(context.Background(), ctx) }()
	}
	for range workers {
		requireOK(t, <-done)
	}
	_, err := s.saveSuite(&Suite{ID: "suite", Name: "Scheduled", ScheduleMinutes: 60, ContinuousTargets: []Target{{AgentID: 7}}}, true)
	requireOK(t, err)
	_, err = s.saveCase(&Case{ID: "case", SuiteID: "suite", Name: "Test", Prompt: "Draft", Assertions: []Assertion{{Name: "answer", Type: outputEqualsAssertionType, Equals: "hello"}}}, true)
	requireOK(t, err)
	due, err := s.db.dueSuites(time.Now())
	requireOK(t, err)
	if len(due) != 1 {
		t.Fatal(due)
	}
	s.runnerMu.Lock()
	defer s.runnerMu.Unlock()
	requireOK(t, s.schedule(context.Background()))
	taken, err := s.db.reserveSchedule(due[0], time.Now())
	requireOK(t, err)
	rows, err := s.db.listExperiments(10)
	requireOK(t, err)
	if taken || len(rows) != 1 {
		t.Fatal(taken, rows)
	}
}

func TestInterruptedRunIsFinalizedOnce(t *testing.T) {
	db, r := cancellationRun(t)
	requireOK(t, db.updateRunProgress(r.ID, "agent_running", "orphan"))
	platform := &cancellationPlatformStub{stopCalls: make(chan string, 2), stopped: make(chan struct{})}
	s := newService(sdk.NewAppCtxForTest(nil, db.db, nil, platform, nil), db)
	for range 2 {
		requireOK(t, s.runNext(context.Background()))
	}
	e, err := db.getExperiment(r.ExperimentID)
	requireOK(t, err)
	got := e.Runs[0]
	if e.Status != "completed" || got.Stage != "interrupted" || got.OverallScore != nil || len(got.Attempts) != 1 || len(got.Attempts[0].Cleanup) == 0 || len(platform.stopCalls) != 1 {
		t.Fatal(got)
	}
}

func TestSummaryParityAndCompactHistory(t *testing.T) {
	db := testStore(t)
	c := Case{ID: "case", Name: "Example", Goals: []Goal{{Text: "Weighted", Weight: 3}}}
	for i, suite := range []string{"old", "recent", "recent"} {
		id := fmt.Sprintf("exp%d", i)
		e := Experiment{ID: id, SuiteID: suite, Name: "Test " + id, Targets: []Target{{AgentID: 1}}, Repetitions: 3, CreatedAt: time.Now().Add(time.Duration(i) * time.Minute)}
		if i == 1 {
			e.TriggerType = "schedule"
		}
		requireOK(t, db.createExperiment(&e, []Case{c}))
	}
	for i := 0; i < 2; i++ {
		r, err := db.claimRun()
		requireOK(t, err)
		r.Status = "error"
		if i == 0 {
			v := 90.
			r.OverallScore = &v
			r.Status = "pass"
			r.Execution = &sdk.RuntimeAgentExecution{Metrics: sdk.RuntimeAgentMetrics{TokensIn: 10, TokensOut: 2, CostUSD: 0.1}}
		}
		requireOK(t, db.finishRun(r))
	}
	requireOK(t, db.cancelExperiment("exp0"))
	full, err := db.getExperiment("exp0")
	requireOK(t, err)
	compact, err := db.experimentDetail("exp0", true)
	requireOK(t, err)
	rows, err := db.history(historyQuery{suite: "old", search: "TEST"})
	requireOK(t, err)
	if len(rows) != 1 || !reflect.DeepEqual(full.Summary, rows[0].Summary) || !reflect.DeepEqual(full.Summary, compact.Summary) {
		t.Fatalf("summary mismatch %+v %+v", full.Summary, rows)
	}
	if compact.Runs[0].Execution != nil || compact.Runs[0].CaseSnapshot.Goals[0].Weight != 3 {
		t.Fatal(compact.Runs[0])
	}
	sum := full.Summary
	if sum.AverageScore != 90 || sum.Targets[0].AverageScore != 90 || sum.Cancelled != 1 || sum.Scored != 1 || sum.Errors != 1 {
		t.Fatal(sum)
	}
	heads, err := db.history(historyQuery{latest: true})
	requireOK(t, err)
	if len(heads) != 3 {
		t.Fatal(heads)
	}
	page, err := db.history(historyQuery{limit: 1, offset: 1})
	requireOK(t, err)
	if len(page) != 1 || page[0].ID != "exp1" {
		t.Fatal(page)
	}
}

func TestUpgradeBackfillsEvidenceAndVoiceTimeout(t *testing.T) {
	db := migratedStore(t, 8)
	_, err := db.db.Exec(`
 INSERT INTO eval_experiments(id,suite_id,suite_revision,name,status,targets_json,created_at)
 VALUES('e','s',1,'Example','completed','[]','2026-01-01');
 INSERT INTO eval_runs(id,experiment_id,case_id,case_revision,target_index,repetition,status,case_snapshot_json,target_snapshot_json,execution_json,created_at)
 VALUES('old','e','c',1,0,1,'pass','{}','{}','{"metrics":{"cost_usd":0.25,"tokens_in":8,"tokens_out":3}}','2026-01-01');
 INSERT INTO eval_suites(id,name,created_at,updated_at) VALUES('s','Example','2026-01-01','2026-01-01');
 INSERT INTO eval_cases(id,suite_id,name,prompt,mode,timeout_seconds,created_at,updated_at)
 VALUES('c','s','Call','Test','voice',600,'2026-01-01','2026-01-01');`)
	requireOK(t, err)
	sql, err := os.ReadFile("migrations/009_history.sql")
	requireOK(t, err)
	_, err = db.db.Exec(string(sql))
	requireOK(t, err)
	var timeout, tokens int
	var cost float64
	requireOK(t, db.db.QueryRow("SELECT timeout_seconds,tokens,cost_usd FROM eval_runs JOIN eval_cases ON case_id=eval_cases.id WHERE eval_runs.id='old'").Scan(&timeout, &tokens, &cost))
	if timeout != 300 || tokens != 11 || cost != .25 {
		t.Fatal(timeout, tokens, cost)
	}
}

func TestExplicitRetryHasFreshEvidenceAndUniqueRepetition(t *testing.T) {
	db, r := cancellationRun(t)
	if _, err := db.retryRun(r); err == nil {
		t.Fatal("retried active run")
	}
	r.Status = "error"
	r.SimulationAttempt = 1
	r.VoiceCall = &EnvironmentVoiceCall{ID: "old"}
	r.Attempts = []RunAttempt{{Attempt: 2, Status: "error"}}
	requireOK(t, db.finishRun(r))
	for n := 2; n <= 3; n++ {
		retry, err := db.retryRun(r)
		requireOK(t, err)
		if retry.Repetition != n || retry.VoiceCall != nil || len(retry.Attempts) != 0 || retry.SimulationAttempt != 0 {
			t.Fatal(retry)
		}
	}
}

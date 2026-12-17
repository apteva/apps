package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/apteva/app-sdk/testkit"
)

// improvePlatformStub plays a returns desk whose agent only knows the
// store-credit rule when its directive states it. That makes the effect of a
// directive change observable without a model.
type improvePlatformStub struct {
	testkit.BasePlatformClient
	sdk.RuntimeClient
	t *testing.T

	directive, etag string
	updates         []sdk.AgentDirectiveUpdateRequest
	updateErr       error

	runs           int
	runDirective   map[string]string
	runPrompt      map[string]string
	spawnInputs    []map[string]any
	proposerInputs []string
	proposal       string
	proposerErr    error
	// slowCandidate makes runs under a replaced directive cost and take more.
	slowCandidate bool
}

const (
	weakDirective  = "You answer return requests for a shop. Reply with one word."
	creditRule     = "Returns after 14 days get store credit: reply CREDIT. Earlier returns: reply APPROVE."
	strongProposal = weakDirective + " " + creditRule
)

func newImproveStub(t *testing.T) *improvePlatformStub {
	proposal, _ := json.Marshal(map[string]any{"directive": strongProposal, "hypothesis": "The agent did not know the store-credit rule.", "changes": []string{"Added the 14-day store-credit rule."}})
	return &improvePlatformStub{t: t, directive: weakDirective, etag: "etag-1", runDirective: map[string]string{}, runPrompt: map[string]string{}, proposal: "Here is the change:\n" + string(proposal)}
}

func (s *improvePlatformStub) ListRuntimeCatalogAgents(string) ([]sdk.RuntimeCatalogAgent, error) {
	return []sdk.RuntimeCatalogAgent{{ID: 7, Name: "Returns Desk", Directive: s.directive, DirectiveETag: s.etag, ProjectID: "project-one"}}, nil
}

func (s *improvePlatformStub) UpdateAgentDirective(agentID int64, req sdk.AgentDirectiveUpdateRequest) (*sdk.RuntimeCatalogAgent, error) {
	if s.updateErr != nil {
		return nil, s.updateErr
	}
	if req.ExpectedETag != s.etag {
		return nil, errors.New("directive changed")
	}
	s.updates = append(s.updates, req)
	s.directive, s.etag = req.Directive, fmt.Sprintf("etag-%d", len(s.updates)+1)
	return &sdk.RuntimeCatalogAgent{ID: agentID, Name: "Returns Desk", Directive: s.directive, DirectiveETag: s.etag}, nil
}

func (s *improvePlatformStub) CallAppResult(app, tool string, input map[string]any, out any) error {
	var value any
	switch app + "/" + tool {
	case "llm/llm_models_list":
		value = LLMModels{Models: []LLMModel{{Provider: "opencode-go", ModelID: "kimi", GatewayModel: "opencode-go/kimi"}}}
	case "llm/llm_chat_complete":
		if s.proposerErr != nil {
			return s.proposerErr
		}
		raw, _ := json.Marshal(input)
		s.proposerInputs = append(s.proposerInputs, string(raw))
		value = map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": s.proposal}}}}
	case "environments/environment_catalog":
		value = map[string]any{"assertion_types": []string{"app_state"}}
	case "environments/environment_run_create":
		s.runs++
		value = EnvironmentRun{ID: fmt.Sprintf("env-%d", s.runs), RuntimeID: fmt.Sprintf("runtime-%d", s.runs), Status: "running"}
	case "environments/environment_agent_spawn":
		s.spawnInputs = append(s.spawnInputs, cloneMap(input))
		agent, _ := input["agent"].(map[string]any)
		directive, _ := agent["directive"].(string)
		if directive == "" {
			directive = s.directive
		}
		s.runDirective[input["run_id"].(string)] = directive
		value = sdk.RuntimeAgent{Alias: "main", Status: "paused"}
	case "environments/environment_agent_send":
		s.runPrompt[input["run_id"].(string)], _ = input["message"].(string)
		value = map[string]any{"ok": true}
	case "environments/environment_agent_control", "environments/environment_run_stop":
		value = map[string]any{"ok": true}
	case "environments/environment_agent_wait":
		id := input["run_id"].(string)
		directive, prompt := s.runDirective[id], s.runPrompt[id]
		reply := "APPROVE"
		switch {
		case strings.Contains(directive, "always CREDIT"):
			reply = "CREDIT"
		case strings.Contains(directive, "store credit") && strings.Contains(prompt, "late"):
			reply = "CREDIT"
		}
		started := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
		duration, cost := 10*time.Second, 0.01
		if s.slowCandidate && directive != weakDirective {
			duration, cost = 20*time.Second, 0.02
		}
		value = sdk.RuntimeAgentExecution{Status: "completed", ThreadID: "main", Turns: 2, StartedAt: started, FinishedAt: started.Add(duration),
			Trace:   []sdk.RuntimeTraceEvent{{Index: 1, ThreadID: "main", Role: "assistant", Content: reply}},
			Metrics: sdk.RuntimeAgentMetrics{LLMCalls: 2, TokensIn: 900, TokensOut: 100, CostUSD: cost, ToolCalls: 1}}
	default:
		s.t.Fatalf("unexpected app call %s/%s", app, tool)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// returnsSuite has one failing and one passing case on each side of the split.
func returnsSuite(t *testing.T, svc *service) {
	t.Helper()
	if _, err := svc.saveSuite(&Suite{ID: "returns", Name: "Returns desk"}, true); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		id, prompt, want string
		heldOut          bool
	}{
		{"train-late", "A customer returns shoes, late, after 30 days. TRAINING-MARKER", "CREDIT", false},
		{"train-early", "A customer returns a hat after 5 days.", "APPROVE", false},
		{"held-late", "A customer returns a coat, late, after 40 days. HELDOUT-MARKER", "CREDIT", true},
		{"held-early", "A customer returns socks after 3 days. HELDOUT-MARKER", "APPROVE", true},
	} {
		if _, err := svc.saveCase(&Case{ID: item.id, SuiteID: "returns", Name: item.id, Prompt: item.prompt, HeldOut: item.heldOut,
			Assertions: []Assertion{{Name: "decision", Type: outputEqualsAssertionType, Equals: item.want}}}, true); err != nil {
			t.Fatal(err)
		}
	}
}

func newImproveService(t *testing.T, platform *improvePlatformStub) *service {
	t.Helper()
	ctx := testkit.NewAppCtx(t, "apteva.yaml", testkit.WithProjectID("project-one"), testkit.WithPlatform(platform))
	return newService(ctx, store{db: ctx.AppDB()})
}

// settle runs queued evals and improvement steps until nothing moves.
func settle(t *testing.T, svc *service, id string) *Improvement {
	t.Helper()
	for range 200 {
		var queued int
		if err := svc.db.db.QueryRow(`SELECT COUNT(*) FROM eval_runs WHERE status='queued'`).Scan(&queued); err != nil {
			t.Fatal(err)
		}
		if queued > 0 {
			if err := svc.runNext(context.Background()); err != nil {
				t.Fatal(err)
			}
			continue
		}
		before, err := svc.db.getImprovement(id)
		if err != nil || before == nil {
			t.Fatalf("improvement=%v err=%v", before, err)
		}
		if err := svc.advanceImprovements(context.Background()); err != nil {
			t.Fatal(err)
		}
		after, _ := svc.db.getImprovement(id)
		if after.Status == before.Status {
			return after
		}
	}
	t.Fatal("improvement did not settle")
	return nil
}

func TestImprovementProposesComparesAndWaitsForApproval(t *testing.T) {
	platform := newImproveStub(t)
	svc := newImproveService(t, platform)
	returnsSuite(t, svc)

	started, err := svc.startImprovement(improvementInput{SuiteID: "returns", AgentID: 7, Repetitions: 2, ProposerModel: "kimi", JudgeModel: "deterministic"})
	if err != nil {
		t.Fatal(err)
	}
	if started.Status != improvementBaseline || started.BaseDirective != weakDirective || started.BaseETag != "etag-1" || started.ProposerModel != "opencode-go/kimi" {
		t.Fatalf("started=%+v", started)
	}
	item := settle(t, svc, started.ID)
	if item.Status != improvementReady || item.Error != "" {
		t.Fatalf("status=%s error=%s gate=%+v", item.Status, item.Error, item.Gate)
	}

	// The proposer saw the failing training case, the passing one as
	// behaviour to keep, and nothing held out.
	if len(platform.proposerInputs) != 1 {
		t.Fatalf("proposer calls=%d", len(platform.proposerInputs))
	}
	seen := platform.proposerInputs[0]
	if !strings.Contains(seen, "TRAINING-MARKER") || strings.Contains(seen, "HELDOUT-MARKER") {
		t.Fatalf("proposer input leaked or missed evidence: %s", seen)
	}
	var request struct {
		Messages []struct{ Content string } `json:"messages"`
	}
	var evidence struct {
		Failed  []FailureEvidence `json:"failed_tasks"`
		Passing []PassEvidence    `json:"passing_tasks"`
	}
	if err := json.Unmarshal([]byte(seen), &request); err != nil || len(request.Messages) != 2 {
		t.Fatalf("proposer request: %v %s", err, seen)
	}
	if err := json.Unmarshal([]byte(request.Messages[1].Content), &evidence); err != nil {
		t.Fatal(err)
	}
	if len(evidence.Failed) != 1 || len(evidence.Passing) != 1 || evidence.Passing[0].Case != "train-early" || evidence.Passing[0].Reply != "APPROVE" || !strings.Contains(evidence.Passing[0].Task, "returns a hat") {
		t.Fatalf("evidence=%+v", evidence)
	}
	if len(item.Failures) != 1 || item.Failures[0].CaseID != "train-late" || item.Failures[0].Failed != 2 || !strings.Contains(strings.Join(item.Failures[0].FailedChecks, " "), `expected "CREDIT", got "APPROVE"`) {
		t.Fatalf("failures=%+v", item.Failures)
	}
	if item.CandidateDirective != strongProposal || item.CandidateSource != "proposer" || len(item.Changes) != 1 {
		t.Fatalf("candidate=%q source=%q changes=%v", item.CandidateDirective, item.CandidateSource, item.Changes)
	}

	// Baseline: 2 training cases x 2. Comparison: candidate on all 4 cases x 2,
	// baseline on the 2 held-out cases x 2. The baseline never reruns training.
	var baselineRuns, comparisonRuns, wasted int
	_ = svc.db.db.QueryRow(`SELECT COUNT(*) FROM eval_runs WHERE experiment_id=?`, item.BaselineExperimentID).Scan(&baselineRuns)
	_ = svc.db.db.QueryRow(`SELECT COUNT(*) FROM eval_runs WHERE experiment_id=?`, item.ComparisonExperimentID).Scan(&comparisonRuns)
	_ = svc.db.db.QueryRow(`SELECT COUNT(*) FROM eval_runs WHERE experiment_id=? AND target_index=0 AND case_id LIKE 'train-%'`, item.ComparisonExperimentID).Scan(&wasted)
	if baselineRuns != 4 || comparisonRuns != 12 || wasted != 0 {
		t.Fatalf("baseline=%d comparison=%d wasted=%d", baselineRuns, comparisonRuns, wasted)
	}
	// Candidates run as the same agent with only the directive replaced.
	candidates := 0
	for _, input := range platform.spawnInputs {
		agent := input["agent"].(map[string]any)
		if agent["source_agent_id"] != float64(7) || agent["draft"] != nil {
			t.Fatalf("spawn=%v", agent)
		}
		if agent["directive"] == strongProposal {
			candidates++
		}
	}
	if candidates != 8 {
		t.Fatalf("candidate spawns=%d", candidates)
	}

	card, gate := item.Scorecard, item.Gate
	if card.Training.Baseline.PassRate != .5 || card.Training.Candidate.PassRate != 1 || card.HeldOut.Baseline.PassRate != .5 || card.HeldOut.Candidate.PassRate != 1 {
		t.Fatalf("scorecard=%+v", card)
	}
	if card.HeldOut.Candidate.ConsistentCases != 2 || card.HeldOut.Baseline.ConsistentCases != 1 || card.HeldOut.Baseline.AverageDurationMS != 10000 || card.HeldOut.Baseline.AverageCostUSD != 0.01 || card.HeldOut.Baseline.AverageTurns != 2 || len(card.Regressions) != 0 || len(card.Cases) != 4 || card.HeldOutLooks != 1 {
		t.Fatalf("scorecard detail=%+v", card)
	}
	if !gate.Passed || !gate.Generalizes || len(gate.NeedsAcceptance) != 0 {
		t.Fatalf("gate=%+v", gate)
	}

	// Nothing has touched the live agent yet.
	if len(platform.updates) != 0 || platform.directive != weakDirective {
		t.Fatalf("agent changed before approval: %+v", platform.updates)
	}
	promoted, err := svc.promoteImprovement(item.ID, false, "looks right")
	if err != nil {
		t.Fatal(err)
	}
	if promoted.Status != improvementPromoted || promoted.AppliedETag != "etag-2" || promoted.DecidedAt == nil || promoted.DecisionNote != "looks right" {
		t.Fatalf("promoted=%+v", promoted)
	}
	if len(platform.updates) != 1 || platform.updates[0].ExpectedETag != "etag-1" || platform.directive != strongProposal {
		t.Fatalf("updates=%+v", platform.updates)
	}
	if _, err := svc.promoteImprovement(item.ID, false, ""); err == nil {
		t.Fatal("a promoted improvement was promoted twice")
	}

	rolled, err := svc.rollbackImprovement(item.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if rolled.Status != improvementRolled || rolled.RolledBackAt == nil || platform.directive != weakDirective || platform.updates[1].ExpectedETag != "etag-2" {
		t.Fatalf("rolled=%+v updates=%+v", rolled, platform.updates)
	}
}

func TestImprovementBlocksCandidateThatBreaksHeldOutCases(t *testing.T) {
	platform := newImproveStub(t)
	svc := newImproveService(t, platform)
	returnsSuite(t, svc)

	started, err := svc.startImprovement(improvementInput{SuiteID: "returns", AgentID: 7, Repetitions: 1, JudgeModel: "deterministic", CandidateDirective: "For every return, always CREDIT."})
	if err != nil {
		t.Fatal(err)
	}
	item := settle(t, svc, started.ID)
	if item.Status != improvementBlocked || item.CandidateSource != "manual" || len(platform.proposerInputs) != 0 {
		t.Fatalf("status=%s source=%s proposer=%d", item.Status, item.CandidateSource, len(platform.proposerInputs))
	}
	failed := map[string]bool{}
	for _, check := range item.Gate.Checks {
		if check.Kind == "blocking" && !check.Passed {
			failed[check.Name] = true
		}
	}
	// Training went 1 of 2 to 1 of 2 (no gain) and both early cases flipped to failing.
	if !failed["training_improved"] || !failed["no_case_regressions"] || failed["enough_evidence"] || len(item.Scorecard.Regressions) != 2 {
		t.Fatalf("failed=%v regressions=%+v", failed, item.Scorecard.Regressions)
	}
	if _, err := svc.promoteImprovement(item.ID, true, ""); err == nil || len(platform.updates) != 0 {
		t.Fatalf("blocked candidate was promoted: err=%v updates=%v", err, platform.updates)
	}
	rejected, err := svc.rejectImprovement(item.ID, "breaks early returns")
	if err != nil || rejected.Status != improvementRejected {
		t.Fatalf("rejected=%+v err=%v", rejected, err)
	}
}

func TestImprovementCostIncreaseNeedsExplicitAcceptance(t *testing.T) {
	platform := newImproveStub(t)
	platform.slowCandidate = true
	svc := newImproveService(t, platform)
	returnsSuite(t, svc)

	started, err := svc.startImprovement(improvementInput{SuiteID: "returns", AgentID: 7, Repetitions: 1, ProposerModel: "opencode-go/kimi", JudgeModel: "deterministic"})
	if err != nil {
		t.Fatal(err)
	}
	item := settle(t, svc, started.ID)
	if item.Status != improvementReady || strings.Join(item.Gate.NeedsAcceptance, ",") != "cost_within_limit,latency_within_limit" {
		t.Fatalf("status=%s gate=%+v", item.Status, item.Gate)
	}
	if *item.Scorecard.HeldOut.CostChange != 1 || *item.Scorecard.HeldOut.LatencyChange != 1 {
		t.Fatalf("changes=%+v", item.Scorecard.HeldOut)
	}
	if _, err := svc.promoteImprovement(item.ID, false, ""); err == nil || !strings.Contains(err.Error(), "accept_tradeoffs") || len(platform.updates) != 0 {
		t.Fatalf("err=%v updates=%v", err, platform.updates)
	}
	if _, err := svc.promoteImprovement(item.ID, true, "worth it"); err != nil || len(platform.updates) != 1 {
		t.Fatalf("err=%v updates=%v", err, platform.updates)
	}
}

func TestImprovementStopsWhenAgentAlreadyPassesTraining(t *testing.T) {
	platform := newImproveStub(t)
	platform.directive = strongProposal
	svc := newImproveService(t, platform)
	returnsSuite(t, svc)
	started, err := svc.startImprovement(improvementInput{SuiteID: "returns", AgentID: 7, Repetitions: 1, ProposerModel: "kimi", JudgeModel: "deterministic"})
	if err != nil {
		t.Fatal(err)
	}
	item := settle(t, svc, started.ID)
	if item.Status != improvementNoFailure || len(platform.proposerInputs) != 0 || item.ComparisonExperimentID != "" || item.Scorecard.Training.Baseline.PassRate != 1 {
		t.Fatalf("item=%+v", item)
	}
}

func TestImprovementRecordsProposerFailureAndStaleDirective(t *testing.T) {
	platform := newImproveStub(t)
	platform.proposal = `{"directive":"` + weakDirective + `","hypothesis":"none"}`
	svc := newImproveService(t, platform)
	returnsSuite(t, svc)
	started, err := svc.startImprovement(improvementInput{SuiteID: "returns", AgentID: 7, Repetitions: 1, ProposerModel: "kimi", JudgeModel: "deterministic"})
	if err != nil {
		t.Fatal(err)
	}
	item := settle(t, svc, started.ID)
	if item.Status != improvementFailed || !strings.Contains(item.Error, "unchanged") {
		t.Fatalf("status=%s error=%q", item.Status, item.Error)
	}

	// A directive edited while a candidate waits makes promotion refuse.
	platform.proposal = newImproveStub(t).proposal
	second, err := svc.startImprovement(improvementInput{SuiteID: "returns", AgentID: 7, Repetitions: 1, ProposerModel: "kimi", JudgeModel: "deterministic"})
	if err != nil {
		t.Fatal(err)
	}
	ready := settle(t, svc, second.ID)
	if ready.Status != improvementReady {
		t.Fatalf("status=%s error=%s", ready.Status, ready.Error)
	}
	platform.directive, platform.etag = "Edited by hand.", "etag-hand"
	if _, err := svc.promoteImprovement(ready.ID, false, ""); err == nil || platform.directive != "Edited by hand." {
		t.Fatalf("stale candidate overwrote a hand edit: err=%v", err)
	}
	if after, _ := svc.db.getImprovement(ready.ID); after.Status != improvementReady {
		t.Fatalf("status=%s", after.Status)
	}
}

func TestImprovementStartValidation(t *testing.T) {
	platform := newImproveStub(t)
	svc := newImproveService(t, platform)
	if _, err := svc.saveSuite(&Suite{ID: "flat", Name: "No split"}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.saveCase(&Case{ID: "only", SuiteID: "flat", Name: "only", Prompt: "p", Assertions: []Assertion{{Name: "d", Type: outputEqualsAssertionType, Equals: "x"}}}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.startImprovement(improvementInput{SuiteID: "flat", AgentID: 7, ProposerModel: "kimi"}); err == nil || !strings.Contains(err.Error(), "held-out") {
		t.Fatalf("err=%v", err)
	}
	returnsSuite(t, svc)
	for name, input := range map[string]improvementInput{
		"no agent":       {SuiteID: "returns", ProposerModel: "kimi"},
		"no proposer":    {SuiteID: "returns", AgentID: 7},
		"unknown model":  {SuiteID: "returns", AgentID: 7, ProposerModel: "nope"},
		"same directive": {SuiteID: "returns", AgentID: 7, CandidateDirective: weakDirective, JudgeModel: "deterministic"},
	} {
		if _, err := svc.startImprovement(input); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	var experiments int
	_ = svc.db.db.QueryRow(`SELECT COUNT(*) FROM eval_experiments WHERE cancel_requested_at IS NULL`).Scan(&experiments)
	if experiments != 0 {
		t.Fatalf("rejected starts left %d live experiments", experiments)
	}
	first, err := svc.startImprovement(improvementInput{SuiteID: "returns", AgentID: 7, ProposerModel: "kimi", JudgeModel: "deterministic"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.startImprovement(improvementInput{SuiteID: "returns", AgentID: 7, ProposerModel: "kimi", JudgeModel: "deterministic"}); err == nil {
		t.Fatal("two improvements ran at once for one agent")
	}
	cancelled, err := svc.cancelImprovement(first.ID)
	if err != nil || cancelled.Status != improvementCancelled {
		t.Fatalf("cancelled=%+v err=%v", cancelled, err)
	}
	if err := svc.advanceImprovements(context.Background()); err != nil {
		t.Fatal(err)
	}
	if after, _ := svc.db.getImprovement(first.ID); after.Status != improvementCancelled {
		t.Fatalf("status=%s", after.Status)
	}
}

func TestExperimentCaseFilterAndComparison(t *testing.T) {
	platform := newImproveStub(t)
	svc := newImproveService(t, platform)
	returnsSuite(t, svc)
	if _, err := svc.createExperimentWith("returns", "", "manual", []Target{{AgentID: 7}}, 1, 0, "deterministic", experimentOptions{caseFilter: "held_out"}); err != nil {
		t.Fatal(err)
	}
	var training int
	_ = svc.db.db.QueryRow(`SELECT COUNT(*) FROM eval_runs WHERE case_id LIKE 'train-%'`).Scan(&training)
	if training != 0 {
		t.Fatalf("held_out filter queued %d training runs", training)
	}

	experiment, err := svc.createExperiment("returns", "side by side", "manual", []Target{{AgentID: 7}, {AgentID: 7, CandidateDirective: "For every return, always CREDIT."}}, 2, 0, "deterministic")
	if err != nil {
		t.Fatal(err)
	}
	if experiment.Targets[1].AgentName != "Returns Desk (candidate)" || experiment.Targets[1].Directive != "For every return, always CREDIT." {
		t.Fatalf("target=%+v", experiment.Targets[1])
	}
	for range 40 {
		if err := svc.runNext(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	done, err := svc.db.getExperiment(experiment.ID)
	if err != nil || done.Status != "completed" {
		t.Fatalf("experiment=%+v err=%v", done, err)
	}
	// Candidate runs never leave a one-click suggestion against the live agent.
	var suggestions int
	_ = svc.db.db.QueryRow(`SELECT COUNT(*) FROM eval_suggestions`).Scan(&suggestions)
	if suggestions != 0 {
		t.Fatalf("suggestions=%d", suggestions)
	}
	if done.Summary.Targets[0].AverageDurationMS != 10000 || done.Summary.Targets[0].AverageTurns != 2 || done.Summary.Targets[0].AverageToolCalls != 1 {
		t.Fatalf("summary=%+v", done.Summary.Targets[0])
	}
	compact, err := svc.db.experimentDetail(experiment.ID, true)
	if err != nil || compact.Summary.Targets[0].AverageDurationMS != 10000 {
		t.Fatalf("compact=%+v err=%v", compact.Summary, err)
	}
	comparison, err := svc.db.compareExperiment(done)
	if err != nil {
		t.Fatal(err)
	}
	if len(comparison.Cases) != 4 || len(comparison.Stats) != 2 || comparison.Stats[0].PassRate != .5 || comparison.Stats[1].PassRate != .5 || comparison.Stats[0].P95DurationMS != 10000 {
		t.Fatalf("comparison=%+v", comparison)
	}
	regressed := map[string]int{}
	for _, item := range comparison.Regressions {
		regressed[item.CaseID] = item.ExtraFailures
	}
	if len(regressed) != 2 || regressed["train-early"] != 2 || regressed["held-early"] != 2 {
		t.Fatalf("regressions=%+v", comparison.Regressions)
	}
	raw, _ := json.Marshal(comparison)
	var flat map[string]any
	_ = json.Unmarshal(raw, &flat)
	// Existing clients read the summary fields at the top level.
	if flat["pass_rate"] == nil || flat["targets"] == nil || flat["regressions"] == nil {
		t.Fatalf("comparison JSON=%s", raw)
	}
}

func TestGateRules(t *testing.T) {
	side := func(passed, scored int) SideStats {
		return SideStats{Runs: scored, Scored: scored, Passed: passed, PassRate: float64(passed) / float64(scored), AverageDurationMS: 1000, AverageCostUSD: 1}
	}
	card := func(tb, tc, hb, hc SideStats) *Scorecard {
		return &Scorecard{Training: SplitScore{Baseline: tb, Candidate: tc}, HeldOut: SplitScore{Baseline: hb, Candidate: hc}}
	}
	limits := Thresholds{}.withDefaults(5)

	// Held-out already perfect: promotable, but the gate says it proves no gain.
	gate := decideGate(card(side(5, 10), side(9, 10), side(10, 10), side(10, 10)), limits)
	if !gate.Passed || gate.Generalizes {
		t.Fatalf("gate=%+v", gate)
	}
	// Held-out got worse.
	if gate := decideGate(card(side(5, 10), side(9, 10), side(10, 10), side(9, 10)), limits); gate.Passed {
		t.Fatalf("gate=%+v", gate)
	}
	// No graded candidate runs is never a pass.
	empty := card(side(5, 10), side(9, 10), side(5, 10), SideStats{Runs: 10, Errors: 10})
	if gate := decideGate(empty, limits); gate.Passed {
		t.Fatalf("gate=%+v", gate)
	}
	// With five repetitions one extra failure on a case is tolerated, two are not.
	one := card(side(5, 10), side(9, 10), side(8, 10), side(9, 10))
	one.Regressions = []ScoreCase{{Name: "c", HeldOut: true, Baseline: CaseSide{Scored: 5, Passed: 5}, Candidate: CaseSide{Scored: 5, Passed: 4}}}
	if gate := decideGate(one, limits); !gate.Passed {
		t.Fatalf("gate=%+v", gate)
	}
	one.Regressions[0].Candidate.Passed = 3
	if gate := decideGate(one, limits); gate.Passed {
		t.Fatalf("gate=%+v", gate)
	}
	if strict := (Thresholds{}).withDefaults(3); *strict.AllowedCaseDrop != 0 {
		t.Fatalf("limits=%+v", strict)
	}
	if got := percentile([]float64{5, 1, 4, 2, 3}, 95); got != 5 {
		t.Fatalf("p95=%v", got)
	}
	if got := percentile([]float64{5, 1, 4, 2, 3}, 50); got != 3 {
		t.Fatalf("p50=%v", got)
	}
	if extraFailures(CaseSide{Scored: 4, Passed: 4}, CaseSide{Scored: 2, Passed: 1}) != 2 {
		t.Fatal("extra failures are not scaled to the baseline sample")
	}
}

func TestMigration010BackfillsLatencyFromStoredExecutions(t *testing.T) {
	db := migratedStore(t, 9)
	execution := `{"status":"completed","turns":4,"started_at":"2026-12-16T09:00:00Z","finished_at":"2026-12-16T09:00:42.5Z","metrics":{"tool_calls":6}}`
	if _, err := db.db.Exec(`INSERT INTO eval_experiments(id,suite_id,suite_revision,name,status,targets_json,created_at) VALUES('e',' s',1,'n','completed','[]','2026-12-16T09:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	for id, raw := range map[string]any{"with": execution, "without": nil, "broken": "{"} {
		if _, err := db.db.Exec(`INSERT INTO eval_runs(id,experiment_id,case_id,case_revision,target_index,repetition,status,case_snapshot_json,target_snapshot_json,execution_json,created_at) VALUES(?,'e','c',1,0,1,'pass','{}','{}',?,'2026-12-16T09:00:00Z')`, id, raw); err != nil {
			t.Fatal(err)
		}
	}
	migration, err := os.ReadFile("migrations/010_improvement.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec(string(migration)); err != nil {
		t.Fatal(err)
	}
	var duration, turns, tools int
	if err := db.db.QueryRow(`SELECT duration_ms,turns,tool_calls FROM eval_runs WHERE id='with'`).Scan(&duration, &turns, &tools); err != nil {
		t.Fatal(err)
	}
	if duration != 42500 || turns != 4 || tools != 6 {
		t.Fatalf("duration=%d turns=%d tools=%d", duration, turns, tools)
	}
	if err := db.db.QueryRow(`SELECT duration_ms+turns+tool_calls FROM eval_runs WHERE id='broken'`).Scan(&duration); err != nil || duration != 0 {
		t.Fatalf("broken row=%d err=%v", duration, err)
	}
}

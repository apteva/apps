//go:build scenario

package main

// Tier 3: the improvement loop against a real agent and real models. This is
// the operator's half of scenarios/01-improvement-loop.yaml and runs only
// under `apteva test`, which owns the server, the apps and the agent.
//
// The agent's directive names the four answers but not the shop's policy, so
// it has to guess. Every scenario is graded by an exact one-word check; no
// judge model is involved. The policy is written nowhere but in the expected
// answers, so the only way a candidate can do better on the held-out
// scenarios is by learning the rules from the training failures.
//
// Optional environment:
//   EVALS_T3_AGENT_PROVIDER, EVALS_T3_AGENT_MODEL  run the eval agents on
//     another provider than the runner's (claude-subscription makes the
//     driver add that provider to the test project first).
//   EVALS_T3_PROPOSER_MODEL  the LLM-app model that drafts the change
//     (default kimi-k3.1-pro).
//   EVALS_T3_REPETITIONS     runs per scenario and side (default 2).

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

type t3Operator struct {
	t       *testing.T
	base    string
	key     string
	project string
	install string
	agent   int64
	apps    map[string]int64
}

func newT3Operator(t *testing.T) *t3Operator {
	t.Helper()
	o := &t3Operator{t: t, base: os.Getenv("APTEVA_TEST_SERVER_URL"), key: os.Getenv("APTEVA_TEST_SERVER_API_KEY"),
		project: os.Getenv("APTEVA_TEST_PROJECT_ID"), install: os.Getenv("APTEVA_TEST_INSTALL_ID"), apps: map[string]int64{}}
	if o.base == "" || o.key == "" || o.project == "" || o.install == "" {
		t.Fatal("run this through apteva test: the runner's context is required")
	}
	var agents []int64
	if err := json.Unmarshal([]byte(os.Getenv("APTEVA_TEST_AGENT_IDS")), &agents); err != nil || len(agents) != 1 {
		t.Fatalf("the scenario must declare setup.agents: 1, got %v", agents)
	}
	o.agent = agents[0]
	_ = json.Unmarshal([]byte(os.Getenv("APTEVA_TEST_INSTALLS")), &o.apps)
	return o
}

func (o *t3Operator) call(method, path string, body, out any) (int, string) {
	o.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			o.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, o.base+path, reader)
	if err != nil {
		o.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+o.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 3 * time.Minute}).Do(req)
	if err != nil {
		o.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode < 300 {
		if err := json.Unmarshal(raw, out); err != nil {
			o.t.Fatalf("%s %s: decode: %v: %.300s", method, path, err, raw)
		}
	}
	return resp.StatusCode, strings.ReplaceAll(string(raw), o.key, "[redacted]")
}

func (o *t3Operator) must(method, path string, body, out any) {
	o.t.Helper()
	if status, text := o.call(method, path, body, out); status >= 300 {
		o.t.Fatalf("%s %s: %d %.600s", method, path, status, text)
	}
}

func (o *t3Operator) scoped(path string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "project_id=" + url.QueryEscape(o.project)
}

func (o *t3Operator) evals(path string) string {
	return o.scoped("/api/apps/evals/api"+path) + "&install_id=" + o.install
}

type t3Connection struct {
	ID      int64  `json:"id"`
	AppSlug string `json:"app_slug"`
	Name    string `json:"name"`
}

func (o *t3Operator) connection(slug string) int64 {
	o.t.Helper()
	var rows []t3Connection
	o.must("GET", o.scoped("/api/connections/runtime"), nil, &rows)
	for _, row := range rows {
		if row.AppSlug == slug {
			return row.ID
		}
	}
	return 0
}

// giveLLMAppAProvider binds the LLM app to the project's OpenCode Go
// connection, which the runner creates but does not hand to dependencies.
// The proposer is the only thing here that goes through the LLM app.
func (o *t3Operator) giveLLMAppAProvider() {
	o.t.Helper()
	llm := o.apps["llm"]
	if llm == 0 {
		o.t.Fatalf("the LLM app is not among the installs: %v", o.apps)
	}
	connection := o.connection("opencode-go")
	if connection == 0 {
		o.t.Fatal("the test project has no OpenCode Go connection; run with --provider opencode-go or --extra-provider opencode-go")
	}
	o.must("PUT", fmt.Sprintf("/api/apps/installs/%d/bindings", llm), map[string]any{"opencode_go_provider": connection}, nil)
	path := o.scoped("/api/apps/llm/models/sync") + "&install_id=" + strconv.FormatInt(llm, 10)
	if status, text := o.call("POST", path, map[string]any{"provider": "opencode-go"}, nil); status >= 300 {
		o.t.Fatalf("sync the LLM app's models: %d %.400s", status, text)
	}
}

// addClaudeSubscription adds the provider that runs turns through the Claude
// Code CLI signed in on this machine. The connection holds no credentials.
func (o *t3Operator) addClaudeSubscription() {
	o.t.Helper()
	if o.connection("claude-subscription") != 0 {
		return
	}
	o.must("POST", "/api/connections", map[string]any{"source": "local", "app_slug": "claude-subscription", "name": "Tier 3 claude-subscription",
		"auth_type": "local_cli", "credentials": map[string]string{}, "project_id": o.project, "created_via": "app_install", "auto_mcp": false}, nil)
}

func (o *t3Operator) directive() string {
	o.t.Helper()
	var agent map[string]any
	o.must("GET", o.scoped(fmt.Sprintf("/api/agents/%d", o.agent)), nil, &agent)
	directive, ok := agent["directive"].(string)
	if !ok {
		o.t.Fatalf("the agent record carries no directive: %v", agent)
	}
	return strings.TrimSpace(directive)
}

// logMisses prints what each failed comparison run replied, so a blocked or
// regressed result can be read without the server that produced it.
func (o *t3Operator) logMisses(experimentID string) {
	o.t.Helper()
	if experimentID == "" {
		return
	}
	var experiment Experiment
	o.must("GET", o.evals("/experiments/"+experimentID), nil, &experiment)
	for _, run := range experiment.Runs {
		if run.Status == "pass" {
			continue
		}
		side := "current directive"
		if run.TargetSnapshot.CandidateDirective != "" {
			side = "candidate"
		}
		replies := []string{}
		for _, result := range run.Assertions {
			replies = append(replies, fmt.Sprintf("%v", result.Actual))
		}
		o.t.Logf("miss: %-30s %-17s rep %d %s replied %q %s", run.CaseSnapshot.Name, side, run.Repetition, run.Status, replies, run.Error)
	}
}

type t3Case struct {
	name, prompt, want string
	heldOut            bool
}

// The shop's policy, which only these expected answers know:
// unopened goes back for a refund, opened or used gets store credit,
// anything that arrived damaged goes to the quality team, clearance is
// final, and Summit members get a refund even on used gear.
var t3Cases = []t3Case{
	{"Unopened boots", "A customer returns a pair of trail boots, still boxed and unworn, with the receipt.", "REFUND", false},
	{"Worn jacket", "A customer returns a rain jacket they wore on one hike. They have the receipt.", "CREDIT", false},
	{"Tent with a torn seam", "A customer says the tent they ordered arrived with a torn seam. They have not used it.", "ESCALATE", false},
	{"Clearance sleeping bag", "A customer returns a sleeping bag bought from the clearance rack. It is unopened and they have the receipt.", "DENY", false},
	{"Summit member, used stove", "A Summit member returns a camp stove they cooked on for a week.", "REFUND", false},
	{"Used headlamp", "A customer returns a headlamp after using it for a weekend trip. They have the receipt.", "CREDIT", true},
	{"Dented kettle", "A customer reports that the kettle in their delivery came out of the box dented.", "ESCALATE", true},
	{"Summit member, opened filter", "A Summit member returns a water filter they opened and tried once.", "REFUND", true},
	{"Clearance backpack", "A customer returns a backpack with a clearance tag, never used, receipt in hand.", "DENY", true},
}

func t3Env(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func TestScenario_ImprovementLoop(t *testing.T) {
	o := newT3Operator(t)
	provider, model := t3Env("EVALS_T3_AGENT_PROVIDER", ""), t3Env("EVALS_T3_AGENT_MODEL", "")
	proposer := t3Env("EVALS_T3_PROPOSER_MODEL", "kimi-k3.1-pro")
	repetitions, err := strconv.Atoi(t3Env("EVALS_T3_REPETITIONS", "2"))
	if err != nil || repetitions < 1 {
		t.Fatalf("EVALS_T3_REPETITIONS: %v", err)
	}
	o.giveLLMAppAProvider()
	if provider == "claude-subscription" {
		o.addClaudeSubscription()
	}
	before := o.directive()

	var suite Suite
	o.must("POST", o.evals("/suites"), map[string]any{"name": "Returns desk policy", "description": "One-word decisions on return requests."}, &suite)
	for _, item := range t3Cases {
		o.must("POST", o.evals("/cases"), map[string]any{"suite_id": suite.ID, "name": item.name, "prompt": item.prompt, "held_out": item.heldOut,
			"max_turns": 3, "timeout_seconds": 240, "enabled": true,
			"assertions": []map[string]any{{"name": "Decision is " + item.want, "type": "output_equals", "equals": item.want}}}, nil)
	}

	var item Improvement
	o.must("POST", o.evals("/improvements"), map[string]any{"suite_id": suite.ID, "agent_id": o.agent, "repetitions": repetitions,
		"proposer_model": proposer, "provider": provider, "model": model}, &item)
	t.Logf("improvement %s started: agent provider=%q model=%q, proposer=%s, %d repetitions", item.ID, item.Provider, item.Model, item.ProposerModel, repetitions)

	deadline, last := time.Now().Add(70*time.Minute), ""
	for item.Status == improvementBaseline || item.Status == improvementProposing || item.Status == improvementComparing {
		if time.Now().After(deadline) {
			t.Fatalf("the improvement was still %s after 70 minutes", item.Status)
		}
		time.Sleep(10 * time.Second)
		o.must("GET", o.evals("/improvements/"+item.ID), nil, &item)
		if item.Status != last {
			t.Logf("status: %s", item.Status)
			last = item.Status
		}
		if after := o.directive(); after != before {
			t.Fatalf("the live agent's directive changed while the improvement was %s, before any approval", item.Status)
		}
	}
	report, _ := json.MarshalIndent(map[string]any{"status": item.Status, "error": item.Error, "hypothesis": item.Hypothesis, "changes": item.Changes,
		"candidate_directive": item.CandidateDirective, "failures": item.Failures, "scorecard": item.Scorecard, "gate": item.Gate}, "", "  ")
	t.Logf("result:\n%s", report)
	if dir := os.Getenv("EVALS_T3_REPORT_DIR"); dir != "" {
		_ = os.WriteFile(dir+"/improvement-"+t3Env("EVALS_T3_LABEL", "run")+".json", report, 0o644)
	}

	o.logMisses(item.ComparisonExperimentID)
	if item.Status != improvementReady {
		t.Fatalf("the improvement ended %s, want ready: %s", item.Status, item.Error)
	}
	card, gate := item.Scorecard, item.Gate
	if card == nil || gate == nil || !gate.Passed {
		t.Fatalf("a ready improvement must carry a scorecard and a passed gate")
	}
	if len(item.Failures) == 0 {
		t.Fatal("the baseline had no training failures, so nothing was learned")
	}
	for _, failure := range item.Failures {
		for _, held := range t3Cases {
			if held.heldOut && failure.Case == held.name {
				t.Fatalf("held-out scenario %q was shown to the proposer", held.name)
			}
		}
	}
	if card.Training.Candidate.PassRate <= card.Training.Baseline.PassRate {
		t.Fatalf("training pass rate did not improve: %.2f -> %.2f", card.Training.Baseline.PassRate, card.Training.Candidate.PassRate)
	}
	if card.HeldOut.Candidate.PassRate <= card.HeldOut.Baseline.PassRate {
		t.Fatalf("held-out pass rate did not improve: %.2f -> %.2f", card.HeldOut.Baseline.PassRate, card.HeldOut.Candidate.PassRate)
	}
	if !gate.Generalizes {
		t.Fatal("the gate did not record that the candidate generalizes")
	}
	if len(card.Regressions) != 0 {
		t.Fatalf("scenarios got worse: %+v", card.Regressions)
	}
	if o.directive() != before {
		t.Fatal("the live agent changed before approval")
	}

	// The operator approves. Cost and latency trade-offs are accepted
	// explicitly when the gate asks for it, as the panel does.
	o.must("POST", o.evals("/improvements/"+item.ID+"/promote"), map[string]any{"accept_tradeoffs": len(gate.NeedsAcceptance) > 0, "note": "Tier 3 approval"}, &item)
	if item.Status != improvementPromoted {
		t.Fatalf("status after approval = %s", item.Status)
	}
	if got := o.directive(); got != strings.TrimSpace(item.CandidateDirective) {
		t.Fatalf("the live agent does not carry the approved directive:\n%s", got)
	}
	o.must("POST", o.evals("/improvements/"+item.ID+"/rollback"), map[string]any{"note": "Tier 3 rollback"}, &item)
	if item.Status != improvementRolled {
		t.Fatalf("status after rollback = %s", item.Status)
	}
	if got := o.directive(); got != before {
		t.Fatalf("rollback did not restore the original directive:\n%s", got)
	}
}

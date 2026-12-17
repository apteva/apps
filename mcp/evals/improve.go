package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// An improvement takes one agent through one round of the loop:
//
//	baseline_running  the agent's current directive runs on the training cases
//	proposing         a model reads the training failures and drafts a directive
//	comparing         the candidate runs on every case, the baseline on held-out
//	ready | blocked   the gate has compared them; a person decides
//	promoted          a person approved it and the live directive was replaced
//
// The live agent is never touched before that approval. Candidates run as a
// copy of the agent inside isolated environments.
const (
	improvementBaseline  = "baseline_running"
	improvementProposing = "proposing"
	improvementComparing = "comparing"
	improvementReady     = "ready"
	improvementBlocked   = "blocked"
	improvementNoFailure = "no_failures"
	improvementPromoted  = "promoted"
	improvementRejected  = "rejected"
	improvementRolled    = "rolled_back"
	improvementCancelled = "cancelled"
	improvementFailed    = "failed"

	maxDirectiveBytes = 60000
)

// Thresholds are the limits the gate applies. Zero values take the defaults.
type Thresholds struct {
	// AllowedCaseDrop is how many more failures a candidate may have on a
	// single case before that case counts as a regression. It defaults to 1
	// with five or more repetitions, where one flaky run is expected, else 0.
	AllowedCaseDrop *int `json:"allowed_case_drop,omitempty"`
	// MaxCostIncrease and MaxLatencyIncrease are fractions: 0.10 is +10%.
	MaxCostIncrease    float64 `json:"max_cost_increase,omitempty"`
	MaxLatencyIncrease float64 `json:"max_latency_increase,omitempty"`
	// MaxErrorRate is the share of runs that may end in a harness error
	// before the comparison is too thin to decide on.
	MaxErrorRate float64 `json:"max_error_rate,omitempty"`
}

func (t Thresholds) withDefaults(repetitions int) Thresholds {
	if t.AllowedCaseDrop == nil {
		drop := 0
		if repetitions >= 5 {
			drop = 1
		}
		t.AllowedCaseDrop = &drop
	}
	if t.MaxCostIncrease <= 0 {
		t.MaxCostIncrease = 0.10
	}
	if t.MaxLatencyIncrease <= 0 {
		t.MaxLatencyIncrease = 0.15
	}
	if t.MaxErrorRate <= 0 {
		t.MaxErrorRate = 0.20
	}
	return t
}

// FailureEvidence is what the proposer learns about one failing training case.
type FailureEvidence struct {
	CaseID       string   `json:"case_id"`
	Case         string   `json:"case"`
	Task         string   `json:"task"`
	Runs         int      `json:"runs"`
	Failed       int      `json:"failed"`
	FailedChecks []string `json:"failed_checks,omitempty"`
	MissedGoals  []string `json:"missed_goals,omitempty"`
	FinalReplies []string `json:"final_replies,omitempty"`
	ToolCalls    []string `json:"tool_calls,omitempty"`
}

// SplitScore is baseline against candidate on one set of cases.
type SplitScore struct {
	Baseline  SideStats `json:"baseline"`
	Candidate SideStats `json:"candidate"`
	// PassRateChange is in percentage points; the others are fractions and
	// are absent when the baseline measured nothing to compare with.
	PassRateChange   float64  `json:"pass_rate_change_points"`
	CostChange       *float64 `json:"cost_change,omitempty"`
	TokensChange     *float64 `json:"tokens_change,omitempty"`
	LatencyChange    *float64 `json:"latency_change,omitempty"`
	LatencyP95Change *float64 `json:"latency_p95_change,omitempty"`
}

// ScoreCase is one case, baseline against candidate.
type ScoreCase struct {
	CaseID    string   `json:"case_id"`
	Name      string   `json:"name"`
	HeldOut   bool     `json:"held_out"`
	Baseline  CaseSide `json:"baseline"`
	Candidate CaseSide `json:"candidate"`
	// Change is improved, regressed, same or unmeasured.
	Change string `json:"change"`
}

// Scorecard is the evidence a person approves or rejects a candidate on.
type Scorecard struct {
	Training    SplitScore  `json:"training"`
	HeldOut     SplitScore  `json:"held_out"`
	Cases       []ScoreCase `json:"cases"`
	Regressions []ScoreCase `json:"regressions"`
	// HeldOutLooks counts how many candidates for this agent have already
	// been compared on this suite's held-out cases. Every look makes the
	// held-out set a little less independent.
	HeldOutLooks int `json:"held_out_looks"`
}

// GateCheck is one rule and its result.
type GateCheck struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	// Kind is blocking (a failure blocks promotion), tradeoff (a failure
	// needs explicit acceptance) or info (reported only).
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}

// Gate is the verdict on a scorecard.
type Gate struct {
	Passed bool `json:"passed"`
	// NeedsAcceptance lists the cost or latency limits the candidate exceeds.
	// A person may accept them; nothing else may.
	NeedsAcceptance []string `json:"needs_acceptance"`
	// Generalizes is true when the candidate also did better on held-out
	// cases, which the proposer never saw.
	Generalizes bool        `json:"generalizes"`
	Checks      []GateCheck `json:"checks"`
}

type Improvement struct {
	ID                     string            `json:"id"`
	SuiteID                string            `json:"suite_id"`
	AgentID                int64             `json:"agent_id"`
	AgentName              string            `json:"agent_name"`
	Status                 string            `json:"status"`
	BaseDirective          string            `json:"base_directive"`
	BaseETag               string            `json:"base_etag"`
	CandidateDirective     string            `json:"candidate_directive"`
	CandidateSource        string            `json:"candidate_source"`
	Hypothesis             string            `json:"hypothesis"`
	Changes                []string          `json:"changes"`
	ProposerModel          string            `json:"proposer_model,omitempty"`
	JudgeModel             string            `json:"judge_model,omitempty"`
	Provider               string            `json:"provider,omitempty"`
	Model                  string            `json:"model,omitempty"`
	Repetitions            int               `json:"repetitions"`
	Thresholds             Thresholds        `json:"thresholds"`
	BaselineExperimentID   string            `json:"baseline_experiment_id,omitempty"`
	ComparisonExperimentID string            `json:"comparison_experiment_id,omitempty"`
	Failures               []FailureEvidence `json:"failures"`
	Scorecard              *Scorecard        `json:"scorecard,omitempty"`
	Gate                   *Gate             `json:"gate,omitempty"`
	AppliedETag            string            `json:"applied_etag,omitempty"`
	DecisionNote           string            `json:"decision_note,omitempty"`
	Error                  string            `json:"error,omitempty"`
	CreatedAt              time.Time         `json:"created_at"`
	UpdatedAt              time.Time         `json:"updated_at"`
	DecidedAt              *time.Time        `json:"decided_at,omitempty"`
	RolledBackAt           *time.Time        `json:"rolled_back_at,omitempty"`
}

type improvementInput struct {
	SuiteID            string     `json:"suite_id"`
	AgentID            int64      `json:"agent_id"`
	Repetitions        int        `json:"repetitions"`
	ProposerModel      string     `json:"proposer_model"`
	JudgeModel         string     `json:"judge_model"`
	Provider           string     `json:"provider"`
	Model              string     `json:"model"`
	CandidateDirective string     `json:"candidate_directive"`
	Hypothesis         string     `json:"hypothesis"`
	Thresholds         Thresholds `json:"thresholds"`
}

// ---- store ----------------------------------------------------------------

const improvementSelect = `SELECT id,suite_id,agent_id,agent_name,status,base_directive,base_etag,candidate_directive,candidate_source,hypothesis,changes_json,proposer_model,judge_model,provider,model,repetitions,thresholds_json,baseline_experiment_id,comparison_experiment_id,failures_json,scorecard_json,gate_json,applied_etag,decision_note,error,created_at,updated_at,decided_at,rolled_back_at FROM eval_improvements`

func scanImprovement(row interface{ Scan(...any) error }) (*Improvement, error) {
	var item Improvement
	var changes, thresholds, failures, created, updated string
	var scorecard, gate, decided, rolled sql.NullString
	err := row.Scan(&item.ID, &item.SuiteID, &item.AgentID, &item.AgentName, &item.Status, &item.BaseDirective, &item.BaseETag, &item.CandidateDirective, &item.CandidateSource, &item.Hypothesis, &changes, &item.ProposerModel, &item.JudgeModel, &item.Provider, &item.Model, &item.Repetitions, &thresholds, &item.BaselineExperimentID, &item.ComparisonExperimentID, &failures, &scorecard, &gate, &item.AppliedETag, &item.DecisionNote, &item.Error, &created, &updated, &decided, &rolled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(changes), &item.Changes)
	_ = json.Unmarshal([]byte(thresholds), &item.Thresholds)
	_ = json.Unmarshal([]byte(failures), &item.Failures)
	if item.Changes == nil {
		item.Changes = []string{}
	}
	if item.Failures == nil {
		item.Failures = []FailureEvidence{}
	}
	if scorecard.Valid && scorecard.String != "" {
		item.Scorecard = &Scorecard{}
		_ = json.Unmarshal([]byte(scorecard.String), item.Scorecard)
	}
	if gate.Valid && gate.String != "" {
		item.Gate = &Gate{}
		_ = json.Unmarshal([]byte(gate.String), item.Gate)
	}
	item.CreatedAt, item.UpdatedAt = parseTime(created), parseTime(updated)
	if decided.Valid {
		value := parseTime(decided.String)
		item.DecidedAt = &value
	}
	if rolled.Valid {
		value := parseTime(rolled.String)
		item.RolledBackAt = &value
	}
	return &item, nil
}

func (s store) getImprovement(id string) (*Improvement, error) {
	return scanImprovement(s.db.QueryRow(improvementSelect+` WHERE id=?`, id))
}

func (s store) listImprovements(suiteID string, statuses []string, limit int) ([]Improvement, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	query, args := improvementSelect+` WHERE 1=1`, []any{}
	if suiteID != "" {
		query += ` AND suite_id=?`
		args = append(args, suiteID)
	}
	if len(statuses) > 0 {
		query += ` AND status IN (?` + strings.Repeat(",?", len(statuses)-1) + `)`
		for _, status := range statuses {
			args = append(args, status)
		}
	}
	query += ` ORDER BY created_at DESC,id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Improvement{}
	for rows.Next() {
		item, err := scanImprovement(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

func (s store) insertImprovement(item *Improvement) error {
	_, err := s.db.Exec(`INSERT INTO eval_improvements(id,suite_id,agent_id,agent_name,status,base_directive,base_etag,candidate_directive,candidate_source,hypothesis,changes_json,proposer_model,judge_model,provider,model,repetitions,thresholds_json,baseline_experiment_id,failures_json,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		item.ID, item.SuiteID, item.AgentID, item.AgentName, item.Status, item.BaseDirective, item.BaseETag, item.CandidateDirective, item.CandidateSource, item.Hypothesis, encodeJSON(item.Changes), item.ProposerModel, item.JudgeModel, item.Provider, item.Model, item.Repetitions, encodeJSON(item.Thresholds), item.BaselineExperimentID, encodeJSON(item.Failures), formatTime(item.CreatedAt), formatTime(item.UpdatedAt))
	return err
}

// saveImprovement writes every mutable field, but only while the row is still
// in the status the caller read. A decision made in the meantime always wins.
func (s store) saveImprovement(item *Improvement, fromStatus string) (bool, error) {
	item.UpdatedAt = time.Now().UTC()
	var scorecard, gate any
	if item.Scorecard != nil {
		scorecard = encodeJSON(item.Scorecard)
	}
	if item.Gate != nil {
		gate = encodeJSON(item.Gate)
	}
	result, err := s.db.Exec(`UPDATE eval_improvements SET status=?,candidate_directive=?,candidate_source=?,hypothesis=?,changes_json=?,comparison_experiment_id=?,failures_json=?,scorecard_json=?,gate_json=?,applied_etag=?,decision_note=?,error=?,updated_at=?,decided_at=?,rolled_back_at=? WHERE id=? AND status=?`,
		item.Status, item.CandidateDirective, item.CandidateSource, item.Hypothesis, encodeJSON(item.Changes), item.ComparisonExperimentID, encodeJSON(item.Failures), scorecard, gate, item.AppliedETag, item.DecisionNote, item.Error, formatTime(item.UpdatedAt), nullableTime(item.DecidedAt), nullableTime(item.RolledBackAt), item.ID, fromStatus)
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	return changed == 1, err
}

func (s store) heldOutLooks(suiteID string, agentID int64) (int, error) {
	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM eval_improvements WHERE suite_id=? AND agent_id=? AND comparison_experiment_id!=''`, suiteID, agentID).Scan(&count)
	return count, err
}

// ---- starting --------------------------------------------------------------

func (s *service) startImprovement(input improvementInput) (*Improvement, error) {
	suite, err := s.db.getSuite(strings.TrimSpace(input.SuiteID))
	if err != nil {
		return nil, err
	}
	if suite == nil {
		return nil, errors.New("suite not found")
	}
	if input.AgentID <= 0 {
		return nil, errors.New("agent_id required: an improvement changes the directive of an existing agent")
	}
	training, heldOut := 0, 0
	for _, item := range suite.Cases {
		if !item.Enabled {
			continue
		}
		if item.HeldOut {
			heldOut++
		} else {
			training++
		}
	}
	if training == 0 || heldOut == 0 {
		return nil, fmt.Errorf("suite needs enabled training and held-out cases (has %d training, %d held-out); mark some cases held_out so a candidate is checked on cases it was not written from", training, heldOut)
	}
	if input.Repetitions <= 0 {
		input.Repetitions = 3
	}
	if input.Repetitions > 20 {
		return nil, errors.New("repetitions must be at most 20")
	}
	candidate := strings.TrimSpace(input.CandidateDirective)
	if len(candidate) > maxDirectiveBytes {
		return nil, errors.New("candidate_directive is too long")
	}
	proposer := strings.TrimSpace(input.ProposerModel)
	if candidate == "" {
		if proposer == "" {
			proposer = suite.JudgeModel
		}
		if proposer == "" {
			return nil, errors.New("proposer_model required: choose a gateway_model from eval_catalog.models, or supply candidate_directive to test a directive you wrote")
		}
		if proposer, err = s.resolveJudgeModel(proposer); err != nil {
			return nil, strings2error("proposer_model", err)
		}
	} else {
		proposer = ""
	}
	if active, err := s.db.listImprovements(suite.ID, []string{improvementBaseline, improvementProposing, improvementComparing}, 200); err != nil {
		return nil, err
	} else {
		for _, item := range active {
			if item.AgentID == input.AgentID {
				return nil, fmt.Errorf("improvement %s is already running for this agent on this suite", item.ID)
			}
		}
	}

	target := Target{AgentID: input.AgentID, Provider: strings.TrimSpace(input.Provider), Model: strings.TrimSpace(input.Model)}
	item := &Improvement{ID: "imp_" + token(10), SuiteID: suite.ID, AgentID: input.AgentID, Status: improvementBaseline, CandidateDirective: candidate, Hypothesis: strings.TrimSpace(input.Hypothesis), Changes: []string{}, ProposerModel: proposer, JudgeModel: strings.TrimSpace(input.JudgeModel), Provider: target.Provider, Model: target.Model, Repetitions: input.Repetitions, Thresholds: input.Thresholds.withDefaults(input.Repetitions), Failures: []FailureEvidence{}, CreatedAt: time.Now().UTC()}
	item.UpdatedAt = item.CreatedAt
	if candidate != "" {
		item.CandidateSource = "manual"
	}
	baseline, err := s.createExperimentWith(suite.ID, suite.Name+" - improvement baseline", "improvement", []Target{target}, item.Repetitions, 0, item.JudgeModel, experimentOptions{caseFilter: "training"})
	if err != nil {
		return nil, err
	}
	item.BaselineExperimentID = baseline.ID
	item.JudgeModel = baseline.JudgeModel
	if item.JudgeModel == "" {
		item.JudgeModel = "deterministic"
	}
	snapshot := baseline.Targets[0]
	item.AgentName, item.BaseDirective, item.BaseETag = snapshot.AgentName, snapshot.Directive, snapshot.DirectiveETag
	item.Provider, item.Model = snapshot.Provider, snapshot.Model
	if candidate != "" && candidate == strings.TrimSpace(item.BaseDirective) {
		_ = s.cancelExperiment(baseline.ID)
		return nil, errors.New("candidate_directive is identical to the agent's current directive")
	}
	if err := s.db.insertImprovement(item); err != nil {
		_ = s.cancelExperiment(baseline.ID)
		return nil, err
	}
	s.ctx.Emit("eval.improvement.started", map[string]any{"improvement_id": item.ID, "suite_id": suite.ID, "agent_id": item.AgentID})
	return s.db.getImprovement(item.ID)
}

func strings2error(field string, err error) error {
	return errors.New(strings.ReplaceAll(err.Error(), "judge_model", field))
}

// ---- advancing -------------------------------------------------------------

// advanceImprovements moves every unfinished improvement one step. Each step
// is recorded before the next begins, so a restart resumes where it stopped.
func (s *service) advanceImprovements(ctx context.Context) error {
	if !s.improveMu.TryLock() {
		return nil
	}
	defer s.improveMu.Unlock()
	active, err := s.db.listImprovements("", []string{improvementBaseline, improvementProposing, improvementComparing}, 200)
	if err != nil {
		return err
	}
	for i := range active {
		item := &active[i]
		if err := ctx.Err(); err != nil {
			return err
		}
		from := item.Status
		stepErr := s.advanceImprovement(item)
		if stepErr == nil {
			continue
		}
		item.Status, item.Error = improvementFailed, stepErr.Error()
		if _, err := s.db.saveImprovement(item, from); err != nil {
			s.ctx.Logger().Error("record failed improvement", "improvement_id", item.ID, "error", err)
		}
		s.ctx.Emit("eval.improvement.failed", map[string]any{"improvement_id": item.ID, "suite_id": item.SuiteID, "agent_id": item.AgentID, "error": item.Error})
	}
	return nil
}

func (s *service) advanceImprovement(item *Improvement) error {
	switch item.Status {
	case improvementBaseline:
		done, err := s.experimentFinished(item.BaselineExperimentID)
		if err != nil || !done {
			return err
		}
		failures, err := s.trainingFailures(item.BaselineExperimentID)
		if err != nil {
			return err
		}
		item.Failures = failures
		if item.CandidateDirective == "" && len(failures) == 0 {
			rows, err := s.db.runRows(item.BaselineExperimentID)
			if err != nil {
				return err
			}
			stats := buildStats(rows)
			if stats.Scored == 0 {
				return errors.New("the baseline produced no graded runs, so there is nothing to learn from; inspect the baseline experiment")
			}
			item.Scorecard = &Scorecard{Training: SplitScore{Baseline: stats}, Cases: []ScoreCase{}, Regressions: []ScoreCase{}}
			item.Status = improvementNoFailure
			_, err = s.db.saveImprovement(item, improvementBaseline)
			return err
		}
		item.Status = improvementProposing
		if saved, err := s.db.saveImprovement(item, improvementBaseline); err != nil || !saved {
			return err
		}
		fallthrough
	case improvementProposing:
		if item.CandidateDirective == "" {
			proposal, err := s.propose(item)
			if err != nil {
				return fmt.Errorf("propose a change: %w", err)
			}
			item.CandidateDirective, item.Hypothesis, item.Changes, item.CandidateSource = proposal.Directive, proposal.Hypothesis, proposal.Changes, "proposer"
			// Keep the candidate before paying for its comparison.
			if saved, err := s.db.saveImprovement(item, improvementProposing); err != nil || !saved {
				return err
			}
		}
		if item.ComparisonExperimentID == "" {
			suite, err := s.db.getSuite(item.SuiteID)
			if err != nil {
				return err
			}
			if suite == nil {
				return errors.New("suite was deleted")
			}
			judge := item.JudgeModel
			targets := []Target{
				{AgentID: item.AgentID, Provider: item.Provider, Model: item.Model},
				{AgentID: item.AgentID, Provider: item.Provider, Model: item.Model, CandidateDirective: item.CandidateDirective},
			}
			// The baseline already ran the training cases. Here it only needs
			// the held-out ones, side by side with the candidate.
			skip := func(c Case, target int) bool { return target == 0 && !c.HeldOut }
			comparison, err := s.createExperimentWith(suite.ID, suite.Name+" - improvement comparison", "improvement", targets, item.Repetitions, 0, judge, experimentOptions{caseFilter: "improvement", skip: skip})
			if err != nil {
				return fmt.Errorf("queue comparison: %w", err)
			}
			if comparison.Targets[0].DirectiveETag != item.BaseETag {
				_ = s.cancelExperiment(comparison.ID)
				return errors.New("the agent's directive changed while the improvement was running; start a new improvement from the current directive")
			}
			item.ComparisonExperimentID = comparison.ID
		}
		item.Status = improvementComparing
		_, err := s.db.saveImprovement(item, improvementProposing)
		return err
	case improvementComparing:
		done, err := s.experimentFinished(item.ComparisonExperimentID)
		if err != nil || !done {
			return err
		}
		scorecard, err := s.scorecard(item)
		if err != nil {
			return err
		}
		gate := decideGate(scorecard, item.Thresholds.withDefaults(item.Repetitions))
		item.Scorecard, item.Gate = scorecard, gate
		item.Status = improvementBlocked
		if gate.Passed {
			item.Status = improvementReady
		}
		saved, err := s.db.saveImprovement(item, improvementComparing)
		if err != nil || !saved {
			return err
		}
		s.ctx.Emit("eval.improvement."+item.Status, map[string]any{"improvement_id": item.ID, "suite_id": item.SuiteID, "agent_id": item.AgentID, "generalizes": gate.Generalizes, "needs_acceptance": gate.NeedsAcceptance})
	}
	return nil
}

// experimentFinished reports whether every run reached an end state. A
// cancelled experiment is an error: its results are not a fair sample.
func (s *service) experimentFinished(id string) (bool, error) {
	var status string
	var cancelled sql.NullString
	err := s.db.db.QueryRow(`SELECT status,cancel_requested_at FROM eval_experiments WHERE id=?`, id).Scan(&status, &cancelled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, errors.New("experiment " + id + " no longer exists")
	}
	if err != nil {
		return false, err
	}
	if cancelled.Valid {
		return false, errors.New("experiment " + id + " was cancelled")
	}
	return status == "completed", nil
}

// trainingFailures condenses the failing training runs into what a proposer
// needs: the task, what was checked, what the agent did instead.
func (s *service) trainingFailures(experimentID string) ([]FailureEvidence, error) {
	runs, err := s.db.readRuns(experimentID, false)
	if err != nil {
		return nil, err
	}
	byCase := map[string]*FailureEvidence{}
	order := []string{}
	for i := range runs {
		run := &runs[i]
		// Held-out cases never reach the proposer, whatever experiment they ran in.
		if run.CaseSnapshot.HeldOut || run.Status != "pass" && run.Status != "fail" {
			continue
		}
		item := byCase[run.CaseID]
		if item == nil {
			item = &FailureEvidence{CaseID: run.CaseID, Case: run.CaseSnapshot.Name, Task: clip(run.CaseSnapshot.Prompt, 2000)}
			byCase[run.CaseID] = item
			order = append(order, run.CaseID)
		}
		item.Runs++
		if run.Status != "fail" {
			continue
		}
		item.Failed++
		expected := map[string]Assertion{}
		for _, assertion := range run.CaseSnapshot.Assertions {
			expected[assertion.Name] = assertion
		}
		for _, result := range run.Assertions {
			if result.Passed || result.Error != "" {
				continue
			}
			line := result.Name
			if assertion, ok := expected[result.Name]; ok && assertion.Equals != nil {
				line += ": expected " + clip(encodeJSON(assertion.Equals), 300)
			}
			if result.Actual != nil {
				line += ", got " + clip(encodeJSON(result.Actual), 300)
			}
			if result.Message != "" {
				line += " (" + clip(result.Message, 200) + ")"
			}
			item.FailedChecks = appendUnique(item.FailedChecks, line, 8)
		}
		if run.Judge != nil {
			for _, goal := range run.Judge.PerGoal {
				if !goal.Passed {
					item.MissedGoals = appendUnique(item.MissedGoals, clip(goal.Goal, 300)+" - "+clip(goal.Why, 400), 8)
				}
			}
		}
		if run.Execution != nil {
			if reply, ok := finalAssistantMessage(run.Execution); ok && strings.TrimSpace(reply) != "" {
				item.FinalReplies = appendUnique(item.FinalReplies, clip(reply, 600), 2)
			}
			if len(item.ToolCalls) == 0 {
				for _, event := range run.Execution.Trace {
					if event.ToolCall != nil && len(item.ToolCalls) < 20 {
						name := event.ToolCall.Name
						if event.ToolCall.IsError {
							name += " (error)"
						}
						item.ToolCalls = append(item.ToolCalls, name)
					}
				}
			}
		}
	}
	out := []FailureEvidence{}
	for _, id := range order {
		if byCase[id].Failed > 0 {
			out = append(out, *byCase[id])
		}
	}
	return out, nil
}

// PassEvidence is a training case the baseline passed in every graded run,
// with the reply that was right. The proposer sees these so that a new rule
// does not break behaviour the agent already has.
type PassEvidence struct {
	Case  string `json:"case"`
	Task  string `json:"task"`
	Reply string `json:"reply,omitempty"`
}

const maxPassEvidence = 30

func (s *service) trainingPasses(experimentID string) ([]PassEvidence, error) {
	runs, err := s.db.readRuns(experimentID, false)
	if err != nil {
		return nil, err
	}
	type tally struct {
		evidence PassEvidence
		failed   bool
	}
	byCase := map[string]*tally{}
	order := []string{}
	for i := range runs {
		run := &runs[i]
		// Held-out cases never reach the proposer, whatever experiment they ran in.
		if run.CaseSnapshot.HeldOut || run.Status != "pass" && run.Status != "fail" {
			continue
		}
		item := byCase[run.CaseID]
		if item == nil {
			item = &tally{evidence: PassEvidence{Case: run.CaseSnapshot.Name, Task: clip(run.CaseSnapshot.Prompt, 2000)}}
			byCase[run.CaseID] = item
			order = append(order, run.CaseID)
		}
		if run.Status == "fail" {
			item.failed = true
			continue
		}
		if item.evidence.Reply == "" && run.Execution != nil {
			if reply, ok := finalAssistantMessage(run.Execution); ok {
				item.evidence.Reply = clip(reply, 600)
			}
		}
	}
	out := []PassEvidence{}
	for _, id := range order {
		if !byCase[id].failed && len(out) < maxPassEvidence {
			out = append(out, byCase[id].evidence)
		}
	}
	return out, nil
}

func clip(value string, limit int) string {
	value = strings.TrimSpace(value)
	if len(value) <= limit {
		return value
	}
	cut := limit
	for cut > 0 && !isRuneStart(value[cut]) {
		cut--
	}
	return value[:cut] + "..."
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

func appendUnique(values []string, value string, limit int) []string {
	if value == "" || len(values) >= limit {
		return values
	}
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

// ---- proposing -------------------------------------------------------------

type proposal struct {
	Directive  string   `json:"directive"`
	Hypothesis string   `json:"hypothesis"`
	Changes    []string `json:"changes"`
}

const proposerPromptVersion = "directive-proposer-v2"

const proposerPrompt = `You improve the standing instructions ("directive") of an autonomous agent.

You receive the agent's current directive, evidence from test tasks it failed (the task, the checks or goals it missed, and what it replied or did instead), and the tasks it already handles correctly with the reply that was right.

Write a complete replacement directive that would have prevented these failures and keeps every passing task correct.

Rules:
- Find the general rule behind each failure and state that rule. The agent will be tested on different tasks of the same kind, so an instruction that only fits the examples will not help.
- Never copy test data into the directive: no names, ids, amounts or answers taken from a task.
- Change as little as you can. Keep every instruction of the current directive that the evidence does not contradict, in its own words.
- When the evidence does not show what the correct behaviour is, do not guess a rule for it.
- The agent gets the passing tasks right today, often without being told how. A new rule can change that. Where a rule you add could be read as covering a passing task, state the behaviour that keeps that task correct.
- Write instructions the agent can follow on its own: concrete conditions and the action to take.

Return one JSON object and nothing else:
{"directive": "<the complete replacement directive>", "hypothesis": "<one or two sentences: why the agent failed and what the change fixes>", "changes": ["<each rule added, changed or removed, one per entry>"]}`

func proposerRequest(model string, item *Improvement, passing []PassEvidence) map[string]any {
	payload := map[string]any{"current_directive": item.BaseDirective, "failed_tasks": item.Failures, "passing_tasks": passing}
	return map[string]any{"model": model, "max_tokens": 6000, "messages": []map[string]string{{"role": "system", "content": proposerPrompt}, {"role": "user", "content": encodeJSON(payload)}}, "subject_type": "app", "subject_id": "evals"}
}

func (s *service) propose(item *Improvement) (*proposal, error) {
	if item.ProposerModel == "" {
		return nil, errors.New("no proposer model recorded")
	}
	var response struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	passing, err := s.trainingPasses(item.BaselineExperimentID)
	if err != nil {
		return nil, err
	}
	if err := s.ctx.PlatformAPI().CallAppResult("llm", "llm_chat_complete", proposerRequest(item.ProposerModel, item, passing), &response); err != nil {
		return nil, err
	}
	if len(response.Choices) == 0 {
		return nil, errors.New("proposer returned no choices")
	}
	return parseProposal(response.Choices[0].Message.Content, item.BaseDirective)
}

func parseProposal(raw, current string) (*proposal, error) {
	raw = strings.TrimSpace(raw)
	start, end := strings.Index(raw, "{"), strings.LastIndex(raw, "}")
	if start < 0 || end < start {
		return nil, errors.New("proposer did not return JSON")
	}
	var value proposal
	if err := json.Unmarshal([]byte(raw[start:end+1]), &value); err != nil {
		return nil, fmt.Errorf("proposer returned invalid JSON: %w", err)
	}
	value.Directive, value.Hypothesis = strings.TrimSpace(value.Directive), strings.TrimSpace(value.Hypothesis)
	if value.Directive == "" {
		return nil, errors.New("proposer returned an empty directive")
	}
	if len(value.Directive) > maxDirectiveBytes {
		return nil, errors.New("proposer returned a directive that is too long")
	}
	if value.Directive == strings.TrimSpace(current) {
		return nil, errors.New("proposer returned the current directive unchanged")
	}
	changes := []string{}
	for _, change := range value.Changes {
		if change = strings.TrimSpace(change); change != "" {
			changes = append(changes, change)
		}
	}
	value.Changes = changes
	return &value, nil
}

// ---- scoring ---------------------------------------------------------------

func (s *service) scorecard(item *Improvement) (*Scorecard, error) {
	baselineRows, err := s.db.runRows(item.BaselineExperimentID)
	if err != nil {
		return nil, err
	}
	comparisonRows, err := s.db.runRows(item.ComparisonExperimentID)
	if err != nil {
		return nil, err
	}
	looks, err := s.db.heldOutLooks(item.SuiteID, item.AgentID)
	if err != nil {
		return nil, err
	}
	return buildScorecard(baselineRows, comparisonRows, looks), nil
}

// buildScorecard joins the two experiments of an improvement. Training
// baseline runs come from the first; everything else from the second, where
// target 0 is the baseline and target 1 the candidate.
func buildScorecard(baselineRows, comparisonRows []runRow, heldOutLooks int) *Scorecard {
	var trainingBase, trainingCandidate, heldBase, heldCandidate []runRow
	for _, row := range baselineRows {
		if !row.heldOut {
			trainingBase = append(trainingBase, row)
		}
	}
	for _, row := range comparisonRows {
		switch {
		case row.target == 0 && row.heldOut:
			heldBase = append(heldBase, row)
		case row.target == 1 && row.heldOut:
			heldCandidate = append(heldCandidate, row)
		case row.target == 1:
			trainingCandidate = append(trainingCandidate, row)
		}
	}
	card := &Scorecard{Training: splitScore(trainingBase, trainingCandidate), HeldOut: splitScore(heldBase, heldCandidate), Cases: []ScoreCase{}, Regressions: []ScoreCase{}, HeldOutLooks: heldOutLooks}
	for _, pair := range [][2][]runRow{{trainingBase, trainingCandidate}, {heldBase, heldCandidate}} {
		baseSides, baseOrder, baseMeta := caseSides(pair[0])
		candidateSides, candidateOrder, candidateMeta := caseSides(pair[1])
		seen := map[string]bool{}
		for _, id := range append(append([]string{}, baseOrder...), candidateOrder...) {
			if seen[id] {
				continue
			}
			seen[id] = true
			meta, ok := baseMeta[id]
			if !ok {
				meta = candidateMeta[id]
			}
			entry := ScoreCase{CaseID: id, Name: meta.name, HeldOut: meta.heldOut, Change: "unmeasured"}
			if side := baseSides[id]; side != nil {
				entry.Baseline = *side
			}
			if side := candidateSides[id]; side != nil {
				entry.Candidate = *side
			}
			if entry.Baseline.Scored > 0 && entry.Candidate.Scored > 0 {
				switch extra := extraFailures(entry.Baseline, entry.Candidate); {
				case extra > 0:
					entry.Change = "regressed"
				case extra < 0:
					entry.Change = "improved"
				default:
					entry.Change = "same"
				}
			}
			card.Cases = append(card.Cases, entry)
			if entry.Change == "regressed" {
				card.Regressions = append(card.Regressions, entry)
			}
		}
	}
	return card
}

func splitScore(baseline, candidate []runRow) SplitScore {
	score := SplitScore{Baseline: buildStats(baseline), Candidate: buildStats(candidate)}
	score.PassRateChange = 100 * (score.Candidate.PassRate - score.Baseline.PassRate)
	if score.Baseline.Scored == 0 || score.Candidate.Scored == 0 {
		return score
	}
	score.CostChange = relativeChange(score.Baseline.AverageCostUSD, score.Candidate.AverageCostUSD)
	score.TokensChange = relativeChange(score.Baseline.AverageTokens, score.Candidate.AverageTokens)
	score.LatencyChange = relativeChange(score.Baseline.AverageDurationMS, score.Candidate.AverageDurationMS)
	score.LatencyP95Change = relativeChange(score.Baseline.P95DurationMS, score.Candidate.P95DurationMS)
	return score
}

func relativeChange(baseline, candidate float64) *float64 {
	if baseline <= 0 {
		return nil
	}
	value := (candidate - baseline) / baseline
	return &value
}

// decideGate applies the promotion rules. It is deterministic: the same
// scorecard and thresholds always give the same verdict.
func decideGate(card *Scorecard, limits Thresholds) *Gate {
	gate := &Gate{NeedsAcceptance: []string{}, Checks: []GateCheck{}}
	add := func(name, kind string, passed bool, detail string) {
		gate.Checks = append(gate.Checks, GateCheck{Name: name, Kind: kind, Passed: passed, Detail: detail})
	}
	percent := func(value float64) string { return fmt.Sprintf("%.0f%%", 100*value) }
	rate := func(stats SideStats) string {
		return fmt.Sprintf("%s (%d of %d)", percent(stats.PassRate), stats.Passed, stats.Scored)
	}

	sides := map[string]SideStats{"training baseline": card.Training.Baseline, "training candidate": card.Training.Candidate, "held-out baseline": card.HeldOut.Baseline, "held-out candidate": card.HeldOut.Candidate}
	names := make([]string, 0, len(sides))
	for name := range sides {
		names = append(names, name)
	}
	sort.Strings(names)
	thin := []string{}
	for _, name := range names {
		stats := sides[name]
		switch {
		case stats.Scored == 0:
			thin = append(thin, name+" has no graded runs")
		case float64(stats.Errors)/float64(stats.Runs) > limits.MaxErrorRate:
			thin = append(thin, fmt.Sprintf("%s lost %d of %d runs to harness errors", name, stats.Errors, stats.Runs))
		}
	}
	detail := "every side has graded runs and few harness errors"
	if len(thin) > 0 {
		detail = strings.Join(thin, "; ")
	}
	add("enough_evidence", "blocking", len(thin) == 0, detail)

	add("training_improved", "blocking", card.Training.Candidate.PassRate > card.Training.Baseline.PassRate,
		fmt.Sprintf("task success on training cases: %s before, %s after", rate(card.Training.Baseline), rate(card.Training.Candidate)))

	add("held_out_not_worse", "blocking", card.HeldOut.Candidate.PassRate >= card.HeldOut.Baseline.PassRate,
		fmt.Sprintf("task success on held-out cases: %s before, %s after", rate(card.HeldOut.Baseline), rate(card.HeldOut.Candidate)))

	allowed := 0
	if limits.AllowedCaseDrop != nil {
		allowed = *limits.AllowedCaseDrop
	}
	regressed := []string{}
	for _, entry := range card.Regressions {
		if extraFailures(entry.Baseline, entry.Candidate) > allowed {
			split := "training"
			if entry.HeldOut {
				split = "held-out"
			}
			regressed = append(regressed, fmt.Sprintf("%s (%s): %d of %d before, %d of %d after", entry.Name, split, entry.Baseline.Passed, entry.Baseline.Scored, entry.Candidate.Passed, entry.Candidate.Scored))
		}
	}
	detail = fmt.Sprintf("no case lost more than %d passing run(s)", allowed)
	if len(regressed) > 0 {
		detail = strings.Join(regressed, "; ")
	}
	add("no_case_regressions", "blocking", len(regressed) == 0, detail)

	gate.Generalizes = card.HeldOut.Candidate.PassRate > card.HeldOut.Baseline.PassRate
	switch {
	case gate.Generalizes:
		detail = fmt.Sprintf("the candidate also did better on cases the proposer never saw: %+.0f points", card.HeldOut.PassRateChange)
	case card.HeldOut.Baseline.Scored > 0 && card.HeldOut.Baseline.Passed == card.HeldOut.Baseline.Scored:
		detail = "the baseline already passed every held-out run, so these cases cannot show a gain; they only show nothing broke"
	default:
		detail = "the gain is on training cases only; held-out cases did not improve"
	}
	add("held_out_improved", "info", gate.Generalizes, detail)

	// Cost and latency are compared on held-out cases, where both sides ran in
	// the same experiment under the same conditions.
	if change, unit := card.HeldOut.CostChange, "cost"; true {
		if change == nil {
			change, unit = card.HeldOut.TokensChange, "tokens"
		}
		if change == nil {
			add("cost_within_limit", "info", true, "no cost or token usage was recorded to compare")
		} else {
			passed := *change <= limits.MaxCostIncrease
			add("cost_within_limit", "tradeoff", passed, fmt.Sprintf("average %s per run changed by %+.0f%% (limit +%.0f%%)", unit, 100**change, 100*limits.MaxCostIncrease))
			if !passed {
				gate.NeedsAcceptance = append(gate.NeedsAcceptance, "cost_within_limit")
			}
		}
	}
	// With few runs the 95th percentile is just the slowest run, so the
	// average decides until there are enough runs for a tail to mean something.
	change, measure := card.HeldOut.LatencyChange, "average"
	if card.HeldOut.Baseline.Scored >= 20 && card.HeldOut.Candidate.Scored >= 20 && card.HeldOut.LatencyP95Change != nil {
		change, measure = card.HeldOut.LatencyP95Change, "95th percentile"
	}
	if change == nil {
		add("latency_within_limit", "info", true, "no run duration was recorded to compare")
	} else {
		passed := *change <= limits.MaxLatencyIncrease
		add("latency_within_limit", "tradeoff", passed, fmt.Sprintf("%s time per run changed by %+.0f%% (limit +%.0f%%)", measure, 100**change, 100*limits.MaxLatencyIncrease))
		if !passed {
			gate.NeedsAcceptance = append(gate.NeedsAcceptance, "latency_within_limit")
		}
	}

	add("held_out_looks", "info", card.HeldOutLooks <= 3, fmt.Sprintf("%d candidate(s) for this agent have been compared on these held-out cases; after about three, add fresh held-out cases", card.HeldOutLooks))

	gate.Passed = true
	for _, check := range gate.Checks {
		if check.Kind == "blocking" && !check.Passed {
			gate.Passed = false
		}
	}
	return gate
}

// ---- deciding --------------------------------------------------------------

// promoteImprovement replaces the live agent's directive. It is reachable
// only from the app's HTTP API, which the panel calls for a signed-in person;
// it is deliberately not an agent tool.
func (s *service) promoteImprovement(id string, acceptTradeoffs bool, note string) (*Improvement, error) {
	item, err := s.db.getImprovement(id)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, errors.New("improvement not found")
	}
	if item.Status != improvementReady {
		return nil, fmt.Errorf("only an improvement that passed its gate can be promoted (status is %s)", item.Status)
	}
	if item.Gate == nil || !item.Gate.Passed {
		return nil, errors.New("improvement has no passing gate")
	}
	if len(item.Gate.NeedsAcceptance) > 0 && !acceptTradeoffs {
		return nil, fmt.Errorf("the candidate exceeds %s; promote with accept_tradeoffs to accept that", strings.Join(item.Gate.NeedsAcceptance, " and "))
	}
	updated, err := s.ctx.RuntimeAPI().UpdateAgentDirective(item.AgentID, sdk.AgentDirectiveUpdateRequest{Directive: item.CandidateDirective, ExpectedETag: item.BaseETag, Reason: "approved eval improvement " + item.ID})
	if err != nil {
		return nil, fmt.Errorf("the agent's directive was not changed: %w", err)
	}
	now := time.Now().UTC()
	item.Status, item.DecidedAt, item.DecisionNote = improvementPromoted, &now, strings.TrimSpace(note)
	if updated != nil {
		item.AppliedETag = updated.DirectiveETag
	}
	if _, err := s.db.saveImprovement(item, improvementReady); err != nil {
		return nil, err
	}
	s.ctx.Emit("eval.improvement.promoted", map[string]any{"improvement_id": item.ID, "suite_id": item.SuiteID, "agent_id": item.AgentID})
	return s.db.getImprovement(id)
}

func (s *service) rejectImprovement(id, note string) (*Improvement, error) {
	item, err := s.db.getImprovement(id)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, errors.New("improvement not found")
	}
	if item.Status != improvementReady && item.Status != improvementBlocked {
		return nil, fmt.Errorf("only a compared improvement can be rejected (status is %s)", item.Status)
	}
	from := item.Status
	now := time.Now().UTC()
	item.Status, item.DecidedAt, item.DecisionNote = improvementRejected, &now, strings.TrimSpace(note)
	if _, err := s.db.saveImprovement(item, from); err != nil {
		return nil, err
	}
	return s.db.getImprovement(id)
}

// rollbackImprovement restores the directive the agent had before promotion,
// unless the directive has been edited since.
func (s *service) rollbackImprovement(id, note string) (*Improvement, error) {
	item, err := s.db.getImprovement(id)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, errors.New("improvement not found")
	}
	if item.Status != improvementPromoted {
		return nil, fmt.Errorf("only a promoted improvement can be rolled back (status is %s)", item.Status)
	}
	if _, err := s.ctx.RuntimeAPI().UpdateAgentDirective(item.AgentID, sdk.AgentDirectiveUpdateRequest{Directive: item.BaseDirective, ExpectedETag: item.AppliedETag, Reason: "rolled back eval improvement " + item.ID}); err != nil {
		return nil, fmt.Errorf("the agent's directive was not restored: %w", err)
	}
	now := time.Now().UTC()
	item.Status, item.RolledBackAt = improvementRolled, &now
	if note = strings.TrimSpace(note); note != "" {
		item.DecisionNote = note
	}
	if _, err := s.db.saveImprovement(item, improvementPromoted); err != nil {
		return nil, err
	}
	s.ctx.Emit("eval.improvement.rolled_back", map[string]any{"improvement_id": item.ID, "suite_id": item.SuiteID, "agent_id": item.AgentID})
	return s.db.getImprovement(id)
}

func (s *service) cancelImprovement(id string) (*Improvement, error) {
	item, err := s.db.getImprovement(id)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, errors.New("improvement not found")
	}
	switch item.Status {
	case improvementBaseline, improvementProposing, improvementComparing:
	default:
		return nil, fmt.Errorf("improvement is not running (status is %s)", item.Status)
	}
	from := item.Status
	item.Status = improvementCancelled
	saved, err := s.db.saveImprovement(item, from)
	if err != nil {
		return nil, err
	}
	if saved {
		for _, experiment := range []string{item.BaselineExperimentID, item.ComparisonExperimentID} {
			if experiment != "" {
				_ = s.cancelExperiment(experiment)
			}
		}
	}
	return s.db.getImprovement(id)
}

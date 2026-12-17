package main

import (
	"database/sql"
	"math"
	"sort"
)

// runDurationMS is the time the agent spent on the task. The environment's
// own setup and teardown are excluded so latency compares agents, not hosts.
func runDurationMS(run *Run) int64 {
	if run == nil {
		return 0
	}
	if run.VoiceCall != nil && run.VoiceCall.Metrics.DurationMS > 0 {
		return run.VoiceCall.Metrics.DurationMS
	}
	if run.Execution != nil && !run.Execution.StartedAt.IsZero() && run.Execution.FinishedAt.After(run.Execution.StartedAt) {
		return run.Execution.FinishedAt.Sub(run.Execution.StartedAt).Milliseconds()
	}
	return 0
}

// runRow is the part of a run that scorecards need. It is read from indexed
// columns, never from stored traces.
type runRow struct {
	caseID, name               string
	heldOut                    bool
	target                     int
	status                     string
	score                      sql.NullFloat64
	cost, tokens               float64
	duration, turns, toolCalls int64
}

func (s store) runRows(experimentID string) ([]runRow, error) {
	rows, err := s.db.Query(`SELECT case_id,coalesce(json_extract(case_snapshot_json,'$.name'),''),coalesce(json_extract(case_snapshot_json,'$.held_out'),0),
 target_index,status,overall_score,cost_usd,tokens,duration_ms,turns,tool_calls
 FROM eval_runs WHERE experiment_id=? ORDER BY created_at,target_index,repetition`, experimentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []runRow{}
	for rows.Next() {
		var row runRow
		var heldOut int
		if err := rows.Scan(&row.caseID, &row.name, &heldOut, &row.target, &row.status, &row.score, &row.cost, &row.tokens, &row.duration, &row.turns, &row.toolCalls); err != nil {
			return nil, err
		}
		row.heldOut = heldOut != 0
		out = append(out, row)
	}
	return out, rows.Err()
}

// SideStats describes one target on one set of cases.
//
// A run is scored when the agent's work was graded (pass or fail). Harness
// errors and cancelled runs say nothing about the agent, so they are counted
// apart and left out of every rate and average.
type SideStats struct {
	Runs    int `json:"runs"`
	Scored  int `json:"scored"`
	Passed  int `json:"passed"`
	Errors  int `json:"errors"`
	Pending int `json:"pending"`
	// PassRate is task success: passed over scored.
	PassRate float64 `json:"pass_rate"`
	// ConsistentCases is reliability: cases whose every scored run passed.
	Cases             int     `json:"cases"`
	ConsistentCases   int     `json:"consistent_cases"`
	AverageScore      float64 `json:"average_score"`
	AverageCostUSD    float64 `json:"average_cost_usd"`
	AverageTokens     float64 `json:"average_tokens"`
	AverageDurationMS float64 `json:"average_duration_ms"`
	P50DurationMS     float64 `json:"p50_duration_ms"`
	P95DurationMS     float64 `json:"p95_duration_ms"`
	AverageTurns      float64 `json:"average_turns"`
	AverageToolCalls  float64 `json:"average_tool_calls"`
}

// CaseSide is one target's record on one case.
type CaseSide struct {
	Runs         int     `json:"runs"`
	Scored       int     `json:"scored"`
	Passed       int     `json:"passed"`
	Errors       int     `json:"errors"`
	AverageScore float64 `json:"average_score"`
}

func (c CaseSide) failed() int { return c.Scored - c.Passed }

func buildStats(rows []runRow) SideStats {
	stats := SideStats{}
	perCase := map[string]*CaseSide{}
	durations := []float64{}
	scoreTotal := 0.0
	for _, row := range rows {
		stats.Runs++
		side := perCase[row.caseID]
		if side == nil {
			side = &CaseSide{}
			perCase[row.caseID] = side
		}
		side.Runs++
		switch row.status {
		case "pass", "fail":
			stats.Scored++
			side.Scored++
			if row.status == "pass" {
				stats.Passed++
				side.Passed++
			}
			if row.score.Valid {
				scoreTotal += row.score.Float64
			}
			stats.AverageCostUSD += row.cost
			stats.AverageTokens += row.tokens
			stats.AverageTurns += float64(row.turns)
			stats.AverageToolCalls += float64(row.toolCalls)
			if row.duration > 0 {
				durations = append(durations, float64(row.duration))
			}
		case "error", "cancelled":
			stats.Errors++
			side.Errors++
		default:
			stats.Pending++
		}
	}
	stats.Cases = len(perCase)
	for _, side := range perCase {
		if side.Scored > 0 && side.Passed == side.Scored {
			stats.ConsistentCases++
		}
	}
	if stats.Scored > 0 {
		n := float64(stats.Scored)
		stats.PassRate = float64(stats.Passed) / n
		stats.AverageScore = scoreTotal / n
		stats.AverageCostUSD /= n
		stats.AverageTokens /= n
		stats.AverageTurns /= n
		stats.AverageToolCalls /= n
	}
	if len(durations) > 0 {
		total := 0.0
		for _, value := range durations {
			total += value
		}
		stats.AverageDurationMS = total / float64(len(durations))
		stats.P50DurationMS = percentile(durations, 50)
		stats.P95DurationMS = percentile(durations, 95)
	}
	return stats
}

// percentile uses the nearest-rank method, so it always returns an observed
// value and never invents one between two runs.
func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	rank := int(math.Ceil(p / 100 * float64(len(sorted))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

func caseSides(rows []runRow) (map[string]*CaseSide, []string, map[string]runRow) {
	sides := map[string]*CaseSide{}
	order := []string{}
	meta := map[string]runRow{}
	totals := map[string]float64{}
	for _, row := range rows {
		side := sides[row.caseID]
		if side == nil {
			side = &CaseSide{}
			sides[row.caseID] = side
			order = append(order, row.caseID)
			meta[row.caseID] = row
		}
		side.Runs++
		switch row.status {
		case "pass", "fail":
			side.Scored++
			if row.status == "pass" {
				side.Passed++
			}
			if row.score.Valid {
				totals[row.caseID] += row.score.Float64
			}
		case "error", "cancelled":
			side.Errors++
		}
	}
	for id, side := range sides {
		if side.Scored > 0 {
			side.AverageScore = totals[id] / float64(side.Scored)
		}
	}
	return sides, order, meta
}

// CaseComparison places every target's record on one case side by side.
type CaseComparison struct {
	CaseID  string     `json:"case_id"`
	Name    string     `json:"name"`
	HeldOut bool       `json:"held_out"`
	Targets []CaseSide `json:"targets"`
}

// Regression is a case a target fails more often than the baseline does.
type Regression struct {
	CaseID        string   `json:"case_id"`
	Name          string   `json:"name"`
	HeldOut       bool     `json:"held_out"`
	TargetIndex   int      `json:"target_index"`
	Baseline      CaseSide `json:"baseline"`
	Target        CaseSide `json:"target"`
	ExtraFailures int      `json:"extra_failures"`
}

// Comparison extends the experiment summary with the detail a decision needs:
// reliability and latency per target, every case side by side, and the cases
// each target does worse on than the baseline.
type Comparison struct {
	*Summary
	BaselineTarget int              `json:"baseline_target"`
	Stats          []SideStats      `json:"stats"`
	Cases          []CaseComparison `json:"cases"`
	Regressions    []Regression     `json:"regressions"`
}

func (s store) compareExperiment(exp *Experiment) (*Comparison, error) {
	rows, err := s.runRows(exp.ID)
	if err != nil {
		return nil, err
	}
	byTarget := make([][]runRow, len(exp.Targets))
	for _, row := range rows {
		if row.target >= 0 && row.target < len(byTarget) {
			byTarget[row.target] = append(byTarget[row.target], row)
		}
	}
	out := &Comparison{Summary: exp.Summary, BaselineTarget: exp.BaselineTarget, Stats: make([]SideStats, len(exp.Targets)), Cases: []CaseComparison{}, Regressions: []Regression{}}
	_, order, meta := caseSides(rows)
	perTarget := make([]map[string]*CaseSide, len(exp.Targets))
	for i := range byTarget {
		out.Stats[i] = buildStats(byTarget[i])
		perTarget[i], _, _ = caseSides(byTarget[i])
	}
	for _, id := range order {
		item := CaseComparison{CaseID: id, Name: meta[id].name, HeldOut: meta[id].heldOut, Targets: make([]CaseSide, len(exp.Targets))}
		for i := range perTarget {
			if side := perTarget[i][id]; side != nil {
				item.Targets[i] = *side
			}
		}
		out.Cases = append(out.Cases, item)
		if exp.BaselineTarget < 0 || exp.BaselineTarget >= len(item.Targets) {
			continue
		}
		baseline := item.Targets[exp.BaselineTarget]
		for i, side := range item.Targets {
			// Both sides need graded runs: a target that did not run a case has
			// not regressed on it.
			if i == exp.BaselineTarget || baseline.Scored == 0 || side.Scored == 0 {
				continue
			}
			if extra := extraFailures(baseline, side); extra > 0 {
				out.Regressions = append(out.Regressions, Regression{CaseID: id, Name: item.Name, HeldOut: item.HeldOut, TargetIndex: i, Baseline: baseline, Target: side, ExtraFailures: extra})
			}
		}
	}
	return out, nil
}

// extraFailures is how many more graded runs the target failed than the
// baseline, scaled to the baseline's sample when the two differ in size.
func extraFailures(baseline, target CaseSide) int {
	if baseline.Scored == 0 || target.Scored == 0 {
		return 0
	}
	if baseline.Scored == target.Scored {
		return target.failed() - baseline.failed()
	}
	scaled := float64(target.failed()) * float64(baseline.Scored) / float64(target.Scored)
	return int(math.Round(scaled)) - baseline.failed()
}

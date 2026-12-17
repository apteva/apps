package main

import "strings"

const experimentSelect = `SELECT id,suite_id,suite_revision,name,trigger_type,status,targets_json,repetitions,judge_model,baseline_target,case_filter,created_at,started_at,finished_at,error FROM eval_experiments`

type historyQuery struct {
	limit, offset     int
	suite, search, id string
	latest            bool
}

func (s store) history(q historyQuery) ([]Experiment, error) {
	if q.limit <= 0 || q.limit > 200 {
		q.limit = 100
	}
	if q.offset < 0 {
		q.offset = 0
	}
	query := experimentSelect + " WHERE 1=1"
	var args []any
	if q.suite != "" {
		query += " AND suite_id=?"
		args = append(args, q.suite)
	}
	if q.id != "" {
		query += " AND id=?"
		args = append(args, q.id)
	}
	if q.search != "" {
		query += " AND instr(lower(name),lower(?))>0"
		args = append(args, q.search)
	}
	if q.latest {
		// Include the latest scheduled run separately for continuous suite health.
		query += ` AND id IN (
 SELECT id FROM (SELECT id,row_number() OVER(PARTITION BY suite_id ORDER BY created_at DESC,id DESC) AS position FROM eval_experiments) WHERE position=1
 UNION SELECT id FROM (SELECT id,row_number() OVER(PARTITION BY suite_id ORDER BY created_at DESC,id DESC) AS position FROM eval_experiments WHERE trigger_type='schedule') WHERE position=1)`
	}
	query += " ORDER BY created_at DESC,id DESC"
	if !q.latest {
		query += " LIMIT ? OFFSET ?"
		args = append(args, q.limit, q.offset)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Experiment{}
	for rows.Next() {
		e, err := scanExperiment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	refs := make([]*Experiment, len(out))
	for i := range out {
		refs[i] = &out[i]
	}
	return out, s.fillSummaries(refs)
}

type stats struct {
	index, total, queued, running, passed, failed, errors, cancelled, cancelling, scored int
	score, cost, tokens, duration, turns, toolCalls                                      float64
}

func newSummary(targets []Target) *Summary {
	sum := &Summary{Targets: make([]TargetSummary, len(targets))}
	for i, t := range targets {
		sum.Targets[i] = TargetSummary{TargetIndex: i, Target: t}
	}
	return sum
}

func (sum *Summary) add(g stats) {
	sum.Total += g.total
	sum.Queued += g.queued
	sum.Running += g.running
	sum.Passed += g.passed
	sum.Failed += g.failed
	sum.Errors += g.errors
	sum.Cancelled += g.cancelled
	sum.Cancelling += g.cancelling
	sum.Scored += g.scored
	sum.AverageScore += g.score
	if g.index < 0 || g.index >= len(sum.Targets) {
		return
	}
	t := &sum.Targets[g.index]
	t.Runs += g.passed + g.failed + g.errors
	t.Passed += g.passed
	t.Scored += g.scored
	t.AverageScore += g.score
	t.AverageTokens += g.tokens
	t.AverageCost += g.cost
	t.AverageDurationMS += g.duration
	t.AverageTurns += g.turns
	t.AverageToolCalls += g.toolCalls
}

func (sum *Summary) finish() {
	if completed := sum.Passed + sum.Failed + sum.Errors; completed > 0 {
		sum.PassRate = float64(sum.Passed) / float64(completed)
	}
	if sum.Scored > 0 {
		sum.AverageScore /= float64(sum.Scored)
	}
	for i := range sum.Targets {
		t := &sum.Targets[i]
		if t.Scored > 0 {
			t.AverageScore /= float64(t.Scored)
		}
		if t.Runs > 0 {
			t.PassRate = float64(t.Passed) / float64(t.Runs)
			t.AverageTokens /= float64(t.Runs)
			t.AverageCost /= float64(t.Runs)
			t.AverageDurationMS /= float64(t.Runs)
			t.AverageTurns /= float64(t.Runs)
			t.AverageToolCalls /= float64(t.Runs)
		}
	}
}

func summarize(runs []Run, targets []Target) *Summary {
	sum := newSummary(targets)
	for _, r := range runs {
		g := stats{index: r.TargetIndex, total: 1}
		switch r.Status {
		case "queued":
			g.queued++
		case "running":
			g.running++
			if r.CancelRequestedAt != nil {
				g.cancelling++
			}
		case "pass":
			g.passed++
		case "fail":
			g.failed++
		case "error":
			g.errors++
		case "cancelled":
			g.cancelled++
		}
		if r.OverallScore != nil {
			g.scored++
			g.score = *r.OverallScore
		}
		if r.Execution != nil {
			m := r.Execution.Metrics
			g.cost = m.CostUSD
			g.tokens = float64(m.TokensIn + m.TokensOut)
			g.turns, g.toolCalls = float64(r.Execution.Turns), float64(m.ToolCalls)
		}
		g.duration = float64(runDurationMS(&r))
		sum.add(g)
	}
	sum.finish()
	return sum
}

func (s store) fillSummaries(exps []*Experiment) error {
	if len(exps) == 0 {
		return nil
	}
	byID := map[string]*Summary{}
	ids := make([]any, len(exps))
	for i, e := range exps {
		e.Summary = newSummary(e.Targets)
		byID[e.ID] = e.Summary
		ids[i] = e.ID
	}
	rows, err := s.db.Query(`SELECT experiment_id,target_index,count(*),sum(status='queued'),sum(status='running'),sum(status='pass'),sum(status='fail'),sum(status='error'),sum(status='cancelled'),sum(status='running' AND cancel_requested_at IS NOT NULL),
 count(overall_score),total(overall_score),total(cost_usd),total(tokens),total(duration_ms),total(turns),total(tool_calls)
 FROM eval_runs WHERE experiment_id IN (?`+strings.Repeat(",?", len(ids)-1)+`) GROUP BY experiment_id,target_index`, ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var g stats
		if err := rows.Scan(&id, &g.index, &g.total, &g.queued, &g.running, &g.passed, &g.failed, &g.errors, &g.cancelled, &g.cancelling, &g.scored, &g.score, &g.cost, &g.tokens, &g.duration, &g.turns, &g.toolCalls); err != nil {
			return err
		}
		byID[id].add(g)
	}
	for _, e := range exps {
		e.Summary.finish()
	}
	return rows.Err()
}

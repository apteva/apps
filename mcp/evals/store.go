package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type store struct{ db *sql.DB }

func (s store) listSuites() ([]Suite, error) {
	rows, err := s.db.Query(`SELECT id,name,description,environment_id,judge_model,continuous_targets_json,schedule_minutes,required_pass_rate,enabled,revision,next_run_at,created_at,updated_at FROM eval_suites ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Suite{}
	for rows.Next() {
		suite, err := scanSuite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *suite)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	byID := make(map[string]*Suite, len(out))
	for i := range out {
		out[i].Cases = []Case{}
		byID[out[i].ID] = &out[i]
	}
	cases, err := s.db.Query(caseSelect + " ORDER BY suite_id,created_at")
	if err != nil {
		return nil, err
	}
	defer cases.Close()
	for cases.Next() {
		c, err := scanCase(cases)
		if err != nil {
			return nil, err
		}
		if suite := byID[c.SuiteID]; suite != nil {
			suite.Cases = append(suite.Cases, *c)
		}
	}
	return out, cases.Err()
}

func (s store) getSuite(id string) (*Suite, error) {
	suite, err := scanSuite(s.db.QueryRow(`SELECT id,name,description,environment_id,judge_model,continuous_targets_json,schedule_minutes,required_pass_rate,enabled,revision,next_run_at,created_at,updated_at FROM eval_suites WHERE id=?`, id))
	if err != nil || suite == nil {
		return suite, err
	}
	suite.Cases, err = s.listCases(id)
	return suite, err
}

func (s store) saveSuite(suite *Suite) error {
	now := time.Now().UTC()
	if suite.CreatedAt.IsZero() {
		suite.CreatedAt = now
	}
	suite.UpdatedAt = now
	if suite.Revision <= 0 {
		suite.Revision = 1
	}

	_, err := s.db.Exec(`INSERT INTO eval_suites(id,name,description,environment_id,judge_model,continuous_targets_json,schedule_minutes,required_pass_rate,enabled,revision,next_run_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,description=excluded.description,environment_id=excluded.environment_id,judge_model=excluded.judge_model,continuous_targets_json=excluded.continuous_targets_json,schedule_minutes=excluded.schedule_minutes,required_pass_rate=excluded.required_pass_rate,enabled=excluded.enabled,revision=eval_suites.revision+1,next_run_at=CASE WHEN eval_suites.schedule_minutes=excluded.schedule_minutes THEN eval_suites.next_run_at ELSE NULL END,updated_at=excluded.updated_at`, suite.ID, suite.Name, suite.Description, suite.EnvironmentID, suite.JudgeModel, encodeJSON(suite.ContinuousTargets), suite.ScheduleMinutes, suite.RequiredPassRate, boolInt(suite.Enabled), suite.Revision, nullableTime(suite.NextRunAt), formatTime(suite.CreatedAt), formatTime(suite.UpdatedAt))
	return err
}

func (s store) deleteSuite(id string) error {
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM eval_experiments WHERE suite_id=?`, id).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return errors.New("suite has experiment history and cannot be deleted")
	}
	_, err := s.db.Exec(`DELETE FROM eval_suites WHERE id=?`, id)
	return err
}

func scanSuite(row interface{ Scan(...any) error }) (*Suite, error) {
	var suite Suite
	var enabled int
	var targets string
	var next sql.NullString
	var created, updated string
	err := row.Scan(&suite.ID, &suite.Name, &suite.Description, &suite.EnvironmentID, &suite.JudgeModel, &targets, &suite.ScheduleMinutes, &suite.RequiredPassRate, &enabled, &suite.Revision, &next, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	suite.Enabled = enabled != 0
	_ = json.Unmarshal([]byte(targets), &suite.ContinuousTargets)
	suite.CreatedAt = parseTime(created)
	suite.UpdatedAt = parseTime(updated)
	if next.Valid {
		value := parseTime(next.String)
		suite.NextRunAt = &value
	}
	return &suite, nil
}

const caseSelect = `SELECT id,suite_id,name,prompt,mode,voice_json,goals_json,assertions_json,environment_id,environment_json,rating_profile,weight,timeout_seconds,max_turns,enabled,held_out,revision,created_at,updated_at FROM eval_cases`

func (s store) listCases(suiteID string) ([]Case, error) {
	rows, err := s.db.Query(caseSelect+` WHERE suite_id=? ORDER BY created_at`, suiteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Case{}
	for rows.Next() {
		item, err := scanCase(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

func (s store) getCase(id string) (*Case, error) {
	return scanCase(s.db.QueryRow(caseSelect+` WHERE id=?`, id))
}

func (s store) saveCase(item *Case) error {
	now := time.Now().UTC()
	if item.CreatedAt.IsZero() {
		item.CreatedAt = now
	}
	item.UpdatedAt = now
	if item.Revision <= 0 {
		item.Revision = 1
	}
	if item.Weight <= 0 {
		item.Weight = 1
	}
	if item.Mode == "voice" && item.TimeoutSeconds <= 0 {
		item.TimeoutSeconds = 300
	}
	if item.TimeoutSeconds <= 0 {
		item.TimeoutSeconds = 600
	}
	if item.MaxTurns <= 0 {
		item.MaxTurns = 10
	}
	var voiceJSON any
	if item.Voice != nil {
		voiceJSON = encodeJSON(item.Voice)
	}
	_, err := s.db.Exec(`INSERT INTO eval_cases(id,suite_id,name,prompt,mode,voice_json,goals_json,assertions_json,environment_id,environment_json,rating_profile,weight,timeout_seconds,max_turns,enabled,held_out,revision,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET suite_id=excluded.suite_id,name=excluded.name,prompt=excluded.prompt,mode=excluded.mode,voice_json=excluded.voice_json,goals_json=excluded.goals_json,assertions_json=excluded.assertions_json,environment_id=excluded.environment_id,environment_json=excluded.environment_json,rating_profile=excluded.rating_profile,weight=excluded.weight,timeout_seconds=excluded.timeout_seconds,max_turns=excluded.max_turns,enabled=excluded.enabled,held_out=excluded.held_out,revision=eval_cases.revision+1,updated_at=excluded.updated_at`, item.ID, item.SuiteID, item.Name, item.Prompt, item.Mode, voiceJSON, encodeJSON(item.Goals), encodeJSON(item.Assertions), item.EnvironmentID, encodeJSON(item.Environment), item.RatingProfile, item.Weight, item.TimeoutSeconds, item.MaxTurns, boolInt(item.Enabled), boolInt(item.HeldOut), item.Revision, formatTime(item.CreatedAt), formatTime(item.UpdatedAt))
	if err == nil {
		_, _ = s.db.Exec(`UPDATE eval_suites SET revision=revision+1,updated_at=? WHERE id=?`, formatTime(now), item.SuiteID)
	}
	return err
}

func (s store) deleteCase(id string) error {
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM eval_runs WHERE case_id=?`, id).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return errors.New("case has run history and cannot be deleted")
	}
	_, err := s.db.Exec(`DELETE FROM eval_cases WHERE id=?`, id)
	return err
}

func scanCase(row interface{ Scan(...any) error }) (*Case, error) {
	var item Case
	var goals, assertions, environment, created, updated string
	var voice sql.NullString
	var enabled, heldOut int
	err := row.Scan(&item.ID, &item.SuiteID, &item.Name, &item.Prompt, &item.Mode, &voice, &goals, &assertions, &item.EnvironmentID, &environment, &item.RatingProfile, &item.Weight, &item.TimeoutSeconds, &item.MaxTurns, &enabled, &heldOut, &item.Revision, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(goals), &item.Goals); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(assertions), &item.Assertions); err != nil {
		return nil, err
	}
	if item.Goals == nil {
		item.Goals = []Goal{}
	}
	if item.Assertions == nil {
		item.Assertions = []Assertion{}
	}
	if err := json.Unmarshal([]byte(environment), &item.Environment); err != nil {
		return nil, err
	}
	if voice.Valid {
		item.Voice = &VoiceCase{}
		if err := json.Unmarshal([]byte(voice.String), item.Voice); err != nil {
			return nil, err
		}
	}
	item.Enabled, item.HeldOut = enabled != 0, heldOut != 0
	item.CreatedAt, item.UpdatedAt = parseTime(created), parseTime(updated)
	return &item, nil
}

// createExperiment queues one run per case, target and repetition.
// createExperimentSkipping leaves out the pairs for which skip returns true.
func (s store) createExperiment(exp *Experiment, cases []Case) error {
	return s.createExperimentSkipping(exp, cases, nil)
}

func (s store) createExperimentSkipping(exp *Experiment, cases []Case, skip func(Case, int) bool) error {
	if len(cases) == 0 {
		return errors.New("suite has no enabled cases")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO eval_experiments(id,suite_id,suite_revision,name,trigger_type,status,targets_json,repetitions,judge_model,baseline_target,case_filter,created_at) VALUES(?,?,?,?,?,'queued',?,?,?,?,?,?)`, exp.ID, exp.SuiteID, exp.SuiteRevision, exp.Name, exp.TriggerType, encodeJSON(exp.Targets), exp.Repetitions, exp.JudgeModel, exp.BaselineTarget, exp.CaseFilter, formatTime(exp.CreatedAt))
	if err != nil {
		return err
	}
	queued := 0
	for caseIndex := range cases {
		for targetIndex, target := range exp.Targets {
			if skip != nil && skip(cases[caseIndex], targetIndex) {
				continue
			}
			for repetition := 1; repetition <= exp.Repetitions; repetition++ {
				queued++
				id := "run_" + token(12)
				_, err = tx.Exec(`INSERT INTO eval_runs(id,experiment_id,case_id,case_revision,target_index,repetition,status,case_snapshot_json,target_snapshot_json,created_at) VALUES(?,?,?,?,?,?,'queued',?,?,?)`, id, exp.ID, cases[caseIndex].ID, cases[caseIndex].Revision, targetIndex, repetition, encodeJSON(cases[caseIndex]), encodeJSON(target), formatTime(exp.CreatedAt))
				if err != nil {
					return err
				}
			}
		}
	}
	if queued == 0 {
		return errors.New("experiment has no runs to queue")
	}
	return tx.Commit()
}

func (s store) listExperiments(limit int) ([]Experiment, error) {
	return s.history(historyQuery{limit: limit})
}

func (s store) getExperiment(id string) (*Experiment, error) {
	return s.experimentDetail(id, false)
}

func (s store) experimentDetail(id string, compact bool) (*Experiment, error) {
	exp, err := scanExperiment(s.db.QueryRow(experimentSelect+" WHERE id=?", id))
	if err != nil || exp == nil {
		return exp, err
	}
	exp.Runs, err = s.readRuns(id, compact)
	if err == nil {
		if compact {
			err = s.fillSummaries([]*Experiment{exp})
		} else {
			exp.Summary = summarize(exp.Runs, exp.Targets)
		}
	}
	return exp, err
}

func scanExperiment(row interface{ Scan(...any) error }) (*Experiment, error) {
	var exp Experiment
	var targets, created string
	var started, finished sql.NullString
	err := row.Scan(&exp.ID, &exp.SuiteID, &exp.SuiteRevision, &exp.Name, &exp.TriggerType, &exp.Status, &targets, &exp.Repetitions, &exp.JudgeModel, &exp.BaselineTarget, &exp.CaseFilter, &created, &started, &finished, &exp.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(targets), &exp.Targets); err != nil {
		return nil, err
	}
	exp.CreatedAt = parseTime(created)
	if started.Valid {
		value := parseTime(started.String)
		exp.StartedAt = &value
	}
	if finished.Valid {
		value := parseTime(finished.String)
		exp.FinishedAt = &value
	}
	return &exp, nil
}

func (s store) readRuns(experimentID string, compact bool) ([]Run, error) {
	query := runSelect
	if compact {
		// The panel loads traces, attempts and suggestions only when an inspector opens.
		query = `SELECT id,experiment_id,case_id,case_revision,target_index,repetition,simulation_attempt,status,stage,
 json_object('name',json_extract(case_snapshot_json,'$.name'),'goals',json_extract(case_snapshot_json,'$.goals')),target_snapshot_json,environment_run_id,NULL,NULL,NULL,'[]',judge_json,outcome,correctness_score,judge_score,quality_score,overall_score,started_at,finished_at,error,created_at,cancel_requested_at FROM eval_runs`
	}
	rows, err := s.db.Query(query+` WHERE experiment_id=? ORDER BY created_at,target_index,repetition`, experimentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *run)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if compact {
		return out, nil
	}
	for i := range out {
		out[i].Attempts, err = s.listAttempts(out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Suggestions, err = s.listSuggestions(out[i].ID)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s store) getRun(id string) (*Run, error) {
	run, err := scanRun(s.db.QueryRow(runSelect+` WHERE id=?`, id))
	if err != nil || run == nil {
		return run, err
	}
	run.Attempts, err = s.listAttempts(run.ID)
	if err != nil {
		return nil, err
	}
	run.Suggestions, err = s.listSuggestions(run.ID)
	return run, err
}

const runSelect = `SELECT id,experiment_id,case_id,case_revision,target_index,repetition,simulation_attempt,status,stage,case_snapshot_json,target_snapshot_json,environment_run_id,execution_json,collaborator_executions_json,voice_call_json,assertions_json,judge_json,outcome,correctness_score,judge_score,quality_score,overall_score,started_at,finished_at,error,created_at,cancel_requested_at FROM eval_runs`

func scanRun(row interface{ Scan(...any) error }) (*Run, error) {
	var run Run
	var caseRaw, targetRaw, assertionsRaw, created string
	var executionRaw, collaboratorsRaw, voiceCallRaw, judgeRaw, started, finished sql.NullString
	var correctness, judgeScore, quality, overall sql.NullFloat64
	var cancellation sql.NullString
	err := row.Scan(&run.ID, &run.ExperimentID, &run.CaseID, &run.CaseRevision, &run.TargetIndex, &run.Repetition, &run.SimulationAttempt, &run.Status, &run.Stage, &caseRaw, &targetRaw, &run.EnvironmentRunID, &executionRaw, &collaboratorsRaw, &voiceCallRaw, &assertionsRaw, &judgeRaw, &run.Outcome, &correctness, &judgeScore, &quality, &overall, &started, &finished, &run.Error, &created, &cancellation)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(caseRaw), &run.CaseSnapshot); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(targetRaw), &run.TargetSnapshot); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(assertionsRaw), &run.Assertions)
	if executionRaw.Valid {
		run.Execution = &sdk.RuntimeAgentExecution{}
		_ = json.Unmarshal([]byte(executionRaw.String), run.Execution)
	}
	if collaboratorsRaw.Valid {
		_ = json.Unmarshal([]byte(collaboratorsRaw.String), &run.Collaborators)
	}
	if voiceCallRaw.Valid {
		run.VoiceCall = &EnvironmentVoiceCall{}
		_ = json.Unmarshal([]byte(voiceCallRaw.String), run.VoiceCall)
	}
	if judgeRaw.Valid {
		run.Judge = &JudgeVerdict{}
		_ = json.Unmarshal([]byte(judgeRaw.String), run.Judge)
	}
	if correctness.Valid {
		value := correctness.Float64
		run.CorrectnessScore = &value
	}
	if judgeScore.Valid {
		value := judgeScore.Float64
		run.JudgeScore = &value
	}
	if quality.Valid {
		value := quality.Float64
		run.QualityScore = &value
	}
	if overall.Valid {
		value := overall.Float64
		run.OverallScore = &value
	}
	if started.Valid {
		value := parseTime(started.String)
		run.StartedAt = &value
	}
	if finished.Valid {
		value := parseTime(finished.String)
		run.FinishedAt = &value
	}
	run.CreatedAt = parseTime(created)
	if cancellation.Valid {
		t := parseTime(cancellation.String)
		run.CancelRequestedAt = &t
	}
	return &run, nil
}

func (s store) claimRun() (*Run, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	run, err := scanRun(tx.QueryRow(runSelect + ` WHERE status='queued' AND cancel_requested_at IS NULL AND NOT EXISTS(SELECT 1 FROM eval_experiments e WHERE e.id=eval_runs.experiment_id AND e.cancel_requested_at IS NOT NULL) ORDER BY created_at LIMIT 1`))
	if err != nil || run == nil {
		return run, err
	}
	now := formatTime(time.Now().UTC())
	result, err := tx.Exec(`UPDATE eval_runs SET status='running',stage='starting',started_at=? WHERE id=? AND status='queued' AND cancel_requested_at IS NULL`, now, run.ID)
	if err != nil {
		return nil, err
	}
	changed, _ := result.RowsAffected()
	if changed != 1 {
		return nil, nil
	}
	_, _ = tx.Exec(`UPDATE eval_experiments SET status='running',started_at=COALESCE(started_at,?) WHERE id=?`, now, run.ExperimentID)
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	value := parseTime(now)
	run.Status, run.Stage, run.StartedAt = "running", "starting", &value
	return run, nil
}

func (s store) updateRunProgress(id, stage, environmentRunID string) error {
	result, err := s.db.Exec(`UPDATE eval_runs SET stage=?,environment_run_id=? WHERE id=? AND status='running' AND cancel_requested_at IS NULL`, stage, environmentRunID, id)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 1 {
		return nil
	}
	var status string
	if err := s.db.QueryRow(`SELECT status FROM eval_runs WHERE id=?`, id).Scan(&status); err != nil {
		return err
	}
	requested, _ := s.cancellationRequested(id)
	if status == "cancelled" || requested {
		return errRunCancelled
	}
	return fmt.Errorf("eval run %s is not running (status %s)", id, status)
}

func (s store) finishRun(run *Run) error {
	var executionJSON, collaboratorsJSON, voiceCallJSON, judgeJSON any
	var metrics sdk.RuntimeAgentMetrics
	turns := 0
	if run.Execution != nil {
		executionJSON = encodeJSON(run.Execution)
		metrics = run.Execution.Metrics
		turns = run.Execution.Turns
	}
	if len(run.Collaborators) > 0 {
		collaboratorsJSON = encodeJSON(run.Collaborators)
	}
	if run.Judge != nil {
		judgeJSON = encodeJSON(run.Judge)
	}
	if run.VoiceCall != nil {
		voiceCallJSON = encodeJSON(run.VoiceCall)
	}
	result, err := s.db.Exec(`UPDATE eval_runs SET status=?,stage=?,environment_run_id=?,execution_json=?,cost_usd=?,tokens=?,duration_ms=?,turns=?,tool_calls=?,collaborator_executions_json=?,voice_call_json=?,assertions_json=?,judge_json=?,outcome=?,correctness_score=?,judge_score=?,quality_score=?,overall_score=?,finished_at=?,error=? WHERE id=? AND status!='cancelled' AND cancel_requested_at IS NULL`, run.Status, run.Stage, run.EnvironmentRunID, executionJSON, metrics.CostUSD, metrics.TokensIn+metrics.TokensOut, runDurationMS(run), turns, metrics.ToolCalls, collaboratorsJSON, voiceCallJSON, encodeJSON(run.Assertions), judgeJSON, run.Outcome, nullableFloat(run.CorrectnessScore), nullableFloat(run.JudgeScore), nullableFloat(run.QualityScore), nullableFloat(run.OverallScore), nullableTime(run.FinishedAt), run.Error, run.ID)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 0 {
		var status string
		if err := s.db.QueryRow(`SELECT status FROM eval_runs WHERE id=?`, run.ID).Scan(&status); err != nil {
			return err
		}
		requested, _ := s.cancellationRequested(run.ID)
		if status == "cancelled" || requested {
			return errRunCancelled
		}
		return fmt.Errorf("eval run %s could not be finished from status %s", run.ID, status)
	}
	return s.rollupExperiment(run.ExperimentID)
}

func (s store) retryInvalidSimulation(run *Run) (bool, error) {
	if run == nil || run.SimulationAttempt >= 1 {
		return false, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`
		UPDATE eval_runs
		SET status='queued',
			stage='retrying_simulation',
			simulation_attempt=simulation_attempt+1,
			environment_run_id='',
			execution_json=NULL,cost_usd=0,tokens=0,duration_ms=0,turns=0,tool_calls=0,
			collaborator_executions_json=NULL,
			voice_call_json=NULL,
			assertions_json='[]',
			judge_json=NULL,
			correctness_score=NULL,
			judge_score=NULL,
			overall_score=NULL,
			started_at=NULL,
			finished_at=NULL,
			error=''
		WHERE id=? AND simulation_attempt=? AND status='running' AND cancel_requested_at IS NULL AND NOT EXISTS(SELECT 1 FROM eval_experiments e WHERE e.id=eval_runs.experiment_id AND e.cancel_requested_at IS NOT NULL)
	`, run.ID, run.SimulationAttempt)
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		return false, err
	}
	_, err = tx.Exec(`UPDATE eval_experiments SET status='queued',finished_at=NULL WHERE id=? AND cancel_requested_at IS NULL`, run.ExperimentID)
	if err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (s store) rollupExperiment(id string) error {
	// A single statement avoids overwriting a concurrent retry with a stale rollup.
	_, err := s.db.Exec(`UPDATE eval_experiments SET status=CASE WHEN EXISTS(SELECT 1 FROM eval_runs WHERE experiment_id=? AND status IN ('queued','running')) THEN 'running' ELSE 'completed' END,
 finished_at=CASE WHEN EXISTS(SELECT 1 FROM eval_runs WHERE experiment_id=? AND status IN ('queued','running')) THEN NULL ELSE COALESCE(finished_at,?) END WHERE id=?`, id, id, formatTime(time.Now().UTC()), id)
	return err
}

func (s store) cancelExperiment(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := formatTime(time.Now().UTC())
	if _, err = tx.Exec(`UPDATE eval_experiments SET cancel_requested_at=COALESCE(cancel_requested_at,?) WHERE id=? AND status IN ('queued','running')`, now, id); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE eval_runs SET cancel_requested_at=COALESCE(cancel_requested_at,?),status=CASE WHEN status='queued' THEN 'cancelled' ELSE status END,outcome=CASE WHEN status='queued' THEN 'cancelled' ELSE outcome END,stage=CASE WHEN status='queued' THEN 'cancelled' ELSE 'cancelling' END,finished_at=CASE WHEN status='queued' THEN COALESCE(finished_at,?) ELSE finished_at END WHERE experiment_id=? AND status IN ('queued','running')`, now, now, id); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return s.rollupExperiment(id)
}

func (s store) retryRun(source *Run) (*Run, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var cancelled sql.NullString
	if err := tx.QueryRow(`SELECT cancel_requested_at FROM eval_experiments WHERE id=?`, source.ExperimentID).Scan(&cancelled); err != nil {
		return nil, err
	}
	if cancelled.Valid {
		return nil, errRunCancelled
	}
	if source.Status != "error" && source.Status != "pass" && source.Status != "fail" {
		return nil, errors.New("only finished runs may be retried")
	}
	run := *source
	run.ID = "run_" + token(12)
	run.Status = "queued"
	run.Stage = ""
	if err := tx.QueryRow(`SELECT MAX(repetition)+1 FROM eval_runs WHERE experiment_id=? AND case_id=? AND target_index=?`, source.ExperimentID, source.CaseID, source.TargetIndex).Scan(&run.Repetition); err != nil {
		return nil, err
	}
	run.SimulationAttempt = 0
	run.VoiceCall = nil
	run.Attempts = nil
	run.Suggestions = nil
	run.EnvironmentRunID, run.Execution, run.Judge, run.Error = "", nil, nil, ""
	run.Collaborators = nil
	run.Outcome = ""
	run.Assertions, run.CorrectnessScore, run.JudgeScore, run.QualityScore, run.OverallScore = nil, nil, nil, nil, nil
	run.StartedAt, run.FinishedAt = nil, nil
	run.CreatedAt = time.Now().UTC()
	_, err = tx.Exec(`INSERT INTO eval_runs(id,experiment_id,case_id,case_revision,target_index,repetition,status,case_snapshot_json,target_snapshot_json,created_at) VALUES(?,?,?,?,?,?,'queued',?,?,?)`, run.ID, run.ExperimentID, run.CaseID, run.CaseRevision, run.TargetIndex, run.Repetition, encodeJSON(run.CaseSnapshot), encodeJSON(run.TargetSnapshot), formatTime(run.CreatedAt))
	if err == nil {
		_, err = tx.Exec(`UPDATE eval_experiments SET status='queued',finished_at=NULL WHERE id=?`, run.ExperimentID)
	}
	if err != nil {
		return nil, err
	}
	return &run, tx.Commit()
}

func (s store) saveSuggestion(item *Suggestion) error {
	_, err := s.db.Exec(`INSERT INTO eval_suggestions(id,run_id,agent_id,directive,expected_etag,reason,status,created_at) VALUES(?,?,?,?,?,?,?,?)`, item.ID, item.RunID, item.AgentID, item.Directive, item.ExpectedETag, item.Reason, item.Status, formatTime(item.CreatedAt))
	return err
}

func (s store) getSuggestion(id string) (*Suggestion, error) {
	var item Suggestion
	var created string
	var applied sql.NullString
	err := s.db.QueryRow(`SELECT id,run_id,agent_id,directive,expected_etag,reason,status,created_at,applied_at FROM eval_suggestions WHERE id=?`, id).Scan(&item.ID, &item.RunID, &item.AgentID, &item.Directive, &item.ExpectedETag, &item.Reason, &item.Status, &created, &applied)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	item.CreatedAt = parseTime(created)
	if applied.Valid {
		value := parseTime(applied.String)
		item.AppliedAt = &value
	}
	return &item, nil
}

func (s store) listSuggestions(runID string) ([]Suggestion, error) {
	rows, err := s.db.Query(`SELECT id,run_id,agent_id,directive,expected_etag,reason,status,created_at,applied_at FROM eval_suggestions WHERE run_id=? ORDER BY created_at`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Suggestion{}
	for rows.Next() {
		var item Suggestion
		var created string
		var applied sql.NullString
		if err := rows.Scan(&item.ID, &item.RunID, &item.AgentID, &item.Directive, &item.ExpectedETag, &item.Reason, &item.Status, &created, &applied); err != nil {
			return nil, err
		}
		item.CreatedAt = parseTime(created)
		if applied.Valid {
			value := parseTime(applied.String)
			item.AppliedAt = &value
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s store) markSuggestionApplied(id string) error {
	_, err := s.db.Exec(`UPDATE eval_suggestions SET status='applied',applied_at=? WHERE id=? AND status='proposed'`, formatTime(time.Now().UTC()), id)
	return err
}

func (s store) dueSuites(now time.Time) ([]Suite, error) {
	rows, err := s.db.Query(`SELECT id,name,description,environment_id,judge_model,continuous_targets_json,schedule_minutes,required_pass_rate,enabled,revision,next_run_at,created_at,updated_at FROM eval_suites WHERE enabled=1 AND schedule_minutes>0 AND (next_run_at IS NULL OR next_run_at<=?)`, formatTime(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Suite{}
	for rows.Next() {
		item, err := scanSuite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

func (s store) reserveSchedule(suite Suite, now time.Time) (bool, error) {
	next := now.Add(time.Duration(suite.ScheduleMinutes) * time.Minute)
	result, err := s.db.Exec(`UPDATE eval_suites SET next_run_at=? WHERE id=? AND revision=? AND enabled=1 AND schedule_minutes>0 AND (next_run_at IS NULL OR next_run_at<=?)`, formatTime(next), suite.ID, suite.Revision, formatTime(now))
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
func formatTime(value time.Time) string { return value.UTC().Format(time.RFC3339Nano) }
func parseTime(value string) time.Time {
	parsed, _ := time.Parse(time.RFC3339Nano, value)
	return parsed
}
func nullableTime(value *time.Time) any {
	if value == nil {
		return nil
	}
	return formatTime(*value)
}
func nullableFloat(value *float64) any {
	if value == nil {
		return nil
	}
	return *value
}
func (s store) assertReady() error {
	if s.db == nil {
		return fmt.Errorf("eval database unavailable")
	}
	return nil
}

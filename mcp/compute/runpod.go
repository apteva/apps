package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	phasePreparing      = "preparing_submission"
	phaseSubmitting     = "submitting"
	phaseSubmitRetry    = "waiting_to_retry"
	phaseProviderQueued = "provider_queued"
	phaseProviderRun    = "provider_running"
	remoteActions       = 8
)

type invocation struct {
	id, connectionID, queueDeadline, expiry      int64
	project, status, phase, endpoint, upstreamID string
	input, stopReason                            string
	timeout, failures                            int
}

type providerJob struct {
	ID     string          `json:"id"`
	Status string          `json:"status"`
	Output json.RawMessage `json:"output"`
}

// A persisted provider submission holds capacity even during a service restart.
// An ambiguous submission reserves capacity until its RunPod TTL has elapsed.
const runpodCapacity = `(SELECT COUNT(*) FROM compute_jobs active
	JOIN compute_invocations inflight ON inflight.job_id=active.id
	WHERE active.project_id=j.project_id AND active.target=j.target AND
	(active.status IN ('running','cancelling') OR (active.status IN ('submission_unknown','outcome_unknown') AND inflight.upstream_expiry_ms>?)))`

func (a *App) dispatchRunPod(ctx context.Context, app *sdk.AppCtx) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() != nil || a.lifecycle.Err() != nil || len(a.remoteRuns) >= remoteActions {
		return nil
	}
	now := time.Now().UnixMilli()
	rows, err := app.AppDB().Query(`SELECT j.id FROM compute_invocations i JOIN compute_jobs j ON j.id=i.job_id
		WHERE i.next_check_ms<=? AND (j.status IN ('running','cancelling') OR
		(j.status='queued' AND (i.queue_deadline_ms<=? OR `+runpodCapacity+`<i.in_flight_limit)))
		ORDER BY j.status='queued', j.priority, j.id LIMIT 64`, now, now, now)
	if err != nil {
		return err
	}
	ids := make([]int64, 0, remoteActions)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		if !a.remoteRuns[id] {
			ids = append(ids, id)
		}
		if len(a.remoteRuns)+len(ids) == remoteActions {
			break
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	// Claim synchronously in priority order before launching goroutines.
	for _, id := range ids {
		job, err := loadInvocation(app.AppDB(), id)
		if err != nil {
			return err
		}
		launchSubmission := false
		if job.status == statusQueued && job.queueDeadline > now {
			launchSubmission, err = claimRunPod(app.AppDB(), job, now)
			if err != nil {
				return err
			}
			if !launchSubmission {
				continue
			}
		}
		a.remoteRuns[id] = true
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			defer func() { a.mu.Lock(); delete(a.remoteRuns, id); a.mu.Unlock() }()
			if err := a.advanceRunPod(app.WithProject(job.project), id, launchSubmission); err != nil {
				app.Logger().Warn("RunPod job check failed", "job", id, "error", err)
			}
		}()
	}
	return nil
}

func loadInvocation(db *sql.DB, id int64) (invocation, error) {
	job := invocation{id: id}
	err := db.QueryRow(`SELECT j.project_id,j.status,j.phase,j.timeout_s,i.connection_id,i.endpoint_id,i.upstream_id,
		i.input_json,i.queue_deadline_ms,i.upstream_expiry_ms,i.failures,i.stop_reason
		FROM compute_invocations i JOIN compute_jobs j ON j.id=i.job_id WHERE j.id=?`, id).Scan(&job.project, &job.status, &job.phase, &job.timeout,
		&job.connectionID, &job.endpoint, &job.upstreamID, &job.input, &job.queueDeadline, &job.expiry, &job.failures, &job.stopReason)
	return job, err
}

func claimRunPod(db *sql.DB, job invocation, now int64) (bool, error) {
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	started, err := changed(tx.Exec(`UPDATE compute_jobs AS j SET status='running',phase='preparing_submission',attempt=attempt+1,updated_at=?
		WHERE j.id=? AND (status='queued' OR (status='running' AND phase='waiting_to_retry'))
		AND (j.phase='waiting_to_retry' OR `+runpodCapacity+`<(SELECT in_flight_limit FROM compute_invocations WHERE job_id=j.id))`, timestamp(), job.id, now))
	if err != nil || !started {
		return false, err
	}
	// Leave a result retrieval window after the queue and execution budgets.
	expiry := max(now+10000, job.queueDeadline+int64(job.timeout)*1000+int64((30*time.Minute)/time.Millisecond))
	if _, err := tx.Exec(`UPDATE compute_invocations SET upstream_expiry_ms=? WHERE job_id=?`, expiry, job.id); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (a *App) advanceRunPod(app *sdk.AppCtx, id int64, submitClaim bool) error {
	db := app.AppDB()
	job, err := loadInvocation(db, id)
	if err != nil || !activeJob(job.status) {
		return err
	}
	now := time.Now().UnixMilli()
	if job.upstreamID == "" {
		if job.phase == phaseSubmitting && !submitClaim {
			return finishRunPod(app, job, statusSubmissionUnknown, "RunPod may have accepted this request. Compute has no upstream job ID.", nil)
		}
		if job.status == statusCancelling {
			return finishRunPod(app, job, statusCancelled, "", nil)
		}
		if job.queueDeadline <= now {
			return finishRunPod(app, job, statusFailed, "Job expired before leaving the Compute queue.", nil)
		}
		if job.phase == phaseSubmitRetry {
			submitClaim, err = claimRunPod(db, job, now)
			if err != nil || !submitClaim {
				return err
			}
			job, err = loadInvocation(db, id)
			if err != nil {
				return err
			}
			if job.status == statusCancelling {
				return finishRunPod(app, job, statusCancelled, "", nil)
			}
		}
		if !submitClaim && job.phase != phasePreparing {
			return nil
		}
		return a.submitRunPod(app, job)
	}
	if now >= job.expiry {
		return finishRunPod(app, job, statusOutcomeUnknown, "RunPod's job lifetime elapsed before Compute could confirm the outcome.", nil)
	}
	if job.status == statusCancelling {
		out, _, err := a.callRunPod(app, job, "cancel_job", map[string]any{"jobId": job.upstreamID})
		if err == nil && out.Status == "CANCELLED" && (out.ID == "" || out.ID == job.upstreamID) {
			return recordRunPodOutcome(app, job, out)
		}
		// The job may have finished before the cancellation request arrived.
	}
	out, code, err := a.callRunPod(app, job, "get_job_status", map[string]any{"jobId": job.upstreamID})
	if err != nil {
		if code == 404 && job.failures >= 2 {
			return finishRunPod(app, job, statusOutcomeUnknown, "RunPod no longer has a result for this job.", nil)
		}
		return deferRunPod(db, job, false)
	}
	if out.ID != "" && out.ID != job.upstreamID {
		return deferRunPod(db, job, false)
	}
	switch out.Status {
	case "COMPLETED", "FAILED", "TIMED_OUT", "CANCELLED":
		return recordRunPodOutcome(app, job, out)
	case "IN_QUEUE":
		if job.status != statusCancelling && job.phase != phaseProviderRun && job.queueDeadline <= now {
			return expireRunPodQueue(db, job.id)
		}
	case "IN_PROGRESS":
		if err := markRunPodStarted(app, job); err != nil {
			return err
		}
	default:
		return deferRunPod(db, job, false)
	}
	return deferRunPod(db, job, true)
}

func (a *App) submitRunPod(app *sdk.AppCtx, job invocation) error {
	db := app.AppDB()
	if a.lifecycle.Err() != nil {
		return finishRunPod(app, job, statusFailed, "Compute stopped before sending the RunPod request.", nil)
	}
	if err := verifyRunPodBinding(app, job.project, job.connectionID); err != nil {
		return finishRunPod(app, job, statusFailed, err.Error(), nil)
	}
	// Recheck after resolving the bound connection. Cancellation during the
	// actual call stays pending until Compute has an ID or knows it is unknown.
	current, err := loadInvocation(db, job.id)
	if err != nil {
		return err
	}
	if current.status == statusCancelling {
		return finishRunPod(app, current, statusCancelled, "", nil)
	}
	if time.Now().UnixMilli() >= current.queueDeadline {
		return finishRunPod(app, current, statusFailed, "Job expired before RunPod accepted it.", nil)
	}
	started, err := changed(db.Exec(`UPDATE compute_jobs SET phase='submitting',updated_at=?
		WHERE id=? AND status='running' AND phase='preparing_submission'`, timestamp(), current.id))
	if err != nil || !started {
		return err
	}
	out, code, err := a.executeRunPod(app, current, "run_endpoint_async", map[string]any{
		"input":  json.RawMessage(current.input),
		"policy": map[string]any{"executionTimeout": current.timeout * 1000, "ttl": max(int64(10000), current.expiry-time.Now().UnixMilli())},
	})
	if code == 429 {
		return deferRunPodSubmission(db, current)
	}
	if err != nil || out.ID == "" || len(out.ID) > 256 {
		switch code {
		case 400, 401, 403, 404, 405, 413, 422:
			return finishRunPod(app, current, statusFailed, fmt.Sprintf("RunPod rejected the job (HTTP %d).", code), nil)
		default:
			return finishRunPod(app, current, statusSubmissionUnknown, "RunPod may have accepted this request. Compute has no upstream job ID.", nil)
		}
	}
	// Durably retain the ID before interpreting provider state or cancellation.
	if err := recordRunPodID(db, current.id, out.ID); err != nil {
		return err
	}
	current.upstreamID = out.ID
	switch out.Status {
	case "COMPLETED", "FAILED", "TIMED_OUT", "CANCELLED":
		return recordRunPodOutcome(app, current, out)
	case "IN_PROGRESS":
		return markRunPodStarted(app, current)
	default:
		return nil
	}
}

func (a *App) callRunPod(app *sdk.AppCtx, job invocation, tool string, args map[string]any) (providerJob, int, error) {
	if err := verifyRunPodBinding(app, job.project, job.connectionID); err != nil {
		return providerJob{}, 0, err
	}
	return a.executeRunPod(app, job, tool, args)
}

func (a *App) executeRunPod(app *sdk.AppCtx, job invocation, tool string, args map[string]any) (providerJob, int, error) {
	var out providerJob
	args["endpointId"] = job.endpoint
	args["_project_id"] = job.project
	ctx, cancel := context.WithTimeout(a.lifecycle, 12*time.Second)
	defer cancel()
	result, err := sdk.ExecuteIntegrationToolContext(ctx, app.PlatformAPI(), job.connectionID, tool, args)
	if err != nil || result == nil {
		return out, 0, errors.New("RunPod did not return a response")
	}
	if !result.Success || result.Status < 200 || result.Status >= 300 {
		return out, result.Status, errors.New("RunPod request failed")
	}
	if err := json.Unmarshal(result.Data, &out); err != nil {
		return out, result.Status, errors.New("invalid RunPod job response")
	}
	return out, result.Status, nil
}

func recordRunPodID(db *sql.DB, id int64, upstreamID string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE compute_invocations SET upstream_id=?,input_json='',failures=0,next_check_ms=0 WHERE job_id=?`, upstreamID, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE compute_jobs SET phase='provider_queued',updated_at=? WHERE id=?`, timestamp(), id); err != nil {
		return err
	}
	return tx.Commit()
}

func deferRunPodSubmission(db *sql.DB, job invocation) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE compute_jobs SET phase='waiting_to_retry',updated_at=? WHERE id=?`, timestamp(), job.id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE compute_invocations SET failures=failures+1,next_check_ms=?,upstream_expiry_ms=0 WHERE job_id=?`,
		time.Now().Add(remoteBackoff(job.failures)).UnixMilli(), job.id); err != nil {
		return err
	}
	return tx.Commit()
}

func remoteBackoff(failures int) time.Duration {
	return time.Duration(1<<min(max(failures, 0), 4)) * time.Second
}

func deferRunPod(db *sql.DB, job invocation, healthy bool) error {
	failures := job.failures + 1
	delay := remoteBackoff(job.failures)
	if healthy {
		failures = 0
		delay = 2 * time.Second
	}
	_, err := db.Exec(`UPDATE compute_invocations SET failures=?,next_check_ms=? WHERE job_id=?`, failures, time.Now().Add(delay).UnixMilli(), job.id)
	return err
}

func markRunPodStarted(app *sdk.AppCtx, job invocation) error {
	now := timestamp()
	changed, err := changed(app.AppDB().Exec(`UPDATE compute_jobs SET phase='provider_running',started_at=?,updated_at=?
		WHERE id=? AND status IN ('running','cancelling') AND started_at IS NULL`, now, now, job.id))
	if err != nil || !changed {
		return err
	}
	current, err := getJob(app.AppDB(), job.project, job.id, 0, false)
	if err == nil {
		emitJob(app, "started", current)
	}
	return err
}

func expireRunPodQueue(db *sql.DB, id int64) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	changed, err := changed(tx.Exec(`UPDATE compute_jobs SET status='cancelling',updated_at=? WHERE id=? AND status='running'`, timestamp(), id))
	if err != nil {
		return err
	}
	if changed {
		if _, err := tx.Exec(`UPDATE compute_invocations SET stop_reason='queue_timeout',next_check_ms=0 WHERE job_id=?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func recordRunPodOutcome(app *sdk.AppCtx, job invocation, out providerJob) error {
	switch out.Status {
	case "COMPLETED":
		if err := markRunPodStarted(app, job); err != nil {
			return err
		}
		if len(out.Output) > 256<<10 {
			return finishRunPod(app, job, statusFailed, "RunPod result exceeded 256 KiB. Return an artifact reference for larger results.", nil)
		}
		return finishRunPod(app, job, statusOK, "", out.Output)
	case "FAILED":
		return finishRunPod(app, job, statusFailed, "RunPod reported that the job failed.", nil)
	case "TIMED_OUT":
		return finishRunPod(app, job, statusFailed, "RunPod execution timed out.", nil)
	case "CANCELLED":
		if job.stopReason == "queue_timeout" {
			return finishRunPod(app, job, statusFailed, "RunPod queue deadline elapsed. RunPod confirmed cancellation.", nil)
		}
		return finishRunPod(app, job, statusCancelled, "", nil)
	default:
		return errors.New("unexpected terminal RunPod status")
	}
}

func finishRunPod(app *sdk.AppCtx, job invocation, status, message string, result json.RawMessage) error {
	db := app.AppDB()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := timestamp()
	updated, err := changed(tx.Exec(`UPDATE compute_jobs SET status=?,phase='',completed_at=?,updated_at=?,error=?,
		cancelled_at=CASE WHEN ?='cancelled' THEN COALESCE(cancelled_at,?) ELSE cancelled_at END,
		progress_pct=CASE WHEN ?='ok' THEN 100 ELSE 0 END WHERE id=? AND status IN ('queued','running','cancelling')`,
		status, now, now, message, status, now, status, job.id))
	if err != nil || !updated {
		return err
	}
	if _, err := tx.Exec(`UPDATE compute_invocations SET input_json='',result_json=? WHERE job_id=?`, string(result), job.id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	finished, err := getJob(db, job.project, job.id, 0, false)
	if err != nil {
		return err
	}
	topic := status
	if status == statusOK {
		topic = "completed"
	}
	emitJob(app, topic, finished)
	return nil
}

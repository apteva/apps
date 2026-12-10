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
)

type providerJob struct {
	ID     string          `json:"id"`
	Status string          `json:"status"`
	Output json.RawMessage `json:"output"`
}

func (a *App) advanceRunPod(app *sdk.AppCtx, id int64, submitClaim bool) error {
	db := app.AppDB()
	job, err := a.invocation(db, id)
	if err != nil || !activeJob(job.status) {
		return err
	}
	if job.executor == runpodDirectExecutor {
		return a.advanceRunPodDirect(app, job)
	}
	now := time.Now().UnixMilli()
	if job.upstreamID == "" {
		if job.phase == phaseSubmitting && !submitClaim {
			return finishInvocation(app, job, statusSubmissionUnknown, "RunPod may have accepted this request. Compute has no upstream job ID.", nil)
		}
		if job.status == statusCancelling {
			return finishInvocation(app, job, statusCancelled, "", nil)
		}
		if job.queueDeadline <= now {
			return finishInvocation(app, job, statusFailed, "Job expired before leaving the Compute queue.", nil)
		}
		if job.phase == phaseSubmitRetry {
			submitClaim, err = claimInvocation(db, job, now)
			if err != nil || !submitClaim {
				return err
			}
			job, err = a.invocation(db, id)
			if err != nil {
				return err
			}
			if job.status == statusCancelling {
				return finishInvocation(app, job, statusCancelled, "", nil)
			}
		}
		if !submitClaim && job.phase != phasePreparing {
			return nil
		}
		return a.submitRunPod(app, job)
	}
	if now >= job.expiry {
		return finishInvocation(app, job, statusOutcomeUnknown, "RunPod's job lifetime elapsed before Compute could confirm the outcome.", nil)
	}
	if job.status == statusCancelling {
		out, _, err := a.callRunPod(app, job, "cancel_job", map[string]any{"jobId": job.upstreamID})
		if err == nil && out.Status == "CANCELLED" && (out.ID == "" || out.ID == job.upstreamID) {
			return recordRunPodOutcome(app, job, out)
		}
		// The job may have finished before the cancellation request arrived.
	}
	out, _, err := a.callRunPod(app, job, "get_job_status", map[string]any{"jobId": job.upstreamID})
	if err != nil {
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
		return finishInvocation(app, job, statusFailed, "Compute stopped before sending the RunPod request.", nil)
	}
	if err := verifyRunPodBinding(app, job.project, job.connectionID); err != nil {
		return finishInvocation(app, job, statusFailed, err.Error(), nil)
	}
	// Recheck after resolving the bound connection. Cancellation during the
	// actual call stays pending until Compute has an ID or knows it is unknown.
	current, err := a.invocation(db, job.id)
	if err != nil {
		return err
	}
	if current.status == statusCancelling {
		return finishInvocation(app, current, statusCancelled, "", nil)
	}
	if time.Now().UnixMilli() >= current.queueDeadline {
		return finishInvocation(app, current, statusFailed, "Job expired before RunPod accepted it.", nil)
	}
	if current.missingInput() {
		return finishInvocation(app, current, statusFailed, "The private input is no longer in memory.", nil)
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
			return finishInvocation(app, current, statusFailed, fmt.Sprintf("RunPod rejected the job (HTTP %d).", code), nil)
		default:
			return finishInvocation(app, current, statusSubmissionUnknown, "RunPod may have accepted this request. Compute has no upstream job ID.", nil)
		}
	}
	// Durably retain the ID before interpreting provider state or cancellation.
	if err := recordRunPodID(db, current.id, out.ID); err != nil {
		return err
	}
	current.memory.sent(current.id)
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
	_, err := db.Exec(`UPDATE compute_invocations SET failures=?,next_check_ms=? WHERE job_id=?`, failures, min(time.Now().Add(delay).UnixMilli(), job.expiry), job.id)
	return err
}

func markRunPodStarted(app *sdk.AppCtx, job invocation) error {
	now := timestamp()
	changed, err := changed(app.AppDB().Exec(`UPDATE compute_jobs SET phase='provider_running',started_at=?,updated_at=?
		WHERE id=? AND status IN ('running','cancelling') AND started_at IS NULL`, now, now, job.id))
	if err != nil || !changed {
		return err
	}
	return emitInvocationStarted(app, job)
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
			return finishInvocation(app, job, statusFailed, "RunPod result exceeded 256 KiB. Return an artifact reference for larger results.", nil)
		}
		return finishInvocation(app, job, statusOK, "", out.Output)
	case "FAILED":
		return finishInvocation(app, job, statusFailed, "RunPod reported that the job failed.", nil)
	case "TIMED_OUT":
		return finishInvocation(app, job, statusFailed, "RunPod execution timed out.", nil)
	case "CANCELLED":
		if job.stopReason == "queue_timeout" {
			return finishInvocation(app, job, statusFailed, "RunPod queue deadline elapsed. RunPod confirmed cancellation.", nil)
		}
		return finishInvocation(app, job, statusCancelled, "", nil)
	default:
		return errors.New("unexpected terminal RunPod status")
	}
}

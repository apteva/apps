package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const remoteActions = 8

type invocation struct {
	id, connectionID, queueDeadline, expiry             int64
	project, status, phase, endpoint, upstreamID        string
	input, stopReason, operation, providerRequestID     string
	timeout, failures, providerHTTPStatus               int
	executor, origin, path, credentialRef, invocationID string
	instancesInstallID, instanceID                      int64
	targetPort                                          int
	private                                             bool
	memory                                              *privateJobs
}

// Every target shares a concurrency limit across its configured destinations.
// An unresolved submission holds its slot until the captured deadline.
const invocationCapacity = `(SELECT COUNT(*) FROM compute_jobs active
	JOIN compute_invocations inflight ON inflight.job_id=active.id
	WHERE active.project_id=j.project_id AND active.target=j.target AND
	(active.status IN ('running','cancelling') OR (active.status IN ('submission_unknown','outcome_unknown') AND inflight.upstream_expiry_ms>?)))`

type invocationCandidate struct {
	id       int64
	executor string
	queued   int
	priority int
}

func (a *App) dispatchInvocations(ctx context.Context, app *sdk.AppCtx) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() != nil || a.lifecycle.Err() != nil {
		return nil
	}
	a.private.sweep(time.Now())
	now := time.Now().UnixMilli()
	var candidates []invocationCandidate
	for _, executor := range []string{runpodExecutor, runpodDirectExecutor, httpExecutor, instancesExecutor} {
		slots := remoteActions
		for _, activeExecutor := range a.remoteRuns {
			if activeExecutor == executor {
				slots--
			}
		}
		if slots > 0 {
			lane, err := a.invocationCandidates(app.AppDB(), executor, slots, now)
			if err != nil {
				return err
			}
			candidates = append(candidates, lane...)
		}
	}
	// A repointed target can have queued jobs on several executors. Merge
	// the eligible work before claiming their shared target capacity.
	slices.SortFunc(candidates, func(x, y invocationCandidate) int {
		if order := cmp.Compare(x.queued, y.queued); order != 0 {
			return order
		}
		if order := cmp.Compare(x.priority, y.priority); order != 0 {
			return order
		}
		return cmp.Compare(x.id, y.id)
	})
	for _, candidate := range candidates {
		if err := a.startInvocationAction(app, candidate, now); err != nil {
			return err
		}
	}
	return nil
}

// Separate action slots keep direct requests from delaying status checks for
// accepted RunPod jobs. The dispatcher lock protects the active IDs.
func (a *App) invocationCandidates(db *sql.DB, executor string, slots int, now int64) ([]invocationCandidate, error) {
	rows, err := db.Query(`SELECT j.id, j.status='queued', j.priority FROM compute_invocations i JOIN compute_jobs j ON j.id=i.job_id
		WHERE j.executor=? AND i.next_check_ms<=? AND (j.status IN ('running','cancelling') OR
		(j.status='queued' AND (i.queue_deadline_ms<=? OR `+invocationCapacity+`<i.in_flight_limit)))
		ORDER BY j.status='queued', j.priority, j.id LIMIT 64`, executor, now, now, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	candidates := make([]invocationCandidate, 0, slots)
	for rows.Next() {
		candidate := invocationCandidate{executor: executor}
		if err := rows.Scan(&candidate.id, &candidate.queued, &candidate.priority); err != nil {
			return nil, err
		}
		if _, active := a.remoteRuns[candidate.id]; !active {
			candidates = append(candidates, candidate)
		}
		if len(candidates) == slots {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return candidates, rows.Close()
}

func (a *App) startInvocationAction(app *sdk.AppCtx, candidate invocationCandidate, now int64) error {
	id, executor := candidate.id, candidate.executor
	job, err := loadInvocation(app.AppDB(), id)
	if err != nil {
		return err
	}
	launchSubmission := false
	if job.status == statusQueued && job.queueDeadline > now {
		launchSubmission, err = claimInvocation(app.AppDB(), job, now)
		if err != nil || !launchSubmission {
			return err
		}
	}
	a.remoteRuns[id] = executor
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer func() { a.mu.Lock(); delete(a.remoteRuns, id); a.mu.Unlock() }()
		scoped := app.WithProject(job.project)
		var err error
		switch executor {
		case runpodExecutor, runpodDirectExecutor:
			err = a.advanceRunPod(scoped, id, launchSubmission)
		default:
			err = a.advanceWorkerInvocation(scoped, id)
		}
		if err != nil {
			app.Logger().Warn("Invocation job check failed", "job", id, "executor", executor, "error", err)
		}
	}()
	return nil
}

func loadInvocation(db *sql.DB, id int64) (invocation, error) {
	job := invocation{id: id}
	err := db.QueryRow(`SELECT j.project_id,j.status,j.phase,j.timeout_s,i.connection_id,i.endpoint_id,i.upstream_id,
		i.input_json,i.queue_deadline_ms,i.upstream_expiry_ms,i.failures,i.stop_reason,j.executor,i.worker_origin,i.worker_path,i.credential_ref,
        i.instances_install_id,i.instance_id,i.target_port,i.invocation_id,i.operation,j.private
		FROM compute_invocations i JOIN compute_jobs j ON j.id=i.job_id WHERE j.id=?`, id).Scan(&job.project, &job.status, &job.phase, &job.timeout,
		&job.connectionID, &job.endpoint, &job.upstreamID, &job.input, &job.queueDeadline, &job.expiry, &job.failures, &job.stopReason, &job.executor, &job.origin, &job.path, &job.credentialRef,
		&job.instancesInstallID, &job.instanceID, &job.targetPort, &job.invocationID, &job.operation, &job.private)
	return job, err
}

// invocation loads a job along with any input held only in memory.
func (a *App) invocation(db *sql.DB, id int64) (invocation, error) {
	job, err := loadInvocation(db, id)
	if err == nil && job.private {
		job.memory = a.private
		job.input = a.private.input(id)
	}
	return job, err
}

func (job invocation) missingInput() bool { return job.private && job.input == "" }

func claimInvocation(db *sql.DB, job invocation, now int64) (bool, error) {
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	started, err := changed(tx.Exec(`UPDATE compute_jobs AS j SET status='running',phase='preparing_submission',attempt=attempt+1,updated_at=?
		WHERE j.id=? AND (status='queued' OR (status='running' AND phase='waiting_to_retry'))
		AND (j.phase='waiting_to_retry' OR `+invocationCapacity+`<(SELECT in_flight_limit FROM compute_invocations WHERE job_id=j.id))`, timestamp(), job.id, now))
	if err != nil || !started {
		return false, err
	}
	if job.executor == runpodExecutor {
		// RunPod has a separate result retrieval window after execution.
		expiry := max(now+10000, job.queueDeadline+int64(job.timeout)*1000+int64((30*time.Minute)/time.Millisecond))
		if _, err := tx.Exec(`UPDATE compute_invocations SET upstream_expiry_ms=? WHERE job_id=?`, expiry, job.id); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

func finishInvocation(app *sdk.AppCtx, job invocation, status, message string, result json.RawMessage) error {
	db := app.AppDB()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Serialize cancellation with completion while a direct request is
	// still in preparation. Once armed, the HTTP response owns the outcome.
	if job.executor != runpodExecutor {
		var state, phase string
		if err := tx.QueryRow(`SELECT status,phase FROM compute_jobs WHERE id=?`, job.id).Scan(&state, &phase); err != nil {
			return err
		}
		if state == statusCancelling && phase != phaseWorkerSent {
			status, message, result = statusCancelled, "", nil
		}
	}
	if job.private {
		// Keep the result before the job reads as finished. Only memory holds it.
		if status == statusOK {
			job.memory.finish(job.id, result)
		} else {
			job.memory.drop(job.id)
		}
		result = nil
	}
	now := timestamp()
	updated, err := changed(tx.Exec(`UPDATE compute_jobs SET status=?,phase='',completed_at=?,updated_at=?,error=?,
		cancelled_at=CASE WHEN ?='cancelled' THEN COALESCE(cancelled_at,?) ELSE cancelled_at END,
		progress_pct=CASE WHEN ?='ok' THEN 100 ELSE 0 END WHERE id=? AND status IN ('queued','running','cancelling')`,
		status, now, now, message, status, now, status, job.id))
	if err != nil || !updated {
		job.memory.drop(job.id)
		return err
	}
	if _, err := tx.Exec(`UPDATE compute_invocations SET input_json='',result_json=?,provider_http_status=?,provider_request_id=? WHERE job_id=?`, string(result), job.providerHTTPStatus, job.providerRequestID, job.id); err != nil {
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

func emitInvocationStarted(app *sdk.AppCtx, job invocation) error {
	current, err := getJob(app.AppDB(), job.project, job.id, 0, false)
	if err == nil {
		emitJob(app, "started", current)
	}
	return err
}

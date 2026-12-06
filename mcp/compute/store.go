package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	statusQueued            = "queued"
	statusRunning           = "running"
	statusCancelling        = "cancelling"
	statusOK                = "ok"
	statusFailed            = "failed"
	statusCancelled         = "cancelled"
	statusSubmissionUnknown = "submission_unknown"
	statusOutcomeUnknown    = "outcome_unknown"
)

var (
	errNotFound                      = errors.New("job not found")
	errAlreadyFinished               = errors.New("job has already finished")
	errUnknownCancellation           = errors.New("cancellation cannot be confirmed for a job with an unknown outcome")
	errWorkerCancellationUnsupported = errors.New("the request has already started and the executor has no cancellation operation")
)

type ComputeJob struct {
	ID                 int64           `json:"id"`
	ProjectID          string          `json:"project_id"`
	Target             string          `json:"target,omitempty"`
	Phase              string          `json:"phase,omitempty"`
	Result             json.RawMessage `json:"result,omitempty"`
	ProviderHTTPStatus int             `json:"provider_http_status,omitempty"`
	ProviderRequestID  string          `json:"provider_request_id,omitempty"`
	OwnerApp           string          `json:"owner_app,omitempty"`
	OwnerRef           string          `json:"owner_ref,omitempty"`
	Priority           int             `json:"priority"`
	ResourceClass      string          `json:"resource_class"`
	Pool               string          `json:"pool,omitempty"`
	HostID             *int64          `json:"host_id,omitempty"`
	Executor           string          `json:"executor"`
	Kind               string          `json:"kind"`
	TimeoutSeconds     int             `json:"timeout_s"`
	Status             string          `json:"status"`
	CanCancel          bool            `json:"can_cancel"`
	Attempt            int             `json:"attempt"`
	ProgressPct        int             `json:"progress_pct"`
	Output             string          `json:"output,omitempty"`
	OutputTruncated    bool            `json:"output_truncated,omitempty"`
	Error              string          `json:"error,omitempty"`
	ExitCode           *int            `json:"exit_code,omitempty"`
	QueuedAt           string          `json:"queued_at"`
	StartedAt          string          `json:"started_at,omitempty"`
	CompletedAt        string          `json:"completed_at,omitempty"`
	UpdatedAt          string          `json:"updated_at"`
	CancelledAt        string          `json:"cancelled_at,omitempty"`

	ownerInstallID int64
	workloadName   string
	workloadID     string
	finishStatus   string
}

type JobFilter struct {
	Status, OwnerApp, ResourceClass, Pool string
	HostID, OwnerInstallID, BeforeID      int64
	Limit                                 int
}

type jobInput struct {
	Command string
	CWD     string
	Env     map[string]string
}

type jobResult struct {
	status, output, message string
	exitCode                *int
	truncated               bool
}

const jobColumns = `id, project_id, owner_app, owner_ref, priority, resource_class, pool, host_id, executor, kind,
	timeout_s, status, attempt, progress_pct, error, exit_code, queued_at, started_at, completed_at, updated_at,
	cancelled_at, owner_install_id, workload_name, workload_id, finish_status, output_truncated, target, phase`

func submitJob(ctx *sdk.AppCtx, project string, owner *sdk.Caller, args map[string]any) (*ComputeJob, bool, error) {
	if !configBool(ctx, "local_enabled", true) {
		return nil, false, errors.New("the local Containers executor is disabled")
	}
	if _, present := args["host_id"]; present && !isLocalHost(args["host_id"]) {
		return nil, false, errors.New("remote placement is unavailable")
	}
	command, _ := args["command"].(string)
	if strings.TrimSpace(command) == "" || len(command) > 32768 || strings.ContainsRune(command, 0) {
		return nil, false, errors.New("command must contain 1 to 32768 bytes of shell text")
	}
	if kind := strArg(args, "kind"); kind != "" && kind != "shell" {
		return nil, false, errors.New("only shell jobs are supported")
	}
	cwd := strArg(args, "cwd")
	if cwd != "" && (!path.IsAbs(cwd) || len(cwd) > 1024 || strings.ContainsRune(cwd, 0)) {
		return nil, false, errors.New("cwd must be an absolute path inside the container")
	}
	timeout := configInt(ctx, "default_timeout_seconds", 1800, 1, 86400)
	if raw, present := args["timeout_s"]; present {
		timeout = int(intArg(raw, 0))
		if timeout < 1 || timeout > 86400 {
			return nil, false, errors.New("timeout_s must be between 1 and 86400")
		}
	}
	env, err := parseEnv(args["env"])
	if err != nil {
		return nil, false, err
	}
	ownerRef, key := strArg(args, "owner_ref"), strArg(args, "idempotency_key")
	class, pool := strArg(args, "resource_class"), strArg(args, "pool")
	if len(key) > 256 || len(ownerRef) > 256 || len(class) > 128 || len(pool) > 128 {
		return nil, false, errors.New("job metadata exceeds the maximum length")
	}
	if class == "" {
		class = "default"
	}
	if pool != "" {
		return nil, false, errors.New("pool placement is unavailable")
	}
	encoded, err := json.Marshal(env)
	if err != nil {
		return nil, false, err
	}
	db := ctx.AppDB()
	tx, err := db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	now := timestamp()
	var id int64
	err = tx.QueryRow(`INSERT INTO compute_jobs (
		project_id, owner_app, owner_install_id, owner_ref, submit_key, priority, resource_class,
		executor, kind, command, timeout_s, queued_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'containers', 'shell', '', ?, ?, ?)
		ON CONFLICT(project_id, owner_install_id, submit_key) WHERE submit_key != '' DO NOTHING
		RETURNING id`, project, owner.AppName, owner.AppInstallID, ownerRef, key, parsePriority(args["priority"]),
		class, timeout, now, now).Scan(&id)
	created := err == nil
	if created {
		_, err = tx.Exec(`INSERT INTO compute_job_inputs (job_id, command, cwd, env_json) VALUES (?, ?, ?, ?)`, id, command, cwd, string(encoded))
	} else if errors.Is(err, sql.ErrNoRows) && key != "" {
		var previousKind string
		err = tx.QueryRow(`SELECT id,kind FROM compute_jobs WHERE project_id=? AND owner_install_id=? AND submit_key=?`, project, owner.AppInstallID, key).Scan(&id, &previousKind)
		if err == nil && previousKind != "shell" {
			err = errors.New("idempotency key already belongs to a different job kind")
		}
	}
	if err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	job, err := getJob(db, project, id, owner.AppInstallID, false)
	return job, created, err
}

func isLocalHost(raw any) bool { return intArg(raw, -1) == 0 }

func getJob(db *sql.DB, project string, id, owner int64, withOutput bool) (*ComputeJob, error) {
	columns := jobColumns + ", '', '', 0, ''"
	if withOutput {
		columns = jobColumns + `, output, COALESCE((SELECT result_json FROM compute_invocations WHERE job_id=compute_jobs.id),''),
			COALESCE((SELECT provider_http_status FROM compute_invocations WHERE job_id=compute_jobs.id),0),
			COALESCE((SELECT provider_request_id FROM compute_invocations WHERE job_id=compute_jobs.id),'')`
	}
	job, err := scanJob(db.QueryRow(`SELECT `+columns+` FROM compute_jobs WHERE project_id=? AND id=? AND (?=0 OR owner_install_id=?)`, project, id, owner, owner))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return job, err
}

func listJobs(db *sql.DB, project string, f JobFilter) ([]*ComputeJob, error) {
	return queryJobs(db, `project_id=? AND (?=0 OR owner_install_id=?) AND (?='' OR status=?)
		AND (?='' OR owner_app=?) AND (?='' OR resource_class=?) AND (?='' OR pool=?)
		AND (?=0 OR host_id=?) AND (?=0 OR id<?) ORDER BY id DESC LIMIT ?`, project, f.OwnerInstallID, f.OwnerInstallID,
		f.Status, f.Status, f.OwnerApp, f.OwnerApp, f.ResourceClass, f.ResourceClass, f.Pool, f.Pool,
		f.HostID, f.HostID, f.BeforeID, f.BeforeID, f.Limit)
}

func queryJobs(db *sql.DB, tail string, args ...any) ([]*ComputeJob, error) {
	rows, err := db.Query(`SELECT `+jobColumns+`, '', '', 0, '' FROM compute_jobs WHERE `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := make([]*ComputeJob, 0)
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func claimNextJob(db *sql.DB, limit int) (*ComputeJob, error) {
	now := timestamp()
	return scanJob(db.QueryRow(`UPDATE compute_jobs SET status='running', attempt=attempt+1, started_at=?, updated_at=?
		WHERE id=(SELECT id FROM compute_jobs WHERE status='queued' AND executor='containers' ORDER BY priority, id LIMIT 1)
		AND (SELECT COUNT(*) FROM compute_jobs WHERE executor='containers' AND status IN ('running','cancelling')) < ?
		RETURNING `+jobColumns+`, '', '', 0, ''`, now, now, limit))
}

func loadInput(db *sql.DB, id int64) (jobInput, error) {
	var in jobInput
	var env string
	err := db.QueryRow(`SELECT inputs.command, inputs.cwd, inputs.env_json FROM compute_job_inputs inputs
		JOIN compute_jobs jobs ON inputs.job_id=jobs.id WHERE jobs.id=? AND jobs.status='running' AND jobs.finish_status='' `, id).Scan(&in.Command, &in.CWD, &env)
	if err != nil {
		return jobInput{}, err
	}
	err = json.Unmarshal([]byte(env), &in.Env)
	return in, err
}

func recordWorkloadName(db *sql.DB, id int64, name string) (bool, error) {
	return changed(db.Exec(`UPDATE compute_jobs SET workload_name=? WHERE id=? AND status='running' AND finish_status=''`, name, id))
}

func recordWorkloadID(db *sql.DB, id int64, workloadID string) error {
	_, err := db.Exec(`UPDATE compute_jobs SET workload_id=? WHERE id=?`, workloadID, id)
	return err
}

func stageResult(db *sql.DB, id int64, result jobResult) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`UPDATE compute_jobs SET finish_status=CASE WHEN status='cancelling' THEN 'cancelled' ELSE ? END,
		output=?, output_truncated=?, exit_code=?, error=CASE WHEN status='cancelling' THEN '' ELSE ? END,
		updated_at=? WHERE id=? AND status IN ('running','cancelling') AND finish_status=''`,
		result.status, result.output, result.truncated, result.exitCode, result.message, timestamp(), id)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM compute_job_inputs WHERE job_id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func finishJob(db *sql.DB, id int64) (*ComputeJob, error) {
	now := timestamp()
	return scanJob(db.QueryRow(`UPDATE compute_jobs SET status=finish_status, finish_status='',
		progress_pct=CASE WHEN finish_status='ok' THEN 100 ELSE 0 END, completed_at=?, updated_at=?
		WHERE id=? AND status IN ('running','cancelling') AND finish_status!='' RETURNING `+jobColumns+`, '', '', 0, ''`, now, now, id))
}

func markInterrupted(db *sql.DB, id int64) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`UPDATE compute_jobs SET finish_status=CASE WHEN status='cancelling' THEN 'cancelled' ELSE 'failed' END,
		error=CASE WHEN status='cancelling' THEN '' ELSE 'Compute restarted before the job finished.' END,
		updated_at=? WHERE executor='containers' AND status IN ('running','cancelling') AND finish_status='' AND (?=0 OR id=?)`, timestamp(), id, id)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM compute_job_inputs WHERE job_id IN (
		SELECT id FROM compute_jobs WHERE finish_status!='' AND (?=0 OR id=?))`, id, id); err != nil {
		return err
	}
	return tx.Commit()
}

func requestCancellation(db *sql.DB, project string, id, owner int64) (*ComputeJob, bool, error) {
	now := timestamp()
	tx, err := db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	job, err := scanJob(tx.QueryRow(`UPDATE compute_jobs SET
		status=CASE WHEN status='queued' THEN 'cancelled' ELSE 'cancelling' END,
		completed_at=CASE WHEN status='queued' THEN ? ELSE completed_at END,
		cancelled_at=?, updated_at=?
		WHERE id=? AND project_id=? AND (?=0 OR owner_install_id=?) AND status IN ('queued','running') AND finish_status=''
		AND phase!=?
		RETURNING `+jobColumns+`, '', '', 0, ''`, now, now, now, id, project, owner, owner, phaseWorkerSent))
	if err == nil {
		if _, err := tx.Exec(`DELETE FROM compute_job_inputs WHERE job_id=?`, id); err != nil {
			return nil, false, err
		}
		if job.Kind == "invoke" {
			if _, err := tx.Exec(`UPDATE compute_invocations SET next_check_ms=0,
				input_json=CASE WHEN ?='cancelled' THEN '' ELSE input_json END WHERE job_id=?`, job.Status, id); err != nil {
				return nil, false, err
			}
		}
		if err := tx.Commit(); err != nil {
			return nil, false, err
		}
		return job, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	if err := tx.Rollback(); err != nil {
		return nil, false, err
	}
	job, err = getJob(db, project, id, owner, false)
	if err != nil {
		return nil, false, err
	}
	if job.Status == statusCancelling || job.Status == statusCancelled {
		return job, false, nil
	}
	if job.Status == statusSubmissionUnknown || job.Status == statusOutcomeUnknown {
		return job, false, errUnknownCancellation
	}
	if job.Status == statusRunning && job.Phase == phaseWorkerSent {
		return job, false, errWorkerCancellationUnsupported
	}
	return job, false, errAlreadyFinished
}

func changed(result sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

func timestamp() string { return time.Now().UTC().Format(time.RFC3339Nano) }

type summary struct {
	Counts  map[string]int `json:"counts"`
	Pending []*ComputeJob  `json:"pending"`
	Running []*ComputeJob  `json:"running"`
	Recent  []*ComputeJob  `json:"recent"`
	Enabled bool           `json:"enabled"`
}

func queueSummary(db *sql.DB, project string) (summary, error) {
	out := summary{Counts: map[string]int{}}
	rows, err := db.Query(`SELECT status, COUNT(*) FROM compute_jobs WHERE project_id=? GROUP BY status`, project)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return out, err
		}
		out.Counts[status] = count
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	out.Pending, err = queryJobs(db, `project_id=? AND status='queued' ORDER BY priority, id LIMIT 20`, project)
	if err != nil {
		return out, err
	}
	out.Running, err = queryJobs(db, `project_id=? AND status IN ('running','cancelling') ORDER BY id DESC LIMIT 20`, project)
	if err != nil {
		return out, err
	}
	out.Recent, err = queryJobs(db, `project_id=? AND status IN ('ok','failed','cancelled','submission_unknown','outcome_unknown') ORDER BY id DESC LIMIT 20`, project)
	return out, err
}

type scanner interface{ Scan(...any) error }

func scanJob(row scanner) (*ComputeJob, error) {
	job := &ComputeJob{}
	var started, completed, cancelled sql.NullString
	var result string
	err := row.Scan(&job.ID, &job.ProjectID, &job.OwnerApp, &job.OwnerRef, &job.Priority, &job.ResourceClass, &job.Pool,
		&job.HostID, &job.Executor, &job.Kind, &job.TimeoutSeconds, &job.Status, &job.Attempt, &job.ProgressPct, &job.Error,
		&job.ExitCode, &job.QueuedAt, &started, &completed, &job.UpdatedAt, &cancelled, &job.ownerInstallID,
		&job.workloadName, &job.workloadID, &job.finishStatus, &job.OutputTruncated, &job.Target, &job.Phase, &job.Output, &result, &job.ProviderHTTPStatus, &job.ProviderRequestID)
	if err != nil {
		return nil, err
	}
	if job.Executor == runpodDirectExecutor {
		job.Executor = runpodExecutor
	}
	if result != "" {
		job.Result = json.RawMessage(result)
	}
	job.CanCancel = (job.Status == statusQueued || job.Status == statusRunning) && job.finishStatus == "" && job.Phase != phaseWorkerSent
	job.StartedAt, job.CompletedAt, job.CancelledAt = started.String, completed.String, cancelled.String
	return job, nil
}

func parsePriority(v any) int {
	if label, ok := v.(string); ok {
		switch strings.ToLower(strings.TrimSpace(label)) {
		case "high":
			return 10
		case "heavy", "low":
			return 80
		}
	}
	return int(max(0, min(100, intArg(v, 50))))
}

func parseEnv(raw any) (map[string]string, error) {
	out := map[string]string{}
	if raw == nil {
		return out, nil
	}
	values, ok := raw.(map[string]any)
	if !ok || len(values) > 64 {
		return nil, errors.New("env must be an object with at most 64 entries")
	}
	for key, rawValue := range values {
		value, ok := rawValue.(string)
		if !ok || len(key) > 128 || len(value) > 4096 || strings.ContainsRune(value, 0) || !envKeyRE.MatchString(key) || strings.HasPrefix(strings.ToUpper(key), "APTEVA_") {
			return nil, fmt.Errorf("invalid environment entry %q", key)
		}
		out[key] = value
	}
	return out, nil
}

func parseID(s string) int64 {
	id, _ := strconv.ParseInt(s, 10, 64)
	return max(id, 0)
}

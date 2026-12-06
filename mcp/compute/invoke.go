package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const runpodExecutor = "runpod"

var targetNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// A configured target contains routing and policy only. Compute stores the
// selected values on each job, while the platform retains the credentials.
type runpodTarget struct {
	ProjectID     string   `json:"project_id"`
	Name          string   `json:"name"`
	Executor      string   `json:"executor"`
	ConnectionID  int64    `json:"connection_id"`
	EndpointID    string   `json:"endpoint_id"`
	AllowedApps   []string `json:"allowed_apps"`
	InFlightLimit int      `json:"max_in_flight"`
	QueueTimeout  int      `json:"queue_timeout_s"`
}

type invokeRequest struct {
	Target        string         `json:"target"`
	Input         map[string]any `json:"input"`
	Timeout       int            `json:"timeout_s"`
	Priority      int            `json:"priority"`
	OwnerRef      string         `json:"owner_ref"`
	ResourceClass string         `json:"resource_class"`
}

func parseInvoke(app *sdk.AppCtx, args map[string]any) (invokeRequest, string, int, error) {
	req := invokeRequest{Target: strArg(args, "target"), Timeout: configInt(app, "default_timeout_seconds", 1800, 5, 86400), Priority: parsePriority(args["priority"]), OwnerRef: strArg(args, "owner_ref"), ResourceClass: strArg(args, "resource_class")}
	if req.ResourceClass == "" {
		req.ResourceClass = "default"
	}
	input, ok := args["input"].(map[string]any)
	if !ok || input == nil || !targetNamePattern.MatchString(req.Target) {
		return req, "", 0, errors.New("invoke requires a target name and an input object")
	}
	for _, key := range []string{"command", "cwd", "env", "host_id", "pool", "endpoint_id", "connection_id", "executor", "provider", "url", "webhook", "policy", "s3Config"} {
		if _, present := args[key]; present {
			return req, "", 0, fmt.Errorf("%s is unavailable for invoke jobs", key)
		}
	}
	req.Input = input
	if raw, present := args["timeout_s"]; present {
		req.Timeout = int(intArg(raw, 0))
	}
	if req.Timeout < 5 || req.Timeout > 86400 {
		return req, "", 0, errors.New("invoke timeout_s must be between 5 and 86400")
	}
	wait := intArg(args["wait_ms"], 0)
	if raw, present := args["wait_ms"]; present {
		wait = intArg(raw, -1)
	}
	if wait < 0 || wait > 5000 {
		return req, "", 0, errors.New("wait_ms must be between 0 and 5000")
	}
	key := strArg(args, "idempotency_key")
	if len(key) > 256 || len(req.OwnerRef) > 256 || len(req.ResourceClass) > 128 {
		return req, "", 0, errors.New("job metadata exceeds the maximum length")
	}
	return req, key, int(wait), nil
}

func resolveRunPodTarget(app *sdk.AppCtx, caller *sdk.Caller, name string) (runpodTarget, error) {
	var targets []runpodTarget
	raw := strings.TrimSpace(app.Config()["targets"])
	if raw == "" {
		return runpodTarget{}, errors.New("Compute targets are not configured")
	}
	if len(raw) > 65536 {
		return runpodTarget{}, errors.New("Compute target configuration exceeds 64 KiB")
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&targets); err != nil || !json.Valid([]byte(raw)) || len(targets) > 128 {
		return runpodTarget{}, errors.New("Compute targets must be a JSON array with at most 128 entries")
	}
	var selected *runpodTarget
	for _, target := range targets {
		if target.ProjectID == "" {
			target.ProjectID = app.CurrentProject()
		}
		if target.Name != name || target.ProjectID != caller.ProjectID {
			continue
		}
		if selected != nil {
			return runpodTarget{}, errors.New("duplicate target in project configuration")
		}
		selected = &target
	}
	if selected == nil || !slices.Contains(selected.AllowedApps, caller.AppName) {
		return runpodTarget{}, errors.New("target is unavailable to this app in the current project")
	}
	if selected.Executor != runpodExecutor {
		return runpodTarget{}, errors.New("this target executor is unavailable")
	}
	if selected.ConnectionID <= 0 || !targetNamePattern.MatchString(selected.EndpointID) {
		return runpodTarget{}, errors.New("target requires a RunPod connection ID and a valid endpoint ID")
	}
	if selected.InFlightLimit == 0 {
		selected.InFlightLimit = 1
	}
	if selected.QueueTimeout == 0 {
		selected.QueueTimeout = 600
	}
	if selected.InFlightLimit < 1 || selected.InFlightLimit > 64 || selected.QueueTimeout < 10 || selected.QueueTimeout > 86400 {
		return runpodTarget{}, errors.New("target max_in_flight must be 1–64 and queue_timeout_s must be 10–86400")
	}
	return *selected, nil
}

func verifyRunPodBinding(app *sdk.AppCtx, project string, id int64) error {
	for _, binding := range app.IntegrationsFor("runpod") {
		if binding.ConnectionID != id || binding.AppSlug != runpodExecutor {
			continue
		}
		conn, err := app.PlatformAPI().GetConnection(id)
		if err == nil && conn != nil && conn.ProjectID == project && conn.AppSlug == runpodExecutor {
			return nil
		}
	}
	return errors.New("target requires a bound RunPod connection in the same project")
}

func (a *App) toolInvoke(callCtx context.Context, app *sdk.AppCtx, owner *sdk.Caller, args map[string]any) (any, error) {
	req, key, waitMS, err := parseInvoke(app, args)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(req)
	if err != nil || len(encoded) > 256<<10 {
		return nil, errors.New("invoke input exceeds 256 KiB or contains invalid JSON")
	}
	// Defaults and target policy are resolved on the first attempt. Changing
	// them must leave an omitted timeout equivalent on subsequent retries.
	if _, present := args["timeout_s"]; !present {
		fingerprintRequest := req
		fingerprintRequest.Timeout = 0
		encoded, _ = json.Marshal(fingerprintRequest)
	}
	hash := sha256.Sum256(encoded)
	fingerprint := hex.EncodeToString(hash[:])
	job, err := findInvokeReplay(app.AppDB(), owner, key, fingerprint)
	if err != nil {
		return nil, err
	}
	if job == nil {
		target, err := resolveRunPodTarget(a.ctx, owner, req.Target)
		if err != nil {
			return nil, err
		}
		if err := verifyRunPodBinding(app, owner.ProjectID, target.ConnectionID); err != nil {
			return nil, err
		}
		a.mu.Lock()
		if a.lifecycle.Err() != nil {
			a.mu.Unlock()
			return nil, errors.New("Compute is shutting down")
		}
		job, err = insertInvocation(app, owner, target, req, key, fingerprint)
		if err == nil && job != nil {
			emitJob(app, "queued", job)
		}
		a.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if job == nil {
			job, err = findInvokeReplay(app.AppDB(), owner, key, fingerprint)
			if err != nil {
				return nil, err
			}
			if job == nil {
				return nil, errors.New("could not find the existing invocation")
			}
		} else if err := a.dispatchRunPod(callCtx, a.ctx); err != nil {
			app.Logger().Warn("RunPod dispatch will retry on its next tick", "error", err)
		}
	}
	if waitMS > 0 && activeJob(job.Status) {
		job, err = waitInvocation(callCtx, app, owner, job, time.Duration(waitMS)*time.Millisecond)
		if err != nil {
			return nil, err
		}
	}
	return map[string]any{"job_id": job.ID, "status": job.Status, "job": job}, nil
}

func activeJob(status string) bool {
	return status == statusQueued || status == statusRunning || status == statusCancelling
}

func waitInvocation(ctx context.Context, app *sdk.AppCtx, owner *sdk.Caller, job *ComputeJob, wait time.Duration) (*ComputeJob, error) {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return job, nil
		case <-deadline.C:
			return getJob(app.AppDB(), owner.ProjectID, job.ID, owner.AppInstallID, true)
		case <-tick.C:
			current, err := getJob(app.AppDB(), owner.ProjectID, job.ID, owner.AppInstallID, true)
			if err != nil || !activeJob(current.Status) {
				return current, err
			}
			job = current
		}
	}
}

func findInvokeReplay(db *sql.DB, owner *sdk.Caller, key, fingerprint string) (*ComputeJob, error) {
	if key == "" {
		return nil, nil
	}
	var id int64
	var hash sql.NullString
	err := db.QueryRow(`SELECT j.id, i.request_hash FROM compute_jobs j LEFT JOIN compute_invocations i ON i.job_id=j.id
		WHERE j.project_id=? AND j.owner_install_id=? AND j.submit_key=?`, owner.ProjectID, owner.AppInstallID, key).Scan(&id, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !hash.Valid || hash.String != fingerprint {
		return nil, errors.New("idempotency key already belongs to a different job request")
	}
	return getJob(db, owner.ProjectID, id, owner.AppInstallID, true)
}

func insertInvocation(app *sdk.AppCtx, owner *sdk.Caller, target runpodTarget, req invokeRequest, key, fingerprint string) (*ComputeJob, error) {
	db := app.AppDB()
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var id int64
	now := timestamp()
	err = tx.QueryRow(`INSERT INTO compute_jobs (project_id,owner_app,owner_install_id,owner_ref,submit_key,priority,resource_class,
		executor,kind,command,timeout_s,target,phase,queued_at,updated_at) VALUES (?,?,?,?,?,?,?,'runpod','invoke','',?,?,'waiting',?,?)
		ON CONFLICT(project_id,owner_install_id,submit_key) WHERE submit_key!='' DO NOTHING RETURNING id`,
		owner.ProjectID, owner.AppName, owner.AppInstallID, req.OwnerRef, key, req.Priority, req.ResourceClass, req.Timeout, target.Name, now, now).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) && key != "" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	input, err := json.Marshal(req.Input)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(`INSERT INTO compute_invocations(job_id,connection_id,endpoint_id,in_flight_limit,request_hash,input_json,queue_deadline_ms)
		VALUES(?,?,?,?,?,?,?)`, id, target.ConnectionID, target.EndpointID, target.InFlightLimit, fingerprint, string(input), time.Now().Add(time.Duration(target.QueueTimeout)*time.Second).UnixMilli())
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return getJob(db, owner.ProjectID, id, owner.AppInstallID, false)
}

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

type managedSpec struct {
	Name         string                     `json:"name"`
	Executor     string                     `json:"executor"`
	ConnectionID int64                      `json:"connection_id"`
	Image        string                     `json:"image"`
	GPUPool      string                     `json:"gpu_pool"`
	MaxWorkers   int                        `json:"max_workers"`
	IdleTimeout  int                        `json:"idle_timeout_s"`
	Timeout      int                        `json:"timeout_s"`
	AllowedApps  []string                   `json:"allowed_apps"`
	Mode         string                     `json:"mode,omitempty"`
	Serving      *managedServing            `json:"serving,omitempty"`
	Artifacts    map[string]managedArtifact `json:"artifacts,omitempty"`
	Config       map[string]string          `json:"config,omitempty"`
	FlashBoot    bool                       `json:"flashboot,omitempty"`
	MinWorkers   int                        `json:"min_workers,omitempty"`
	ZeroIdleCost bool                       `json:"zero_idle_cost,omitempty"`
}

type managedPolicy struct {
	Managers         []string `json:"managers"`
	Connections      []int64  `json:"connections"`
	ImagePrefixes    []string `json:"image_prefixes"`
	GPUPools         []string `json:"gpu_pools"`
	MaxTargets       int      `json:"max_targets"`
	MaxWorkers       int      `json:"max_workers"`
	DirectOperations []string `json:"direct_operations"`
	ArtifactPrefixes []string `json:"artifact_prefixes"`
	ConfigKeys       []string `json:"config_keys"`
}

type managedScaling struct {
	Type        string `json:"type"`
	MinWorkers  int    `json:"min_workers"`
	MaxWorkers  int    `json:"max_workers"`
	IdleTimeout int    `json:"idle_timeout_s"`
}

type managedTarget struct {
	ID                int64           `json:"id"`
	Name              string          `json:"name"`
	RequestedRevision string          `json:"requested_revision"`
	DeployedRevision  string          `json:"deployed_revision,omitempty"`
	State             string          `json:"state"`
	Retiring          bool            `json:"retiring"`
	Error             string          `json:"error,omitempty"`
	Workers           json.RawMessage `json:"workers,omitempty"`
	RunningWorkers    *int            `json:"running_workers,omitempty"`
	Scaling           *managedScaling `json:"scaling,omitempty"`
	ObservedAt        int64           `json:"observed_at_ms,omitempty"`
	Effective         *managedSpec    `json:"effective,omitempty"`

	project, providerName, providerID, requestedJSON string
	owner, connection                                int64
	requested                                        managedSpec
}

var (
	pinnedImage       = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*/[a-z0-9][a-z0-9._/-]*@sha256:[a-f0-9]{64}$`)
	workerPool        = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,39}$`)
	errMissingTarget  = errors.New("execution target is not configured in this project")
	errTargetRetiring = errors.New("managed target name is reserved until deletion is confirmed")
)

const managedSelect = `SELECT id,project_id,name,owner_install_id,connection_id,provider_name,COALESCE(provider_id,''),
	requested_spec,requested_revision,deployed_spec,deployed_revision,state,delete_requested,error,workers,observed_at_ms
	FROM compute_managed_targets`

func scanManaged(row scanner) (managedTarget, error) {
	var target managedTarget
	var deployed, workers string
	if err := row.Scan(&target.ID, &target.project, &target.Name, &target.owner, &target.connection, &target.providerName, &target.providerID,
		&target.requestedJSON, &target.RequestedRevision, &deployed, &target.DeployedRevision, &target.State, &target.Retiring, &target.Error, &workers, &target.ObservedAt); err != nil {
		return target, err
	}
	if err := json.Unmarshal([]byte(target.requestedJSON), &target.requested); err != nil {
		return target, err
	}
	if deployed != "" {
		if err := json.Unmarshal([]byte(deployed), &target.Effective); err != nil {
			return target, err
		}
	}
	if target.Effective != nil {
		target.Scaling = &managedScaling{Type: target.Effective.scaler(), MaxWorkers: target.Effective.MaxWorkers, IdleTimeout: target.Effective.IdleTimeout}
	}
	if workers != "" {
		target.Workers = json.RawMessage(workers)
		var observation runPodWorkerObservation
		if err := json.Unmarshal(target.Workers, &observation); err != nil {
			return target, err
		}
		if running, known := observation.Summary["running"]; known {
			target.RunningWorkers = &running
		}
	}
	return target, nil
}

func managedByName(db *sql.DB, project, name string) (managedTarget, error) {
	return scanManaged(db.QueryRow(managedSelect+` WHERE project_id=? AND name=? ORDER BY id DESC LIMIT 1`, project, name))
}

func managedManager(app *sdk.AppCtx, caller *sdk.Caller) (managedPolicy, error) {
	var policies map[string]managedPolicy
	if err := json.Unmarshal([]byte(app.Config()["managed_target_policy"]), &policies); err != nil {
		return managedPolicy{}, errors.New("managed target provisioning is disabled")
	}
	policy := policies[caller.ProjectID]
	if !slices.Contains(policy.Managers, caller.AppName) || policy.MaxTargets < 1 || policy.MaxTargets > 16 ||
		policy.MaxWorkers < 1 || policy.MaxWorkers > 8 {
		return managedPolicy{}, errors.New("this app is not authorized to manage targets in the project")
	}
	return policy, nil
}

func parseManagedSpec(raw any, policy managedPolicy) (managedSpec, error) {
	var spec managedSpec
	encoded, err := json.Marshal(raw)
	if err != nil || len(encoded) > 16<<10 {
		return spec, errors.New("invalid or oversized managed target specification")
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&spec); err != nil {
		return spec, errors.New("invalid managed target specification")
	}
	if !targetNamePattern.MatchString(spec.Name) || spec.Executor != runpodExecutor ||
		!slices.Contains(policy.Connections, spec.ConnectionID) || !slices.Contains(policy.GPUPools, spec.GPUPool) ||
		!workerPool.MatchString(spec.GPUPool) {
		return spec, errors.New("target name, RunPod connection or GPU pool is unavailable")
	}
	allowedImage := false
	for _, prefix := range policy.ImagePrefixes {
		if prefix != "" && (strings.HasSuffix(prefix, "/") || strings.HasSuffix(prefix, "@")) && strings.HasPrefix(spec.Image, prefix) {
			allowedImage = true
			break
		}
	}
	if len(spec.Image) > 512 || !pinnedImage.MatchString(spec.Image) || !allowedImage {
		return spec, errors.New("an approved worker image pinned by SHA-256 digest is required")
	}
	if spec.MaxWorkers < 1 || spec.MaxWorkers > policy.MaxWorkers || spec.IdleTimeout < 5 || spec.IdleTimeout > 60 ||
		spec.Timeout < 5 || spec.Timeout > 600 || len(spec.AllowedApps) < 1 || len(spec.AllowedApps) > 16 {
		return spec, errors.New("target requires a bounded worker count, 5–60s idle timeout, 5–600s execution timeout and allowed apps")
	}
	for _, app := range spec.AllowedApps {
		if !targetNamePattern.MatchString(app) {
			return spec, errors.New("invalid allowed app name")
		}
	}
	slices.Sort(spec.AllowedApps)
	spec.AllowedApps = slices.Compact(spec.AllowedApps)
	err = normalizeManagedMode(&spec, policy)
	return spec, err
}

func (a *App) toolTargetApply(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	caller, err := boundCaller(ctx, app)
	if err != nil {
		return nil, err
	}
	policy, err := managedManager(a.ctx, caller)
	if err != nil {
		return nil, err
	}
	spec, err := parseManagedSpec(args["spec"], policy)
	if err != nil {
		return nil, err
	}
	configured, err := configuredInvokeTarget(a.ctx, caller.ProjectID, spec.Name)
	if err != nil {
		return nil, err
	}
	if configured != nil {
		return nil, errors.New("target name already belongs to an operator-configured route")
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(raw)
	revision := hex.EncodeToString(hash[:])
	db := app.AppDB()
	existing, err := managedByName(db, caller.ProjectID, spec.Name)
	if err == nil && existing.State != "deleted" {
		if existing.owner != caller.AppInstallID {
			return nil, errNotFound
		}
		if existing.Retiring {
			return nil, errTargetRetiring
		}
		if existing.RequestedRevision == revision {
			return existing, nil
		}
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err := verifyRunPodBinding(app.WithProject(caller.ProjectID), caller.ProjectID, spec.ConnectionID); err != nil {
		return nil, err
	}
	if err := verifyManagedCatalog(app.WithProject(caller.ProjectID), spec); err != nil {
		return nil, err
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	current, err := managedByName(db, caller.ProjectID, spec.Name)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && current.State == "deleted") {
		// Check capacity in the same write that reserves the name. The
		// partial unique index allows one current deployment and keeps history.
		created, insertErr := changed(db.Exec(`INSERT INTO compute_managed_targets
			(project_id,name,owner_install_id,connection_id,provider_name,requested_spec,requested_revision)
			SELECT ?,?,?,?,?,?,?
			WHERE (SELECT COUNT(*) FROM compute_managed_targets WHERE project_id=? AND state!='deleted') < ?
			ON CONFLICT(project_id,name) WHERE state!='deleted' DO NOTHING`,
			caller.ProjectID, spec.Name, caller.AppInstallID, spec.ConnectionID, "apteva-"+strings.ToLower(rand.Text()), string(raw), revision,
			caller.ProjectID, policy.MaxTargets))
		if insertErr != nil {
			return nil, insertErr
		}
		current, err = managedByName(db, caller.ProjectID, spec.Name)
		if !created && (errors.Is(err, sql.ErrNoRows) || (err == nil && current.State == "deleted")) {
			return nil, errors.New("project managed target limit reached")
		}
	}
	switch {
	case err != nil:
		return nil, err
	case current.owner != caller.AppInstallID:
		return nil, errNotFound
	case current.Retiring:
		return nil, errTargetRetiring
	case current.RequestedRevision == revision:
		return current, nil
	case current.State != "ready" || current.connection != spec.ConnectionID:
		return nil, errors.New("target must be ready and retain its original connection before applying a new revision")
	case current.requested.Mode != spec.Mode:
		return nil, errors.New("changing RunPod serving mode requires a new target name")
	}
	updated, err := changed(db.Exec(`UPDATE compute_managed_targets
		SET state='updating',requested_spec=?,requested_revision=?,error='',next_check_ms=0
		WHERE id=? AND state='ready' AND delete_requested=0 AND requested_revision=?`, string(raw), revision, current.ID, current.RequestedRevision))
	if err != nil {
		return nil, err
	}
	if !updated {
		return nil, errors.New("managed target changed while applying a new revision")
	}
	return managedByName(db, caller.ProjectID, spec.Name)
}

func (a *App) toolTargetGet(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	caller, err := boundCaller(ctx, app)
	if err != nil {
		return nil, err
	}
	target, err := managedByName(app.AppDB(), caller.ProjectID, strArg(args, "target"))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	if target.owner != caller.AppInstallID && (target.Effective == nil || !slices.Contains(target.Effective.AllowedApps, caller.AppName)) {
		return nil, errNotFound
	}
	return target, nil
}

func (a *App) toolTargetDelete(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	caller, err := boundCaller(ctx, app)
	if err != nil {
		return nil, err
	}
	if _, err := managedManager(a.ctx, caller); err != nil {
		return nil, err
	}
	db := app.AppDB()
	a.mu.Lock()
	defer a.mu.Unlock()
	target, err := managedByName(db, caller.ProjectID, strArg(args, "target"))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	if target.owner != caller.AppInstallID {
		return nil, errNotFound
	}
	if !target.Retiring {
		if _, err := db.Exec(`UPDATE compute_managed_targets SET delete_requested=1,next_check_ms=0 WHERE id=?`, target.ID); err != nil {
			return nil, err
		}
		target.Retiring = true
	}
	return target, nil
}

func resolveManagedInvocation(db *sql.DB, caller *sdk.Caller, name string) (invokeTarget, error) {
	target, err := managedByName(db, caller.ProjectID, name)
	if errors.Is(err, sql.ErrNoRows) {
		return invokeTarget{}, errMissingTarget
	}
	if err != nil {
		return invokeTarget{}, err
	}
	if target.Effective == nil || !slices.Contains(target.Effective.AllowedApps, caller.AppName) {
		return invokeTarget{}, errMissingTarget
	}
	if target.State != "ready" || target.Retiring {
		return invokeTarget{}, errors.New("managed target is not accepting new jobs")
	}
	executor, operation := runpodExecutor, ""
	if target.Effective.Mode == "direct" {
		if target.Effective.Serving == nil || !targetNamePattern.MatchString(target.providerID) {
			return invokeTarget{}, errors.New("managed direct target has an invalid stored route")
		}
		executor, operation = runpodDirectExecutor, target.Effective.Serving.Operation
	}
	return invokeTarget{ProjectID: target.project, Name: target.Name, Executor: executor, Operation: operation,
		ConnectionID: target.connection, EndpointID: target.providerID, InFlightLimit: target.Effective.MaxWorkers,
		QueueTimeout: 600, ManagedID: target.ID, ManagedRevision: target.DeployedRevision, ManagedTimeout: target.Effective.Timeout}, nil
}

func verifyManagedAdmission(tx *sql.Tx, target invokeTarget) error {
	if target.ManagedID == 0 {
		return nil
	}
	var found int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM compute_managed_targets
		WHERE id=? AND deployed_revision=? AND state='ready' AND delete_requested=0`, target.ManagedID, target.ManagedRevision).Scan(&found); err != nil {
		return err
	}
	if found != 1 {
		return errors.New("managed target changed while the job was being submitted")
	}
	return nil
}

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func (a *App) dispatchManagedTargets(ctx context.Context, app *sdk.AppCtx) error {
	a.mu.Lock()
	if a.managedRunning || a.lifecycle.Err() != nil || ctx.Err() != nil {
		a.mu.Unlock()
		return nil
	}
	a.managedRunning = true
	a.wg.Add(1)
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.managedRunning = false
		a.mu.Unlock()
		a.wg.Done()
	}()
	db := app.AppDB()
	rows, err := db.Query(managedSelect+` WHERE state!='deleted' AND (state!='failed' OR delete_requested=1)
		AND next_check_ms<=? ORDER BY next_check_ms,id LIMIT 4`, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	defer rows.Close()
	var targets []managedTarget
	for rows.Next() {
		target, err := scanManaged(rows)
		if err != nil {
			return err
		}
		targets = append(targets, target)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, target := range targets {
		if a.lifecycle.Err() != nil {
			return nil
		}
		if err := reconcileManagedTarget(a.lifecycle, app.WithProject(target.project), target); err != nil {
			return err
		}
	}
	return nil
}

func managedState(db *sql.DB, target managedTarget, state, message string, delay time.Duration) error {
	_, err := db.Exec(`UPDATE compute_managed_targets SET state=?,error=?,next_check_ms=? WHERE id=? AND state=? AND requested_revision=?`,
		state, message, time.Now().Add(delay).UnixMilli(), target.ID, target.State, target.RequestedRevision)
	return err
}

func reconcileManagedTarget(ctx context.Context, app *sdk.AppCtx, target managedTarget) error {
	db := app.AppDB()
	if target.Retiring {
		if target.providerID != "" {
			return retireManagedTarget(ctx, app, target)
		}
		if target.State == "pending" || target.State == "failed" {
			return managedState(db, target, "deleted", "", 0)
		}
		// A possibly accepted create still needs ownership reconciliation.
	}
	switch target.State {
	case "pending":
		return createManagedTarget(ctx, app, target)
	case "creating", "create_unknown":
		return reconcileManagedCreation(ctx, app, target)
	case "updating":
		return updateManagedTarget(ctx, app, target)
	case "verifying", "update_sent", "ready":
		return inspectManagedTarget(ctx, app, target)
	default:
		return nil
	}
}

func createManagedTarget(ctx context.Context, app *sdk.AppCtx, target managedTarget) error {
	db := app.AppDB()
	if err := verifyRunPodBinding(app, target.project, target.connection); err != nil {
		return managedState(db, target, "failed", err.Error(), 0)
	}
	if err := verifyManagedCatalog(app, target.requested); err != nil {
		return managedState(db, target, "failed", err.Error(), 0)
	}
	armed, err := changed(db.Exec(`UPDATE compute_managed_targets SET state='creating' WHERE id=? AND state='pending' AND delete_requested=0`, target.ID))
	if err != nil || !armed {
		return err
	}
	target.State = "creating"
	args := runPodManagedArgs(target.requested)
	args["name"] = target.providerName
	args["type"] = target.requested.providerType()
	var endpoint runPodManagedEndpoint
	err = runPodManage(ctx, app, target, "create_endpoint", args, &endpoint)
	if runPodTargetRejected(err) {
		return managedState(db, target, "failed", err.Error(), 0)
	}
	if err != nil || endpoint.Name != target.providerName || !runPodManagedID.MatchString(endpoint.ID) {
		return managedState(db, target, "create_unknown", "Create may have been accepted. Compute will look for the recorded endpoint name.", 5*time.Second)
	}
	return recordManagedProviderID(db, target, endpoint.ID)
}

func recordManagedProviderID(db *sql.DB, target managedTarget, id string) error {
	_, err := db.Exec(`UPDATE compute_managed_targets SET provider_id=?,state='verifying',error='',next_check_ms=0
		WHERE id=? AND state=? AND provider_id IS NULL`, id, target.ID, target.State)
	return err
}

func reconcileManagedCreation(ctx context.Context, app *sdk.AppCtx, target managedTarget) error {
	db := app.AppDB()
	if err := verifyRunPodBinding(app, target.project, target.connection); err != nil {
		return managedState(db, target, "create_unknown", err.Error(), 15*time.Second)
	}
	var response struct {
		Endpoints []runPodManagedEndpoint `json:"endpoints"`
	}
	err := runPodManage(ctx, app, target, "list_endpoints", map[string]any{}, &response)
	if err != nil {
		return managedState(db, target, "create_unknown", err.Error(), 15*time.Second)
	}
	var candidate runPodManagedEndpoint
	for _, endpoint := range response.Endpoints {
		if endpoint.Name != target.providerName {
			continue
		}
		if candidate.ID != "" {
			return managedState(db, target, "create_unknown", "Multiple endpoints match the saved create name. An operator must resolve ownership.", 30*time.Second)
		}
		candidate = endpoint
	}
	if !runPodManagedID.MatchString(candidate.ID) {
		return managedState(db, target, "create_unknown", "No unambiguous endpoint with the saved name is visible yet.", 15*time.Second)
	}
	candidateTarget := target
	candidateTarget.providerID = candidate.ID
	endpoint, err := confirmOwnedEndpoint(ctx, app, candidateTarget)
	if err != nil || !runPodMatchesSpec(endpoint, target.requested) {
		return managedState(db, target, "create_unknown", "The endpoint found by name could not be verified against the saved specification.", 15*time.Second)
	}
	return recordManagedProviderID(db, target, endpoint.ID)
}

func managedJobsDrained(db *sql.DB, id int64) (bool, error) {
	var count int
	err := db.QueryRow(`SELECT COUNT(*) FROM compute_jobs j JOIN compute_invocations i ON i.job_id=j.id
		WHERE i.managed_target_id=? AND (j.status IN ('queued','running','cancelling') OR
			(j.status IN ('submission_unknown','outcome_unknown') AND i.upstream_expiry_ms>?))`, id, time.Now().UnixMilli()).Scan(&count)
	return count == 0, err
}

func updateManagedTarget(ctx context.Context, app *sdk.AppCtx, target managedTarget) error {
	db := app.AppDB()
	drained, err := managedJobsDrained(db, target.ID)
	if err != nil {
		return err
	}
	if !drained {
		return managedState(db, target, target.State, "", 2*time.Second)
	}
	if err := verifyRunPodBinding(app, target.project, target.connection); err != nil {
		return managedState(db, target, target.State, err.Error(), 15*time.Second)
	}
	if err := verifyManagedCatalog(app, target.requested); err != nil {
		return managedState(db, target, target.State, err.Error(), 15*time.Second)
	}
	endpoint, err := confirmOwnedEndpoint(ctx, app, target)
	if err != nil {
		return managedState(db, target, target.State, err.Error(), 15*time.Second)
	}
	if runPodMatchesSpec(endpoint, target.requested) {
		return publishManagedObservation(ctx, app, target, target.requestedJSON, target.RequestedRevision)
	}
	armed, err := changed(db.Exec(`UPDATE compute_managed_targets SET state='update_sent' WHERE id=? AND state='updating' AND delete_requested=0`, target.ID))
	if err != nil || !armed {
		return err
	}
	target.State = "update_sent"
	args := runPodManagedArgs(target.requested)
	args["endpointId"] = target.providerID
	err = runPodManage(ctx, app, target, "update_endpoint", args, nil)
	if runPodTargetRejected(err) {
		return managedState(db, target, "ready", err.Error(), 10*time.Second)
	}
	if err != nil {
		return managedState(db, target, "update_sent", err.Error(), 5*time.Second)
	}
	return nil
}

func inspectManagedTarget(ctx context.Context, app *sdk.AppCtx, target managedTarget) error {
	db := app.AppDB()
	if err := verifyRunPodBinding(app, target.project, target.connection); err != nil {
		return managedState(db, target, target.State, err.Error(), 15*time.Second)
	}
	endpoint, err := confirmOwnedEndpoint(ctx, app, target)
	if err != nil {
		state := target.State
		if managementStatus(err) == 404 {
			state = "failed"
		}
		return managedState(db, target, state, err.Error(), 15*time.Second)
	}
	if target.requested.Mode == "direct" && !targetNamePattern.MatchString(endpoint.ID) {
		return managedState(db, target, "failed", "RunPod endpoint ID is not a valid routing hostname label.", 0)
	}
	if target.State == "ready" && target.Effective != nil {
		if !runPodMatchesSpec(endpoint, *target.Effective) {
			return managedState(db, target, "failed", "Effective RunPod settings no longer match the deployed revision.", 0)
		}
		return publishManagedObservation(ctx, app, target, "", "")
	}
	if !runPodMatchesSpec(endpoint, target.requested) {
		if target.State == "verifying" {
			return managedState(db, target, "failed", "RunPod did not report the requested endpoint configuration.", 0)
		}
		return managedState(db, target, target.State, "Waiting for RunPod to report the requested revision.", 10*time.Second)
	}
	return publishManagedObservation(ctx, app, target, target.requestedJSON, target.RequestedRevision)
}

func publishManagedObservation(ctx context.Context, app *sdk.AppCtx, target managedTarget, spec, revision string) error {
	db := app.AppDB()
	var observation runPodWorkerObservation
	err := runPodManage(ctx, app, target, "list_endpoint_workers", map[string]any{"endpointId": target.providerID}, &observation)
	if err != nil {
		return managedState(db, target, target.State, err.Error(), 10*time.Second)
	}
	if observation.Summary == nil {
		return managedState(db, target, target.State, "No worker summary returned by RunPod.", 10*time.Second)
	}
	if target.State == "update_sent" || target.State == "updating" {
		for _, worker := range observation.Workers {
			if worker.Status != "IDLE" && worker.Stale {
				return managedState(db, target, target.State, "Waiting for workers on the previous revision to stop.", 5*time.Second)
			}
		}
	}
	raw, err := json.Marshal(observation)
	if err != nil {
		return err
	}
	now := time.Now()
	_, err = db.Exec(`UPDATE compute_managed_targets SET workers=?,observed_at_ms=?,next_check_ms=?,state='ready',
		error=CASE WHEN ?!='' OR requested_revision=deployed_revision THEN '' ELSE error END,
		deployed_spec=COALESCE(NULLIF(?,''),deployed_spec),deployed_revision=COALESCE(NULLIF(?,''),deployed_revision)
		WHERE id=? AND state=? AND requested_revision=?`,
		string(raw), now.UnixMilli(), now.Add(5*time.Second).UnixMilli(), revision, spec, revision, target.ID, target.State, target.RequestedRevision)
	return err
}

func retireManagedTarget(ctx context.Context, app *sdk.AppCtx, target managedTarget) error {
	db := app.AppDB()
	drained, err := managedJobsDrained(db, target.ID)
	if err != nil {
		return err
	}
	if !drained {
		return managedState(db, target, target.State, "Waiting for accepted jobs to drain.", 2*time.Second)
	}
	if !runPodManagedID.MatchString(target.providerID) {
		return errors.New("invalid stored RunPod endpoint ID")
	}
	if err := verifyRunPodBinding(app, target.project, target.connection); err != nil {
		return managedState(db, target, target.State, err.Error(), 15*time.Second)
	}
	_, err = confirmOwnedEndpoint(ctx, app, target)
	if managementStatus(err) == 404 {
		return managedState(db, target, "deleted", "", 0)
	}
	if err != nil {
		return managedState(db, target, target.State, err.Error(), 15*time.Second)
	}
	if err := managedState(db, target, "deleting", "", 5*time.Second); err != nil {
		return err
	}
	target.State = "deleting"
	err = runPodManage(ctx, app, target, "delete_endpoint", map[string]any{"endpointId": target.providerID}, nil)
	if err != nil && managementStatus(err) != 404 {
		return managedState(db, target, "deleting", err.Error(), 15*time.Second)
	}
	// Mark deleted only after a management GET confirms absence.
	return nil
}

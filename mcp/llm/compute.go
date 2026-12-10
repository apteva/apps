package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"time"

	sdk "github.com/apteva/app-sdk"
)

var (
	computeTargetName  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	errComputeExecuted = errors.New("Compute invocation ended")
	errComputeRefused  = errors.New("Compute did not accept the request")
)

const computeTimeout = 180 // worker execution, excluding time in the queue

// Only operator-declared routes may invoke a target with the LLM app's identity.
func eligibleComputeRoutes(db *sql.DB, project string, req gatewayRequest, public *PublicModel, attempts []providerAttempt) ([]providerAttempt, error) {
	var eligible []providerAttempt
	var rejected error
	for _, attempt := range attempts {
		if attempt.Provider == "compute" {
			if req.Stream || boolArg(req.Body, "stream") || (req.Endpoint != endpointChat && req.Endpoint != "responses") || !computeTextRequest(req.Body) {
				rejected = userError("Compute models support non-streaming text chat only")
				continue
			}
			native, found, err := computeWorkerModel(db, project, public, attempt.Model)
			if err != nil {
				return nil, err
			}
			if !found {
				rejected = userError("Compute target is not configured in a public model route")
				continue
			}
			attempt.WorkerModel = native
		}
		eligible = append(eligible, attempt)
	}
	if len(eligible) == 0 {
		return nil, rejected
	}
	return eligible, nil
}

func computeWorkerModel(db *sql.DB, project string, public *PublicModel, routeModel string) (string, bool, error) {
	var models []PublicModel
	if public != nil {
		models = []PublicModel{*public}
	} else {
		var err error
		models, err = dbPublicModelsList(db, project, true)
		if err != nil {
			return "", false, err
		}
	}
	var native string
	found := false
	for _, model := range models {
		for _, route := range model.Routes {
			if route.Provider != "compute" || route.Model != routeModel {
				continue
			}
			if found && native != route.WorkerModel {
				return "", false, userError("select a public model name for this Compute target")
			}
			native, found = route.WorkerModel, true
		}
	}
	return native, found, nil
}

func computeTextRequest(body map[string]any) bool {
	if body["audio"] != nil {
		return false
	}
	if modalities, ok := body["modalities"].([]any); ok {
		for _, modality := range modalities {
			if modality != "text" {
				return false
			}
		}
	}
	messages, _ := body["messages"].([]any)
	for _, item := range messages {
		msg, _ := item.(map[string]any)
		if msg["audio"] != nil {
			return false
		}
		parts, _ := msg["content"].([]any)
		for _, part := range parts {
			block, _ := part.(map[string]any)
			if strArg(block, "type") != "text" {
				return false
			}
		}
	}
	return true
}

type computeRequest struct {
	usageID, installID, jobID, created int64
	target, key                        string
	input                              json.RawMessage
	uncertain                          bool // a submission failed and may still arrive
	notPrivate                         bool // Compute ignored the private flag
}

var (
	// computeRetryWindow limits how long a connected customer waits while
	// Compute cannot be reached.
	computeRetryWindow = 2 * time.Minute
	// computeLease protects a live request from recovery by another process.
	computeLease = time.Minute
)

type computeJob struct {
	ID      int64           `json:"id"`
	Status  string          `json:"status"`
	Result  json.RawMessage `json:"result"`
	Private bool            `json:"private"`
	// ResultAvailable is set for private jobs, whose replies Compute keeps in
	// memory for a limited time.
	ResultAvailable *bool `json:"result_available"`
}

func (adm *gatewayAdmission) invokeCompute(ctx context.Context, route providerAttempt, input map[string]any) (*chatResult, error) {
	app := adm.appCtx.WithProject(adm.ident.ProjectID)
	binding := app.IntegrationFor("compute")
	if binding == nil || binding.InstallID <= 0 {
		return nil, providerError(503, "Compute installation is not bound")
	}
	if _, saves := adm.app.computeNotPrivate.Load(binding.InstallID); saves {
		return nil, providerError(503, computeTooOldMsg)
	}
	delete(input, "request_id")
	delete(input, "stream_options")
	input["stream"] = false
	if route.WorkerModel == "" {
		delete(input, "model")
	} else {
		input["model"] = route.WorkerModel
	}
	if _, present := input["max_completion_tokens"]; present {
		if n := int64Arg(input, "max_completion_tokens"); n <= 0 {
			return nil, userError("max_completion_tokens must be positive")
		} else if cap := int64Arg(input, "max_tokens"); cap > 0 {
			input["max_completion_tokens"] = min(n, cap)
			delete(input, "max_tokens")
		}
	}
	data, err := json.Marshal(input)
	if err != nil {
		return nil, userError("invalid Compute worker input")
	}
	r := computeRequest{
		usageID: adm.reservation.ID, installID: binding.InstallID, target: upstreamModel("compute", route.Model),
		key: "llm-" + randomSuffix(32), input: data, created: time.Now().Unix(),
	}
	// Compute measures the encoded invokeRequest, including its normalized defaults.
	envelope, _ := json.Marshal(map[string]any{
		"target": r.target, "input": r.input, "timeout_s": computeTimeout,
		"priority": 50, "owner_ref": "", "resource_class": "default",
	})
	if len(envelope) > 256<<10 {
		return nil, userError("Compute request exceeds 256 KiB")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	attempts, err := json.Marshal(adm.attemptDetails)
	if err != nil {
		return nil, err
	}
	adm.app.computeActive.Store(r.usageID, true)
	_, err = app.AppDB().Exec(`INSERT INTO compute_requests(usage_id,install_id,target,submit_key,input_json,created_at,next_check,prior_attempts) VALUES(?,?,?,?,X'',?,?,?)`,
		r.usageID, r.installID, r.target, r.key, r.created, time.Now().Add(computeLease).Unix(), attempts)
	if err != nil {
		return nil, err
	}
	delay := 200 * time.Millisecond
	renewed, reached := time.Now(), time.Now()
	for {
		// Nobody is waiting any more: never submit, and never bill.
		if ctx.Err() != nil {
			r.cancelJob(app)
			return nil, fmt.Errorf("%w: %w", errComputeExecuted, ctx.Err())
		}
		result, done, err := r.step(ctx, app)
		adm.app.checkComputePrivacy(app, &r)
		if done {
			if ctx.Err() != nil {
				return nil, fmt.Errorf("%w: %w", errComputeExecuted, ctx.Err())
			}
			if errors.Is(err, errComputeRefused) {
				// Another route may be a Compute target too.
				if _, dbErr := app.AppDB().Exec(`DELETE FROM compute_requests WHERE usage_id=?`, r.usageID); dbErr != nil {
					return nil, computeFailure(codeUnavailable, "Compute did not accept the request")
				}
			}
			return result, err
		}
		if err == nil {
			reached = time.Now()
		} else if time.Since(reached) > computeRetryWindow {
			r.cancelJob(app)
			return nil, computeFailure(codeUnknown, "Compute outcome could not be confirmed")
		}
		if time.Since(renewed) > computeLease/4 {
			if _, err := app.AppDB().Exec(`UPDATE compute_requests SET next_check=? WHERE usage_id=?`, time.Now().Add(computeLease).Unix(), r.usageID); err == nil {
				renewed = time.Now()
			}
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
		delay = min(2*time.Second, 2*delay)
	}
}

// cancelJob asks Compute once to stop a job nobody is waiting for. Compute
// refuses when the job has finished or its worker cannot be interrupted.
func (r *computeRequest) cancelJob(app *sdk.AppCtx) {
	if r.jobID == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(sdk.WithAppInstallation(context.Background(), r.installID), 8*time.Second)
	defer cancel()
	var ack map[string]any
	if err := sdk.CallAppResultContext(ctx, app.PlatformAPI(), "compute", "compute_cancel", map[string]any{"id": r.jobID}, &ack); err != nil {
		app.Logger().Info("Compute job was not cancelled", "usage_id", r.usageID, "error", storedError(err).Code)
	}
}

// step makes one call to Compute. A transport failure can mean the call
// succeeded, so every submission reuses one key until Compute returns a job
// ID; after that the job is only read.
func (r *computeRequest) step(ctx context.Context, app *sdk.AppCtx) (*chatResult, bool, error) {
	// A customer who leaves mid-call must not hide the job ID needed to cancel.
	callCtx, cancel := context.WithTimeout(sdk.WithAppInstallation(context.WithoutCancel(ctx), r.installID), 8*time.Second)
	defer cancel()
	var reply struct {
		Job      *computeJob `json:"job"`
		Accepted *bool       `json:"accepted"`
	}
	tool := "compute_get"
	args := map[string]any{"id": r.jobID}
	if r.jobID == 0 {
		tool = "compute_submit"
		args = map[string]any{"kind": "invoke", "target": r.target, "input": r.input, "idempotency_key": r.key, "wait_ms": 1000, "timeout_s": computeTimeout, "private": true}
	}
	err := sdk.CallAppResultContext(callCtx, app.PlatformAPI(), "compute", tool, args, &reply)
	if err != nil {
		r.uncertain = r.uncertain || r.jobID == 0
		return nil, false, err
	}
	if r.jobID == 0 && reply.Accepted != nil && !*reply.Accepted {
		if r.uncertain {
			return nil, false, errComputeRefused
		}
		return nil, true, fmt.Errorf("%w: %w", errComputeRefused, providerError(http.StatusServiceUnavailable, "Compute has no room for this request"))
	}
	if reply.Job == nil || reply.Job.ID <= 0 || (r.jobID != 0 && reply.Job.ID != r.jobID) {
		r.uncertain = r.uncertain || r.jobID == 0
		return nil, false, errors.New("Compute did not return the expected job")
	}
	job := reply.Job
	if r.jobID == 0 {
		// The ID is saved only so a restarted gateway can cancel the job.
		if _, err := app.AppDB().Exec(`UPDATE compute_requests SET job_id=? WHERE usage_id=?`, job.ID, r.usageID); err != nil {
			app.Logger().Warn("Could not save the Compute job ID", "usage_id", r.usageID, "error", err)
		}
		r.jobID = job.ID
		r.notPrivate = !job.Private
		r.input = nil
	}
	switch job.Status {
	case "queued", "running", "cancelling":
		return nil, false, nil
	case "ok":
		if job.ResultAvailable != nil && !*job.ResultAvailable {
			return nil, true, computeFailure(codeUnknown, "Compute finished, but the reply is no longer available")
		}
		if len(job.Result) > 256<<10 || validateChatCompletion(job.Result) != nil {
			return nil, true, computeFailure(codeInvalidResponse, "Compute worker returned an invalid chat completion")
		}
		meter := parseProviderMetering(job.Result)
		result := &chatResult{
			Status: http.StatusOK, Body: job.Result, RequestID: fmt.Sprintf("compute-%d-%d", r.installID, r.jobID),
			RequestTokens: meter.InputTokens, ResponseTokens: meter.OutputTokens, UsageDetails: providerCostDetails(meter),
			ProviderCostMicrounits: meter.CostMicrounits, ProviderCostCurrency: meter.CostCurrency, ProviderCostReported: meter.CostReported,
		}
		if meter.InputTokens == 0 {
			result.UsageEstimated = true
		}
		if meter.OutputTokens == 0 {
			var payload struct {
				Choices []struct {
					Message json.RawMessage `json:"message"`
				} `json:"choices"`
				Usage struct {
					Completion *int64 `json:"completion_tokens"`
				} `json:"usage"`
			}
			_ = json.Unmarshal(job.Result, &payload)
			if payload.Usage.Completion == nil {
				for _, choice := range payload.Choices {
					result.ResponseTokens += int64((len(choice.Message) + 3) / 4)
				}
				result.UsageEstimated = true
			}
		}
		return result, true, nil
	case "failed", "cancelled", "outcome_unknown", "submission_unknown":
		code := codeProviderError
		switch job.Status {
		case "cancelled":
			code = codeCancelled
		case "outcome_unknown", "submission_unknown":
			code = codeUnknown
		}
		return nil, true, computeFailure(code, "Compute job "+job.Status)
	default:
		return nil, false, errors.New("unrecognized Compute job status")
	}
}

const computeTooOldMsg = "Compute 0.8.0 or later is required; upgrade Compute, then restart LLM Gateway"

// checkComputePrivacy stops sending prompts to a Compute installation that
// ignored the private flag. Only the reply to a submission shows this, so the
// first prompt has already been saved there. A restart clears the stop.
func (a *App) checkComputePrivacy(app *sdk.AppCtx, r *computeRequest) {
	if !r.notPrivate {
		return
	}
	if _, known := a.computeNotPrivate.LoadOrStore(r.installID, true); !known {
		app.Logger().Error("Compute saves prompts and replies; no more requests will be sent to it. "+computeTooOldMsg, "compute_install_id", r.installID)
	}
}

func computeFailure(code, msg string) error {
	return fmt.Errorf("%w: %w", errComputeExecuted, typedErr{status: http.StatusBadGateway, typ: "provider_error", msg: msg, recordAs: code})
}

// recoverCompute closes requests that a restart interrupted. Their customers
// are gone, so each one fails unbilled.
func (a *App) recoverCompute(ctx context.Context, app *sdk.AppCtx) error {
	db := app.AppDB()
	rows, err := db.Query(`SELECT usage_id FROM compute_requests WHERE next_check<=? ORDER BY next_check,usage_id LIMIT 32`, time.Now().Unix())
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, live := a.computeActive.Load(id); live {
			continue
		}
		if err := a.closeInterruptedCompute(app, id); err != nil {
			app.Logger().Warn("Could not close an interrupted Compute request", "usage_id", id, "error", storedError(err).Code)
		}
	}
	return nil
}

func (a *App) closeInterruptedCompute(app *sdk.AppCtx, id int64) error {
	db := app.AppDB()
	r := computeRequest{usageID: id}
	var prior []byte
	now := time.Now()
	err := db.QueryRow(`UPDATE compute_requests SET next_check=? WHERE usage_id=? AND next_check<=?
		RETURNING install_id,job_id,created_at,target,prior_attempts`, now.Add(computeLease).Unix(), id, now.Unix()).Scan(&r.installID, &r.jobID, &r.created, &r.target, &prior)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	ev, err := scanUsageEvent(db.QueryRow(`SELECT `+usageEventColumns+` FROM usage_events WHERE id=?`, id))
	if err != nil {
		return err
	}
	scoped := app.WithProject(ev.ProjectID)
	r.cancelJob(scoped)
	route := providerAttempt{Provider: "compute", Model: "compute/" + r.target}
	adm := gatewayAdmission{
		app: a, appCtx: scoped, reservation: ev, start: time.Unix(r.created, 0),
		ident: &TokenIdentity{ID: ev.TokenID, ProjectID: ev.ProjectID, SubjectID: ev.SubjectID, SubjectType: ev.SubjectType},
		req:   gatewayRequest{Model: ev.RequestedModel, Endpoint: ev.Endpoint, RequestID: ev.RequestID, EstimatedInput: ev.RequestTokens},
	}
	if err := json.Unmarshal(prior, &adm.attemptDetails); err != nil {
		adm.attemptDetails = nil
	}
	failure := computeFailure(codeUnknown, "The gateway restarted before this request finished")
	adm.attemptDetails = append(adm.attemptDetails, storedError(failure).addTo(map[string]any{"provider": "compute", "model": route.Model, "status": "failed"}))
	adm.failedAttempts = len(adm.attemptDetails)
	if _, err := adm.complete(route, nil, failure); !errors.Is(err, errComputeExecuted) {
		return err
	}
	return nil
}

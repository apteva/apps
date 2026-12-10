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
	errComputePending  = errors.New("Compute invocation is pending reconciliation")
	errComputeExecuted = errors.New("Compute invocation ended")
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
	cancel                             bool
	notPrivate                         bool // Compute ignored the private flag
}

// computeInput holds a prompt in memory until Compute has accepted it.
type computeInput struct {
	data    json.RawMessage
	created int64
}

const computeSubmitWindow = 2 * time.Minute

type computeJob struct {
	ID        int64           `json:"id"`
	Status    string          `json:"status"`
	Result    json.RawMessage `json:"result"`
	CanCancel bool            `json:"can_cancel"`
	Private   bool            `json:"private"`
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
	adm.app.computeInputs.Store(r.usageID, computeInput{data: r.input, created: r.created})
	_, err = app.AppDB().Exec(`INSERT INTO compute_requests(usage_id,install_id,target,submit_key,input_json,created_at,next_check,prior_attempts) VALUES(?,?,?,?,X'',?,?,?)`, r.usageID, r.installID, r.target, r.key, r.created, r.created+15, attempts)
	if err != nil {
		adm.app.computeInputs.Delete(r.usageID)
		return nil, err
	}
	adm.app.computeRates.Store(r.usageID, adm.rate)
	delay := 200 * time.Millisecond
	for {
		result, done, err := r.step(ctx, app)
		if done || r.jobID != 0 {
			adm.app.computeInputs.Delete(r.usageID)
		}
		adm.app.checkComputePrivacy(app, &r)
		if done {
			return result, err
		}
		if err == nil && ctx.Err() == nil {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
			case <-timer.C:
			}
		}
		if ctx.Err() != nil {
			_, cancelErr := app.AppDB().Exec(`UPDATE compute_requests SET cancel_requested=1,next_check=0 WHERE usage_id=?`, r.usageID)
			if cancelErr != nil {
				app.Logger().Warn("Could not record cancellation intent", "usage_id", r.usageID, "error", cancelErr)
			}
			return nil, fmt.Errorf("%w: %w", errComputePending, ctx.Err())
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errComputePending, providerError(503, "Compute result is pending"))
		}
		delay = min(2*time.Second, 2*delay)
	}
}

// One durable transition. A transport failure can mean the remote call succeeded.
// Reuse the same submit key until Compute returns an ID; subsequently only read that ID.
func (r *computeRequest) step(ctx context.Context, app *sdk.AppCtx) (*chatResult, bool, error) {
	age := time.Since(time.Unix(r.created, 0))
	if (r.jobID == 0 && age > computeSubmitWindow) || age > 26*time.Hour {
		return nil, true, computeFailure(codeUnknown, "Compute outcome could not be confirmed before the reconciliation deadline")
	}
	if r.jobID == 0 && len(r.input) == 0 {
		// A restart lost the prompt, which is never saved. Compute may already
		// hold the job, so wait out the deadline and report it unconfirmed.
		return nil, false, nil
	}
	callCtx, cancel := context.WithTimeout(sdk.WithAppInstallation(ctx, r.installID), 8*time.Second)
	defer cancel()
	var reply struct {
		Job *computeJob `json:"job"`
	}
	tool := "compute_get"
	args := map[string]any{"id": r.jobID}
	if r.jobID == 0 {
		tool = "compute_submit"
		args = map[string]any{"kind": "invoke", "target": r.target, "input": r.input, "idempotency_key": r.key, "wait_ms": 1000, "timeout_s": computeTimeout, "private": true}
	}
	err := sdk.CallAppResultContext(callCtx, app.PlatformAPI(), "compute", tool, args, &reply)
	if err != nil {
		return nil, false, err
	}
	if reply.Job == nil || reply.Job.ID <= 0 || (r.jobID != 0 && reply.Job.ID != r.jobID) {
		return nil, false, errors.New("Compute did not return the expected job")
	}
	job := reply.Job
	if r.jobID == 0 {
		if _, err := app.AppDB().Exec(`UPDATE compute_requests SET job_id=? WHERE usage_id=?`, job.ID, r.usageID); err != nil {
			return nil, false, err
		}
		r.jobID = job.ID
		r.notPrivate = !job.Private
		r.input = nil
	}
	switch job.Status {
	case "queued", "running", "cancelling":
		if r.cancel && job.CanCancel && job.Status != "cancelling" {
			var ack map[string]any
			if err := sdk.CallAppResultContext(callCtx, app.PlatformAPI(), "compute", "compute_cancel", map[string]any{"id": r.jobID}, &ack); err != nil {
				return nil, false, err
			}
		}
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

func (a *App) recoverCompute(ctx context.Context, app *sdk.AppCtx) error {
	a.computeInputs.Range(func(id, saved any) bool {
		if time.Since(time.Unix(saved.(computeInput).created, 0)) > computeSubmitWindow {
			a.computeInputs.Delete(id)
		}
		return true
	})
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
		if _, busy := a.computeActive.LoadOrStore(id, true); busy {
			if _, err := db.Exec(`UPDATE compute_requests SET next_check=? WHERE usage_id=? AND next_check<=?`, time.Now().Add(15*time.Second).Unix(), id, time.Now().Unix()); err != nil {
				return err
			}
			continue
		}
		err := a.reconcileCompute(ctx, app, id)
		a.computeActive.Delete(id)
		if err != nil {
			app.Logger().Warn("Compute reconciliation deferred", "usage_id", id, "error", storedError(err).Code)
		}
	}
	return nil
}

func (a *App) reconcileCompute(ctx context.Context, app *sdk.AppCtx, id int64) error {
	db := app.AppDB()
	r := computeRequest{usageID: id}
	var prior []byte
	err := db.QueryRow(`UPDATE compute_requests SET next_check=? WHERE usage_id=? AND next_check<=?
        RETURNING install_id,job_id,created_at,target,submit_key,cancel_requested,prior_attempts`, time.Now().Add(15*time.Second).Unix(), id, time.Now().Unix()).Scan(&r.installID, &r.jobID, &r.created, &r.target, &r.key, &r.cancel, &prior)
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
	if saved, ok := a.computeInputs.Load(id); ok && r.jobID == 0 {
		r.input = saved.(computeInput).data
	}
	scoped := app.WithProject(ev.ProjectID)
	result, done, stepErr := r.step(ctx, scoped)
	if done || r.jobID != 0 {
		a.computeInputs.Delete(id)
	}
	a.checkComputePrivacy(scoped, &r)
	if !done {
		return stepErr
	}
	route := providerAttempt{Provider: "compute", Model: "compute/" + r.target}
	adm := gatewayAdmission{
		app: a, appCtx: scoped, reservation: ev, start: time.Unix(r.created, 0),
		ident: &TokenIdentity{ID: ev.TokenID, ProjectID: ev.ProjectID, SubjectID: ev.SubjectID, SubjectType: ev.SubjectType},
		req:   gatewayRequest{Model: ev.RequestedModel, Endpoint: ev.Endpoint, RequestID: ev.RequestID, EstimatedInput: ev.RequestTokens},
	}
	if err := json.Unmarshal(prior, &adm.attemptDetails); err != nil {
		return err
	}
	if charge, ok := a.computeRates.Load(id); ok {
		adm.rate, _ = charge.(*rateCharge)
	}
	adm.failedAttempts = len(adm.attemptDetails)
	detail := map[string]any{"provider": "compute", "model": route.Model, "status": "completed"}
	if stepErr != nil {
		detail["status"] = "failed"
		storedError(stepErr).addTo(detail)
		adm.failedAttempts++
	}
	adm.attemptDetails = append(adm.attemptDetails, detail)
	_, err = adm.complete(route, result, stepErr)
	if stepErr != nil && errors.Is(err, stepErr) {
		return nil
	}
	return err
}

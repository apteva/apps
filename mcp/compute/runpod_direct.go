package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	runpodDirectOperation       = "chat_completion"
	runpodDirectMaxSeconds      = 450
	validatedHostnameCapability = "x-apteva-validated-hostname-template"
)

func verifyRunPodDirectOperation(app *sdk.AppCtx) error {
	catalog := app.RuntimeAPI()
	if catalog == nil {
		return errors.New("RunPod direct mode requires access to the Apteva integration catalog")
	}
	tools, err := catalog.ListRuntimeCatalogIntegrationTools(runpodExecutor)
	if err != nil {
		return errors.New("Compute could not read the RunPod integration catalog")
	}
	for _, tool := range tools {
		if tool.Name == runpodDirectOperation {
			if supported, _ := tool.InputSchema[validatedHostnameCapability].(bool); supported {
				return nil
			}
			return errors.New("RunPod chat_completion requires an Apteva Server and catalog with validated hostname templates")
		}
	}
	return errors.New("RunPod direct mode requires the chat_completion operation in the active integration catalog")
}

func validateRunPodDirectInput(input map[string]any) error {
	for _, key := range []string{"endpointId", "endpoint_id", "_project_id", "_apteva"} {
		if _, present := input[key]; present {
			return fmt.Errorf("%s is set by Compute for RunPod direct mode", key)
		}
	}
	if value, present := input["stream"]; present {
		if stream, ok := value.(bool); !ok || stream {
			return errors.New("RunPod direct mode requires a non-streaming chat request")
		}
	}
	// MCP supplies JSON arrays as []any.
	messages, ok := input["messages"].([]any)
	if !ok || len(messages) == 0 {
		return errors.New("RunPod direct mode requires a non-empty messages array")
	}
	return nil
}

func (a *App) advanceRunPodDirect(app *sdk.AppCtx, job invocation) error {
	if job.phase == phaseWorkerSent {
		return finishInvocation(app, job, statusOutcomeUnknown, "Compute restarted after the RunPod chat request may have been sent.", nil)
	}
	if job.status == statusCancelling {
		return finishInvocation(app, job, statusCancelled, "", nil)
	}
	if time.Now().UnixMilli() >= job.queueDeadline {
		return finishInvocation(app, job, statusFailed, "Job expired before Compute could contact RunPod.", nil)
	}
	if job.phase != phasePreparing || a.lifecycle.Err() != nil {
		return nil
	}

	var input map[string]any
	if err := json.Unmarshal([]byte(job.input), &input); err != nil {
		return finishInvocation(app, job, statusFailed, "Compute could not read the stored RunPod chat input.", nil)
	}
	if err := validateRunPodDirectInput(input); err != nil {
		return finishInvocation(app, job, statusFailed, err.Error(), nil)
	}
	if err := verifyRunPodBinding(app, job.project, job.connectionID); err != nil {
		return finishInvocation(app, job, statusFailed, err.Error(), nil)
	}
	if err := verifyRunPodDirectOperation(app); err != nil {
		return finishInvocation(app, job, statusFailed, err.Error(), nil)
	}
	if a.lifecycle.Err() != nil {
		return nil
	}
	if time.Now().UnixMilli() >= job.queueDeadline {
		return finishInvocation(app, job, statusFailed, "Job expired before Compute could contact RunPod.", nil)
	}
	input["endpointId"] = job.endpoint
	input["_project_id"] = job.project
	input["stream"] = false

	deadline := time.Now().Add(time.Duration(job.timeout) * time.Second)
	armed, err := armDirectInvocation(app.AppDB(), job.id, deadline.UnixMilli())
	if err != nil || !armed {
		return err
	}
	if err := emitInvocationStarted(app, job); err != nil {
		app.Logger().Warn("Could not publish RunPod direct start", "job", job.id, "error", err)
	}

	ctx, cancel := context.WithDeadline(a.lifecycle, deadline)
	defer cancel()
	result, err := sdk.ExecuteIntegrationToolContext(ctx, app.PlatformAPI(), job.connectionID, runpodDirectOperation, input)
	if err != nil || result == nil {
		return finishInvocation(app, job, statusOutcomeUnknown, "Compute did not receive a result for the RunPod chat request.", nil)
	}
	if !result.Success || result.Status < 200 || result.Status >= 300 || result.Status == 202 {
		switch result.Status {
		case 400, 401, 403, 404, 405, 413, 422, 429:
			return finishInvocation(app, job, statusFailed, fmt.Sprintf("RunPod rejected the chat request (HTTP %d).", result.Status), nil)
		}
		return finishInvocation(app, job, statusOutcomeUnknown, "Compute could not confirm the RunPod chat outcome.", nil)
	}
	if len(result.Data) > 256<<10 {
		return finishInvocation(app, job, statusFailed, "RunPod result exceeded 256 KiB.", nil)
	}
	var completion map[string]json.RawMessage
	if err := json.Unmarshal(result.Data, &completion); err != nil || completion == nil {
		return finishInvocation(app, job, statusFailed, "RunPod did not return a JSON chat response.", nil)
	}
	return finishInvocation(app, job, statusOK, "", result.Data)
}

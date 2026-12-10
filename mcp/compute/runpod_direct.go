package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	runpodDirectOperation       = "chat_completion"
	runpodDirectMaxSeconds      = 450
	validatedHostnameCapability = "x-apteva-validated-hostname-template"
)

var providerTraceID = regexp.MustCompile(`^[A-Za-z0-9._:/-]{1,160}$`)

func verifyRunPodDirectOperation(app *sdk.AppCtx, operation string) error {
	name := cmp.Or(operation, runpodDirectOperation)
	catalog := app.RuntimeAPI()
	if catalog == nil {
		return errors.New("RunPod direct mode requires access to the Apteva integration catalog")
	}
	tools, err := catalog.ListRuntimeCatalogIntegrationTools(runpodExecutor)
	if err != nil {
		return errors.New("Compute could not read the RunPod integration catalog")
	}
	for _, tool := range tools {
		if tool.Name != name {
			continue
		}
		if supported, _ := tool.InputSchema[validatedHostnameCapability].(bool); !supported {
			return fmt.Errorf("RunPod %s requires an Apteva Server and catalog with validated hostname templates", name)
		}
		if operation != "" {
			properties, _ := tool.InputSchema["properties"].(map[string]any)
			if properties["endpointId"] == nil {
				return fmt.Errorf("RunPod %s must declare the endpointId routing parameter", name)
			}
		}
		return nil
	}
	return fmt.Errorf("RunPod direct mode requires the %s operation in the active integration catalog", name)
}

func validateRunPodDirectInput(input map[string]any, operation string) error {
	for _, key := range []string{"endpointId", "endpoint_id", "_project_id", "_apteva"} {
		if _, present := input[key]; present {
			return fmt.Errorf("%s is set by Compute for RunPod direct mode", key)
		}
	}
	if operation != "" {
		for key := range input {
			switch strings.ToLower(strings.ReplaceAll(key, "_", "")) {
			case "endpointid", "connectionid", "projectid", "operation", "executor", "baseurl", "hostname", "url", "path", "continuationurl",
				"authorization", "apikey", "credential", "credentials", "credentialref", "bearertoken", "accesstoken", "token", "headers":
				return fmt.Errorf("%s is set by Compute or its integration connection", key)
			}
		}
	}
	if cmp.Or(operation, runpodDirectOperation) != runpodDirectOperation {
		return nil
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
		return finishInvocation(app, job, statusOutcomeUnknown, "Compute restarted after the RunPod direct request may have been sent.", nil)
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

	if job.missingInput() {
		return finishInvocation(app, job, statusFailed, "The private input is no longer in memory.", nil)
	}
	operation := cmp.Or(job.operation, runpodDirectOperation)
	var input map[string]any
	if err := json.Unmarshal([]byte(job.input), &input); err != nil || input == nil {
		return finishInvocation(app, job, statusFailed, "Compute could not read the stored RunPod direct input.", nil)
	}
	if err := validateRunPodDirectInput(input, job.operation); err != nil {
		return finishInvocation(app, job, statusFailed, err.Error(), nil)
	}
	if err := verifyRunPodBinding(app, job.project, job.connectionID); err != nil {
		return finishInvocation(app, job, statusFailed, err.Error(), nil)
	}
	if err := verifyRunPodDirectOperation(app, job.operation); err != nil {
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
	if operation == runpodDirectOperation {
		input["stream"] = false
	}

	started := time.Now()
	deadline := started.Add(time.Duration(job.timeout) * time.Second)
	expiry := deadline
	if job.operation != "" {
		// The provider can keep processing after Compute's caller deadline.
		// Leave room for cold start and processing before retiring this revision.
		expiry = started.Add(runpodDirectMaxSeconds * time.Second)
	}
	armed, err := armDirectInvocation(app.AppDB(), job.id, expiry.UnixMilli())
	if err != nil || !armed {
		return err
	}
	if err := emitInvocationStarted(app, job); err != nil {
		app.Logger().Warn("Could not publish RunPod direct start", "job", job.id, "error", err)
	}

	ctx, cancel := context.WithDeadline(a.lifecycle, deadline)
	defer cancel()
	result, err := sdk.ExecuteIntegrationToolContext(ctx, app.PlatformAPI(), job.connectionID, operation, input)
	if err != nil || result == nil {
		return finishInvocation(app, job, statusOutcomeUnknown, "Compute did not receive a result for the RunPod direct request.", nil)
	}
	job.providerHTTPStatus = result.Status
	for _, header := range []string{"X-Request-Id", "Request-Id", "X-Runpod-Request-Id", "Cf-Ray"} {
		for name, value := range result.Headers {
			if strings.EqualFold(name, header) && providerTraceID.MatchString(value) {
				job.providerRequestID = value
				break
			}
		}
		if job.providerRequestID != "" {
			break
		}
	}
	if !result.Success || result.Status < 200 || result.Status >= 300 || result.Status == 202 {
		switch result.Status {
		case 400, 401, 403, 404, 405, 413, 422, 429:
			return finishInvocation(app, job, statusFailed, fmt.Sprintf("RunPod rejected the direct request (HTTP %d).", result.Status), nil)
		}
		return finishInvocation(app, job, statusOutcomeUnknown, "Compute could not confirm the RunPod direct outcome.", nil)
	}
	if len(result.Data) > 256<<10 {
		return finishInvocation(app, job, statusFailed, "RunPod result exceeded 256 KiB.", nil)
	}
	if !json.Valid(result.Data) {
		return finishInvocation(app, job, statusFailed, "RunPod did not return a JSON response.", nil)
	}
	if operation == runpodDirectOperation && strings.TrimSpace(string(result.Data))[0] != '{' {
		return finishInvocation(app, job, statusFailed, "RunPod did not return a JSON chat response object.", nil)
	}
	return finishInvocation(app, job, statusOK, "", result.Data)
}

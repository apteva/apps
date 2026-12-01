package main

// Fulfillment actions that run a Function (execution_kind "function").
//
// tool_name names the Function. Its event is the action's expanded args,
// including idempotency_key, so the Function can make the operation safe to
// repeat. A Function that fails (throws, times out) fails the action, and
// its JSON result becomes the action output that store mappings read.
// functions_invoke reports a failed handler as a successful tool call with
// status "error" and returns the result as a JSON string, so a plain app
// action could neither notice the failure nor store anything from it.

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

func validExecutionKind(kind string) bool {
	return kind == "app" || kind == "integration_execute" || kind == "function"
}

func executeFunctionFulfillment(ctx *sdk.AppCtx, pid string, action PlanAction, args map[string]any) (map[string]any, error) {
	name := strings.TrimSpace(action.ToolName)
	if name == "" {
		return nil, errors.New("function action requires tool_name (the Function's name)")
	}
	event := copyMap(args)
	delete(event, "_project_id")
	var res struct {
		Status       string `json:"status"`
		Response     any    `json:"response"`
		ErrorCode    string `json:"error_code"`
		InvocationID int64  `json:"invocation_id"`
	}
	if err := ctx.PlatformAPI().CallAppResult("functions", "functions_invoke", map[string]any{"_project_id": pid, "name": name, "event": event}, &res); err != nil {
		return nil, fmt.Errorf("invoke function %s: %w", name, err)
	}
	out := functionResponseMap(res.Response)
	if res.Status != "ok" {
		// stderr can hold anything the Function printed; the invocation id
		// points operators at the Function's own logs instead.
		return out, fmt.Errorf("function %s failed (invocation %d, status %q%s)", name, res.InvocationID, res.Status, errorCodeSuffix(res.ErrorCode))
	}
	return out, nil
}

// functionResponseMap turns a Function's result into an action output: a
// JSON object as is, anything else under "response".
func functionResponseMap(raw any) map[string]any {
	if s, ok := raw.(string); ok {
		var decoded any
		if err := json.Unmarshal([]byte(s), &decoded); err == nil {
			raw = decoded
		}
	}
	if m, ok := raw.(map[string]any); ok {
		return m
	}
	if raw == nil || raw == "" {
		return map[string]any{}
	}
	return map[string]any{"response": raw}
}

func errorCodeSuffix(code string) string {
	if code == "" {
		return ""
	}
	return ", " + code
}

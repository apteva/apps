package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// stepResult captures everything the runner records about one step
// invocation. Output is JSON-serialisable; the runner stuffs it
// into TemplateContext.Steps for downstream lookups.
type stepResult struct {
	Status  string // ok | error | timeout | skipped
	noRetry bool   // a successful upstream request must not be repeated on a local read failure
	Output  any
	Error   string
}

// stepHTTPClient is the dispatch client for kind=http steps. Same
// pattern as jobs — package-level so tests can substitute via
// setStepHTTPClient.
var stepHTTPClient = &http.Client{Timeout: 30 * time.Second}

func setStepHTTPClient(c *http.Client) { stepHTTPClient = c }

// runStep dispatches one step by kind. The renderedInput value has
// already been templated; per-kind executors only worry about
// shape, not substitution.
func runStep(ctx context.Context, app *sdk.AppCtx, step *StepDef, renderedInput any) stepResult {
	if err := ctx.Err(); err != nil {
		return stepResult{Status: "cancelled", Error: err.Error()}
	}
	switch step.Kind {
	case "http":
		if app == nil {
			return runHTTPStep(ctx, step, renderedInput)
		}
		return runHTTPStepForProject(ctx, step, renderedInput, app.CurrentProject())
	case "function":
		return runFunctionStep(ctx, app, step, renderedInput)
	case "app":
		return runAppStep(ctx, app, step, renderedInput)
	case "integration":
		return runIntegrationStep(ctx, app, step, renderedInput)
	case "emit":
		return runEmitStep(app, step, renderedInput)
	case "branch":
		// branch outcomes are decided by the runner via condition.go;
		// runStep should never be called for them.
		return stepResult{Status: "error", Error: "branch step shouldn't reach runStep"}
	default:
		return stepResult{Status: "error", Error: fmt.Sprintf("unknown step kind %q", step.Kind)}
	}
}

// ─── http ──────────────────────────────────────────────────────────

func runHTTPStep(ctx context.Context, step *StepDef, input any) stepResult {
	return runHTTPStepForProject(ctx, step, input, "")
}

func runHTTPStepForProject(ctx context.Context, step *StepDef, input any, pid string) stepResult {
	appRelative := step.URL == ""
	url, err := resolveHTTPURL(step)
	if err != nil {
		return stepResult{Status: "error", Error: err.Error()}
	}
	method := strings.ToUpper(step.Method)
	if method == "" {
		if input == nil {
			method = "GET"
		} else {
			method = "POST"
		}
	}

	var body io.Reader
	if input != nil {
		bs, err := json.Marshal(input)
		if err != nil {
			return stepResult{Status: "error", Error: "encode input: " + err.Error()}
		}
		body = bytes.NewReader(bs)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return stepResult{Status: "error", Error: err.Error()}
	}
	if appRelative && pid != "" {
		q := req.URL.Query()
		q.Set("project_id", pid)
		req.URL.RawQuery = q.Encode()
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// Forward the install token only to app-relative gateway targets.
	// Sending it to an explicit external URL leaks the sidecar bearer.
	if t := os.Getenv("APTEVA_APP_TOKEN"); appRelative && t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}

	resp, err := stepHTTPClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return stepResult{Status: "timeout", Error: err.Error()}
		}
		return stepResult{Status: "error", Error: err.Error()}
	}
	defer resp.Body.Close()
	const maxResponse = 256 * 1024
	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(respBytes) > maxResponse {
		msg := "HTTP response exceeds 256 KiB"
		if err != nil {
			msg = "read HTTP response: " + err.Error()
		}
		return stepResult{Status: "error", Error: msg, noRetry: resp.StatusCode/100 == 2}
	}

	out := map[string]any{
		"status_code": resp.StatusCode,
	}
	// Decode JSON if Content-Type says so OR the body looks JSON-y.
	// Falls back to raw text — keeping the per-step output shape
	// always a JSON object regardless of upstream API.
	var parsed any
	if json.Unmarshal(respBytes, &parsed) == nil {
		out["body"] = parsed
	} else {
		out["body"] = string(respBytes)
	}

	if resp.StatusCode/100 != 2 {
		return stepResult{Status: "error", Output: out, Error: fmt.Sprintf("non-2xx: %d", resp.StatusCode)}
	}
	return stepResult{Status: "ok", Output: out}
}

func resolveHTTPURL(step *StepDef) (string, error) {
	if step.URL != "" {
		return step.URL, nil
	}
	if step.App == "" || step.Path == "" {
		return "", errors.New("http step needs url or {app, path}")
	}
	path := step.Path
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	gateway := os.Getenv("APTEVA_GATEWAY_URL")
	if gateway == "" {
		return "", errors.New("APTEVA_GATEWAY_URL not set; cannot resolve app-relative target")
	}
	return strings.TrimRight(gateway, "/") + "/api/apps/" + step.App + path, nil
}

// ─── function ──────────────────────────────────────────────────────

// runFunctionStep calls functions_invoke on the functions sidecar
// via PlatformAPI.CallAppResult. Output shape matches what
// functions returns: {invocation_id, status, duration_ms,
// exit_code, response, stderr?, error?}.
func runFunctionStep(ctx context.Context, app *sdk.AppCtx, step *StepDef, input any) stepResult {
	if app == nil || app.PlatformAPI() == nil {
		return stepResult{Status: "error", Error: "function step requires PlatformAPI"}
	}
	args := map[string]any{
		"name":  step.FunctionName,
		"event": input,
	}
	if step.FunctionStage != "" {
		args["stage"] = step.FunctionStage
	}
	var out map[string]any
	if err := sdk.CallAppResultContext(ctx, app.PlatformAPI(), "functions", "functions_invoke", args, &out); err != nil {
		return stepResult{Status: "error", Error: err.Error()}
	}
	status, _ := out["status"].(string)
	if status == "" {
		status = "ok"
	}
	if status != "ok" {
		errMsg, _ := out["error"].(string)
		return stepResult{Status: "error", Output: out, Error: errMsg}
	}
	return stepResult{Status: "ok", Output: out}
}

// ─── app ───────────────────────────────────────────────────────────

// runAppStep is the general-purpose "call any sibling app's MCP
// tool" step. Uses CallAppResult so the inner JSON-RPC envelope is
// stripped and the tool's natural shape becomes the step output.
func runAppStep(ctx context.Context, app *sdk.AppCtx, step *StepDef, input any) stepResult {
	if app == nil || app.PlatformAPI() == nil {
		return stepResult{Status: "error", Error: "app step requires PlatformAPI"}
	}
	args := map[string]any{}
	if m, ok := input.(map[string]any); ok {
		args = m
	} else if input != nil {
		args["input"] = input
	}
	if _, exists := args["_project_id"]; exists {
		return stepResult{Status: "error", Error: "_project_id is managed by the workflow"}
	}
	var out any
	if err := sdk.CallAppResultContext(ctx, app.PlatformAPI(), step.App, step.Tool, args, &out); err != nil {
		return stepResult{Status: "error", Error: err.Error()}
	}
	return stepResult{Status: "ok", Output: out}
}

// ─── integration ───────────────────────────────────────────────────

// runIntegrationStep calls a tool on an integration connection
// (Pushover, Slack, Resend, …) via the platform's
// ExecuteIntegrationTool. The author supplies a raw connection_id;
// the platform's gate (workflows v0.4.0+ + apteva-server's
// resolveDynamicIntegration) admits the call when the workflows
// install is official + the connection's project_id matches.
//
// The integration tool's natural response shape becomes the step
// output — same ergonomics as runAppStep, just a different platform
// API underneath.
func runIntegrationStep(ctx context.Context, app *sdk.AppCtx, step *StepDef, input any) stepResult {
	if app == nil || app.PlatformAPI() == nil {
		return stepResult{Status: "error", Error: "integration step requires PlatformAPI"}
	}
	if step.ConnectionID <= 0 {
		return stepResult{Status: "error", Error: "integration step needs connection_id"}
	}
	if step.Tool == "" {
		return stepResult{Status: "error", Error: "integration step needs tool"}
	}
	args := map[string]any{}
	if m, ok := input.(map[string]any); ok {
		args = m
	} else if input != nil {
		args["input"] = input
	}
	res, err := sdk.ExecuteIntegrationToolContext(ctx, app.PlatformAPI(), step.ConnectionID, step.Tool, args)
	if err != nil {
		return stepResult{Status: "error", Error: err.Error()}
	}
	// Decode the integration's response body so downstream steps can
	// reference {{ steps.<id>.<field> }} natively instead of carrying
	// a raw JSON string.
	var out any
	if res != nil && len(res.Data) > 0 {
		_ = json.Unmarshal(res.Data, &out)
	}
	if res != nil && !res.Success {
		return stepResult{
			Status: "error",
			Output: out,
			Error:  fmt.Sprintf("integration tool returned non-success (status=%d)", res.Status),
		}
	}
	return stepResult{Status: "ok", Output: out}
}

// ─── emit ──────────────────────────────────────────────────────────

// runEmitStep publishes an event onto the workflows sidecar's app-
// event lane. Topics are bare strings — server stamps the app
// prefix (workflows) when fanning out.
func runEmitStep(app *sdk.AppCtx, step *StepDef, input any) stepResult {
	if app == nil {
		return stepResult{Status: "error", Error: "emit step needs AppCtx"}
	}
	app.Emit(step.Topic, input)
	return stepResult{Status: "ok", Output: map[string]any{"topic": step.Topic, "data": input}}
}

// renderFunctionStage resolves a function step's stage template. An
// empty result means "no stage" (the function's active version); any
// other value must be a valid stage name.
func renderFunctionStage(tmpl string, tctx TemplateContext) (string, error) {
	v, err := Render(tmpl, tctx)
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(stringify(v))
	if s == "" {
		return "", nil
	}
	if !stageNameRE.MatchString(s) {
		return "", fmt.Errorf("stage %q is not a valid stage name", s)
	}
	return s, nil
}

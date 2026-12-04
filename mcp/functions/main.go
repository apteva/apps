// Functions v1.31.0 — Lambda-style serverless functions.
//
// A function is an immutable, built version (functions_deploy) served
// by a pool of warm worker processes (pool.go / worker.go). The
// runtime boots once, imports the handler module, then serves
// invocations over a socketpair — no per-request process spawn.
// Handlers export `default async (event, context) => result`;
// context.call reaches other Apteva apps through the sidecar.
//
// Triggers:
//   - HTTP   — POST /fn/<name> (auto-routed, gateway-reachable).
//   - URL    — /url/<name>/<token> (optional public Function URL).
//   - Cron   — pair with the Jobs app: jobs_schedule with
//     target={kind:http, app:"functions", path:"/fn/<name>"}.
//   - Manual — functions_invoke MCP tool.
//
// Linux production workers require Landlock, seccomp and cgroup v2.
package main

import (
	"embed"
	"errors"
	"fmt"
	"os"
	"strings"

	sdk "github.com/apteva/app-sdk"
	_ "modernc.org/sqlite"
)

// nodeHarness / goHarness are the worker harnesses, embedded so the
// running binary is self-contained. ensureBuilt stages the right one
// into a version's build dir: node.mjs runs as the node entrypoint;
// gomain.txt is written as harness.go and compiled into the worker.
//
//go:embed harness/node.mjs
var nodeHarness []byte

//go:embed harness/gomain.txt
var goHarness []byte

// examplesFS exposes the on-disk examples/ dir so the panel can list
// + load real working handlers via GET /examples. The compiler fails
// the build if a glob matches no files, so a missing example file
// surfaces as a build error rather than a runtime 404.
//
//go:embed examples/*.mjs examples/*.go.txt
var examplesFS embed.FS

// ─── Manifest (also lives in apteva.yaml; embedded so the running
// binary is self-describing). ─────────────────────────────────────

//go:embed apteva.yaml
var manifestYAML string

type App struct{}

func (a *App) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest([]byte(manifestYAML))
	if err != nil {
		panic("invalid embedded manifest: " + err.Error())
	}
	return *m
}

func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx.AppDB() == nil {
		return errors.New("functions requires a db block")
	}
	if err := migrateExecutionIdentity(ctx.StartupContext(), ctx.AppDB(), func(done, total int) {
		ctx.ReportStartupProgress("schema-upgrade", int64(done), int64(total))
		ctx.Logger().Info("schema upgrade progress", "completed", done, "total", total)
	}); err != nil {
		return fmt.Errorf("upgrade execution schema: %w", err)
	}
	if err := migrateTimingIndexes(ctx.StartupContext(), ctx.AppDB(), func(done, total int) {
		ctx.ReportStartupProgress("timing-indexes", int64(done), int64(total))
		ctx.Logger().Info("timing index progress", "completed", done, "total", total)
	}); err != nil {
		return fmt.Errorf("build timing indexes: %w", err)
	}
	globalCtx = ctx
	p, err := newPool(ctx)
	if err != nil {
		return fmt.Errorf("init worker pool: %w", err)
	}
	poolRef.Store(p)
	ctx.Logger().Info("functions mounted",
		"scope_project_id", os.Getenv("APTEVA_PROJECT_ID"))
	return nil
}

func (a *App) OnUnmount(*sdk.AppCtx) error {
	if p := poolRef.Swap(nil); p != nil {
		p.shutdown()
	}
	return nil
}
func (a *App) Channels() []sdk.ChannelFactory    { return nil }
func (a *App) EventHandlers() []sdk.EventHandler { return nil }
func (a *App) Workers() []sdk.Worker             { return nil }

func (a *App) HTTPRoutes() []sdk.Route {
	return []sdk.Route{
		{Pattern: "/runtime/drain", Handler: a.handleRuntimeDrain},
		{Pattern: "/runtime/status", Handler: a.handleRuntimeStatus},
		{Pattern: "/storage", Handler: a.handleHTTPStorage},
		{Pattern: "/capacity", Handler: a.handleHTTPCapacity},
		{Pattern: "/capacity/settings", Handler: a.handleHTTPCapacitySettings},
		{Pattern: "/performance", Handler: a.handleHTTPPerformance},
		{Pattern: "/invocations/slow", Handler: a.handleHTTPSlowInvocations},
		{Pattern: "/last-calls", Handler: a.handleHTTPLastCalls},
		// CRUD on functions.
		{Pattern: "/functions", Handler: a.handleHTTPFunctionsCollection},
		{Pattern: "/functions/", Handler: a.handleHTTPFunctionItem},
		// Stage promotion / rollback across functions (stages.go).
		{Pattern: "/stages/", Handler: a.handleHTTPStages},
		// Auto-routed invocation endpoint. /fn/<name> on the sidecar
		// becomes /api/apps/functions/fn/<name> through the gateway —
		// that's the URL the Jobs app uses for cron-fired schedules.
		{Pattern: "/fn/", Handler: a.handleHTTPInvokeByName},
		// Optional public Function URL endpoint. The route is NoAuth
		// because the per-function URL token is the external auth gate.
		{Pattern: "/url/", Handler: a.handleHTTPInvokeByFunctionURL, NoAuth: true},
		// Recent invocations across the project (dashboard).
		{Pattern: "/invocations/", Handler: a.handleHTTPInvocationDetail},
		{Pattern: "/capabilities", Handler: a.handleHTTPCapabilities},
		{Pattern: "/invocations", Handler: a.handleHTTPInvocationsCollection},
		// Built-in handler examples for the panel's "Load" picker.
		{Pattern: "/examples", Handler: a.handleHTTPExamples},
	}
}

func (a *App) MCPTools() []sdk.Tool {
	return append([]sdk.Tool{
		storageTool(),
		performanceTool(a, false),
		performanceTool(a, true),
		authenticatedInvocationTool(a),
		{Name: "functions_capacity", Description: "Live per-call and per-function memory, worker reservations, queues, limits, and rejection reasons. Project scoped details.", InputSchema: schemaObject(map[string]any{}, nil), Handler: func(ctx *sdk.AppCtx, args map[string]any) (any, error) {
			pid, err := resolveProjectFromArgs(args)
			if err != nil {
				return nil, err
			}
			p := currentPool()
			if p == nil {
				return nil, errors.New("runtime unavailable")
			}
			return p.capacitySnapshot(pid), nil
		}},
		{Name: "functions_prepare", Description: "Prepare the active runtime artifact without invoking the handler. Optional warm (default true) boots and validates a worker; module initialization and dependency build scripts may run. wait (default false) waits for preparation.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "integer"}, "name": map[string]any{"type": "string"}, "_project_id": map[string]any{"type": "string"}, "warm": map[string]any{"type": "boolean"}, "wait": map[string]any{"type": "boolean"}}}, HandlerCtx: a.toolPrepare},
		{
			Name:        "functions_create",
			Description: "Create a function and deploy v1. Args: name, runtime (node|go), source (inline handler — node: `export default async (event, context) => result`; go: `func Handle(event json.RawMessage, ctx *Context) (any, error)`) OR (repo_id+repo_path), package_json?, env?, timeout_ms?, max_memory_mb?, function_url?, store_responses?, capture? (full|metadata|none).",
			InputSchema: schemaObject(map[string]any{
				"limits":            map[string]any{"type": "object", "description": "Runtime policy: class (interactive/background), concurrency, max_idle_workers, warm_workers (proactive idle target, default 0), idle_timeout_ms, queue_timeout_ms, app_timeout_ms, integration_timeout_ms. Zero durations inherit defaults."},
				"invocation_policy": invocationPolicySchema(),
				"worker_isolation":  workerIsolationSchema(),
				"store_responses":   storeResponsesSchema(),
				"capture":           captureSchema(),
				"access":            map[string]any{"type": "object", "description": "Optional apps and integrations arrays of app.tool or app.* rules. Empty arrays deny calls."},
				"name":              map[string]any{"type": "string"},
				"runtime":           map[string]any{"type": "string", "enum": []any{"node", "go"}},
				"source_kind":       map[string]any{"type": "string", "enum": []any{"inline", "repo"}},
				"source":            map[string]any{"type": "string", "description": "Inline handler module body (when source_kind=inline)."},
				"repo_id":           map[string]any{"type": "integer", "description": "Code app repo id (when source_kind=repo)."},
				"repo_path":         map[string]any{"type": "string", "description": "Entry file path within the repo."},
				"package_json":      map[string]any{"type": "string", "description": "Optional package.json — dependencies installed once at deploy."},
				"env":               map[string]any{"type": "object", "description": "String map merged into the worker env."},
				"timeout_ms":        map[string]any{"type": "integer", "description": "Hard timeout per invocation. Default 30000, max 300000."},
				"max_memory_mb":     map[string]any{"type": "integer", "description": "Memory cap (MB). Default 256."},
				"function_url": map[string]any{
					"type":        "object",
					"description": "Optional public URL config: enabled, allowed_methods, cors, rotate_token/token, stage (run that stage's version and settings).",
				},
			}, []string{"name", "runtime"}),
			HandlerCtx: a.toolCreateContext,
		},
		{
			Name:        "functions_update",
			Description: "Update a function's metadata: env, timeout_ms, max_memory_mb, status, function_url, store_responses, capture. Source / runtime changes go through functions_deploy. Args: id (or name) + the fields to change.",
			InputSchema: schemaObject(map[string]any{
				"id":                map[string]any{"type": "integer"},
				"name":              map[string]any{"type": "string"},
				"env":               map[string]any{"type": "object"},
				"timeout_ms":        map[string]any{"type": "integer"},
				"max_memory_mb":     map[string]any{"type": "integer"},
				"status":            map[string]any{"type": "string", "enum": []any{"active", "disabled"}},
				"function_url":      map[string]any{"type": "object", "description": "Patch public URL config: enabled, allowed_methods, cors, rotate_token/token, stage (run that stage's version and settings; empty clears)."},
				"limits":            map[string]any{"type": "object", "description": "Runtime policy: class (interactive/background), concurrency, max_idle_workers, warm_workers (proactive idle target, default 0), idle_timeout_ms, queue_timeout_ms, app_timeout_ms, integration_timeout_ms. Zero durations inherit defaults."},
				"invocation_policy": invocationPolicySchema(),
				"worker_isolation":  workerIsolationSchema(),
				"store_responses":   storeResponsesSchema(),
				"capture":           captureSchema(),
				"access":            map[string]any{"type": "object", "description": "Optional apps and integrations arrays of app.tool or app.* rules. Empty arrays deny calls."},
			}, nil),
			Handler: a.toolUpdate,
		},
		{
			Name:        "functions_delete",
			Description: "Delete a function and all its invocation rows.",
			InputSchema: schemaObject(map[string]any{
				"id":   map[string]any{"type": "integer"},
				"name": map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolDelete,
		},
		{
			Name:        "functions_invocations_purge",
			Description: "Clear the stored payloads of one function's earlier calls: input event, response body, console output, error message, resource records and caller identity. The calls stay as summaries (status, timing, exit code, trigger). Returns purged and wal_cleared. Use it after switching a function to capture metadata or none. Args: id (or name), before? (RFC 3339 time or YYYY-MM-DD; default now).",
			InputSchema: schemaObject(map[string]any{
				"id":     map[string]any{"type": "integer"},
				"name":   map[string]any{"type": "string"},
				"before": map[string]any{"type": "string", "description": "Only calls started before this time (RFC 3339 or YYYY-MM-DD). Default now."},
			}, nil),
			Handler: a.toolInvocationsPurge,
		},
		{
			Name:        "functions_list",
			Description: "List functions. Args: runtime?, status?, limit (default 100, max 500).",
			InputSchema: schemaObject(map[string]any{
				"cursor":  map[string]any{"type": "string", "description": "next_cursor from the previous page"},
				"runtime": map[string]any{"type": "string"},
				"status":  map[string]any{"type": "string"},
				"limit":   map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolList,
		},
		{
			Name:        "functions_get",
			Description: "Fetch a function by id or name.",
			InputSchema: schemaObject(map[string]any{
				"include_secrets": map[string]any{"type": "boolean", "description": "Explicitly reveal environment values and URL token (default false)"},
				"id":              map[string]any{"type": "integer"},
				"name":            map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolGet,
		},
		{
			Name:        "functions_invoke",
			Description: "Synchronously invoke a function. Args: id (or name), event (any JSON; passed to the handler), stage? (run that stage's version with its vars/access/limits; unknown or paused stage is an error) or version? (run that ready version with the function's settings). Neither runs the active version. Returns status (ok, error, timeout, canceled, upstream_timeout) and response (the handler's output as a string). fail_on_error? makes any status other than ok a tool error; parse_response? adds response_json, the parsed value when response is JSON.",
			InputSchema: schemaObject(map[string]any{
				"id":             map[string]any{"type": "integer"},
				"name":           map[string]any{"type": "string"},
				"event":          map[string]any{"description": "JSON payload passed to the handler as its first argument."},
				"stage":          map[string]any{"type": "string", "description": "Stage name. Mutually exclusive with version."},
				"version":        map[string]any{"type": "integer", "description": "Version number. Mutually exclusive with stage."},
				"fail_on_error":  map[string]any{"type": "boolean", "description": "Return a tool error when the run fails or times out (any status other than ok), so callers that only check for errors (fulfillment actions, scheduled jobs) see the failure. The error names the status and invocation id, never console output. Default false."},
				"parse_response": map[string]any{"type": "boolean", "description": "Also return response_json, the handler's response parsed as JSON (omitted when it is not JSON), so callers can read fields such as response_json.addon. Default false; it doubles the result size."},
			}, nil),
			HandlerCtx: a.toolInvokeContext,
		},
		{
			Name:        "functions_invocations",
			Description: "List recent invocation summaries of a function: status, response size and timings, without bodies or caller identity (use functions_logs). Args: id (or name), limit (default 50, max 200).",
			InputSchema: schemaObject(map[string]any{
				"cursor": map[string]any{"type": "string", "description": "next_cursor from the previous page"},
				"id":     map[string]any{"type": "integer"},
				"name":   map[string]any{"type": "string"},
				"limit":  map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolInvocations,
		},
		{
			Name:        "functions_logs",
			Description: "Inspect one invocation: return value, console output, status, total duration, preparation/queue/start/execution timings and resource/downstream-call measurements. Args: invocation_id. Use after functions_performance or functions_slow_invocations to investigate a slow call. Requires the logs.read permission.",
			InputSchema: schemaObject(map[string]any{
				"invocation_id": map[string]any{"type": "integer"},
				"_project_id":   map[string]any{"type": "string", "description": "Required for a global installation."},
			}, []string{"invocation_id"}),
			Handler: a.toolLogs,
		},
		{
			Name:        "functions_deploy",
			Description: "Deploy a new immutable version of a function. Args: id (or name), source OR (repo_id+repo_path), source_kind?, package_json?, activate? (default true makes it active; false only builds and validates it, for promotion to a stage). Never moves a stage. Identical content returns the existing ready version (reused=true).",
			InputSchema: schemaObject(map[string]any{
				"activate":     map[string]any{"type": "boolean", "description": "Make the version active (default true). false keeps the active version and only builds the new one."},
				"id":           map[string]any{"type": "integer"},
				"name":         map[string]any{"type": "string"},
				"source":       map[string]any{"type": "string"},
				"source_kind":  map[string]any{"type": "string", "enum": []any{"inline", "repo"}},
				"repo_id":      map[string]any{"type": "integer"},
				"repo_path":    map[string]any{"type": "string"},
				"package_json": map[string]any{"type": "string", "description": "Optional package.json — dependencies installed once at deploy."},
			}, nil),
			HandlerCtx: a.toolDeployContext,
		},
		{
			Name:        "functions_rollback",
			Description: "Make an older, already-built version active again. Args: id (or name), version (the version number to roll back to).",
			InputSchema: schemaObject(map[string]any{
				"id":      map[string]any{"type": "integer"},
				"name":    map[string]any{"type": "string"},
				"version": map[string]any{"type": "integer"},
			}, []string{"version"}),
			HandlerCtx: a.toolRollbackContext,
		},
		{
			Name:        "functions_versions",
			Description: "List a function's deploy history. Args: id (or name), limit (default 50, max 100).",
			InputSchema: schemaObject(map[string]any{
				"cursor": map[string]any{"type": "string", "description": "next_cursor from the previous page"},
				"id":     map[string]any{"type": "integer"},
				"name":   map[string]any{"type": "string"},
				"limit":  map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolVersions,
		},
	}, stageTools(a)...)
}

func main() {
	if maybeRunSandboxHelper() {
		return
	}
	path := os.Getenv("DB_PATH")
	if path == "" {
		path = (&App{}).Manifest().DB.Path
	}
	if err := initializeStorageDatabase(path); err != nil {
		fmt.Fprintln(os.Stderr, "initialize Functions storage:", err)
		os.Exit(1)
	}
	sdk.Run(&App{})
}

// ─── Project resolution ────────────────────────────────────────────
//
// Same pattern as jobs/crm. scope=project installs read
// APTEVA_PROJECT_ID from env; scope=global installs require the
// caller to pass _project_id (MCP) or ?project_id (HTTP).

func resolveProjectFromArgs(args map[string]any) (string, error) {
	if env := strings.TrimSpace(os.Getenv("APTEVA_PROJECT_ID")); env != "" {
		return env, nil
	}
	if raw, has := args["_project_id"]; has {
		if v, ok := raw.(string); ok {
			return v, nil
		}
	}
	return "", errors.New("project_id missing — pass _project_id when scope=global")
}

// globalCtx holds the AppCtx the SDK threaded through OnMount, so
// HTTP handlers (which the SDK doesn't yet expose a context hook
// for) can reach the DB and platform client. Single-write at boot,
// many-read after — no mutex needed.
var globalCtx *sdk.AppCtx

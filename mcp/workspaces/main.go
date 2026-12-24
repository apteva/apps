// Workspaces is the product control plane for durable development
// environments. Containers owns runtime mechanics; this app owns identity,
// assignment, TTL, command history, safety context, and operator UX.
package main

import (
	"context"
	_ "embed"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	_ "modernc.org/sqlite"
)

//go:embed apteva.yaml
var manifestYAML string

type App struct {
	workspaceLocks sync.Map
	creating       sync.Map  // workspace ids being created by this process
	destroying     sync.Map  // workspace ids being destroyed by this process
	syncedAt       sync.Map  // workspace id -> time of its last idle refresh
	historyPruned  time.Time // last pruneHistory; only the expiry worker uses it
	cacheGCMu      sync.Mutex
	lastCacheGC    time.Time
}

var globalCtx *sdk.AppCtx

func (a *App) Manifest() sdk.Manifest {
	manifest, err := sdk.ParseManifest([]byte(manifestYAML))
	if err != nil {
		panic("invalid embedded manifest: " + err.Error())
	}
	return *manifest
}

func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx.AppDB() == nil {
		return errors.New("workspaces requires a db block")
	}
	if ctx.PlatformAPI() == nil {
		return errors.New("workspaces requires platform app calls")
	}
	globalCtx = ctx
	ctx.Logger().Info("workspaces mounted", "version", a.Manifest().Version, "scope_project_id", os.Getenv("APTEVA_PROJECT_ID"))
	if kind, err := resolveSandbox(configString(ctx, "local_sandbox", sandboxModeAuto), configString(ctx, "local_network", "open")); err != nil {
		ctx.Logger().Info("local driver unavailable", "reason", err.Error())
	} else {
		ctx.Logger().Info("local driver sandbox", "sandbox", string(kind))
		if exposed := containerExposures(); kind == sandboxContainer && len(exposed) > 0 {
			ctx.Logger().Warn("container mode: workspace users can read platform files", "paths", exposed)
		}
	}
	return nil
}

func (a *App) OnUnmount(*sdk.AppCtx) error       { return nil }
func (a *App) Channels() []sdk.ChannelFactory    { return nil }
func (a *App) EventHandlers() []sdk.EventHandler { return nil }

func (a *App) Workers() []sdk.Worker {
	return []sdk.Worker{
		{Name: "workspace-reconcile", Schedule: "@every 5s", Run: a.reconcile},
		{Name: "workspace-expiry", Schedule: "@every 1m", Run: a.expire},
	}
}

func (a *App) HTTPRoutes() []sdk.Route {
	return []sdk.Route{
		{Pattern: "/api/workspaces", Handler: a.handleWorkspaces},
		{Pattern: "/api/workspaces/", Handler: a.handleWorkspaceItem},
		{Pattern: "/api/profiles", Handler: a.handleProfiles},
		{Pattern: "/api/activity", Handler: a.handleActivity},
		// Token-gated: a preview link opens without an Apteva session, and
		// must not get one (see handlePreviewProxy).
		{Pattern: "/p/", Handler: a.handlePreviewProxy, NoAuth: true},
	}
}

func (a *App) MCPTools() []sdk.Tool {
	workspaceID := map[string]any{"workspace_id": strSchema()}
	commandID := map[string]any{"workspace_id": strSchema(), "command_id": strSchema()}
	createProps := map[string]any{
		"name": strSchema(), "purpose": strSchema(),
		"profile":     map[string]any{"type": "string", "enum": []string{"go", "bun", "python", "apteva"}, "description": "Toolchain image for the containers driver (apteva needs the apteva_image setting). On the local driver the profile only labels the workspace: commands use the machine's own tools, and the response has warnings when the profile's tool (go, bun, python3) is not installed."},
		"image":       strSchema(),
		"ttl_minutes": intSchema(), "owner_label": strSchema(), "repo_label": strSchema(),
		"branch_label": strSchema(), "origin_label": strSchema(), "origin_href": strSchema(),
		"preview_port": intSchema(),
		"instance_id":  map[string]any{"type": "integer", "description": "Instances host to run on (containers driver). Omit for the default: local Docker for preview workspaces, otherwise Containers' default host."},
		"driver":       map[string]any{"type": "string", "enum": []string{driverContainers, driverLocal}, "description": "Where the workspace runs. Omit it to use the default: Docker when the Containers app is installed, otherwise local. containers: a Docker container (needs the Containers app). local: a folder on the machine running Apteva, commands in the OS sandbox, using the machine's own toolchains."},
	}
	appCreateProps := make(map[string]any, len(createProps)+8)
	for key, value := range createProps {
		appCreateProps[key] = value
	}
	appCreateProps["owner_agent_id"] = intSchema()
	appCreateProps["owner_thread_id"] = strSchema()
	appCreateProps["resource_kind"] = strSchema()
	appCreateProps["resource_id"] = strSchema()
	appCreateProps["source_archive_base64"] = strSchema()
	appCreateProps["source_digest"] = strSchema()
	appCreateProps["source_paths"] = map[string]any{"type": "array", "items": strSchema(), "maxItems": 20000}
	return append(append(a.previewTools(), a.processTools()...), []sdk.Tool{
		{Name: "workspaces_create", Description: "Create a workspace from an approved profile with an optional allowlisted, digest-pinned image override, as a sandboxed folder on the Apteva machine (driver local, the default without the Containers app), on local Docker, or on an Instances host (instance_id); Docker and Instances hosts need the Containers app. Docker workspaces need preview_port at creation to publish a port for workspace_preview_start (remote previews are reached through an Instances tunnel); local workspaces can preview on any port and default to the default_preview_port setting (3000).", InputSchema: schemaObject(createProps, []string{"name"}), HandlerCtx: a.toolCreate},
		{Name: "workspaces_list", Description: "List accessible workspaces in the current project.", InputSchema: schemaObject(map[string]any{"status": strSchema(), "include_destroyed": boolSchema(), "limit": intSchema()}, nil), HandlerCtx: a.toolList},
		{Name: "workspaces_get", Description: "Fetch a workspace, runtime state, commands, usage, and activity.", InputSchema: schemaObject(workspaceID, []string{"workspace_id"}), HandlerCtx: a.toolGet},
		{Name: "workspace_command_start", Description: "Run one asynchronous command. On local Docker it runs in the workspace's persistent PTY shell session; on an Instances host or the local driver each command runs on its own, so cd and exported variables do not carry over (use working_directory). The workspace's capabilities.sessions says which. Install missing tools with a command: `pkg add nodejs npm` (or any Alpine package) when capabilities.system_packages is pkg, the image's apt-get/apk when it is root; npm -g, pip in a venv and go install work without root.", InputSchema: schemaObject(map[string]any{
			"workspace_id": strSchema(), "argv": map[string]any{"type": "array", "items": strSchema(), "maxItems": 256},
			"shell_command": strSchema(), "working_directory": strSchema(), "timeout_s": intSchema(),
			"idempotency_key": map[string]any{"type": "string", "description": "Optional. Starting again with the same key in this workspace returns the first command instead of running it twice."},
			"user":            map[string]any{"type": "string", "enum": []string{"builder", "runner"}, "description": "Test workspaces only. Default runner."},
			"network":         map[string]any{"type": "string", "enum": []string{networkNone, networkRegistryOnly, networkDefault}, "description": "Test workspaces only. Default none."},
		}, []string{"workspace_id"}), HandlerCtx: a.toolCommandStart},
		{Name: "workspace_command_get", Description: "Refresh and fetch one workspace command.", InputSchema: schemaObject(commandID, []string{"workspace_id", "command_id"}), HandlerCtx: a.toolCommandGet},
		{Name: "workspace_command_logs", Description: "Tail bounded logs for one workspace command.", InputSchema: schemaObject(map[string]any{"workspace_id": strSchema(), "command_id": strSchema(), "tail": intSchema()}, []string{"workspace_id", "command_id"}), HandlerCtx: a.toolCommandLogs},
		{Name: "workspace_command_cancel", Description: "Cancel one queued or running workspace command.", InputSchema: schemaObject(commandID, []string{"workspace_id", "command_id"}), HandlerCtx: a.toolCommandCancel},
		{Name: "workspace_command_wait", Description: "Wait up to wait_ms (default 15000, max 20000) for a command to finish, then return its status and output since cursor.", InputSchema: schemaObject(map[string]any{
			"workspace_id": strSchema(), "command_id": strSchema(), "cursor": strSchema(), "wait_ms": intSchema(),
		}, []string{"workspace_id", "command_id"}), HandlerCtx: a.toolCommandWait},
		{Name: "workspace_command_output", Description: "Return command output produced since cursor (64 KB window); gap=true means older output was missed.", InputSchema: schemaObject(map[string]any{
			"workspace_id": strSchema(), "command_id": strSchema(), "cursor": strSchema(),
		}, []string{"workspace_id", "command_id"}), HandlerCtx: a.toolCommandOutput},
		{Name: "workspace_file_read", Description: "Read a text file (max 2 MB) from /workspace by line range. Returns content, line numbers and sha256.", InputSchema: schemaObject(map[string]any{
			"workspace_id": strSchema(), "path": strSchema(), "offset": intSchema(), "limit": intSchema(),
		}, []string{"workspace_id", "path"}), HandlerCtx: a.toolFileRead},
		{Name: "workspace_file_write", Description: "Create or replace a text file (max 2 MB) under /workspace; parent directories are created.", InputSchema: schemaObject(map[string]any{
			"workspace_id": strSchema(), "path": strSchema(), "content": strSchema(),
			"expected_sha256": strSchema(), "create_only": boolSchema(),
		}, []string{"workspace_id", "path", "content"}), HandlerCtx: a.toolFileWrite},
		{Name: "workspace_apply_edits", Description: "Apply ordered exact-string replacements to one text file under /workspace.", InputSchema: schemaObject(map[string]any{
			"workspace_id": strSchema(), "path": strSchema(), "expected_sha256": strSchema(),
			"edits": map[string]any{"type": "array", "minItems": 1, "maxItems": 100, "items": schemaObject(map[string]any{
				"old_string": strSchema(), "new_string": strSchema(), "replace_all": boolSchema(),
			}, []string{"old_string", "new_string"})},
		}, []string{"workspace_id", "path", "edits"}), HandlerCtx: a.toolApplyEdits},
		{Name: "workspace_file_list", Description: "List files and directories under a /workspace path.", InputSchema: schemaObject(map[string]any{
			"workspace_id": strSchema(), "path": strSchema(), "max_depth": intSchema(), "name_pattern": strSchema(),
			"exclude": map[string]any{"type": "array", "items": strSchema(), "maxItems": 64}, "limit": intSchema(),
		}, []string{"workspace_id"}), HandlerCtx: a.toolFileList},
		{Name: "workspace_source_import", Description: "Extract a tar.gz archive (max 8 MB) into a /workspace path. Requires no active command.", InputSchema: schemaObject(map[string]any{
			"workspace_id": strSchema(), "archive_base64": strSchema(), "path": strSchema(),
		}, []string{"workspace_id", "archive_base64"}), HandlerCtx: a.toolSourceImport},
		{Name: "workspace_stop", Description: "Cancel active work and stop a workspace while preserving volumes.", InputSchema: schemaObject(workspaceID, []string{"workspace_id"}), HandlerCtx: a.toolStop},
		{Name: "workspace_resume", Description: "Resume a stopped workspace whose TTL is active.", InputSchema: schemaObject(workspaceID, []string{"workspace_id"}), HandlerCtx: a.toolResume},
		{Name: "workspace_extend", Description: "Set a new workspace TTL relative to now.", InputSchema: schemaObject(map[string]any{"workspace_id": strSchema(), "ttl_minutes": intSchema()}, []string{"workspace_id", "ttl_minutes"}), HandlerCtx: a.toolExtend},
		{Name: "workspace_destroy", Description: "Permanently destroy a workspace and its volumes after explicit confirmation.", InputSchema: schemaObject(map[string]any{"workspace_id": strSchema(), "confirm": boolSchema()}, []string{"workspace_id", "confirm"}), HandlerCtx: a.toolDestroy},
		{Name: "workspace_create_for_resource", Description: "Create a workspace for a caller-owned resource with an optional source archive and allowlisted, digest-pinned image override.", InputSchema: schemaObject(appCreateProps, []string{"name"}), Exposure: sdk.ToolExposureAppOnly, HandlerCtx: a.toolCreateForResource},
		{Name: "workspace_context_update", Description: "Update origin navigation and consumer-reported Git safety context.", InputSchema: schemaObject(map[string]any{
			"workspace_id": strSchema(), "repo_label": strSchema(), "branch_label": strSchema(),
			"origin_label": strSchema(), "origin_href": strSchema(), "dirty_state": strSchema(), "unpushed_state": strSchema(),
		}, []string{"workspace_id"}), Exposure: sdk.ToolExposureAppOnly, HandlerCtx: a.toolContextUpdate},
		{Name: "workspace_source_sync", Description: "Refresh caller-managed source files while preserving workspace caches and other files.", InputSchema: schemaObject(map[string]any{
			"workspace_id": strSchema(), "source_archive_base64": strSchema(), "source_digest": strSchema(),
			"expected_source_digest": strSchema(), "source_paths": map[string]any{"type": "array", "items": strSchema(), "maxItems": 20000},
		}, []string{"workspace_id", "source_archive_base64", "source_digest", "source_paths"}), Exposure: sdk.ToolExposureAppOnly, HandlerCtx: a.toolSourceSync},
		{Name: "workspace_source_export", Description: "Export a bounded tar.gz source snapshot for the originating app.", InputSchema: schemaObject(map[string]any{
			"workspace_id": strSchema(), "path": strSchema(), "managed": boolSchema(),
			"exclude_paths": map[string]any{"type": "array", "items": strSchema(), "maxItems": 64},
		}, []string{"workspace_id"}), Exposure: sdk.ToolExposureAppOnly, HandlerCtx: a.toolSourceExport},
		{Name: "workspace_test_create", Description: "Create a locked-down test workspace from a source archive: one hardened container, no shell, previews or file tools. Source lands in /workspace/src owned by builder; runner can only write /workspace/out ($TESTS_OUT).", InputSchema: schemaObject(map[string]any{
			"name": strSchema(), "purpose": strSchema(), "source_archive_base64": strSchema(),
			"profile":     map[string]any{"type": "string", "enum": []string{testProfileBun}},
			"ttl_minutes": intSchema(), "use_cache": boolSchema(), "idempotency_key": strSchema(),
			"owner_label": strSchema(), "resource_kind": strSchema(), "resource_id": strSchema(),
			"repo_label": strSchema(), "branch_label": strSchema(), "origin_label": strSchema(), "origin_href": strSchema(),
		}, []string{"name", "source_archive_base64"}), Exposure: sdk.ToolExposureAppOnly, HandlerCtx: a.toolTestCreate},
		{Name: "workspace_results_export", Description: "Export /workspace/out of a test workspace as tar.gz (8 MB compressed limit), then destroy the workspace unless destroy=false.", InputSchema: schemaObject(map[string]any{
			"workspace_id": strSchema(), "destroy": boolSchema(),
		}, []string{"workspace_id"}), Exposure: sdk.ToolExposureAppOnly, HandlerCtx: a.toolResultsExport},
		{Name: "workspace_source_digest", Description: "Return the tree digest Workspaces computed from the archive it imported into a test workspace, with the digest method.", InputSchema: schemaObject(workspaceID, []string{"workspace_id"}), Exposure: sdk.ToolExposureAppOnly, HandlerCtx: a.toolSourceDigest},
		{Name: "workspace_source_accept", Description: "Record the source revision accepted by the originating app after it applies exported changes.", InputSchema: schemaObject(map[string]any{
			"workspace_id": strSchema(), "source_digest": strSchema(), "source_paths": map[string]any{"type": "array", "items": strSchema(), "maxItems": 20000},
		}, []string{"workspace_id", "source_digest", "source_paths"}), Exposure: sdk.ToolExposureAppOnly, HandlerCtx: a.toolSourceAccept},
	}...)
}

func main() { sdk.Run(&App{}) }

func (a *App) toolCreate(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	w, err := a.createWorkspace(callCtx, app, args, false)
	if err != nil {
		return nil, err
	}
	return map[string]any{"workspace": w}, nil
}

func (a *App) toolCreateForResource(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	actor, err := actorFrom(callCtx, app)
	if err != nil {
		return nil, err
	}
	// One workspace per resource: a retry for the same resource gets the
	// existing workspace back (resumed if needed) instead of a name clash.
	ttl := intArg(args, "ttl_minutes", configInt(app, "default_ttl_minutes", 120))
	if ttl >= 1 && ttl <= configInt(app, "max_ttl_minutes", 480) {
		if existing, ok, err := a.reuseResourceWorkspace(callCtx, app, actor, args, ttl); err != nil {
			return nil, err
		} else if ok {
			return map[string]any{"workspace": existing, "reused": true}, nil
		}
	}
	w, err := a.createWorkspace(callCtx, app, args, true)
	if err != nil {
		return nil, err
	}
	return map[string]any{"workspace": w}, nil
}

func (a *App) toolList(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	actor, err := actorFrom(callCtx, app)
	if err != nil {
		return nil, err
	}
	rows, err := listWorkspacesFiltered(app.AppDB(), actor.ProjectID, workspaceFilter{
		Status: strArg(args, "status"), IncludeDestroyed: boolArg(args, "include_destroyed"), Limit: intArg(args, "limit", 100), Actor: &actor,
	})
	if err != nil {
		return nil, err
	}
	active, err := listProjectActiveCommands(app.AppDB(), actor.ProjectID)
	if err != nil {
		return nil, err
	}
	filtered := make([]*Workspace, 0, len(rows))
	for _, w := range rows {
		if !canAccess(actor, w) {
			continue
		}
		w.CurrentCommand = active[w.ID]
		filtered = append(filtered, w)
	}
	return map[string]any{"workspaces": filtered, "count": len(filtered), "summary": workspaceSummary(filtered)}, nil
}

func (a *App) toolGet(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	actor, err := actorFrom(callCtx, app)
	if err != nil {
		return nil, err
	}
	w, err := requireWorkspaceForActor(app.AppDB(), actor, strArg(args, "workspace_id"))
	if err != nil {
		return nil, err
	}
	return a.workspaceDetail(app, w)
}

func (a *App) toolCommandStart(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	actor, err := actorFrom(callCtx, app)
	if err != nil {
		return nil, err
	}
	w, err := requireWorkspaceForActor(app.AppDB(), actor, strArg(args, "workspace_id"))
	if err != nil {
		return nil, err
	}
	c, err := a.startCommand(callCtx, app, args, actor, w)
	if err != nil {
		return nil, err
	}
	return map[string]any{"command": c, "workspace_id": w.ID}, nil
}

func (a *App) toolCommandGet(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	actor, w, c, err := commandContext(callCtx, app, args)
	_ = actor
	if err != nil {
		return nil, err
	}
	c, err = a.refreshCommand(app, c)
	if err != nil {
		return nil, err
	}
	return map[string]any{"command": c, "workspace_id": w.ID}, nil
}

func (a *App) toolCommandLogs(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	_, _, c, err := commandContext(callCtx, app, args)
	if err != nil {
		return nil, err
	}
	if refreshed, err := a.refreshCommand(app, c); err == nil {
		c = refreshed
	}
	return a.commandLogs(app, c, intArg(args, "tail", 300))
}

func (a *App) toolCommandCancel(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	actor, w, c, err := commandContext(callCtx, app, args)
	if err != nil {
		return nil, err
	}
	c, err = a.cancelCommand(app, actor, w, c)
	if err != nil {
		return nil, err
	}
	return map[string]any{"command": c}, nil
}

func (a *App) toolCommandWait(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	_, _, c, err := commandContext(callCtx, app, args)
	if err != nil {
		return nil, err
	}
	return a.waitCommand(callCtx, app, c, strArg(args, "cursor"), intArg(args, "wait_ms", 15000))
}

func (a *App) toolCommandOutput(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	_, _, c, err := commandContext(callCtx, app, args)
	if err != nil {
		return nil, err
	}
	if refreshed, err := a.refreshCommand(app, c); err == nil {
		c = refreshed
	}
	return a.commandOutput(app, c, strArg(args, "cursor"))
}

func commandContext(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (Actor, *Workspace, *Command, error) {
	actor, err := actorFrom(callCtx, app)
	if err != nil {
		return Actor{}, nil, nil, err
	}
	w, err := requireWorkspaceForActor(app.AppDB(), actor, strArg(args, "workspace_id"))
	if err != nil {
		return actor, nil, nil, err
	}
	c, err := requireCommand(app.AppDB(), actor.ProjectID, w.ID, strArg(args, "command_id"))
	return actor, w, c, err
}

func (a *App) toolStop(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	actor, err := actorFrom(callCtx, app)
	if err != nil {
		return nil, err
	}
	w, err := requireWorkspaceForActor(app.AppDB(), actor, strArg(args, "workspace_id"))
	if err != nil {
		return nil, err
	}
	w, err = a.stopWorkspace(app, actor, w, "workspace.suspended")
	if err != nil {
		return nil, err
	}
	return map[string]any{"workspace": w}, nil
}

func (a *App) toolResume(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	actor, err := actorFrom(callCtx, app)
	if err != nil {
		return nil, err
	}
	w, err := requireWorkspaceForActor(app.AppDB(), actor, strArg(args, "workspace_id"))
	if err != nil {
		return nil, err
	}
	w, err = a.resumeWorkspace(app, actor, w)
	if err != nil {
		return nil, err
	}
	return map[string]any{"workspace": w}, nil
}

func (a *App) toolExtend(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	actor, err := actorFrom(callCtx, app)
	if err != nil {
		return nil, err
	}
	w, err := requireWorkspaceForActor(app.AppDB(), actor, strArg(args, "workspace_id"))
	if err != nil {
		return nil, err
	}
	w, err = a.extendWorkspace(app, actor, w, intArg(args, "ttl_minutes", 0))
	if err != nil {
		return nil, err
	}
	return map[string]any{"workspace": w}, nil
}

func (a *App) toolDestroy(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	if !boolArg(args, "confirm") {
		return nil, errors.New("confirm=true is required because destruction permanently deletes workspace volumes")
	}
	actor, err := actorFrom(callCtx, app)
	if err != nil {
		return nil, err
	}
	w, err := requireWorkspaceForActor(app.AppDB(), actor, strArg(args, "workspace_id"))
	if err != nil {
		return nil, err
	}
	w, err = a.destroyWorkspace(app, actor, w)
	if err != nil {
		return nil, err
	}
	return map[string]any{"workspace": w, "destroyed": true}, nil
}

func (a *App) toolContextUpdate(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	actor, err := actorFrom(callCtx, app)
	if err != nil {
		return nil, err
	}
	if actor.InstallID <= 0 || actor.AppName == "" {
		return nil, errors.New("authenticated app caller required")
	}
	w, err := requireWorkspaceForActor(app.AppDB(), actor, strArg(args, "workspace_id"))
	if err != nil {
		return nil, err
	}
	fields := map[string]any{"updated_at": nowUTC()}
	for _, key := range []string{"repo_label", "branch_label", "origin_label"} {
		if _, ok := args[key]; ok {
			fields[key] = strArg(args, key)
		}
	}
	if _, ok := args["origin_href"]; ok {
		href, err := normalizeOriginHref(strArg(args, "origin_href"))
		if err != nil {
			return nil, err
		}
		fields["origin_href"] = href
	}
	if _, ok := args["dirty_state"]; ok {
		state := strings.ToLower(strArg(args, "dirty_state"))
		if state != "unknown" && state != "clean" && state != "dirty" {
			return nil, errors.New("dirty_state must be unknown, clean, or dirty")
		}
		fields["dirty_state"] = state
	}
	if _, ok := args["unpushed_state"]; ok {
		state := strings.ToLower(strArg(args, "unpushed_state"))
		if state != "unknown" && state != "none" && state != "present" {
			return nil, errors.New("unpushed_state must be unknown, none, or present")
		}
		fields["unpushed_state"] = state
	}
	if err := updateWorkspace(app.AppDB(), w.ID, fields); err != nil {
		return nil, err
	}
	_ = recordActivity(app.AppDB(), w.ID, w.ProjectID, "workspace.context_updated", actor, "Origin context updated", nil)
	w, err = requireWorkspace(app.AppDB(), w.ProjectID, w.ID)
	return map[string]any{"workspace": w}, err
}

func (a *App) toolSourceExport(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	actor, err := actorFrom(callCtx, app)
	if err != nil {
		return nil, err
	}
	if actor.InstallID <= 0 || actor.AppName == "" {
		return nil, errors.New("authenticated app caller required")
	}
	w, err := requireWorkspaceForActor(app.AppDB(), actor, strArg(args, "workspace_id"))
	if err != nil {
		return nil, err
	}
	if err := requireDevWorkspace(w, "source export"); err != nil {
		return nil, err
	}
	if boolArg(args, "managed") {
		return a.exportManagedSource(callCtx, app, actor, w, args)
	}
	rel := strings.TrimSpace(strArg(args, "path"))
	if rel == "" {
		rel = "."
	}
	if strings.HasPrefix(rel, "/") || strings.Contains(rel, "..") {
		return nil, errors.New("path must be relative to /workspace and must not contain '..'")
	}
	var out map[string]any
	if err := runtimeCall(app, "containers_volume_export", map[string]any{
		"workload_id": w.WorkloadID, "volume": "workspace", "path": rel,
	}, &out); err != nil {
		return nil, err
	}
	_ = recordActivity(app.AppDB(), w.ID, w.ProjectID, "source.exported", actor, "Workspace source archive exported", map[string]any{"path": rel})
	return out, nil
}

func (a *App) workspaceDetail(app *sdk.AppCtx, w *Workspace) (map[string]any, error) {
	runtime, runtimeErr := a.refreshWorkspace(app, w)
	w, err := requireWorkspace(app.AppDB(), w.ProjectID, w.ID)
	if err != nil {
		return nil, err
	}
	commands, err := listCommands(app.AppDB(), w.ProjectID, w.ID, 100)
	if err != nil {
		return nil, err
	}
	activity, err := listActivity(app.AppDB(), w.ProjectID, w.ID, 100)
	if err != nil {
		return nil, err
	}
	var usage usageResponse
	if w.WorkloadID != "" && w.LifecycleStatus != statusDestroyed {
		_ = runtimeCall(app, "containers_usage_get", map[string]any{"workload_id": w.WorkloadID}, &usage)
		for _, metric := range usage.Metrics {
			if metric.FeatureKey == "containers.storage.bytes" && metric.Source == "docker_volume_total" {
				w.StorageBytes = metric.Quantity
			}
		}
	}
	result := map[string]any{"workspace": w, "runtime": runtime, "commands": commands, "activity": activity, "usage": usage}
	if preview, err := getPreview(app.AppDB(), w.ID); err == nil && preview != nil {
		result["preview"] = preview
	}
	if runtimeErr != nil {
		result["runtime_error"] = runtimeErr.Error()
	}
	return result, nil
}

func workspaceSummary(rows []*Workspace) map[string]int {
	out := map[string]int{"total": len(rows), "running": 0, "busy": 0, "suspended": 0, "failed": 0, "expired": 0}
	for _, w := range rows {
		out[w.DisplayStatus]++
	}
	return out
}

func describeDestroyRisk(w *Workspace) string {
	parts := make([]string, 0, 2)
	if w.DirtyState == "dirty" {
		parts = append(parts, "the originating app reports uncommitted changes")
	} else if w.DirtyState == "unknown" {
		parts = append(parts, "uncommitted-change state is unknown")
	}
	if w.UnpushedState == "present" {
		parts = append(parts, "the originating app reports unpushed commits")
	} else if w.UnpushedState == "unknown" {
		parts = append(parts, "unpushed-commit state is unknown")
	}
	return strings.Join(parts, "; ")
}

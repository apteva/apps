package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func requireWorkspaceForActor(db *sql.DB, actor Actor, id string) (*Workspace, error) {
	w, err := requireWorkspace(db, actor.ProjectID, strings.TrimSpace(id))
	if err != nil {
		return nil, err
	}
	if !canAccess(actor, w) {
		return nil, errors.New("workspace not found")
	}
	return w, nil
}

func (a *App) createWorkspace(callCtx context.Context, app *sdk.AppCtx, args map[string]any, allowArchive bool) (*Workspace, error) {
	actor, err := actorFrom(callCtx, app)
	if err != nil {
		return nil, err
	}
	if allowArchive && (actor.InstallID <= 0 || actor.AppName == "") {
		return nil, errors.New("authenticated app caller required")
	}
	previewPort := intArg(args, "preview_port", 0)
	if previewPort < 0 || previewPort > 65535 {
		return nil, errors.New("preview_port must be 1-65535")
	}
	instanceID := int64Arg(args, "instance_id")
	if instanceID < 0 {
		return nil, errors.New("instance_id must be a positive Instances host id")
	}
	driver, err := normalizeDriver(app, strArg(args, "driver"), instanceID)
	if err != nil {
		return nil, err
	}
	if driver == driverLocal && previewPort == 0 {
		// Free on the local driver (no port mapping): record the default so
		// workspace_preview_start works without arguments.
		previewPort = configInt(app, "default_preview_port", 3000)
	}
	name, err := normalizeWorkspaceName(strArg(args, "name"))
	if err != nil {
		return nil, err
	}
	profile, image, err := resolveProfile(app, strArg(args, "profile"), strArg(args, "image"), driver)
	if err != nil {
		return nil, err
	}
	var warnings []string
	if driver == driverLocal {
		warnings = localProfileWarnings(profile, strArg(args, "image"))
	}
	maxTTL := configInt(app, "max_ttl_minutes", 480)
	ttl := intArg(args, "ttl_minutes", configInt(app, "default_ttl_minutes", 120))
	if ttl < 1 || ttl > maxTTL {
		return nil, fmt.Errorf("ttl_minutes must be between 1 and %d", maxTTL)
	}
	originHref, err := normalizeOriginHref(strArg(args, "origin_href"))
	if err != nil {
		return nil, err
	}
	sourceArchive := strArg(args, "source_archive_base64")
	if sourceArchive != "" && !allowArchive {
		return nil, errors.New("source archives are accepted only from authenticated app callers")
	}
	sourcePaths, err := sourcePathsArg(args, "source_paths")
	if err != nil {
		return nil, err
	}
	sourceDigest := strings.TrimSpace(strArg(args, "source_digest"))
	if sourceArchive == "" && (sourceDigest != "" || len(sourcePaths) > 0) {
		return nil, errors.New("source metadata requires source_archive_base64")
	}
	if sourceArchive != "" && (sourceDigest != "" || len(sourcePaths) > 0) {
		if err := validateSourceArchive(sourceArchive, sourcePaths); err != nil {
			return nil, err
		}
	}
	idempotencyKey := callerIdempotencyKey(callCtx, actor)
	if requested := strArg(args, "idempotency_key"); requested != "" {
		if actor.InstallID <= 0 || actor.AppName == "" {
			return nil, errors.New("idempotency_key override is available only to authenticated app callers")
		}
		if len(requested) > 200 || strings.IndexByte(requested, 0) >= 0 {
			return nil, errors.New("idempotency_key must be at most 200 characters without NUL")
		}
		idempotencyKey = actor.Kind + ":" + actor.ID + ":" + requested
	}
	if idempotencyKey != "" {
		existing, err := existingCreate(app.AppDB(), actor.ProjectID, idempotencyKey)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			return existing, nil
		}
	}
	if err := a.claimName(app, actor, name); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	expires := now.Add(time.Duration(ttl) * time.Minute)
	deleteAt := expires.Add(time.Duration(configInt(app, "expired_retention_minutes", 1440)) * time.Minute)
	consumerApp := "workspaces"
	consumerInstallID := int64(0)
	ownerAgentID := actor.AgentID
	ownerThreadID := actor.ThreadID
	if actor.InstallID > 0 {
		consumerApp = actor.AppName
		consumerInstallID = actor.InstallID
		ownerAgentID = int64Arg(args, "owner_agent_id")
		ownerThreadID = strArg(args, "owner_thread_id")
	}
	ownerLabel := firstNonEmpty(strArg(args, "owner_label"), actor.Label)
	w := &Workspace{
		ID: newID("wsp"), ProjectID: actor.ProjectID, Name: name,
		Purpose: strArg(args, "purpose"), Profile: profile, Image: image,
		LifecycleStatus: statusProvisioning, ActivityStatus: activityIdle,
		HostLabel: hostLabelFor(driver, instanceID), InstanceID: instanceID, Driver: driver, NetworkPolicy: "isolated-egress",
		CPU: dockerCPU(app, driver), MemoryMB: dockerMemoryMB(app, driver),
		ConsumerApp: consumerApp, ConsumerInstallID: consumerInstallID,
		OwnerAgentID: ownerAgentID, OwnerThreadID: ownerThreadID, OwnerLabel: ownerLabel,
		ResourceKind: strArg(args, "resource_kind"), ResourceID: strArg(args, "resource_id"),
		RepoLabel: strArg(args, "repo_label"), BranchLabel: strArg(args, "branch_label"),
		OriginLabel: strArg(args, "origin_label"), OriginHref: originHref,
		DirtyState: "unknown", UnpushedState: "unknown",
		SourceDigest: sourceDigest, SourceManifest: sourcePaths,
		CreatedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339),
		LastActivityAt: now.Format(time.RFC3339), ExpiresAt: expires.Format(time.RFC3339),
		DeleteAt: deleteAt.Format(time.RFC3339),
	}
	defer a.trackCreate(w.ID)()
	if err := insertWorkspace(app.AppDB(), w, idempotencyKey); err != nil {
		if idempotencyKey != "" {
			if existing, getErr := getWorkspaceByIdempotency(app.AppDB(), actor.ProjectID, idempotencyKey); getErr == nil && existing != nil {
				return existing, nil
			}
		}
		return nil, insertError(app, actor.ProjectID, name, err)
	}
	_ = recordActivity(app.AppDB(), w.ID, w.ProjectID, "workspace.provisioning", actor, "Workspace provisioning started", map[string]any{"profile": profile, "image": image})

	input := map[string]any{
		"name":  "workspace-" + strings.TrimPrefix(w.ID, "wsp_")[:12],
		"image": image,
		"volumes": []map[string]any{
			{"name": "workspace", "mount_path": "/workspace"},
			{"name": "cache", "mount_path": "/cache"},
		},
		"env": map[string]string{
			"HOME": "/workspace/.home", "XDG_CACHE_HOME": "/cache/xdg",
			"GOCACHE": "/cache/go/build", "GOMODCACHE": "/cache/go/pkg/mod",
			"BUN_INSTALL_CACHE_DIR": "/cache/bun", "PIP_CACHE_DIR": "/cache/pip",
		},
		"resources":      map[string]any{"cpu": w.CPU, "memory_mb": w.MemoryMB},
		"restart_policy": "unless-stopped", "pull_policy": "missing",
		"working_directory": "/workspace",
		"command":           []string{"/bin/sh", "-c", "trap 'exit 0' TERM INT; while :; do sleep 3600; done"},
	}
	if driver == driverLocal {
		input["driver"] = driverLocal
	} else if instanceID > 0 {
		input["instance_id"] = instanceID
	} else if previewPort > 0 {
		// Without an explicit instance_id, preview workspaces stay on local
		// Docker as before; Containers' default_host_id applies to the rest.
		input["use_local"] = true
	}
	if previewPort > 0 {
		input["ports"] = []map[string]any{{"container_port": previewPort, "host_port": 0, "protocol": "tcp", "bind_addr": "127.0.0.1"}}
	}
	var runOut workloadResponse
	if err := runtimeCall(app, "containers_run", input, &runOut); err != nil {
		return nil, a.failCreate(app, w, err)
	}
	if runOut.Workload.ID == "" {
		return nil, a.failCreate(app, w, errors.New("containers_run returned an empty workload id"))
	}
	w.WorkloadID = runOut.Workload.ID
	// Record where Containers actually placed it (explicit or default host).
	w.InstanceID = workloadTarget(runOut.Workload)
	w.Sandbox = runOut.Workload.Sandbox
	w.HostLabel = workspaceHostLabel(w.Driver, w.Sandbox, w.InstanceID)
	// Recorded before anything else can fail, so a restart in the middle of a
	// create leaves a container the cleanup can find.
	if err := updateWorkspace(app.AppDB(), w.ID, map[string]any{"workload_id": w.WorkloadID, "instance_id": w.InstanceID, "host_label": w.HostLabel, "sandbox": w.Sandbox, "updated_at": nowUTC()}); err != nil {
		return nil, a.failCreate(app, w, fmt.Errorf("record workload: %w", err))
	}
	if sourceArchive != "" {
		var imported map[string]any
		if err := runtimeCall(app, "containers_volume_import", map[string]any{
			"workload_id": w.WorkloadID, "volume": "workspace", "path": ".", "archive_base64": sourceArchive,
		}, &imported); err != nil {
			_ = recordActivity(app.AppDB(), w.ID, w.ProjectID, "source.import_failed", Actor{Kind: "runtime", Label: runtimeActorLabel(w)}, "Source archive import failed", map[string]any{"error": err.Error()})
			return nil, a.failCreate(app, w, fmt.Errorf("source import: %w", err))
		}
		_ = recordActivity(app.AppDB(), w.ID, w.ProjectID, "source.imported", actor, "Source archive imported", nil)
		w.SourceSyncedAt = nowUTC()
	}
	updates := map[string]any{
		"lifecycle_status": statusRunning,
		"runtime_status":   firstNonEmpty(runOut.Workload.Status, "running"),
		"health_status":    runOut.Workload.HealthStatus, "last_error": "", "updated_at": nowUTC(),
	}
	if sourceArchive != "" {
		updates["source_synced_at"] = w.SourceSyncedAt
	}
	if err := a.finishCreate(app, w, updates); err != nil {
		return nil, err
	}
	_ = recordActivity(app.AppDB(), w.ID, w.ProjectID, "workspace.created", actor, "Workspace is ready", map[string]any{"workload_id": w.WorkloadID})
	app.EmitWithProject("workspace.created", w.ProjectID, map[string]any{"workspace_id": w.ID, "consumer_app": w.ConsumerApp})
	created, err := requireWorkspace(app.AppDB(), w.ProjectID, w.ID)
	if err != nil {
		return nil, err
	}
	created.Warnings = warnings
	return created, nil
}

func (a *App) startCommand(callCtx context.Context, app *sdk.AppCtx, args map[string]any, actor Actor, w *Workspace) (*Command, error) {
	release := a.lockWorkspace(w.ID)
	defer release()
	var err error
	w, err = requireWorkspace(app.AppDB(), w.ProjectID, w.ID)
	if err != nil {
		return nil, err
	}
	if w.LifecycleStatus != statusRunning {
		return nil, fmt.Errorf("workspace is not executable in status %q", w.LifecycleStatus)
	}
	if expires := parseTime(w.ExpiresAt); !expires.IsZero() && !expires.After(time.Now().UTC()) {
		return nil, errors.New("workspace TTL has expired; extend it before starting another command")
	}
	idempotencyKey := callerIdempotencyKey(callCtx, actor)
	if requested := strArg(args, "idempotency_key"); requested != "" {
		if len(requested) > 200 || strings.IndexByte(requested, 0) >= 0 {
			return nil, errors.New("idempotency_key must be at most 200 characters without NUL")
		}
		idempotencyKey = "key:" + w.ID + ":" + actor.Kind + ":" + actor.ID + ":" + requested
	}
	if idempotencyKey != "" {
		existing, err := getCommandByIdempotency(app.AppDB(), actor.ProjectID, idempotencyKey)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			return existing, nil
		}
	}
	if err := ensureNoActiveCommand(app.AppDB(), w.ID); err != nil {
		return nil, err
	}
	opts, err := parseTestCommandOptions(w, args)
	if err != nil {
		return nil, err
	}
	argv, display, workingDirectory, timeout, err := normalizeCommand(args, configInt(app, "default_command_timeout_seconds", 1800))
	if err != nil {
		return nil, err
	}
	if w.Kind == kindTest && workingDirectory == "" {
		workingDirectory = testSourceDir
	}
	now := nowUTC()
	c := &Command{
		ID: newID("cmd"), WorkspaceID: w.ID, ProjectID: w.ProjectID,
		DisplayCommand: display, Argv: argv, WorkingDirectory: workingDirectory,
		TimeoutSeconds: timeout, ActorKind: actor.Kind, ActorID: actor.ID,
		ActorLabel: actor.Label, Status: "queued", CreatedAt: now, UpdatedAt: now,
		User: opts.User, Network: opts.Network,
	}
	if w.Kind == kindTest {
		c.Image = w.Image
	}
	if err := insertCommand(app.AppDB(), c, idempotencyKey); err != nil {
		return nil, err
	}
	// New files are readable by others (umask 022). Test workspaces rely on
	// it: runner reads what builder wrote.
	execInput := map[string]any{
		"workload_id": w.WorkloadID, "argv": argv, "working_directory": workingDirectory,
		"timeout_s": timeout, "idempotency_key": c.ID, "umask": "022",
	}
	if w.Kind == kindTest {
		execInput["user"] = opts.UID
		err = a.switchTestNetwork(app, w, opts.Network)
	} else if w.Capabilities.Sessions {
		// Containers keeps shell sessions open in its own process, so they
		// exist only on local Docker. Elsewhere commands run one at a time:
		// working directory and env are per command, shell state is not kept.
		execInput["session_key"] = "workspace"
	}
	var out executionResponse
	if err == nil {
		err = runtimeCall(app, "containers_exec_start", execInput, &out)
	}
	if err != nil {
		_, _ = updateCommand(app.AppDB(), c.ID, map[string]any{
			"status": "failed", "error_code": "start_failed", "error": err.Error(),
			"finished_at": nowUTC(), "updated_at": nowUTC(),
		})
		_ = recordActivity(app.AppDB(), w.ID, w.ProjectID, "command.failed", actor, "Command failed to start: "+display, map[string]any{"command_id": c.ID})
		return nil, err
	}
	if out.Execution.ID == "" {
		out.Execution.ID = out.ExecutionID
	}
	if out.Execution.ID == "" {
		err := errors.New("containers_exec_start returned an empty execution id")
		_, _ = updateCommand(app.AppDB(), c.ID, map[string]any{
			"status": "failed", "error_code": "invalid_runtime_response", "error": err.Error(),
			"finished_at": nowUTC(), "updated_at": nowUTC(),
		})
		return nil, err
	}
	status := firstNonEmpty(out.Execution.Status, out.Status, "queued")
	if commandTerminal(status) {
		// Finished before the start call returned: the refresh below records
		// the result and announces it like any other completion.
		status = "running"
	}
	if _, err := updateCommand(app.AppDB(), c.ID, map[string]any{
		"execution_id": out.Execution.ID, "status": status,
		"started_at": out.Execution.StartedAt, "updated_at": nowUTC(),
	}); err != nil {
		return nil, err
	}
	_ = updateWorkspace(app.AppDB(), w.ID, map[string]any{
		"activity_status": activityExecuting, "last_activity_at": nowUTC(), "updated_at": nowUTC(),
	})
	_ = recordActivity(app.AppDB(), w.ID, w.ProjectID, "command.started", actor, "Command started: "+display, map[string]any{"command_id": c.ID, "execution_id": out.Execution.ID})
	app.EmitWithProject("workspace.command.started", w.ProjectID, map[string]any{"workspace_id": w.ID, "command_id": c.ID})
	return requireCommand(app.AppDB(), w.ProjectID, w.ID, c.ID)
}

// refreshCommand asks the runtime how a command is doing. It writes only what
// changed: waits and the reconcile worker call it many times per command.
func (a *App) refreshCommand(app *sdk.AppCtx, c *Command) (*Command, error) {
	if c == nil || c.ExecutionID == "" || commandTerminal(c.Status) {
		return c, nil
	}
	var out executionResponse
	if err := runtimeCall(app, "containers_exec_get", map[string]any{"execution_id": c.ExecutionID}, &out); err != nil {
		if executionLost(err) {
			return a.finishCommand(app, c, map[string]any{
				"status": "failed", "error_code": "execution_lost", "finished_at": nowUTC(),
				"error": "the runtime no longer has this command; its result was lost",
			})
		}
		return c, err
	}
	exec := out.Execution
	if exec.ID == "" {
		return c, errors.New("containers_exec_get returned no execution")
	}
	if exec.Status == c.Status && exec.OutputBytes == c.OutputBytes && exec.OutputTruncated == c.OutputTruncated && exec.StartedAt == c.StartedAt {
		return c, nil
	}
	fields := map[string]any{
		"status": exec.Status, "error_code": exec.ErrorCode, "error": exec.Error,
		"output_bytes": exec.OutputBytes, "output_truncated": boolInt(exec.OutputTruncated),
		"started_at": exec.StartedAt, "finished_at": exec.FinishedAt,
	}
	if exec.ExitCode != nil {
		fields["exit_code"] = *exec.ExitCode
	}
	return a.finishCommand(app, c, fields)
}

// finishCommand stores a command's new state. When this call is the one that
// finishes it, the completion is recorded and announced, once.
func (a *App) finishCommand(app *sdk.AppCtx, c *Command, fields map[string]any) (*Command, error) {
	fields["updated_at"] = nowUTC()
	changed, err := updateCommand(app.AppDB(), c.ID, fields)
	if err != nil {
		return c, err
	}
	current, err := requireCommand(app.AppDB(), c.ProjectID, c.WorkspaceID, c.ID)
	if err != nil || !changed {
		return current, err
	}
	if commandTerminal(current.Status) {
		actor := Actor{Kind: "runtime", Label: "Containers"}
		if strings.HasPrefix(c.ExecutionID, localExecPrefix) {
			actor.Label = "Local sandbox"
		}
		summary := "Command " + current.Status + ": " + current.DisplayCommand
		data := map[string]any{"command_id": current.ID, "exit_code": current.ExitCode}
		if started, finished := parseTime(current.StartedAt), parseTime(current.FinishedAt); !started.IsZero() && !finished.IsZero() {
			data["duration_ms"] = finished.Sub(started).Milliseconds()
		}
		_ = recordActivity(app.AppDB(), current.WorkspaceID, current.ProjectID, "command."+current.Status, actor, summary, data)
		app.EmitWithProject("workspace.command.completed", current.ProjectID, map[string]any{"workspace_id": current.WorkspaceID, "command_id": current.ID, "status": current.Status, "exit_code": current.ExitCode})
	}
	_ = updateWorkspace(app.AppDB(), c.WorkspaceID, map[string]any{"activity_status": activityOf(app, c.WorkspaceID), "last_activity_at": nowUTC(), "updated_at": nowUTC()})
	return current, nil
}

func activityOf(app *sdk.AppCtx, workspaceID string) string {
	if active, _ := listActiveCommands(app.AppDB(), workspaceID); len(active) > 0 {
		return activityExecuting
	}
	return activityIdle
}

// refreshWorkspace copies the runtime's state onto the workspace. It takes no
// lock: the write applies only while the lifecycle status is still the one it
// started from, so it cannot undo a stop, expiry or destroy that happened
// while it was asking.
func (a *App) refreshWorkspace(app *sdk.AppCtx, w *Workspace) (*ContainerWorkload, error) {
	if w == nil || w.WorkloadID == "" || w.LifecycleStatus == statusProvisioning || w.LifecycleStatus == statusDestroyed || w.LifecycleStatus == statusDestroying {
		return nil, nil
	}
	active, err := listActiveCommands(app.AppDB(), w.ID)
	if err != nil {
		return nil, err
	}
	for _, command := range active {
		_, _ = a.refreshCommand(app, command)
	}
	var out workloadResponse
	if err := runtimeCall(app, "containers_get", map[string]any{"workload_id": w.WorkloadID}, &out); err != nil {
		if w.LastError != err.Error() {
			_, _ = updateWorkspaceIf(app.AppDB(), w.ID, map[string]any{"last_error": err.Error(), "updated_at": nowUTC()}, `lifecycle_status=?`, w.LifecycleStatus)
		}
		return nil, err
	}
	runtime := out.Workload
	status := w.LifecycleStatus
	if status != statusExpired {
		switch runtime.Status {
		case "running":
			status = statusRunning
		case "stopped":
			status = statusSuspended
		case "error", "unhealthy", "destroyed":
			status = statusFailed
		}
	}
	// Workspaces created before 0.9.0 never recorded their host.
	target := workloadTarget(runtime)
	label := workspaceHostLabel(w.Driver, w.Sandbox, target)
	activity := activityOf(app, w.ID)
	if status == w.LifecycleStatus && runtime.Status == w.RuntimeStatus && runtime.HealthStatus == w.HealthStatus &&
		runtime.LastError == w.LastError && target == w.InstanceID && label == w.HostLabel && activity == w.ActivityStatus {
		return &runtime, nil
	}
	if _, err := updateWorkspaceIf(app.AppDB(), w.ID, map[string]any{
		"lifecycle_status": status, "runtime_status": runtime.Status, "health_status": runtime.HealthStatus,
		"last_error": runtime.LastError, "instance_id": target, "host_label": label,
		"activity_status": activity, "updated_at": nowUTC(),
	}, `lifecycle_status=?`, w.LifecycleStatus); err != nil {
		return nil, err
	}
	return &runtime, nil
}

func (a *App) commandLogs(app *sdk.AppCtx, c *Command, tail int) (map[string]any, error) {
	if c.ExecutionID == "" {
		return map[string]any{"command_id": c.ID, "status": c.Status, "logs": "", "output_bytes": 0}, nil
	}
	var out executionLogsResponse
	if err := runtimeCall(app, "containers_exec_logs", map[string]any{
		"execution_id": c.ExecutionID, "tail": tail,
	}, &out); err != nil {
		if executionLost(err) && commandTerminal(c.Status) {
			// Old output is cleaned up; the command's result is still known.
			return map[string]any{
				"command_id": c.ID, "execution_id": c.ExecutionID, "status": c.Status, "logs": "",
				"output_bytes": c.OutputBytes, "output_truncated": true, "note": "the output of this command is no longer kept",
			}, nil
		}
		return nil, err
	}
	return map[string]any{
		"command_id": c.ID, "execution_id": c.ExecutionID, "status": out.Status,
		"logs": out.Logs, "output_bytes": out.OutputBytes, "output_truncated": out.OutputTruncated,
	}, nil
}

func (a *App) cancelCommand(app *sdk.AppCtx, actor Actor, w *Workspace, c *Command) (*Command, error) {
	if commandTerminal(c.Status) {
		return c, nil
	}
	// A start in progress holds the lock; wait for it so the cancel reaches
	// the execution it creates.
	unlock := a.lockWorkspace(w.ID)
	defer unlock()
	c, err := requireCommand(app.AppDB(), c.ProjectID, c.WorkspaceID, c.ID)
	if err != nil {
		return nil, err
	}
	return a.cancelCommandLocked(app, actor, w, c)
}

func (a *App) cancelCommandLocked(app *sdk.AppCtx, actor Actor, w *Workspace, c *Command) (*Command, error) {
	if commandTerminal(c.Status) {
		return c, nil
	}
	cancelled := map[string]any{"status": "cancelled", "error_code": "cancelled", "finished_at": nowUTC()}
	if c.ExecutionID == "" {
		return a.finishCommand(app, c, cancelled)
	}
	var out executionResponse
	if err := runtimeCall(app, "containers_exec_cancel", map[string]any{"execution_id": c.ExecutionID}, &out); err != nil {
		if executionLost(err) {
			return a.finishCommand(app, c, cancelled)
		}
		return nil, err
	}
	_ = recordActivity(app.AppDB(), w.ID, w.ProjectID, "command.cancel_requested", actor, "Command cancellation requested: "+c.DisplayCommand, map[string]any{"command_id": c.ID})
	fields := map[string]any{"status": firstNonEmpty(out.Execution.Status, "cancelling")}
	if out.Execution.FinishedAt != "" {
		fields["finished_at"] = out.Execution.FinishedAt
	}
	if out.Execution.ExitCode != nil {
		fields["exit_code"] = *out.Execution.ExitCode
	}
	return a.finishCommand(app, c, fields)
}

// executionLost recognises the runtime's answer for an execution it has no
// record of. Asking again cannot help.
func executionLost(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "execution not found")
}

// workloadGone recognises the runtime's answer for a workload it has no
// record of: `workload "x" not found` or "workload not found".
func workloadGone(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	at := strings.Index(text, "workload ")
	return at >= 0 && strings.Contains(text[at:], "not found")
}

const eventExpired = "workspace.expired"

func (a *App) stopWorkspace(app *sdk.AppCtx, actor Actor, w *Workspace, eventType string) (*Workspace, error) {
	unlock := a.lockWorkspace(w.ID)
	defer unlock()
	return a.stopWorkspaceLocked(app, actor, w, eventType)
}

func (a *App) stopWorkspaceLocked(app *sdk.AppCtx, actor Actor, w *Workspace, eventType string) (*Workspace, error) {
	w, err := requireWorkspace(app.AppDB(), w.ProjectID, w.ID)
	if err != nil {
		return nil, err
	}
	if w.LifecycleStatus == statusDestroyed || w.LifecycleStatus == statusDestroying {
		return nil, errors.New("workspace has been destroyed")
	}
	if eventType == eventExpired && (w.LifecycleStatus == statusExpired || parseTime(w.ExpiresAt).After(time.Now().UTC())) {
		return w, nil // already expired, or extended since the worker looked
	}
	if err := a.cancelPreview(app, w); err != nil {
		return nil, err
	}
	active, err := listActiveCommands(app.AppDB(), w.ID)
	if err != nil {
		return nil, err
	}
	for _, command := range active {
		if _, err := a.cancelCommandLocked(app, actor, w, command); err != nil {
			return nil, fmt.Errorf("cancel active command: %w", err)
		}
	}
	runtimeStatus := "stopped"
	if w.RuntimeStatus == "destroyed" {
		runtimeStatus = "destroyed"
	} else if w.RuntimeStatus != "stopped" && w.WorkloadID != "" {
		var out workloadResponse
		if err := runtimeCall(app, "containers_stop", map[string]any{"workload_id": w.WorkloadID}, &out); err != nil {
			// A container that no longer exists needs no stopping.
			if !a.runtimeDestroyed(app, w, err) {
				return nil, err
			}
			runtimeStatus = "destroyed"
		}
	}
	status := statusSuspended
	if eventType == eventExpired {
		status = statusExpired
	}
	stopped, err := updateWorkspaceIf(app.AppDB(), w.ID, map[string]any{
		"lifecycle_status": status, "activity_status": activityOf(app, w.ID),
		"runtime_status": runtimeStatus, "last_error": "", "updated_at": nowUTC(),
	}, notGone)
	if err != nil {
		return nil, err
	}
	if !stopped {
		return nil, errors.New("workspace has been destroyed")
	}
	summary := "Workspace stopped; container and volumes preserved"
	if status == statusExpired {
		summary = "Workspace TTL expired; stopped with container and volumes preserved"
	}
	if runtimeStatus == "destroyed" {
		summary = "Workspace stopped; its container no longer exists"
	}
	_ = recordActivity(app.AppDB(), w.ID, w.ProjectID, eventType, actor, summary, nil)
	app.EmitWithProject(eventType, w.ProjectID, map[string]any{"workspace_id": w.ID})
	return requireWorkspace(app.AppDB(), w.ProjectID, w.ID)
}

// runtimeDestroyed says whether a call failed because the container is
// already gone (removed in the Containers app, for example).
func (a *App) runtimeDestroyed(app *sdk.AppCtx, w *Workspace, err error) bool {
	if workloadGone(err) {
		return true
	}
	var out workloadResponse
	getErr := runtimeCall(app, "containers_get", map[string]any{"workload_id": w.WorkloadID}, &out)
	return workloadGone(getErr) || (getErr == nil && out.Workload.Status == "destroyed")
}

func (a *App) resumeWorkspace(app *sdk.AppCtx, actor Actor, w *Workspace) (*Workspace, error) {
	unlock := a.lockWorkspace(w.ID)
	defer unlock()
	w, err := requireWorkspace(app.AppDB(), w.ProjectID, w.ID)
	if err != nil {
		return nil, err
	}
	if w.LifecycleStatus != statusSuspended && w.LifecycleStatus != statusFailed {
		return nil, fmt.Errorf("workspace cannot resume from status %q", w.LifecycleStatus)
	}
	if expires := parseTime(w.ExpiresAt); expires.IsZero() || !expires.After(time.Now().UTC()) {
		return nil, errors.New("workspace TTL has expired; extend it before resuming")
	}
	var out workloadResponse
	if err := runtimeCall(app, "containers_start", map[string]any{"workload_id": w.WorkloadID}, &out); err != nil {
		return nil, err
	}
	resumed, err := updateWorkspaceIf(app.AppDB(), w.ID, map[string]any{
		"lifecycle_status": statusRunning, "runtime_status": firstNonEmpty(out.Workload.Status, "running"),
		"health_status": out.Workload.HealthStatus, "last_error": "", "updated_at": nowUTC(),
	}, notGone)
	if err != nil {
		return nil, err
	}
	if !resumed {
		return nil, errors.New("workspace has been destroyed")
	}
	_ = recordActivity(app.AppDB(), w.ID, w.ProjectID, "workspace.resumed", actor, "Workspace resumed", nil)
	app.EmitWithProject("workspace.resumed", w.ProjectID, map[string]any{"workspace_id": w.ID})
	return requireWorkspace(app.AppDB(), w.ProjectID, w.ID)
}

// extendWorkspace takes no lock, so it works while a long export runs: the
// expiry worker reads the TTL again before it acts on it.
func (a *App) extendWorkspace(app *sdk.AppCtx, actor Actor, w *Workspace, minutes int) (*Workspace, error) {
	maxTTL := configInt(app, "max_ttl_minutes", 480)
	if w.Kind == kindTest {
		maxTTL = testMaxTTL(app)
	}
	if minutes < 1 || minutes > maxTTL {
		return nil, fmt.Errorf("ttl_minutes must be between 1 and %d", maxTTL)
	}
	now := time.Now().UTC()
	expires := now.Add(time.Duration(minutes) * time.Minute)
	deleteAt := expires.Add(time.Duration(configInt(app, "expired_retention_minutes", 1440)) * time.Minute)
	if w.Kind == kindTest {
		deleteAt = expires
	}
	extended, err := updateWorkspaceIf(app.AppDB(), w.ID, map[string]any{
		"expires_at": expires.Format(time.RFC3339), "delete_at": deleteAt.Format(time.RFC3339), "updated_at": nowUTC(),
	}, notGone)
	if err != nil {
		return nil, err
	}
	if !extended {
		return nil, errors.New("workspace has been destroyed")
	}
	if _, err := updateWorkspaceIf(app.AppDB(), w.ID, map[string]any{"lifecycle_status": statusSuspended}, `lifecycle_status='expired'`); err != nil {
		return nil, err
	}
	_ = recordActivity(app.AppDB(), w.ID, w.ProjectID, "workspace.ttl_extended", actor, fmt.Sprintf("TTL extended by %d minutes", minutes), nil)
	return requireWorkspace(app.AppDB(), w.ProjectID, w.ID)
}

func (a *App) destroyWorkspace(app *sdk.AppCtx, actor Actor, w *Workspace) (*Workspace, error) {
	return a.destroyWorkspaceIf(app, actor, w, `lifecycle_status!='destroyed'`)
}

// destroyWorkspaceIf marks the workspace destroying in one statement, only
// while cond holds, then removes it. It takes no lock, so a destroy does not
// wait for a long command start or export; notGone keeps those from bringing
// the workspace back.
func (a *App) destroyWorkspaceIf(app *sdk.AppCtx, actor Actor, w *Workspace, cond string, condArgs ...any) (*Workspace, error) {
	defer a.trackDestroy(w.ID)()
	marked, err := updateWorkspaceIf(app.AppDB(), w.ID, map[string]any{"lifecycle_status": statusDestroying, "updated_at": nowUTC()}, cond, condArgs...)
	if err != nil {
		return nil, err
	}
	if w, err = requireWorkspace(app.AppDB(), w.ProjectID, w.ID); err != nil || !marked {
		return w, err
	}
	a.closePreviewTunnel(app, w)
	if w.WorkloadID != "" {
		var out map[string]any
		if err := runtimeCall(app, "containers_destroy", map[string]any{
			"workload_id": w.WorkloadID, "delete_volumes": true,
		}, &out); err != nil && !workloadGone(err) {
			_, _ = updateWorkspaceIf(app.AppDB(), w.ID, map[string]any{"lifecycle_status": statusFailed, "last_error": err.Error(), "updated_at": nowUTC()}, `lifecycle_status='destroying'`)
			return nil, err
		}
	}
	a.endWork(app, w, "the workspace was destroyed")
	now := nowUTC()
	destroyed, err := updateWorkspaceIf(app.AppDB(), w.ID, map[string]any{
		"lifecycle_status": statusDestroyed, "activity_status": activityIdle,
		"runtime_status": "destroyed", "destroyed_at": now, "updated_at": now, "last_error": "",
	}, `lifecycle_status!='destroyed'`)
	if err != nil {
		return nil, err
	}
	if destroyed {
		a.syncedAt.Delete(w.ID)
		_ = recordActivity(app.AppDB(), w.ID, w.ProjectID, "workspace.destroyed", actor, "Workspace and volumes permanently destroyed", nil)
		app.EmitWithProject("workspace.destroyed", w.ProjectID, map[string]any{"workspace_id": w.ID})
	}
	return requireWorkspace(app.AppDB(), w.ProjectID, w.ID)
}

// endWork closes the commands and preview of a workspace whose runtime is
// gone; nothing would ever report on them again.
func (a *App) endWork(app *sdk.AppCtx, w *Workspace, reason string) {
	active, _ := listActiveCommands(app.AppDB(), w.ID)
	for _, command := range active {
		_, _ = a.finishCommand(app, command, map[string]any{"status": "cancelled", "error_code": "workspace_gone", "error": reason, "finished_at": nowUTC()})
	}
	if p, err := getPreview(app.AppDB(), w.ID); err == nil && p != nil && (p.Status == "starting" || p.Status == "live") {
		p.Status, p.Error = "stopped", ""
		_ = savePreview(app.AppDB(), p)
	}
}

// trackCreate and trackDestroy note work this process is doing, so the
// workers only pick up what an earlier process left unfinished.
func (a *App) trackCreate(id string) func() {
	a.creating.Store(id, true)
	return func() { a.creating.Delete(id) }
}

func (a *App) trackDestroy(id string) func() {
	if _, busy := a.destroying.LoadOrStore(id, true); busy {
		return func() {}
	}
	return func() { a.destroying.Delete(id) }
}

func inProgress(m *sync.Map, id string) bool {
	_, ok := m.Load(id)
	return ok
}

// How often the reconcile worker (every 5 s) asks the runtime about a
// workspace with nothing running in it. Those with an active command or
// preview are refreshed on every pass.
const (
	idleSyncEvery    = 15 * time.Second
	stoppedSyncEvery = time.Minute
)

func (a *App) syncDue(w *Workspace, inUse bool, now time.Time) bool {
	every := idleSyncEvery
	if inUse {
		every = 0
	} else if w.LifecycleStatus != statusRunning {
		every = stoppedSyncEvery
	}
	if last, ok := a.syncedAt.Load(w.ID); ok && now.Sub(last.(time.Time)) < every {
		return false
	}
	a.syncedAt.Store(w.ID, now)
	return true
}

func (a *App) reconcile(ctx context.Context, app *sdk.AppCtx) error {
	rows, err := listReconcileWorkspaces(app.AppDB())
	if err != nil {
		return err
	}
	inUse, err := workspacesInUse(app.AppDB())
	if err != nil {
		return err
	}
	var errs []error
	if err := a.retireStuckCreates(app, rows); err != nil {
		errs = append(errs, err)
	}
	now := time.Now()
	for _, w := range rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch w.LifecycleStatus {
		case statusProvisioning:
			continue
		case statusDestroying:
			// Workspaces stopped in the middle of this destroy: finish it.
			if !inProgress(&a.destroying, w.ID) {
				if _, err := a.destroyWorkspace(app, Actor{Kind: "system", ID: "workspaces", Label: "Workspaces", ProjectID: w.ProjectID}, w); err != nil {
					errs = append(errs, fmt.Errorf("finish destroying %s: %w", w.ID, err))
				}
			}
			continue
		}
		if !a.syncDue(w, inUse[w.ID], now) {
			continue
		}
		release, ok := a.tryLockWorkspace(w.ID)
		if !ok {
			// Busy with a file copy, start or stop; the next pass gets it.
			a.syncedAt.Delete(w.ID)
			continue
		}
		_, previewErr := a.refreshPreviewLocked(app, w)
		a.failInterruptedStarts(app, w)
		release()
		if previewErr != nil {
			errs = append(errs, previewErr)
		}
		if _, err := a.refreshWorkspace(app, w); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", w.ID, err))
		}
	}
	return errors.Join(errs...)
}

// failInterruptedStarts ends commands that never got an execution because
// Workspaces stopped while starting them. The caller holds the workspace
// lock, which every start in progress also holds.
func (a *App) failInterruptedStarts(app *sdk.AppCtx, w *Workspace) {
	active, _ := listActiveCommands(app.AppDB(), w.ID)
	for _, command := range active {
		if command.ExecutionID == "" {
			_, _ = a.finishCommand(app, command, map[string]any{
				"status": "failed", "error_code": "start_interrupted", "finished_at": nowUTC(),
				"error": "Workspaces restarted while this command was starting",
			})
		}
	}
}

// destroyedHistoryDays is how long the commands and activity of a destroyed
// workspace stay readable.
const destroyedHistoryDays = 90

func (a *App) expire(ctx context.Context, app *sdk.AppCtx) error {
	rows, err := listReconcileWorkspaces(app.AppDB())
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339)
	system := Actor{Kind: "system", ID: "ttl", Label: "TTL policy"}
	var errs []error
	for _, w := range rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if w.LifecycleStatus == statusProvisioning || w.LifecycleStatus == statusDestroying {
			continue // reconcile finishes both
		}
		system.ProjectID = w.ProjectID
		if w.Kind == kindTest && !parseTime(w.ExpiresAt).After(now) {
			// Test workspaces have no retention: expiry destroys them.
			if _, err := a.destroyWorkspaceIf(app, system, w, `expires_at<=? AND `+notGone, stamp); err != nil {
				if !a.settleWithoutContainers(app, system, w, err, true) {
					errs = append(errs, fmt.Errorf("destroy expired test %s: %w", w.ID, err))
				}
			}
			continue
		}
		if w.LifecycleStatus == statusExpired && !parseTime(w.DeleteAt).After(now) {
			if _, err := a.destroyWorkspaceIf(app, system, w, `lifecycle_status='expired' AND delete_at<=?`, stamp); err != nil {
				if !a.settleWithoutContainers(app, system, w, err, true) {
					errs = append(errs, fmt.Errorf("destroy expired %s: %w", w.ID, err))
				}
			}
			continue
		}
		if w.LifecycleStatus != statusExpired && !parseTime(w.ExpiresAt).After(now) {
			release, ok := a.tryLockWorkspace(w.ID)
			if !ok {
				continue // busy; the next pass gets it
			}
			_, err := a.stopWorkspaceLocked(app, system, w, eventExpired)
			release()
			if err != nil && !a.settleWithoutContainers(app, system, w, err, false) {
				errs = append(errs, fmt.Errorf("expire %s: %w", w.ID, err))
			}
		}
	}
	if now.Sub(a.historyPruned) >= time.Hour {
		a.historyPruned = now
		if err := pruneHistory(app.AppDB(), now.AddDate(0, 0, -destroyedHistoryDays)); err != nil {
			errs = append(errs, err)
		}
	}
	if err := a.collectTestCaches(app, now); err != nil && !errors.Is(err, errContainersAbsent) {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// settleWithoutContainers finishes the TTL step for a Docker workspace when
// the Containers app is not installed or not bound (not merely restarting):
// Workspaces cannot reach its container, so it records the workspace as
// expired, or destroyed once retention is over, instead of failing the same
// call every minute. Containers keeps whatever container it still has.
func (a *App) settleWithoutContainers(app *sdk.AppCtx, actor Actor, w *Workspace, err error, destroy bool) bool {
	if !errors.Is(err, errContainersAbsent) {
		return false
	}
	note := "the Containers app is not available, so its container could not be reached"
	updates := map[string]any{"activity_status": activityIdle, "runtime_status": "unknown", "last_error": note, "updated_at": nowUTC()}
	event, summary := "workspace.expired", "Workspace TTL expired; "+note
	if destroy {
		updates["lifecycle_status"], updates["destroyed_at"] = statusDestroyed, nowUTC()
		event, summary = "workspace.destroyed", "Workspace retention ended; "+note
	} else {
		updates["lifecycle_status"] = statusExpired
	}
	if updateWorkspace(app.AppDB(), w.ID, updates) != nil {
		return false
	}
	a.endWork(app, w, note)
	_ = recordActivity(app.AppDB(), w.ID, w.ProjectID, event, actor, summary, nil)
	app.EmitWithProject(event, w.ProjectID, map[string]any{"workspace_id": w.ID})
	return true
}

// workloadTarget is the Instances host a workload runs on; 0 means local Docker.
func workloadTarget(w ContainerWorkload) int64 {
	if w.InstanceID != 0 {
		return w.InstanceID
	}
	return w.HostID
}

func hostLabel(instanceID int64) string {
	if instanceID > 0 {
		return fmt.Sprintf("Instance #%d", instanceID)
	}
	return "Local Docker"
}

// dockerCPU and dockerMemoryMB are the limits Containers enforces; the local
// driver enforces none, so local workspaces store 0.
func dockerCPU(app *sdk.AppCtx, driver string) float64 {
	if driver == driverLocal {
		return 0
	}
	return configFloat(app, "default_cpu", 2)
}

func dockerMemoryMB(app *sdk.AppCtx, driver string) int {
	if driver == driverLocal {
		return 0
	}
	return configInt(app, "default_memory_mb", 4096)
}

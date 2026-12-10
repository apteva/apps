// Compute queues transient jobs for authenticated Apteva apps.
package main

import (
	"context"
	_ "embed"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	_ "modernc.org/sqlite"
)

//go:embed apteva.yaml
var manifestYAML string

type App struct {
	ctx            *sdk.AppCtx
	mu             sync.Mutex
	runs           map[int64]context.CancelFunc
	remoteRuns     map[int64]string
	private        *privateJobs
	managedRunning bool
	lifecycle      context.Context
	stop           context.CancelFunc
	wg             sync.WaitGroup
}

func (a *App) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest([]byte(manifestYAML))
	if err != nil {
		panic("compute: invalid manifest: " + err.Error())
	}
	return *m
}

func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx.AppDB() == nil {
		return errors.New("compute requires a db block")
	}
	if err := markInterrupted(ctx.AppDB(), 0); err != nil {
		return err
	}
	if err := failUnsentPrivate(ctx); err != nil {
		return err
	}
	a.ctx = ctx
	a.private = newPrivateJobs()
	a.runs = make(map[int64]context.CancelFunc)
	a.remoteRuns = make(map[int64]string)
	a.lifecycle, a.stop = context.WithCancel(context.Background())
	return nil
}

func (a *App) OnUnmount(ctx *sdk.AppCtx) error {
	a.mu.Lock()
	a.stop()
	a.mu.Unlock()
	done := make(chan struct{})
	go func() { a.wg.Wait(); close(done) }()
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	select {
	case <-done:
		// A private input cannot outlive this process. Settle it now so that
		// an older release never finds the job queued.
		return failUnsentPrivate(ctx)
	case <-timer.C:
		return errors.New("Compute is still cleaning up jobs; cleanup will resume on restart")
	}
}

func (a *App) Channels() []sdk.ChannelFactory    { return nil }
func (a *App) EventHandlers() []sdk.EventHandler { return nil }
func (a *App) Workers() []sdk.Worker {
	return []sdk.Worker{
		{Name: "dispatcher", Schedule: "@every 1s", Run: a.dispatchTick},
		{Name: "invocation-dispatcher", Schedule: "@every 1s", Run: a.dispatchInvocations},
		{Name: "managed-targets", Schedule: "@every 1s", Run: a.dispatchManagedTargets},
	}
}

func (a *App) HTTPRoutes() []sdk.Route {
	return []sdk.Route{
		{Method: http.MethodGet, Pattern: "/jobs", Handler: a.handleJobs},
		{Pattern: "/jobs/", Handler: a.handleJob},
		{Method: http.MethodGet, Pattern: "/summary", Handler: a.handleSummary},
	}
}

func (a *App) MCPTools() []sdk.Tool {
	text := map[string]any{"type": "string"}
	integer := map[string]any{"type": "integer"}
	id := schemaObject(map[string]any{"id": integer}, "id")
	target := schemaObject(map[string]any{"target": text}, "target")
	return []sdk.Tool{
		{Name: "compute_target_apply", Description: "Apply a managed execution target specification.", Exposure: sdk.ToolExposureAppOnly,
			InputSchema: schemaObject(map[string]any{"spec": map[string]any{"type": "object"}}, "spec"), HandlerCtx: a.toolTargetApply},
		{Name: "compute_target_get", Description: "Read a managed target and its deployment state.", Exposure: sdk.ToolExposureAppOnly,
			InputSchema: target, HandlerCtx: a.toolTargetGet},
		{Name: "compute_target_delete", Description: "Retire a managed target, drain its jobs and remove the owned endpoint.", Exposure: sdk.ToolExposureAppOnly,
			InputSchema: target, HandlerCtx: a.toolTargetDelete},
		{Name: "compute_submit", Description: "Queue a local shell job or invoke a configured execution target.", Exposure: sdk.ToolExposureAppOnly,
			InputSchema: schemaObject(map[string]any{"command": text, "kind": text, "timeout_s": integer, "priority": map[string]any{},
				"owner_ref": text, "resource_class": text, "idempotency_key": text, "cwd": text, "env": map[string]any{"type": "object", "additionalProperties": text},
				"target": text, "input": map[string]any{"type": "object"}, "wait_ms": integer, "private": map[string]any{"type": "boolean"}}), HandlerCtx: a.toolSubmit},
		{Name: "compute_get", Description: "Read a job and its captured output.", Exposure: sdk.ToolExposureAppOnly, InputSchema: id, HandlerCtx: a.toolGet},
		{Name: "compute_list", Description: "List your jobs. Args: status?, owner_app?, resource_class?, pool?, host_id?, before_id?, limit?.", Exposure: sdk.ToolExposureAppOnly,
			InputSchema: schemaObject(map[string]any{"status": text, "owner_app": text, "resource_class": text, "pool": text, "host_id": integer, "before_id": integer, "limit": integer}), HandlerCtx: a.toolList},
		{Name: "compute_cancel", Description: "Request cancellation of a queued or running job.", Exposure: sdk.ToolExposureAppOnly, InputSchema: id, HandlerCtx: a.toolCancel},
	}
}

func boundCaller(callCtx context.Context, app *sdk.AppCtx) (*sdk.Caller, error) {
	caller := sdk.CallerFrom(callCtx)
	if caller == nil || caller.AppInstallID <= 0 || caller.AppName == "" || caller.ProjectID == "" {
		return nil, errors.New("a bound app and an authorized project are required")
	}
	if project := app.CurrentProject(); project != "" && project != caller.ProjectID {
		return nil, errors.New("caller project does not match the Compute installation")
	}
	return caller, nil
}

func (a *App) toolSubmit(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	owner, err := boundCaller(callCtx, app)
	if err != nil {
		return nil, err
	}
	switch strArg(args, "kind") {
	case "invoke":
		return a.toolInvoke(callCtx, app, owner, args, args["private"] == true)
	case "invoke_private":
		// Releases that would save the text reject this kind before saving anything.
		if private, present := args["private"]; present && private != true {
			return nil, errors.New("invoke_private jobs are always private")
		}
		return a.toolInvoke(callCtx, app, owner, args, true)
	}
	if private, present := args["private"]; present && private != false {
		return nil, errors.New("private is available only for invoke jobs")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lifecycle.Err() != nil {
		return nil, errors.New("Compute is shutting down")
	}
	job, created, err := submitJob(app, owner.ProjectID, owner, args)
	if err != nil {
		return nil, err
	}
	if created {
		emitJob(app, "queued", job)
	}
	return map[string]any{"job_id": job.ID, "status": job.Status, "job": job}, nil
}

func (a *App) toolGet(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	owner, err := boundCaller(callCtx, app)
	if err != nil {
		return nil, err
	}
	id := intArg(args["id"], 0)
	if id <= 0 {
		return nil, errors.New("a valid job id is required")
	}
	job, err := getJob(app.AppDB(), owner.ProjectID, id, owner.AppInstallID, true)
	if errors.Is(err, errNotFound) {
		return map[string]any{"found": false, "job": nil}, nil
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"found": true, "job": a.private.attach(job)}, nil
}

func (a *App) toolList(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	owner, err := boundCaller(callCtx, app)
	if err != nil {
		return nil, err
	}
	jobs, err := listJobs(app.AppDB(), owner.ProjectID, JobFilter{
		OwnerInstallID: owner.AppInstallID, Status: strArg(args, "status"), OwnerApp: strArg(args, "owner_app"),
		ResourceClass: strArg(args, "resource_class"), Pool: strArg(args, "pool"), HostID: intArg(args["host_id"], 0),
		BeforeID: intArg(args["before_id"], 0), Limit: limitArg(args["limit"]),
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"jobs": jobs, "count": len(jobs)}, nil
}

func (a *App) toolCancel(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	owner, err := boundCaller(callCtx, app)
	if err != nil {
		return nil, err
	}
	id := intArg(args["id"], 0)
	if id <= 0 {
		return nil, errors.New("a valid job id is required")
	}
	job, err := a.cancelJob(owner.ProjectID, id, owner.AppInstallID)
	if err != nil {
		return nil, err
	}
	return cancellationResponse(job), nil
}

func cancellationResponse(job *ComputeJob) map[string]any {
	return map[string]any{"found": true, "cancellation_requested": true, "cancelled": job.Status == statusCancelled, "job": job}
}

func (a *App) cancelJob(project string, id, owner int64) (*ComputeJob, error) {
	job, changed, err := requestCancellation(a.ctx.AppDB(), project, id, owner)
	if err != nil {
		return job, err
	}
	if changed && job.Status == statusCancelled {
		a.private.drop(id)
		emitJob(a.ctx, "cancelled", job)
	}
	if job.Status == statusCancelling {
		a.mu.Lock()
		cancel := a.runs[id]
		a.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
	return job, nil
}

func (a *App) handleJobs(w http.ResponseWriter, r *http.Request) {
	// The SDK's UI proxy may dispatch a request outside the method-specific route.
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	project, err := projectFromRequest(a.ctx, r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()
	jobs, err := listJobs(a.ctx.AppDB(), project, JobFilter{Status: q.Get("status"), OwnerApp: q.Get("owner_app"),
		ResourceClass: q.Get("resource_class"), Pool: q.Get("pool"), HostID: parseID(q.Get("host_id")),
		BeforeID: parseID(q.Get("before_id")), Limit: limitArg(q.Get("limit"))})
	if err != nil {
		a.httpJobError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs, "count": len(jobs)})
}

func (a *App) handleJob(w http.ResponseWriter, r *http.Request) {
	project, err := projectFromRequest(a.ctx, r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	idPart, action, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/jobs/"), "/")
	id := parseID(idPart)
	if id <= 0 {
		a.httpJobError(w, errNotFound)
		return
	}
	switch {
	case (r.Method == http.MethodGet || r.Method == http.MethodHead) && action == "":
		job, err := getJob(a.ctx.AppDB(), project, id, 0, true)
		if err != nil {
			a.httpJobError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"job": job})
	case r.Method == http.MethodPost && action == "cancel":
		job, err := a.cancelJob(project, id, 0)
		if err != nil {
			a.httpJobError(w, err)
			return
		}
		status := http.StatusOK
		if job.Status == statusCancelling {
			status = http.StatusAccepted
		}
		writeJSON(w, status, cancellationResponse(job))
	default:
		a.httpJobError(w, errNotFound)
	}
}

func (a *App) handleSummary(w http.ResponseWriter, r *http.Request) {
	project, err := projectFromRequest(a.ctx, r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := queueSummary(a.ctx.AppDB(), project)
	if err != nil {
		a.httpJobError(w, err)
		return
	}
	result.Enabled = configBool(a.ctx, "local_enabled", true)
	writeJSON(w, http.StatusOK, result)
}

func (a *App) httpJobError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errNotFound):
		httpErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errAlreadyFinished), errors.Is(err, errUnknownCancellation), errors.Is(err, errWorkerCancellationUnsupported):
		httpErr(w, http.StatusConflict, err.Error())
	default:
		a.ctx.Logger().Warn("Compute request failed", "error", err)
		httpErr(w, http.StatusInternalServerError, "Compute could not load or update this job.")
	}
}

func main() { sdk.Run(&App{}) }

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// ─── HTTP utilities ────────────────────────────────────────────────

func httpJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func httpErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func resolveProjectFromRequest(r *http.Request) (string, error) {
	if env := strings.TrimSpace(os.Getenv("APTEVA_PROJECT_ID")); env != "" {
		return env, nil
	}
	if v := strings.TrimSpace(r.URL.Query().Get("project_id")); v != "" {
		return v, nil
	}
	return "", errors.New("project_id required in query string when install scope=global")
}

func dbFor(ctx *sdk.AppCtx) *sql.DB {
	if ctx != nil {
		return ctx.AppDB()
	}
	return nil
}

// ─── HTTP: workflows collection / item ─────────────────────────────

func (a *App) handleHTTPWorkflowsCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.handleHTTPListWorkflows(w, r)
	case http.MethodPost:
		a.handleHTTPCreateWorkflow(w, r)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *App) handleHTTPWorkflowItem(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/workflows/")
	parts := strings.SplitN(rest, "/", 2)
	idStr := parts[0]
	id, _ := strconv.ParseInt(idStr, 10, 64)
	if id == 0 {
		httpErr(w, http.StatusBadRequest, "id required")
		return
	}
	if len(parts) == 2 {
		switch parts[1] {
		case "runs":
			if r.Method != http.MethodGet {
				httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			a.handleHTTPWorkflowRuns(w, r, id)
			return
		case "run":
			if r.Method != http.MethodPost {
				httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			a.handleHTTPRunByID(w, r, id)
			return
		case "stages":
			if r.Method != http.MethodGet {
				httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			a.handleHTTPWorkflowStages(w, r, id)
			return
		}
		httpErr(w, http.StatusNotFound, "not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		a.handleHTTPGetWorkflow(w, r, id)
	case http.MethodPatch, http.MethodPut:
		a.handleHTTPUpdateWorkflow(w, r, id)
	case http.MethodDelete:
		a.handleHTTPDeleteWorkflow(w, r, id)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *App) handleHTTPListWorkflows(w http.ResponseWriter, r *http.Request) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()
	out, err := dbListWorkflows(globalCtx.AppDB(), pid, WorkflowFilter{
		Status:      q.Get("status"),
		TriggerKind: q.Get("trigger_kind"),
		Limit:       atoiDefault(q.Get("limit"), 100, 500),
	})
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"workflows": out})
}

func (a *App) handleHTTPCreateWorkflow(w http.ResponseWriter, r *http.Request) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	wf, err := buildAndCreateWorkflow(globalCtx, pid, body)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	globalCtx.WithProject(pid).Emit("workflow.created", map[string]any{"id": wf.ID, "name": wf.Name})
	kickEventTrigger()
	httpJSON(w, map[string]any{"workflow": wf})
}

func (a *App) handleHTTPGetWorkflow(w http.ResponseWriter, r *http.Request, id int64) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	wf, err := dbGetWorkflow(globalCtx.AppDB(), pid, id, "")
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if wf == nil {
		httpErr(w, http.StatusNotFound, "not found")
		return
	}
	httpJSON(w, map[string]any{"workflow": wf})
}

func (a *App) handleHTTPUpdateWorkflow(w http.ResponseWriter, r *http.Request, id int64) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var patch map[string]any
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	wf, err := updateAndRehashWorkflow(globalCtx, pid, id, patch)
	if errors.Is(err, errVersionConflict) {
		httpErr(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	globalCtx.WithProject(pid).Emit("workflow.updated", map[string]any{"id": wf.ID, "name": wf.Name})
	kickEventTrigger()
	httpJSON(w, map[string]any{"workflow": wf})
}

func (a *App) handleHTTPDeleteWorkflow(w http.ResponseWriter, r *http.Request, id int64) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := dbDeleteWorkflow(globalCtx.AppDB(), pid, id); err != nil {
		if errors.Is(err, errActiveRuns) {
			httpErr(w, http.StatusConflict, err.Error())
			return
		}
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	globalCtx.WithProject(pid).Emit("workflow.deleted", map[string]any{"id": id})
	kickEventTrigger()
	httpJSON(w, map[string]any{"deleted": true, "id": id})
}

func (a *App) handleHTTPWorkflowRuns(w http.ResponseWriter, r *http.Request, id int64) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	limit := atoiDefault(r.URL.Query().Get("limit"), 50, 200)
	var stage *string
	if v := r.URL.Query().Get("stage"); v != "" {
		stage = &v
	}
	out, err := dbListRunsForStage(globalCtx.AppDB(), pid, id, stage, limit)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"runs": out})
}

// handleHTTPRunByName is the auto-routed trigger endpoint.
// /api/apps/workflows/wf/<name> hits this handler; the request
// body becomes the workflow's input. Same shape as
// functions /fn/<name>.
func (a *App) handleHTTPRunByName(w http.ResponseWriter, r *http.Request) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/wf/")
	if name == "" || strings.Contains(name, "/") {
		httpErr(w, http.StatusBadRequest, "workflow name required")
		return
	}
	wf, err := dbGetWorkflow(globalCtx.AppDB(), pid, 0, name)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if wf == nil {
		httpErr(w, http.StatusNotFound, "workflow not found")
		return
	}
	a.runAndWrite(w, r, wf)
}

// handleHTTPWorkflowStages returns a workflow's stages plus its
// recent frozen versions (metadata only).
func (a *App) handleHTTPWorkflowStages(w http.ResponseWriter, r *http.Request, id int64) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	wf, err := dbGetWorkflow(globalCtx.AppDB(), pid, id, "")
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if wf == nil {
		httpErr(w, http.StatusNotFound, "workflow not found")
		return
	}
	stages, err := dbListStages(globalCtx.AppDB(), pid, id, "")
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	versions, err := dbListVersions(globalCtx.AppDB(), id, 50)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"stages": stages, "versions": versions})
}

// handleHTTPStages lists every stage in the project (GET /stages).
func (a *App) handleHTTPStages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	stages, err := dbListStages(globalCtx.AppDB(), pid, 0, r.URL.Query().Get("stage"))
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"stages": stages})
}

func (a *App) handleHTTPRunByID(w http.ResponseWriter, r *http.Request, id int64) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	wf, err := dbGetWorkflow(globalCtx.AppDB(), pid, id, "")
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if wf == nil {
		httpErr(w, http.StatusNotFound, "workflow not found")
		return
	}
	a.runAndWrite(w, r, wf)
}

func (a *App) runAndWrite(w http.ResponseWriter, r *http.Request, wf *Workflow) {
	input, err := decodeBody(w, r)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httpErr(w, http.StatusRequestEntityTooLarge, "workflow input exceeds 1 MiB")
		} else {
			httpErr(w, http.StatusBadRequest, "cannot read workflow input")
		}
		return
	}
	pid := wf.ProjectID
	runWf, opts, err := resolveRunTarget(globalCtx.AppDB(), wf, r.URL.Query().Get("stage"), "http")
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	run, err := RunWorkflow(r.Context(), globalCtx, pid, runWf, input, opts)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Apteva-Workflow-Run", strconv.FormatInt(run.ID, 10))
	w.Header().Set("X-Apteva-Workflow-Status", run.Status)
	if run.Status != "completed" {
		w.WriteHeader(http.StatusInternalServerError)
	}
	httpJSON(w, map[string]any{"run": run})
}

// ─── HTTP: runs collection / item ──────────────────────────────────

func (a *App) handleHTTPRunsCollection(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	httpErr(w, http.StatusBadRequest, "use /workflows/<id>/runs to list runs")
}

func (a *App) handleHTTPRunItem(w http.ResponseWriter, r *http.Request) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/runs/"), "/"), "/")
	id, _ := strconv.ParseInt(parts[0], 10, 64)
	if id == 0 {
		httpErr(w, http.StatusBadRequest, "run_id required")
		return
	}
	if len(parts) == 2 {
		switch parts[1] {
		case "replay":
			if r.Method != http.MethodPost {
				httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			var body struct {
				FromStep string `json:"from_step"`
			}
			if r.Body != nil {
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
					httpErr(w, http.StatusBadRequest, "invalid replay request")
					return
				}
			}
			run, err := replayWorkflowRun(r.Context(), globalCtx.WithProject(pid), pid, id, body.FromStep)
			if err != nil {
				httpErr(w, http.StatusBadRequest, err.Error())
				return
			}
			httpJSON(w, map[string]any{"run": run})
			return
		case "cancel":
			if r.Method != http.MethodPost {
				httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			requested, err := requestRunCancellation(globalCtx.AppDB(), pid, id)
			if err != nil {
				httpErr(w, http.StatusBadRequest, err.Error())
				return
			}
			globalCtx.WithProject(pid).Emit("workflow.run.cancelled", map[string]any{"run_id": id})
			httpJSON(w, map[string]any{"status": "cancelling", "cancellation_requested": requested, "run_id": id})
			return
		default:
			httpErr(w, http.StatusNotFound, "not found")
			return
		}
	}
	if len(parts) != 1 || r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	run, err := dbGetRun(globalCtx.AppDB(), pid, id)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if run == nil {
		httpErr(w, http.StatusNotFound, "not found")
		return
	}
	run.Steps, _ = dbListStepExecutions(globalCtx.AppDB(), id)
	httpJSON(w, map[string]any{"run": run})
}

// decodeBody reads the request body as JSON; falls back to wrapping
// non-JSON in {"raw":"<text>"} so workflows can still see it.
// Same shape as functions/handlers.go.
func decodeBody(w http.ResponseWriter, r *http.Request) (any, error) {
	if r.Body == nil {
		return nil, nil
	}
	defer r.Body.Close()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil || len(body) == 0 {
		return nil, err
	}
	var parsed any
	if json.Unmarshal(body, &parsed) == nil {
		return parsed, nil
	}
	return map[string]any{"raw": string(body)}, nil
}

// ─── MCP tool handlers ─────────────────────────────────────────────

func (a *App) toolCreate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	wf, err := buildAndCreateWorkflow(ctx, pid, args)
	if err != nil {
		return nil, err
	}
	if ctx != nil {
		ctx.WithProject(pid).Emit("workflow.created", map[string]any{"id": wf.ID, "name": wf.Name})
	}
	kickEventTrigger()
	return map[string]any{"workflow": wf}, nil
}

func (a *App) toolUpdate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id, err := resolveWorkflowID(ctx, pid, args)
	if err != nil {
		return nil, err
	}
	wf, err := updateAndRehashWorkflow(ctx, pid, id, args)
	if err != nil {
		return nil, err
	}
	if ctx != nil {
		ctx.WithProject(pid).Emit("workflow.updated", map[string]any{"id": wf.ID, "name": wf.Name})
	}
	kickEventTrigger()
	return map[string]any{"workflow": wf}, nil
}

func (a *App) toolDelete(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id, err := resolveWorkflowID(ctx, pid, args)
	if err != nil {
		return nil, err
	}
	if err := dbDeleteWorkflow(dbFor(ctx), pid, id); err != nil {
		return nil, err
	}
	if ctx != nil {
		ctx.WithProject(pid).Emit("workflow.deleted", map[string]any{"id": id})
	}
	kickEventTrigger()
	return map[string]any{"deleted": true, "id": id}, nil
}

func (a *App) toolList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	out, err := dbListWorkflows(dbFor(ctx), pid, WorkflowFilter{
		Status:      strArg(args, "status"),
		TriggerKind: strArg(args, "trigger_kind"),
		Limit:       intArg(args, "limit", 100),
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"workflows": out, "count": len(out)}, nil
}

func (a *App) toolGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	wf, err := dbGetWorkflow(dbFor(ctx), pid, int64Arg(args, "id"), strArg(args, "name"))
	if err != nil {
		return nil, err
	}
	if wf == nil {
		return map[string]any{"workflow": nil, "found": false}, nil
	}
	stages, err := dbListStagesForWorkflow(dbFor(ctx), wf.ID)
	if err != nil {
		return nil, err
	}
	versions, err := dbListVersions(dbFor(ctx), wf.ID, 50)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"workflow": wf, "found": true, "stages": stages, "versions": versions}
	if v := intArg(args, "version", 0); v > 0 {
		ver, err := dbGetVersion(dbFor(ctx), wf.ID, v)
		if err != nil {
			return nil, err
		}
		if ver == nil {
			return nil, fmt.Errorf("workflow %q has no version %d", wf.Name, v)
		}
		out["version"] = ver
	}
	return out, nil
}

func (a *App) toolRun(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return a.toolRunContext(context.Background(), ctx, args)
}
func (a *App) toolRunContext(parent context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	wf, err := dbGetWorkflow(dbFor(ctx), pid, int64Arg(args, "id"), strArg(args, "name"))
	if err != nil {
		return nil, err
	}
	if wf == nil {
		return nil, errors.New("workflow not found")
	}
	runWf, opts, err := resolveRunTarget(dbFor(ctx), wf, strArg(args, "stage"), "manual")
	if err != nil {
		return nil, err
	}
	run, err := RunWorkflow(parent, ctx, pid, runWf, args["input"], opts)
	if err != nil {
		return nil, err
	}
	return map[string]any{"run": run}, nil
}

func (a *App) toolRuns(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id, err := resolveWorkflowID(ctx, pid, args)
	if err != nil {
		return nil, err
	}
	var stage *string
	if v := strArg(args, "stage"); v != "" {
		stage = &v
	}
	out, err := dbListRunsForStage(dbFor(ctx), pid, id, stage, intArg(args, "limit", 50))
	if err != nil {
		return nil, err
	}
	return map[string]any{"runs": out}, nil
}

func (a *App) toolRunStatus(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "run_id")
	if id == 0 {
		return nil, errors.New("run_id required")
	}
	run, err := dbGetRun(dbFor(ctx), pid, id)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, errors.New("run not found")
	}
	run.Steps, _ = dbListStepExecutions(dbFor(ctx), id)
	return map[string]any{"run": run}, nil
}

func (a *App) toolReplay(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return a.toolReplayContext(context.Background(), ctx, args)
}
func (a *App) toolReplayContext(parent context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "run_id")
	if id == 0 {
		return nil, errors.New("run_id required")
	}
	run, err := replayWorkflowRun(parent, ctx, pid, id, strArg(args, "from_step"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"run": run}, nil
}

func replayWorkflowRun(runCtx context.Context, ctx *sdk.AppCtx, pid string, id int64, fromStep string) (*Run, error) {
	prev, err := dbGetRun(dbFor(ctx), pid, id)
	if err != nil {
		return nil, err
	}
	if prev == nil {
		return nil, errors.New("run not found")
	}
	wf, err := dbGetWorkflow(dbFor(ctx), pid, prev.WorkflowID, "")
	if err != nil {
		return nil, err
	}
	if wf == nil {
		return nil, errors.New("workflow no longer exists")
	}

	switch prev.Status {
	case "completed", "failed", "cancelled":
	default:
		return nil, errors.New("cannot replay an active run")
	}
	var input any
	// At the legacy byte cap even syntactically valid JSON (e.g. a
	// shortened number) cannot be distinguished from truncated data.
	if len(prev.InputJSON) >= maxInputJSON || prev.InputJSON != "" && json.Unmarshal([]byte(prev.InputJSON), &input) != nil {
		return nil, errors.New("cannot replay incomplete input, submit a new run with the full input")
	}
	v, err := dbGetVersion(dbFor(ctx), wf.ID, prev.WorkflowVersion)
	if err != nil {
		return nil, err
	}
	if v == nil || hashSource([]byte(v.Source)) != v.SourceHash {
		return nil, fmt.Errorf("cannot replay: original version %d unavailable or inconsistent", prev.WorkflowVersion)
	}
	if wf, err = stagedWorkflow(wf, v); err != nil {
		return nil, err
	}
	opts := runOptions{triggerKind: "manual", fromStep: fromStep}
	if prev.Stage != "" {
		var vars map[string]any
		if json.Unmarshal([]byte(prev.StageVarsJSON), &vars) != nil || vars == nil {
			return nil, errors.New("cannot replay incomplete stage variables")
		}
		opts.stage = &runStage{Name: prev.Stage, Vars: vars}
	}
	if fromStep != "" {
		opts.priorOutputs, err = replayPrefix(dbFor(ctx), id, wf.Definition, fromStep)
		if err != nil {
			return nil, err
		}
	}
	run, err := RunWorkflow(runCtx, ctx, pid, wf, input, opts)
	if err != nil {
		return nil, err
	}
	return run, nil
}

// Only a complete, unambiguous prefix can be restored from legacy traces.
// Reject branch jumps, repeated visits and truncated outputs before starting.
func replayPrefix(db *sql.DB, id int64, def *WorkflowDef, target string) (map[string]any, error) {
	idx := def.stepIndex(target)
	if idx < 0 {
		return nil, fmt.Errorf("from_step %q not found", target)
	}
	rows, err := dbListStepExecutions(db, id)
	if err != nil {
		return nil, err
	}
	visits := 0
	for _, row := range rows {
		if row.StepID == target && row.Attempt == 1 {
			visits++
		}
	}
	if visits != 1 {
		return nil, fmt.Errorf("cannot safely replay step %q with %d recorded visits", target, visits)
	}
	outputs := map[string]any{}
	next := 0
	for _, row := range rows {
		if next == idx && row.StepID == target && row.Status != "skipped" && row.Attempt == 1 {
			return outputs, nil
		}
		if next >= idx || row.StepID != def.Steps[next].ID || row.StepKind != def.Steps[next].Kind || row.Status != "ok" || row.Attempt != 1 {
			return nil, errors.New("cannot safely restore a non-linear or incomplete trace, replay from the beginning")
		}
		if row.StepKind != "branch" {
			var out any
			if len(row.OutputJSON) >= maxOutputJSON || json.Unmarshal([]byte(row.OutputJSON), &out) != nil {
				return nil, fmt.Errorf("cannot replay: incomplete output for step %q", row.StepID)
			}
			outputs[row.StepID] = out
		}
		next++
	}
	return nil, errors.New("cannot replay from a step missing from the original trace")
}

func (a *App) toolCancel(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "run_id")
	if id == 0 {
		return nil, errors.New("run_id required")
	}
	requested, err := requestRunCancellation(dbFor(ctx), pid, id)
	if err != nil {
		return nil, err
	}
	if ctx != nil {
		ctx.WithProject(pid).Emit("workflow.run.cancelled", map[string]any{"run_id": id})
	}
	return map[string]any{"status": "cancelling", "cancellation_requested": requested, "run_id": id}, nil
}

func requestRunCancellation(db *sql.DB, pid string, id int64) (bool, error) {
	run, err := dbGetRun(db, pid, id)
	if err != nil {
		return false, err
	}
	if run == nil {
		return false, errors.New("run not found")
	}
	switch run.Status {
	case "completed", "failed", "cancelled":
		return false, fmt.Errorf("run is already %s", run.Status)
	}
	key := runKey{db: db, id: id, project: pid}
	activeRunsMu.Lock()
	defer activeRunsMu.Unlock()
	cancel := activeRuns[key]
	if cancel == nil {
		return false, errors.New("run is no longer active")
	}
	// The runner cannot finalize until we release the registry lock.
	cancel()
	_, err = db.Exec(`UPDATE workflow_runs SET status='cancelling' WHERE id=? AND project_id=? AND status='running'`, id, pid)
	return true, err
}

// ─── Shared create / update plumbing ───────────────────────────────

func buildAndCreateWorkflow(ctx *sdk.AppCtx, pid string, args map[string]any) (*Workflow, error) {
	wf := &Workflow{
		ProjectID:   pid,
		Name:        strArg(args, "name"),
		SourceKind:  strArg(args, "source_kind"),
		Source:      strArg(args, "source"),
		RepoPath:    strArg(args, "repo_path"),
		TriggerKind: strArg(args, "trigger_kind"),
		TriggerJSON: strArg(args, "trigger_json"),
		Status:      strArg(args, "status"),
	}
	if rid := int64Arg(args, "repo_id"); rid != 0 {
		wf.RepoID = &rid
	}
	if wf.SourceKind == "" {
		if wf.Source != "" {
			wf.SourceKind = "inline"
		} else if wf.RepoID != nil {
			wf.SourceKind = "repo"
		}
	}

	bytes, err := preCreateResolveSource(ctx.WithProject(pid), wf)
	if err != nil {
		return nil, err
	}
	wf.SourceHash = hashSource(bytes)
	wf.resolved = bytes

	// Validate the source parses + structural checks pass before
	// committing the row. Catches typos / bad ids at create time
	// instead of at first run.
	def, err := ParseDefinition(bytes)
	if err != nil {
		return nil, err
	}
	if wf.TriggerKind == "" {
		wf.TriggerKind = def.Trigger.Kind
	}
	// Denormalise the parsed trigger so the event-trigger manager
	// (event_trigger.go) can read source / topic / cron straight off
	// the row without re-parsing Source on every reconcile.
	if wf.TriggerJSON == "" {
		if tb, err := json.Marshal(def.Trigger); err == nil {
			wf.TriggerJSON = string(tb)
		}
	}

	return dbCreateWorkflow(dbFor(ctx), pid, wf)
}

func updateAndRehashWorkflow(ctx *sdk.AppCtx, pid string, id int64, patch map[string]any) (*Workflow, error) {
	cur, err := dbGetWorkflow(dbFor(ctx), pid, id, "")
	if err != nil {
		return nil, err
	}
	if cur == nil {
		return nil, errors.New("workflow not found")
	}

	rehash := false
	for _, k := range []string{"source", "source_kind", "repo_id", "repo_path"} {
		if _, has := patch[k]; has {
			rehash = true
			break
		}
	}

	newHash := ""
	var resolved []byte
	if rehash {
		merged := *cur
		if v, ok := patch["source_kind"].(string); ok && v != "" {
			merged.SourceKind = v
		}
		if _, has := patch["source"]; has {
			merged.Source = strArg(patch, "source")
		}
		if rid := int64Arg(patch, "repo_id"); rid != 0 {
			merged.RepoID = &rid
		}
		if v, ok := patch["repo_path"].(string); ok {
			merged.RepoPath = v
		}
		bytes, err := preCreateResolveSource(ctx.WithProject(pid), &merged)
		if err != nil {
			return nil, err
		}
		// Re-parse the *new* source to fail fast on broken updates and
		// refresh the denormalised trigger. Without this, editing an
		// event source/topic in the UI leaves the old SSE lane active.
		def, err := ParseDefinition(bytes)
		if err != nil {
			return nil, err
		}
		triggerJSON, err := json.Marshal(def.Trigger)
		if err != nil {
			return nil, err
		}
		patch["trigger_kind"] = def.Trigger.Kind
		patch["trigger_json"] = string(triggerJSON)
		newHash = hashSource(bytes)
		resolved = bytes
	}

	return dbUpdateWorkflowResolved(dbFor(ctx), pid, id, patch, newHash, resolved)
}

func preCreateResolveSource(ctx *sdk.AppCtx, wf *Workflow) ([]byte, error) {
	if wf.SourceKind == "inline" {
		return []byte(wf.Source), nil
	}
	if wf.RepoID == nil || wf.RepoPath == "" {
		return nil, errors.New("repo_id and repo_path required for repo source")
	}
	if ctx == nil || ctx.PlatformAPI() == nil {
		return []byte("repo://" + wf.RepoPath), nil
	}
	var resp struct {
		Content string `json:"content"`
	}
	if err := ctx.PlatformAPI().CallAppResult("code", "code_read_file", map[string]any{
		"repo_id": *wf.RepoID,
		"path":    wf.RepoPath,
	}, &resp); err != nil {
		return nil, err
	}
	return []byte(resp.Content), nil
}

func resolveWorkflowID(ctx *sdk.AppCtx, pid string, args map[string]any) (int64, error) {
	if id := int64Arg(args, "id"); id != 0 {
		return id, nil
	}
	name := strArg(args, "name")
	if name == "" {
		return 0, errors.New("id or name required")
	}
	wf, err := dbGetWorkflow(dbFor(ctx), pid, 0, name)
	if err != nil {
		return 0, err
	}
	if wf == nil {
		return 0, errors.New("workflow not found")
	}
	return wf.ID, nil
}

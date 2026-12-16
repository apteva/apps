package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	maxStepVisits = 1024
	runTimeout    = 15 * time.Minute
)

// runOptions controls one synchronous run. fromStep skips ahead in
// the step list (used by replay); skipped steps are recorded with
// status="skipped" rather than re-executed, which keeps the
// per-run audit trail complete.
type runOptions struct {
	priorOutputs map[string]any
	fromStep     string // skip step ids until reaching this one (empty = start at first step)
	triggerKind  string
	// stage, when set, marks a staged run: the workflow passed in
	// already carries the stage's frozen version; the stage name and
	// vars are recorded on the run and exposed as {{ stage.* }}.
	stage *runStage
}

// runStage is the stage identity a run executes under.
type runStage struct {
	Name string
	Vars map[string]any
}

// RunWorkflow executes a workflow synchronously. All step
// outputs and the final run state are persisted; the returned Run
// has its Steps slice populated for the caller to inspect / serve
// back to the agent / dashboard.
//
// Errors from individual steps don't propagate as Go errors — they
// land on the run row's Status/Error fields. Only setup errors
// (definition parse, DB write fail) come back here.
func RunWorkflow(ctx context.Context, app *sdk.AppCtx, pid string, w *Workflow, input any, opts runOptions) (*Run, error) {
	if w == nil {
		return nil, errors.New("workflow required")
	}
	if w.Status != "" && w.Status != "active" {
		return nil, fmt.Errorf("workflow %q is %s", w.Name, w.Status)
	}

	if pid == "" || w.ProjectID != "" && w.ProjectID != pid {
		return nil, errors.New("workflow project mismatch")
	}
	app = app.WithProject(pid)
	ctx, stop := context.WithTimeout(ctx, runTimeout)
	defer stop()

	// Event lanes share Workflow pointers across concurrent deliveries.
	// Keep the parsed definition on a per-run copy to avoid racing on
	// w.Definition, and resolve repo-backed sources before parsing.
	runWorkflow := *w
	if runWorkflow.Definition == nil {
		source, err := resolveWorkflowSource(ctx, app, &runWorkflow)
		if err != nil {
			return nil, fmt.Errorf("resolve definition: %w", err)
		}
		def, err := ParseDefinition(source)
		if err != nil {
			return nil, fmt.Errorf("parse definition: %w", err)
		}
		runWorkflow.Definition = def
	}
	w = &runWorkflow
	if opts.fromStep != "" && w.Definition.stepIndex(opts.fromStep) < 0 {
		return nil, fmt.Errorf("from_step %q not found", opts.fromStep)
	}

	// Per-workflow concurrency cap. Stops a runaway trigger from
	// fork-bombing one workflow into 1000 parallel invocations.
	sem := semForWorkflow(w.ID)
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-sem }()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	inputJSON := mustJSON(input)
	if input != nil && inputJSON == "" {
		return nil, errors.New("input is not valid JSON")
	}
	now := time.Now().UTC()

	// Insert the run row up-front so observers see "running" while
	// we're walking steps. The status flips at the end.
	runRow := &Run{
		WorkflowID:      w.ID,
		WorkflowName:    w.Name,
		WorkflowVersion: w.Version,
		TriggerKind:     opts.triggerKind,
		InputJSON:       truncate(inputJSON, maxInputJSON),
		Status:          "running",
		StartedAt:       now.Format(time.RFC3339Nano),
	}
	var stageCtx map[string]any
	if opts.stage != nil {
		vars := opts.stage.Vars
		if vars == nil {
			vars = map[string]any{}
		}
		runRow.Stage = opts.stage.Name
		runRow.StageVarsJSON = mustJSON(vars)
		stageCtx = map[string]any{
			"name":    opts.stage.Name,
			"vars":    vars,
			"version": float64(w.Version),
		}
	}
	runID, err := dbInsertRun(app.AppDB(), pid, runRow)
	if err != nil {
		return nil, fmt.Errorf("insert run: %w", err)
	}
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	key := runKey{db: app.AppDB(), id: runID, project: pid}
	activeRunsMu.Lock()
	activeRuns[key] = cancelRun
	activeRunsMu.Unlock()
	unregister := sync.OnceFunc(func() { unregisterActiveRun(key) })
	defer unregister()

	// Publish only after the row is visible and cancellation is registered.
	startedEvent := map[string]any{"run_id": runID, "workflow_id": w.ID, "name": w.Name, "version": w.Version}
	if opts.stage != nil {
		startedEvent["stage"] = opts.stage.Name
	}
	app.Emit("workflow.run.started", startedEvent)

	tctx := TemplateContext{
		Input: input,
		Steps: map[string]any{},
		Env:   readEnv(),
		Now:   now.Format(time.RFC3339),
		Stage: stageCtx,
	}

	for id, output := range opts.priorOutputs {
		tctx.Steps[id] = output
	}

	// Walk the steps. The next-index logic supports goto / on_error
	// jumps without recursion — keeps stack depth bounded regardless
	// of workflow size.
	finalStatus, finalErr := "completed", ""
	idx := 0
	if opts.fromStep != "" {
		idx = w.Definition.stepIndex(opts.fromStep)
		for _, step := range w.Definition.Steps[:idx] {
			if runCtx.Err() != nil {
				break
			}
			if _, err := dbInsertStepExecution(app.AppDB(), runID, &StepExecution{
				StepID: step.ID, StepKind: step.Kind, Attempt: 1,
				StartedAt: time.Now().UTC().Format(time.RFC3339Nano), Status: "skipped",
			}); err != nil {
				finalStatus, finalErr = "failed", "record skipped step: "+err.Error()
				break
			}
		}
	}

	for visits := 0; finalStatus == "completed" && idx < len(w.Definition.Steps); visits++ {
		if visits >= maxStepVisits {
			finalStatus = "failed"
			finalErr = fmt.Sprintf("workflow exceeded %d step visits, check for a cycle", maxStepVisits)
			break
		}
		if runCtx.Err() != nil {
			break
		}
		step := &w.Definition.Steps[idx]
		if err := dbUpdateRunState(app.AppDB(), pid, runID, "running", step.ID, "", false); err != nil {
			finalStatus, finalErr = "failed", err.Error()
			break
		}
		emitStepLifecycle(app, "workflow.step.started", runID, w, step, 1, "running", "")

		// Branches don't consume retry budget and don't go through
		// runStep — they decide control flow only.
		if step.Kind == "branch" {
			started := time.Now()
			next, branchErr := runBranchStep(w, step, tctx, idx)
			result := stepResult{Status: "ok", Output: map[string]any{"taken": next.idx, "exit": next.exit, "fail": next.fail}}
			if branchErr != nil {
				result.Status, result.Error = "error", branchErr.Error()
			}
			if err := recordStep(app, runID, step, 1, nil, result, started); err != nil {
				result.Status, result.Error = "error", err.Error()
			}
			emitStepLifecycle(app, "workflow.step.completed", runID, w, step, 1, result.Status, result.Error)
			if result.Status == "error" {
				finalStatus, finalErr = "failed", result.Error
				break
			}
			if next.exit {
				if next.fail {
					finalStatus = "failed"
					finalErr = next.message
				}
				break
			}
			idx = next.idx
			continue
		}

		started := time.Now()
		rendered, err := Render(step.Input, tctx)
		field := "input"
		if err == nil && step.Kind == "emit" && rendered == nil {
			rendered, err = Render(step.Data, tctx)
		}
		if err == nil && step.Kind == "function" && step.FunctionStage != "" {
			field = "stage"
			copied := *step
			copied.FunctionStage, err = renderFunctionStage(step.FunctionStage, tctx)
			step = &copied
		}
		if err != nil {
			msg := "render " + field + ": " + err.Error()
			if traceErr := recordStep(app, runID, step, 1, nil, stepResult{Status: "error", Error: msg}, started); traceErr != nil {
				msg += ", " + traceErr.Error()
			}
			emitStepLifecycle(app, "workflow.step.completed", runID, w, step, 1, "error", msg)
			finalStatus, finalErr = "failed", "step "+step.ID+": "+msg
			break
		}

		maxRetries, backoff := retryConfig(step)
		delay := time.Duration(min(backoff, int(runTimeout/time.Second))) * time.Second
		var res stepResult
		var lastAttempt int
	attempts:
		for attempt := 1; attempt <= maxRetries+1; attempt++ {
			if runCtx.Err() != nil {
				break
			}
			lastAttempt = attempt
			if attempt > 1 {
				emitStepLifecycle(app, "workflow.step.started", runID, w, step, attempt, "running", "")
			}
			started := time.Now()
			res = runStep(runCtx, app, step, rendered)
			if err := recordStep(app, runID, step, attempt, rendered, res, started); err != nil {
				finalStatus, finalErr = "failed", err.Error()
				res.Status, res.Error = "error", finalErr
				break
			}
			if res.Status == "ok" || res.noRetry || runCtx.Err() != nil || attempt > maxRetries {
				break
			}
			if delay > 0 {
				select {
				case <-runCtx.Done():
					break attempts
				case <-time.After(delay):
				}
				delay = min(delay*2, runTimeout)
			}
		}
		// A provider may return an ordinary error when cancellation interrupts
		// a call or its backoff. Do not project that interruption as step_failed.
		if runCtx.Err() == context.Canceled && res.Status != "ok" {
			res = stepResult{Status: "cancelled", Error: context.Canceled.Error()}
		} else if lastAttempt == 0 {
			res = stepResult{Status: "timeout", Error: context.DeadlineExceeded.Error()}
		}
		emitStepLifecycle(app, "workflow.step.completed", runID, w, step, max(1, lastAttempt), res.Status, res.Error)
		if runCtx.Err() != nil {
			break
		}

		if finalStatus == "failed" {
			break
		}
		if res.Status != "ok" {
			// step.OnError tells us where to jump (or whether to fail
			// the run with a custom message).
			if step.OnError != nil {
				next, branchErr := jumpTo(w, step.OnError)
				if branchErr != nil {
					finalStatus = "failed"
					finalErr = "step " + step.ID + ": " + branchErr.Error()
					break
				}
				if next.exit {
					if next.fail {
						finalStatus = "failed"
						finalErr = next.message
						if finalErr == "" {
							finalErr = res.Error
						}
					}
					break
				}
				idx = next.idx
				continue
			}
			finalStatus = "failed"
			finalErr = "step " + step.ID + ": " + res.Error
			break
		}

		// Successful step: stash output for downstream templating.
		tctx.Steps[step.ID] = res.Output
		idx++
	}

	// Close cancellation admission before deciding on the terminal state.
	unregister()
	switch runCtx.Err() {
	case context.Canceled:
		finalStatus, finalErr = "cancelled", context.Canceled.Error()
	case context.DeadlineExceeded:
		finalStatus, finalErr = "failed", "workflow deadline exceeded"
	}
	if err := dbUpdateRunState(app.AppDB(), pid, runID, finalStatus, "", finalErr, true); err != nil {
		return nil, fmt.Errorf("finish run: %w", err)
	}
	// Lifecycle event for dashboard / downstream workflows.
	// Use elapsed time for the event independently of SQLite timestamp precision.
	durationMS := time.Since(now).Milliseconds()
	finished := map[string]any{
		"run_id":      runID,
		"workflow_id": w.ID,
		"name":        w.Name,
		"status":      finalStatus,
		"duration_ms": durationMS,
	}
	if opts.stage != nil {
		finished["stage"] = opts.stage.Name
		finished["version"] = w.Version
	}
	app.Emit("workflow.run.finished", finished)

	out, err := dbGetRun(app.AppDB(), pid, runID)
	if err != nil {
		return nil, fmt.Errorf("read final run: %w", err)
	}
	if out == nil {
		return nil, errors.New("finished run no longer exists")
	}
	out.Steps, err = dbListStepExecutions(app.AppDB(), runID)
	if err != nil {
		return nil, fmt.Errorf("read final trace: %w", err)
	}

	return out, nil
}

// ─── Branch control flow ───────────────────────────────────────────

// branchOutcome — where the runner should advance to. Mutually
// exclusive flags: idx is set when we want to jump to a specific
// step; exit is set when we should stop walking (success or
// failure).
type branchOutcome struct {
	idx     int
	exit    bool
	fail    bool
	message string
}

// runBranchStep evaluates a branch's `when`. Truthy → fall through
// to the next step (idx+1). Falsy → take the `else` (jump / end /
// fail). An absent else advances normally.
func runBranchStep(w *Workflow, step *StepDef, ctx TemplateContext, idx int) (branchOutcome, error) {
	matched, err := EvalCondition(step.When, ctx)
	if err != nil {
		return branchOutcome{}, err
	}
	if matched {
		return branchOutcome{idx: idx + 1}, nil
	}
	if step.Else == nil {
		return branchOutcome{idx: idx + 1}, nil
	}
	return jumpTo(w, step.Else)
}

// jumpTo resolves a Goto into a concrete advance/exit. Errors only
// when the target step doesn't exist (caught at validation time
// usually, but we re-check defensively).
func jumpTo(w *Workflow, g *Goto) (branchOutcome, error) {
	if g.End {
		return branchOutcome{exit: true, fail: false, message: g.Message}, nil
	}
	if g.Fail {
		return branchOutcome{exit: true, fail: true, message: g.Message}, nil
	}
	if g.StepID == "" {
		return branchOutcome{}, errors.New("missing transition target")
	}
	target := w.Definition.stepIndex(g.StepID)
	if target < 0 {
		return branchOutcome{}, fmt.Errorf("goto target %q not found", g.StepID)
	}
	return branchOutcome{idx: target}, nil
}

// ─── Step recorders ────────────────────────────────────────────────

// Stop before further side effects if the audit trail cannot be persisted.
func recordStep(app *sdk.AppCtx, runID int64, step *StepDef, attempt int, input any, res stepResult, started time.Time) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	exec := &StepExecution{
		StepID:     step.ID,
		StepKind:   step.Kind,
		Attempt:    attempt,
		StartedAt:  started.UTC().Format(time.RFC3339Nano),
		FinishedAt: now,
		DurationMS: time.Since(started).Milliseconds(),
		Status:     res.Status,
		InputJSON:  mustJSON(input),
		OutputJSON: mustJSON(res.Output),
		Error:      res.Error,
	}
	if _, err := dbInsertStepExecution(app.AppDB(), runID, exec); err != nil {
		return fmt.Errorf("record step %q: %w", step.ID, err)
	}
	return nil
}

// emitStepLifecycle publishes workflow.step.started /
// workflow.step.completed events. Best-effort; the bus is best-
// effort by design (see app-event docs in CLAUDE.md). The
// dashboard panel uses these to animate the running step + paint
// statuses as steps land. attempt + status let consumers
// distinguish first-try from retry.
func emitStepLifecycle(app *sdk.AppCtx, topic string, runID int64, w *Workflow, step *StepDef, attempt int, status, errStr string) {
	if app == nil {
		return
	}
	app.Emit(topic, map[string]any{
		"run_id":      runID,
		"workflow_id": w.ID,
		"name":        w.Name,
		"step_id":     step.ID,
		"step_kind":   step.Kind,
		"attempt":     attempt,
		"status":      status,
		"error":       truncate(errStr, 256),
	})
}

// ─── Misc ──────────────────────────────────────────────────────────

// retryConfig pulls (max, backoff_seconds). Defaults match what
// jobs uses for its dispatcher (max=3, backoff=30) — but workflow
// authors that don't think about retry get max=0 (no retry); the
// inner if-step.Retry-nil keeps the default conservative.
func retryConfig(step *StepDef) (int, int) {
	if step.Retry == nil {
		return 0, 0
	}
	max := step.Retry.Max
	if max < 0 {
		max = 0
	}
	if max > 10 {
		max = 10
	}
	backoff := step.Retry.BackoffSeconds
	if backoff < 0 {
		backoff = 0
	}
	return max, backoff
}

// readEnv copies the spawn environment into a map[string]string for
// templating. Done once per run (TemplateContext.Env is frozen
// thereafter), matching the determinism contract.
func readEnv() map[string]string {
	out := map[string]string{}
	for _, kv := range os.Environ() {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		key := kv[:i]
		if sensitiveWorkflowEnv(key) {
			continue
		}
		out[key] = kv[i+1:]
	}
	return out
}

// Workflow source is user-authored and can send rendered values to arbitrary
// HTTP targets. Never expose process credentials to its template context.
func sensitiveWorkflowEnv(key string) bool {
	upper := strings.ToUpper(key)
	if upper == "APTEVA_APP_CONFIG" || upper == "DATABASE_URL" {
		return true
	}
	for _, marker := range []string{
		"TOKEN", "SECRET", "PASSWORD", "PASSWD", "API_KEY",
		"PRIVATE_KEY", "CREDENTIAL", "COOKIE", "AUTHORIZATION",
	} {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return false
}

// ─── Per-workflow concurrency ──────────────────────────────────────

const wfDefaultConcur = 8

type runKey struct {
	db      *sql.DB
	id      int64
	project string
}

var (
	wfSemsMu     sync.Mutex
	wfSems       = map[int64]chan struct{}{}
	activeRunsMu sync.Mutex
	activeRuns   = map[runKey]context.CancelFunc{}
)

func semForWorkflow(id int64) chan struct{} {
	wfSemsMu.Lock()
	defer wfSemsMu.Unlock()
	if s, ok := wfSems[id]; ok {
		return s
	}
	s := make(chan struct{}, wfDefaultConcur)
	wfSems[id] = s
	return s
}

func unregisterActiveRun(key runKey) {
	activeRunsMu.Lock()
	delete(activeRuns, key)
	activeRunsMu.Unlock()
}

// ─── Source resolution (inline / repo) ─────────────────────────────

// Use the validated snapshot. Only pre-snapshot workflows need a live
// repository read, and only bytes matching their saved hash may run.
func resolveWorkflowSource(ctx context.Context, app *sdk.AppCtx, w *Workflow) ([]byte, error) {
	if w.SourceKind == "inline" {
		return []byte(w.Source), nil
	}
	if w.RepoID == nil || w.RepoPath == "" {
		return nil, errors.New("repo source missing repo_id or repo_path")
	}
	if app == nil {
		return nil, errors.New("repo source requires app context")
	}
	if v, err := dbGetVersion(app.AppDB(), w.ID, w.Version); err != nil {
		return nil, err
	} else if v != nil {
		if hashSource([]byte(v.Source)) != w.SourceHash {
			return nil, errors.New("source snapshot does not match workflow")
		}
		return []byte(v.Source), nil
	}
	if app.PlatformAPI() == nil {
		return nil, errors.New("repo source requires PlatformAPI")
	}
	var resp struct {
		Content string `json:"content"`
	}
	if err := sdk.CallAppResultContext(ctx, app.PlatformAPI(), "code", "code_read_file", map[string]any{
		"repo_id": *w.RepoID,
		"path":    w.RepoPath,
	}, &resp); err != nil {
		return nil, err
	}
	bytes := []byte(resp.Content)
	if hashSource(bytes) != w.SourceHash {
		return nil, errors.New("repository source has changed, update the workflow first")
	}
	return bytes, nil
}

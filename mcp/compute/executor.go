package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	sdk "github.com/apteva/app-sdk"
)

const (
	defaultRunnerImage = "alpine:3.23"
	sandboxUser        = "10000:10000"
)

func (a *App) dispatchTick(ctx context.Context, app *sdk.AppCtx) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() != nil || a.lifecycle.Err() != nil {
		return nil
	}
	db := app.AppDB()
	pending, err := queryJobs(db, `executor='containers' AND status IN ('running','cancelling') ORDER BY id`)
	if err != nil {
		return err
	}
	for _, job := range pending {
		if _, running := a.runs[job.ID]; running {
			continue
		}
		if job.finishStatus == "" {
			if err := markInterrupted(db, job.ID); err != nil {
				return err
			}
		}
		a.launch(app, job, true)
	}
	if !configBool(app, "local_enabled", true) {
		return nil
	}
	limit := configInt(app, "local_max_concurrency", 1, 1, 16)
	for len(a.runs) < limit {
		job, err := claimNextJob(db, limit)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		a.launch(app, job, false)
	}
	return nil
}

// Called with the dispatch lock held. Cancellation is registered before the
// worker starts, and the persisted state independently guards provisioning.
func (a *App) launch(app *sdk.AppCtx, job *ComputeJob, cleanupOnly bool) {
	ctx, cancel := context.WithCancel(a.lifecycle)
	a.runs[job.ID] = cancel
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer func() {
			cancel()
			a.mu.Lock()
			delete(a.runs, job.ID)
			a.mu.Unlock()
		}()
		app := app.WithProject(job.ProjectID)
		if !cleanupOnly {
			result := runJob(ctx, app, job)
			if err := stageResult(app.AppDB(), job.ID, result); err != nil {
				app.Logger().Error("Compute could not record the job outcome", "job", job.ID, "error", err)
				// Attempt cleanup even if persisting its outcome failed. Startup
				// recovery will reconcile the remaining database row.
				_ = cleanupSandbox(app, job)
				return
			}
		}
		if err := cleanupSandbox(app, job); err != nil {
			app.Logger().Warn("Compute sandbox cleanup will retry", "job", job.ID, "error", err)
			return
		}
		finished, err := finishJob(app.AppDB(), job.ID)
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				app.Logger().Error("Compute could not finalize job", "job", job.ID, "error", err)
			}
			return
		}
		topic := finished.Status
		if topic == statusOK {
			topic = "completed"
		}
		emitJob(app, topic, finished)
	}()
}

func runJob(ctx context.Context, app *sdk.AppCtx, job *ComputeJob) jobResult {
	if ctx.Err() != nil {
		return stoppedResult(ctx)
	}
	db := app.AppDB()
	name := fmt.Sprintf("compute-%s-%d", os.Getenv("APTEVA_INSTALL_ID"), job.ID)
	proceed, err := recordWorkloadName(db, job.ID, name)
	if err != nil {
		return jobResult{status: statusFailed, message: "Could not record sandbox provisioning."}
	}
	if !proceed {
		return jobResult{status: statusFailed, message: "Job stopped before provisioning."}
	}
	job.workloadName = name
	// Let the bounded provisioning call return the workload identity even
	// when a cancellation arrives. No user command runs during provisioning.
	provisionCtx, stop := context.WithTimeout(context.Background(), 90*time.Second)
	defer stop()
	var made struct {
		Workload workload `json:"workload"`
	}
	image := strings.TrimSpace(app.Config()["runner_image"])
	if image == "" {
		image = defaultRunnerImage
	}
	args := map[string]any{
		"name": name, "idempotency_key": name, "image": image, "use_local": true,
		"hardened": true, "network_mode": "none", "read_only_rootfs": true, "user": sandboxUser, "pids_limit": 64,
		"resources": map[string]any{"cpu": 1, "memory_mb": 512}, "restart_policy": "no", "pull_policy": "missing", "disable_health_check": true,
		"working_directory": "/tmp", "command": []string{"/bin/sh", "-c", "exec sleep \"$1\"", "compute", strconv.Itoa(job.TimeoutSeconds + 180)},
	}
	if err := containerCall(provisionCtx, app, "containers_run", args, &made); err != nil || made.Workload.ID == "" {
		return jobResult{status: statusFailed, message: "Could not start the isolated Containers workload. Check that the runner image and local Docker host are available."}
	}
	job.workloadID = made.Workload.ID
	if err := recordWorkloadID(db, job.ID, job.workloadID); err != nil {
		return jobResult{status: statusFailed, message: "Could not record the isolated workload."}
	}
	input, err := loadInput(db, job.ID)
	if err != nil || ctx.Err() != nil {
		return jobResult{status: statusFailed, message: "Job stopped before command launch."}
	}
	return executeJob(ctx, app, job, input)
}

type workload struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type execution struct {
	Status    string `json:"status"`
	ExitCode  *int   `json:"exit_code"`
	ErrorCode string `json:"error_code"`
}

func executeJob(parent context.Context, app *sdk.AppCtx, job *ComputeJob, input jobInput) jobResult {
	ctx, cancel := context.WithTimeout(parent, time.Duration(job.TimeoutSeconds)*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return stoppedResult(ctx)
	}
	cwd := input.CWD
	if cwd == "" {
		cwd = "/tmp"
	}
	var started struct {
		ID string `json:"execution_id"`
	}
	err := containerCall(ctx, app, "containers_exec_start", map[string]any{
		"workload_id": job.workloadID, "argv": []string{"/bin/sh", "-c", input.Command},
		"working_directory": cwd, "env": input.Env, "timeout_s": job.TimeoutSeconds, "idempotency_key": job.workloadName,
	}, &started)
	if ctx.Err() != nil {
		return stoppedResult(ctx)
	}
	if err != nil || started.ID == "" {
		return jobResult{status: statusFailed, message: "Containers could not start the command."}
	}
	emitJob(app, "started", job)
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return stoppedResult(ctx)
		case <-ticker.C:
			var state struct {
				Execution execution `json:"execution"`
			}
			err := containerCall(ctx, app, "containers_exec_get", map[string]any{"execution_id": started.ID}, &state)
			if ctx.Err() != nil {
				return stoppedResult(ctx)
			}
			if err != nil || state.Execution.Status == "" {
				failures++
				if failures >= 3 {
					return jobResult{status: statusFailed, message: "Could not determine the command's status."}
				}
				continue
			}
			failures = 0
			switch state.Execution.Status {
			case "succeeded", "failed", "cancelled":
				return executionResult(ctx, app, started.ID, state.Execution, input.Env)
			}
		}
	}
}

func stoppedResult(ctx context.Context) jobResult {
	message := "Compute stopped before the job finished."
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		message = "Job timed out."
	}
	return jobResult{status: statusFailed, message: message}
}

func executionResult(ctx context.Context, app *sdk.AppCtx, id string, state execution, env map[string]string) jobResult {
	result := jobResult{status: statusOK, exitCode: state.ExitCode}
	switch state.Status {
	case "failed":
		result.status, result.message = statusFailed, "Command failed."
		if state.ErrorCode == "timeout" {
			result.message = "Job timed out."
		}
	case "cancelled":
		result.status, result.message = statusFailed, "Containers stopped the command."
	}
	var reply struct {
		Logs      string `json:"logs"`
		Truncated bool   `json:"output_truncated"`
	}
	logCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := containerCall(logCtx, app, "containers_exec_logs", map[string]any{"execution_id": id, "tail": 2000}, &reply); err != nil {
		result.truncated = true
		return result
	}
	// Keep submitted environment values out of the dashboard even when the
	// command prints them. Logs can still contain other application data.
	secrets := make([]string, 0, len(env))
	for _, value := range env {
		if value != "" {
			secrets = append(secrets, value)
		}
	}
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	pairs := make([]string, 0, 2*len(secrets))
	for _, value := range secrets {
		pairs = append(pairs, value, "[redacted]")
	}
	output := strings.NewReplacer(pairs...).Replace(reply.Logs)
	limit := configInt(app, "max_output_bytes", 1048576, 1, 1048576)
	result.truncated = reply.Truncated || len(output) > limit
	if len(output) > limit {
		for limit > 0 && !utf8.RuneStart(output[limit]) {
			limit--
		}
		output = output[:limit]
	}
	result.output = output
	return result
}

func cleanupSandbox(app *sdk.AppCtx, job *ComputeJob) error {
	if job.workloadName == "" && job.workloadID == "" {
		return nil
	}
	ctx, stop := context.WithTimeout(context.Background(), 7*time.Second)
	defer stop()
	id := job.workloadID
	if id == "" {
		var err error
		id, err = findSandbox(ctx, app, job.workloadName)
		if err != nil || id == "" {
			return err
		}
	}
	var reply struct {
		Destroyed bool `json:"destroyed"`
	}
	if err := containerCall(ctx, app, "containers_destroy", map[string]any{"workload_id": id, "delete_volumes": true}, &reply); err == nil && reply.Destroyed {
		return nil
	}
	id, err := findSandbox(ctx, app, job.workloadName)
	if err != nil {
		return err
	}
	if id == "" {
		return nil
	}
	return errors.New("Containers has not confirmed the workload was destroyed")
}

func findSandbox(ctx context.Context, app *sdk.AppCtx, name string) (string, error) {
	const pageSize = 100
	for offset := 0; ; offset += pageSize {
		var reply struct {
			Workloads []workload `json:"workloads"`
		}
		if err := containerCall(ctx, app, "containers_list", map[string]any{"limit": pageSize, "offset": offset}, &reply); err != nil {
			return "", err
		}
		for _, work := range reply.Workloads {
			if work.Name == name {
				return work.ID, nil
			}
		}
		if len(reply.Workloads) < pageSize {
			return "", nil
		}
	}
}

func containerCall(ctx context.Context, app *sdk.AppCtx, tool string, args map[string]any, out any) error {
	return sdk.CallAppResultContext(ctx, app.PlatformAPI(), "containers", tool, args, out)
}

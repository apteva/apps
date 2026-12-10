package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

const testProject = "proj-compute-test"

var testOwner = &sdk.Caller{ProjectID: testProject, AppInstallID: 7, AppName: "media"}

func newTestApp(t *testing.T, cfg map[string]string, call containerMock) (*App, *sdk.AppCtx, *tk.EmitRecorder) {
	t.Helper()
	t.Setenv("APTEVA_INSTALL_ID", "91")
	recorder := tk.NewEmitRecorder()
	opt := []tk.Option{tk.WithProjectID(testProject), tk.WithConfig(cfg), tk.WithEmitter(recorder)}
	if call != nil {
		opt = append(opt, tk.WithPlatform(mockPlatform{call: call}))
	}
	ctx := tk.NewAppCtx(t, "apteva.yaml", opt...)
	a := &App{}
	if err := a.OnMount(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.OnUnmount(ctx); err != nil {
			t.Error(err)
		}
	})
	return a, ctx, recorder
}

func submit(t *testing.T, a *App, ctx *sdk.AppCtx, args map[string]any) *ComputeJob {
	t.Helper()
	if args["command"] == nil {
		args["command"] = "printf hello"
	}
	result, err := a.toolSubmit(sdk.WithCaller(t.Context(), testOwner), ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	return result.(map[string]any)["job"].(*ComputeJob)
}

func launched(t *testing.T, a *App, ctx *sdk.AppCtx) {
	t.Helper()
	if err := a.dispatchTick(t.Context(), ctx); err != nil {
		t.Fatal(err)
	}
}

func waitStatus(t *testing.T, ctx *sdk.AppCtx, id int64, status string) *ComputeJob {
	t.Helper()
	return await(t, func() (*ComputeJob, bool) {
		job, err := getJob(ctx.AppDB(), testProject, id, 0, true)
		if err != nil {
			t.Fatal(err)
		}
		return job, job.Status == status
	})
}

func await[T any](t *testing.T, test func() (T, bool)) T {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		value, ok := test()
		if ok {
			return value
		}
		if time.Now().After(deadline) {
			t.Fatalf("condition not met; last value: %+v", value)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestManifestAndHTTPAccess(t *testing.T) {
	a, _, _ := newTestApp(t, nil, nil)
	m := a.Manifest()
	if m.Version != "0.8.0" || m.Runtime.Source == nil || m.Runtime.Source.Ref != "compute/v0.8.0" || m.Runtime.ActivationStrategy != "exclusive" || m.Runtime.DatabaseUpgrade != "backward_compatible" || len(m.Provides.UIPanels) != 1 || len(m.Requires.Apps) != 1 {
		t.Fatalf("invalid release wiring: %+v", m)
	}
	for _, tool := range m.Provides.MCPTools {
		if tool.Exposure != sdk.ToolExposureAppOnly {
			t.Errorf("public tool: %s", tool.Name)
		}
	}
	for _, tool := range a.MCPTools() {
		if tool.Exposure != sdk.ToolExposureAppOnly {
			t.Errorf("public tool handler: %s", tool.Name)
		}
	}
	for _, route := range a.HTTPRoutes() {
		if route.Pattern == "/jobs" && route.Method != http.MethodGet {
			t.Fatalf("write method on jobs: %s", route.Method)
		}
	}
}

func TestCallerOwnershipAndPrivateInputs(t *testing.T) {
	a, ctx, _ := newTestApp(t, nil, nil)
	args := map[string]any{"command": "printf private-script", "cwd": "/tmp", "env": map[string]any{"EXAMPLE": "private-value"}, "owner_app": "spoofed"}
	if _, err := a.toolSubmit(t.Context(), ctx, args); err == nil {
		t.Fatal("unbound caller submitted a job")
	}
	job := submit(t, a, ctx, args)
	var oldCommand, oldEnv string
	if err := ctx.AppDB().QueryRow(`SELECT command, env_json FROM compute_jobs WHERE id=?`, job.ID).Scan(&oldCommand, &oldEnv); err != nil || oldCommand != "" || oldEnv != "{}" || job.Executor != "containers" {
		t.Fatalf("legacy dispatcher can see the new execution payload: %v", err)
	}
	if job.OwnerApp != testOwner.AppName {
		t.Fatalf("owner is %q", job.OwnerApp)
	}
	for _, check := range []struct {
		handler http.HandlerFunc
		path    string
	}{
		{a.handleJobs, "/jobs"}, {a.handleSummary, "/summary"}, {a.handleJob, "/jobs/1"},
	} {
		reply := request(check.handler, http.MethodGet, check.path, testProject)
		if reply.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", check.path, reply.Code, reply.Body)
		}
		for _, value := range []string{"private-script", "private-value", `"env"`, `"cwd"`} {
			if strings.Contains(reply.Body.String(), value) {
				t.Errorf("%s returned %q", check.path, value)
			}
		}
	}
	other := sdk.WithCaller(t.Context(), &sdk.Caller{ProjectID: testProject, AppInstallID: 8, AppName: "media"})
	result, err := a.toolGet(other, ctx, map[string]any{"id": job.ID})
	if err != nil || result.(map[string]any)["found"] != false {
		t.Fatalf("other install read a job: %v %v", result, err)
	}
	if _, err := a.toolCancel(other, ctx, map[string]any{"id": job.ID}); !errors.Is(err, errNotFound) {
		t.Fatalf("other install cancel: %v", err)
	}
	mismatched := request(a.handleSummary, http.MethodGet, "/summary?project_id=other", testProject)
	if mismatched.Code != http.StatusBadRequest {
		t.Fatalf("mismatched scope: %d", mismatched.Code)
	}
}

func TestIdempotentSubmitPublishesOneEvent(t *testing.T) {
	a, ctx, recorder := newTestApp(t, nil, nil)
	args := map[string]any{"idempotency_key": "retry"}
	first := submit(t, a, ctx, args)
	if _, err := a.cancelJob(testProject, first.ID, 0); err != nil {
		t.Fatal(err)
	}
	if second := submit(t, a, ctx, args); second.ID != first.ID || second.Status != statusCancelled {
		t.Fatalf("retry: %+v", second)
	}
	if events := recorder.EventsByTopic("compute.queued"); len(events) != 1 {
		t.Fatalf("queue events: %+v", events)
	}
	other := sdk.WithCaller(t.Context(), &sdk.Caller{ProjectID: testProject, AppInstallID: 8, AppName: "media"})
	result, err := a.toolSubmit(other, ctx, args)
	if err != nil || result.(map[string]any)["job_id"] == first.ID {
		t.Fatalf("owners share idempotency keys: %v %v", result, err)
	}
}

func TestRejectUnavailablePlacementAndInvalidInputs(t *testing.T) {
	a, ctx, _ := newTestApp(t, map[string]string{"instances_enabled": "true"}, nil)
	for _, invalid := range []map[string]any{
		{"host_id": 1}, {"host_id": -1}, {"host_id": 1.25}, {"pool": "remote"}, {"timeout_s": 86401}, {"timeout_s": 1.5},
		{"env": map[string]any{"APTEVA_APP_TOKEN": "value"}}, {"env": map[string]any{"VALUE": false}}, {"cwd": "relative"},
	} {
		invalid["command"] = "printf harmless"
		if _, err := a.toolSubmit(sdk.WithCaller(t.Context(), testOwner), ctx, invalid); err == nil {
			t.Errorf("accepted %v", invalid)
		}
	}
	ctx.Config()["local_enabled"] = "false"
	if _, err := a.toolSubmit(sdk.WithCaller(t.Context(), testOwner), ctx, map[string]any{"command": "printf harmless"}); err == nil {
		t.Fatal("accepted with local executor disabled")
	}
}

func TestPriorityAndBoundedDispatchWithIsolatedRuntime(t *testing.T) {
	opened := make(chan map[string]any, 5)
	wait := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(wait) }) }
	a, ctx, _ := newTestApp(t, nil, func(_ context.Context, tool string, args map[string]any, out any) error {
		switch tool {
		case "containers_run":
			opened <- args
			<-wait
			return mockJSON(out, `{"workload":{"id":"sandbox-1"}}`)
		case "containers_exec_start":
			if _, ok := args["env"].(map[string]string)["EXAMPLE"]; !ok {
				t.Error("environment lost before execution")
			}
			return mockJSON(out, `{"execution_id":"command-1"}`)
		case "containers_exec_get":
			return mockJSON(out, `{"execution":{"status":"succeeded","exit_code":0}}`)
		case "containers_exec_logs":
			return mockJSON(out, `{"logs":"hello example-secret"}`)
		case "containers_destroy":
			return mockJSON(out, `{"destroyed":true}`)
		default:
			return errors.New(tool)
		}
	})
	t.Cleanup(release)
	low := submit(t, a, ctx, map[string]any{"priority": "heavy"})
	high := submit(t, a, ctx, map[string]any{"priority": "high", "env": map[string]any{"EXAMPLE": "example-secret"}})
	for range 12 {
		launched(t, a, ctx)
	}
	var spec map[string]any
	select {
	case spec = <-opened:
	case <-time.After(4 * time.Second):
		t.Fatal("no sandbox start")
	}
	if spec["name"] != "compute-91-2" || spec["hardened"] != true || spec["network_mode"] != "none" || spec["user"] != sandboxUser || spec["use_local"] != true || spec["env"] != nil || spec["volumes"] != nil {
		t.Fatalf("unsafe or wrong sandbox: %v", spec)
	}
	waitStatus(t, ctx, low.ID, statusQueued)
	release()
	got := waitStatus(t, ctx, high.ID, statusOK)
	if got.Output != "hello [redacted]" || got.ExitCode == nil || *got.ExitCode != 0 {
		t.Fatalf("result: %+v", got)
	}
	var inputCount int
	if err := ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM compute_job_inputs WHERE job_id=?`, high.ID).Scan(&inputCount); err != nil || inputCount != 0 {
		t.Fatalf("execution inputs still stored: %d, %v", inputCount, err)
	}
	list := request(a.handleJobs, http.MethodGet, "/jobs", testProject)
	if strings.Contains(list.Body.String(), "hello") {
		t.Fatal("list returned captured output")
	}
}

func TestCancelWhileProvisioningNeverStartsCommand(t *testing.T) {
	started := make(chan struct{})
	ready := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(ready) }) }
	a, ctx, recorder := newTestApp(t, nil, func(_ context.Context, tool string, _ map[string]any, out any) error {
		switch tool {
		case "containers_run":
			close(started)
			<-ready
			return mockJSON(out, `{"workload":{"id":"sandbox-1"}}`)
		case "containers_destroy":
			return mockJSON(out, `{"destroyed":true}`)
		case "containers_exec_start":
			t.Error("command ran after accepted cancellation")
		}
		return errors.New(tool)
	})
	t.Cleanup(release)
	job := submit(t, a, ctx, map[string]any{})
	launched(t, a, ctx)
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("provisioning never started")
	}
	reply := request(a.handleJob, http.MethodPost, "/jobs/1/cancel", testProject)
	if reply.Code != http.StatusAccepted || !strings.Contains(reply.Body.String(), `"cancelled":false`) {
		t.Fatalf("cancel: %d %s", reply.Code, reply.Body)
	}
	if len(recorder.EventsByTopic("compute.cancelled")) != 0 {
		t.Fatal("cancelled event emitted before cleanup")
	}
	release()
	waitStatus(t, ctx, job.ID, statusCancelled)
	if _, ok := recorder.WaitForTopic("compute.cancelled", time.Second); !ok {
		t.Fatal("missing cancellation event")
	}
	if repeated := request(a.handleJob, http.MethodPost, "/jobs/1/cancel", testProject); repeated.Code != http.StatusOK {
		t.Fatalf("repeated cancellation: %d", repeated.Code)
	}
	if len(recorder.EventsByTopic("compute.cancelled")) != 1 {
		t.Fatal("duplicate cancellation event")
	}
}

func TestMissingTerminalAndQueuedCancellation(t *testing.T) {
	a, ctx, _ := newTestApp(t, nil, nil)
	if reply := request(a.handleJob, http.MethodPost, "/jobs/99/cancel", testProject); reply.Code != http.StatusNotFound {
		t.Fatalf("missing job: %d", reply.Code)
	}
	submit(t, a, ctx, map[string]any{})
	if reply := request(a.handleJob, http.MethodPost, "/jobs/1/cancel", testProject); reply.Code != http.StatusOK || !strings.Contains(reply.Body.String(), `"cancelled":true`) {
		t.Fatalf("queued cancellation: %d %s", reply.Code, reply.Body)
	}
	if _, err := claimNextJob(ctx.AppDB(), 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("cancelled job still claimable: %v", err)
	}
	job := submit(t, a, ctx, map[string]any{})
	if _, err := ctx.AppDB().Exec(`UPDATE compute_jobs SET status='ok' WHERE id=?`, job.ID); err != nil {
		t.Fatal(err)
	}
	if reply := request(a.handleJob, http.MethodPost, "/jobs/2/cancel", testProject); reply.Code != http.StatusConflict {
		t.Fatalf("completed job: %d", reply.Code)
	}
}

func TestDeadlineCleansSandbox(t *testing.T) {
	a, ctx, _ := newTestApp(t, nil, func(callCtx context.Context, tool string, args map[string]any, out any) error {
		switch tool {
		case "containers_run":
			return mockJSON(out, `{"workload":{"id":"sandbox-timeout"}}`)
		case "containers_exec_start":
			if args["timeout_s"] != 1 {
				t.Error("runtime deadline missing")
			}
			return mockJSON(out, `{"execution_id":"slow"}`)
		case "containers_exec_get":
			<-callCtx.Done()
			return callCtx.Err()
		case "containers_destroy":
			return mockJSON(out, `{"destroyed":true}`)
		default:
			return errors.New(tool)
		}
	})
	job := submit(t, a, ctx, map[string]any{"timeout_s": 1})
	launched(t, a, ctx)
	if got := waitStatus(t, ctx, job.ID, statusFailed); got.Error != "Job timed out." {
		t.Fatalf("timeout: %+v", got)
	}
}

func TestRestartReconcilesAndRetriesCleanup(t *testing.T) {
	attempts := make(chan string, 5)
	var count int
	a, ctx, _ := newTestApp(t, nil, func(_ context.Context, tool string, args map[string]any, out any) error {
		switch tool {
		case "containers_list":
			return mockJSON(out, `{"workloads":[{"id":"sandbox-left","name":"compute-91-1"}]}`)
		case "containers_destroy":
			count++
			attempts <- args["workload_id"].(string)
			if count == 1 {
				return errors.New("temporary error")
			}
			return mockJSON(out, `{"destroyed":true}`)
		default:
			t.Errorf("restarted active job instead of cleaning up: %s", tool)
			return errors.New(tool)
		}
	})
	job := submit(t, a, ctx, map[string]any{})
	if _, err := claimNextJob(ctx.AppDB(), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := recordWorkloadName(ctx.AppDB(), job.ID, "compute-91-1"); err != nil {
		t.Fatal(err)
	}
	cancelling := submit(t, a, ctx, map[string]any{})
	if _, err := claimNextJob(ctx.AppDB(), 2); err != nil {
		t.Fatal(err)
	}
	if _, err := a.cancelJob(testProject, cancelling.ID, 0); err != nil {
		t.Fatal(err)
	}
	restarted := &App{}
	if err := restarted.OnMount(ctx); err != nil {
		t.Fatal(err)
	}
	defer restarted.OnUnmount(ctx)
	launched(t, restarted, ctx)
	waitStatus(t, ctx, cancelling.ID, statusCancelled)
	await(t, func() (int, bool) {
		restarted.mu.Lock()
		defer restarted.mu.Unlock()
		return len(restarted.runs), len(restarted.runs) == 0
	})
	if got := waitStatus(t, ctx, job.ID, statusRunning); got.finishStatus != statusFailed {
		t.Fatalf("outcome not staged: %+v", got)
	}
	launched(t, restarted, ctx)
	if got := waitStatus(t, ctx, job.ID, statusFailed); !strings.Contains(got.Error, "restarted") {
		t.Fatalf("restart: %+v", got)
	}
	if len(attempts) != 2 {
		t.Fatalf("cleanup attempts: %d", len(attempts))
	}
}

func TestMigrationScrubsAndPreservesLegacyHistory(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, filename := range []string{"migrations/001_init.sql", "migrations/002_isolated_execution.sql", "migrations/003_runpod.sql", "migrations/004_worker_routes.sql", "migrations/005_managed_targets.sql", "migrations/006_direct_invocations.sql", "migrations/007_managed_target_name_reuse.sql", "migrations/008_private_jobs.sql"} {
		data, err := os.ReadFile(filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(data)); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(filename, "001_") {
			_, err := db.Exec(`INSERT INTO compute_jobs(project_id,command,env_json,status,output) VALUES (?, 'legacy', '{"KEY":"value"}', 'queued', ''), (?, 'legacy', '{}', 'ok', 'old output')`, testProject, testProject)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	queued, err := getJob(db, testProject, 1, 0, true)
	if err != nil || queued.Status != statusFailed {
		t.Fatalf("legacy active job: %+v %v", queued, err)
	}
	history, err := getJob(db, testProject, 2, 0, true)
	if err != nil || history.Status != statusOK || history.Output != "old output" {
		t.Fatalf("legacy history: %+v %v", history, err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM compute_jobs WHERE command!='' OR env_json!='{}'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("legacy inputs were retained: %d %v", count, err)
	}
}

func request(handler http.HandlerFunc, method, path, project string) *httptest.ResponseRecorder {
	reply := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("X-Apteva-Project-ID", project)
	handler(reply, req)
	return reply
}

type containerMock func(context.Context, string, map[string]any, any) error

type mockPlatform struct {
	tk.BasePlatformClient
	call containerMock
}

func (m mockPlatform) CallAppResultContext(ctx context.Context, app, tool string, args map[string]any, out any) error {
	if app != "containers" || args["_project_id"] != testProject {
		return errors.New("executor call missing project or Containers target")
	}
	return m.call(ctx, tool, args, out)
}

func mockJSON(out any, value string) error { return json.Unmarshal([]byte(value), out) }

func (m mockPlatform) CallAppContext(context.Context, string, string, map[string]any) (json.RawMessage, error) {
	return nil, errors.New("unexpected raw app call")
}

func (m mockPlatform) CallAppBatchContext(context.Context, string, []sdk.AppCall, sdk.AppBatchOptions) ([]sdk.AppCallResult, error) {
	return nil, errors.New("unexpected app batch")
}

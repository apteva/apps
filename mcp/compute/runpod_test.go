package main

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

const runpodConfig = `[{"name":"text-inference","executor":"runpod","connection_id":41,"endpoint_id":"gpu-a","allowed_apps":["media"],"max_in_flight":1,"queue_timeout_s":60}]`

type runpodTestPlatform struct {
	mockPlatform
	sdk.RuntimeClient
	catalog []sdk.RuntimeCatalogIntegrationTool
	project string
	execute func(context.Context, int64, string, map[string]any) (*sdk.ExecuteResult, error)
}

func (p runpodTestPlatform) WhoAmI() (*sdk.InstallIdentity, error) {
	return &sdk.InstallIdentity{Bindings: map[string]any{"runpod": map[string]any{"ids": []any{float64(41), float64(42)}}}}, nil
}

func (p runpodTestPlatform) GetConnection(id int64) (*sdk.PlatformConnection, error) {
	return &sdk.PlatformConnection{ID: id, AppSlug: "runpod", ProjectID: p.project}, nil
}

func (p runpodTestPlatform) ExecuteIntegrationToolContext(ctx context.Context, id int64, tool string, args map[string]any) (*sdk.ExecuteResult, error) {
	return p.execute(ctx, id, tool, args)
}

func (p runpodTestPlatform) ListRuntimeCatalogIntegrationTools(slug string) ([]sdk.RuntimeCatalogIntegrationTool, error) {
	if slug != runpodExecutor {
		return nil, errors.New("unexpected integration catalog")
	}
	return p.catalog, nil
}

func runpodReply(code int, data string) (*sdk.ExecuteResult, error) {
	return &sdk.ExecuteResult{Success: code >= 200 && code < 300, Status: code, Data: json.RawMessage(data)}, nil
}

func newRunPodTestApp(t *testing.T, cfg map[string]string, platform runpodTestPlatform) (*App, *sdk.AppCtx, *tk.EmitRecorder) {
	t.Helper()
	if cfg == nil {
		cfg = map[string]string{}
	}
	if cfg["targets"] == "" {
		cfg["targets"] = runpodConfig
	}
	if platform.project == "" {
		platform.project = testProject
	}
	rec := tk.NewEmitRecorder()
	app := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProject), tk.WithConfig(cfg), tk.WithPlatform(platform), tk.WithEmitter(rec))
	a := &App{}
	if err := a.OnMount(app); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.OnUnmount(app); err != nil {
			t.Error(err)
		}
	})
	return a, app, rec
}

func invokeArgs(key string) map[string]any {
	return map[string]any{"kind": "invoke", "target": "text-inference", "input": map[string]any{"prompt": "hello"}, "idempotency_key": key}
}

func submitInvoke(t *testing.T, a *App, app *sdk.AppCtx, args map[string]any) *ComputeJob {
	t.Helper()
	data, err := a.toolSubmit(sdk.WithCaller(t.Context(), testOwner), app, args)
	if err != nil {
		t.Fatal(err)
	}
	return data.(map[string]any)["job"].(*ComputeJob)
}

func tickInvocations(t *testing.T, a *App, app *sdk.AppCtx) {
	t.Helper()
	if err := a.dispatchInvocations(t.Context(), app); err != nil {
		t.Fatal(err)
	}
	await(t, func() (int, bool) { a.mu.Lock(); defer a.mu.Unlock(); return len(a.remoteRuns), len(a.remoteRuns) == 0 })
}

func TestRunPodRestartResumeAndPinTarget(t *testing.T) {
	var submissions atomic.Int32
	a, app, rec := newRunPodTestApp(t, map[string]string{"local_enabled": "false"}, runpodTestPlatform{execute: func(_ context.Context, id int64, tool string, args map[string]any) (*sdk.ExecuteResult, error) {
		if id != 41 || args["endpointId"] != "gpu-a" || args["_project_id"] != testProject {
			t.Errorf("wrong connection, target, or project: %d %v", id, args)
		}
		switch tool {
		case "run_endpoint_async":
			submissions.Add(1)
			if payload, ok := args["input"].(json.RawMessage); !ok || string(payload) != `{"prompt":"hello"}` {
				t.Errorf("wrong payload: %v", args)
			}
			policy := args["policy"].(map[string]any)
			if policy["executionTimeout"] != 1800000 || policy["lowPriority"] != nil {
				t.Errorf("wrong RunPod policy: %v", policy)
			}
			return runpodReply(200, `{"id":"up-1","status":"IN_QUEUE"}`)
		case "get_job_status":
			if args["jobId"] != "up-1" {
				t.Errorf("wrong upstream ID: %v", args)
			}
			return runpodReply(200, `{"id":"up-1","status":"COMPLETED","output":{"text":"hi"}}`)
		default:
			return nil, errors.New(tool)
		}
	}})
	job := submitInvoke(t, a, app, invokeArgs("stable"))
	await(t, func() (string, bool) {
		got, err := loadInvocation(app.AppDB(), job.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.upstreamID, got.upstreamID == "up-1"
	})
	if err := a.OnUnmount(app); err != nil {
		t.Fatal(err)
	}
	app.Config()["targets"] = `[{"name":"text-inference","executor":"runpod","connection_id":42,"endpoint_id":"gpu-b","allowed_apps":["media"]}]`
	app.Config()["default_timeout_seconds"] = "60"
	restarted := &App{}
	if err := restarted.OnMount(app); err != nil {
		t.Fatal(err)
	}
	defer restarted.OnUnmount(app)
	if again := submitInvoke(t, restarted, app, invokeArgs("stable")); again.ID != job.ID {
		t.Fatalf("replay selected a new target: %+v", again)
	}
	tickInvocations(t, restarted, app)
	result := waitStatus(t, app, job.ID, statusOK)
	if string(result.Result) != `{"text":"hi"}` || submissions.Load() != 1 {
		t.Fatalf("bad recovered result: %+v, submits=%d", result, submissions.Load())
	}
	if len(rec.EventsByTopic("compute.queued")) != 1 || len(rec.EventsByTopic("compute.completed")) != 1 {
		t.Fatalf("unexpected events: %+v", rec.Events())
	}
	list, err := listJobs(app.AppDB(), testProject, JobFilter{Limit: 50})
	if err != nil || len(list) != 1 || list[0].Result != nil {
		t.Fatalf("list returned private body: %+v %v", list, err)
	}
	var private string
	if err := app.AppDB().QueryRow(`SELECT input_json FROM compute_invocations WHERE job_id=?`, job.ID).Scan(&private); err != nil || private != "" {
		t.Fatalf("provider payload still persisted: %q %v", private, err)
	}
}

func TestRunPodLostSubmissionIsNeverReplayed(t *testing.T) {
	var submits atomic.Int32
	a, app, rec := newRunPodTestApp(t, nil, runpodTestPlatform{execute: func(_ context.Context, _ int64, tool string, _ map[string]any) (*sdk.ExecuteResult, error) {
		if tool != "run_endpoint_async" {
			t.Errorf("unexpected provider call %s", tool)
		}
		submits.Add(1)
		return nil, errors.New("connection dropped")
	}})
	job := submitInvoke(t, a, app, invokeArgs("lost"))
	waitStatus(t, app, job.ID, statusSubmissionUnknown)
	if again := submitInvoke(t, a, app, invokeArgs("lost")); again.ID != job.ID {
		t.Fatal("duplicated Compute job")
	}
	other := invokeArgs("lost")
	other["input"] = map[string]any{"prompt": "changed"}
	if _, err := a.toolSubmit(sdk.WithCaller(t.Context(), testOwner), app, other); err == nil {
		t.Fatal("accepted different request with the same key")
	}
	tickInvocations(t, a, app)
	if submits.Load() != 1 || len(rec.EventsByTopic("compute.submission_unknown")) != 1 {
		t.Fatalf("retried unknown submission: %d %+v", submits.Load(), rec.Events())
	}
}

func TestRunPodCapacityDoesNotBlockContainersAndCancellationIsConfirmed(t *testing.T) {
	var cancelAllowed atomic.Bool
	var submits atomic.Int32
	var cancelled atomic.Int32
	container := make(chan struct{}, 1)
	platform := runpodTestPlatform{
		mockPlatform: mockPlatform{call: func(_ context.Context, tool string, _ map[string]any, out any) error {
			switch tool {
			case "containers_run":
				container <- struct{}{}
				return mockJSON(out, `{"workload":{"id":"sandbox-1"}}`)
			case "containers_exec_start":
				return mockJSON(out, `{"execution_id":"command-1"}`)
			case "containers_exec_get":
				return mockJSON(out, `{"execution":{"status":"succeeded","exit_code":0}}`)
			case "containers_exec_logs":
				return mockJSON(out, `{"logs":"hello"}`)
			case "containers_destroy":
				return mockJSON(out, `{"destroyed":true}`)
			default:
				return errors.New(tool)
			}
		}},
		execute: func(_ context.Context, _ int64, tool string, _ map[string]any) (*sdk.ExecuteResult, error) {
			switch tool {
			case "run_endpoint_async":
				submits.Add(1)
				return runpodReply(200, `{"id":"one","status":"IN_QUEUE"}`)
			case "get_job_status":
				return runpodReply(200, `{"id":"one","status":"IN_QUEUE"}`)
			case "cancel_job":
				cancelled.Add(1)
				if cancelAllowed.Load() {
					return runpodReply(200, `{"id":"one","status":"CANCELLED"}`)
				}
				return runpodReply(503, `{}`)
			default:
				return nil, errors.New(tool)
			}
		},
	}
	a, app, rec := newRunPodTestApp(t, nil, platform)
	first := submitInvoke(t, a, app, invokeArgs("first"))
	second := submitInvoke(t, a, app, invokeArgs("second"))
	local := submit(t, a, app, map[string]any{})
	launched(t, a, app)
	select {
	case <-container:
	case <-time.After(5 * time.Second):
		t.Fatal("RunPod blocked local dispatch")
	}
	waitStatus(t, app, local.ID, statusOK)
	waitStatus(t, app, second.ID, statusQueued)
	if submits.Load() != 1 {
		t.Fatalf("exceeded target capacity: %d", submits.Load())
	}
	if _, err := a.cancelJob(testProject, first.ID, 0); err != nil {
		t.Fatal(err)
	}
	tickInvocations(t, a, app)
	waitStatus(t, app, first.ID, statusCancelling)
	if len(rec.EventsByTopic("compute.cancelled")) != 0 || cancelled.Load() == 0 {
		t.Fatal("cancellation emitted before provider confirmed it")
	}
	cancelAllowed.Store(true)
	if _, err := app.AppDB().Exec(`UPDATE compute_invocations SET next_check_ms=0 WHERE job_id=?`, first.ID); err != nil {
		t.Fatal(err)
	}
	tickInvocations(t, a, app)
	waitStatus(t, app, first.ID, statusCancelled)
	tickInvocations(t, a, app)
	if submits.Load() != 2 || len(rec.EventsByTopic("compute.cancelled")) != 1 {
		t.Fatalf("capacity did not reopen: %d %+v", submits.Load(), rec.Events())
	}
}

func TestRunPodTargetAuthorizationAndPrivateInputs(t *testing.T) {
	a, app, _ := newRunPodTestApp(t, nil, runpodTestPlatform{project: "other-project", execute: func(context.Context, int64, string, map[string]any) (*sdk.ExecuteResult, error) {
		t.Error("made an unauthorized provider call")
		return nil, nil
	}})
	if _, err := a.toolSubmit(sdk.WithCaller(t.Context(), testOwner), app, invokeArgs("denied")); err == nil {
		t.Fatal("used a connection from another project")
	}
	if _, err := a.toolSubmit(sdk.WithCaller(t.Context(), &sdk.Caller{AppInstallID: 9, AppName: "unlisted", ProjectID: testProject}), app, invokeArgs("unlisted")); err == nil {
		t.Fatal("used an unauthorized target")
	}
	args := invokeArgs("override")
	args["endpoint_id"] = "unexpected"
	if _, err := a.toolSubmit(sdk.WithCaller(t.Context(), testOwner), app, args); err == nil {
		t.Fatal("accepted caller-supplied routing")
	}
}

func TestRunPodRateLimitAndCompletionRace(t *testing.T) {
	var calls atomic.Int32
	a, app, rec := newRunPodTestApp(t, nil, runpodTestPlatform{execute: func(_ context.Context, _ int64, tool string, _ map[string]any) (*sdk.ExecuteResult, error) {
		switch tool {
		case "run_endpoint_async":
			if calls.Add(1) == 1 {
				return runpodReply(429, `{}`)
			}
			return runpodReply(200, `{"id":"race","status":"IN_QUEUE"}`)
		case "cancel_job":
			return runpodReply(409, `{}`)
		case "get_job_status":
			return runpodReply(200, `{"id":"race","status":"COMPLETED","output":[1,2,3]}`)
		default:
			return nil, errors.New(tool)
		}
	}})
	job := submitInvoke(t, a, app, invokeArgs("rate-limit"))
	await(t, func() (string, bool) {
		got, err := loadInvocation(app.AppDB(), job.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.phase, got.phase == phaseSubmitRetry
	})
	if _, err := app.AppDB().Exec(`UPDATE compute_invocations SET next_check_ms=0 WHERE job_id=?`, job.ID); err != nil {
		t.Fatal(err)
	}
	tickInvocations(t, a, app)
	if job, err := a.cancelJob(testProject, job.ID, 0); err != nil || job.Status != statusCancelling {
		t.Fatalf("cancel: %+v %v", job, err)
	}
	tickInvocations(t, a, app)
	if finished := waitStatus(t, app, job.ID, statusOK); string(finished.Result) != "[1,2,3]" {
		t.Fatalf("completion was lost: %+v", finished)
	}
	if calls.Load() != 2 || len(rec.EventsByTopic("compute.cancelled")) != 0 {
		t.Fatalf("invalid attempt count or cancellation event")
	}
}

func TestRunPodRestartDistinguishesPreparedFromPossiblySent(t *testing.T) {
	var calls atomic.Int32
	a, app, _ := newRunPodTestApp(t, nil, runpodTestPlatform{execute: func(_ context.Context, _ int64, tool string, _ map[string]any) (*sdk.ExecuteResult, error) {
		if tool != "run_endpoint_async" {
			t.Errorf("unexpected provider step: %s", tool)
		}
		calls.Add(1)
		return runpodReply(200, `{"id":"recovered","status":"COMPLETED","output":true}`)
	}})
	target, err := resolveInvokeTarget(app, testOwner, "text-inference")
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := insertInvocation(app, testOwner, target, invokeRequest{Target: target.Name, Input: map[string]any{}, Timeout: 60}, "prepared", "prepared")
	if err != nil {
		t.Fatal(err)
	}
	persisted, err := loadInvocation(app.AppDB(), prepared.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := claimInvocation(app.AppDB(), persisted, time.Now().UnixMilli()); err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if err := a.OnUnmount(app); err != nil {
		t.Fatal(err)
	}
	restarted := &App{}
	if err := restarted.OnMount(app); err != nil {
		t.Fatal(err)
	}
	defer restarted.OnUnmount(app)
	tickInvocations(t, restarted, app)
	waitStatus(t, app, prepared.ID, statusOK)
	possible, err := insertInvocation(app, testOwner, target, invokeRequest{Target: target.Name, Input: map[string]any{}, Timeout: 60}, "sent", "sent")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.AppDB().Exec(`UPDATE compute_jobs SET status='running',phase='submitting' WHERE id=?`, possible.ID); err != nil {
		t.Fatal(err)
	}
	tickInvocations(t, restarted, app)
	waitStatus(t, app, possible.ID, statusSubmissionUnknown)
	if calls.Load() != 1 {
		t.Fatalf("sent %d upstream requests, expected one", calls.Load())
	}
}

func TestRunPodPollErrorsPreserveUpstreamJobUntilDeadline(t *testing.T) {
	for _, tc := range []struct {
		name      string
		completes bool
	}{
		{"503 timeout and 404 followed by completion", true},
		{"repeated 404s through the deadline", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			submissions, polls := 0, 0
			a, app, events := newRunPodTestApp(t, nil, runpodTestPlatform{execute: func(_ context.Context, _ int64, tool string, args map[string]any) (*sdk.ExecuteResult, error) {
				switch tool {
				case "run_endpoint_async":
					submissions++
					return runpodReply(200, `{"id":"original","status":"IN_QUEUE"}`)
				case "get_job_status":
					polls++
					if args["jobId"] != "original" {
						t.Fatalf("polled a different job: %v", args)
					}
					if tc.completes {
						switch polls {
						case 1:
							return runpodReply(503, `{}`)
						case 2:
							return nil, context.DeadlineExceeded
						case 4:
							return runpodReply(200, `{"id":"original","status":"COMPLETED","output":{"ok":true}}`)
						}
					}
					return runpodReply(404, `{}`)
				default:
					return nil, errors.New(tool)
				}
			}})
			target, err := resolveInvokeTarget(app, testOwner, "text-inference")
			if err != nil {
				t.Fatal(err)
			}
			created, err := insertInvocation(app, testOwner, target, invokeRequest{Target: target.Name, Input: map[string]any{}, Timeout: 60}, "regression", "regression")
			if err != nil {
				t.Fatal(err)
			}
			job, err := loadInvocation(app.AppDB(), created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if claimed, err := claimInvocation(app.AppDB(), job, time.Now().UnixMilli()); err != nil || !claimed {
				t.Fatalf("claim=%v: %v", claimed, err)
			}
			if err := a.advanceRunPod(app, job.id, true); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				if err := a.advanceRunPod(app, job.id, false); err != nil {
					t.Fatal(err)
				}
				waitStatus(t, app, job.id, statusRunning)
			}
			want := statusOK
			wantPolls := 4
			if !tc.completes {
				deadline := time.Now().Add(5 * time.Second).UnixMilli()
				if _, err := app.AppDB().Exec(`UPDATE compute_invocations SET upstream_expiry_ms=? WHERE job_id=?`, deadline, job.id); err != nil {
					t.Fatal(err)
				}
				if err := a.advanceRunPod(app, job.id, false); err != nil {
					t.Fatal(err)
				}
				var nextCheck int64
				if err := app.AppDB().QueryRow(`SELECT next_check_ms FROM compute_invocations WHERE job_id=?`, job.id).Scan(&nextCheck); err != nil || nextCheck != deadline {
					t.Fatalf("check=%d, deadline=%d: %v", nextCheck, deadline, err)
				}
				if _, err := app.AppDB().Exec(`UPDATE compute_invocations SET upstream_expiry_ms=? WHERE job_id=?`, time.Now().UnixMilli()-1, job.id); err != nil {
					t.Fatal(err)
				}
				want = statusOutcomeUnknown
			}
			if err := a.advanceRunPod(app, job.id, false); err != nil {
				t.Fatal(err)
			}
			got := waitStatus(t, app, job.id, want)
			if tc.completes && string(got.Result) != `{"ok":true}` {
				t.Fatalf("missing result: %+v", got)
			}
			if !tc.completes && len(events.EventsByTopic("compute.outcome_unknown")) != 1 {
				t.Fatal("expected one outcome_unknown event")
			}
			if submissions != 1 || polls != wantPolls {
				t.Fatalf("submissions=%d polls=%d", submissions, polls)
			}
		})
	}
}

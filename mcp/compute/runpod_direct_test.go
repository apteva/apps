package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const runpodDirectConfig = `[{"name":"qwen-35b-chat","executor":"runpod","mode":"direct","connection_id":41,"endpoint_id":"chat-a","allowed_apps":["media"],"max_in_flight":8}]`
const chatResponse = `{"choices":[{"message":{"role":"assistant","content":"Hello"}}],"usage":{"prompt_tokens":4,"completion_tokens":2,"total_tokens":6}}`

func directChatArgs(key string) map[string]any {
	return map[string]any{
		"kind": "invoke", "target": "qwen-35b-chat", "idempotency_key": key, "timeout_s": 180, "wait_ms": 1000,
		"input": map[string]any{"model": "qwen", "max_tokens": 64, "messages": []any{map[string]any{"role": "user", "content": "Hi"}}},
	}
}

func runpodDirectCatalog() []sdk.RuntimeCatalogIntegrationTool {
	return []sdk.RuntimeCatalogIntegrationTool{{Name: runpodDirectOperation, InputSchema: map[string]any{validatedHostnameCapability: true}}}
}

func TestRunPodDirectPreservesChatResponseAndUsesExecutionDeadline(t *testing.T) {
	var calls atomic.Int32
	a, app, events := newRunPodTestApp(t, map[string]string{"targets": runpodDirectConfig, "local_enabled": "false"}, runpodTestPlatform{
		catalog: runpodDirectCatalog(),
		execute: func(ctx context.Context, id int64, tool string, args map[string]any) (*sdk.ExecuteResult, error) {
			calls.Add(1)
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) < 120*time.Second || time.Until(deadline) > 180*time.Second {
				t.Errorf("direct chat deadline is not the job deadline: %v", deadline)
			}
			messages, _ := args["messages"].([]any)
			if id != 41 || tool != "chat_completion" || args["endpointId"] != "chat-a" || args["_project_id"] != testProject ||
				args["model"] != "qwen" || args["stream"] != false || len(messages) != 1 || args["input"] != nil {
				t.Errorf("unexpected RunPod direct call: %d %s %v", id, tool, args)
			}
			return runpodReply(200, chatResponse)
		},
	})
	job := submitInvoke(t, a, app, directChatArgs("chat-success"))
	if job.Status != statusOK || job.Executor != runpodExecutor || string(job.Result) != chatResponse {
		t.Fatalf("unexpected chat result: %+v", job)
	}
	stored, err := loadInvocation(app.AppDB(), job.ID)
	if err != nil || stored.executor != runpodDirectExecutor || stored.upstreamID != "" || stored.input != "" {
		t.Fatalf("unexpected stored direct route: %+v (%v)", stored, err)
	}
	app.Config()["targets"] = strings.ReplaceAll(runpodDirectConfig, "chat-a", "other-endpoint")
	if again := submitInvoke(t, a, app, directChatArgs("chat-success")); again.ID != job.ID || calls.Load() != 1 {
		t.Fatalf("a retry invoked the repointed route: %+v, calls=%d", again, calls.Load())
	}
	if len(events.EventsByTopic("compute.completed")) != 1 {
		t.Fatalf("unexpected completion events: %+v", events.Events())
	}
}

func TestRunPodDirectRejectsInvalidInputAndMissingOperation(t *testing.T) {
	var calls atomic.Int32
	a, app, _ := newRunPodTestApp(t, map[string]string{"targets": runpodDirectConfig}, runpodTestPlatform{
		execute: func(context.Context, int64, string, map[string]any) (*sdk.ExecuteResult, error) {
			calls.Add(1)
			return runpodReply(200, chatResponse)
		},
	})
	caller := sdk.WithCaller(t.Context(), testOwner)
	for _, key := range []string{"endpointId", "endpoint_id", "_project_id", "_apteva", "stream"} {
		args := directChatArgs("invalid")
		args["input"].(map[string]any)[key] = true
		if _, err := a.toolSubmit(caller, app, args); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("expected input error for %q, got %v", key, err)
		}
	}
	if _, err := a.toolSubmit(caller, app, directChatArgs("missing")); err == nil || !strings.Contains(err.Error(), "chat_completion") {
		t.Fatalf("missing catalog operation did not block submission: %v", err)
	}
	var jobs int
	if err := app.AppDB().QueryRow("SELECT COUNT(*) FROM compute_jobs").Scan(&jobs); err != nil || jobs != 0 || calls.Load() != 0 {
		t.Fatalf("invalid requests left jobs or sent provider calls: jobs=%d calls=%d err=%v", jobs, calls.Load(), err)
	}
}

func TestRunPodDirectRequiresValidatedHostnameCapability(t *testing.T) {
	for name, schema := range map[string]map[string]any{
		"missing":                        nil,
		"unavailable":                    {validatedHostnameCapability: false},
		"old RunPod-specific capability": {"x-apteva-runpod-direct": true},
	} {
		t.Run(name, func(t *testing.T) {
			a, app, _ := newRunPodTestApp(t, map[string]string{"targets": runpodDirectConfig}, runpodTestPlatform{
				catalog: []sdk.RuntimeCatalogIntegrationTool{{Name: runpodDirectOperation, InputSchema: schema}},
			})
			caller := sdk.WithCaller(t.Context(), testOwner)
			if _, err := a.toolSubmit(caller, app, directChatArgs("unsupported")); err == nil || !strings.Contains(err.Error(), "validated hostname templates") {
				t.Fatalf("direct chat was not rejected by capability validation: %v", err)
			}
			var jobs int
			if err := app.AppDB().QueryRow("SELECT COUNT(*) FROM compute_jobs").Scan(&jobs); err != nil || jobs != 0 {
				t.Fatalf("unsupported target left jobs: %d (%v)", jobs, err)
			}
		})
	}
}

func TestRunPodDirectLostResponseIsNeverReplayed(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	var calls atomic.Int32
	a, app, events := newRunPodTestApp(t, map[string]string{"targets": runpodDirectConfig}, runpodTestPlatform{
		catalog: runpodDirectCatalog(),
		execute: func(context.Context, int64, string, map[string]any) (*sdk.ExecuteResult, error) {
			if calls.Add(1) == 1 {
				close(entered)
			}
			<-release
			return nil, context.DeadlineExceeded
		},
	})
	defer unblock()
	args := directChatArgs("lost")
	args["wait_ms"] = 0
	job := submitInvoke(t, a, app, args)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("RunPod direct request did not start")
	}
	if _, err := a.toolCancel(sdk.WithCaller(t.Context(), testOwner), app, map[string]any{"id": job.ID}); !errors.Is(err, errWorkerCancellationUnsupported) {
		t.Fatalf("in-flight chat cancellation should be refused: %v", err)
	}
	unblock()
	tickInvocations(t, a, app)
	waitStatus(t, app, job.ID, statusOutcomeUnknown)
	tickInvocations(t, a, app)
	if again := submitInvoke(t, a, app, args); again.ID != job.ID || calls.Load() != 1 {
		t.Fatalf("ambiguous request was replayed: %+v, calls=%d", again, calls.Load())
	}
	if len(events.EventsByTopic("compute.outcome_unknown")) != 1 || len(events.EventsByTopic("compute.cancelled")) != 0 {
		t.Fatalf("unexpected events: %+v", events.Events())
	}
}

func TestRunPodDirectRestartDoesNotResendArmedJob(t *testing.T) {
	var calls atomic.Int32
	_, app, _ := newRunPodTestApp(t, map[string]string{"targets": runpodDirectConfig}, runpodTestPlatform{
		catalog: runpodDirectCatalog(),
		execute: func(context.Context, int64, string, map[string]any) (*sdk.ExecuteResult, error) {
			calls.Add(1)
			return runpodReply(200, chatResponse)
		},
	})
	db := app.AppDB()
	req := invokeRequest{Target: "qwen-35b-chat", Timeout: 180, Priority: 50, Input: directChatArgs("restart")["input"].(map[string]any)}
	job, err := insertInvocation(app, testOwner, invokeTarget{Name: req.Target, Executor: runpodDirectExecutor,
		ConnectionID: 41, EndpointID: "chat-a", InFlightLimit: 1, QueueTimeout: 60}, req, "", "")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := loadInvocation(db, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := claimInvocation(db, stored, time.Now().UnixMilli()); err != nil || !claimed {
		t.Fatalf("claim: %v (%v)", claimed, err)
	}
	if armed, err := armDirectInvocation(db, job.ID, time.Now().Add(180*time.Second).UnixMilli()); err != nil || !armed {
		t.Fatalf("arm: %v (%v)", armed, err)
	}
	restarted := mountPortableTestApp(t, app)
	tickInvocations(t, restarted, app)
	waitStatus(t, app, job.ID, statusOutcomeUnknown)
	if calls.Load() != 0 {
		t.Fatalf("restart dispatched an already armed chat: %d calls", calls.Load())
	}
}

func TestRunPodDirectSlotsLeaveQueuePollingAvailable(t *testing.T) {
	var directCalls, statusCalls atomic.Int32
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	targets := strings.TrimSuffix(runpodDirectConfig, "]") + "," + strings.TrimPrefix(runpodConfig, "[")
	a, app, _ := newRunPodTestApp(t, map[string]string{"targets": targets}, runpodTestPlatform{
		catalog: runpodDirectCatalog(),
		execute: func(ctx context.Context, _ int64, tool string, args map[string]any) (*sdk.ExecuteResult, error) {
			switch tool {
			case "chat_completion":
				directCalls.Add(1)
				select {
				case <-release:
					return runpodReply(200, chatResponse)
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			case "run_endpoint_async":
				return runpodReply(200, `{"id":"queued-job","status":"IN_QUEUE"}`)
			case "get_job_status":
				if args["jobId"] != "queued-job" {
					t.Errorf("lost queue job identity: %v", args)
				}
				statusCalls.Add(1)
				return runpodReply(200, `{"id":"queued-job","status":"COMPLETED","output":{"text":"queued result"}}`)
			default:
				return nil, errors.New("unexpected RunPod tool " + tool)
			}
		},
	})
	defer unblock()
	queued := submitInvoke(t, a, app, invokeArgs("queue-before-chat"))
	await(t, func() (string, bool) {
		stored, err := loadInvocation(app.AppDB(), queued.ID)
		if err != nil {
			t.Fatal(err)
		}
		return stored.upstreamID, stored.upstreamID == "queued-job"
	})
	for range remoteActions {
		args := directChatArgs("")
		args["wait_ms"] = 0
		submitInvoke(t, a, app, args)
	}
	await(t, func() (int32, bool) {
		started := directCalls.Load()
		return started, started == remoteActions
	})
	if err := a.dispatchInvocations(t.Context(), app); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, app, queued.ID, statusOK)
	if statusCalls.Load() != 1 {
		t.Fatalf("expected one status poll for original job, got %d", statusCalls.Load())
	}
}

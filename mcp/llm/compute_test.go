package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

const computeChat = `{"model":"qwen-35b","messages":[{"role":"user","content":"Hi"}],"max_tokens":12}`
const workerCompletion = `{"id":"worker-1","object":"chat.completion","model":"native","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":2}}`

type modelComputePlatform struct {
	tk.BasePlatformClient
	call func(string, map[string]any) (map[string]any, error)
}

func (*modelComputePlatform) CallAppContext(context.Context, string, string, map[string]any) (json.RawMessage, error) {
	return nil, errors.New("unexpected raw app call")
}
func (*modelComputePlatform) CallAppBatchContext(context.Context, string, []sdk.AppCall, sdk.AppBatchOptions) ([]sdk.AppCallResult, error) {
	return nil, errors.New("unexpected batch call")
}
func (p *modelComputePlatform) WhoAmI() (*sdk.InstallIdentity, error) {
	return &sdk.InstallIdentity{Bindings: map[string]any{"compute": float64(42)}}, nil
}
func (p *modelComputePlatform) CallAppResultContext(_ context.Context, app, tool string, input map[string]any, out any) error {
	if app != "compute" || input["_project_id"] != "proj-test" {
		return errors.New("wrong app or project")
	}
	reply, err := p.call(tool, input)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
func workerReply(status string) map[string]any {
	return map[string]any{"job": map[string]any{"id": 91, "status": status, "can_cancel": status == "queued", "private": true, "result": json.RawMessage(workerCompletion)}}
}
func newComputeFixture(t *testing.T, platform *modelComputePlatform) *gatewayFixture {
	t.Helper()
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("proj-test"), tk.WithPlatform(platform))
	app := &App{}
	if err := app.OnMount(ctx); err != nil {
		t.Fatal(err)
	}
	_, err := dbPublicModelUpsert(ctx.AppDB(), "proj-test", map[string]any{"name": "qwen-35b", "routes": []any{map[string]any{"provider": "compute", "model": "qwen-35b-chat", "worker_model": "native"}}, "input_modalities": []string{"text"}})
	if err != nil {
		t.Fatal(err)
	}
	token, err := createToken(ctx.AppDB(), map[string]any{"project_id": "proj-test", "subject_type": "tenant", "subject_id": "acme", "scopes": []any{"*"}})
	if err != nil {
		t.Fatal(err)
	}
	return &gatewayFixture{t: t, ctx: ctx, app: app, token: token["token"].(string)}
}
func TestComputeModelEntryPoints(t *testing.T) {
	calls := 0
	p := &modelComputePlatform{call: func(tool string, args map[string]any) (map[string]any, error) {
		if tool != "compute_submit" || args["kind"] != "invoke" || args["private"] != true || args["target"] != "qwen-35b-chat" {
			t.Fatalf("unexpected call %s %v", tool, args)
		}
		var input map[string]any
		if err := json.Unmarshal(args["input"].(json.RawMessage), &input); err != nil {
			t.Fatal(err)
		}
		if input["model"] != "native" || input["stream"] != false || input["_llm_request_id"] != nil || input["messages"] == nil {
			t.Fatalf("unexpected input: %v", input)
		}
		calls++
		return workerReply("ok"), nil
	}}
	f := newComputeFixture(t, p)
	for _, tc := range []struct{ path, body string }{{"/v1/chat/completions", computeChat}, {"/v1/responses", `{"model":"qwen-35b","input":"Hi"}`}} {
		w := f.do(http.MethodPost, tc.path, tc.body)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"model":"qwen-35b"`) || !strings.Contains(w.Body.String(), "hello") {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
		ev := f.lastEvent()
		if ev.Provider != "compute" || ev.Model != "compute/qwen-35b-chat" || ev.RequestTokens != 7 || ev.ResponseTokens != 2 {
			t.Fatalf("bad metering: %+v", ev)
		}
	}
	_, err := f.app.toolChatCompleteCtx(t.Context(), f.ctx, map[string]any{"project_id": "proj-test", "model": "qwen-35b", "messages": []any{map[string]any{"role": "user", "content": "Hi"}}})
	if err != nil || calls != 3 {
		t.Fatalf("MCP chat calls=%d err=%v", calls, err)
	}
	for _, tc := range []struct{ path, body string }{{"/v1/chat/completions", `{"model":"qwen-35b","messages":[],"stream":true}`}, {"/v1/embeddings", `{"model":"qwen-35b","input":"Hi"}`}, {"/v1/chat/completions", `{"model":"compute/unregistered","messages":[]}`}} {
		w := f.do(http.MethodPost, tc.path, tc.body)
		if w.Code != 400 || calls != 3 {
			t.Fatalf("expected rejection before submit: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestComputeRestartReconcilesOriginalJob(t *testing.T) {
	for _, loseSubmit := range []bool{false, true} {
		name := "known_job"
		if loseSubmit {
			name = "lost_submit_reply"
		}
		t.Run(name, func(t *testing.T) {
			var key string
			submits, gets := 0, 0
			p := &modelComputePlatform{}
			p.call = func(tool string, args map[string]any) (map[string]any, error) {
				if tool == "compute_submit" {
					submits++
					if key == "" {
						key = args["idempotency_key"].(string)
					} else if key != args["idempotency_key"] {
						t.Fatal("replayed with a new key")
					}
					if loseSubmit && submits == 1 {
						return nil, errors.New("connection lost after acceptance")
					}
					return workerReply("running"), nil
				}
				if tool != "compute_get" || args["id"] != int64(91) {
					t.Fatalf("unexpected %s %v", tool, args)
				}
				gets++
				if !loseSubmit && gets == 1 {
					return nil, errors.New("poll interrupted")
				}
				return workerReply("ok"), nil
			}
			f := newComputeFixture(t, p)
			// Include a real admission reservation and transactional settlement outbox.
			installHooks(t, func(_, tool string, _ map[string]any) (any, error) {
				return map[string]any{"allow": true, "admission_ref": "approved"}, nil
			})
			_, err := f.ctx.AppDB().Exec(`UPDATE api_tokens SET admission_json='{"app":"billing","authorize_tool":"authorize","settle_tool":"settle"}'`)
			if err != nil {
				t.Fatal(err)
			}
			w := f.do(http.MethodPost, "/v1/chat/completions", computeChat)
			if w.Code == 200 || f.lastEvent().Status != "reserved" {
				t.Fatalf("premature settlement: %d %s", w.Code, w.Body.String())
			}
			restarted := &App{}
			if err := restarted.OnMount(f.ctx); err != nil {
				t.Fatal(err)
			}
			for pass := range 3 {
				if loseSubmit && pass == 1 {
					// The prompt went with the old process: nothing is resubmitted
					// and the request stays open until the deadline.
					if f.lastEvent().Status != "reserved" {
						t.Fatal("request was closed before the deadline")
					}
					if _, err := f.ctx.AppDB().Exec(`UPDATE compute_requests SET created_at=created_at-180`); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := f.ctx.AppDB().Exec(`UPDATE compute_requests SET next_check=0`); err != nil {
					t.Fatal(err)
				}
				if err := restarted.recoverCompute(t.Context(), f.ctx); err != nil {
					t.Fatal(err)
				}
			}
			ev := f.lastEvent()
			var outbox, pending int
			if err := f.ctx.AppDB().QueryRow(`SELECT (SELECT COUNT(*) FROM admission_outbox),(SELECT COUNT(*) FROM compute_requests)`).Scan(&outbox, &pending); err != nil {
				t.Fatal(err)
			}
			if loseSubmit {
				if ev.Status != "failed" || ev.ResponseTokens != 0 || submits != 1 || outbox != 1 || pending != 0 || !strings.Contains(string(ev.UsageDetails), `"error":"unknown"`) {
					t.Fatalf("submission calls=%d outbox=%d pending=%d ev=%+v", submits, outbox, pending, ev)
				}
				return
			}
			if ev.Status != "completed" || ev.ResponseTokens != 2 || ev.RequestTokens != 7 || submits != 1 || outbox != 1 || pending != 0 {
				t.Fatalf("submission calls=%d outbox=%d pending=%d ev=%+v", submits, outbox, pending, ev)
			}
		})
	}
}

func TestComputeUnknownOutcomeSuppressesFailover(t *testing.T) {
	calls := 0
	p := &modelComputePlatform{call: func(tool string, args map[string]any) (map[string]any, error) {
		calls++
		if tool != "compute_submit" || args["target"] != "first" {
			t.Fatalf("unexpected failover: %s %v", tool, args)
		}
		return workerReply("submission_unknown"), nil
	}}
	f := newComputeFixture(t, p)
	_, err := dbPublicModelUpsert(f.ctx.AppDB(), "proj-test", map[string]any{"name": "qwen-35b", "routes": []any{map[string]any{"model": "compute/first"}, map[string]any{"model": "compute/second"}}})
	if err != nil {
		t.Fatal(err)
	}
	w := f.do(http.MethodPost, "/v1/chat/completions", computeChat)
	if w.Code != 502 || calls != 1 || f.lastEvent().Status != "failed" {
		t.Fatalf("calls=%d response=%d %s", calls, w.Code, w.Body.String())
	}
}

func TestComputeDisconnectReconcilesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cancelled := false
	p := &modelComputePlatform{call: func(tool string, _ map[string]any) (map[string]any, error) {
		switch tool {
		case "compute_submit":
			cancel()
			return workerReply("queued"), nil
		case "compute_cancel":
			cancelled = true
			return map[string]any{"cancellation_requested": true}, nil
		case "compute_get":
			if cancelled {
				return workerReply("cancelled"), nil
			}
			return workerReply("queued"), nil
		default:
			t.Fatalf("unexpected tool %s", tool)
			return nil, nil
		}
	}}
	f := newComputeFixture(t, p)
	var body map[string]any
	if err := json.Unmarshal([]byte(computeChat), &body); err != nil {
		t.Fatal(err)
	}
	_, err := f.app.executeChatContext(ctx, f.ctx, &TokenIdentity{ProjectID: "proj-test", SubjectType: "tenant", SubjectID: "acme"}, body)
	if !errors.Is(err, context.Canceled) || f.lastEvent().Status != "reserved" {
		t.Fatalf("disconnect: %v", err)
	}
	for range 2 {
		if _, err := f.ctx.AppDB().Exec(`UPDATE compute_requests SET next_check=0`); err != nil {
			t.Fatal(err)
		}
		if err := f.app.recoverCompute(t.Context(), f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if !cancelled || f.lastEvent().Status != "failed" {
		t.Fatal("cancellation was not reconciled")
	}
}

func TestComputeMissingReplyIsUnknown(t *testing.T) {
	for _, viaGet := range []bool{false, true} {
		submits := 0
		p := &modelComputePlatform{call: func(tool string, args map[string]any) (map[string]any, error) {
			if tool == "compute_submit" {
				submits++
				if args["private"] != true {
					t.Error("submission is not private")
				}
				if viaGet {
					return workerReply("running"), nil
				}
			}
			reply := workerReply("ok")
			job := reply["job"].(map[string]any)
			delete(job, "result")
			job["result_available"] = false
			return reply, nil
		}}
		f := newComputeFixture(t, p)
		if _, err := dbPublicModelUpsert(f.ctx.AppDB(), "proj-test", map[string]any{"name": "qwen-35b", "routes": []any{map[string]any{"model": "compute/first"}, map[string]any{"model": "compute/second"}}}); err != nil {
			t.Fatal(err)
		}
		w := f.do(http.MethodPost, "/v1/chat/completions", computeChat)
		ev := f.lastEvent()
		if w.Code != 502 || submits != 1 || ev.Status != "failed" || ev.ResponseTokens != 0 || !strings.Contains(string(ev.UsageDetails), `"error":"unknown"`) {
			t.Fatalf("viaGet=%v submits=%d response=%d %s event=%+v", viaGet, submits, w.Code, w.Body, ev)
		}
	}
}

func TestOldComputeGetsNoMorePrompts(t *testing.T) {
	submits, old := 0, true
	p := &modelComputePlatform{call: func(tool string, _ map[string]any) (map[string]any, error) {
		if tool == "compute_submit" {
			submits++
		}
		reply := workerReply("ok")
		if old {
			delete(reply["job"].(map[string]any), "private")
		}
		return reply, nil
	}}
	f := newComputeFixture(t, p)
	if w := f.do(http.MethodPost, "/v1/chat/completions", computeChat); w.Code != 200 {
		t.Fatalf("first request: %d %s", w.Code, w.Body)
	}
	for range 2 {
		w := f.do(http.MethodPost, "/v1/chat/completions", computeChat)
		if w.Code == 200 || submits != 1 || f.lastEvent().Status != "failed" {
			t.Fatalf("submits=%d response=%d %s", submits, w.Code, w.Body)
		}
	}
	old = false
	f.app = &App{}
	if err := f.app.OnMount(f.ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if w := f.do(http.MethodPost, "/v1/chat/completions", computeChat); w.Code != 200 {
			t.Fatalf("after restart: %d %s", w.Code, w.Body)
		}
	}
	if submits != 3 {
		t.Fatalf("submits=%d", submits)
	}
}

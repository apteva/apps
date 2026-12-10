package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
func (p *modelComputePlatform) CallAppResultContext(ctx context.Context, app, tool string, input map[string]any, out any) error {
	if app != "compute" || input["_project_id"] != "proj-test" {
		return errors.New("wrong app or project")
	}
	reply, err := p.call(tool, input)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil { // the reply to an abandoned call is lost
		return err
	}
	raw, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
func workerReply(status string) map[string]any {
	return map[string]any{"job": map[string]any{"id": 91, "status": status, "private": true, "result": json.RawMessage(workerCompletion)}}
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

// hookComputeBilling puts the fixture's token behind a billing app and
// returns a reader for the queued settlements.
func hookComputeBilling(t *testing.T, f *gatewayFixture) func() []map[string]any {
	t.Helper()
	installHooks(t, func(_, _ string, _ map[string]any) (any, error) {
		return map[string]any{"allow": true, "admission_ref": "approved"}, nil
	})
	if _, err := f.ctx.AppDB().Exec(`UPDATE api_tokens SET admission_json='{"app":"billing","authorize_tool":"authorize","settle_tool":"settle"}'`); err != nil {
		t.Fatal(err)
	}
	return func() []map[string]any {
		t.Helper()
		rows, err := f.ctx.AppDB().Query(`SELECT payload_json FROM admission_outbox`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []map[string]any
		for rows.Next() {
			var raw string
			if err := rows.Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(raw), &payload); err != nil {
				t.Fatal(err)
			}
			out = append(out, payload)
		}
		return out
	}
}

func assertUnbilled(t *testing.T, f *gatewayFixture, settlements []map[string]any, code string) {
	t.Helper()
	var open int
	if err := f.ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM compute_requests`).Scan(&open); err != nil {
		t.Fatal(err)
	}
	ev := f.lastEvent()
	if open != 0 || ev.Status != "failed" || ev.ResponseTokens != 0 || !strings.Contains(string(ev.UsageDetails), `"error":"`+code+`"`) {
		t.Fatalf("open=%d event=%+v details=%s", open, ev, ev.UsageDetails)
	}
	if len(settlements) != 1 || settlements[0]["status"] != "failed" || settlements[0]["quantity"] != float64(0) || settlements[0]["output_tokens"] != float64(0) {
		t.Fatalf("settlements = %v", settlements)
	}
}

func TestComputeRetriesWhileCustomerWaits(t *testing.T) {
	var keys []any
	gets := 0
	p := &modelComputePlatform{call: func(tool string, args map[string]any) (map[string]any, error) {
		if tool == "compute_submit" {
			keys = append(keys, args["idempotency_key"])
			if len(keys) == 1 {
				return nil, errors.New("connection lost after acceptance")
			}
			return workerReply("running"), nil
		}
		if gets++; gets == 1 {
			return nil, errors.New("poll interrupted")
		}
		return workerReply("ok"), nil
	}}
	f := newComputeFixture(t, p)
	settlements := hookComputeBilling(t, f)
	w := f.do(http.MethodPost, "/v1/chat/completions", computeChat)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "hello") {
		t.Fatalf("response=%d %s", w.Code, w.Body)
	}
	if len(keys) != 2 || keys[0] != keys[1] || gets != 2 {
		t.Fatalf("keys=%v gets=%d", keys, gets)
	}
	if got := settlements(); len(got) != 1 || got[0]["status"] != "completed" || got[0]["quantity"] != float64(1) {
		t.Fatalf("settlements = %v", got)
	}
}

func TestComputeGivesUpWhenUnreachable(t *testing.T) {
	previous := computeRetryWindow
	computeRetryWindow = 300 * time.Millisecond
	t.Cleanup(func() { computeRetryWindow = previous })
	p := &modelComputePlatform{call: func(string, map[string]any) (map[string]any, error) { return nil, errors.New("down") }}
	f := newComputeFixture(t, p)
	settlements := hookComputeBilling(t, f)
	if w := f.do(http.MethodPost, "/v1/chat/completions", computeChat); w.Code != 502 {
		t.Fatalf("response=%d %s", w.Code, w.Body)
	}
	assertUnbilled(t, f, settlements(), codeUnknown)
}

func TestComputeRefusal(t *testing.T) {
	for _, tc := range []struct {
		name      string
		lostFirst bool
		targets   []string
		status    int
	}{
		{"tries the next route at once", false, []string{"first", "second"}, 200},
		{"waits when an earlier try may still arrive", true, []string{"first", "first", "first"}, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var targets []string
			p := &modelComputePlatform{call: func(_ string, args map[string]any) (map[string]any, error) {
				targets = append(targets, args["target"].(string))
				refusal := map[string]any{"accepted": false, "code": "private_memory_full"}
				switch {
				case tc.lostFirst && len(targets) == 1:
					return nil, errors.New("connection lost")
				case tc.lostFirst && len(targets) == 2, args["target"] == "first" && !tc.lostFirst:
					return refusal, nil
				}
				return workerReply("ok"), nil
			}}
			f := newComputeFixture(t, p)
			if _, err := dbPublicModelUpsert(f.ctx.AppDB(), "proj-test", map[string]any{"name": "qwen-35b", "routes": []any{map[string]any{"model": "compute/first"}, map[string]any{"model": "compute/second"}}}); err != nil {
				t.Fatal(err)
			}
			w := f.do(http.MethodPost, "/v1/chat/completions", computeChat)
			if w.Code != tc.status || strings.Join(targets, ",") != strings.Join(tc.targets, ",") {
				t.Fatalf("targets=%v response=%d %s", targets, w.Code, w.Body)
			}
		})
	}
	t.Run("only route fails at once", func(t *testing.T) {
		calls := 0
		f := newComputeFixture(t, &modelComputePlatform{call: func(string, map[string]any) (map[string]any, error) {
			calls++
			return map[string]any{"accepted": false, "code": "private_memory_full"}, nil
		}})
		settlements := hookComputeBilling(t, f)
		if w := f.do(http.MethodPost, "/v1/chat/completions", computeChat); w.Code != 502 || calls != 1 {
			t.Fatalf("calls=%d response=%d %s", calls, w.Code, w.Body)
		}
		assertUnbilled(t, f, settlements(), codeUnavailable)
	})
}

func TestComputeRestartClosesRequestUnbilled(t *testing.T) {
	for _, jobID := range []int64{0, 91} {
		var tools []string
		p := &modelComputePlatform{call: func(tool string, args map[string]any) (map[string]any, error) {
			tools = append(tools, tool)
			if tool == "compute_submit" {
				panic("gateway stopped")
			}
			return nil, errors.New("the request has already started")
		}}
		f := newComputeFixture(t, p)
		settlements := hookComputeBilling(t, f)
		func() { // the gateway dies while the request is in flight
			defer func() { _ = recover() }()
			f.do(http.MethodPost, "/v1/chat/completions", computeChat)
		}()
		if _, err := f.ctx.AppDB().Exec(`UPDATE compute_requests SET job_id=?`, jobID); err != nil {
			t.Fatal(err)
		}
		restarted := &App{}
		if err := restarted.OnMount(f.ctx); err != nil {
			t.Fatal(err)
		}
		// The old process may still be running: wait until its lease ends.
		if err := restarted.recoverCompute(t.Context(), f.ctx); err != nil {
			t.Fatal(err)
		}
		if f.lastEvent().Status != "reserved" {
			t.Fatal("closed a request another process may be serving")
		}
		if _, err := f.ctx.AppDB().Exec(`UPDATE compute_requests SET next_check=0`); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := restarted.recoverCompute(t.Context(), f.ctx); err != nil {
				t.Fatal(err)
			}
		}
		want := "compute_submit"
		if jobID != 0 {
			want += ",compute_cancel"
		}
		if got := strings.Join(tools, ","); got != want {
			t.Fatalf("calls = %s, want %s", got, want)
		}
		assertUnbilled(t, f, settlements(), codeUnknown)
	}
}

func TestComputeRecoveryLeavesLiveRequests(t *testing.T) {
	var f *gatewayFixture
	p := &modelComputePlatform{call: func(tool string, _ map[string]any) (map[string]any, error) {
		if tool == "compute_submit" {
			if _, err := f.ctx.AppDB().Exec(`UPDATE compute_requests SET next_check=0`); err != nil {
				t.Error(err)
			}
			if err := f.app.recoverCompute(t.Context(), f.ctx); err != nil {
				t.Error(err)
			}
			return workerReply("running"), nil
		}
		return workerReply("ok"), nil
	}}
	f = newComputeFixture(t, p)
	if w := f.do(http.MethodPost, "/v1/chat/completions", computeChat); w.Code != 200 || f.lastEvent().Status != "completed" {
		t.Fatalf("response=%d %s", w.Code, w.Body)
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

func TestComputeDisconnectIsNotBilled(t *testing.T) {
	for _, tc := range []struct {
		name, leaveDuring, status string
		fail                      bool
		want                      string
	}{
		{"while submitting", "compute_submit", "queued", false, "compute_submit,compute_cancel"},
		{"while a submission fails", "compute_submit", "", true, "compute_submit"},
		{"while the job runs", "compute_get", "running", false, "compute_submit,compute_get,compute_cancel"},
		{"as the reply arrives", "compute_get", "ok", false, "compute_submit,compute_get"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var tools []string
			p := &modelComputePlatform{call: func(tool string, _ map[string]any) (map[string]any, error) {
				tools = append(tools, tool)
				if tool == "compute_cancel" {
					return map[string]any{"cancellation_requested": true}, nil
				}
				if tool != tc.leaveDuring {
					return workerReply("running"), nil
				}
				cancel()
				if tc.fail {
					return nil, errors.New("connection lost")
				}
				return workerReply(tc.status), nil
			}}
			f := newComputeFixture(t, p)
			settlements := hookComputeBilling(t, f)
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", strings.NewReader(computeChat))
			req.Header.Set("Authorization", "Bearer "+f.token)
			f.app.handleV1(httptest.NewRecorder(), req)
			if got := strings.Join(tools, ","); got != tc.want {
				t.Fatalf("calls = %s, want %s", got, tc.want)
			}
			assertUnbilled(t, f, settlements(), codeCancelled)
			before := len(tools)
			if err := f.app.recoverCompute(t.Context(), f.ctx); err != nil || len(tools) != before {
				t.Fatalf("background work after the customer left: %v %v", tools, err)
			}
		})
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

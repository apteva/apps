package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tk "github.com/apteva/app-sdk/testkit"
)

func TestInvokeFailOnError(t *testing.T) {
	requireBin(t, "node")
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProj))
	app := mountApp(t, ctx)
	createFn(t, app, ctx, map[string]any{"name": "throws", "source": `export default async (e,c)=>{console.error("stderr-marker");c.log("log-marker");throw new Error("boom with api_key=sk-abcdefghijklmnopqrstuv")}`})

	// Default: unchanged, a finished run is a successful tool call.
	out, err := app.toolInvokeContext(context.Background(), ctx, map[string]any{"name": "throws"})
	if err != nil {
		t.Fatalf("default call errored: %v", err)
	}
	res := out.(map[string]any)
	if res["status"] != "error" || res["invocation_id"] == nil {
		t.Fatalf("default result: %v", res)
	}
	if _, has := res["response_json"]; has {
		t.Fatal("response_json without parse_response")
	}

	_, err = app.toolInvokeContext(context.Background(), ctx, map[string]any{"name": "throws", "fail_on_error": true})
	if err == nil {
		t.Fatal("fail_on_error returned success")
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, "function throws failed: status error, invocation ") || !strings.Contains(msg, "boom") {
		t.Fatalf("error text: %s", msg)
	}
	if strings.Contains(msg, "stderr-marker") || strings.Contains(msg, "log-marker") || strings.Contains(msg, "abcdefghijklmnop") {
		t.Fatalf("console output or key in error: %s", msg)
	}
	var id int64
	if _, e := fmt.Sscanf(msg[strings.Index(msg, "invocation ")+len("invocation "):], "%d", &id); e != nil || id == 0 {
		t.Fatalf("no invocation id: %s", msg)
	}
	inv, e := dbGetInvocation(ctx.AppDB(), testProj, id)
	if e != nil || inv == nil || inv.Status != "error" {
		t.Fatalf("invocation not recorded: %v %+v", e, inv)
	}
}

func TestInvokeFailOnErrorTimeoutAndCancel(t *testing.T) {
	requireBin(t, "node")
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProj))
	app := mountApp(t, ctx)
	createFn(t, app, ctx, map[string]any{"name": "slow", "timeout_ms": 200, "source": `export default async ()=>{await new Promise(r=>setTimeout(r,5000));return "late"}`})
	_, err := app.toolInvokeContext(context.Background(), ctx, map[string]any{"name": "slow", "fail_on_error": true})
	if err == nil || !strings.Contains(err.Error(), "status timeout") {
		t.Fatalf("timeout: %v", err)
	}
	parent, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	_, err = app.toolInvokeContext(parent, ctx, map[string]any{"name": "slow", "fail_on_error": true})
	if err == nil || !strings.Contains(err.Error(), "status canceled") {
		t.Fatalf("canceled: %v", err)
	}
}

func TestInvokeParseResponse(t *testing.T) {
	requireBin(t, "node")
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(testProj))
	app := mountApp(t, ctx)
	createFn(t, app, ctx, map[string]any{"name": "json-out", "source": `export default async ()=>({addon:{id:7,plan:"mail"}})`})
	createFn(t, app, ctx, map[string]any{"name": "text-out", "source": `export default async ()=>"plain text"`})

	out, err := app.toolInvokeContext(context.Background(), ctx, map[string]any{"name": "json-out", "parse_response": true, "fail_on_error": true})
	if err != nil {
		t.Fatal(err)
	}
	res := out.(map[string]any)
	addon, _ := res["response_json"].(map[string]any)["addon"].(map[string]any)
	if addon["plan"] != "mail" || !strings.Contains(res["response"].(string), `"plan":"mail"`) {
		t.Fatalf("parsed result: %v", res)
	}
	out, err = app.toolInvokeContext(context.Background(), ctx, map[string]any{"name": "text-out", "parse_response": true})
	if err != nil {
		t.Fatal(err)
	}
	// A returned string is serialized as a JSON string and parses as one.
	if out.(map[string]any)["response_json"] != "plain text" {
		t.Fatalf("string result: %v", out)
	}
	for _, raw := range []string{"", "not json", "{broken", "ok\n"} {
		if _, ok := parseResponseJSON(raw); ok {
			t.Fatalf("parsed non-JSON %q", raw)
		}
	}
}

func TestInvokeFailureErrorCapped(t *testing.T) {
	err := invokeFailure("f", &invokeResult{Status: "error", InvocationID: 9, Error: strings.Repeat("x", 4000)})
	if len(err.Error()) > invokeFailureErrorCap+100 || !strings.Contains(err.Error(), "invocation 9, ") {
		t.Fatalf("not capped: %d", len(err.Error()))
	}
	if got := invokeFailure("f", &invokeResult{Status: "timeout", InvocationID: 3}).Error(); got != "function f failed: status timeout, invocation 3" {
		t.Fatalf("plain: %q", got)
	}
}

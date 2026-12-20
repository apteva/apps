package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	tk "github.com/apteva/app-sdk/testkit"
)

func TestComputerActionRecoveryBrowser(t *testing.T) {
	if os.Getenv("RUN_COMPUTER_APP_BROWSER_TESTS") == "" {
		t.Skip("set RUN_COMPUTER_APP_BROWSER_TESTS=1")
	}
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!doctype html><title>Recovery fixture</title><h1>Read-only board</h1>
<button id="once" onclick="document.querySelector('#clicks').textContent++">Count</button><output id="clicks">0</output>
<select id="stake" onchange="const copy=this.cloneNode(true);copy.prepend(copy.lastElementChild);copy.value=this.value;copy.selectedOptions[0].textContent='Updated';this.replaceWith(copy);document.querySelector('#changes').textContent++"><option value="1">Small</option><option value="2">Large</option></select><output id="changes">0</output>
<select id="reset" onchange="this.outerHTML=this.outerHTML;document.querySelector('#receipt').textContent='Round 7 recorded'"><option value="1">Small</option><option value="2">Large</option></select><output id="receipt">Pending</output>
<section aria-label="Editor notes" role="region" style="height:120px;overflow:auto"><div style="height:800px">Do not edit these notes</div></section><div style="height:1200px"></div><button>Release details</button>`))
	}))
	defer fixture.Close()
	sidecar := tk.SpawnSidecar(t, ".", tk.WithEnv("APTEVA_HEADLESS_BROWSER", "1"), tk.WithEnv("APTEVA_INSTALL_ID", "4242"))
	opened := callComputerMCP(t, sidecar, "browser_session", map[string]any{"action": "open", "backend": "local", "url": fixture.URL})
	sid := opened["session_id"].(string)
	defer callComputerMCP(t, sidecar, "browser_session", map[string]any{"action": "close", "session_id": sid})
	use := func(action string, selector string, args map[string]any) map[string]any {
		if args == nil {
			args = map[string]any{}
		}
		args["session_id"] = sid
		args["action"] = action
		args["selector"] = selector
		return callComputerMCP(t, sidecar, "computer_use", args)
	}
	for _, selector := range []string{"#missing", "["} {
		rejected := use("click", selector, nil)
		if rejected["action_dispatched"] != false || rejected["retryable"] != true {
			t.Fatalf("selector %s: %+v", selector, rejected)
		}
	}
	use("click", "#once", nil)
	if count := use("read_element", "#clicks", nil); count["text"] != "1" {
		t.Fatalf("corrected click count: %+v", count)
	}
	selected := use("select_option", "#stake", map[string]any{"value": "2"})
	if selected["current_value"] != "Updated" || use("read_element", "#changes", nil)["text"] != "1" {
		t.Fatalf("replacement select: %+v", selected)
	}
	rejected := use("select_option", "#reset", map[string]any{"value": "2", "recovery_selector": "#receipt", "recovery_text": "Round 7 recorded"})
	if rejected["inspection_required"] != true || rejected["dispatch_status"] != "unknown" {
		t.Fatalf("reverted selection: %+v", rejected)
	}
	if blocked := use("click", "#once", nil); blocked["error_code"] != "inspection_required" {
		t.Fatalf("unguarded input: %+v", blocked)
	}
	args := rejected["recovery"].(map[string]any)["arguments"].(map[string]any)
	if verified := callComputerMCP(t, sidecar, "computer_use", args); verified["outcome_verified"] != true {
		t.Fatalf("verification: %+v", verified)
	}
	use("click", "#once", nil)
	if count := use("read_element", "#clicks", nil); count["text"] != "2" {
		t.Fatalf("recovered click count: %+v", count)
	}
	shot := callComputerMCP(t, sidecar, "computer_use", map[string]any{"session_id": sid, "action": "screenshot", "include_som": true, "compact": true})
	if shot["screenshot"] == nil || shot["observation_format"] != "compact" {
		t.Fatalf("screenshot=%v", shot["error"])
	}
	failed := callComputerMCP(t, sidecar, "computer_use", map[string]any{"session_id": sid, "action": "scroll", "direction": "down", "compact": true})
	if failed["error_code"] != "ambiguous_scroll_target" || failed["action_dispatched"] != false {
		t.Fatalf("missing structured ambiguity: %+v", failed)
	}
	regions := failed["scroll_regions"].([]any)
	var documentID string
	for _, raw := range regions {
		region := raw.(map[string]any)
		if region["role"] == "document" || region["id"] == "scroll_document" {
			documentID = region["id"].(string)
		}
	}
	if documentID == "" || len(regions) < 2 {
		t.Fatalf("available regions=%+v", regions)
	}
	moved := callComputerMCP(t, sidecar, "computer_use", map[string]any{"session_id": sid, "action": "scroll", "direction": "down", "amount": 300, "target_id": documentID, "compact": true})
	if moved["scroll_moved"] != true || moved["scroll_actual_target_id"] != documentID {
		t.Fatalf("targeted scroll=%+v", moved)
	}
	if moved["screenshot"] != nil {
		t.Fatal("default semantic scroll embedded duplicate pixels")
	}
	for _, value := range []string{"som_delta", "screenshot", "bogus"} {
		rejected := callComputerMCP(t, sidecar, "computer_use", map[string]any{"session_id": sid, "action": "screenshot", "observation": value})
		if rejected["error_code"] != "invalid_observation" || rejected["action_dispatched"] != false {
			t.Fatalf("screenshot rejection=%+v", rejected)
		}
		recovery := rejected["recovery"].(map[string]any)
		if strings.Contains(recovery["next_step"].(string), "Use observation=") {
			t.Fatal("invalid recovery instruction")
		}
		args := recovery["arguments"].(map[string]any)
		retried := callComputerMCP(t, sidecar, "computer_use", args)
		if retried["screenshot"] == nil {
			t.Fatalf("suggested repair did not execute: %v", retried["error"])
		}
	}
}

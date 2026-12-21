package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
	"github.com/apteva/apps/mcp/computer/internal/browser/remote"
)

// Exercise both real SDK processes. Only Server's private component routing
// is substituted. Neither browser actions nor Chrome responses are mocked.
func TestPrivateBrowserComponent(t *testing.T) {
	if os.Getenv("RUN_COMPUTER_APP_BROWSER_TESTS") == "" {
		t.Skip("requires Chrome")
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><title>Worker test</title>
  <button id="count" onclick="localStorage.count=this.textContent=Number(this.textContent)+1">0</button>
  <script>document.getElementById('count').textContent=localStorage.count||'0'</script>
  <input id="name"><select id="size" onchange="const el=this.cloneNode(true);el.value=this.value;this.replaceWith(el)"><option value="s">Small</option><option value="l">Large</option></select>
  <input type="file" id="file" onchange="this.files[0].text().then(text=>document.getElementById('uploaded').textContent=text)"><output id="uploaded"></output>`)
	}))
	defer site.Close()
	worker := tk.SpawnSidecar(t, "./worker", tk.WithProjectID("lab"), tk.WithEnv("APTEVA_DATA_DIR", t.TempDir()), tk.WithEnv("APTEVA_DEPLOYMENT_ID", "worker-1"), tk.WithEnv("APTEVA_DEPLOYMENT_GENERATION", "4"), tk.WithConfig(map[string]string{"chrome_path": os.Getenv("CHROME_BIN")}))
	var descriptor map[string]any
	if r := worker.GET("/_apteva/runtime/component/describe", &descriptor); r.Status != 200 || descriptor["protocol"] != "apteva.computer-browser/v1" {
		t.Fatalf("descriptor %v", descriptor)
	}
	var online, loseClick atomic.Bool
	online.Store(true)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/apps/callback/apps/component:browser/call" || !online.Load() {
			http.Error(w, "component unavailable", 503)
			return
		}
		var in struct {
			Tool  string
			Input map[string]any
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Tool != "browser_rpc" {
			http.Error(w, "bad request", 400)
			return
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": in.Tool, "arguments": in.Input}})
		req, _ := http.NewRequestWithContext(r.Context(), "POST", worker.URL()+"/mcp", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+worker.Token())
		req.Header.Set("Content-Type", "application/json")
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, "transport error", 502)
			return
		}
		defer response.Body.Close()
		if strings.Contains(fmt.Sprint(in.Input["request"]), `"type":"click"`) && loseClick.Swap(false) {
			io.Copy(io.Discard, response.Body)
			http.Error(w, "lost reply", 502)
			return
		}
		w.WriteHeader(response.StatusCode)
		io.Copy(w, response.Body)
	}))
	defer gateway.Close()
	db := t.TempDir() + "/computer.db"
	start := func() *tk.Sidecar {
		return tk.SpawnSidecar(t, ".", tk.WithProjectID("lab"), tk.WithEnv("APTEVA_GATEWAY_URL", gateway.URL), tk.WithEnv("APTEVA_INSTALL_ID", "4291"), tk.WithEnv("CHROME_BIN", "/no/local/chrome"), tk.WithEnv("DB_PATH", db))
	}
	parent := start()

	ctl := func(action string, gen int) int {
		return worker.POST("/_apteva/runtime/app/"+action, map[string]any{"deployment_id": "worker-1", "generation": gen}, nil).Status
	}
	open := func() map[string]any {
		return callComputerMCP(t, parent, "browser_session", map[string]any{"action": "open", "backend": "remote", "url": site.URL, "context_name": "browser-qa", "auto_create_context": true})
	}
	if ctl("activate", 3) != 409 {
		t.Fatal("stale activation accepted")
	}
	if res := open(); res["session_id"] != nil || !strings.Contains(fmt.Sprint(res["error"]), "not active") {
		t.Fatalf("standby: %.600v", res)
	}
	if ctl("activate", 4) != 200 {
		t.Fatal("activation failed")
	}
	res := open()
	sid, _ := res["session_id"].(string)
	if sid == "" || res["backend"] != "remote" {
		t.Fatalf("open: %.600v", res)
	}
	if duplicate := open(); duplicate["session_id"] != nil || !strings.Contains(fmt.Sprint(duplicate["error"]), "in use") {
		t.Fatalf("unlocked profile: %.600v", duplicate)
	}
	use := func(action, selector string, args map[string]any) map[string]any {
		if args == nil {
			args = map[string]any{}
		}
		args["action"] = action
		args["session_id"] = sid
		if selector != "" {
			args["selector"] = selector
		}
		return callComputerMCP(t, parent, "computer_use", args)
	}
	if r := use("screenshot", "", map[string]any{"include_som": true}); r["screenshot"] == nil {
		t.Fatalf("capture: %.500v", r)
	}
	if r := use("click", "#bad", nil); r["action_dispatched"] != false || r["retryable"] != true {
		t.Fatalf("lost pre-dispatch status: %.500v", r)
	}
	if r := use("click", "#count", nil); r["error"] != nil {
		t.Fatalf("click: %.500v", r)
	}
	if r := use("read_element", "#count", nil); r["text"] != "1" {
		t.Fatalf("count: %.500v", r)
	}
	parent.Stop()
	parent = start()
	resume := func() map[string]any {
		return callComputerMCP(t, parent, "browser_session", map[string]any{"action": "reconnect", "session_id": sid})
	}
	if r := resume(); r["reconnected"] != true || r["session_id"] != sid {
		t.Fatalf("restart: %.600v", r)
	}
	if r := use("read_element", "#count", nil); r["text"] != "1" {
		t.Fatalf("lost page or replayed click: %.500v", r)
	}
	if r := use("select_option", "#size", map[string]any{"value": "l"}); r["current_value"] != "Large" {
		t.Fatalf("dropdown: %.500v", r)
	}
	if r := use("set_text", "#name", map[string]any{"text": "Browser"}); r["error"] != nil {
		t.Fatalf("set_text: %.500v", r)
	}
	if r := use("read_element", "#name", nil); r["value"] != "Browser" {
		t.Fatalf("field: %.500v", r)
	}
	if r := use("upload_file", "#file", map[string]any{"base64": "V29ya2Vy", "filename": "example.txt"}); r["error"] != nil {
		t.Fatalf("upload: %.500v", r)
	}
	if r := use("read_element", "#uploaded", nil); r["text"] != "Worker" {
		t.Fatalf("uploaded data: %.500v", r)
	}
	closeSession := func() {
		t.Helper()
		if r := callComputerMCP(t, parent, "browser_session", map[string]any{"action": "close", "session_id": sid}); r["error"] != nil {
			t.Fatalf("close: %.500v", r)
		}
	}
	closeSession()
	res = open()
	sid, _ = res["session_id"].(string)
	if sid == "" {
		t.Fatalf("reopen: %.500v", res)
	}
	if r := use("read_element", "#count", nil); r["text"] != "1" {
		t.Fatalf("lost persistent profile: %.500v", r)
	}
	closeSession()
	online.Store(false)
	if r := open(); r["session_id"] != nil || r["error"] == nil {
		t.Fatalf("silent fallback: %.500v", r)
	}
	online.Store(true)
	res = open()
	sid, _ = res["session_id"].(string)
	if sid == "" {
		t.Fatalf("reopen before drain: %.500v", res)
	}
	loseClick.Store(true)
	if r := use("click", "#count", nil); r["inspection_required"] != true {
		t.Fatalf("uncertain input: %.500v", r)
	}
	if r := use("read_element", "#count", nil); r["text"] != "2" {
		t.Fatalf("duplicate input: %.500v", r)
	}
	parent.Stop()
	parent = start()
	if r := resume(); r["session_id"] != nil || r["error"] == nil {
		t.Fatalf("reconnected despite uncertain input: %.500v", r)
	}
	if ctl("drain", 4) != 200 {
		t.Fatal("drain failed")
	}
	var status map[string]any
	worker.GET("/_apteva/runtime/app/status", &status)
	if status["state"] != "inactive" || status["sessions"] != float64(0) {
		t.Fatalf("drain incomplete: %v", status)
	}
}

func TestRemoteComponentManifest(t *testing.T) {
	def := (&App{}).Manifest().Components[remote.Component]
	if def.Protocol != remote.Protocol || def.Required || def.Manifest.Runtime.Source == nil || len(def.Manifest.Runtime.Source.Ref) != 40 {
		t.Fatalf("expected optional pinned browser component")
	}
	raw, err := os.ReadFile("worker/apteva.yaml")
	if err != nil {
		t.Fatal(err)
	}
	got, err := sdk.ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	got.Runtime.Source.Ref = def.Manifest.Runtime.Source.Ref
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, err := json.Marshal(def.Manifest)
	if err != nil || !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("worker manifest differs from the approved parent declaration")
	}
}

func TestRemoteBackendPlacementCannotBeOverridden(t *testing.T) {
	app := &App{reg: &registry{m: map[string]*session{}}}
	ctx := tk.NewAppCtx(t, "apteva.yaml")
	for _, key := range []string{"backend_url", "proxy_url", "backend_session_id", "provider_session_id"} {
		_, err := app.toolBrowserSession(ctx, map[string]any{"action": "open", "backend": "remote", key: "untrusted"})
		if err == nil || !strings.Contains(err.Error(), "accepts no endpoint") {
			t.Fatalf("%s: %v", key, err)
		}
	}
	for from, to := range map[string]string{"remote": "local", "local": "remote"} {
		if _, err := app.toolSettingsUpdate(ctx, map[string]any{"default_backend": from, "lock_backend": true}); err != nil {
			t.Fatal(err)
		}
		if _, err := app.resolveBackend(ctx, map[string]any{"backend": to}); err == nil || !strings.Contains(err.Error(), "backend_locked") {
			t.Fatalf("lock allowed %s to %s: %v", from, to, err)
		}
	}
}

func TestGeneratedDefaultsPreserveRemotePlacement(t *testing.T) {
	args := normalizeBrowserSessionArgs(map[string]any{
		"action": "open", "backend": "remote", "presentation_mode": "fast", "proxy_mode": "auto", "proxy_sticky": "rotating", "auto_create_context": false,
		"environment": map[string]any{"device_scale_factor": 0.1, "max_touch_points": 1, "touch": false, "mobile": false, "timezone": "", "user_agent": "", "locale": "", "languages": []any{}},
	})
	if args["backend"] != "remote" || args["environment"] != nil {
		t.Fatalf("incorrect defaults: %v", args)
	}
}

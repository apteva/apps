package main

import (
	"context"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	sdk "github.com/apteva/app-sdk"
	_ "modernc.org/sqlite"
)

//go:embed apteva.yaml
var manifestBytes []byte

// Keep the panel available when a packaged runtime has no populated ./ui dir.
// Exact asset routes coexist with the SDK's optional directory handler.
//
//go:embed ui/*.mjs ui/*.mjs.map ui/icon.svg
var embeddedUI embed.FS

//go:embed migrations/*.sql
var migrationFiles embed.FS

// migrationSQL is every migration in filename order. All statements are
// idempotent so a standalone runner can apply them on each boot.
var migrationSQL = func() string {
	entries, err := fs.Glob(migrationFiles, "migrations/*.sql")
	if err != nil {
		panic(err)
	}
	sort.Strings(entries)
	var b strings.Builder
	for _, name := range entries {
		data, err := migrationFiles.ReadFile(name)
		if err != nil {
			panic(err)
		}
		b.Write(data)
		b.WriteString("\n")
	}
	return b.String()
}()

type App struct {
	executor Executor
	local    *engine
	project  string
	// global: installed without a project, shared by every project that
	// device_projects_json allows on a phone (see shared.go).
	global   bool
	knownMu  sync.Mutex
	known    map[string]bool
	ctx      *sdk.AppCtx
	uploadMu sync.Mutex
	// uploading is the recording being copied now; confirmed are those the
	// runner was told about.
	uploading atomic.Value
	confirmed sync.Map
	cursor    eventCursor
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--runner" {
		if err := runRunner(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	sdk.Run(&App{})
}
func (a *App) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest(manifestBytes)
	if err != nil {
		panic(err)
	}
	return *m
}
func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx.AppDB() == nil {
		return errors.New("Mobile requires a database")
	}
	a.ctx = ctx
	a.project = ctx.CurrentProject()
	a.global = a.project == ""
	cfg := ctx.Config()
	if a.global {
		// Fail at mount on a malformed allow-list rather than on every call.
		if _, err := parseDeviceProjects(cfg.Get("device_projects_json")); err != nil {
			return err
		}
	}
	if raw := cfg.Get("runner_url"); raw != "" {
		client, err := newRemote(raw, cfg.Get("runner_token"))
		if err != nil {
			return err
		}
		a.executor = client
		return nil
	}
	rc := runnerConfig{AppiumURL: cfg.Get("appium_url"), DevicesJSON: cfg.Get("devices_json"), AndroidDriver: cfg.Get("android_driver"), IOSDriver: cfg.Get("ios_driver"), IOSTeamID: cfg.Get("ios_team_id"), ArtifactDir: cfg.Get("artifact_dir"), LockDir: cfg.Get("lock_dir")}
	if err := operatorSettings(&rc, cfg.Get); err != nil {
		return err
	}
	d := newDrivers(rc)
	local, err := newEngine(ctx.AppDB(), ctx.DataDir(), d)
	if err != nil {
		return err
	}
	a.local = local
	a.executor = local
	return nil
}
func (a *App) OnUnmount(*sdk.AppCtx) error {
	if a.local != nil {
		a.local.Shutdown()
	}
	return nil
}
func (a *App) Channels() []sdk.ChannelFactory    { return nil }
func (a *App) EventHandlers() []sdk.EventHandler { return nil }
func (a *App) Workers() []sdk.Worker {
	return []sdk.Worker{{Name: "test_notifications", Schedule: "@every 5s", Run: func(ctx context.Context, app *sdk.AppCtx) error {
		if a.executor == nil {
			return nil
		}
		query, args := `SELECT run_id,project_id FROM mobile_notifications WHERE project_id=? AND notified=0 LIMIT 100`, []any{a.project}
		if a.global {
			query, args = `SELECT run_id,project_id FROM mobile_notifications WHERE notified=0 LIMIT 100`, nil
		}
		rows, err := app.AppDB().Query(query, args...)
		if err != nil {
			return err
		}
		type pending struct{ run, project string }
		ids := []pending{}
		for rows.Next() {
			var p pending
			if err = rows.Scan(&p.run, &p.project); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, p)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, p := range ids {
			rid := p.run
			scoped, ok := a.workerContext(ctx, p.project)
			if !ok {
				continue
			}
			v, err := a.executor.Execute(scoped, p.project, "mobile_test_get", map[string]any{"run_id": rid})
			if err != nil {
				continue
			}
			var out struct {
				Run TestRun `json:"run"`
			}
			if decodeMap(v, &out) != nil || out.Run.Status == "queued" || out.Run.Status == "running" {
				continue
			}
			if _, err = app.AppDB().Exec(`UPDATE mobile_notifications SET notified=1 WHERE run_id=?`, rid); err != nil {
				return err
			}
			app.EmitWithProject("mobile.test.completed", p.project, map[string]any{"run_id": rid, "status": out.Run.Status, "failure_kind": out.Run.FailureKind})
		}
		return nil
	}}, {Name: "recording_uploads", Schedule: "@every 15s", Run: a.recordingUploadWorker}, {Name: "events", Schedule: "@every 2s", Run: a.eventsWorker}}
}

func (a *App) call(ctx context.Context, pid, tool string, args map[string]any) (any, error) {
	if diagnostic(tool, args) || maintenanceID(str(args, "session_id")) || boolean(args, "maintenance") {
		return nil, problem("forbidden", "private maintenance session required")
	}
	if a.executor == nil {
		return nil, errors.New("Mobile is not mounted")
	}
	ctx, err := a.scope(ctx, pid)
	if err != nil {
		return nil, err
	}
	args, early, err := a.prepareRecordCall(pid, tool, args)
	if err != nil || early != nil {
		return early, err
	}
	if tool == "mobile_action" {
		get := func(string) string { return "" }
		if a.ctx != nil {
			get = a.ctx.Config().Get
		}
		if args, err = resolveSecureText(args, pid, get, time.Now()); err != nil {
			return nil, err
		}
	}
	result, err := a.executor.Execute(ctx, pid, tool, args)
	if err != nil {
		return nil, err
	}
	if tool == "mobile_record" || tool == "mobile_record_export" {
		result = a.decorateRecordings(pid, result)
	}
	if tool == "mobile_test_run" {
		var out struct {
			RunID string `json:"run_id"`
		}
		if err := decodeMap(result, &out); err != nil {
			return nil, err
		}
		_, err = a.ctx.AppDB().Exec(`INSERT OR IGNORE INTO mobile_notifications(run_id,project_id) VALUES (?,?)`, out.RunID, pid)
		if err != nil {
			return nil, err
		}
	}
	if tool == "mobile_stream" {
		var details map[string]any
		if err := decodeMap(result, &details); err != nil {
			return nil, err
		}
		sid := url.PathEscape(str(args, "session_id"))
		if details["mode"] == "video" {
			// WebSocket through the platform's app proxy; ws(s):// + host + url.
			details["url"] = "/api/apps/mobile/api/stream/" + sid + "?token=" + url.QueryEscape(str(details, "token")) + "&project_id=" + url.QueryEscape(pid)
		} else if details["mode"] == "poll" {
			details["screenshot_url"] = "/api/apps/mobile/api/screen/" + sid + "?project_id=" + url.QueryEscape(pid)
		}
		result = details
	}
	return result, nil
}

func schema(properties map[string]any, required ...string) map[string]any {
	result := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) > 0 {
		result["required"] = required
	}
	return result
}
func stringSchema() map[string]any { return map[string]any{"type": "string"} }
func boolSchema() map[string]any   { return map[string]any{"type": "boolean"} }
func enumSchema(values ...string) map[string]any {
	return map[string]any{"type": "string", "enum": values}
}
func coordsSchema() map[string]any {
	return map[string]any{"type": "number", "minimum": 0, "maximum": 1}
}
func merge(a, b map[string]any) map[string]any {
	m := map[string]any{}
	for k, v := range a {
		m[k] = v
	}
	for k, v := range b {
		m[k] = v
	}
	return m
}
func actionFields() map[string]any {
	return map[string]any{"action": enumSchema("navigate", "tap", "swipe", "long_press", "drag", "text", "secure_text", "key", "tap_element", "context", "wait_for"), "password": stringSchema(), "secret_ref": stringSchema(), "duration_ms": map[string]any{"type": "integer", "minimum": 50, "maximum": 10000}, "path": map[string]any{"type": "array", "minItems": 2, "maxItems": 50, "items": map[string]any{"type": "array", "minItems": 2, "maxItems": 2, "items": coordsSchema()}}, "keycode": map[string]any{"type": "integer", "minimum": 0, "maximum": 400}, "element": stringSchema(), "timeout_ms": map[string]any{"type": "integer", "minimum": 100, "maximum": 30000}, "native_required": map[string]any{"type": "array", "items": stringSchema(), "minItems": 1, "maxItems": 12}, "native_values": map[string]any{"type": "object", "additionalProperties": stringSchema()}, "session_id": stringSchema(), "url": stringSchema(), "x": coordsSchema(), "y": coordsSchema(), "to_x": coordsSchema(), "to_y": coordsSchema(), "text": stringSchema(), "replace": boolSchema(), "expected_package": stringSchema(), "expected_resource_id": stringSchema(), "expected_class": stringSchema(), "expected_bounds": stringSchema(), "expected_current": stringSchema(), "key": enumSchema("home", "back", "enter", "menu", "app_switch", "search", "tab", "space", "delete", "forward_delete", "escape", "dpad_up", "dpad_down", "dpad_left", "dpad_right", "dpad_center", "volume_up", "volume_down", "volume_mute", "page_up", "page_down", "move_home", "move_end", "camera", "notification"), "using": enumSchema("accessibility id", "id", "xpath", "css selector"), "value": stringSchema(), "context": stringSchema()}
}
func (a *App) MCPTools() []sdk.Tool {
	deviceFields := map[string]any{"platform": enumSchema("android", "ios"), "physical": boolSchema()}
	sessionFields := merge(deviceFields, map[string]any{"action": enumSchema("open", "list", "get", "renew", "close", "stop", "recover"), "device_id": stringSchema(), "session_id": stringSchema(), "caller_ref": map[string]any{"type": "string", "maxLength": 200}, "all": boolSchema(), "reason": map[string]any{"type": "string", "maxLength": 500}, "stopped_by": map[string]any{"type": "string", "maxLength": 200}, "ttl_seconds": map[string]any{"type": "integer", "minimum": 30, "maximum": 3600}, "mode": enumSchema("screen", "structured"), "confirm": boolSchema()})
	definitions := []struct {
		name, description string
		input             map[string]any
	}{
		{"mobile_power", "Read or change persistent keep awake through an active exclusive session. action=status (default) or set with enabled=true|false. Returns keep_awake and scope: Android ADB uses while_charging (AC/USB/wireless/dock); native iOS uses always (Auto-Lock Never, including on battery). iOS visits Settings and restores the foreground app; stop recording first. Disabling iOS restores its saved timeout, or 30 seconds if none was saved. Closing Mobile/session keeps the preference; manual locking still works. Requires an unlocked iPhone, Low Power Mode off, and a supported Settings layout/language.", schema(map[string]any{"session_id": stringSchema(), "action": enumSchema("status", "set"), "enabled": boolSchema()}, "session_id")},
		{"mobile_setup", "Inspect native iPhone setup on the Mac hosting Mobile. action=status (default) discovers Apple teams without requiring an existing certificate; select_team(team_id) remembers a discovered team; open_xcode opens Xcode for Apple Account sign-in. Mobile automatically creates signing assets when a device session opens. Phone trust, Developer Mode and any Apple sign-in/2FA remain operator steps.", schema(map[string]any{"action": enumSchema("status", "select_team", "open_xcode"), "team_id": stringSchema()})},
		{"mobile_devices", "List phones, backend capabilities and setup diagnostics. Android ADB phones include health (battery, temperature, charging, thermal status, Wi-Fi, signal, screen, free storage, uptime, alerts: hot, low_battery, wifi_down, low_storage, health_check_failed) and last_seen_at. A phone that dropped off with a paused session is listed as offline.", schema(deviceFields)},
		{"mobile_session", "Reserve one phone exclusively; list/get/renew/close sessions. open takes an optional caller_ref (free text copied onto every event of the session). stop ends a session at once (session_id, device_id, or all=true for this project; optional reason): it cancels the running action, lifts any finger, ends streams and recordings, and records ended_at, end_reason=stopped and the reason. Close is the normal end and preserves data. A session whose phone drops off is paused, resumes when it returns, and ends as device_lost after the offline grace. Recover requires confirm=true after manually stopping an orphaned Appium session.", schema(sessionFields, "action")},
		{"mobile_observe", "See a phone screenshot as image content, optionally including the UI hierarchy or browser source. Android ADB source=true,image=false observes without an image; unsupported private observation fails without fallback.", schema(map[string]any{"session_id": stringSchema(), "source": boolSchema(), "image": boolSchema()}, "session_id")},
		{"mobile_action", "Navigate and interact with a mobile session. Coordinates are normalized 0..1. long_press(x, y, duration_ms default 800) and drag(path [[x,y],...] 2..50 points, or x,y,to_x,to_y; duration_ms default 600) work on Android ADB and Appium. key takes a name or any Android keycode (keycode 0..400); the operator's blocked_keycodes (default power/sleep) are refused. text on ADB types printable ASCII, and adds accents, % and other scripts to the end of a focused regular field with a check afterwards (not password fields); replace=true sets any Unicode text through accessibility with the same before/after checks. wait_for(text or element=resource ID/accessibility name, timeout_ms ≤30000) returns found=true or timed_out=true. tap_element needs Appium or the native iOS driver (using=accessibility id or id); context needs Appium. Android secure_text takes exactly one of secret_ref (a name from the operator's encrypted mobile_secrets setting, bound to a package and optionally a field and device; preferred, the value never reaches you) or password, plus exact package/resource/bounds and screen/value guards, an empty focused password field and no recording; it uses private stdin, returns only a verified receipt, and never retries input.", schema(actionFields(), "session_id", "action")},
		{"mobile_app", "Upload private session files with upload_init(filename,size_bytes,sha256), upload_part(artifact_id,offset,content_base64) up to 512 KiB per part, upload_complete(artifact_id) or upload_abort(artifact_id). Install with artifact_id. Install, launch, stop, uninstall or check an app. install takes source=artifact (APK/IPA in the runner artifact directory, default), store (Play Store / App Store) or beta (TestFlight; Play testing tracks via the Play listing). Store and beta installs tap Install/Update and return result=installing or already_installed; poll action=status until installed=true. iOS store needs store_id; TestFlight needs app_name or store_id. flow overrides the built-in store steps. Uninstall requires confirm=true.", schema(map[string]any{"session_id": stringSchema(), "action": enumSchema("upload_init", "upload_part", "upload_complete", "upload_abort", "install", "launch", "stop", "uninstall", "status"), "source": enumSchema("artifact", "store", "beta"), "app_id": stringSchema(), "app_name": stringSchema(), "store_id": stringSchema(), "artifact": stringSchema(), "artifact_id": stringSchema(), "filename": stringSchema(), "size_bytes": map[string]any{"type": "integer", "minimum": 1, "maximum": maxArtifactBytes}, "offset": map[string]any{"type": "integer", "minimum": 0}, "sha256": stringSchema(), "content_base64": stringSchema(), "confirm": boolSchema(), "flow": map[string]any{"type": "array", "maxItems": 20, "items": map[string]any{"type": "object", "additionalProperties": true}}}, "session_id", "action")},
		{"mobile_stream", "Live view of a session. mode=stats returns viewer and runner first-frame latency, fps, reconnect_count, last_frame_at and last_error. mode=poll (default) returns screenshot polling details. mode=video (Android ADB, needs scrcpy on the runner) returns a WebSocket url with a token valid 5 minutes; pass token again to renew it. Video is H.264 at max_size (default 1280 px) and bit_rate_kbps (default 4000); each binary message is scrcpy's 12-byte header plus payload. Send JSON input on the socket: {type:touch, action:down|move|up, x, y}, {type:key, key|keycode}, {type:text, text}, {type:keyframe}. The stream ends when the session stops, closes or expires, or the link expires. Use mobile_record for files. owner binds the link to one viewer: <subject_type>:<subject_id> of a signed-in app user (for example a renter) or operator:<user_id> for a dashboard operator; anyone else who connects is refused with close code 4003. Links opened from the Mobile panel are bound to the operator who opened them.", schema(map[string]any{"session_id": stringSchema(), "mode": enumSchema("poll", "video", "stats"), "token": stringSchema(), "owner": stringSchema(), "max_size": map[string]any{"type": "integer", "minimum": 320, "maximum": 4096}, "bit_rate_kbps": map[string]any{"type": "integer", "minimum": 250, "maximum": 50000}, "show_touches": boolSchema()}, "session_id")},
		{"mobile_device", "Inspect capabilities before using a lifecycle action. system_apps lists built-in apps, detected roles and cleanup allowlist status without changing the device. On supported Android devices prepare(confirm=true) provisions management with USB debugging recovery and a safe boot restriction, and optionally requires clear_data system apps on every clean. Capture an account-free baseline after preparation. release(confirm=true) removes management. reboot waits for readiness. clean(confirm=true) resets toward the baseline, verify_clean compares state, wake dismisses an unsecured lock. No factory reset.", schema(map[string]any{"session_id": stringSchema(), "action": enumSchema("capabilities", "system_apps", "prepare", "release", "reboot", "baseline_capture", "baseline_get", "clean", "verify_clean", "wake"), "confirm": boolSchema(), "policy": map[string]any{"type": "object", "additionalProperties": true}, "clear_data": map[string]any{"type": "array", "maxItems": 50, "items": stringSchema()}}, "session_id", "action")},
		{"mobile_record", "Record a session's screen to video. start(session_id, quality=auto|standard|high, audio?, max_seconds? ≤1800) → recording; mark(recording_id, name) adds a timestamped marker; stop(recording_id or session_id) finishes and returns metadata; get/list(status?, run_id?, kind?) include file_url and storage upload state; delete(recording_id, confirm=true) removes the runner copy; presets lists export presets; upload(recording_id) retries the Storage copy. high = scrcpy (Android) or USB capture on a Mac (iOS), both with audio. iOS Simulators record full resolution through simctl, without audio.", schema(map[string]any{"action": enumSchema("start", "stop", "mark", "get", "list", "delete", "presets", "upload"), "session_id": stringSchema(), "recording_id": stringSchema(), "quality": enumSchema("auto", "standard", "high"), "audio": boolSchema(), "max_seconds": map[string]any{"type": "integer", "minimum": 5, "maximum": maxRecordSeconds}, "name": stringSchema(), "status": stringSchema(), "run_id": stringSchema(), "kind": enumSchema("capture", "export"), "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 200}, "confirm": boolSchema()}, "action")},
		{"mobile_record_export", "Export a ready recording for a destination. preset (raw, app_store_preview, play_promo, social_vertical, social_square, or one from export_presets_json) or custom (a preset object); variant picks the size (app_store_preview: iphone, iphone_home_large, iphone_home_medium, ipad, ipad_9_7, mac, apple_tv); orientation and fit (pad|crop|stretch) override; trim with from/to seconds or from_mark/to_mark. Runs in the background; poll mobile_record(get) until ready, then read checks and valid.", schema(map[string]any{"recording_id": stringSchema(), "preset": stringSchema(), "custom": map[string]any{"type": "object", "additionalProperties": true}, "variant": stringSchema(), "orientation": enumSchema("portrait", "landscape"), "fit": enumSchema("pad", "crop", "stretch"), "from": map[string]any{"type": "number", "minimum": 0}, "to": map[string]any{"type": "number", "minimum": 0}, "from_mark": stringSchema(), "to_mark": stringSchema()}, "recording_id")},
		{"mobile_test_run", "Start a deterministic smoke test. Steps execute sequentially with screenshots; params hold action arguments. assert_text/wait_for_text match UI source; timeout_ms is bounded to 30 seconds. wait pauses params.ms (≤30000); record_mark adds params.name as a video marker; wait_for_app polls until params.app_id is installed (timeout_ms ≤300000); install accepts params.source=store|beta. record=true or {quality, audio} films the whole run with a marker per step (report recording_id). Returns run_id.", schema(map[string]any{"device_id": stringSchema(), "name": stringSchema(), "build_ref": stringSchema(), "mode": enumSchema("screen", "structured"), "record": map[string]any{"type": []string{"boolean", "object"}}, "steps": map[string]any{"type": "array", "minItems": 1, "maxItems": 50, "items": schema(map[string]any{"action": enumSchema("navigate", "tap", "swipe", "text", "key", "tap_element", "context", "install", "launch", "stop", "screenshot", "assert_text", "wait_for_text", "wait", "record_mark", "wait_for_app"), "label": stringSchema(), "params": map[string]any{"type": "object", "additionalProperties": true}}, "action")}}, "device_id", "steps")},
		{"mobile_test_get", "Get a durable test report by run_id, or list recent runs when omitted.", schema(map[string]any{"run_id": stringSchema()})},
		{"mobile_test_cancel", "Request cancellation of a queued or running test.", schema(map[string]any{"run_id": stringSchema()}, "run_id")},
	}
	tools := make([]sdk.Tool, 0, len(definitions))
	for _, def := range definitions {
		name := def.name
		tools = append(tools, sdk.Tool{Name: name, Description: def.description, InputSchema: def.input, HandlerCtx: func(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
			pid, err := a.toolProject(ctx, app)
			if err != nil {
				return nil, err
			}
			v, err := a.call(ctx, pid, name, args)
			if err != nil {
				return nil, err
			}
			if name == "mobile_observe" {
				var obs Observation
				if err := decodeMap(v, &obs); err != nil {
					return nil, err
				}
				content := []sdk.MCPContent{}
				if obs.Image != "" {
					content = append(content, sdk.MCPContent{Type: "image", Data: obs.Image, MIMEType: obs.MIME})
				}
				return sdk.MCPResult{Content: content, StructuredContent: map[string]any{"width": obs.Width, "height": obs.Height, "source": obs.Source}}, nil
			}
			return v, nil
		}})
	}
	return tools
}

func (a *App) HTTPRoutes() []sdk.Route {
	routes := []sdk.Route{{Pattern: "/api/call", Handler: a.handleCall}, {Pattern: "/api/screen/", Handler: a.handleScreen}, {Pattern: "/api/artifacts/", Handler: a.handleArtifact}, {Pattern: "/api/recordings/", Handler: a.handleRecording}, {Pattern: "/api/stream/", Handler: a.handleStream}}
	assets := http.FileServer(http.FS(embeddedUI))
	serveAsset := func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".mjs.map") {
			w.Header().Set("Content-Type", "application/json")
		}
		assets.ServeHTTP(w, r)
	}
	for _, path := range []string{"/ui/MobilePanel.mjs", "/ui/MobilePanel.mjs.map", "/ui/icon.svg"} {
		routes = append(routes, sdk.Route{Pattern: path, Method: http.MethodGet, Handler: serveAsset})
	}
	return routes
}
func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	return origin == "https://"+r.Host || origin == "http://"+r.Host
}
func (a *App) handleCall(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		http.Error(w, "POST required", 405)
		return
	}
	if !sameOrigin(r) {
		writeFailure(w, problem("forbidden", "cross-origin requests are not allowed"))
		return
	}
	pid, err := a.requestProject(r)
	if err != nil {
		writeFailure(w, err)
		return
	}
	var req struct {
		Tool string         `json:"tool"`
		Args map[string]any `json:"args"`
	}
	if err := readJSON(w, r, &req); err != nil {
		writeFailure(w, problem("invalid_argument", "invalid JSON request"))
		return
	}
	if internalTool(req.Tool) {
		writeFailure(w, problem("forbidden", "unknown tool"))
		return
	}
	if req.Tool == "mobile_stream" && req.Args != nil && str(req.Args, "owner") == "" {
		if who := viewerIdentity(r); who != "" {
			req.Args["owner"] = who
		}
	}
	result, err := a.call(r.Context(), pid, req.Tool, req.Args)
	if err != nil {
		writeFailure(w, err)
		return
	}
	writeJSON(w, result)
}
func (a *App) handleScreen(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		http.Error(w, "GET required", 405)
		return
	}
	pid, err := a.requestProject(r)
	if err != nil {
		writeFailure(w, err)
		return
	}
	sid := strings.TrimPrefix(r.URL.Path, "/api/screen/")
	v, err := a.call(r.Context(), pid, "mobile_observe", map[string]any{"session_id": sid})
	if err != nil {
		writeFailure(w, err)
		return
	}
	var obs Observation
	if err = decodeMap(v, &obs); err != nil {
		writeFailure(w, err)
		return
	}
	b, err := base64.StdEncoding.DecodeString(obs.Image)
	if err != nil {
		writeFailure(w, err)
		return
	}
	writePNG(w, b)
}
func (a *App) handleArtifact(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		http.Error(w, "GET required", 405)
		return
	}
	pid, err := a.requestProject(r)
	if err != nil {
		writeFailure(w, err)
		return
	}
	aid := strings.TrimPrefix(r.URL.Path, "/api/artifacts/")
	reader, ok := a.executor.(interface {
		Evidence(context.Context, string, string) ([]byte, error)
	})
	if !ok {
		writeFailure(w, errors.New("artifact reader is unavailable"))
		return
	}
	b, err := reader.Evidence(r.Context(), pid, aid)
	if err != nil {
		writeFailure(w, err)
		return
	}
	writePNG(w, b)
}
func writePNG(w http.ResponseWriter, b []byte) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(b)
}
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}
func writeFailure(w http.ResponseWriter, err error) {
	code := errorCode(err)
	status := http.StatusBadGateway
	switch code {
	case "invalid_argument":
		status = 400
	case "forbidden":
		status = 403
	case "not_found":
		status = 404
	case "device_unavailable", "device_busy", "session_inactive", "session_expired", "session_stopped", "setup_in_progress", "device_locked":
		status = 409
	case "unsupported", "setup_required", "invalid_configuration", "secret_unavailable":
		status = 422
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(apiError{Code: code, Message: err.Error()})
}
func readJSON(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("request must contain one JSON value")
	}
	return nil
}

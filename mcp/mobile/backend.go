package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxImage = 12 << 20
const maxSource = 4 << 20

// Chrome uses the calling application's ID to find its existing tab.
const browserAppIDExtra = "com.android.browser.application_id"
const mobileBrowserAppID = "ai.apteva.mobile"

type runnerConfig struct {
	AppiumURL     string
	DevicesJSON   string
	AndroidDriver string
	IOSDriver     string
	IOSTeamID     string
	ArtifactDir   string
	LockDir       string
	ToolDir       string
	// Zero disables the loops (tests). Sidecar and runner set 3 s / 10 s.
	PresenceInterval time.Duration
	HealthInterval   time.Duration
	// OfflineGrace is how long a paused session waits for its phone.
	OfflineGrace time.Duration
	// StreamViewers caps concurrent live-video viewers per session.
	StreamViewers int
	// BlockedKeycodes are Android keycodes mobile_action(key) refuses.
	BlockedKeycodes map[int]bool
	// CleanSystemApps are system apps whose data clean may clear when named
	// in clear_data (browser, messages, contacts, gallery, mail).
	CleanSystemApps []string
}

// Device commands never run in a host shell. ADB's *remote* shell still
// interprets its command, so every argument is separately POSIX-quoted.
type commandFunc func(context.Context, string, ...string) ([]byte, error)
type limitedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.limit {
		return 0, errors.New("command output limit exceeded")
	}
	return b.Buffer.Write(p)
}

// commandLimit bounds one device command. Copying an app of up to 512 MB over
// USB takes longer, so installs raise it through withCommandLimit.
var commandLimit = 45 * time.Second

const installLimit = 10 * time.Minute

type commandLimitKey struct{}

func withCommandLimit(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, commandLimitKey{}, d)
}

// isFileInstall reports an install of a runner file, as opposed to a store
// install, which only taps Install on the phone.
func isFileInstall(tool string, args map[string]any) bool {
	source := str(args, "source")
	return tool == "mobile_app" && str(args, "action") == "install" && (source == "" || source == "artifact")
}

func runCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	limit := commandLimit
	if d, ok := ctx.Value(commandLimitKey{}).(time.Duration); ok {
		limit = d
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var out limitedBuffer
	out.limit = 18 << 20
	var stderr limitedBuffer
	stderr.limit = 8192
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%s failed: %s", name, strings.TrimSpace(stderr.String()))
	}
	return out.Bytes(), nil
}
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

type drivers struct {
	ignored      sync.Map
	privateRoot  string
	cfg          runnerConfig
	command      commandFunc
	commandInput func(context.Context, []byte, string, ...string) ([]byte, error)
	http         *http.Client
	helperMu     sync.Mutex
	helpers      sync.Map // serials that have this version's helper jar
	ios          iosRunners
}

func newDrivers(cfg runnerConfig) *drivers {
	return &drivers{cfg: cfg, command: runCommand, commandInput: runPrivateCommand, http: &http.Client{Timeout: 120 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func (d *drivers) disconnected(serial string) bool { _, ok := d.ignored.Load(serial); return ok }
func (d *drivers) adb(ctx context.Context, serial string, args ...string) ([]byte, error) {
	if d.disconnected(serial) {
		return nil, problem("device_unavailable", "simulated disconnect")
	}
	return d.command(ctx, "adb", append([]string{"-s", serial}, args...)...)
}
func (d *drivers) shell(ctx context.Context, serial string, args ...string) ([]byte, error) {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = shellQuote(a)
	}
	return d.adb(ctx, serial, "shell", strings.Join(quoted, " "))
}

func (d *drivers) devices(ctx context.Context) ([]Device, []string, error) {
	devices := []Device{}
	diagnostics := []string{}
	seen := map[string]bool{}
	serials := map[string]bool{}
	if raw := strings.TrimSpace(d.cfg.DevicesJSON); raw != "" {
		if err := json.Unmarshal([]byte(raw), &devices); err != nil {
			return nil, nil, problem("invalid_configuration", "devices_json must be an array of device objects")
		}
		for i := range devices {
			v := &devices[i]
			if v.ID == "" || v.UDID == "" || (v.Platform != "android" && v.Platform != "ios") || seen[v.ID] || serials[v.Platform+":"+v.UDID] {
				return nil, nil, problem("invalid_configuration", "devices_json requires unique id and platform/udid, and platform android or ios")
			}
			seen[v.ID] = true
			serials[v.Platform+":"+v.UDID] = true
			if v.Name == "" {
				v.Name = v.ID
			}
			if v.Driver == "" {
				v.Driver = "appium"
				if v.Platform == "ios" && d.nativeIOS() {
					v.Driver = driverXCTest
				}
				if v.Platform == "android" && d.cfg.AndroidDriver != "appium" {
					v.Driver = "adb"
				}
			}
			if (v.Driver != "adb" && v.Driver != "appium" && v.Driver != driverXCTest) || (v.Platform == "ios" && v.Driver == "adb") || (v.Platform == "android" && v.Driver == driverXCTest) {
				return nil, nil, problem("invalid_configuration", "unsupported device driver")
			}
			v.State = "configured"
			v.Capabilities = append(capabilities(v.Driver), d.recordCapabilities(*v)...)
			if v.Driver == "appium" && d.cfg.AppiumURL == "" {
				v.State = "setup_required"
				v.Hint = "Configure appium_url and prepare the device on that Appium host."
			}
			if v.Driver == driverXCTest && !d.nativeIOS() {
				v.State = "setup_required"
				v.Hint = "The native iOS driver needs Mobile running on a Mac with Xcode."
			}
		}
	}
	out, err := d.command(ctx, "adb", "devices", "-l")
	if err != nil {
		diagnostics = append(diagnostics, "ADB discovery unavailable. Install Android Platform Tools; authorize the phone. Configured Appium devices remain usable.")
	} else {
		for _, line := range strings.Split(string(out), "\n") {
			f := strings.Fields(line)
			if len(f) < 2 || f[0] == "List" || strings.HasPrefix(f[0], "*") {
				continue
			}
			if d.disconnected(f[0]) {
				f[1] = "offline"
			}
			if serials["android:"+f[0]] {
				for i := range devices {
					if devices[i].Platform == "android" && devices[i].UDID == f[0] && devices[i].Driver == "adb" {
						devices[i].State = adbState(f[1])
						if f[1] != "device" {
							devices[i].Hint = "Unlock the phone and authorize debugging, or reconnect it."
						}
					}
				}
				continue
			}
			name := f[0]
			for _, x := range f[2:] {
				if strings.HasPrefix(x, "model:") {
					name = strings.ReplaceAll(strings.TrimPrefix(x, "model:"), "_", " ")
				}
			}
			driver := "adb"
			if d.cfg.AndroidDriver == "appium" {
				driver = "appium"
			}
			v := Device{ID: "android:" + f[0], UDID: f[0], Name: name, Platform: "android", Physical: !strings.HasPrefix(f[0], "emulator-"), Driver: driver, State: adbState(f[1])}
			v.Capabilities = append(capabilities(driver), d.recordCapabilities(v)...)
			if f[1] != "device" {
				v.Hint = "Unlock the phone and authorize debugging, or reconnect it."
			}
			if driver == "appium" && d.cfg.AppiumURL == "" {
				v.State = "setup_required"
				v.Hint = "Set appium_url."
			}
			if seen[v.ID] {
				return nil, nil, problem("invalid_configuration", "configured device id conflicts with discovered Android id")
			}
			devices = append(devices, v)
		}
	}
	if d.nativeIOS() {
		taken := map[string]bool{}
		for _, v := range devices {
			taken[v.ID] = true
			if v.Platform == "ios" {
				taken["ios:"+v.UDID] = true
				taken["ios-sim:"+v.UDID] = true
			}
		}
		found, diag := d.iosDevices(ctx, taken)
		devices = append(devices, found...)
		diagnostics = append(diagnostics, diag...)
	} else if d.cfg.AppiumURL != "" {
		diagnostics = append(diagnostics, "iOS and remote Appium devices must be registered in devices_json. iOS requires a prepared device and signed WebDriverAgent; use a Mac/Xcode runner for the supported setup.")
	} else {
		diagnostics = append(diagnostics, "Run Mobile on a Mac with Xcode for native iOS control, or set appium_url and devices_json for iOS through Appium.")
	}
	return devices, diagnostics, nil
}
func adbState(s string) string {
	if s == "device" {
		return "ready"
	}
	return s
}
func capabilities(driver string) []string {
	out := []string{"screen", "tap", "swipe", "text", "navigate", "install", "launch", "stop", "uninstall", "source"}
	switch driver {
	case "adb":
		// replace_text_resizable: a replaced field may wrap its text and change
		// height; verification matches its shape and returns the new bounds.
		// selection_state: UI source carries checkable/checked/selected/scrollable
		// on both the bundled collector and the uiautomator dump fallback.
		out = append(out, "keep_awake", "replace_text", "replace_text_resizable", "lock_state", "wake", "deep_clean", "stream_owner", "source_only", "secure_text", "selection_state", "long_press", "drag", "keycode", "wait_for", "health", "baseline")
	case "appium":
		out = append(out, "structured", "elements", "contexts")
	case driverXCTest:
		out = append(out, "elements", "keep_awake")
	}
	return out
}

func (d *drivers) Open(ctx context.Context, v Device, mode string) (string, error) {
	if v.State != "ready" && v.State != "configured" {
		return "", problem("device_unavailable", "device is "+v.State+": "+v.Hint)
	}
	if v.Driver == "adb" {
		if mode == "structured" {
			return "", problem("unsupported", "structured mode requires the Appium driver")
		}
		_, err := d.adb(ctx, v.UDID, "get-state")
		return "", err
	}
	if v.Driver == driverXCTest {
		if mode == "structured" {
			return "", problem("unsupported", "structured mode requires the Appium driver")
		}
		// The runner stays warm across sessions; Close does not stop it.
		// Return progress promptly instead of holding the HTTP request through
		// a first-time Xcode build; the panel retries automatically.
		prepareCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		_, err := d.runner(prepareCtx, v)
		return "", err
	}
	if d.cfg.AppiumURL == "" {
		return "", problem("setup_required", "appium_url is required")
	}
	driver := "UiAutomator2"
	platform := "Android"
	if v.Platform == "ios" {
		driver = "XCUITest"
		platform = "iOS"
	}
	caps := map[string]any{"platformName": platform, "appium:automationName": driver, "appium:udid": v.UDID, "appium:noReset": true, "appium:newCommandTimeout": 900}
	if mode == "structured" {
		browser := v.Browser
		if browser == "" {
			browser = "Chrome"
			if v.Platform == "ios" {
				browser = "Safari"
			}
		}
		caps["browserName"] = browser
	} else {
		caps["appium:autoLaunch"] = false
	}
	var response struct {
		Value struct {
			SessionID string `json:"sessionId"`
		} `json:"value"`
		SessionID string `json:"sessionId"`
	}
	err := d.wire(ctx, "POST", "/session", map[string]any{"capabilities": map[string]any{"alwaysMatch": caps, "firstMatch": []any{map[string]any{}}}}, &response)
	if err != nil {
		return "", err
	}
	sid := response.Value.SessionID
	if sid == "" {
		sid = response.SessionID
	}
	if sid == "" {
		return "", errors.New("Appium returned no session id")
	}
	return sid, nil
}
func (d *drivers) Close(ctx context.Context, s Session) error {
	if s.ProviderID == "" || s.Device.Driver == "adb" || s.Device.Driver == driverXCTest {
		return nil
	}
	err := d.wire(ctx, "DELETE", "/session/"+url.PathEscape(s.ProviderID), nil, nil)
	if errorCode(err) == "invalid session id" {
		return nil
	}
	return err
}
func (d *drivers) wire(ctx context.Context, method, path string, body any, target any) error {
	u, err := url.Parse(d.cfg.AppiumURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.RawQuery != "" || u.Fragment != "" {
		return problem("invalid_configuration", "appium_url must be an HTTP(S) base URL")
	}
	u.Path = strings.TrimRight(u.Path, "/") + path
	var data io.Reader
	if body != nil {
		b, e := json.Marshal(body)
		if e != nil {
			return e
		}
		data = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), data)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := d.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return problem("infrastructure_error", "cannot reach Appium; verify the runner's appium_url and server health")
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 18<<20+1))
	if err != nil {
		return err
	}
	if len(b) > 18<<20 {
		return errors.New("Appium response exceeds limit")
	}
	var envelope struct {
		Value struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		} `json:"value"`
	}
	_ = json.Unmarshal(b, &envelope)
	if res.StatusCode >= 300 || envelope.Value.Error != "" {
		code := envelope.Value.Error
		if code == "" {
			code = "infrastructure_error"
		}
		return problem(code, "Appium operation failed ("+code+"); inspect the Appium server log for details")
	}
	if target != nil {
		return json.Unmarshal(b, target)
	}
	return nil
}
func (d *drivers) sessionWire(ctx context.Context, s Session, method, path string, body any) (any, error) {
	var res struct {
		Value any `json:"value"`
	}
	err := d.wire(ctx, method, "/session/"+url.PathEscape(s.ProviderID)+path, body, &res)
	return res.Value, err
}
func (d *drivers) script(ctx context.Context, s Session, name string, args map[string]any) (any, error) {
	return d.sessionWire(ctx, s, "POST", "/execute/sync", map[string]any{"script": "mobile: " + name, "args": []any{args}})
}

func observation(b []byte, source string) (Observation, error) {
	if len(b) > maxImage {
		return Observation{}, errors.New("screenshot exceeds 12 MiB")
	}
	c, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || format != "png" || c.Width <= 0 || c.Height <= 0 || c.Width > 16384 || c.Height > 16384 {
		return Observation{}, errors.New("invalid device PNG screenshot")
	}
	return Observation{Image: base64.StdEncoding.EncodeToString(b), MIME: "image/png", Source: source, Width: c.Width, Height: c.Height}, nil
}
func (d *drivers) Observe(ctx context.Context, s Session, source bool) (Observation, error) {
	var png []byte
	var tree string
	var err error
	if s.Device.Driver == driverXCTest {
		return d.xctestObserve(ctx, s, source)
	}
	if s.Device.Driver == "adb" {
		png, err = d.adb(ctx, s.Device.UDID, "exec-out", "screencap", "-p")
		if err != nil {
			return Observation{}, err
		}
		if source {
			tree, err = d.androidSource(ctx, s)
			if err != nil {
				return Observation{}, err
			}
		}
	} else {
		v, e := d.sessionWire(ctx, s, "GET", "/screenshot", nil)
		if e != nil {
			return Observation{}, e
		}
		b64, ok := v.(string)
		if !ok {
			return Observation{}, errors.New("Appium returned invalid screenshot")
		}
		png, err = base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return Observation{}, err
		}
		if source {
			v, e := d.sessionWire(ctx, s, "GET", "/source", nil)
			if e != nil {
				return Observation{}, e
			}
			tree, _ = v.(string)
		}
	}
	if len(tree) > maxSource {
		return Observation{}, errors.New("UI source exceeds 4 MiB")
	}
	return observation(png, tree)
}

func validateURL(raw string) error {
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return problem("invalid_argument", "url must be HTTP(S), with no embedded credentials")
	}
	if len(raw) > 8192 {
		return problem("invalid_argument", "url is too long")
	}
	return nil
}

var appIDPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,254}$`)

func appID(args map[string]any) (string, error) {
	v, err := requireString(args, "app_id")
	if err != nil {
		return "", err
	}
	if !appIDPattern.MatchString(v) {
		return "", problem("invalid_argument", "invalid app_id")
	}
	return v, nil
}

func (d *drivers) Action(ctx context.Context, s Session, action string, args map[string]any) (any, error) {
	if action == "secure_text" {
		return d.androidSecureText(ctx, s, args)
	}
	if raw, supplied := args["replace"]; supplied {
		replace, ok := raw.(bool)
		if !ok {
			return nil, problem("invalid_argument", "replace must be a boolean")
		}
		if replace && (action != "text" || s.Device.Driver != "adb") {
			return nil, problem("unsupported", "verified replacement is supported only for Android ADB text actions")
		}
	}
	if action == "navigate" {
		if err := validateURL(str(args, "url")); err != nil {
			return nil, err
		}
	}
	if s.Device.Driver == "adb" {
		if v, handled, err := d.adbInputExtra(ctx, s, action, args); handled {
			return v, err
		}
		return d.adbAction(ctx, s, action, args)
	}
	if s.Device.Driver == driverXCTest {
		return d.xctestAction(ctx, s, action, args)
	}
	if v, handled, err := d.appiumInputExtra(ctx, s, action, args); handled {
		return v, err
	}
	switch action {
	case "navigate":
		if s.Mode == "structured" {
			return d.sessionWire(ctx, s, "POST", "/url", map[string]any{"url": str(args, "url")})
		}
		rawURL := str(args, "url")
		if s.Device.Platform == "ios" {
			return d.script(ctx, s, "deepLink", map[string]any{"url": rawURL, "bundleId": "com.apple.mobilesafari"})
		}
		out, err := d.script(ctx, s, "startActivity", map[string]any{
			"action":  "android.intent.action.VIEW",
			"package": "com.android.chrome",
			"wait":    true,
			"uri":     shellQuote(rawURL), // UiAutomator2 passes this argument directly to adb shell.
			"extras":  [][]string{{"s", browserAppIDExtra, mobileBrowserAppID}},
		})
		if result, ok := out.(string); ok && strings.Contains(strings.ToLower(result), "unable to resolve intent") {
			return nil, problem("infrastructure_error", "Android could not open the URL in Chrome")
		}
		return nil, err
	case "tap", "swipe":
		x, e := coord(args, "x")
		if e != nil {
			return nil, e
		}
		y, e := coord(args, "y")
		if e != nil {
			return nil, e
		}
		v, e := d.sessionWire(ctx, s, "GET", "/window/rect", nil)
		if e != nil {
			return nil, e
		}
		r, ok := v.(map[string]any)
		if !ok {
			return nil, errors.New("invalid Appium window rectangle")
		}
		w, wok := number(r["width"])
		h, hok := number(r["height"])
		if !wok || !hok || w <= 0 || h <= 0 {
			return nil, errors.New("invalid Appium window size")
		}
		steps := []any{map[string]any{"type": "pointerMove", "duration": 0, "origin": "viewport", "x": int(x * (w - 1)), "y": int(y * (h - 1))}, map[string]any{"type": "pointerDown", "button": 0}}
		if action == "swipe" {
			tx, e := coord(args, "to_x")
			if e != nil {
				return nil, e
			}
			ty, e := coord(args, "to_y")
			if e != nil {
				return nil, e
			}
			steps = append(steps, map[string]any{"type": "pointerMove", "duration": 400, "origin": "viewport", "x": int(tx * (w - 1)), "y": int(ty * (h - 1))})
		}
		steps = append(steps, map[string]any{"type": "pointerUp", "button": 0})
		return d.sessionWire(ctx, s, "POST", "/actions", map[string]any{"actions": []any{map[string]any{"type": "pointer", "id": "touch", "parameters": map[string]any{"pointerType": "touch"}, "actions": steps}}})
	case "text":
		text, e := requireString(args, "text")
		if e != nil {
			return nil, e
		}
		v, e := d.sessionWire(ctx, s, "GET", "/element/active", nil)
		if e != nil {
			return nil, e
		}
		element, e := elementID(v)
		if e != nil {
			return nil, e
		}
		return d.sessionWire(ctx, s, "POST", "/element/"+url.PathEscape(element)+"/value", map[string]any{"text": text})
	case "key":
		key := str(args, "key")
		if key == "home" {
			if s.Device.Platform == "ios" {
				return d.script(ctx, s, "pressButton", map[string]any{"name": "home"})
			}
			return d.script(ctx, s, "pressKey", map[string]any{"keycode": 3})
		}
		if key == "back" {
			if s.Device.Platform == "android" && s.Mode == "screen" {
				return d.script(ctx, s, "pressKey", map[string]any{"keycode": 4})
			}
			return d.sessionWire(ctx, s, "POST", "/back", map[string]any{})
		}
		if key == "enter" {
			return d.sessionWire(ctx, s, "POST", "/actions", map[string]any{"actions": []any{map[string]any{"type": "key", "id": "keyboard", "actions": []any{map[string]any{"type": "keyDown", "value": "\ue007"}, map[string]any{"type": "keyUp", "value": "\ue007"}}}}})
		}
		return nil, problem("invalid_argument", "key must be home, back or enter")
	case "tap_element":
		using := str(args, "using")
		switch using {
		case "accessibility id", "id", "xpath", "css selector":
		default:
			return nil, problem("invalid_argument", "using must be accessibility id, id, xpath or css selector")
		}
		value, e := requireString(args, "value")
		if e != nil {
			return nil, e
		}
		v, e := d.sessionWire(ctx, s, "POST", "/element", map[string]any{"using": using, "value": value})
		if e != nil {
			return nil, e
		}
		element, e := elementID(v)
		if e != nil {
			return nil, e
		}
		return d.sessionWire(ctx, s, "POST", "/element/"+url.PathEscape(element)+"/click", map[string]any{})
	case "context":
		if str(args, "context") == "" {
			return d.sessionWire(ctx, s, "GET", "/contexts", nil)
		}
		return d.sessionWire(ctx, s, "POST", "/context", map[string]any{"name": str(args, "context")})
	default:
		return nil, problem("unsupported", "unsupported mobile action")
	}
}
func elementID(v any) (string, error) {
	m, ok := v.(map[string]any)
	if ok {
		for _, k := range []string{"element-6066-11e4-a52e-4f735466cecf", "ELEMENT"} {
			if s, ok := m[k].(string); ok && s != "" {
				return s, nil
			}
		}
	}
	return "", errors.New("Appium returned no element id")
}

func (d *drivers) adbAction(ctx context.Context, s Session, action string, args map[string]any) (any, error) {
	serial := s.Device.UDID
	var command []string
	switch action {
	case "navigate":
		command = []string{"am", "start", "-W", "-a", "android.intent.action.VIEW",
			"-d", str(args, "url"), "-p", "com.android.chrome", "--es", browserAppIDExtra, mobileBrowserAppID}
	case "tap", "swipe":
		x, e := coord(args, "x")
		if e != nil {
			return nil, e
		}
		y, e := coord(args, "y")
		if e != nil {
			return nil, e
		}
		width, height, e := d.screenSize(ctx, s)
		if e != nil {
			return nil, e
		}
		command = []string{"input", action, strconv.Itoa(int(x * float64(width-1))), strconv.Itoa(int(y * float64(height-1)))}
		if action == "swipe" {
			tx, e := coord(args, "to_x")
			if e != nil {
				return nil, e
			}
			ty, e := coord(args, "to_y")
			if e != nil {
				return nil, e
			}
			command = append(command, strconv.Itoa(int(tx*float64(width-1))), strconv.Itoa(int(ty*float64(height-1))), "400")
		}
	case "text":
		if boolean(args, "replace") {
			text, supplied := args["text"].(string)
			if !supplied {
				return nil, problem("invalid_argument", "replacement requires explicit text, including an empty string to clear")
			}
			return d.adbReplaceText(ctx, s, args, text)
		}
		// A slice of a longer draft can consist entirely of spaces.
		text := str(args, "text")
		if len(text) == 0 || len(text) > 8192 {
			return nil, problem("invalid_argument", "ADB text requires 1-8192 bytes")
		}
		if !asciiInput(text) {
			return d.adbAppendText(ctx, s, text)
		}
		command = []string{"input", "text", strings.ReplaceAll(text, " ", "%s")}
	case "key":
		codes := map[string]string{"home": "3", "back": "4", "enter": "66"}
		code, ok := codes[str(args, "key")]
		if !ok {
			return nil, problem("invalid_argument", "key must be home, back or enter")
		}
		command = []string{"input", "keyevent", code}
	default:
		return nil, problem("unsupported", "unsupported action; ADB supports navigate, tap, swipe, long_press, drag, text, key and wait_for")
	}
	out, e := d.shell(ctx, serial, command...)
	if e != nil {
		return nil, e
	}
	if strings.Contains(string(out), "Error:") || strings.Contains(string(out), "Exception") {
		return nil, problem("infrastructure_error", "Android rejected the action; verify the target app is installed and the phone is unlocked")
	}
	return map[string]any{"ok": true}, nil
}

var displaySizePattern = regexp.MustCompile(`\bcur=(\d{2,5})x(\d{2,5})\b`)

// screenSize is the phone's current size in input coordinates, rotation
// included. Asking the window manager takes a fraction of a screenshot, which
// stays the fallback for phones that report it differently.
func (d *drivers) screenSize(ctx context.Context, s Session) (int, int, error) {
	out, err := d.shell(ctx, s.Device.UDID, "dumpsys", "window", "displays")
	if err == nil {
		// The main display is listed first.
		if m := displaySizePattern.FindSubmatch(out); m != nil {
			w, _ := strconv.Atoi(string(m[1]))
			h, _ := strconv.Atoi(string(m[2]))
			return w, h, nil
		}
	}
	if ctx.Err() != nil {
		return 0, 0, ctx.Err()
	}
	obs, err := d.Observe(ctx, s, false)
	return obs.Width, obs.Height, err
}

func (d *drivers) installPath(raw string, v Device) (string, error) {
	platform := v.Platform
	if raw == "" {
		return "", problem("invalid_argument", "artifact is required")
	}
	root, e := filepath.EvalSymlinks(d.cfg.ArtifactDir)
	if e != nil {
		return "", problem("setup_required", "artifact directory is unavailable")
	}
	candidate := raw
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, candidate)
	}
	p, e := filepath.EvalSymlinks(candidate)
	if e != nil {
		return "", problem("invalid_argument", "artifact not found")
	}
	// Even an overly broad operator artifact directory must not expose session uploads.
	if d.privateRoot != "" {
		private, err := filepath.EvalSymlinks(d.privateRoot)
		if err != nil {
			return "", problem("setup_required", "private artifact root unavailable")
		}
		abs, _ := filepath.Abs(p)
		private, _ = filepath.Abs(private)
		if rel, err := filepath.Rel(private, abs); err != nil || filepath.IsLocal(rel) {
			return "", problem("forbidden", "use artifact_id for session files")
		}
	}
	rel, e := filepath.Rel(root, p)
	if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", problem("invalid_argument", "artifact must be inside the configured artifact directory")
	}
	ext := strings.ToLower(filepath.Ext(p))
	info, e := os.Stat(p)
	if platform == "ios" && !v.Physical && ext == ".app" && e == nil && info.IsDir() {
		return p, nil // simulator builds are .app bundles
	}
	if platform == "android" && ext != ".apk" || platform == "ios" && ext != ".ipa" {
		return "", problem("invalid_argument", "physical Android needs an APK; physical iOS needs a device-signed IPA; simulators also take a .app bundle")
	}
	if e != nil || !info.Mode().IsRegular() || info.Size() > 512<<20 {
		return "", problem("invalid_argument", "artifact must be a regular file no larger than 512 MiB")
	}
	return p, nil
}
func (d *drivers) App(ctx context.Context, s Session, action string, args map[string]any) (any, error) {
	if action == "uninstall" && !boolean(args, "confirm") {
		return nil, problem("invalid_argument", "uninstall requires confirm=true")
	}
	if action == "status" {
		app, e := appID(args)
		if e != nil {
			return nil, e
		}
		if s.Device.Driver == driverXCTest {
			return d.xctestApp(ctx, s, "status", app, "")
		}
		return d.appStatus(ctx, s, app)
	}
	if action == "install" {
		if source := str(args, "source"); source != "" && source != "artifact" {
			return d.storeInstall(ctx, s, source, args)
		}
		p, _ := ctx.Value(installArtifactKey{}).(string)
		var e error
		if p == "" {
			if _, ok := args["artifact_id"]; ok {
				return nil, problem("forbidden", "session artifact not resolved")
			}
			p, e = d.installPath(str(args, "artifact"), s.Device)
			if e != nil {
				return nil, e
			}
		}
		ctx = withCommandLimit(ctx, installLimit)
		if s.Device.Driver == driverXCTest {
			return d.xctestApp(ctx, s, "install", "", p)
		}
		if s.Device.Driver == "adb" {
			_, e = d.adb(ctx, s.Device.UDID, "install", "-r", p)
			return map[string]any{"ok": e == nil}, e
		}
		u, _ := url.Parse(d.cfg.AppiumURL)
		if u == nil || !isLoopback(u.Hostname()) {
			return nil, problem("unsupported", "install through Appium requires Appium on this runner's loopback interface, sharing its artifact filesystem")
		}
		return d.sessionWire(ctx, s, "POST", "/appium/device/install_app", map[string]any{"appPath": p})
	}
	if action != "launch" && action != "stop" && action != "uninstall" {
		return nil, problem("invalid_argument", "app action must be install, launch, stop, uninstall or status")
	}
	app, e := appID(args)
	if e != nil {
		return nil, e
	}
	if s.Device.Driver == driverXCTest {
		return d.xctestApp(ctx, s, action, app, "")
	}
	if s.Device.Driver == "adb" {
		var out []byte
		switch action {
		case "launch":
			resolved, resolveErr := d.shell(ctx, s.Device.UDID, "cmd", "package", "resolve-activity", "--brief", "-a", "android.intent.action.MAIN", "-c", "android.intent.category.LAUNCHER", app)
			if resolveErr != nil {
				return nil, resolveErr
			}
			component := ""
			for _, line := range strings.Split(string(resolved), "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, app+"/") {
					component = line
				}
			}
			if component == "" {
				return nil, problem("infrastructure_error", "no launcher activity found for this app")
			}
			out, e = d.shell(ctx, s.Device.UDID, "am", "start", "-W", "-n", component)
		case "stop":
			out, e = d.shell(ctx, s.Device.UDID, "am", "force-stop", app)
		case "uninstall":
			out, e = d.adb(ctx, s.Device.UDID, "uninstall", app)
		}
		if e == nil && (strings.Contains(string(out), "Error") || strings.Contains(string(out), "Failure") || strings.Contains(string(out), "No activities found")) {
			e = problem("infrastructure_error", "Android could not perform the app operation")
		}
		return map[string]any{"ok": e == nil}, e
	}
	path := map[string]string{"launch": "activate_app", "stop": "terminate_app", "uninstall": "remove_app"}[action]
	return d.sessionWire(ctx, s, "POST", "/appium/device/"+path, map[string]any{"appId": app})
}

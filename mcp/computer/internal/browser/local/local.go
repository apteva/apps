// Package local implements the Computer interface using a local Chrome/Chromium via CDP.
// It auto-launches Chrome if not already running.
package local

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/apteva/apps/mcp/computer/internal/browser/cdputil"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	computer "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/cdptabs"
	"github.com/apteva/apps/mcp/computer/internal/browser/checkedinput"
	"github.com/apteva/apps/mcp/computer/internal/browser/clickguard"
	"github.com/apteva/apps/mcp/computer/internal/browser/domextract"
	"github.com/apteva/apps/mcp/computer/internal/browser/downloads"
	"github.com/apteva/apps/mcp/computer/internal/browser/elementread"
	"github.com/apteva/apps/mcp/computer/internal/browser/environment"
	"github.com/apteva/apps/mcp/computer/internal/browser/fileupload"
	"github.com/apteva/apps/mcp/computer/internal/browser/navigation"
	"github.com/apteva/apps/mcp/computer/internal/browser/pagediag"
	"github.com/apteva/apps/mcp/computer/internal/browser/presentation"
	"github.com/apteva/apps/mcp/computer/internal/browser/screenmask"
	"github.com/apteva/apps/mcp/computer/internal/browser/scrolltarget"
	"github.com/apteva/apps/mcp/computer/internal/browser/selectinput"
	"github.com/apteva/apps/mcp/computer/internal/browser/selectorclick"
	"github.com/apteva/apps/mcp/computer/internal/browser/som"
	"github.com/apteva/apps/mcp/computer/internal/browser/stability"
	"github.com/apteva/apps/mcp/computer/internal/browser/temporalinput"
	"github.com/apteva/apps/mcp/computer/internal/browser/textinput"
	"github.com/apteva/apps/mcp/computer/internal/browser/videoframes"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"golang.org/x/image/draw"
)

// Options is provider-level configuration applied at every Chrome
// launch this Computer performs. The agent's per-session toggles
// (OpenOptions.Proxy in particular) compose with these to produce
// the final launch flags — see relaunchIfProxyChanged.
type Options struct {
	// ChromePath is an operator-selected executable, fixed across startup
	// retries and profile or proxy relaunches. Empty uses chromedp discovery.
	ChromePath string
	// ProxyURL, if set, makes proxy=true a meaningful agent action.
	// Schemes: http://, https://, socks5://. Inline credentials
	// (http://user:pass@host:port) are extracted and applied via
	// CDP's Fetch.authRequired handler; --proxy-server itself does
	// not accept inline creds. Without this option, agent calls of
	// browser_session(proxy=true) on the local backend return a
	// configuration error rather than silently going direct.
	ProxyURL string
}

type Computer struct {
	// uploadProgress is the phase the latest upload_file reached.
	uploadProgress *fileupload.Progress
	tabManager     *cdptabs.Manager
	tabTrackers    map[string]*stability.Tracker
	display        computer.DisplaySize
	opts           Options
	allocCtx       context.Context
	ctx            context.Context
	cancel         context.CancelFunc
	allocCancel    context.CancelFunc
	// proxyActive tracks whether the *current* Chrome process was
	// launched through ProxyURL. relaunchIfProxyChanged compares
	// this to the agent's intent on each OpenSession to decide
	// whether to tear down + relaunch.
	proxyActive bool

	// activeContextID is the Chrome user-data-dir keyed in
	// localContextsBaseDir() that the *current* Chrome process is
	// using. Empty means an ephemeral profile (chromedp default —
	// fresh cookies every launch). relaunchIfContextChanged compares
	// this to the agent's intent on each OpenSession the same way
	// relaunchIfProxyChanged does.
	activeContextID string

	// SoM (Set-of-Mark) state. Populated on every Screenshot(),
	// consumed by Execute for click/double_click
	// when the action carries a label= instead of coordinate=x,y.
	labelMu          sync.RWMutex
	lastLabels       map[int]som.Element
	stabilityTracker *stability.Tracker
	diagnostics      *pagediag.Recorder
	scrollMu         sync.RWMutex
	lastScrollResult *computer.ScrollResult
	scrollRegions    []computer.ScrollRegion

	selectMu           sync.Mutex
	lastSelectResult   *selectinput.Result
	checkedMu          sync.Mutex
	lastCheckedResult  *checkedinput.Result
	temporalMu         sync.Mutex
	lastTemporalResult *temporalinput.Result
	textMu             sync.Mutex
	lastTextResult     *textinput.SetResult

	// debugURL is Chrome's DevTools frontend URL for the active page
	// target — opening it in any browser yields a live, interactive
	// view of this Computer's Chrome (screencast + input forwarded
	// over CDP). Mirrors browserbase.Computer.DebugURL() so callers
	// can type-assert against `interface{ DebugURL() string }`
	// without caring which backend they hold. Empty if the post-launch
	// fetch failed; see WARN log line for cause.
	debugURL    string
	environment computer.EnvironmentOptions
	downloads   *downloads.Tracker
}

// pickFreePort asks the OS for an unused TCP port on loopback by
// opening a listener on :0, reading the assigned port, and closing.
// Used to pin Chrome's --remote-debugging-port to a known value so
// we can fetch the DevTools frontend URL after launch. Tiny race
// between Close and Chrome bind; in practice fine.
func pickFreePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return port, nil
}

// fetchFrontendURL queries Chrome's HTTP DevTools endpoint
// (http://127.0.0.1:<port>/json) for the list of inspectable
// targets and returns the devtoolsFrontendUrl of the first
// page-type target. That URL points at Chrome's own DevTools
// frontend, which both renders the live page and forwards input
// over CDP — opening it in another browser is enough to interact
// with the underlying Chrome.
func fetchFrontendURL(port int) (string, error) {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/json", port))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var targets []struct {
		Type                string `json:"type"`
		DevtoolsFrontendURL string `json:"devtoolsFrontendUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&targets); err != nil {
		return "", err
	}
	for _, t := range targets {
		if t.Type == "page" && t.DevtoolsFrontendURL != "" {
			return t.DevtoolsFrontendURL, nil
		}
	}
	return "", fmt.Errorf("no page target found in /json response")
}

// localContextsBaseDir returns where per-context Chrome user-data-dirs
// live. Override via APTEVA_LOCAL_CONTEXT_DIR; default ~/.apteva/local-contexts.
// Falls back to /tmp/apteva-local-contexts if HOME isn't resolvable
// (CI containers without a $HOME etc.) so we always have a usable path.
func localContextsBaseDir() string {
	if v := os.Getenv("APTEVA_LOCAL_CONTEXT_DIR"); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "/tmp/apteva-local-contexts"
	}
	return filepath.Join(home, ".apteva", "local-contexts")
}

// contextDirFor resolves a context-id to its on-disk Chrome
// user-data-dir. Does NOT create the directory; caller (launch)
// passes it to chromedp which creates it on first use.
func contextDirFor(id string) string {
	return filepath.Join(localContextsBaseDir(), id)
}

// validateContextID guards the on-disk path from path-traversal
// inputs. Empty is allowed (ephemeral profile); anything else must
// match a slug pattern. Keeps the agent from passing
// "../../../etc/passwd" as a context_id and writing Chrome state
// outside the contexts dir.
func validateContextID(id string) error {
	if id == "" {
		return nil
	}
	for _, r := range id {
		ok := (r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') ||
			r == '-' || r == '_' || r == '.'
		if !ok {
			return fmt.Errorf("invalid context_id %q: only [A-Za-z0-9._-] allowed", id)
		}
	}
	if id == "." || id == ".." || strings.HasPrefix(id, "/") {
		return fmt.Errorf("invalid context_id %q", id)
	}
	return nil
}

// reclaimSingletonLockIfStale removes Chrome's SingletonLock file
// from a context dir if it exists AND the PID it points at is not
// alive. This handles "previous run crashed and left a lock" without
// requiring the operator to clean up by hand. If the lock points at
// a live process, returns the PID and the caller surfaces a clear
// "context in use" error.
//
// SingletonLock is a symlink whose target text is "<hostname>-<pid>".
// A stale lock has a target whose pid no longer exists.
func reclaimSingletonLockIfStale(contextDir string) (alivePID int, err error) {
	lockPath := filepath.Join(contextDir, "SingletonLock")
	target, err := os.Readlink(lockPath)
	if err != nil {
		// No lock = clean to launch. ENOENT, ENOTDIR, etc. all map here.
		return 0, nil
	}
	// Target form: "hostname-12345". Pull the trailing pid.
	dash := strings.LastIndex(target, "-")
	if dash < 0 || dash == len(target)-1 {
		// Unparseable target — assume stale and remove.
		_ = os.Remove(lockPath)
		return 0, nil
	}
	pid, perr := strconv.Atoi(target[dash+1:])
	if perr != nil {
		_ = os.Remove(lockPath)
		return 0, nil
	}
	proc, ferr := os.FindProcess(pid)
	if ferr != nil {
		_ = os.Remove(lockPath)
		return 0, nil
	}
	// On Unix, Signal(0) is the canonical "is this PID alive" probe.
	// Returns nil if the process exists (and we can signal it),
	// "process already finished" otherwise.
	if sigErr := proc.Signal(syscall.Signal(0)); sigErr != nil {
		_ = os.Remove(lockPath)
		return 0, nil
	}
	// Lock is held by a live process — caller should error out.
	return pid, nil
}

// New creates a local Chrome-backed Computer with no provider options.
// Launches headed if DISPLAY is set, headless otherwise.
func New(display computer.DisplaySize) (*Computer, error) {
	return NewWithOptions(display, Options{})
}

// NewWithOptions creates a local Chrome-backed Computer with the
// given provider options. Eager: Chrome launches before the call
// returns. Use the returned Computer's OpenSession to toggle
// per-session settings (currently: proxy on/off when ProxyURL is
// configured).
//
// The eager launch happens WITHOUT the proxy applied; the agent's
// browser_session(open, proxy=true) triggers a relaunch through the
// configured ProxyURL. This keeps cold-start fast for direct
// connections and only pays the relaunch cost when the agent
// actually asks for a proxy.
func NewWithOptions(display computer.DisplaySize, opts Options) (*Computer, error) {
	return NewWithOptionsContext(context.Background(), display, opts)
}

// NewWithOptionsContext bounds startup without binding a live browser to the open request.
func NewWithOptionsContext(request context.Context, display computer.DisplaySize, opts Options) (*Computer, error) {
	c := &Computer{
		display: display,
		opts:    opts,
	}
	if err := c.launch(request, false, ""); err != nil {
		return nil, err
	}
	return c, nil
}

// launch (re)starts Chrome. useProxy=true wires the configured
// ProxyURL into the allocator; false launches direct. Caller is
// responsible for c.Close()ing the previous context first when
// relaunching — see relaunchIfProxyChanged.
func (c *Computer) launch(request context.Context, useProxy bool, contextID string) error {
	return retryStartup(request, func() error {
		return c.launchOnce(request, useProxy, contextID)
	})
}

func (c *Computer) launchOnce(request context.Context, useProxy bool, contextID string) error {
	display := c.display
	// Mac and Windows always have a display; Linux needs DISPLAY set
	headless := runtime.GOOS == "linux" && os.Getenv("DISPLAY") == ""
	if os.Getenv("APTEVA_HEADLESS_BROWSER") == "1" {
		headless = true
	}

	proxyTag := "off"
	if useProxy && c.opts.ProxyURL != "" {
		proxyTag = "on"
	}
	fmt.Fprintf(os.Stderr, "[BROWSER] start: goos=%s goarch=%s headless=%v display=%dx%d DISPLAY=%q APTEVA_HEADLESS_BROWSER=%q chrome_path=%q proxy=%s\n",
		runtime.GOOS, runtime.GOARCH, headless,
		display.Width, display.Height,
		os.Getenv("DISPLAY"), os.Getenv("APTEVA_HEADLESS_BROWSER"),
		c.opts.ChromePath, proxyTag,
	)

	// In headed mode the OS window has a real chrome bar (tabs, address
	// bar) ~140px tall that eats into the visible area. Pad the window
	// height in headed mode only so a human watching sees the same
	// 1600×800 viewport the agent does. Headless mode has no chrome,
	// so the request maps 1:1 with no padding.
	winW, winH := display.Width, display.Height
	if !headless {
		winH += 140
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.WindowSize(winW, winH),
		chromedp.Flag("no-first-run", true),
		chromedp.Flag("no-default-browser-check", true),
		chromedp.Flag("disable-extensions", true),
		chromedp.Flag("disable-popup-blocking", true),
		// Avoid the headed/headless automation tells most bot
		// detectors trip on. Suppresses the "Chrome is being
		// controlled by automated test software" infobar (which
		// also exposes navigator.webdriver) and the auto-enabled
		// AutomationControlled blink feature.
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("enable-automation", false),
	)
	if c.opts.ChromePath != "" {
		opts = append(opts, chromedp.ExecPath(c.opts.ChromePath))
		// Chrome must not inherit the sidecar's gateway token or configuration.
		var clear []string
		for _, entry := range os.Environ() {
			key, _, _ := strings.Cut(entry, "=")
			if strings.HasPrefix(key, "APTEVA_") {
				clear = append(clear, key+"=")
			}
		}
		opts = append(opts, chromedp.Env(clear...))
	}
	if headless {
		// "new" is Chrome 109+'s rendering-equal headless mode —
		// shares the same pipeline as headed Chrome, so most JS
		// fingerprint differences disappear. Falls back to legacy
		// headless on older Chromiums via APTEVA_HEADLESS_MODE=old.
		mode := "new"
		if v := os.Getenv("APTEVA_HEADLESS_MODE"); v != "" {
			mode = v
		}
		opts = append(opts,
			chromedp.Flag("headless", mode),
			chromedp.Flag("disable-gpu", true),
		)
	}
	// --no-sandbox is required on Linux (root/containers) but on Windows
	// it breaks the network service IPC: Chrome launches and CDP connects,
	// but every navigation fails with ERR_CONNECTION_RESET because the
	// network service can't initialize without the sandbox scaffolding.
	if os.Getenv("APTEVA_CHROME_NO_SANDBOX") == "1" {
		opts = append(opts, chromedp.Flag("no-sandbox", true))
	}

	// Windows-specific workarounds for ERR_CONNECTION_RESET. These target
	// the three most common causes on Windows when Chrome launches but
	// connections are reset at the TCP/TLS layer:
	//   1. QUIC handshake rejected by corporate middleboxes / some AVs —
	//      Chrome tries QUIC first for many hosts, hits RST, should fall
	//      back to TCP but the reset bubbles up. Disable QUIC to force TCP.
	//   2. Antivirus / Defender hooking Chrome's network service sandbox.
	//      Disabling NetworkServiceSandbox lets the network service run
	//      without the Win32k lockdown that some AVs incompatibly filter.
	//   3. System proxy auto-detection (WPAD) finding a broken/blocking
	//      proxy; we do NOT default to --no-proxy-server because many
	//      legitimate users need system proxies, but it's exposed below.
	// Skippable via APTEVA_CHROME_DEFAULT_WIN=0 if they turn out to hurt.
	if runtime.GOOS == "windows" && os.Getenv("APTEVA_CHROME_DEFAULT_WIN") != "0" {
		opts = append(opts,
			chromedp.Flag("disable-quic", true),
			chromedp.Flag("disable-features", "NetworkServiceSandbox,RendererCodeIntegrity"),
		)
	}

	// Escape hatch: pass arbitrary Chrome flags via env var, e.g.
	//   APTEVA_CHROME_FLAGS="--no-proxy-server --disable-features=UseDnsHttpsSvcb"
	// Useful for quickly validating a fix on a user machine without a
	// rebuild cycle. Flags may be space-separated; only --key / --key=value
	// forms are supported (no quoted values).
	if extra := os.Getenv("APTEVA_CHROME_FLAGS"); extra != "" {
		for _, tok := range strings.Fields(extra) {
			tok = strings.TrimPrefix(tok, "--")
			if eq := strings.IndexByte(tok, '='); eq >= 0 {
				opts = append(opts, chromedp.Flag(tok[:eq], tok[eq+1:]))
			} else {
				opts = append(opts, chromedp.Flag(tok, true))
			}
		}
		fmt.Fprintf(os.Stderr, "[BROWSER] APTEVA_CHROME_FLAGS=%q applied\n", extra)
	}

	// Wire the configured proxy when the agent (or operator) asked
	// for it. parseProxyURL strips inline credentials so the
	// --proxy-server flag stays clean; the creds are then handed to
	// the Fetch.authRequired listener registered after launch.
	var proxyUser, proxyPass string
	if useProxy {
		if c.opts.ProxyURL == "" {
			return fmt.Errorf("local chrome: proxy requested but Options.ProxyURL is empty")
		}
		serverPart, user, pass, perr := parseProxyURL(c.opts.ProxyURL)
		if perr != nil {
			return fmt.Errorf("local chrome: invalid ProxyURL: %w", perr)
		}
		opts = append(opts, chromedp.Flag("proxy-server", serverPart))
		proxyUser, proxyPass = user, pass
	}

	// Pin Chrome's remote debugging endpoint to a known port on
	// loopback. chromedp would otherwise pass --remote-debugging-port=0
	// and parse the port from stderr internally without exposing it,
	// so we wouldn't be able to reach /json afterwards. Bound to
	// 127.0.0.1 — never expose CDP to non-loopback without an auth proxy.
	debugPort, err := pickFreePort()
	if err != nil {
		return fmt.Errorf("local chrome: pick debug port: %w", err)
	}
	opts = append(opts,
		chromedp.Flag("remote-debugging-port", strconv.Itoa(debugPort)),
		chromedp.Flag("remote-debugging-address", "127.0.0.1"),
		// Chrome 111+ rejects CDP WebSocket upgrades whose Origin
		// header isn't on this allowlist (CSRF protection for
		// localhost-bound CDP). Since the port is already 127.0.0.1
		// only, allowing any origin doesn't widen the attack surface;
		// it just lets our local viewer page (served from a different
		// loopback port) actually connect.
		chromedp.Flag("remote-allow-origins", "http://localhost:"+strconv.Itoa(debugPort)),
	)

	// Persistent context: when the agent passed a context_id, point
	// Chrome's user-data-dir at the per-context directory on disk so
	// cookies / localStorage / IndexedDB survive between launches.
	// Empty contextID = ephemeral profile (chromedp default).
	if contextID != "" {
		dir := contextDirFor(contextID)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("local chrome: create context dir %s: %w", dir, err)
		}
		// Reclaim a stale SingletonLock left behind by a prior crash;
		// surface a clear error if a live process owns this context.
		if pid, _ := reclaimSingletonLockIfStale(dir); pid > 0 {
			return fmt.Errorf("local chrome: context %q is in use by PID %d (Chrome SingletonLock held); close it or pick a different context_id", contextID, pid)
		}
		opts = append(opts, chromedp.UserDataDir(dir))
		fmt.Fprintf(os.Stderr, "[BROWSER] context=%s user-data-dir=%s\n", contextID, dir)
	}

	fmt.Fprintf(os.Stderr, "[BROWSER] allocator opts count=%d (no-sandbox=%v win-defaults=%v)\n",
		len(opts), os.Getenv("APTEVA_CHROME_NO_SANDBOX") == "1",
		runtime.GOOS == "windows" && os.Getenv("APTEVA_CHROME_DEFAULT_WIN") != "0")

	lifetime, stopBrowser := context.WithCancel(context.Background())
	allocCtx, release := chromedp.NewExecAllocator(lifetime, opts...)
	allocCancel := func() { stopBrowser(); release() }
	ctx, cancel := chromedp.NewContext(allocCtx)

	// Stop a pending launch if the caller goes away. Detach the hook once
	// connected so completion of the open request leaves the session alive.
	stop := context.AfterFunc(request, stopBrowser)
	err = chromedp.Run(ctx)
	if !stop() || request.Err() != nil || err != nil {
		stopBrowser()
		cancel()
		allocCancel()
		if request.Err() != nil {
			return request.Err()
		}
		return &handshakeError{fmt.Errorf("local chrome: failed to start: %w (goos=%s)", err, runtime.GOOS)}
	}
	downloadDir, err := os.MkdirTemp("", "apteva-computer-downloads-")
	if err != nil {
		cancel()
		allocCancel()
		return fmt.Errorf("local chrome: create download directory: %w", err)
	}
	downloadTracker := downloads.New(downloads.Options{Directory: downloadDir, Lifetime: allocCtx})
	if err := downloadTracker.Attach(ctx); err != nil {
		_ = downloadTracker.Close()
		cancel()
		allocCancel()
		return fmt.Errorf("local chrome: enable downloads: %w", err)
	}
	downloadReady := false
	defer func() {
		if !downloadReady {
			_ = downloadTracker.Close()
		}
	}()

	// Proxy auth: Chrome can't accept inline credentials in the
	// --proxy-server flag, so we intercept the proxy's 407 challenge
	// via Fetch.authRequired and respond with the parsed creds.
	// Without this, an http://user:pass@proxy URL would simply 407
	// every request. Skipped when the proxy needs no auth.
	if useProxy && (proxyUser != "" || proxyPass != "") {
		if err := cdputil.Run(ctx, fetch.Enable().WithHandleAuthRequests(true)); err != nil {
			cancel()
			allocCancel()
			return fmt.Errorf("local chrome: enable Fetch domain for proxy auth: %w", err)
		}
		c.installProxyAuthHandler(ctx, proxyUser, proxyPass)
	}

	// Pin the viewport to exactly the requested size via CDP's
	// Emulation.setDeviceMetricsOverride. chromedp.WindowSize() sets the
	// OS window dimensions, but Chrome (even in headless mode) reserves
	// a default toolbar height inside its layout, so the actual viewport
	// ends up ~140px shorter than requested. This override bypasses
	// window sizing entirely — same approach Puppeteer and Playwright
	// use — so window.innerWidth/innerHeight match exactly what the
	// caller asked for. mobile=false keeps desktop layout; deviceScaleFactor=1
	// avoids retina double-pixel screenshots that would then need
	// downscaling in scaleToDisplay.
	if err := cdputil.Run(ctx,
		emulation.SetDeviceMetricsOverride(
			int64(display.Width), int64(display.Height), 1, false,
		),
	); err != nil {
		cancel()
		allocCancel()
		return fmt.Errorf("local chrome: failed to set viewport: %w", err)
	}

	// Inject the stealth patch as a new-document script so it runs
	// before any page JS, including pre-CSP inline blocks. This
	// covers ~80% of off-the-shelf bot-detection libraries
	// (Cloudflare's challenge JS, generic webdriver-checkers, etc.).
	// Failures here are non-fatal: a launched-but-unstealthed Chrome
	// is still useful for friendly sites.
	if err := cdputil.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		_, err := page.AddScriptToEvaluateOnNewDocument(stealthScript).Do(ctx)
		return err
	})); err != nil {
		fmt.Fprintf(os.Stderr, "[BROWSER] WARN: stealth script install failed: %v\n", err)
	}

	// Verify the override stuck.
	var vpWidth, vpHeight int
	cdputil.Run(ctx, chromedp.Evaluate(`window.innerWidth`, &vpWidth))
	cdputil.Run(ctx, chromedp.Evaluate(`window.innerHeight`, &vpHeight))

	// User agent + process identity. Useful when diagnosing sandbox /
	// elevation issues ("running as Admin" on Windows refuses to sandbox).
	var ua string
	cdputil.Run(ctx, chromedp.Evaluate(`navigator.userAgent`, &ua))

	// UA rewrite: even with --headless=new, some Chromium builds
	// still leak "HeadlessChrome" in the UA string. Stripping it via
	// Network.SetUserAgentOverride is cheap insurance — the UA value
	// is what server-side fingerprinting reads, and Sec-CH-UA gets
	// patched in the same call when sets the right metadata.
	if strings.Contains(ua, "HeadlessChrome") {
		fixed := strings.ReplaceAll(ua, "HeadlessChrome", "Chrome")
		if err := cdputil.Run(ctx, emulation.SetUserAgentOverride(fixed)); err == nil {
			ua = fixed
		}
	}

	if u, ferr := fetchFrontendURL(debugPort); ferr == nil {
		c.debugURL = u
	} else {
		fmt.Fprintf(os.Stderr, "[BROWSER] WARN: debug URL fetch failed: %v\n", ferr)
	}

	fmt.Fprintf(os.Stderr, "[BROWSER] Chrome launched: requested=%dx%d viewport=%dx%d headless=%v proxy=%s\n",
		display.Width, display.Height, vpWidth, vpHeight, headless, proxyTag)
	fmt.Fprintf(os.Stderr, "[BROWSER] pid=%d uid=%d ua=%q debug=%s\n", os.Getpid(), os.Getuid(), ua, c.debugURL)

	c.ctx = ctx
	c.attachStabilityTracker()
	c.cancel = cancel
	c.allocCtx = allocCtx
	c.allocCancel = allocCancel
	c.proxyActive = useProxy
	c.activeContextID = contextID
	c.downloads = downloadTracker
	downloadReady = true
	return nil
}

// parseProxyURL splits a proxy URL into the bare scheme://host:port
// (which Chrome's --proxy-server accepts) and any inline credentials
// (which it does not). socks5://, http://, https:// all supported.
// A bare host:port is treated as http://host:port.
func parseProxyURL(raw string) (server, user, pass string, err error) {
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", "", err
	}
	if u.Host == "" {
		return "", "", "", fmt.Errorf("missing host in %q", raw)
	}
	if u.User != nil {
		user = u.User.Username()
		pass, _ = u.User.Password()
	}
	return u.Scheme + "://" + u.Host, user, pass, nil
}

// installProxyAuthHandler subscribes to Fetch.authRequired events
// and responds with ProvideCredentials. Called once per launch when
// the proxy URL had inline creds. The listener lives for the
// lifetime of ctx — when relaunch tears down ctx, it goes with it.
func (c *Computer) installProxyAuthHandler(ctx context.Context, user, pass string) {
	configuredProxy := c.opts.ProxyURL
	attempted := &proxyAuthAttempts{seen: make(map[fetch.RequestID]bool)}
	chromedp.ListenTarget(ctx, func(ev interface{}) {
		switch e := ev.(type) {
		case *fetch.EventAuthRequired:
			response := &fetch.AuthChallengeResponse{Response: fetch.AuthChallengeResponseResponseCancelAuth}
			if attempted.allow(e, configuredProxy) {
				response.Response = fetch.AuthChallengeResponseResponseProvideCredentials
				response.Username, response.Password = user, pass
			}
			go func() {
				_ = cdputil.Run(ctx,
					fetch.ContinueWithAuth(e.RequestID, response),
				)
			}()
		case *fetch.EventRequestPaused:
			// We didn't pause requests for content — only for auth —
			// but Fetch.enable+handleAuthRequests delivers paused
			// non-auth requests we must continue() or they hang.
			go func() {
				_ = cdputil.Run(ctx, fetch.ContinueRequest(e.RequestID))
			}()
		}
	})
}

// relaunchIfProxyChanged compares the agent's per-session proxy
// intent against the current Chrome launch state and tears down +
// relaunches if they disagree. Chrome cannot change its --proxy-server
// at runtime, so this is the only way to honor an agent flip from
// direct → proxy or proxy → direct mid-conversation. nil intent
// (agent didn't specify) preserves whatever state we're in.
func (c *Computer) relaunchIfProxyChanged(request context.Context, want *bool) error {
	if want == nil {
		return nil
	}
	if *want && c.opts.ProxyURL == "" {
		return fmt.Errorf("local backend has no ProxyURL configured; set computer.Config.ProxyURL (or APTEVA_LOCAL_PROXY_URL) or use a cloud backend")
	}
	if *want == c.proxyActive {
		return nil // already in the desired state
	}
	// Graceful teardown before relaunch so any in-flight cookie
	// writes flush to disk (matters when c.activeContextID is set).
	c.gracefulTeardownForRelaunch()
	c.ctx, c.cancel, c.allocCtx, c.allocCancel = nil, nil, nil, nil
	c.debugURL = ""
	// Preserve the active context across the proxy-driven relaunch —
	// otherwise toggling proxy mid-conversation would silently drop
	// cookies / localStorage. The context is the agent's persistence
	// surface; proxy is orthogonal.
	return c.launch(request, *want, c.activeContextID)
}

// relaunchIfContextChanged tears down + relaunches Chrome with a
// different on-disk user-data-dir when the agent asks for a context
// switch. Mirrors relaunchIfProxyChanged: the proxy state is
// preserved across the relaunch via c.proxyActive, just as the
// context is preserved when proxy changes.
//
// want is the agent-requested context_id ("" = ephemeral profile).
// Returns nil if the active context already matches.
func (c *Computer) relaunchIfContextChanged(request context.Context, want string) error {
	if want == c.activeContextID {
		return nil
	}
	// Graceful shutdown is load-bearing here: leaving via SIGKILL
	// loses cookies still in Chrome's write journal, defeating the
	// whole point of persistent contexts.
	c.gracefulTeardownForRelaunch()
	c.ctx, c.cancel, c.allocCtx, c.allocCancel = nil, nil, nil, nil
	c.debugURL = ""
	return c.launch(request, c.proxyActive, want)
}

// DebugURL returns Chrome's DevTools frontend URL for the active page
// target. Opening it in any browser yields a live, interactive view
// of this Computer's Chrome — both screencast and input forwarded
// over CDP. Returns "" if the post-launch fetch failed (see WARN log).
//
// The URL is loopback-only (127.0.0.1) by design; expose it via an
// authenticating proxy if the dashboard isn't on the same host.
//
// Mirrors browserbase.Computer.DebugURL() so callers can type-assert
// against `interface{ DebugURL() string }` without branching on backend.
func (c *Computer) DebugURL() string { return c.debugURL }

// OpenSession implements computer.SessionOpener for the local
// backend. Three things this hook does:
//
//   - opts.SessionID — rejected. Local has no remote session
//     lifecycle to attach to; the Computer instance IS the session.
//   - opts.ContextID — opt-in cookie/localStorage/IndexedDB
//     persistence via Chrome's user-data-dir. Empty = ephemeral
//     profile (default). Same id across runs = same logged-in
//     state, same as browserbase contexts.
//   - opts.Proxy — flip the configured ProxyURL on or off.
//
// Both ContextID and Proxy can trigger a Chrome relaunch. We
// process Context first so the proxy relaunch (if also needed)
// inherits the right user-data-dir.
func (c *Computer) OpenSession(opts computer.OpenOptions) error {
	if opts.ContextID != "" && !opts.Persist {
		return fmt.Errorf("local: persist=false with a saved context is unsupported; use an ephemeral session or persist=true")
	}
	if opts.SessionID != "" {
		return fmt.Errorf("local backend has no remote sessions; pass context_id for persistence instead")
	}
	if err := validateContextID(opts.ContextID); err != nil {
		return err
	}
	request := cdputil.BoundRequest(c.ctx)
	if err := c.relaunchIfContextChanged(request, opts.ContextID); err != nil {
		return err
	}
	if opts.ExternalProxy != nil {
		proxyURL, err := authenticatedProxyURL(opts.ExternalProxy)
		if err != nil {
			return err
		}
		c.opts.ProxyURL = proxyURL
		enabled := true
		opts.Proxy = &enabled
	}
	if err := c.relaunchIfProxyChanged(request, opts.Proxy); err != nil {
		return err
	}
	c.environment = opts.Environment
	if err := environment.Apply(c.ctx, c.environment, c.display); err != nil {
		return fmt.Errorf("local chrome environment: %w", err)
	}
	if opts.URL != "" {
		_, err := c.Execute(computer.Action{Type: "navigate", URL: opts.URL})
		return err
	}
	return nil
}

func authenticatedProxyURL(proxy *computer.ExternalProxy) (string, error) {
	if proxy == nil || strings.TrimSpace(proxy.Server) == "" {
		return "", fmt.Errorf("local chrome: external proxy server is required")
	}
	u, err := url.Parse(strings.TrimSpace(proxy.Server))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("local chrome: invalid external proxy server")
	}
	if proxy.Username != "" {
		u.User = url.UserPassword(proxy.Username, proxy.Password)
	}
	return u.String(), nil
}

func (c *Computer) Execute(action computer.Action) ([]byte, error) {
	// Defense against a nil chromedp context. Reachable when the
	// agent issued a sequence that closed the browser, then called
	// computer_use before re-opening (e.g. open → close → screenshot),
	// or when an internal relaunch failed mid-flight and left the
	// Computer half-initialised. Returning a clear error lets the
	// agent recover via browser_session(open, ...) instead of
	// SIGSEGV-ing the test process at chromedp.FromContext(nil).
	if c.ctx == nil {
		return nil, fmt.Errorf("%s: browser not open — call browser_session(action=open, ...) first", action.Type)
	}
	switch action.Type {
	case "screenshot":
		return c.Screenshot()

	case "navigate", "back", "reload":
		if err := navigation.Run(c.ctx, action.Type, action.URL, 30*time.Second); err != nil {
			return nil, fmt.Errorf("%s: %w", action.Type, err)
		}
		presentation.AfterAction(action.Presentation, 500*time.Millisecond)
		return c.finishAction(action)

	case "click":
		// Reject silent no-target clicks. The agent has been observed
		// emitting computer_use(action=click, _reason=...) without
		// label OR coordinate when uncertain — defaulting to (0,0)
		// silently dispatches a click at the page corner that does
		// nothing useful, and the agent never sees the mistake.
		// Surface as a visible error so the agent retries with a
		// real target. Mirrors the empty-key error we ship for the
		// same anti-pattern on action=key.
		if action.Selector == "" && action.Label == 0 && action.X == 0 && action.Y == 0 {
			return nil, fmt.Errorf("click: no target — provide label=N from the latest screenshot, a CSS selector, or X,Y coordinates")
		}
		// SoM: resolve label to bbox center if the action carries
		// a label= (takes precedence over X/Y). Falls back to raw
		// coordinates when the label is unknown; the agent can always
		// use X,Y for custom rendered targets with no badge.
		x, y := action.X, action.Y
		labelNote := ""
		expectedText := action.ExpectedText
		if action.Selector != "" {
			point, err := selectorclick.Resolve(c.ctx, action.Selector)
			if err != nil {
				return nil, err
			}
			x, y = point.X, point.Y
		} else if action.Label != 0 {
			if e, ok := c.resolveLabel(action.Label); ok {
				cx, cy := e.Center()
				labelNote = fmt.Sprintf(" [label=%d %s '%.20s' → center %d,%d]", action.Label, e.Tag, e.Text, cx, cy)
				x, y = cx, cy
				if expectedText == "" {
					expectedText = e.AccessibleName
					if expectedText == "" {
						expectedText = e.Text
					}
				}
			} else {
				fmt.Fprintf(os.Stderr, "[BROWSER] click: label=%d not in current screenshot map, using X,Y=%d,%d\n", action.Label, action.X, action.Y)
			}
		}
		var urlBefore string
		cdputil.Run(c.ctx, chromedp.Location(&urlBefore))
		fmt.Fprintf(os.Stderr, "[BROWSER] click (%d,%d) on %s (display=%dx%d)%s\n",
			x, y, urlBefore, c.display.Width, c.display.Height, labelNote)
		if err := presentation.BeforeClick(c.ctx, x, y, action.Presentation); err != nil {
			fmt.Fprintf(os.Stderr, "[BROWSER] presentation cursor unavailable, continuing click: %v\n", err)
		}
		guardOptions := clickguard.Options{
			WorkflowConstraints: action.WorkflowConstraints,
			TargetID:            action.TargetID,
			ExpectedText:        expectedText, ExpectedEffect: action.ExpectedEffect, ConfirmConsequence: action.ConfirmConsequence,
			EnforceConsequence: action.EnforceConsequence, RequireExpectedIfDangerous: action.GuardDangerousCoordinate,
		}
		target, clickErr := clickguard.Click(c.ctx, x, y, 1, guardOptions)
		clickguard.StoreResult(action.ClickResult, target, guardOptions, clickErr == nil)
		if clickErr != nil {
			fmt.Fprintf(os.Stderr, "[BROWSER] click ERROR: %v\n", clickErr)
			return nil, fmt.Errorf("click: %w", clickErr)
		}
		// Follow up with explicit focus on the element at (x, y). CDP
		// mouse events don't always move DOM focus to input/textarea
		// elements under the cursor — especially in headless mode —
		// so a click on a form field leaves focus on <body>, and
		// subsequent type actions (insertText / key events) land
		// nowhere. Mimics what Playwright's click does internally:
		// dispatch mouse event, then forcibly focus the element at
		// the click point. Best-effort; errors are non-fatal because
		// we also want plain link/button clicks to work even when
		// focusability is ambiguous.
		focusJS := fmt.Sprintf(`(function(){
			var el = document.elementFromPoint(%d, %d);
			if (el && typeof el.focus === 'function') { el.focus(); return el.tagName; }
			return null;
		})()`, x, y)
		var focusedTag string
		if err := cdputil.Run(c.ctx, chromedp.Evaluate(focusJS, &focusedTag)); err == nil && focusedTag != "" {
			fmt.Fprintf(os.Stderr, "[BROWSER] click focused <%s>\n", strings.ToLower(focusedTag))
		}
		// Wait for potential navigation to complete
		cdputil.Run(c.ctx, chromedp.WaitReady("body", chromedp.ByQuery))
		presentation.AfterAction(action.Presentation, 200*time.Millisecond)
		var urlAfter string
		cdputil.Run(c.ctx, chromedp.Location(&urlAfter))
		if urlAfter != urlBefore {
			fmt.Fprintf(os.Stderr, "[BROWSER] click navigated: %s → %s\n", urlBefore, urlAfter)
		} else {
			fmt.Fprintf(os.Stderr, "[BROWSER] click done, URL unchanged: %s\n", urlAfter)
		}
		return c.finishAction(action)

	case "double_click":
		// Same no-target guard as click — see the comment there.
		if action.Label == 0 && action.X == 0 && action.Y == 0 {
			return nil, fmt.Errorf("double_click: no target — provide label=N from the latest screenshot, or X,Y coordinates")
		}
		// Same label-to-coord resolution as click.
		x, y := action.X, action.Y
		expectedText := action.ExpectedText
		if action.Label != 0 {
			if e, ok := c.resolveLabel(action.Label); ok {
				x, y = e.Center()
				if expectedText == "" {
					expectedText = e.AccessibleName
					if expectedText == "" {
						expectedText = e.Text
					}
				}
			}
		}
		if err := presentation.BeforeClick(c.ctx, x, y, action.Presentation); err != nil {
			fmt.Fprintf(os.Stderr, "[BROWSER] presentation cursor unavailable, continuing double click: %v\n", err)
		}
		guardOptions := clickguard.Options{
			WorkflowConstraints: action.WorkflowConstraints,
			TargetID:            action.TargetID,
			ExpectedText:        expectedText, ExpectedEffect: action.ExpectedEffect, ConfirmConsequence: action.ConfirmConsequence,
			EnforceConsequence: action.EnforceConsequence, RequireExpectedIfDangerous: action.GuardDangerousCoordinate,
		}
		target, clickErr := clickguard.Click(c.ctx, x, y, 2, guardOptions)
		clickguard.StoreResult(action.ClickResult, target, guardOptions, clickErr == nil)
		if clickErr != nil {
			return nil, fmt.Errorf("double_click: %w", clickErr)
		}
		presentation.AfterAction(action.Presentation, 200*time.Millisecond)
		return c.finishAction(action)

	case "type":
		delay := time.Duration(action.Presentation.TypingDelayMS) * time.Millisecond
		if err := textinput.TypeWithDelay(c.ctx, action.Text, "[BROWSER]", delay); err != nil {
			return nil, fmt.Errorf("type: %w", err)
		}
		presentation.AfterAction(action.Presentation, 100*time.Millisecond)
		return c.finishAction(action)

	case "key":
		if err := c.dispatchKey(action.Key); err != nil {
			return nil, fmt.Errorf("key %q: %w", action.Key, err)
		}
		presentation.AfterAction(action.Presentation, 100*time.Millisecond)
		return c.finishAction(action)

	case "scroll":
		if err := c.scroll(action); err != nil {
			return nil, fmt.Errorf("scroll: %w", err)
		}
		presentation.AfterAction(action.Presentation, 200*time.Millisecond)
		return c.finishAction(action)

	case "wait":
		dur := action.Duration
		if dur <= 0 {
			dur = 1000 // default 1s
		}
		if err := cdputil.Sleep(c.ctx, time.Duration(dur)*time.Millisecond); err != nil {
			return nil, err
		}
		return c.finishAction(action)

	case "wait_for_stable":
		if _, err := c.WaitForStable(action.QuietMS, action.TimeoutMS); err != nil {
			return nil, fmt.Errorf("wait_for_stable: %w", err)
		}
		return c.finishAction(action)

	case "wait_for":
		if _, err := c.WaitForOutcome(action.Conditions, action.Match, action.QuietMS, action.TimeoutMS); err != nil {
			return nil, fmt.Errorf("wait_for: %w", err)
		}
		return c.finishAction(action)

	case "upload_file":
		c.moveToTarget(action)
		res, err := c.uploadFile(action)
		if err != nil {
			return nil, fmt.Errorf("upload_file: %w", err)
		}
		cueSelector := action.Selector
		if cueSelector == "" {
			cueSelector = res.Selector
		}
		c.cueTarget(action, cueSelector, "File uploaded")
		presentation.AfterAction(action.Presentation, 500*time.Millisecond)
		return c.finishAction(action)

	case "select_option":
		c.moveToTarget(action)
		res, err := c.selectOption(action)
		if err != nil {
			return nil, fmt.Errorf("select_option: %w", err)
		}
		c.cueTarget(action, res.Selector, "Option selected")
		presentation.AfterAction(action.Presentation, 200*time.Millisecond)
		return c.finishAction(action)

	case "set_checked":
		c.moveToTarget(action)
		res, err := c.setChecked(action)
		if err != nil {
			return nil, fmt.Errorf("set_checked: %w", err)
		}
		caption := "Unchecked"
		if res.Checked {
			caption = "Checked"
		}
		c.cueTarget(action, res.Selector, caption)
		presentation.AfterAction(action.Presentation, 150*time.Millisecond)
		return c.finishAction(action)

	case "set_temporal":
		c.moveToTarget(action)
		res, err := c.setTemporal(action)
		if err != nil {
			return nil, fmt.Errorf("set_temporal: %w", err)
		}
		c.cueTarget(action, res.Selector, "Date/time set")
		presentation.AfterAction(action.Presentation, 150*time.Millisecond)
		return c.finishAction(action)

	case "set_text":
		c.moveToTarget(action)
		res, err := c.setText(action)
		if err != nil {
			return nil, fmt.Errorf("set_text: %w", err)
		}
		c.cueTarget(action, res.Selector, "Text updated")
		presentation.AfterAction(action.Presentation, 150*time.Millisecond)
		return c.finishAction(action)

	default:
		return nil, fmt.Errorf("unknown action: %s", action.Type)
	}
}

func (c *Computer) finishAction(action computer.Action) ([]byte, error) {
	if action.NoScreenshot {
		return nil, nil
	}
	return c.Screenshot()
}

func (c *Computer) ExecuteAction(action computer.Action) error {
	action.NoScreenshot = true
	_, err := c.Execute(action)
	return err
}

func (c *Computer) attachStabilityTracker() {
	// Diagnostics are opt-in; once enabled, follow the active tab.
	c.diagnostics.Attach(c.ctx)
	id := cdptabs.ActiveID(c.ctx)
	if c.tabTrackers == nil {
		c.tabTrackers = make(map[string]*stability.Tracker)
	}
	if tracker := c.tabTrackers[id]; tracker != nil {
		c.stabilityTracker = tracker
		return
	}
	c.stabilityTracker = nil
	if c.ctx == nil {
		return
	}
	tracker, err := stability.New(c.ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[BROWSER] stability tracker unavailable: %v\n", err)
		return
	}
	c.stabilityTracker = tracker
	c.tabTrackers[id] = tracker
}

func (c *Computer) WaitForStable(quietMS, timeoutMS int) (stability.Result, error) {
	if c.stabilityTracker != nil {
		return c.stabilityTracker.Wait(quietMS, timeoutMS)
	}
	return stability.Wait(c.ctx, quietMS, timeoutMS)
}

func (c *Computer) WaitForOutcome(conditions []computer.WaitCondition, match string, quietMS, timeoutMS int) (stability.Result, error) {
	if c.stabilityTracker != nil {
		return c.stabilityTracker.WaitForOutcome(conditions, match, quietMS, timeoutMS)
	}
	return stability.WaitForOutcome(c.ctx, conditions, match, quietMS, timeoutMS)
}

func (c *Computer) ObserveMedia() (computer.MediaObservation, error) {
	return stability.ObserveMedia(c.ctx)
}

func (c *Computer) LastSelectResult() *selectinput.Result {
	c.selectMu.Lock()
	defer c.selectMu.Unlock()
	return cloneSelectResult(c.lastSelectResult)
}

func (c *Computer) setLastSelectResult(res *selectinput.Result) {
	c.selectMu.Lock()
	defer c.selectMu.Unlock()
	c.lastSelectResult = cloneSelectResult(res)
}

func (c *Computer) LastCheckedResult() *checkedinput.Result {
	c.checkedMu.Lock()
	defer c.checkedMu.Unlock()
	return cloneCheckedResult(c.lastCheckedResult)
}

func (c *Computer) setLastCheckedResult(res *checkedinput.Result) {
	c.checkedMu.Lock()
	defer c.checkedMu.Unlock()
	c.lastCheckedResult = cloneCheckedResult(res)
}

func (c *Computer) LastTemporalResult() *temporalinput.Result {
	c.temporalMu.Lock()
	defer c.temporalMu.Unlock()
	return cloneTemporalResult(c.lastTemporalResult)
}

func (c *Computer) setLastTemporalResult(res *temporalinput.Result) {
	c.temporalMu.Lock()
	defer c.temporalMu.Unlock()
	c.lastTemporalResult = cloneTemporalResult(res)
}

func (c *Computer) LastTextResult() *textinput.SetResult {
	c.textMu.Lock()
	defer c.textMu.Unlock()
	return cloneTextResult(c.lastTextResult)
}

func (c *Computer) setLastTextResult(res *textinput.SetResult) {
	c.textMu.Lock()
	defer c.textMu.Unlock()
	c.lastTextResult = cloneTextResult(res)
}

func (c *Computer) selectOption(action computer.Action) (selectinput.Result, error) {
	c.setLastSelectResult(nil)
	target := selectinput.Target{ID: action.TargetID, Selector: action.Selector}
	if action.Label > 0 {
		if e, ok := c.resolveLabel(action.Label); ok {
			target.X, target.Y = e.Center()
			target.HasPoint = true
		}
	}
	if !target.HasPoint && action.X != 0 && action.Y != 0 {
		target.X, target.Y = action.X, action.Y
		target.HasPoint = true
	}
	res, err := selectinput.Select(c.ctx, target, selectinput.Request{
		Text:   action.Text,
		Value:  action.Value,
		Texts:  action.Texts,
		Values: action.Values,
		Mode:   action.Mode,
	})
	if err == nil || res.Selector != "" || res.ErrorCode != "" {
		c.setLastSelectResult(&res)
	}
	return res, err
}

func (c *Computer) setChecked(action computer.Action) (checkedinput.Result, error) {
	c.setLastCheckedResult(nil)
	target := checkedinput.Target{ID: action.TargetID, Selector: action.Selector, ExpectedName: action.ExpectedName, ExpectedRole: action.ExpectedRole}
	if action.Label > 0 {
		if e, ok := c.resolveLabel(action.Label); ok {
			target.X, target.Y = e.Center()
			target.HasPoint = true
		}
	}
	if !target.HasPoint && action.X != 0 && action.Y != 0 {
		target.X, target.Y = action.X, action.Y
		target.HasPoint = true
	}
	res, err := checkedinput.Set(c.ctx, target, checkedinput.Request{Checked: action.Checked})
	if err == nil {
		c.setLastCheckedResult(&res)
	}
	return res, err
}

func (c *Computer) setTemporal(action computer.Action) (temporalinput.Result, error) {
	c.setLastTemporalResult(nil)
	target := temporalinput.Target{ID: action.TargetID, Selector: action.Selector}
	if action.Label > 0 {
		if e, ok := c.resolveLabel(action.Label); ok {
			target.X, target.Y = e.Center()
			target.HasPoint = true
		}
	}
	if !target.HasPoint && action.X != 0 && action.Y != 0 {
		target.X, target.Y = action.X, action.Y
		target.HasPoint = true
	}
	value := action.Value
	if value == "" {
		value = action.Text
	}
	res, err := temporalinput.Set(c.ctx, target, temporalinput.Request{Value: value})
	// Preserve the diagnostic readback even when a controlled or masked field
	// rejected the requested value. The MCP layer uses it to return a useful
	// structured failure instead of a generic backend error.
	if res.Selector != "" || res.ErrorCode != "" {
		c.setLastTemporalResult(&res)
	}
	return res, err
}

func (c *Computer) setText(action computer.Action) (textinput.SetResult, error) {
	c.setLastTextResult(nil)
	target := textinput.Target{ID: action.TargetID, Selector: action.Selector}
	if action.Label > 0 {
		if e, ok := c.resolveLabel(action.Label); ok {
			target.X, target.Y = e.Center()
			target.HasPoint = true
		}
	}
	if !target.HasPoint && action.X != 0 && action.Y != 0 {
		target.X, target.Y = action.X, action.Y
		target.HasPoint = true
	}
	text := action.Text
	if text == "" {
		text = action.Value
	}
	res, err := textinput.Set(c.ctx, target, textinput.SetRequest{Text: text, Mode: action.Mode, NewlineMode: action.NewlineMode})
	if err == nil {
		c.setLastTextResult(&res)
	}
	return res, err
}

func cloneSelectResult(res *selectinput.Result) *selectinput.Result {
	if res == nil {
		return nil
	}
	clone := *res
	clone.RequestedOptions = append([]string(nil), res.RequestedOptions...)
	clone.Matched = append([]string(nil), res.Matched...)
	clone.Selected = append([]string(nil), res.Selected...)
	clone.Options = append([]selectinput.Option(nil), res.Options...)
	return &clone
}

func cloneCheckedResult(res *checkedinput.Result) *checkedinput.Result {
	if res == nil {
		return nil
	}
	clone := *res
	return &clone
}

func cloneTemporalResult(res *temporalinput.Result) *temporalinput.Result {
	if res == nil {
		return nil
	}
	clone := *res
	clone.RecoveryTargets = append([]temporalinput.RecoveryTarget(nil), res.RecoveryTargets...)
	return &clone
}

func cloneTextResult(res *textinput.SetResult) *textinput.SetResult {
	if res == nil {
		return nil
	}
	clone := *res
	clone.Paragraphs = append([]string(nil), res.Paragraphs...)
	return &clone
}

// LastUploadPhase implements computer.UploadPhaseReporter.
func (c *Computer) LastUploadPhase() string { return c.uploadProgress.Phase() }

func (c *Computer) uploadFile(action computer.Action) (fileupload.Result, error) {
	c.uploadProgress = &fileupload.Progress{}
	target := fileupload.Target{ID: action.TargetID, Selector: action.Selector, Progress: c.uploadProgress}
	if action.Label > 0 {
		if e, ok := c.resolveLabel(action.Label); ok {
			target.X, target.Y = e.Center()
			target.HasPoint = true
		}
	}
	if !target.HasPoint && action.X != 0 && action.Y != 0 {
		target.X, target.Y = action.X, action.Y
		target.HasPoint = true
	}
	return fileupload.SetFiles(c.ctx, target, action.Files)
}

func (c *Computer) cueTarget(action computer.Action, selector, caption string) {
	if !action.Presentation.Enabled() {
		return
	}
	x, y := action.X, action.Y
	hasPoint := x != 0 && y != 0
	if action.Label > 0 {
		if e, ok := c.resolveLabel(action.Label); ok {
			x, y = e.Center()
			hasPoint = true
		}
	}
	if err := presentation.CueTarget(
		c.ctx,
		selector,
		x,
		y,
		hasPoint,
		caption,
		action.Presentation,
	); err != nil {
		fmt.Fprintf(os.Stderr, "[BROWSER] presentation cue unavailable, continuing action: %v\n", err)
	}
}

func (c *Computer) moveToTarget(action computer.Action) {
	if !action.Presentation.Enabled() {
		return
	}
	x, y := action.X, action.Y
	hasPoint := x != 0 && y != 0
	if action.Label > 0 {
		if e, ok := c.resolveLabel(action.Label); ok {
			x, y = e.Center()
			hasPoint = true
		}
	}
	if err := presentation.MoveToTarget(
		c.ctx,
		action.Selector,
		x,
		y,
		hasPoint,
		action.Presentation,
	); err != nil {
		fmt.Fprintf(os.Stderr, "[BROWSER] presentation move unavailable, continuing action: %v\n", err)
	}
}

// scroll dispatches a real CDP mouseWheel event at (x, y). This scrolls
// whichever element is under the cursor — including nested scrollable
// divs, virtualized lists, and pages where `window.scrollBy` no-ops
// because the document body isn't the actual scroll container. Real
// wheel events also fire DOM `wheel` handlers, so infinite-scroll and
// chat/inbox UIs respond the way they do for a human.
//
// Falls back to window.scrollBy on error (e.g. CDP not available), so
// the call never silently drops.
func (c *Computer) scroll(a computer.Action) error {
	if a.Label > 0 && a.TargetID == "" {
		if e, ok := c.resolveLabel(a.Label); ok {
			a.X, a.Y = e.Center()
		}
	}
	result, err := scrolltarget.Run(c.ctx, a, c.display)
	c.scrollMu.Lock()
	c.lastScrollResult = scrolltarget.CloneResult(&result)
	if err == nil {
		c.scrollRegions = scrolltarget.CloneRegions(result.Regions)
	}
	c.scrollMu.Unlock()
	return err
}

func (c *Computer) LastScrollResult() *computer.ScrollResult {
	c.scrollMu.RLock()
	defer c.scrollMu.RUnlock()
	return scrolltarget.CloneResult(c.lastScrollResult)
}

func (c *Computer) ScrollRegions() []computer.ScrollRegion {
	c.scrollMu.RLock()
	defer c.scrollMu.RUnlock()
	return scrolltarget.CloneRegions(c.scrollRegions)
}

func (c *Computer) refreshScrollRegions() {
	regions, err := scrolltarget.Enumerate(c.ctx)
	if err != nil {
		return
	}
	c.scrollMu.Lock()
	c.scrollRegions = scrolltarget.CloneRegions(regions)
	c.scrollMu.Unlock()
}

func (c *Computer) Screenshot() ([]byte, error) {
	return c.ScreenshotWithOptions(computer.ScreenshotOptions{Annotate: true})
}

func (c *Computer) ScreenshotWithOptions(options computer.ScreenshotOptions) ([]byte, error) {
	if c.ctx == nil {
		return nil, fmt.Errorf("screenshot: browser not open — call browser_session(action=open, ...) first")
	}
	if options.Annotate {
		c.labelMu.Lock()
		c.lastLabels = nil
		c.labelMu.Unlock()
	}
	// VIEWPORT-ONLY screenshot. Previously we used chromedp.FullScreenshot
	// which captures the entire scrollable page — on a long page this
	// produced e.g. a 1600×1800 image, and scaleToDisplay then vertically
	// squashed it to 1600×800 (the viewport). The agent then picked
	// coordinates in that squashed image, and we dispatched clicks at
	// those pixel values against the actual (un-squashed) viewport —
	// hitting completely different elements. Classic cause of "click
	// doesn't land on the input" bug reports.
	//
	// page.CaptureScreenshot without captureBeyondViewport returns
	// exactly the visible area at CSS-pixel resolution (we pinned
	// deviceScaleFactor=1 via SetDeviceMetricsOverride), so the image
	// dimensions match what the agent's x,y click coordinates mean.
	// JPEG quality override via APTEVA_SCREENSHOT_QUALITY (1-100).
	// Lower = smaller payload, fewer vision tokens, less detail. Useful
	// for vision-model A/B: some models read coarser compressed images
	// more reliably than high-fidelity ones (less artifact-picking).
	quality := int64(60)
	if v := os.Getenv("APTEVA_SCREENSHOT_QUALITY"); v != "" {
		var q int64
		if _, perr := fmt.Sscanf(v, "%d", &q); perr == nil && q >= 1 && q <= 100 {
			quality = q
		}
	}

	var buf []byte
	err := cdputil.Run(c.ctx,
		chromedp.ActionFunc(func(ctx context.Context) error {
			b, err := page.CaptureScreenshot().
				WithFormat(page.CaptureScreenshotFormatJpeg).
				WithQuality(quality).
				Do(ctx)
			if err != nil {
				return err
			}
			buf = b
			return nil
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("screenshot: %w", err)
	}

	// Defensive: deviceScaleFactor is pinned to 1, so the image should
	// already match the viewport dimensions. scaleToDisplay is a no-op
	// unless the image comes back larger (shouldn't happen now, but
	// kept for HiDPI/agent-modified-viewport edge cases). It now only
	// scales UNIFORMLY when the aspect ratio matches — any mismatch
	// is logged and returned as-is so a future debugger can notice.
	buf, _ = c.scaleToDisplay(buf)

	// SoM annotation. On the happy path (enumeration returns N elements), this
	// adds a read-only DOM query, stores the resulting label→bbox
	// map, and composites numeric badges onto the image bytes. On
	// any failure we log and return the raw screenshot — SoM never
	// blocks a successful screenshot round-trip.
	if options.Annotate && som.Enabled() {
		elements, err := c.enumerate()
		if err != nil {
			fmt.Fprintf(os.Stderr, "[BROWSER] som enum failed: %v (returning un-annotated screenshot)\n", err)
			c.maybeDumpScreenshot(buf, nil)
			return buf, nil
		}
		// Publish the label map first so a click(label=N) issued
		// against the just-taken screenshot always finds its bbox,
		// even if the composite step below fails.
		m := make(map[int]som.Element, len(elements))
		for _, e := range elements {
			m[e.Label] = e
		}
		c.labelMu.Lock()
		c.lastLabels = m
		c.labelMu.Unlock()
		c.refreshScrollRegions()

		annotated, err := som.Annotate(buf, elements)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[BROWSER] som annotate failed: %v (returning un-annotated screenshot)\n", err)
			c.maybeDumpScreenshot(buf, elements)
			return buf, nil
		}
		fmt.Fprintf(os.Stderr, "[BROWSER] som annotated: %d elements labeled\n", len(elements))
		c.maybeDumpScreenshot(annotated, elements)
		return annotated, nil
	}

	c.maybeDumpScreenshot(buf, nil)
	return buf, nil
}

// maybeDumpScreenshot writes the JPEG (and SoM element JSON, if any)
// to APTEVA_SCREENSHOT_DUMP_DIR. Off by default — set the env var
// to a writable directory to capture every frame the agent saw.
//
// One file per Screenshot() call:
//
//	<dir>/screenshot_<unix_ms>.jpg   the EXACT pixels the LLM received,
//	                                 with SoM badges baked in
//	<dir>/screenshot_<unix_ms>.json  the Element list (label → bbox/tag/text)
//	                                 that powered click(label=N) resolution
//
// Useful for diagnosing agent behaviour: open the JPEGs in order to
// see what the model "thought" it was looking at; cross-reference
// the JSON when the agent picked a label that doesn't seem to match
// what the badge claims.
//
// Errors are logged and swallowed — debug instrumentation must NEVER
// break a real screenshot round-trip.
func (c *Computer) maybeDumpScreenshot(buf []byte, elements []som.Element) {
	dir := os.Getenv("APTEVA_SCREENSHOT_DUMP_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "[BROWSER] screenshot dump mkdir failed: %v\n", err)
		return
	}
	// Microsecond precision — multiple screenshots per second won't
	// collide. Sortable lexically by filename.
	ts := time.Now().Format("20060102-150405.000000")
	base := filepath.Join(dir, "screenshot_"+ts)
	if err := os.WriteFile(base+".jpg", buf, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "[BROWSER] screenshot dump write failed: %v\n", err)
		return
	}
	if elements != nil {
		if data, err := json.MarshalIndent(elements, "", "  "); err == nil {
			_ = os.WriteFile(base+".json", data, 0o644)
		}
	}
	fmt.Fprintf(os.Stderr, "[BROWSER] screenshot dumped: %s.jpg (%d bytes, %d labels)\n", base, len(buf), len(elements))
}

// keySpec maps a logical key name to the three CDP fields that
// Input.dispatchKeyEvent needs to fire a real, recognised browser
// keystroke (vs typing the literal characters).
//
//	Key  — DOM KeyboardEvent.key value ("Escape", "Enter", "a")
//	Code — DOM KeyboardEvent.code value (physical key, e.g. "Escape", "KeyA")
//	VK   — Windows virtual key code (legacy fallback some pages still read)
//
// Reference: https://developer.mozilla.org/docs/Web/API/UI_Events/Keyboard_event_code_values
type keySpec struct {
	Key, Code string
	VK        int
}

// specialKeys maps human-typed key names to their CDP descriptor.
// Names are case-insensitive on lookup. Coverage chosen for the
// keys an agent actually reaches for: dialog dismissal, form submit,
// focus traversal, undo/redo/copy/paste, navigation by arrows.
//
// Anything not in this map AND not a single printable char falls
// through to chromedp.KeyEvent which types the runes literally.
var specialKeys = map[string]keySpec{
	"escape":     {"Escape", "Escape", 27},
	"esc":        {"Escape", "Escape", 27},
	"enter":      {"Enter", "Enter", 13},
	"return":     {"Enter", "Enter", 13},
	"tab":        {"Tab", "Tab", 9},
	"backspace":  {"Backspace", "Backspace", 8},
	"delete":     {"Delete", "Delete", 46},
	"del":        {"Delete", "Delete", 46},
	"space":      {" ", "Space", 32},
	"arrowup":    {"ArrowUp", "ArrowUp", 38},
	"up":         {"ArrowUp", "ArrowUp", 38},
	"arrowdown":  {"ArrowDown", "ArrowDown", 40},
	"down":       {"ArrowDown", "ArrowDown", 40},
	"arrowleft":  {"ArrowLeft", "ArrowLeft", 37},
	"left":       {"ArrowLeft", "ArrowLeft", 37},
	"arrowright": {"ArrowRight", "ArrowRight", 39},
	"right":      {"ArrowRight", "ArrowRight", 39},
	"home":       {"Home", "Home", 36},
	"end":        {"End", "End", 35},
	"pageup":     {"PageUp", "PageUp", 33},
	"pgup":       {"PageUp", "PageUp", 33},
	"pagedown":   {"PageDown", "PageDown", 34},
	"pgdn":       {"PageDown", "PageDown", 34},
	"f1":         {"F1", "F1", 112},
	"f2":         {"F2", "F2", 113},
	"f3":         {"F3", "F3", 114},
	"f4":         {"F4", "F4", 115},
	"f5":         {"F5", "F5", 116},
	"f6":         {"F6", "F6", 117},
	"f7":         {"F7", "F7", 118},
	"f8":         {"F8", "F8", 119},
	"f9":         {"F9", "F9", 120},
	"f10":        {"F10", "F10", 121},
	"f11":        {"F11", "F11", 122},
	"f12":        {"F12", "F12", 123},
}

// parseModifier maps human modifier names to CDP modifier-mask bits.
// Returns (mask, ok); ok=false on unrecognised input so the caller
// can fall back to literal-text typing instead of silently dropping.
func parseModifier(s string) (input.Modifier, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "alt", "option", "opt":
		return input.ModifierAlt, true
	case "ctrl", "control":
		return input.ModifierCtrl, true
	case "cmd", "meta", "command", "super", "win":
		return input.ModifierMeta, true
	case "shift":
		return input.ModifierShift, true
	}
	return 0, false
}

// dispatchKey turns the agent's `key` parameter into a real browser
// keystroke. Three input shapes, in order of specificity:
//
//  1. Modifier combo: "ctrl+a", "shift+tab", "ctrl+shift+z",
//     "cmd+c". Split on '+', leftmost segments are modifiers,
//     rightmost is the key. Each piece resolves through specialKeys
//     or single-char fallback. Unknown modifiers degrade to typing
//     the literal string (preserves backwards-compat over silent
//     drop).
//
//  2. Named special key: "Escape", "Enter", "ArrowUp", etc.
//     Looked up in specialKeys (case-insensitive). Dispatched as
//     a real keyDown+keyUp pair via Input.dispatchKeyEvent so
//     browsers see the actual keystroke (not characters typed).
//
//  3. Single printable char: "a", "?", "1". Routed through
//     chromedp.KeyEvent, which types it as text — the historical
//     behaviour the agent was built around.
//
// Anything else (multi-char unknown string) falls through to
// chromedp.KeyEvent. That's how the OLD broken behaviour
// silently corrupted state — but now it's at least a documented
// fallback rather than an unannounced bug. Operator can grep the
// "[BROWSER] key fallback" log to find agent calls that should be
// added to specialKeys.
func (c *Computer) dispatchKey(key string) error {
	if key == "" {
		return fmt.Errorf("empty key")
	}
	mods := input.ModifierNone
	keyName := key

	// Detect modifier combo. Single '+' inside a string is the only
	// signal; we don't try to recognise plain "+" as a key.
	if strings.Contains(key, "+") && len(key) > 1 {
		parts := strings.Split(key, "+")
		recognised := true
		for _, m := range parts[:len(parts)-1] {
			bit, ok := parseModifier(m)
			if !ok {
				recognised = false
				break
			}
			mods |= bit
		}
		if recognised {
			keyName = strings.TrimSpace(parts[len(parts)-1])
		} else {
			// Unknown modifier — fall back to literal typing.
			fmt.Fprintf(os.Stderr, "[BROWSER] key fallback (unknown modifier in %q): typing literally\n", key)
			return cdputil.Run(c.ctx, chromedp.KeyEvent(key))
		}
	}

	// Try the named-key table first.
	if spec, ok := specialKeys[strings.ToLower(keyName)]; ok {
		return cdputil.Run(c.ctx, chromedp.ActionFunc(func(ctx context.Context) error {
			down := input.DispatchKeyEvent(input.KeyDown).
				WithKey(spec.Key).WithCode(spec.Code).
				WithWindowsVirtualKeyCode(int64(spec.VK)).
				WithModifiers(mods)
			if err := down.Do(ctx); err != nil {
				return err
			}
			up := input.DispatchKeyEvent(input.KeyUp).
				WithKey(spec.Key).WithCode(spec.Code).
				WithWindowsVirtualKeyCode(int64(spec.VK)).
				WithModifiers(mods)
			return up.Do(ctx)
		}))
	}

	// Single-char with modifier (e.g. ctrl+a, shift+t). Dispatch as
	// a real key event so the browser sees Ctrl+A as "select all"
	// (not the letter "a"). Without this branch, ctrl+a would type
	// the character "a" with the Ctrl modifier IGNORED, because
	// chromedp.KeyEvent doesn't carry modifiers.
	if len(keyName) == 1 {
		ch := keyName[0]
		if mods != input.ModifierNone {
			// Build a plausible Code value: KeyA, KeyB, ..., Digit0, ..., Digit9
			var code string
			switch {
			case ch >= 'a' && ch <= 'z':
				code = "Key" + strings.ToUpper(keyName)
			case ch >= 'A' && ch <= 'Z':
				code = "Key" + keyName
			case ch >= '0' && ch <= '9':
				code = "Digit" + keyName
			}
			vk := int64(strings.ToUpper(keyName)[0])
			return cdputil.Run(c.ctx, chromedp.ActionFunc(func(ctx context.Context) error {
				down := input.DispatchKeyEvent(input.KeyDown).
					WithKey(strings.ToLower(keyName)).WithCode(code).
					WithWindowsVirtualKeyCode(vk).
					WithModifiers(mods)
				if err := down.Do(ctx); err != nil {
					return err
				}
				up := input.DispatchKeyEvent(input.KeyUp).
					WithKey(strings.ToLower(keyName)).WithCode(code).
					WithWindowsVirtualKeyCode(vk).
					WithModifiers(mods)
				return up.Do(ctx)
			}))
		}
		// No modifier — type the char as text (existing path).
		return cdputil.Run(c.ctx, chromedp.KeyEvent(keyName))
	}

	// Multi-char unknown name — surface a fallback log and type
	// literally. Less surprising than silently doing nothing; lets
	// us discover real names the agent uses that we should add to
	// specialKeys.
	fmt.Fprintf(os.Stderr, "[BROWSER] key fallback (unknown key %q): typing literally\n", keyName)
	return cdputil.Run(c.ctx, chromedp.KeyEvent(keyName))
}

// enumerate runs the SoM enumeration script in the page's main world
// and returns the parsed element list. Used only when SoM is active.
// Read-only DOM access: no mutations, no event listeners, no globals.
func (c *Computer) enumerate() ([]som.Element, error) {
	// Fast path: JS-injected DOM walk (handles same-origin iframes
	// + open shadow roots + the page's main document, with dedup,
	// occlusion, and type-weighted ranking baked in).
	var raw json.RawMessage
	if err := cdputil.Run(c.ctx, chromedp.Evaluate(som.EnumScript, &raw)); err != nil {
		return nil, err
	}
	jsEls, err := som.UnmarshalElements(raw)
	if err != nil {
		return nil, err
	}
	if !som.ShouldAugmentAX(jsEls) {
		return jsEls, nil
	}

	// Complement: AX tree walk via CDP. Crosses CLOSED shadow DOM
	// boundaries (Transcend cookie banners, OneTrust, browser
	// internal UIs) that injected JS fundamentally cannot reach.
	// Errors swallowed inside enumerateViaAX — never a failure path.
	axEls := som.EnumerateViaAX(c.ctx, c.display.Width, c.display.Height)
	if len(axEls) == 0 {
		return jsEls, nil
	}
	return som.MergeAX(jsEls, axEls), nil
}

// resolveLabel looks up the bbox for a previously-issued label. Called
// from Execute's click/double_click path when action.Label != 0.
// Returns ok=false if no screenshot has been taken yet, the label
// doesn't exist, or SoM was off at screenshot time (map nil).
func (c *Computer) resolveLabel(label int) (som.Element, bool) {
	c.labelMu.RLock()
	defer c.labelMu.RUnlock()
	if c.lastLabels == nil {
		return som.Element{}, false
	}
	e, ok := c.lastLabels[label]
	return e, ok
}

func (c *Computer) LastSetOfMark() []computer.SetOfMarkTarget {
	c.labelMu.RLock()
	defer c.labelMu.RUnlock()
	if len(c.lastLabels) == 0 {
		return nil
	}
	labels := make([]int, 0, len(c.lastLabels))
	for label := range c.lastLabels {
		labels = append(labels, label)
	}
	sort.Ints(labels)
	out := make([]computer.SetOfMarkTarget, 0, len(labels))
	for _, label := range labels {
		e := c.lastLabels[label]
		out = append(out, computer.SetOfMarkTarget{
			ID: e.ID, Label: e.Label, X: e.X, Y: e.Y, W: e.W, H: e.H,
			Tag: e.Tag, Role: e.Role, Text: e.Text, AccessibleName: e.AccessibleName, Type: e.Type,
			Placeholder: e.Placeholder, CurrentValue: e.CurrentValue, Pattern: e.Pattern,
			Checked: e.Checked, Indeterminate: e.Indeterminate,
			FormatHint: e.FormatHint, DateLike: e.DateLike, Validity: e.Validity,
			Disabled: e.Disabled, Loading: e.Loading, TargetLoading: e.TargetLoading,
			ContainerLoading: e.ContainerLoading, PageLoadingCount: e.PageLoadingCount,
			Dangerous: e.Dangerous, Effect: e.Effect, DestructiveEffect: e.DestructiveEffect,
		})
	}
	return out
}

// scaleToDisplay resizes a screenshot to match the declared DisplaySize.
// Handles Retina/HiDPI where Chrome captures at device pixel ratio.
func (c *Computer) scaleToDisplay(data []byte) ([]byte, error) {
	// Decode to get actual dimensions
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, nil // can't decode, return as-is
	}

	bounds := img.Bounds()
	actualW, actualH := bounds.Dx(), bounds.Dy()
	targetW, targetH := c.display.Width, c.display.Height

	// No scaling needed if already at target size (or smaller)
	if actualW <= targetW && actualH <= targetH {
		return data, nil
	}

	// Refuse to non-uniformly scale. If the aspect ratio doesn't match
	// (within 1% tolerance) we'd be squashing an image from one shape
	// into another — every click coordinate Kimi picks in the squashed
	// image would dispatch against a differently-shaped viewport.
	// Previous FullScreenshot + squash was exactly this bug. Log and
	// return the raw image so the caller sees real pixel coords.
	srcAspect := float64(actualW) / float64(actualH)
	dstAspect := float64(targetW) / float64(targetH)
	if srcAspect/dstAspect > 1.01 || dstAspect/srcAspect > 1.01 {
		fmt.Fprintf(os.Stderr, "[BROWSER] screenshot aspect mismatch %dx%d (%.2f:1) vs target %dx%d (%.2f:1) — returning unscaled\n",
			actualW, actualH, srcAspect, targetW, targetH, dstAspect)
		return data, nil
	}

	fmt.Fprintf(os.Stderr, "[BROWSER] scaling screenshot %dx%d -> %dx%d (uniform)\n", actualW, actualH, targetW, targetH)

	// Resize using high-quality interpolation
	dst := image.NewRGBA(image.Rect(0, 0, targetW, targetH))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, bounds, draw.Over, nil)

	// Re-encode
	var out bytes.Buffer
	if format == "png" {
		err = png.Encode(&out, dst)
	} else {
		err = jpeg.Encode(&out, dst, &jpeg.Options{Quality: 60})
	}
	if err != nil {
		return data, nil
	}

	return out.Bytes(), nil
}

func (c *Computer) DisplaySize() computer.DisplaySize { return c.display }

func (c *Computer) EffectiveEnvironment() (computer.EffectiveEnvironment, error) {
	return environment.Probe(c.ctx)
}

// SessionInfo implementation
func (c *Computer) SessionType() string { return "local" }
func (c *Computer) SessionID() string   { return "" }
func (c *Computer) CurrentURL() string {
	if c.ctx == nil {
		return ""
	}
	var url string
	_ = cdputil.Run(c.ctx, chromedp.Location(&url))
	return url
}

func (c *Computer) ExtractDOM(opts computer.ExtractOptions) (computer.ExtractResult, error) {
	if c.ctx == nil {
		return computer.ExtractResult{}, fmt.Errorf("local: no active session — call browser_session open first")
	}
	return domextract.Run(c.ctx, opts)
}

// gracefulCancel runs chromedp.Cancel(ctx) in a goroutine with a
// recover guard + 3s timeout. Used by Close and the relaunch paths.
//
// Two failure modes we have to tolerate:
//   - Cancel can take time (sends Browser.close over CDP, waits for
//     graceful exit so cookies + IndexedDB flush to disk). 3s cap.
//   - Cancel can PANIC with "close of closed channel" if the
//     underlying Browser's closingGracefully chan was already closed
//     elsewhere (an upstream context cancellation, the Browser
//     process dying mid-call, etc.). Recover keeps the panic from
//     crashing the program — the hard-cancel that runs after
//     gracefulCancel still fully cleans up.
func (c *Computer) gracefulCancel() {
	if c.ctx == nil {
		return
	}
	done := make(chan struct{}, 1)
	go func() {
		defer func() {
			_ = recover()
			done <- struct{}{}
		}()
		_ = chromedp.Cancel(c.ctx)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		// Cancel hung — fall through; cancel()/allocCancel() handle the rest.
	}
}

// Close shuts Chrome down. Tries graceful shutdown first via
// chromedp.Cancel (sends Browser.close over CDP, lets Chrome flush
// cookies / IndexedDB to disk before exiting) — load-bearing for
// persistent contexts, where SIGKILL would lose any state still in
// the cookie write journal. Always falls through to a hard cancel.
func (c *Computer) Close() error {
	if c.downloads != nil {
		_ = c.downloads.Close()
		c.downloads = nil
	}
	c.gracefulCancel()
	if c.cancel != nil {
		c.cancel()
	}
	if c.allocCancel != nil {
		c.allocCancel()
	}
	c.allocCtx = nil
	c.tabManager = nil
	c.tabTrackers = nil
	return nil
}

// gracefulTeardownForRelaunch is the same shutdown sequence Close
// runs, but inlined for the relaunch paths so they get cookie-flush
// behaviour identical to Close. Called from relaunchIfContextChanged
// (load-bearing — context switches must flush) and from
// relaunchIfProxyChanged (less critical but matches user expectations).
func (c *Computer) gracefulTeardownForRelaunch() {
	if c.downloads != nil {
		_ = c.downloads.Close()
		c.downloads = nil
	}
	c.gracefulCancel()
	if c.cancel != nil {
		c.cancel()
	}
	if c.allocCancel != nil {
		c.allocCancel()
	}
	c.allocCtx = nil
	c.tabManager = nil
	c.tabTrackers = nil
}

func (c *Computer) ListDownloads(ctx context.Context) ([]computer.Download, error) {
	if c.downloads == nil {
		return nil, downloads.ErrClosed
	}
	return c.downloads.ListDownloads(ctx)
}

func (c *Computer) WaitForDownload(ctx context.Context, id string) (computer.Download, error) {
	if c.downloads == nil {
		return computer.Download{}, downloads.ErrClosed
	}
	return c.downloads.WaitForDownload(ctx, id)
}

func (c *Computer) OpenDownload(ctx context.Context, id string) (io.ReadCloser, computer.Download, error) {
	if c.downloads == nil {
		return nil, computer.Download{}, downloads.ErrClosed
	}
	return c.downloads.OpenDownload(ctx, id)
}

func (c *Computer) DownloadEventCursor() uint64 {
	if c.downloads == nil {
		return 0
	}
	return c.downloads.DownloadEventCursor()
}

func (c *Computer) DownloadsStartedSince(cursor uint64) []computer.Download {
	if c.downloads == nil {
		return nil
	}
	return c.downloads.DownloadsStartedSince(cursor)
}

func (c *Computer) ListTabs() ([]computer.TabInfo, error) {
	return cdptabs.List(c.ctx)
}

func (c *Computer) ActiveTabID() string {
	return cdptabs.ActiveID(c.ctx)
}

func (c *Computer) SwitchTab(tabID string) error {
	if tabID == c.ActiveTabID() {
		return cdptabs.Activate(c.ctx, tabID)
	}
	if c.tabManager == nil {
		c.tabManager = cdptabs.NewManager(c.ctx, c.cancel)
	}
	ctx, cancel, created, err := c.tabManager.Switch(tabID)
	if err != nil {
		return err
	}
	if created && c.downloads != nil {
		if err := c.downloads.Attach(ctx); err != nil {
			return err
		}
	}
	c.ctx = ctx
	c.cancel = cancel
	c.attachStabilityTracker()
	c.labelMu.Lock()
	c.lastLabels = nil
	c.labelMu.Unlock()
	if err := environment.Apply(c.ctx, c.environment, c.display); err != nil {
		return fmt.Errorf("reapply browser environment: %w", err)
	}
	return nil
}

func (c *Computer) CloseTab(tabID string) error {
	tabs, err := c.ListTabs()
	if err != nil {
		return err
	}
	if len(tabs) <= 1 {
		return fmt.Errorf("cannot close last tab; close the browser session instead")
	}
	if tabID == c.ActiveTabID() {
		next := cdptabs.PickFallback(tabs, tabID)
		if next == "" {
			return fmt.Errorf("cannot close active tab without a fallback tab")
		}
		if err := c.SwitchTab(next); err != nil {
			return fmt.Errorf("switch fallback tab: %w", err)
		}
	}
	if err := cdptabs.Close(c.ctx, tabID); err != nil {
		return err
	}
	if c.tabManager != nil {
		if detached := c.tabManager.Forget(tabID); detached != nil && c.downloads != nil {
			c.downloads.Detach(detached)
		}
	}
	delete(c.tabTrackers, tabID)
	return nil
}

func sameProxyOrigin(origin, configured string) bool {
	a, err := url.Parse(origin)
	if err != nil {
		return false
	}
	b, err := url.Parse(configured)
	if err != nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

func (c *Computer) RefreshSemantics() error {
	var raw json.RawMessage
	if err := cdputil.Run(c.ctx, chromedp.Evaluate(som.EnumScript, &raw)); err != nil {
		return err
	}
	elements, err := som.UnmarshalElements(raw)
	if err != nil {
		return err
	}
	if som.ShouldAugmentAX(elements) {
		elements = som.MergeAX(elements, som.EnumerateViaAX(c.ctx, c.display.Width, c.display.Height))
	}
	labels := make(map[int]som.Element, len(elements))
	for _, el := range elements {
		labels[el.Label] = el
	}
	c.labelMu.Lock()
	c.lastLabels = labels
	c.labelMu.Unlock()
	c.refreshScrollRegions()
	return nil
}

func (c *Computer) BindRequest(ctx context.Context) func() { return cdputil.Bind(c.ctx, ctx) }

type proxyAuthAttempts struct {
	seen  map[fetch.RequestID]bool
	order []fetch.RequestID
}

func (a *proxyAuthAttempts) allow(event *fetch.EventAuthRequired, configured string) bool {
	if event.AuthChallenge == nil || event.AuthChallenge.Source != fetch.AuthChallengeSourceProxy || !sameProxyOrigin(event.AuthChallenge.Origin, configured) || a.seen[event.RequestID] {
		return false
	}
	if len(a.order) >= 128 {
		delete(a.seen, a.order[0])
		a.order = a.order[1:]
	}
	a.seen[event.RequestID] = true
	a.order = append(a.order, event.RequestID)
	return true
}

// ReadElement implements computer.ElementReader.
func (c *Computer) ReadElement(selector string, opts computer.ElementReadOptions) (computer.ElementReadResult, error) {
	if c.ctx == nil {
		return computer.ElementReadResult{}, fmt.Errorf("local: no active session — call browser_session open first")
	}
	return elementread.Run(c.ctx, selector, opts)
}

// ReadVideoFrames implements computer.VideoFrameReader.
func (c *Computer) ReadVideoFrames(opts computer.VideoFrameOptions) (computer.VideoFrameResult, error) {
	if c.ctx == nil {
		return computer.VideoFrameResult{}, fmt.Errorf("local: no active session — call browser_session open first")
	}
	return videoframes.Run(c.ctx, opts)
}

// EnablePageDiagnostics implements computer.PageDiagnosticsReporter.
func (c *Computer) EnablePageDiagnostics() {
	if c.diagnostics == nil {
		c.diagnostics = pagediag.New()
	}
	c.diagnostics.Attach(c.ctx)
}

// PageDiagnostics implements computer.PageDiagnosticsReporter.
func (c *Computer) PageDiagnostics(since uint64, clear bool) computer.PageDiagnostics {
	return c.diagnostics.Snapshot(since, clear)
}

// MaskForScreenshot implements computer.ScreenshotMasker.
func (c *Computer) MaskForScreenshot(mask computer.ScreenshotMask) (func(), error) {
	if c.ctx == nil {
		return nil, fmt.Errorf("local: no active session — call browser_session open first")
	}
	return screenmask.Apply(c.ctx, mask)
}

// ErrContextProfileInUse is returned by PurgeContextProfile when a live
// Chrome process still holds the profile's SingletonLock.
var ErrContextProfileInUse = errors.New("local context profile is in use")

// PurgeContextProfile deletes the on-disk Chrome user-data-dir (cookies,
// storage, cache) for a local context id. It refuses ids that could escape
// the contexts directory and profiles held by a running Chrome. removed is
// false when no profile existed.
func PurgeContextProfile(id string) (removed bool, err error) {
	if strings.TrimSpace(id) == "" {
		return false, fmt.Errorf("local context id required")
	}
	if err := validateContextID(id); err != nil {
		return false, err
	}
	base, err := filepath.Abs(localContextsBaseDir())
	if err != nil {
		return false, err
	}
	dir, err := filepath.Abs(contextDirFor(id))
	if err != nil {
		return false, err
	}
	if rel, relErr := filepath.Rel(base, dir); relErr != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.ContainsRune(rel, filepath.Separator) {
		return false, fmt.Errorf("invalid context_id %q", id)
	}
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("local context profile %q is not a directory", id)
	}
	if pid, _ := reclaimSingletonLockIfStale(dir); pid > 0 {
		return false, fmt.Errorf("%w by PID %d; close its session first", ErrContextProfileInUse, pid)
	}
	if err := os.RemoveAll(dir); err != nil {
		return false, err
	}
	return true, nil
}

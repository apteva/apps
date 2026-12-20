// Computer app — MCP browser runtime.
//
// Sessions opened via these tools are owned by this sidecar: an
// in-memory map keyed by sidecar-generated session_id holds the
// browser.Computer value, and an idle reaper closes anything not
// touched in 30 minutes. Attaching to a session the agent opened in
// core is not needed in the app-only model: browser_session opens or
// resumes app-owned sessions, and computer_use drives them.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	backends "github.com/apteva/apps/mcp/computer/internal/browser"
	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/checkedinput"
	"github.com/apteva/apps/mcp/computer/internal/browser/clickguard"
	"github.com/apteva/apps/mcp/computer/internal/browser/elementread"
	browserenvironment "github.com/apteva/apps/mcp/computer/internal/browser/environment"
	"github.com/apteva/apps/mcp/computer/internal/browser/fileupload"
	localbrowser "github.com/apteva/apps/mcp/computer/internal/browser/local"
	"github.com/apteva/apps/mcp/computer/internal/browser/mobile"
	"github.com/apteva/apps/mcp/computer/internal/browser/presentation"
	"github.com/apteva/apps/mcp/computer/internal/browser/providerhttp"
	"github.com/apteva/apps/mcp/computer/internal/browser/screenmask"
	"github.com/apteva/apps/mcp/computer/internal/browser/selectinput"
	"github.com/apteva/apps/mcp/computer/internal/browser/stability"
	"github.com/apteva/apps/mcp/computer/internal/browser/temporalinput"
	"github.com/apteva/apps/mcp/computer/internal/browser/textinput"
	_ "modernc.org/sqlite"
)

// ─── Manifest (also lives in apteva.yaml) ──────────────────────────
// Embedded so a built sidecar binary still self-describes if loaded
// without its source tree. Keep in sync with apteva.yaml — the
// platform reads the on-disk yaml at install time. main_test.go
// enforces drift on the load-bearing fields.

const manifestYAML = `schema: apteva-app/v1
name: computer
display_name: Computer
version: 0.23.0
description: |
  v0.23.0 distinguishes rejected browser inputs from uncertain outcomes.
  Declare recovery_selector and recovery_text before input and use
  verify_input to check a new visible result without replaying the action.
  Local Chrome retries transient startup failures. Native dropdowns verify
  the selected values on a unique matching replacement after a re-render.

  v0.22.3 paces Android native_type in pieces of up to 40 bytes. When a
  verified partial piece stops growing for 1.5 seconds, Computer can send
  the missing suffix up to twice. It never repeats Enter or a whole piece.

  v0.22.2 preserves real Android field text when an editor still reports
  a visible placeholder after typing. A matching displayed hint still
  counts as empty. Use Mobile 0.14.1+ for the same check during replacement
  and clearing.

  v0.22.1 waits for Android editors to finish displaying typed text. Computer
  rereads only while the same focused field shows a matching prefix. It stops
  on unexpected changes and never resends input.

  v0.22.0 types up to 3000 bytes of printable ASCII excluding percent on Android.
  Use Mobile 0.14.0+ for LF line breaks in multiline fields. Computer verifies
  the focused field and full draft after every piece and stops on any mismatch.

  v0.21.1 treats displayed Android hints as empty field values for native input,
  reads and guards while keeping the hints available as visible markers and
  targets. Use Mobile 0.13.2 or later for hint collection and clear verification.
  v0.21.0 keeps each project's contexts and sessions to itself in a global
  install. Every new context and session records its project; a call sees only
  rows from its own project, and a call without a project sees only rows
  without one. Another project's ids answer "not found". Context names are
  unique per project, so two projects can each have "Facebook"; provider
  context ids stay unique across the install. A project-scoped install claims
  its older empty-project rows at startup so they stay with that project if
  the install later moves to global.
  v0.20.0 lines up callers waiting for the same busy phone: an open with
  wait_seconds and an exact device joins that phone's waiting list, and only
  the oldest waiter asks Mobile for it, across projects on a global install.
  An open without wait_seconds is refused with mobile_device_busy
  (waiting_callers) while others are in line; a wait that ends in line reports
  queue_position. Callers see only their own place, never who is ahead.
  v0.19.0 waits for a busy phone instead of failing: a Mobile open refused
  because another session holds the phone returns error_code
  mobile_device_busy (retryable, retry_after_ms), and browser_session
  open takes wait_seconds (up to 300) to keep retrying until it frees up.
  v0.18.1 reports a native_wait timeout when its deadline interrupts a screen
  read. Android native input recognizes autocomplete and search fields
  before typing and when verifying the result.
  v0.18.0 lets native_tap and native_read take native_container on Android
  (Mobile 0.8.0+, capability native_list_target): the target ITEM >> PART is
  scoped to the one list entry containing ITEM, for lists such as a feed whose
  entries are not clickable rows, so the same control repeated in every entry
  (Comment, Like) can be told apart. ITEM must be in exactly one entry, PART
  must be one enabled control inside it, and its centre must lie inside the
  list; otherwise nothing is tapped. native_scroll_to with native_rows=items
  resolves ITEM >> PART the same way, so it can swipe until one entry's
  control is fully in view.
  v0.17.1 fixes repeated text in native_read_list native_rows=text: screens
  are joined where they overlap even when a line shows on only one of them
  (a control scrolled out at the edge, a label loaded late), so a block seen
  on two screens is read once.
  v0.17.0 adds native_read_list (Android, Mobile 0.8.0+): reads the visible
  text of one named scrollable list as rows (items, clickable) or one text,
  optionally swiping 0-10 times, never tapping; guards are rechecked on every
  screen and text-entry/password fields are skipped. native_replace accepts
  up to 4096 bytes of Unicode without line breaks (needs Mobile 0.11.0+ for
  Unicode or text over 256 bytes); native_type stays ASCII up to 256 bytes.
  After typing, Computer confirms the focused field it typed into holds the
  text, so placeholder-based targets verify once the placeholder is gone.
  v0.16.2 labels each video_frames image ("Frame N at X.XX s") and marks it
  to be kept across turns (MCP _meta io.apteva/label + io.apteva/retention
  keep). Cores that support it keep the frames after the agent's next
  action; older Cores ignore the hint. app-sdk v0.123.0.
  v0.16.1 upload_file failures report how far the file got: upload_phase
  (staging, resolving, assigning) and site_upload_dispatched (false, unknown,
  true), with a recover hint to check for an existing draft before retrying
  when the file may already have reached the site. Success returns
  site_upload_dispatched true.
  v0.16.0 adds computer_use action video_frames: copies frames from a page
  <video> at exact times (at_seconds or every_seconds) and returns them as
  images, even when a popup covers the player. Picks the playing video,
  reports ambiguous_video with candidates, restores playback afterwards.
  Waits out slow downloads, retries stalled jumps and lists any still
  loading in retry_at_seconds; never labels a frame with the wrong time.
  v0.15.0 adds Android selection with Mobile 0.8.0: row-scoped selectors
  (ROW >> PART), native_checked guards, native_select (taps only when needed,
  confirms the state) and native_scroll_to (swipes a list, never taps).
  v0.14.0 adds read-only read_element (text, value, attributes; sensitive
  fields withheld), a selector_text wait condition, opt-in page diagnostics
  via browser_diagnostics (origin/path/status only), masked screenshots,
  local profile purge on context delete, and fragment-tolerant navigate.
  v0.13.0 adds guarded Android password entry through Mobile with image-free observation, explicit confirmation and a unique secure-field selector.
  v0.12.0 exposes native iOS and Android screen guards with exact app,
  marker, account-field and unique-target checks. Supports bounded native reads,
  verified Android replacement/clearing, scoped repeated form controls and
  strict handling of duplicated Compose buttons without input replay.
  v0.11.0 adds structured scroll/screenshot recovery and opt-in bounded,
  deduplicated observations, with a real DeepSeek view-handoff regression.
  v0.10.0 adds persistent browser-view resources, install-scoped routing,
  and responsive side-panel/floating views with inactive polling suspension.
  v0.9.3 preserves explicit empty option values in the isolated browser test
  selection adapter. Missing or null selections are rejected before dispatch;
  text clearing and secret redaction retain their existing behavior.
  v0.9.2 adds structured Browserbase navigation diagnostics and one bounded
  fresh-page retry for explicitly read-only navigation. Exhausted reads and
  uncertain input outcomes require inspection before further writes.
  v0.9.0 adds optional, runtime-restricted local Chromium testing for Tests.
  v0.8.0 adds physical Mobile sessions through the existing session tools.
  Mobile startup retries preparation within a bounded window
  and reports explicit user authorization/setup states without replaying input.
  Browser and physical mobile sessions share browser_session, computer_use,
  saved target contexts and explicit backend capabilities. Mobile contexts
  reuse shared device data without isolated profiles or snapshot restore.
  v0.7.100 fixes upload preparation on hosted workers without a user cache.
  Staging defaults to the app's private data directory unless an operator
  sets APTEVA_UPLOAD_STAGING_DIR. Standalone sessions use the OS user cache.
  v0.7.99 stages large sources in private disk cache rather than memory-backed /tmp.
  v0.7.98 stages and hashes session-bound uploads before destructive site changes.
  Cloud uploads keep their size cap; explicit local sessions stream large files.
  v0.7.97 supports bounded rendered DOM extraction up to a 5 MB serialized
  response while retaining live form state, navigation and response limits.
  v0.7.96 serializes live form values, selections and checked state in DOM
  snapshots, including controls outside the viewport. It also preserves the
  opt-in extraction lifecycle that skips automatic final
  screenshots while preserving provider release, history and usage accounting.
  Watch, steer, and replay hosted browser sessions. v0.7.94 preserves headers,
  footers and sidebars when readability is disabled, and retains mailto and tel
  links in rendered DOM extraction. Existing browser controls and media upload
  behavior are preserved.
author: Apteva
homepage: https://github.com/apteva/apps/tree/main/mcp/computer
icon: /ui/icon.svg
icon_style: monochrome
scopes: [project, global]
requires:
  permissions:
    - db.write.app
    - net.egress
    - platform.connections.read_credentials
    - platform.connections.execute
    - platform.apps.call
  apps:
    - { name: mobile, version: ">=0.8.0", optional: true, reason: Physical device sessions through the Mobile app. }
  integrations:
    - role: browserbase
      kind: integration
      required: false
      compatible_slugs: [browserbase]
    - role: steel
      kind: integration
      required: false
      compatible_slugs: [steel]
    - role: browser-engine
      kind: integration
      required: false
      compatible_slugs: [browser-engine]
    - role: proxy-provider
      kind: integration
      mode: multiple
      required: false
      compatible_slugs: [dataimpulse, iproyal, proxy-cheap]
provides:
  http_routes:
    - prefix: /
  mcp_tools:
    - { name: browser_test_capabilities, description: Inspect the isolated local browser testing protocol. }
    - { name: browser_test_session, description: Manage an ephemeral restricted test browser. }
    - { name: browser_test_step, description: Execute a browser test action or structured observation. }
    - { name: browser_test_capture, description: Capture masked failure evidence for Tests. }
    - name: browser_session
      description: "Open a fresh app-owned browser session, inspect it, close it, or switch its tabs. For ordinary browsing, pass only action=open plus url or context_id/context_name, for example {\"action\":\"open\",\"url\":\"https://example.com\"}. Omit every other optional field unless the task explicitly requires that override; never populate optional fields with guessed or schema-default values. Computer ignores mechanically populated empty/default arguments and reports what it ignored. environment is an advanced QA/device-emulation override only, for a specifically requested user agent, locale, timezone, geolocation, scale, mobile, or touch profile. Never send environment for normal navigation, read-only audits, or saved-login contexts. Proxy overrides are also opt-in: omit proxy_mode and all proxy_* fields to use Computer settings. managed uses the selected browser backend's proxy, profile uses a safe configured profile returned by computer_proxy_profile_list, and direct explicitly disables proxies. Use presentation_mode=demo only for a requested user-facing walkthrough; fast is the default. Usually omit viewport to use Computer's default desktop viewport, 1600x800. session_id is the app-owned live br_* handle for status/close/computer_use only. Always use action=open for new browsing work. To continue saved login and browser state, open a new session with context_id or context_name; do not reuse a prior session_id. For tab control, call browser_session(action=tabs) to list open tabs, then browser_session(action=switch_tab, tab_id=...) or browser_session(action=close_tab, tab_id=...). Do not use keyboard shortcuts such as Ctrl+Tab, Ctrl+PageDown, or Ctrl+1-9 to switch browser tabs. Omitted timeout gives cloud sessions a 1800-second maximum lifetime. timeout terminates the entire cloud browser on wall-clock expiry even while it is active; omit it unless the user explicitly requested that exact provider lifetime. Never derive timeout from estimated task duration. Use computer_use timeout_ms for action waits. Prefer context_id from computer_context_list to reopen saved state; context_name works across backends when unique. For a NEW reusable context requested by the user, pass context_name with auto_create_context=true. For an EXISTING saved context, omit auto_create_context entirely, including false. Unknown saved context names/ids are rejected. Omitted names for new contexts are auto-generated. Sessions consume local or cloud resources. When browser work is complete and the user did not explicitly ask to keep the browser open, close it with browser_session(action=close, session_id=...). Closing is especially important for Browserbase/Steel sessions and persisted contexts because it releases provider resources and lets context state flush cleanly. Open, status, and close results include view, a stable browser-view resource reference with session_id props. Present it once: attach it in a progress message after opening for ongoing work, then reference the existing view in later progress and final replies. Explicit refreshes keep the same resource locator. Pinning does not extend browser lifetime; close normally to retain the final frame."
    - name: computer_use
      description: "Drive an app-owned browser session. Start with action=screenshot. Screenshots expose stable SoM target ids, a som_revision, safety state, semantic scroll_regions, date-field format metadata, and visible semantic calendar cells. Existing label and coordinate actions remain supported. Prefer target_id with som_revision across changing frames; optional expected_name and expected_role reject stale or contradictory targets. expected_text guards click identity. When dangerous=true, expected_effect and an identical confirm_consequence are required and checked against the live target before dispatch; omit both for ordinary clicks. For scroll, inspect returned scroll_regions before execution; target_id is required when multiple regions can move. Copy an observed ID, never guess scroll_document. For screenshot, omit observation and use annotate/include_som. Use compact=true for bounded, deduplicated iterative observations. Results report requested and actual regions, observed offsets, no/wrong movement, boundaries, and newly revealed controls. set_text preserves rich paragraph structure and uses scalar verification for native single-line inputs. set_temporal accepts ISO dates for native or confidently detected masked date fields and returns requested/actual values, format, and validity diagnostics. Prefer outcome-specific wait_for over page-wide wait_for_stable on dynamic sites. To verify navigation away from a known URL, use url_changed with the pre-action URL; url_equals is only for a known destination. Wait timeouts are structured observations, not failure of a prior action. Use batch with observation=som_delta for guarded action, outcome wait, and one lightweight semantic refresh without screenshot bytes. A click that starts a browser download may return downloads_started metadata; this does not mean the download completed. Use browser_download(action=wait), then browser_download(action=get)."
    - name: browser_download
      description: "List, wait for, or export files captured by an active browser session. After a click returns a dl_* id, wait for browser-confirmed completion before get. get exports the browser-captured bytes as a Core-managed blobref; it never refetches the URL and Computer never unzips or interprets the file. Actions: list, wait, get."
    - name: computer_context_create
      description: "Create or import an app-managed context. Mobile requires target.device_id (or device_id), binds the calling project, and reuses shared device data without isolated profiles or snapshots. Args: name, backend?, provider_context_id?, persist_default?, metadata?, auto_create_provider?."
    - name: computer_context_list
      description: "List app-managed browser contexts. Omit backend, or pass backend=all, to see every saved context across providers. Use backend=default/auto for the Computer app default provider. Only pass a concrete backend when the user explicitly wants that provider."
    - name: computer_context_get
      description: "Fetch one browser context by id, by backend+name, or by unique name across all backends when backend is omitted."
    - name: computer_context_update
      description: "Update browser context metadata/defaults. Args: id, name?, provider_context_id?, persist_default?, metadata?."
    - name: computer_context_delete
      description: "Delete or unlink an app-managed browser context. Args: id, delete_provider?, purge_profile? (local: also delete the Chrome profile folder)."
    - name: computer_proxy_profile_list
      description: "List safe proxy profiles available for agent-selected browser sessions. Returns profile ids, names, providers, countries, protocols, and sticky policies; never credentials or proxy URLs."
    - name: browser_open
      exposure: app_only
      description: "Compatibility alias for browser_session(action=open). For ordinary browsing pass only url or context_id/context_name. Omit every advanced optional field and never synthesize defaults. environment is only for explicitly requested QA/device emulation, never normal navigation, audits, or saved login."
    - name: browser_screenshot
      description: "Capture a clean PNG of the session viewport. Args: session_id, annotate? (default false; set true for Set-of-Mark labels), include_som? (default false; returns structured SoM targets only when true). Returns screenshot_url, a stable app-owned URL that continues serving the clean final frame after the browser closes."
    - name: browser_diagnostics
      description: "Read page problems recorded for a session opened with browser_session(action=open, diagnostics=true): exception messages, a console error count, and failed requests or HTTP responses >= 400 (method, origin, path and status only). Args: session_id, since?, clear?."
    - name: browser_extract
      exposure: app_only
      description: "Extract structured rendered DOM content from an app-owned browser session. Intended for bound apps such as Web; never agent-visible. Args: session_id, formats?, max_chars?, readability?, wait_ms?."
    - name: browser_recording
      description: "Retrieve recording metadata for active or historical app-owned sessions. Browserbase and Steel return app-owned HLS playback URLs; other backends return status=unsupported. Args: session_id."
    - name: browser_close
      exposure: app_only
      description: "Close a session opened by this app and release browser/provider resources. Use this when finished unless the user explicitly wants the session left open. Returns view, a browser-view component reference containing only session_id. Compatibility alias for browser_session(action=close)."
  ui_panels:
    - slot: project.page
      label: Browsers
      icon: monitor
      entry: /ui/ComputerPanel.mjs
  ui_components:
    - name: browser-session
      entry: /ui/BrowserCard.mjs
      slots: [chat.message_attachment]
    - name: browser-view
      entry: /ui/BrowserViewCard.mjs
      slots: [chat.message_attachment]
      resource_types: [computer.browser_session]
    - name: browser-timeline
      entry: /ui/TimelineCard.mjs
      slots: [chat.message_attachment]
    - name: browser-card
      entry: /ui/BrowserViewCard.mjs
      slots: [chat.message_attachment]
    - name: screenshot-with-som
      entry: /ui/ScreenshotCard.mjs
      slots: [chat.message_attachment]
    - name: live-view
      entry: /ui/LiveCard.mjs
      slots: [chat.message_attachment]
    - name: navigation-timeline
      entry: /ui/TimelineCard.mjs
      slots: [chat.message_attachment]
  publishes:
    - name: session.opened
      description: A browser session was opened or resumed by the Computer app.
      payload:
        session_id: string
        backend: string
        backend_session_id: string
        app_context_id: string
        context_name: string
        context_id: string
        persist: boolean
        current_url: string
    - name: session.closed
      description: A browser session was explicitly closed.
      payload:
        session_id: string
        backend: string
        backend_session_id: string
        recording_status: string
        close_reason: string
        app_context_id: string
        context_name: string
        persist: boolean
    - name: session.reaped
      description: A browser session was closed by the idle reaper.
      payload:
        session_id: string
        backend: string
        backend_session_id: string
        recording_status: string
        close_reason: string
        idle_seconds: integer
        app_context_id: string
        context_name: string
        persist: boolean
    - name: session.action
      description: A computer_use action completed successfully in a browser session.
      payload:
        session_id: string
        backend: string
        action: string
        label: integer
        coordinate: string
        text_length: integer
        key: string
        current_url: string
    - name: recording.ready
      description: A hosted browser session recording became playable.
      payload:
        session_id: string
        backend: string
        backend_session_id: string
        recording_status: string
    - name: recording.failed
      description: Hosted browser session recording retrieval failed.
      payload:
        session_id: string
        backend: string
        backend_session_id: string
        recording_status: string
        error: string
    - name: context.created
      description: An app-managed browser context was created or imported.
      payload:
        id: string
        name: string
        backend: string
        provider_context_id: string
        persist_default: boolean
        auto_created: boolean
    - name: context.updated
      description: An app-managed browser context was updated.
      payload:
        id: string
        name: string
        backend: string
        provider_context_id: string
        persist_default: boolean
        auto_created: boolean
    - name: context.deleted
      description: An app-managed browser context was deleted or unlinked.
      payload:
        id: string
        name: string
        backend: string
        provider_context_id: string
        provider_deleted: boolean
    - name: settings.updated
      description: Computer app provider settings were updated.
      payload:
        default_backend: string
        lock_backend: boolean
        default_proxy_mode: string
        default_proxy_profile_id: string
        lock_proxy_policy: boolean
runtime:
  kind: source
  source:
    repo: https://github.com/apteva/apps.git
    ref: computer/v0.23.0
    entry: mcp/computer
  port: 8080
  health_check: /health
db:
  driver: sqlite
  path: /data/computer.db
  migrations: migrations/
`

// newBackend is the factory the handlers use to construct a backend.
// Swapped by tests to inject a fake Computer without booting real
// Chrome / cloud sessions. Production path is backends.New verbatim.
var newBackend = backends.New

// idleTTL — sessions untouched for this long get reaped. Matches core's
// rough "agent abandoned the browser, free the resource" expectation;
// generous because cloud sessions (Browserbase/Steel) cost real money
// when leaked but a too-aggressive reaper would close mid-task sessions
// for callers that pause for human input.
const idleTTL = 30 * time.Minute
const reapInterval = 5 * time.Minute
const maxUploadBytes = 100 * 1024 * 1024
const recordingProcessingWindow = 15 * time.Minute
const internalAppCallerHeader = sdk.HeaderBoundCallerInstallID
const maxExtractChars = backends.MaxExtractChars
const defaultExtractChars = 50000
const maxExtractWaitMS = 10000

var errExtractSessionNotFound = errors.New("extraction session not found")
var errExtractUnsupported = errors.New("rendered DOM extraction unsupported")

type extractOptions struct {
	Formats     []string
	MaxChars    int
	Readability bool
	WaitMS      int
}

type extractRequest struct {
	Formats     []string `json:"formats,omitempty"`
	MaxChars    *int     `json:"max_chars,omitempty"`
	Readability *bool    `json:"readability,omitempty"`
	WaitMS      *int     `json:"wait_ms,omitempty"`
}

var sourceURLHTTPClient = http.DefaultClient
var sourceURLIPv4HTTPClient = &http.Client{Transport: ipv4OnlyTransport()}
var sourceURLPublicDNSHTTPClient = &http.Client{Transport: publicDNSTransport()}

// session is one open browser, owned by this sidecar.
type session struct {
	// failedUploadPhase is the phase a failing upload_file reached
	// (fileupload.Phase*); set only while that failure is reported.
	failedUploadPhase    string
	diagnostics          bool // page diagnostics recording was requested at open
	navigationBlocked    bool
	inputUncertain       bool
	pendingReceipt       *inputReceipt
	projectID            string
	actionMu             sessionLock
	preparedUpload       *preparedUpload
	comp                 backends.Computer
	backend              string
	presentation         backends.PresentationOptions
	backendSessionID     string
	appContextID         string
	contextName          string
	initialURL           string
	persist              bool
	extractionOnly       bool
	timeout              int
	proxy                SessionProxyState
	environment          backends.EnvironmentOptions
	providerState        backends.ProviderSessionState
	effectiveEnvironment *backends.EffectiveEnvironment
	openedAt             time.Time
	lastUsed             time.Time
	lastUsedMu           sync.Mutex
	somRevision          int
	somPrevious          map[string]backends.SetOfMarkTarget
	somDirty             bool
	owner                sessionOwner
}

type sessionOwner struct {
	ProjectID   string
	AgentID     int64
	ThreadID    string
	SubjectType string
	SubjectID   string
}

const (
	defaultDownloadWaitMS  = 30_000
	maximumDownloadWaitMS  = 120_000
	maxDownloadExportBytes = int64(64 << 20)
)

const (
	defaultCloudSessionTimeoutSeconds = 30 * 60
	minimumCloudSessionTimeoutSeconds = 60
	maximumCloudSessionTimeoutSeconds = 6 * 60 * 60
)

func effectiveSessionTimeout(backend string, requested int) int {
	if backend == "local" || backend == "service" {
		return 0
	}
	if requested == 0 {
		return defaultCloudSessionTimeoutSeconds
	}
	if requested < minimumCloudSessionTimeoutSeconds {
		return minimumCloudSessionTimeoutSeconds
	}
	if requested > maximumCloudSessionTimeoutSeconds {
		return maximumCloudSessionTimeoutSeconds
	}
	return requested
}

type reapedSession struct {
	ID               string
	Backend          string
	BackendSessionID string
	ContextID        string
	AppContextID     string
	ContextName      string
	Persist          bool
	TimeoutSeconds   int
	CurrentURL       string
	Width            int
	Height           int
	OpenedAt         time.Time
	LastUsedAt       time.Time
	Idle             time.Duration
	ProviderExpired  bool
	Proxy            SessionProxyState
	sess             *session
}

// registry holds open sessions across all callers in this sidecar
// process. The mutex protects the map only; per-session calls hit the
// underlying chromedp/CDP layers which serialize themselves.
type registry struct {
	mu sync.Mutex
	m  map[string]*session
}

func (r *registry) put(id string, s *session) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m[id] = s
}

func (r *registry) get(id string) (*session, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.m[id]
	if ok {
		s.lastUsedMu.Lock()
		s.lastUsed = time.Now()
		s.lastUsedMu.Unlock()
	}
	return s, ok
}

// peek observes a session without renewing its idle lifetime. Passive view
// polling and authorization must not keep an otherwise idle browser alive.
func (r *registry) peek(id string) (*session, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.m[id]
	return s, ok
}

// remove returns the session (if any) and removes it from the map. The
// caller is responsible for closing it — keeping close-outside-the-lock
// avoids holding the registry mutex during slow tear-down.
func (r *registry) remove(id string) (*session, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.m[id]
	if ok {
		delete(r.m, id)
	}
	return s, ok
}

// reapIdle removes sessions that have exceeded ttl. Closing and persistence
// belong to the app lifecycle layer because provider Close may clear metadata
// needed for historical recording lookup.
func (r *registry) reapIdle(ttl time.Duration) []string {
	reaped := r.reapIdleDetails(ttl)
	ids := make([]string, 0, len(reaped))
	for _, row := range reaped {
		ids = append(ids, row.ID)
	}
	return ids
}

func (r *registry) reapIdleDetails(ttl time.Duration) []reapedSession {
	type staleEntry struct {
		id              string
		s               *session
		providerExpired bool
	}
	r.mu.Lock()
	now := time.Now()
	cutoff := now.Add(-ttl)
	var stale []staleEntry
	for id, s := range r.m {
		providerExpired := s.backend != "local" && s.timeout > 0 && !s.openedAt.IsZero() && !now.Before(s.openedAt.Add(time.Duration(s.timeout)*time.Second))
		if s.usedAt().Before(cutoff) || providerExpired {
			stale = append(stale, staleEntry{id: id, s: s, providerExpired: providerExpired})
			delete(r.m, id)
		}
	}
	r.mu.Unlock()
	reaped := make([]reapedSession, 0, len(stale))
	for _, entry := range stale {
		s := entry.s
		s.actionMu.Lock()
		disp := s.comp.DisplaySize()
		reaped = append(reaped, reapedSession{
			ID:               entry.id,
			Backend:          s.backend,
			BackendSessionID: sessionBackendID(s),
			ContextID:        contextID(s.comp),
			AppContextID:     s.appContextID,
			ContextName:      s.contextName,
			Persist:          s.persist,
			TimeoutSeconds:   s.timeout,
			CurrentURL:       currentURL(s.comp),
			Width:            disp.Width,
			Height:           disp.Height,
			OpenedAt:         s.openedAt,
			LastUsedAt:       s.usedAt(),
			Idle:             now.Sub(s.usedAt()),
			ProviderExpired:  entry.providerExpired,
			Proxy:            s.proxy,
			sess:             s,
		})
		s.actionMu.Unlock()
	}
	return reaped
}

// ─── App ───────────────────────────────────────────────────────────

type App struct {
	// Own sidecar identity, captured before any sessions or reapers start.
	installID         int64
	browserTests      *testBrowserManager
	providerCleanupMu sync.Mutex
	reg               *registry
}

// globalCtx is the AppCtx captured at OnMount. HTTP handlers need an
// AppCtx (logger, the same one the tool handlers use) and the SDK's
// Route.Handler is a plain http.HandlerFunc that doesn't carry one.
// Same pattern storage / screenshots / other sidecars use.
var globalCtx *sdk.AppCtx

func (a *App) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest([]byte(manifestYAML))
	if err != nil {
		panic("invalid embedded manifest: " + err.Error())
	}
	return *m
}

func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx.AppDB() == nil {
		return errors.New("computer requires a db block")
	}
	a.installID = computerInstallID(ctx)
	if err := a.recoverBrowserTests(ctx); err != nil {
		a.browserTests.recoveryErr = err
		ctx.Logger().Warn("browser test recovery failed; browser testing disabled", "error", err.Error())
	}
	a.reg = &registry{m: map[string]*session{}}
	globalCtx = ctx
	if err := claimUnscopedRows(ctx); err != nil {
		return fmt.Errorf("claim rows for install project: %w", err)
	}
	if err := recoverLegacyProviderLeases(ctx); err != nil {
		return fmt.Errorf("recover provider leases: %w", err)
	}
	interrupted, err := dbInterruptActiveSessions(ctx.AppDB(), time.Now())
	if err != nil {
		return fmt.Errorf("interrupt orphaned computer sessions: %w", err)
	}
	if _, err := ctx.AppDB().Exec(`UPDATE computer_provider_leases SET pending=1, terminal_status='interrupted' WHERE terminal_status<>'released'`); err != nil {
		return err
	}
	go a.reaper(ctx)
	ctx.Logger().Info("computer mounted", "tools", len(a.MCPTools()), "idle_ttl", idleTTL.String(), "interrupted_sessions", interrupted)
	return nil
}

// computerInstallID uses backend identity, never the calling app or tool arguments.
// Standalone hosts without identity retain the legacy inline view reference.
func computerInstallID(ctx *sdk.AppCtx) int64 {
	if id, err := strconv.ParseInt(os.Getenv("APTEVA_INSTALL_ID"), 10, 64); err == nil && id > 0 {
		return id
	}
	if platform := ctx.PlatformAPI(); platform != nil {
		if identity, err := platform.WhoAmI(); err == nil && identity != nil && identity.InstallID > 0 {
			return identity.InstallID
		}
	}
	ctx.Logger().Warn("Computer install identity unavailable; persistent browser views disabled")
	return 0
}

func (a *App) OnUnmount(ctx *sdk.AppCtx) error {
	a.closeAllBrowserTests(ctx)
	// Best-effort close on shutdown. We don't lock for the whole sweep
	// — each session is serialized with in-flight actions.
	if a.reg == nil {
		return nil
	}
	a.reg.mu.Lock()
	sessions := a.reg.m
	a.reg.m = map[string]*session{}
	a.reg.mu.Unlock()
	for id, s := range sessions {
		s.actionMu.Lock()
		if _, err := a.finalizeSession(ctx, id, s, "interrupted", "app_unmount", "session.closed"); err != nil && ctx != nil {
			ctx.Logger().Warn("computer session shutdown failed", "session_id", id, "err", err.Error())
		}
		s.actionMu.Unlock()
	}
	return nil
}

func (a *App) Channels() []sdk.ChannelFactory    { return nil }
func (a *App) Workers() []sdk.Worker             { return nil }
func (a *App) EventHandlers() []sdk.EventHandler { return nil }

// HTTPRoutes — endpoints the dashboard panel uses to list, open,
// steer, and close sessions. UI bundles under /ui/* are served by the
// platform's static handler; /health is auto-registered by the SDK.
// All routes are reachable through the platform proxy at
// /api/apps/computer/<pattern>.
func (a *App) HTTPRoutes() []sdk.Route {
	routes := []sdk.Route{
		{Method: http.MethodGet, Pattern: "/contexts", Handler: a.handleContextsCollection},
		{Method: http.MethodPost, Pattern: "/contexts", Handler: a.handleContextsCollection},
		{Method: http.MethodGet, Pattern: "/contexts/{id}", Handler: a.handleContextItem},
		{Method: http.MethodPatch, Pattern: "/contexts/{id}", Handler: a.handleContextItem},
		{Method: http.MethodDelete, Pattern: "/contexts/{id}", Handler: a.handleContextItem},
		{Method: http.MethodPost, Pattern: "/workflow-constraints", Handler: a.handleWorkflowConstraints},
		{Method: http.MethodDelete, Pattern: "/workflow-constraints/{id}", Handler: a.handleWorkflowConstraints},
		{Method: http.MethodGet, Pattern: "/settings", Handler: a.handleSettings},
		{Method: http.MethodPatch, Pattern: "/settings", Handler: a.handleSettings},
		{Method: http.MethodGet, Pattern: "/proxy-profiles", Handler: a.handleProxyProfilesCollection},
		{Method: http.MethodPost, Pattern: "/proxy-profiles", Handler: a.handleProxyProfilesCollection},
		{Method: http.MethodGet, Pattern: "/proxy-profiles/{id}", Handler: a.handleProxyProfileItem},
		{Method: http.MethodPatch, Pattern: "/proxy-profiles/{id}", Handler: a.handleProxyProfileItem},
		{Method: http.MethodDelete, Pattern: "/proxy-profiles/{id}", Handler: a.handleProxyProfileItem},
		{Method: http.MethodGet, Pattern: "/proxy-connections", Handler: a.handleProxyConnections},
		{Method: http.MethodGet, Pattern: "/proxy-resources", Handler: a.handleProxyResources},
		{Method: http.MethodGet, Pattern: "/sessions", Handler: a.handleListSessions},
		{Method: http.MethodPost, Pattern: "/sessions", Handler: a.handleOpenSession},
		{Method: http.MethodDelete, Pattern: "/sessions/{id}", Handler: a.handleCloseSession},
		{Method: http.MethodGet, Pattern: "/sessions/{id}/tabs", Handler: a.handleSessionTabs},
		{Method: http.MethodPost, Pattern: "/sessions/{id}/tabs/{tab_id}/switch", Handler: a.handleSwitchTab},
		{Method: http.MethodDelete, Pattern: "/sessions/{id}/tabs/{tab_id}", Handler: a.handleCloseTab},
		{Method: http.MethodPost, Pattern: "/sessions/{id}/use", Handler: a.handleComputerUse},
		{Method: http.MethodPost, Pattern: "/internal/sessions/{id}/extract", Handler: a.handleInternalSessionExtract},
		{Method: http.MethodGet, Pattern: "/sessions/{id}/presentation", Handler: a.handleSessionPresentation},
		{Method: http.MethodGet, Pattern: "/sessions/{id}/timeline", Handler: a.handleSessionTimeline},
		{Method: http.MethodGet, Pattern: "/sessions/{id}/stream", Handler: a.handleSessionStream},
		{Method: http.MethodGet, Pattern: "/sessions/{id}/recording", Handler: a.handleRecordingMetadata},
		{Method: http.MethodGet, Pattern: "/sessions/{id}/recording/{stream_id}", Handler: a.handleRecordingPlaylist},
		{Method: http.MethodGet, Pattern: "/sessions/{id}/recording/{stream_id}/asset", Handler: a.handleRecordingAsset},
		// /sessions/{id}/screenshot returns the raw PNG inline (not the
		// base64-wrapped MCP-tool shape) so the panel's <img src> can
		// poll it directly for a cheap "live" view.
		{Method: http.MethodGet, Pattern: "/sessions/{id}/screenshot", Handler: a.handleSessionScreenshot},
	}
	for i := range routes {
		if strings.Contains(routes[i].Pattern, "/sessions/{id}") {
			handler := routes[i].Handler
			routes[i].Handler = func(w http.ResponseWriter, r *http.Request) {
				id := ""
				parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
				for i, part := range parts {
					if part == "sessions" && i+1 < len(parts) {
						id = parts[i+1]
						break
					}
				}
				if err := a.authorizeSessionProject(appCtxForRequest(r, nil), id); err != nil {
					httpErr(w, http.StatusNotFound, "session not found")
					return
				}
				handler(w, r)
			}
		}
	}
	return routes

}

func (a *App) MCPTools() []sdk.Tool {
	return append(a.browserTestTools(), []sdk.Tool{
		{
			Name: "browser_session",
			Description: "Session lifecycle for browser and Mobile targets; tab control is browser-only. backend=mobile accepts device_id or target (kind, device_id, platform, physical, mode, app_id). Saved Mobile contexts bind the exact device and project; they reuse shared device app data without isolation or snapshot restore. Results report capabilities; only use supported actions. Mobile timeout is a renewable lease of 30..3600 seconds (default 900). Actions: open, status, close, tabs, switch_tab, close_tab. " +
				"Ordinary open: pass only action=open plus url? or context_id?/context_name?. Generic example: {\"action\":\"open\",\"url\":\"https://example.com\"}. Omit every other optional field unless the task explicitly requires that override; never populate optional fields with guessed or schema-default values. " +
				"Advanced open overrides are backend?, persist?, auto_create_context?, timeout?, proxy_mode?/proxy_profile?/proxy_country?/proxy_sticky?, viewport?, environment?, and presentation_mode?. " +
				"environment is advanced, opt-in QA/device emulation and requires environment_override=true. Never send environment for normal navigation, read-only audits, or saved-login contexts; omit environment_override there too. " +
				"Proxy overrides are opt-in; omit proxy_mode and every proxy_* selector to use Computer's configured routing. " +
				"Use presentation_mode=demo for visible cursor/click feedback, human-paced typing, non-interactive structured-control cues, and longer holds in user-facing walkthroughs. " +
				"Usually omit viewport to use Computer's default desktop viewport, 1600x800. Pass viewport when a specific resolution is needed, for example mobile/tablet testing or a site-specific requirement. " +
				"session_id is the app-owned live br_* handle for status/close/computer_use and cannot reopen a closed session. " +
				"Always use action=open for new browsing work. To continue saved login and browser state, open a new session with context_id or context_name; do not reuse a prior session_id. " +
				"For tab control, call action=tabs first, then action=switch_tab with tab_id or action=close_tab with tab_id. " +
				"Do not use keyboard shortcuts such as Ctrl+Tab, Ctrl+PageDown, or Ctrl+1-9 to switch browser tabs. " +
				"Omitted timeout gives cloud sessions a 1800-second maximum lifetime. timeout is not a page-load, action, or task timeout: it terminates the entire cloud browser on wall-clock expiry even while the agent is active. Omit timeout unless the user explicitly requests that exact provider session lifetime. Never derive timeout from estimated task duration; a task expected to take one minute still omits timeout. Use computer_use timeout_ms for action waits. Explicit timeout accepts 60-21600 seconds. Results expose effective timeout, session started/expires/age, provider status, and browser-observed locale/timezone. " +
				"Prefer context_id returned by computer_context_list to reopen saved browser state; context_name works across providers when unique. " +
				"For a NEW reusable context requested by the user, pass context_name with auto_create_context=true. For an EXISTING saved context, omit auto_create_context entirely, including false. Unknown saved context names/ids are rejected. Omitted names for new contexts are auto-generated. " +
				"Sessions consume local or cloud resources. When browser work is complete and the user did not explicitly ask to keep the browser open, close it with browser_session(action=close, session_id=...). " +
				"Closing is especially important for Browserbase/Steel sessions and persisted contexts because it releases provider resources and lets context state flush cleanly. " +
				"Returns {session_id, backend_session_id, backend, current_url, active_tab_id, tabs, context_id, debug_url, width, height, view}. " +
				"When the user asks to see the browser while you work, send the returned view in a progress message immediately after open and before further browsing, even for a quick task. Do not wait until final. view is a stable browser-view resource reference with session_id props. Present it once: attach it in a progress message after opening for ongoing work, then reference the existing view in later progress and final replies. Explicit refreshes keep the same resource locator. Pinning does not extend browser lifetime; close normally to retain the final frame.",
			InputSchema: strictSchemaObject(map[string]any{
				"action":            map[string]any{"type": "string", "enum": []string{"open", "status", "close", "tabs", "switch_tab", "close_tab"}},
				"session_id":        map[string]any{"type": "string", "description": "App-owned live br_* session id for status/close/computer_use. It cannot reopen a closed session; start a fresh session with action=open."},
				"tab_id":            map[string]any{"type": "string", "description": "Browser tab/page target id for switch_tab or close_tab."},
				"backend":           map[string]any{"type": "string", "enum": []string{"local", "browserbase", "steel", "browser-engine", "service", "mobile"}, "description": "Optional provider override. Omit for normal browsing so Computer uses its configured default."},
				"presentation_mode": map[string]any{"type": "string", "enum": []string{"fast", "demo"}, "description": "Opt-in recording presentation layer. fast preserves normal automation behavior (default); demo shows a non-interactive cursor/click pulse and structured-control cues on CDP backends, types short text character by character, and holds visible states. Presentation overlays never dispatch input events or replace agent actions."},
				"url":               map[string]any{"type": "string"},
				"context_id":        map[string]any{"type": "string", "description": "App-managed saved context id. Unknown ids return context_not_found. Import provider ids with computer_context_create or use the explicit provider_context_id compatibility argument."},
				"target":            targetSchema(),
				"device_id":         map[string]any{"type": "string", "description": "Exact Mobile device id; requires backend=mobile."},
				"wait_seconds":      map[string]any{"type": "integer", "minimum": 0, "maximum": 300, "description": "backend=mobile open only: if another session holds the phone, wait in line for up to this many seconds (oldest waiter gets the phone first) instead of failing with mobile_device_busy. Omit to fail at once; while others are in line an open without wait_seconds is refused."},
				"context_name":      map[string]any{"type": "string", "description": "App-managed context name. Pass this when creating or reopening a reusable saved context."},
				"provider_context_id": map[string]any{
					"type": "string",
				},
				"auto_create_context":  map[string]any{"type": "boolean", "description": "Create an app-managed context if no context_id/name/provider_context_id matches. For reusable contexts, also pass context_name; omitted names are auto-generated fallback names."},
				"persist":              map[string]any{"type": "boolean"},
				"diagnostics":          map[string]any{"type": "boolean", "description": "Opt-in: record page exceptions, console error counts, failed requests and HTTP responses >= 400 for this session; read them with browser_diagnostics. Default false records nothing."},
				"extraction_only":      map[string]any{"type": "boolean", "description": "Read-only extraction lifecycle: skip automatic final screenshots on close; cleanup and usage accounting remain enabled."},
				"timeout":              map[string]any{"type": "integer", "minimum": minimumCloudSessionTimeoutSeconds, "maximum": maximumCloudSessionTimeoutSeconds, "default": defaultCloudSessionTimeoutSeconds, "description": "Entire cloud browser session's maximum wall-clock lifetime in seconds, including while actively used. Omit unless the user explicitly requested this exact provider lifetime. Never infer it from estimated task duration: a one-minute task still omits timeout. This is not a page-load, action, wait, or task timeout; use computer_use timeout_ms for action waits. Default 1800 (30 minutes); accepted range 60-21600 (6 hours)."},
				"proxy_mode":           map[string]any{"type": "string", "enum": []string{"auto", "direct", "managed", "profile"}, "description": "Advanced routing override only. Omit this and all proxy_* fields for normal browsing. profile uses a configured profile; managed uses the browser backend's proxy; direct disables proxies."},
				"proxy_profile":        map[string]any{"type": "string", "description": "Only for proxy_mode=profile. Configured profile id or unique name from computer_proxy_profile_list. Never guess or synthesize this value."},
				"proxy_country":        map[string]any{"type": "string", "description": "Only for an explicitly requested managed/profile country override. Two-letter ISO code such as DE. Omit otherwise."},
				"proxy_sticky":         map[string]any{"type": "string", "enum": []string{"rotating", "session", "context"}, "description": "Only for proxy_mode=profile when a sticky lifetime was explicitly requested. Omit otherwise; context requires an app-managed browser context."},
				"environment_override": map[string]any{"type": "boolean", "description": "Required true acknowledgement when environment is supplied. Omit both fields for ordinary browsing and saved-login contexts."},
				"environment":          sessionEnvironmentSchema(),
				"viewport": map[string]any{
					"type":        "object",
					"description": "Optional. Usually omit to use Computer's default desktop viewport, 1600x800. Pass width/height when a specific resolution is needed.",
					"properties": map[string]any{
						"width":  map[string]any{"type": "integer", "description": "Viewport width in CSS pixels. Default is 1600 when viewport is omitted."},
						"height": map[string]any{"type": "integer", "description": "Viewport height in CSS pixels. Default is 800 when viewport is omitted."},
					},
				},
			}, []string{"action"}),
			Handler:    a.toolBrowserSession,
			HandlerCtx: a.toolBrowserSessionCaller,
		},
		{
			Name: "computer_use",
			Description: "Use action=prepare_upload before a destructive file replacement: it stages and hashes the exact source in this session without sending it to the website. Then upload_file with the identical source arguments and require_prepared=true. Default cloud uploads retain a 100 MiB cap; explicitly configured local sessions can stream up to 5 GiB. No login context migration occurs. Drive a session opened by browser_session. For Mobile use screenshot plus pixel coordinate clicks, swipe (coordinate start plus to_x/to_y), home, key=home|enter (Android also back), launch_app/stop_app with app_id, type, scroll or navigate. Mobile has no DOM/SoM guards; do not send semantic arguments. Consult session capabilities. Browser workflows follow: Default workflow: call action=screenshot first; screenshots contain Set-of-Mark numeric badges on interactive elements. " +
				"To click, use action=click with label=N from the latest screenshot. label must be >= 1; do not pass 0. Structured SoM reports accessible_name, disabled, loading, dangerous, and destructive_effect. Computer re-checks the live target immediately before dispatch. Pass expected_text for target identity. Operator-owned workflow constraints independently restrict the resource, commit effect and scheduled time; acknowledgements cannot override them. For a scheduling task, do not click an immediate Publish control to look for scheduling afterward. When dangerous=true, also pass expected_effect and repeat that exact generic effect in confirm_consequence; Computer rejects missing or contradictory consequence intent before mouse dispatch. Omit both consequence fields for ordinary clicks. Prefer label over coordinate; use coordinate only for targets with no badge such as canvas or custom rendered widgets. Raw coordinates receive the same consequence guard. Do not pass both; when both are present, coordinate wins. selector is accepted for deterministic compatibility flows, but agents should continue using fresh screenshot labels when available. " +
				"For an operation outcome, prefer action=wait_for with declarative URL, text, selector, semantic-target, or media conditions; target_state=ready|loading|enabled|disabled|checked|unchecked ignores unrelated page activity. For an embed, use media_present and media_error together with match=any to wait for a terminal rendered-player-or-error outcome. Computer reports the visible provider/source and player state but does not decide whether the media is the intended asset. Use action=wait_for_stable only when the whole page must become quiet. " +
				"If the page asks to Browse, choose, attach, upload, or drop a file, use action=upload_file with a fresh label or target_id and its som_revision, plus source_url/base64/file_path. Optional expected_name and expected_role must copy accessible_name and role from the current semantic target; omit an expectation when that field is absent, and never infer role from tag/type; omit expected_text, expected_effect, and confirm_consequence, which are click/double_click-only. A compatibility selector must match exactly one element. After a stale-target rejection, take action=screenshot with include_som=true and retry upload_file with the new target and original file source; do not click Browse or operate the native OS file picker. For native image uploads, verify the visible image preview and draft-save state afterward; media_present checks an audio/video player, not a still-image preview. " +
				"For any native select, dropdown, combobox, listbox, or multiselect, use action=select_option first with label/selector plus text/value or texts/values and optional mode=replace|add|remove|toggle; do not click options one by one or use keyboard navigation unless select_option fails. Custom button comboboxes are opened and inspected automatically. An unavailable option returns error_code, control_kind, menu_open, current_value, visible_options, recoverable=false, and a refreshed som_revision instead of a generic backend error. " +
				"For checkboxes, radio buttons, and ARIA switches, use action=set_checked with label/selector plus checked=true|false instead of blind clicking. For long text fields, textareas, contenteditable editors, or message/post composers, use action=set_text with label/selector plus text instead of click + Control+A + type; use newline_mode=compact for public messages when blank paragraph gaps are not desired. For native or masked date/time fields, use action=set_temporal with a current target_id (preferred), label, or selector plus an ISO value such as 2026-07-01 or a time such as 11:00 AM. Computer converts ISO dates when placeholder/pattern/locale makes the displayed format clear and reports requested, actual, format_hint, and validity. A detected text mask gets one trusted-key fallback after setter reversion. If direct entry is still rejected, use returned recovery_targets or choose the desired visible role=gridcell by target_id and expected_name; never guess an aria-label CSS selector from the accessible name. Calendar-grid clicks return changed rendered values with the compact semantic observation. If the UI shows separate date and time fields, call set_temporal separately on each field. " +
				"If a click opens exactly one new tab, Computer automatically follows it and reports switched_tab=true. For explicit tab control, call browser_session(action=tabs) to list tabs, then browser_session(action=switch_tab, tab_id=...) or browser_session(action=close_tab, tab_id=...). " +
				"Do not use Ctrl+Tab, Ctrl+PageDown, or Ctrl+1-9 for browser tab switching. Use action=key for page/editor commands such as Tab, Backspace, Control+A, Control+Z; use action=type only for short literal text and full date/time values such as 2026-06-05 or 08:00 PM. " +
				"For action=scroll, inspect returned scroll_regions BEFORE execution. If more than one region can move in the requested direction, target_id is REQUIRED: copy the intended returned ID, never guess scroll_document. Pass target_id for the intended region and optionally expected_name/expected_role. Scroll reports the region that actually moved, before/after offsets, moved, wrong_target, at_start/at_end, and newly revealed controls. amount is CSS pixels; use 200-500 for a small viewport move and omit amount for the 300px default. " +
				"For explicitly read-only navigation, set read_only=true to allow one bounded Browserbase fresh-page retry on transient network failure. Never use it to replay or recover an uncertain write. Navigation failures return structured diagnostics and block subsequent writes until a successful read-only navigation or an explicit context reopen after inspection. " +
				"Use action=navigate with url for direct navigation, action=back for browser history, and action=reload to refresh the current page. Do not emulate these with Control+L, Alt+ArrowLeft, or F5. " +
				"Use action=batch for a consequential click followed by wait_for so the declared external outcome is verified without risking a duplicate retry. Consequential clicks always return a lightweight SoM delta and action_dispatched/outcome_verified fields; outcome_verified remains false until an explicit wait condition proves the result. For action=screenshot OMIT observation; use annotate and include_som. Use compact=true for iterative observations, and observation=som_delta only for NON-screenshot post-action refreshes; batch keeps observation=screenshot as its compatibility default. Semantic labels and target ids become stale after page-changing actions and must be refreshed before reuse. Actions: screenshot, batch, navigate, back, reload, click, double_click, type, key, scroll, wait, wait_for, wait_for_stable, upload_file, select_option, set_checked, set_text, set_temporal, read_element, verify_input, video_frames. For uncertain writes, call verify_input with the returned recovery_id only when a success marker was declared before input. Never replay an uncertain write. " +
				"Use action=read_element with selector to read an element's text, value, and visibility without changing the page (all=true returns up to 20 matches); sensitive inputs such as password fields never return a value. Page errors are read with browser_diagnostics on sessions opened with diagnostics=true. " +
				"To see what a video on the page shows, use action=video_frames with at_seconds (exact times) or every_seconds: it copies frames from the page's <video> at those times and returns them as images, even when a popup covers the player. Describe the frames right away; they are not kept in history. If it reports ambiguous_video, pass video_index from the listed candidates. " +
				"Scroll regions include bounded content_hints naming controls in each panel, including below the viewport; use those hints to choose which panel to scroll. Snapshots include checked (true/false), indeterminate for mixed checkboxes, and current_value for ordinary form fields including time inputs. Use these values to verify configuration without repeating input; password values are omitted. " +
				"Args: session_id, action, url? (navigate only), tab_id?, coordinate? (\"x,y\"), label? (Set-of-Mark label), target_id? (stable SoM target or scroll region), som_revision? (stale-target guard), selector? (CSS selector), expected_text? (click identity guard), expected_effect?, confirm_consequence?, expected_name?, expected_role?, checked?, source_url?, base64?, filename?, mime_type?, file_path?, text?, value?, texts?, values?, mode?, newline_mode?, key?, direction?, amount?, duration?, conditions?, match?, quiet_ms?, timeout_ms?, observation?, annotate? (screenshot only, default true). " +
				"Screenshot and wait responses include media_embed_status=loading|loaded|rejected|unknown, visible player/iframe, thumbnail/duration/configuration evidence, explicit media error text, normalized provider/source when available, and draft_save_state. They highlight a visible media block even when a requested text condition did not match. Screenshot responses also include compact safety_targets and som_delta; pass include_som=true for every structured target. Ordinary actions return a compact summary plus screenshot_url instead of embedding duplicate image bytes. Full tabs and viewport metadata are available from browser_session.",
			InputSchema: schemaObject(map[string]any{
				"native_app":       map[string]any{"type": "string", "description": "Exact foreground app: Android package ID or iOS app label."},
				"native_required":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "maxItems": 12},
				"native_target":    map[string]any{"type": "string", "description": "One exact resource ID, accessibility label or visible text. On Android, 'ROW >> PART' scopes PART (text/id/description or class) to the one clickable row containing ROW; with native_container, to the one list entry containing ROW."},
				"password":         map[string]any{"type": "string", "description": "Secret input for native_type_secure; never returned."},
				"native_values":    map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Exact expected values for uniquely identified screen fields, e.g. the active account header."},
				"native_checked":   map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "boolean"}, "description": "Android: selector -> required checked state, verified before acting. Supports row scoping, e.g. 'Page name >> android.widget.RadioButton'. Requires Mobile 0.8.0+."},
				"native_state":     map[string]any{"type": "boolean", "description": "native_select: desired checked state (default true). Already in that state returns native_value=unchanged without tapping."},
				"native_container": map[string]any{"type": "string", "description": "native_scroll_to and native_read_list: the one scrollable list to swipe inside or read (resource id, text, description or class). native_tap and native_read (Android, capability native_list_target): scopes native_target 'ITEM >> PART' to the one list entry containing ITEM, for lists such as a feed whose entries are not clickable rows."},
				"max_swipes":       map[string]any{"type": "integer", "minimum": 0, "maximum": 20, "description": "native_scroll_to: swipe limit 1-20 (default 8). native_read_list: 0-10 (default 0, the current screen only)."},
				"native_rows":      map[string]any{"type": "string", "enum": []string{"items", "clickable", "text"}, "description": "native_read_list grouping: items (default; one row per list entry such as a feed post or profile section), clickable (one row per tappable row such as a search result or inbox row) or text (the whole list as one text in reading order, such as a profile). native_scroll_to (capability native_list_target): items resolves native_target 'ITEM >> PART' inside the one list entry containing ITEM instead of inside a clickable row."},
				"max_items":        map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "description": "native_read_list: row limit (default 20)."},
				"session_id":       map[string]any{"type": "string"},
				"read_only":        map[string]any{"type": "boolean", "description": "Only for navigate: explicitly asserts this is a read-only GET. Browserbase may retry a transient network failure once in a fresh page in the same saved context. Never use for an uncertain Save, upload, submission or write; inspect instead."},
				"action":           map[string]any{"type": "string", "enum": []string{"native_assert", "native_wait", "native_tap", "native_tap_badged", "native_tap_if_present", "native_type", "native_type_secure", "native_replace", "native_clear", "native_read", "native_read_list", "native_select", "native_scroll_to", "swipe", "home", "launch_app", "stop_app", "screenshot", "batch", "navigate", "back", "reload", "click", "double_click", "type", "key", "scroll", "wait", "wait_for", "wait_for_stable", "prepare_upload", "upload_file", "select_option", "set_checked", "set_text", "set_temporal", "read_element", "verify_input", "video_frames"}},
				"steps": map[string]any{
					"type": "array", "minItems": 1, "maxItems": 20,
					"description": "For action=batch. Ordered click/double_click/scroll/wait/wait_for/wait_for_stable steps. A timed-out wait stops later steps but returns completed steps and the requested final observation. Batch defaults observation=screenshot for compatibility; use som_delta for a compact semantic refresh.",
					"items":       map[string]any{"type": "object"},
				},
				"url":                 map[string]any{"type": "string", "description": "Required for action=navigate. Absolute http(s) URL to load in the current tab."},
				"tab_id":              map[string]any{"type": "string", "description": "Optional active tab/page target to switch to before running the action."},
				"coordinate":          map[string]any{"type": "string"},
				"label":               map[string]any{"type": "integer", "minimum": 1, "description": "Positive Set-of-Mark target number shown as a colored badge in the latest screenshot. Prefer this over coordinate for click/double_click. Do not pass 0."},
				"target_id":           map[string]any{"type": "string", "description": "Stable target id from som/som_delta, or semantic region id from scroll_regions. Prefer this over a mutable numeric label when available."},
				"som_revision":        map[string]any{"type": "integer", "minimum": 1, "description": "Optional revision returned by som_delta. Rejects a label/target_id if a newer screenshot has replaced its target map."},
				"recovery_selector":   map[string]any{"type": "string", "description": "Optional CSS selector for a unique success marker on the same tab and URL. Declare with recovery_text on the original browser input or individual batch step."},
				"recovery_text":       map[string]any{"type": "string", "description": "Exact non-sensitive visible text proving this specific input succeeded. It must not already match before input."},
				"recovery_id":         map[string]any{"type": "string", "description": "For verify_input only. Use the pending ID from recovery.arguments to verify the original result without sending input."},
				"selector":            map[string]any{"type": "string", "description": "CSS selector for action=click, upload_file, select_option, set_checked, set_text, set_temporal, read_element, or video_frames (must match exactly one <video>). For upload_file it must match exactly one element; prefer a fresh label/target_id. For click this is a compatibility target for deterministic app flows; agents should keep using a fresh screenshot label when available."},
				"at_seconds":          map[string]any{"type": "array", "items": map[string]any{"type": "number", "minimum": 0}, "minItems": 1, "maxItems": 24, "description": "For video_frames: exact times in seconds to copy frames from. Not with every_seconds."},
				"every_seconds":       map[string]any{"type": "number", "minimum": 0.04, "description": "For video_frames: copy a frame every N seconds from start_seconds to end_seconds, capped by max_frames."},
				"start_seconds":       map[string]any{"type": "number", "minimum": 0, "description": "For video_frames with every_seconds. Default 0."},
				"end_seconds":         map[string]any{"type": "number", "minimum": 0, "description": "For video_frames with every_seconds. Default: the end of the video."},
				"max_frames":          map[string]any{"type": "integer", "minimum": 1, "maximum": 24, "description": "For video_frames. Default 12; extra times are reported with truncated=true."},
				"max_edge":            map[string]any{"type": "integer", "minimum": 64, "maximum": 1920, "description": "For video_frames: longest side of each frame in pixels. Default 1024; never enlarged."},
				"format":              map[string]any{"type": "string", "enum": []string{"jpeg", "png"}, "description": "For video_frames. Default jpeg (recommended: frames stay alongside the text summary)."},
				"quality":             map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "description": "For video_frames with format=jpeg. Default 80."},
				"min_height":          map[string]any{"type": "integer", "minimum": 0, "description": "For video_frames: frames decoded below this height get one retry and are flagged low_resolution."},
				"images":              map[string]any{"type": "string", "enum": []string{"mcp", "inline"}, "description": "For video_frames. mcp (default, for agents) returns image blocks; inline (for apps) returns base64 in the JSON, capped at 4 MiB."},
				"video_index":         map[string]any{"type": "integer", "minimum": 0, "description": "For video_frames: pick a video by its index from the candidates an ambiguous_video error lists. Not with selector."},
				"all":                 map[string]any{"type": "boolean", "description": "For read_element: return up to 20 matching elements instead of only the first. count always reports the total number of matches."},
				"include_hidden":      map[string]any{"type": "boolean", "description": "For read_element: count and read hidden matches too. Defaults true so hidden status markers can be read; false counts visible matches only."},
				"expected_text":       map[string]any{"type": "string", "description": "For click/double_click only; omit for upload_file (use expected_name with a fresh label/target_id instead). The intended exact accessible name is verified atomically at dispatch time along with loading/disabled state. Always pass it for clicks that save, submit, publish, delete, send, pay, or navigate. Required when a raw coordinate lands on a consequential control; recommended for label/target_id/selector clicks."},
				"expected_effect":     map[string]any{"type": "string", "enum": []string{"navigation_only", "open_configuration", "save_draft", "immediate_external_commit", "scheduled_external_commit", "message_send", "financial_action", "delete", "permission_change", "account_change"}, "description": "For click/double_click only. State the intended semantic effect. Required when the live target is consequential; omit for ordinary clicks unless distinguishing navigation/configuration intent."},
				"confirm_consequence": map[string]any{"type": "string", "enum": []string{"immediate_external_commit", "scheduled_external_commit", "message_send", "financial_action", "delete", "permission_change", "account_change"}, "description": "For a consequential click only. Explicitly repeat the exact expected_effect to acknowledge the externally visible or irreversible consequence. Omit for ordinary navigation/editing."},
				"expected_name":       map[string]any{"type": "string", "description": "Optional semantic accessible-name guard for target_id/label actions, including upload_file and scroll. This checks the observed semantic target; selector-only calls do not use this guard."},
				"expected_role":       map[string]any{"type": "string", "description": "Optional semantic role guard for target_id/label actions, including upload_file and scroll. Copy the exact reported role; omit when role is absent. Do not infer it from tag or type."},
				"checked":             map[string]any{"type": "boolean", "description": "For action=set_checked. Desired final checked state for a checkbox, radio button, ARIA checkbox, or ARIA switch."},
				"source_url":          map[string]any{"type": "string", "description": "For action=upload_file. HTTP(S) URL to download and upload."},
				"base64":              map[string]any{"type": "string", "description": "For action=upload_file. Base64 file content, optionally as a data URL."},
				"filename":            map[string]any{"type": "string", "description": "For action=upload_file with source_url/base64. Suggested filename."},
				"mime_type":           map[string]any{"type": "string", "description": "For action=upload_file with base64. MIME type hint."},
				"expected_sha256":     map[string]any{"type": "string", "description": "Optional lowercase SHA-256 required by prepare_upload."},
				"require_prepared":    map[string]any{"type": "boolean", "description": "Require the exact source staged by prepare_upload in this session; never fetch again after a destructive replacement."},
				"file_path":           map[string]any{"type": "string", "description": "For action=upload_file. Local app filesystem path; mainly for local/dev/manual use."},
				"text":                map[string]any{"type": "string", "description": "For action=type, short literal text. For action=set_text, the full text to put into an input, textarea, contenteditable editor, or message/post composer. For action=select_option, one option display text to select. For action=set_temporal, accepted as a fallback value. When focused on native date/time inputs, action=type can normalize full values like 2026-06-05, 08:00 PM, or 2026-06-05 08:00 PM, but set_temporal is safer when focus is unstable. For split date/time UIs, target the date field and time field in separate calls."},
				"value":               map[string]any{"type": "string", "description": "For action=select_option, one option value to select. For action=set_text, accepted as fallback text when text is omitted. For action=set_temporal, prefer an ISO date such as 2026-07-01; Computer converts it for confidently detected masked date fields and returns requested, normalized, and actual values plus format/validity diagnostics. Use 11:00 AM for a time field, or a combined value only when the target is one datetime field."},
				"texts":               map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "For action=select_option. Multiple option display texts."},
				"values":              map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "For action=select_option. Multiple option values."},
				"mode":                map[string]any{"type": "string", "enum": []string{"replace", "add", "remove", "toggle", "append"}, "description": "For action=select_option, replace is default and add/remove/toggle are intended for multiselect controls. For action=set_text, use replace (default) or append."},
				"newline_mode":        map[string]any{"type": "string", "enum": []string{"preserve", "compact"}, "description": "For action=set_text. preserve keeps line breaks exactly; compact collapses repeated blank lines to single line breaks for public messages/composers."},
				"key":                 map[string]any{"type": "string", "description": "For action=key. Page/editor command key such as Enter, Tab, Backspace, Escape, ArrowUp, Control+A, Control+Z, Meta+A, or Shift+Tab. Do not use action=type for command keys. Do not use Ctrl+Tab, Ctrl+PageDown, or Ctrl+1-9 for browser tab switching; call browser_session(action=tabs) then browser_session(action=switch_tab)."},
				"to_x":                map[string]any{"type": "integer", "description": "Swipe endpoint X in observed screen pixels."},
				"to_y":                map[string]any{"type": "integer", "description": "Swipe endpoint Y in observed screen pixels."},
				"app_id":              map[string]any{"type": "string", "description": "Mobile bundle/package id for launch_app or stop_app."},
				"direction":           map[string]any{"type": "string", "enum": []string{"up", "down", "left", "right"}, "description": "For action=scroll, or native_scroll_to (down or up; default down)."},
				"amount":              map[string]any{"type": "integer", "description": "For action=scroll. CSS pixels, not wheel ticks. Defaults to 300 when omitted; use 200-500 for a small viewport move."},
				"duration":            map[string]any{"type": "integer"},
				"conditions": map[string]any{"type": "array", "minItems": 1, "maxItems": 8, "description": "For wait_for. Declarative browser outcomes. match defaults to any.", "items": map[string]any{"type": "object", "properties": map[string]any{
					"type":           map[string]any{"type": "string", "enum": []string{"url_changed", "url_equals", "url_contains", "text_present", "text_absent", "selector_present", "selector_absent", "selector_text", "target_present", "target_absent", "target_state", "media_present", "media_error"}, "description": "Outcome predicate. selector_text matches when any element for selector (hidden included, sensitive excluded) has text (or form value) equal to / containing value per op. target_state waits on one control without requiring page-wide quiet. media_present matches a rendered player/media block; media_error matches an explicit rejected-media error. Combine both conditions with match=any for a terminal media outcome."},
					"value":          map[string]any{"type": "string", "description": "Required for URL/text conditions. For url_changed, pass the URL before the action (success means current URL differs). For url_equals/url_contains, pass the desired destination URL/value. For text conditions, pass visible text."},
					"selector":       map[string]any{"type": "string", "description": "CSS selector required for selector conditions."},
					"op":             map[string]any{"type": "string", "enum": []string{"equals", "contains"}, "description": "For selector_text. Defaults equals. Whitespace is collapsed; case-insensitive unless case_sensitive=true."},
					"target_id":      map[string]any{"type": "string", "description": "Current semantic target id required for target conditions."},
					"state":          map[string]any{"type": "string", "enum": []string{"ready", "loading", "enabled", "disabled", "checked", "unchecked"}, "description": "Required for target_state."},
					"case_sensitive": map[string]any{"type": "boolean"},
				}, "required": []string{"type"}}},
				"match":       map[string]any{"type": "string", "enum": []string{"any", "all"}, "description": "For wait_for with multiple conditions. Defaults any."},
				"quiet_ms":    map[string]any{"type": "integer", "minimum": 100, "maximum": 10000, "description": "For wait_for, optional time the outcome must remain matched. For wait_for_stable, required page-wide quiet interval; default 1500 ms."},
				"timeout_ms":  map[string]any{"type": "integer", "minimum": 500, "maximum": 30000, "description": "For video_frames, total time budget (default 20000). For wait_for/wait_for_stable, maximum wait. Timeout is returned as structured timed_out=true, not failure of a prior action."},
				"compact":     map[string]any{"type": "boolean", "description": "Use true for iterative screenshot/semantic observations: target metadata appears once, deltas can reference added_ids/changed_ids, revealed/safety IDs reference those targets, and target arrays have a 64 KiB budget with explicit truncation/coverage flags. Omit for the legacy response shape."},
				"observation": map[string]any{"type": "string", "enum": []string{"none", "som_delta", "screenshot"}, "description": "For non-screenshot actions only. NEVER pass observation with action=screenshot; omit it and use annotate/include_som. Final observation after an action or batch. som_delta refreshes semantic targets without returning image bytes. Batch defaults screenshot; scroll and waits default som_delta; other actions default none."},
				"annotate":    map[string]any{"type": "boolean", "description": "For action=screenshot, include Set-of-Mark labels in the returned image. Defaults true for computer_use so agent click flow remains label-based."},
				"som":         map[string]any{"type": "boolean", "description": "Alias for annotate."},
				"include_som": map[string]any{"type": "boolean", "description": "For action=screenshot. Opt-in structured Set-of-Mark targets in the response. Defaults false to keep MCP payloads small."},
			}, []string{"session_id", "action"}),
			Handler:    a.toolComputerUseNative,
			HandlerCtx: a.toolComputerUseMCP,
		},
		{
			Name:        "browser_download",
			Description: "List, wait for, or export files captured by an active browser session. Workflow: after computer_use clicks a download control, use action=list when the click did not return downloads_started; use action=wait with its dl_* download_id until browser-confirmed completed/failed/cancelled state; then use action=get to receive a Core-managed blobref file handle. Click success never proves download completion. get exports the browser-captured bytes and never refetches the source URL. Computer does not unzip or interpret files. Actions: list, wait, get.",
			InputSchema: strictSchemaObject(map[string]any{
				"action":      map[string]any{"type": "string", "enum": []string{"list", "wait", "get"}},
				"session_id":  map[string]any{"type": "string", "description": "Active app-owned br_* browser session."},
				"download_id": map[string]any{"type": "string", "description": "Opaque dl_* id returned by downloads_started, list, or wait. Required for wait and get."},
				"timeout_ms":  map[string]any{"type": "integer", "minimum": 0, "maximum": maximumDownloadWaitMS, "default": defaultDownloadWaitMS, "description": "Bounded wait duration for action=wait. This does not alter browser-session lifetime."},
			}, []string{"action", "session_id"}),
			HandlerCtx: a.toolBrowserDownload,
		},
		{
			Name:        "computer_context_create",
			Description: "Create or import an app-managed context. Mobile requires target.device_id (or device_id), binds the calling project, and reuses shared device data without isolated profiles or snapshots. Browserbase creates a provider Context immediately; local/browser-engine use the app id as provider id; Steel materializes the profile id on first persisted session.",
			InputSchema: schemaObject(map[string]any{
				"name":                 map[string]any{"type": "string"},
				"backend":              map[string]any{"type": "string", "enum": []string{"local", "browserbase", "steel", "browser-engine", "mobile"}},
				"provider_context_id":  map[string]any{"type": "string"},
				"persist_default":      map[string]any{"type": "boolean"},
				"metadata":             map[string]any{"type": "object"},
				"target":               targetSchema(),
				"device_id":            map[string]any{"type": "string"},
				"auto_create_provider": map[string]any{"type": "boolean"},
			}, []string{"name"}),
			Handler: a.toolContextCreate,
		},
		{
			Name:        "computer_context_list",
			Description: "List app-managed browser contexts. Omit backend, or pass backend=all, to see every saved context across providers. Use backend=default/auto for the Computer app default provider. Only pass a concrete backend when the user explicitly wants that provider.",
			InputSchema: schemaObject(map[string]any{
				"backend": map[string]any{"type": "string", "enum": []string{"all", "default", "auto", "local", "browserbase", "steel", "browser-engine", "mobile"}, "description": "Omit or use all to list all contexts. Use default/auto for the app default provider. Concrete providers filter and may hide contexts saved under another provider."},
			}, nil),
			Handler: a.toolContextList,
		},
		{
			Name:        "computer_context_get",
			Description: "Fetch one app-managed browser context by id, by backend+name, or by unique name across all backends when backend is omitted.",
			InputSchema: schemaObject(map[string]any{
				"id":      map[string]any{"type": "string"},
				"backend": map[string]any{"type": "string", "enum": []string{"local", "browserbase", "steel", "browser-engine", "mobile"}},
				"name":    map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolContextGet,
		},
		{
			Name:        "computer_context_update",
			Description: "Update context name, provider id, persist default, or metadata. Args: id, name?, provider_context_id?, persist_default?, metadata?.",
			InputSchema: schemaObject(map[string]any{
				"id":                  map[string]any{"type": "string"},
				"name":                map[string]any{"type": "string"},
				"provider_context_id": map[string]any{"type": "string"},
				"persist_default":     map[string]any{"type": "boolean"},
				"metadata":            map[string]any{"type": "object"},
				"target":              targetSchema(),
			}, []string{"id"}),
			Handler: a.toolContextUpdate,
		},
		{
			Name:        "computer_context_delete",
			Description: "Delete or unlink an app-managed browser context. Args: id, delete_provider? (Browserbase only; default false), purge_profile? (local only; default false: also delete the on-disk Chrome profile with its cookies and storage; refused while a session uses it).",
			InputSchema: schemaObject(map[string]any{
				"id":              map[string]any{"type": "string"},
				"delete_provider": map[string]any{"type": "boolean"},
				"purge_profile":   map[string]any{"type": "boolean", "description": "Local contexts only: also delete the Chrome profile folder (cookies, storage, cache). Refused while an active session uses the context."},
			}, []string{"id"}),
			Handler: a.toolContextDelete,
		},
		{
			Name:        "computer_proxy_profile_list",
			Description: "List enabled proxy profiles that agents may select when opening a browser session. Returns only safe routing metadata and never credentials or proxy URLs.",
			InputSchema: schemaObject(map[string]any{}, nil),
			Handler:     a.toolProxyProfileList,
		},
		{
			Name:     "browser_open",
			Exposure: sdk.ToolExposureAppOnly,
			Description: "Compatibility alias for browser_session(action=open). For existing saved contexts omit auto_create_context entirely (do not send false); missing contexts return context_not_found. For ordinary browsing pass only url or context_id/context_name; omit all advanced optional fields and never synthesize defaults. Args: backend? (local|browserbase|steel|browser-engine, default from Computer app settings), " +
				"url? (navigate after open), context_name?, auto_create_context?, timeout?, viewport?, presentation_mode? (fast|demo, default fast). Use demo for visible, human-paced actions and non-interactive structured-control cues in live views and recordings. Usually omit viewport to use Computer's default desktop viewport, 1600x800. Pass viewport when a specific resolution is needed, for example mobile/tablet testing or a site-specific requirement. " +
				"Pass environment only for an explicitly requested QA/device-emulation profile; never send it for normal navigation, audits, or saved login. " +
				"Browserbase honors timeout as max session lifetime. " +
				"For a NEW reusable context requested by the user, pass context_name with auto_create_context=true. For an EXISTING saved context, omit auto_create_context entirely, including false. Unknown saved context names/ids are rejected. Omitted names for new contexts are auto-generated. " +
				"Returns {session_id, backend, current_url, width, height}. " +
				"Session owned by this sidecar until browser_close or 30-minute idle reaper.",
			InputSchema: schemaObject(map[string]any{
				"backend":           map[string]any{"type": "string", "enum": []string{"local", "browserbase", "steel", "browser-engine", "service", "mobile"}, "description": "Optional provider override. Omit for normal browsing so Computer uses its configured default."},
				"presentation_mode": map[string]any{"type": "string", "enum": []string{"fast", "demo"}, "description": "Opt-in recording presentation layer. fast preserves normal automation behavior (default); demo adds non-interactive visual cues and pacing without replacing agent actions."},
				"url":               map[string]any{"type": "string"},
				"context_id":        map[string]any{"type": "string"},
				"target":            targetSchema(),
				"device_id":         map[string]any{"type": "string", "description": "Exact Mobile device id; requires backend=mobile."},
				"wait_seconds":      map[string]any{"type": "integer", "minimum": 0, "maximum": 300, "description": "backend=mobile open only: if another session holds the phone, wait in line for up to this many seconds (oldest waiter gets the phone first) instead of failing with mobile_device_busy. Omit to fail at once; while others are in line an open without wait_seconds is refused."},
				"context_name":      map[string]any{"type": "string", "description": "App-managed context name. Pass this when creating or reopening a reusable saved context."},
				"provider_context_id": map[string]any{
					"type": "string",
				},
				"auto_create_context":  map[string]any{"type": "boolean", "description": "Create an app-managed context if no context_id/name/provider_context_id matches. For reusable contexts, also pass context_name; omitted names are auto-generated fallback names."},
				"persist":              map[string]any{"type": "boolean"},
				"diagnostics":          map[string]any{"type": "boolean", "description": "Opt-in page diagnostics recording; read with browser_diagnostics."},
				"extraction_only":      map[string]any{"type": "boolean", "description": "Skip automatic final screenshots for read-only extraction; provider release and accounting remain enabled."},
				"timeout":              map[string]any{"type": "integer", "minimum": minimumCloudSessionTimeoutSeconds, "maximum": maximumCloudSessionTimeoutSeconds, "default": defaultCloudSessionTimeoutSeconds, "description": "Entire cloud browser session's maximum wall-clock lifetime in seconds, including while actively used. Omit unless explicitly requested. Default 1800 (30 minutes)."},
				"proxy_mode":           map[string]any{"type": "string", "enum": []string{"auto", "direct", "managed", "profile"}, "description": "Advanced routing override only. Omit this and all proxy_* fields for normal browsing."},
				"proxy_profile":        map[string]any{"type": "string", "description": "Only for proxy_mode=profile. Never guess or synthesize this value."},
				"proxy_country":        map[string]any{"type": "string", "description": "Only for an explicitly requested managed/profile country override. Omit otherwise."},
				"proxy_sticky":         map[string]any{"type": "string", "enum": []string{"rotating", "session", "context"}, "description": "Only for proxy_mode=profile when explicitly requested. Omit otherwise."},
				"environment_override": map[string]any{"type": "boolean", "description": "Required true acknowledgement when environment is supplied."},
				"environment":          sessionEnvironmentSchema(),
				"viewport": map[string]any{
					"type":        "object",
					"description": "Optional. Usually omit to use Computer's default desktop viewport, 1600x800. Pass width/height when a specific resolution is needed.",
					"properties": map[string]any{
						"width":  map[string]any{"type": "integer", "description": "Viewport width in CSS pixels. Default is 1600 when viewport is omitted."},
						"height": map[string]any{"type": "integer", "description": "Viewport height in CSS pixels. Default is 800 when viewport is omitted."},
					},
				},
			}, nil),
			Handler: a.toolBrowserOpen,
		},
		{
			Name: "browser_screenshot",
			Description: "Capture a clean PNG of the session's current viewport. Args: session_id, annotate? (default false; set true for Set-of-Mark labels), include_som? (default false; returns structured SoM targets only when true). " +
				"Returns {png_b64, screenshot_url, current_url, width, height} and som only when include_som=true. screenshot_url remains valid as the clean final frame after the session closes.",
			InputSchema: schemaObject(map[string]any{
				"session_id":  map[string]any{"type": "string"},
				"annotate":    map[string]any{"type": "boolean", "description": "Include Set-of-Mark labels in the image. Defaults false for clean capture/export screenshots."},
				"som":         map[string]any{"type": "boolean", "description": "Alias for annotate."},
				"compact":     map[string]any{"type": "boolean", "description": "Opt-in compact response: one image envelope without the legacy png_b64 alias; structured target arrays are bounded with explicit truncation flags."},
				"include_som": map[string]any{"type": "boolean", "description": "Opt-in structured Set-of-Mark targets in the response. Defaults false to keep MCP payloads small."},
				"mask": map[string]any{
					"type":        "object",
					"description": "Hide credentials for this capture only, then restore the page. Password and sensitive-marked fields are always hidden; inputs=true hides every form field; secrets hides any text or field value containing one of the values. Secrets are used for this call only and never stored, logged or returned. A masked result has no screenshot_url.",
					"properties": map[string]any{
						"inputs":  map[string]any{"type": "boolean"},
						"secrets": map[string]any{"type": "array", "maxItems": 20, "items": map[string]any{"type": "string"}},
					},
				},
			}, []string{"session_id"}),
			Handler: a.toolBrowserScreenshot,
		},
		{
			Name: "browser_diagnostics",
			Description: "Read page problems recorded for a session opened with browser_session(action=open, diagnostics=true): uncaught exception messages, a count of console errors, and failed requests / HTTP responses >= 400. " +
				"Request entries carry method, origin, path, status (0 when no response) and error only — never query strings, headers or bodies. Lists are capped; truncated=true means older entries were dropped. " +
				"Pass the returned cursor as since to read only newer problems, and clear=true to discard what has been recorded. Args: session_id, since?, clear?.",
			InputSchema: strictSchemaObject(map[string]any{
				"session_id": map[string]any{"type": "string", "description": "Active app-owned br_* session opened with diagnostics=true."},
				"since":      map[string]any{"type": "integer", "minimum": 0, "description": "Cursor from a previous read; only newer problems are returned. Omit or 0 for everything kept."},
				"clear":      map[string]any{"type": "boolean", "description": "Discard all recorded problems after this read. Default false."},
			}, []string{"session_id"}),
			Handler: a.toolBrowserDiagnostics,
		},
		{
			Name:        "browser_extract",
			Description: "Extract structured rendered DOM content from an app-owned browser session. Intended for bound apps such as Web; never agent-visible. Args: session_id, formats?, max_chars?, readability?, wait_ms? (maximum 10000).",
			Exposure:    sdk.ToolExposureAppOnly,
			InputSchema: schemaObject(map[string]any{
				"session_id":  map[string]any{"type": "string"},
				"formats":     map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"text", "markdown", "html", "metadata", "structured_data", "json", "links", "images", "regions"}}},
				"max_chars":   map[string]any{"type": "integer", "description": "Maximum aggregate response budget. Default 50000; maximum 5000000."},
				"readability": map[string]any{"type": "boolean", "description": "Prefer the primary article/content region. Defaults true; false retains headers, footers and sidebars."},
				"wait_ms":     map[string]any{"type": "integer", "description": "Optional wait before extraction for client-rendered pages; maximum 10000."},
			}, []string{"session_id"}),
			Handler: a.toolBrowserExtract,
		},
		{
			Name:        "browser_recording",
			Description: "Retrieve provider-neutral playback metadata for an active or historical app-owned browser session. Browserbase and Steel recordings become playable after the session closes; recently closed sessions may return status=processing. Returns app-owned playlist URLs and never provider credentials or provider API URLs. Args: session_id.",
			InputSchema: schemaObject(map[string]any{
				"session_id": map[string]any{"type": "string", "description": "Durable app-owned br_* session id returned by browser_session(open)."},
			}, []string{"session_id"}),
			Handler: a.toolBrowserRecording,
		},
		{
			Name:        "browser_close",
			Exposure:    sdk.ToolExposureAppOnly,
			Description: "Close a session opened by this app and release browser/provider resources. Use this when finished unless the user explicitly wants the session left open. Args: session_id. Returns view, a stable browser-view resource reference with session_id props. Present it once: attach it in a progress message after opening for ongoing work, then reference the existing view in later progress and final replies. Explicit refreshes keep the same resource locator. Pinning does not extend browser lifetime; close normally to retain the final frame. Idempotent — unknown ids return {closed:false}.",
			InputSchema: schemaObject(map[string]any{
				"session_id": map[string]any{"type": "string"},
			}, []string{"session_id"}),
			Handler: a.toolBrowserClose,
		},
	}...)
}

// ─── Tool handlers ─────────────────────────────────────────────────

func (a *App) toolContextCreate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	rec, err := a.createContextRecord(ctx, args)
	if err != nil {
		return nil, err
	}
	return map[string]any{"context": rec}, nil
}

func (a *App) toolContextList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	db := appDB(ctx)
	if db == nil {
		return nil, fmt.Errorf("context catalog unavailable")
	}
	requestedBackend := strings.TrimSpace(stringArg(args, "backend"))
	backend, err := resolveContextListBackend(ctx, requestedBackend)
	if err != nil {
		return nil, err
	}
	rows, err := dbListContexts(db, callerProject(ctx), backend)
	if err != nil {
		return nil, err
	}
	rows = visibleContexts(ctx, rows)
	out := map[string]any{
		"contexts":          rows,
		"backend":           firstNonEmpty(backend, "all"),
		"requested_backend": requestedBackend,
	}
	if requestedBackend != "" && requestedBackend != "all" {
		allRows, err := dbListContexts(db, callerProject(ctx), "")
		if err != nil {
			return nil, err
		}
		allRows = visibleContexts(ctx, allRows)
		out["available_backends"] = contextBackends(allRows)
		out["total_contexts"] = len(allRows)
		if len(rows) == 0 && len(allRows) > 0 {
			out["other_contexts"] = allRows
			out["hint"] = fmt.Sprintf("No contexts found for backend %q. Omit backend or pass backend=all to list all saved contexts.", backend)
		}
	}
	return out, nil
}

func (a *App) toolContextGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	db := appDB(ctx)
	if db == nil {
		return nil, fmt.Errorf("context catalog unavailable")
	}
	var rec *ComputerContext
	var err error
	if id := stringArg(args, "id"); id != "" {
		rec, err = dbGetContext(db, id)
	} else {
		name := stringArg(args, "name")
		if name == "" {
			return nil, fmt.Errorf("id or name required")
		}
		backend := strings.TrimSpace(stringArg(args, "backend"))
		if backend != "" {
			rec, err = dbGetContextByName(db, callerProject(ctx), backend, name)
		} else {
			matches, matchErr := dbGetContextsByName(db, callerProject(ctx), name)
			if matchErr != nil {
				return nil, matchErr
			}
			matches = visibleContexts(ctx, matches)
			switch len(matches) {
			case 0:
				err = errContextNotFound
			case 1:
				rec = matches[0]
			default:
				return map[string]any{
					"found":     false,
					"ambiguous": true,
					"contexts":  matches,
					"hint":      "Multiple contexts share this name. Pass context_id, or pass backend with name.",
				}, nil
			}
		}
	}
	if err != nil {
		if errors.Is(err, errContextNotFound) {
			return map[string]any{"found": false}, nil
		}
		return nil, err
	}
	if !contextVisible(ctx, rec) {
		return map[string]any{"found": false}, nil
	}
	return map[string]any{"found": true, "context": rec}, nil
}

func (a *App) toolContextUpdate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	db := appDB(ctx)
	if db == nil {
		return nil, fmt.Errorf("context catalog unavailable")
	}
	id := stringArg(args, "id")
	if id == "" {
		return nil, fmt.Errorf("id required")
	}
	existing, err := dbGetContext(db, id)
	if err != nil {
		return nil, err
	}
	if !contextVisible(ctx, existing) {
		return nil, errContextNotFound
	}
	fields := map[string]any{}
	if raw, ok := args["target"]; ok {
		target, err := parseSessionTarget(existing.Backend, map[string]any{"target": raw})
		if err != nil {
			return nil, err
		}
		if existing.Backend == "mobile" && target.DeviceID == "" {
			return nil, errors.New("mobile context requires an exact device_id")
		}
		fields["target_json"] = encodeJSON(target)
	}
	if existing.Backend == "mobile" && stringArg(args, "provider_context_id") != "" {
		return nil, errors.New("mobile contexts do not support browser provider profiles")
	}
	if name := strings.TrimSpace(stringArg(args, "name")); name != "" {
		fields["name"] = name
	}
	if providerID := stringArg(args, "provider_context_id"); providerID != "" {
		fields["provider_context_id"] = providerID
	}
	if v, ok := boolArg(args, "persist_default"); ok {
		if existing.Backend == "mobile" && !v {
			return nil, errors.New("mobile context cannot discard device data")
		}
		fields["persist_default"] = v
	}
	if raw, ok := args["metadata"]; ok {
		metadataJSON, err := marshalMetadata(raw)
		if err != nil {
			return nil, err
		}
		fields["metadata_json"] = metadataJSON
	}
	rec, err := dbUpdateContext(db, id, fields)
	if err != nil {
		return nil, err
	}
	emitEvent(ctx, "context.updated", contextEventPayload(rec))
	return map[string]any{"context": rec}, nil
}

func (a *App) toolContextDelete(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	db := appDB(ctx)
	if db == nil {
		return nil, fmt.Errorf("context catalog unavailable")
	}
	id := stringArg(args, "id")
	if id == "" {
		return nil, fmt.Errorf("id required")
	}
	rec, err := dbGetContext(db, id)
	if err != nil {
		if errors.Is(err, errContextNotFound) {
			return map[string]any{"deleted": false}, nil
		}
		return nil, err
	}
	if !contextVisible(ctx, rec) {
		return nil, errContextNotFound
	}
	purge := boolArgDefault(args, "purge_profile", false)
	if purge {
		if rec.Backend != "local" {
			return nil, fmt.Errorf("purge_profile applies only to local contexts; %q profiles are held by the provider (use delete_provider for Browserbase)", rec.Backend)
		}
		if sid := a.activeSessionForContext(rec.ID); sid != "" {
			return nil, fmt.Errorf("context %s is in use by active session %s; close it before purging the profile", rec.ID, sid)
		}
	}
	providerDeleted := false
	if boolArgDefault(args, "delete_provider", false) && rec.ProviderContextID != "" {
		if err := deleteProviderContext(ctx, rec.Backend, rec.ProviderContextID); err != nil {
			return nil, err
		}
		providerDeleted = true
	}
	profilePurged := false
	if purge {
		// Purge before deleting the row so a failure leaves the context
		// listed and the purge can be retried.
		removed, err := localbrowser.PurgeContextProfile(rec.ProviderContextID)
		if err != nil {
			return nil, fmt.Errorf("purge local profile: %w", err)
		}
		profilePurged = removed
	}
	if err := dbDeleteContext(db, id); err != nil {
		return nil, err
	}
	payload := contextEventPayload(rec)
	payload["provider_deleted"] = providerDeleted
	payload["profile_purged"] = profilePurged
	emitEvent(ctx, "context.deleted", payload)
	return map[string]any{"deleted": true, "provider_deleted": providerDeleted, "profile_purged": profilePurged}, nil
}

// activeSessionForContext returns the id of a live session bound to the
// app context, or "".
func (a *App) activeSessionForContext(appContextID string) string {
	a.reg.mu.Lock()
	defer a.reg.mu.Unlock()
	for id, s := range a.reg.m {
		if s != nil && s.appContextID == appContextID {
			return id
		}
	}
	return ""
}

func (a *App) toolSettingsGet(ctx *sdk.AppCtx, _ map[string]any) (any, error) {
	settings, err := currentSettings(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"settings": settings}, nil
}

func (a *App) toolSettingsUpdate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	db := appDB(ctx)
	if db == nil {
		return nil, fmt.Errorf("computer settings unavailable")
	}
	patch := make(map[string]any, len(args))
	for key, value := range args {
		patch[key] = value
	}
	current, err := dbGetSettings(db)
	if err != nil {
		return nil, err
	}
	mode := current.DefaultProxyMode
	if raw, ok := patch["default_proxy_mode"].(string); ok {
		mode = normalizeProxyMode(raw)
	}
	profileRef := current.DefaultProxyProfile
	if raw, ok := patch["default_proxy_profile_id"].(string); ok {
		profileRef = strings.TrimSpace(raw)
	}
	if mode == "profile" {
		profile, err := getProxyProfileByReference(db, profileRef)
		if err != nil {
			return nil, err
		}
		if !profile.Enabled {
			return nil, fmt.Errorf("proxy profile %q is disabled", profile.Name)
		}
		if _, err := boundProxyConnection(ctx, profile); err != nil {
			return nil, err
		}
		patch["default_proxy_profile_id"] = profile.ID
	}
	settings, err := dbUpdateSettings(db, patch)
	if err != nil {
		return nil, err
	}
	emitEvent(ctx, "settings.updated", settingsEventPayload(settings))
	return map[string]any{"settings": settings}, nil
}

func (a *App) createContextRecord(ctx *sdk.AppCtx, args map[string]any) (*ComputerContext, error) {
	db := appDB(ctx)
	if db == nil {
		return nil, fmt.Errorf("context catalog unavailable")
	}
	name := strings.TrimSpace(stringArg(args, "name"))
	if name == "" {
		return nil, fmt.Errorf("name required")
	}
	backend := stringArg(args, "backend")
	if backend == "" {
		settings, err := currentSettings(ctx)
		if err != nil {
			return nil, err
		}
		backend = settings.DefaultBackend
	}
	backend = normalizeBackend(backend)
	if !isContextBackend(backend) {
		return nil, fmt.Errorf("backend %q does not support managed contexts", backend)
	}
	target, err := parseSessionTarget(backend, args)
	if err != nil {
		return nil, err
	}
	// Every new row belongs to the caller's project; "" only for calls made
	// without one, which can then see only other no-project rows.
	projectID := callerProject(ctx)
	if backend == "mobile" {
		if projectID == "" {
			return nil, errors.New("mobile contexts require a project-scoped caller")
		}
		if target.DeviceID == "" {
			return nil, errors.New("mobile context requires an exact device_id")
		}
		if stringArg(args, "provider_context_id") != "" || !boolArgDefault(args, "persist_default", true) {
			return nil, errors.New("mobile contexts reuse device data and do not support browser profiles or persist_default=false")
		}
	}
	providerID := stringArg(args, "provider_context_id")
	persistDefault := boolArgDefault(args, "persist_default", true)
	autoCreateProvider := boolArgDefault(args, "auto_create_provider", true)

	if providerID == "" && autoCreateProvider && backend != "mobile" {
		id, err := createProviderContext(ctx, backend)
		if err != nil {
			return nil, err
		}
		providerID = id
	}
	if providerID == "" && (backend == "local" || backend == "browser-engine") {
		providerID = newContextID()
	}

	metadataJSON, err := marshalMetadata(args["metadata"])
	if err != nil {
		return nil, err
	}
	autoCreated := boolArgDefault(args, "auto_created", false)
	rec, err := dbCreateContext(db, contextCreateInput{
		Target: target, ProjectID: projectID,
		Name:              name,
		Backend:           backend,
		ProviderContextID: providerID,
		PersistDefault:    persistDefault,
		AutoCreated:       autoCreated,
		MetadataJSON:      metadataJSON,
	})
	if err != nil {
		return nil, err
	}
	emitEvent(ctx, "context.created", contextEventPayload(rec))
	return rec, nil
}

func (a *App) toolBrowserSession(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return a.toolBrowserSessionContext(context.Background(), ctx, args)
}

func (a *App) toolBrowserSessionContext(callCtx context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	if err := a.authorizeSessionProject(ctx, stringArg(args, "session_id")); err != nil {
		return nil, err
	}
	if err := validateBrowserSessionArguments(args); err != nil {
		return nil, err
	}
	args, diagnostics := normalizeBrowserSessionArgsWithDiagnostics(args)
	decorate := func(value any, err error) (any, error) {
		if out, ok := mobileStartupResponse(err); ok {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if result, ok := value.(map[string]any); ok {
			if len(diagnostics.IgnoredArguments) > 0 {
				result["ignored_arguments"] = diagnostics.IgnoredArguments
			}
			if len(diagnostics.Warnings) > 0 {
				result["argument_warnings"] = diagnostics.Warnings
			}
		}
		return value, nil
	}
	action := stringArg(args, "action")
	if action == "" {
		return nil, fmt.Errorf("action required")
	}
	switch action {
	case "open":
		return decorate(a.openBrowserSessionContext(callCtx, ctx, args, false))
	case "resume":
		if id := strings.TrimSpace(stringArg(args, "session_id")); id != "" {
			sess, ok := a.reg.get(id)
			if !ok {
				return nil, fmt.Errorf("session_not_active: app session %s is no longer active; open a new browser session with context_id or context_name instead of resuming session_id", id)
			}
			if err := a.lockActiveSession(id, sess); err != nil {
				return nil, err
			}
			defer sess.actionMu.Unlock()
			return decorate(a.sessionOutput(id, sess), nil)
		}
		return decorate(a.openBrowserSessionContext(callCtx, ctx, args, true))
	case "list":
		return decorate(map[string]any{"sessions": a.scopedSessions(ctx, a.listSessions())}, nil)
	case "status":
		id := stringArg(args, "session_id")
		if id == "" {
			return nil, fmt.Errorf("session_id required")
		}
		sess, ok := a.reg.get(id)
		if !ok {
			if ctx == nil || ctx.AppDB() == nil {
				return nil, fmt.Errorf("session %s not found", id)
			}
			row, err := dbGetSessionMetadata(ctx.AppDB(), id)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return nil, fmt.Errorf("session %s not found", id)
				}
				return nil, err
			}
			return decorate(a.historicalSessionOutput(row), nil)
		}
		if err := a.lockActiveSession(id, sess); err != nil {
			return nil, err
		}
		defer sess.actionMu.Unlock()
		out := a.sessionOutput(id, sess)
		if reporter, ok := sess.comp.(backends.PageDiagnosticsReporter); ok && sess.diagnostics {
			// status is a summary peek: it never clears. browser_diagnostics is
			// the full read.
			snap := reporter.PageDiagnostics(0, false)
			out["page_diagnostics"] = map[string]any{
				"exceptions": len(snap.Exceptions), "console_errors": snap.ConsoleErrors,
				"requests": len(snap.Requests), "truncated": snap.Truncated, "cursor": snap.Cursor,
			}
		}
		return decorate(out, nil)
	case "tabs":
		return decorate(a.toolBrowserTabs(ctx, args))
	case "switch_tab":
		return decorate(a.toolBrowserSwitchTab(ctx, args))
	case "close_tab":
		return decorate(a.toolBrowserCloseTab(ctx, args))
	case "close":
		return decorate(a.toolBrowserClose(ctx, args))
	default:
		return nil, fmt.Errorf("unknown browser_session action %q", action)
	}
}

func (a *App) toolBrowserSessionCaller(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	out, err := a.toolBrowserSessionContext(callCtx, app, args)
	if err != nil || stringArg(args, "action") != "open" {
		return out, err
	}
	result, ok := out.(map[string]any)
	if !ok {
		return out, nil
	}
	id, _ := result["session_id"].(string)
	if id == "" {
		return out, nil
	}
	owner, valid := sessionOwnerFromCaller(callCtx, app)
	if !valid {
		return out, nil
	}
	if sess, found := a.reg.get(id); found {
		if a.lockActiveSession(id, sess) == nil {
			sess.owner = owner
			sess.actionMu.Unlock()
		}
	}
	return out, nil
}

func sessionOwnerFromCaller(callCtx context.Context, app *sdk.AppCtx) (sessionOwner, bool) {
	caller := sdk.CallerFrom(callCtx)
	if caller == nil {
		return sessionOwner{}, false
	}
	projectID := caller.ProjectID
	if projectID == "" && app != nil {
		projectID = app.CurrentProject()
	}
	owner := sessionOwner{
		ProjectID: projectID, AgentID: caller.AgentID, ThreadID: caller.ThreadID,
		SubjectType: caller.SubjectType, SubjectID: caller.SubjectID,
	}
	valid := owner.AgentID != 0 || owner.ThreadID != "" || owner.SubjectID != ""
	return owner, valid
}

func (owner sessionOwner) matches(other sessionOwner) bool {
	return owner.ProjectID == other.ProjectID && owner.AgentID == other.AgentID && owner.ThreadID == other.ThreadID &&
		owner.SubjectType == other.SubjectType && owner.SubjectID == other.SubjectID
}

func (a *App) toolBrowserDownload(callCtx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	action := strings.TrimSpace(stringArg(args, "action"))
	sessionID := strings.TrimSpace(stringArg(args, "session_id"))
	if action == "" || sessionID == "" {
		return nil, fmt.Errorf("invalid_download_request: action and session_id are required")
	}
	if action != "list" && action != "wait" && action != "get" {
		return nil, fmt.Errorf("invalid_download_request: unsupported action %q", action)
	}
	if err := a.authorizeSessionProject(app, sessionID); err != nil {
		return nil, err
	}
	owner, valid := sessionOwnerFromCaller(callCtx, app)
	if !valid {
		return nil, fmt.Errorf("downloads_caller_context_required")
	}
	sess, ok := a.reg.get(sessionID)
	if !ok {
		if app != nil && app.AppDB() != nil {
			if row, err := dbGetSessionMetadata(app.AppDB(), sessionID); err == nil && row.Status != "active" {
				return nil, fmt.Errorf("session_closed: downloads must be retrieved before closing the browser session")
			}
		}
		return nil, fmt.Errorf("session_not_active")
	}
	if err := a.lockActiveSession(sessionID, sess); err != nil {
		return nil, err
	}
	defer sess.actionMu.Unlock()
	if !sess.owner.matches(owner) {
		return nil, fmt.Errorf("download_not_found_or_not_owned")
	}
	manager, supported := sess.comp.(backends.DownloadManager)
	if !supported {
		return nil, fmt.Errorf("downloads_not_supported: backend=%s", sess.backend)
	}
	requestCtx := callCtx
	if requestCtx == nil {
		requestCtx = context.Background()
	}
	switch action {
	case "list":
		listed, err := manager.ListDownloads(requestCtx)
		if err != nil {
			return nil, normalizeDownloadError(err)
		}
		return map[string]any{"session_id": sessionID, "downloads": listed}, nil
	case "wait":
		downloadID := strings.TrimSpace(stringArg(args, "download_id"))
		if downloadID == "" {
			return nil, fmt.Errorf("invalid_download_request: download_id is required for wait")
		}
		timeoutMS := defaultDownloadWaitMS
		if rawArgPresent(args, "timeout_ms") {
			timeoutMS = intArg(args, "timeout_ms")
		}
		if timeoutMS < 0 || timeoutMS > maximumDownloadWaitMS {
			return nil, fmt.Errorf("invalid_download_request: timeout_ms must be between 0 and %d", maximumDownloadWaitMS)
		}
		waitCtx, cancel := context.WithTimeout(requestCtx, time.Duration(timeoutMS)*time.Millisecond)
		defer cancel()
		download, err := manager.WaitForDownload(waitCtx, downloadID)
		if errors.Is(err, context.DeadlineExceeded) {
			return map[string]any{"session_id": sessionID, "download": download, "terminal": false, "timed_out": true}, nil
		}
		if err != nil {
			return nil, normalizeDownloadError(err)
		}
		return map[string]any{"session_id": sessionID, "download": download, "terminal": true, "timed_out": false}, nil
	case "get":
		downloadID := strings.TrimSpace(stringArg(args, "download_id"))
		if downloadID == "" {
			return nil, fmt.Errorf("invalid_download_request: download_id is required for get")
		}
		reader, meta, err := manager.OpenDownload(requestCtx, downloadID)
		if err != nil {
			return nil, normalizeDownloadError(err)
		}
		defer reader.Close()
		payload, err := io.ReadAll(io.LimitReader(reader, maxDownloadExportBytes+1))
		if err != nil {
			return nil, fmt.Errorf("download_bytes_unavailable")
		}
		if int64(len(payload)) > maxDownloadExportBytes {
			return nil, fmt.Errorf("download_size_limit_exceeded")
		}
		if meta.Size > 0 && meta.Size != int64(len(payload)) {
			return nil, fmt.Errorf("download_integrity_mismatch: expected_size=%d actual_size=%d", meta.Size, len(payload))
		}
		sum := sha256.Sum256(payload)
		if meta.SHA256 != "" && !strings.EqualFold(meta.SHA256, hex.EncodeToString(sum[:])) {
			return nil, fmt.Errorf("download_integrity_mismatch: sha256")
		}
		mimeType := strings.TrimSpace(strings.Split(meta.MIMEType, ";")[0])
		if mimeType == "" || mimeType == "application/octet-stream" {
			mimeType = http.DetectContentType(payload)
		}
		return binaryEnvelope(payload, mimeType), nil
	}
	return nil, fmt.Errorf("invalid_download_request")
}

func normalizeDownloadError(err error) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	for _, code := range []string{"session_closed", "download_not_found_or_not_owned", "download_not_ready", "download_size_limit_exceeded", "download_session_limit_exceeded", "download_bytes_unavailable", "download_identity_ambiguous"} {
		if strings.Contains(message, code) {
			return fmt.Errorf("%s", message)
		}
	}
	return fmt.Errorf("download_provider_error")
}

func (a *App) sessionTabController(args map[string]any) (string, *session, backends.TabController, error) {
	id := stringArg(args, "session_id")
	if id == "" {
		return "", nil, nil, fmt.Errorf("session_id required")
	}
	sess, ok := a.reg.get(id)
	if !ok {
		return "", nil, nil, fmt.Errorf("session %s not found", id)
	}
	tc, ok := sess.comp.(backends.TabController)
	if !ok {
		return "", nil, nil, fmt.Errorf("backend %q does not support tabs", sess.backend)
	}
	if err := a.lockActiveSession(id, sess); err != nil {
		return "", nil, nil, err
	}
	return id, sess, tc, nil
}

func (a *App) toolBrowserTabs(_ *sdk.AppCtx, args map[string]any) (any, error) {
	id, sess, tc, err := a.sessionTabController(args)
	if err != nil {
		return nil, err
	}
	defer sess.actionMu.Unlock()
	tabs, err := tc.ListTabs()
	if err != nil {
		return nil, fmt.Errorf("tabs: %w", err)
	}
	return map[string]any{
		"session_id":    id,
		"active_tab_id": tc.ActiveTabID(),
		"tabs":          tabs,
		"tab_count":     len(tabs),
	}, nil
}

func (a *App) toolBrowserSwitchTab(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id, sess, tc, err := a.sessionTabController(args)
	if err != nil {
		return nil, err
	}
	defer sess.actionMu.Unlock()
	tabID := stringArg(args, "tab_id")
	if tabID == "" {
		return nil, fmt.Errorf("tab_id required")
	}
	if err := tc.SwitchTab(tabID); err != nil {
		return nil, fmt.Errorf("switch_tab: %w", err)
	}
	markSemanticSnapshotDirty(sess, "switch_tab")
	a.recordSessionNavigation(ctx, id, sess)
	payload := a.sessionEventPayload(id, sess)
	payload["action"] = "switch_tab"
	payload["tab_id"] = tabID
	emitEvent(ctx, "session.action", payload)
	return a.sessionOutput(id, sess), nil
}

func (a *App) toolBrowserCloseTab(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id, sess, tc, err := a.sessionTabController(args)
	if err != nil {
		return nil, err
	}
	defer sess.actionMu.Unlock()
	tabID := stringArg(args, "tab_id")
	if tabID == "" {
		return nil, fmt.Errorf("tab_id required")
	}
	if err := tc.CloseTab(tabID); err != nil {
		return nil, fmt.Errorf("close_tab: %w", err)
	}
	markSemanticSnapshotDirty(sess, "switch_tab")
	a.recordSessionNavigation(ctx, id, sess)
	payload := a.sessionEventPayload(id, sess)
	payload["action"] = "close_tab"
	payload["tab_id"] = tabID
	emitEvent(ctx, "session.action", payload)
	return a.sessionOutput(id, sess), nil
}

func (a *App) toolBrowserOpen(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	openArgs := make(map[string]any, len(args)+1)
	for key, value := range args {
		openArgs[key] = value
	}
	openArgs["action"] = "open"
	return a.toolBrowserSession(ctx, openArgs)
}

type resolvedContext struct {
	Target               *api.SessionTarget
	ProjectID            string
	AppContextID         string
	ContextName          string
	Backend              string
	ProviderContextID    string
	Persist              bool
	CreateProviderOnOpen bool
}

func (a *App) resolveSessionContext(ctx *sdk.AppCtx, backend string, args map[string]any, resume bool) (resolvedContext, error) {
	persist := boolArgDefault(args, "persist", true)
	out := resolvedContext{Persist: persist}
	if resume {
		return out, nil
	}

	rawProviderID := firstNonEmpty(stringArg(args, "provider_context_id"), stringArg(args, "provider_context"))
	contextIDArg := stringArg(args, "context_id")
	contextName := strings.TrimSpace(stringArg(args, "context_name"))
	explicitBackend := strings.TrimSpace(stringArg(args, "backend")) != ""
	autoCreate := boolArgDefault(args, "auto_create_context", false)

	db := appDB(ctx)
	if db == nil {
		if contextName != "" || contextIDArg != "" {
			return out, errors.New("context_store_unavailable: cannot resolve saved context")
		}
		out.ProviderContextID = rawProviderID
		return out, nil
	}

	var rec *ComputerContext
	var err error
	if contextIDArg != "" {
		rec, err = dbGetContext(db, contextIDArg)
		if err != nil && !errors.Is(err, errContextNotFound) {
			return out, fmt.Errorf("get context %q: %w", contextIDArg, err)
		}
		if err != nil {
			rec = nil
		}
	}
	if rec == nil && contextName != "" {
		rec, err = dbGetContextByName(db, callerProject(ctx), backend, contextName)
		if err != nil && !errors.Is(err, errContextNotFound) {
			return out, fmt.Errorf("get context %q/%q: %w", backend, contextName, err)
		}
		if err != nil {
			rec = nil
		}
		if rec == nil && !explicitBackend {
			matches, matchErr := dbGetContextsByName(db, callerProject(ctx), contextName)
			if matchErr != nil {
				return out, fmt.Errorf("get context %q: %w", contextName, matchErr)
			}
			matches = visibleContexts(ctx, matches)
			switch len(matches) {
			case 1:
				rec = matches[0]
			case 0:
			default:
				return out, fmt.Errorf("context_name %q is ambiguous across backends; pass context_id or backend", contextName)
			}
		}
	}
	if rec == nil && rawProviderID != "" {
		rec, err = dbGetContextByProviderID(db, backend, rawProviderID)
		if err != nil && !errors.Is(err, errContextNotFound) {
			return out, fmt.Errorf("get provider context %q/%q: %w", backend, rawProviderID, err)
		}
		if err != nil {
			rec = nil
		}
	}
	if rec == nil && autoCreate {
		name := firstNonEmpty(contextName, contextIDArg, generatedContextName(backend, stringArg(args, "url")))
		createArgs := map[string]any{
			"name":                 name,
			"backend":              backend,
			"provider_context_id":  rawProviderID,
			"persist_default":      persist,
			"auto_create_provider": true,
			"auto_created":         true,
			"target":               args["target"], "device_id": args["device_id"],
		}
		for k, v := range createArgs {
			if v == nil {
				delete(createArgs, k)
			}
		}
		rec, err = a.createContextRecord(ctx, createArgs)
		if err != nil {
			return out, err
		}
	}
	if rec != nil {
		if !contextVisible(ctx, rec) {
			return out, errContextNotFound
		}
		out.Target = rec.Target
		out.ProjectID = rec.ProjectID
		if explicitBackend && rec.Backend != backend {
			return out, fmt.Errorf("context_backend_mismatch: context uses %s, requested %s", rec.Backend, backend)
		}
		out.AppContextID = rec.ID
		out.ContextName = rec.Name
		out.Backend = rec.Backend
		out.ProviderContextID = rec.ProviderContextID
		out.Persist = boolArgDefault(args, "persist", rec.PersistDefault)
		if out.ProviderContextID == "" && rec.Backend == "steel" {
			out.CreateProviderOnOpen = true
		}
		return out, nil
	}

	if contextName != "" || contextIDArg != "" {
		return out, fmt.Errorf("context_not_found: %s", firstNonEmpty(contextName, contextIDArg))
	}
	out.ProviderContextID = rawProviderID
	return out, nil
}

func generatedContextName(backend, rawURL string) string {
	host := "session"
	if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	}
	host = strings.Trim(host, ".")
	host = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		case r >= '0' && r <= '9':
			return r
		case r == '-' || r == '_':
			return r
		default:
			return '-'
		}
	}, host)
	host = strings.Trim(host, "-_")
	if host == "" {
		host = "session"
	}
	suffix := strings.TrimPrefix(newContextID(), "ctx_")
	if len(suffix) > 8 {
		suffix = suffix[:8]
	}
	return fmt.Sprintf("auto-%s-%s-%s", normalizeBackend(backend), host, suffix)
}

func (a *App) openBrowserSession(ctx *sdk.AppCtx, args map[string]any, resume bool) (any, error) {
	return a.openBrowserSessionContext(context.Background(), ctx, args, resume)
}

func (a *App) openBrowserSessionContext(callCtx context.Context, ctx *sdk.AppCtx, args map[string]any, resume bool) (any, error) {
	// Defense in depth for callers that reach this adapter without going
	// through toolBrowserSession. In particular, preserve a saved context's
	// provider-owned environment when a serializer injected default values.
	args = normalizeBrowserSessionArgs(args)
	backend, err := a.resolveBackend(ctx, args)
	if err != nil {
		return nil, err
	}
	presentationOptions, err := presentation.ForMode(strings.TrimSpace(stringArg(args, "presentation_mode")))
	if err != nil {
		return nil, err
	}
	environmentOptions, err := browserenvironment.Parse(args["environment"], stringArg(args, "user_agent"))
	if err != nil {
		return nil, err
	}
	if !environmentOptions.IsEmpty() && !boolArgDefault(args, "environment_override", false) {
		return nil, fmt.Errorf("environment_override_required: pass environment_override=true to apply an explicit QA/device-emulation environment")
	}

	width, height := 0, 0
	if vp, ok := args["viewport"].(map[string]any); ok {
		width = intArg(vp, "width")
		height = intArg(vp, "height")
	}

	rc, err := a.resolveSessionContext(ctx, backend, args, resume)
	if err != nil {
		return nil, err
	}
	if rc.Backend != "" {
		backend, err = a.resolveBackend(ctx, map[string]any{"backend": rc.Backend})
		if err != nil {
			return nil, err
		}
	}
	if rc.Backend != "" && rc.Backend != backend {
		return nil, errors.New("context_backend_mismatch: saved context conflicts with the locked backend")
	}
	target, err := resolveSessionTarget(ctx, backend, args, rc)
	if err != nil {
		return nil, err
	}
	effectiveTimeout := effectiveSessionTimeout(backend, intArg(args, "timeout"))
	if backend == "mobile" {
		effectiveTimeout = intArg(args, "timeout")
		if effectiveTimeout == 0 {
			effectiveTimeout = 900
		}
		if effectiveTimeout < 30 || effectiveTimeout > 3600 {
			return nil, errors.New("mobile timeout must be between 30 and 3600 seconds")
		}
	}
	proxyPolicy, err := a.resolveSessionProxy(ctx, args, backend, rc.AppContextID)
	if err != nil {
		return nil, err
	}

	requestedBackendSessionID := firstNonEmpty(
		stringArg(args, "backend_session_id"),
		stringArg(args, "provider_session_id"),
	)
	if resume && requestedBackendSessionID == "" {
		return nil, fmt.Errorf("backend_session_id required for provider attach; to continue saved browser state, call browser_session(action=\"open\", context_id=...) or context_name=...")
	}
	if requestedBackendSessionID != "" && !environmentOptions.IsEmpty() {
		return nil, fmt.Errorf("environment settings are only supported when creating a new browser session")
	}
	if backend == "service" && !environmentOptions.IsEmpty() {
		return nil, fmt.Errorf("backend %q does not support session environment settings", backend)
	}

	cfg := backendConfig(ctx, args, backend, width, height, environmentOptions)
	cfg.Target = *target
	if backend == "mobile" {
		cfg.MobileCall = mobileCaller(ctx)
		cfg.MobileQueue = newDeviceQueue(ctx)
	}
	if usingProductionBackendFactory() {
		if err := validateBackendConfigured(cfg); err != nil {
			return nil, err
		}
	}
	if backend == "local" {
		startupCtx, cancel := context.WithTimeout(callCtx, 90*time.Second)
		defer cancel()
		cfg.LocalStartupContext = startupCtx
	}
	comp, err := newBackend(cfg)
	if err != nil {
		return nil, fmt.Errorf("backend %q open failed: %w", backend, err)
	}
	if comp == nil {
		return nil, fmt.Errorf("backend %q unknown", backend)
	}
	// A Mobile open may wait for a busy phone on top of the normal budget.
	waitSeconds := 0
	if backend == "mobile" {
		waitSeconds = intArg(args, "wait_seconds")
		if waitSeconds < 0 || waitSeconds > mobile.MaxOpenWaitSeconds {
			_ = comp.Close()
			return nil, fmt.Errorf("wait_seconds must be between 0 and %d", mobile.MaxOpenWaitSeconds)
		}
	}
	openCtx, cancelOpen := context.WithTimeout(callCtx, 2*time.Minute+time.Duration(waitSeconds)*time.Second)
	defer cancelOpen()
	if bound, ok := comp.(interface{ BindRequest(context.Context) func() }); ok {
		defer bound.BindRequest(openCtx)()
	}

	openOpts := backends.OpenOptions{
		URL:           stringArg(args, "url"),
		ContextID:     rc.ProviderContextID,
		CreateContext: rc.CreateProviderOnOpen,
		Persist:       rc.Persist,
		SessionID:     requestedBackendSessionID,
		Timeout:       effectiveTimeout,
		Proxy:         proxyPolicy.Managed,
		ProxyCountry:  proxyPolicy.ManagedCountry,
		ExternalProxy: proxyPolicy.External,
		Environment:   environmentOptions,
		WaitSeconds:   waitSeconds,
	}
	if backend == "mobile" {
		openOpts.ContextID = ""
	}
	diagnosticsRequested := boolArgDefault(args, "diagnostics", false)
	if diagnosticsRequested {
		// Enable before opening so the initial page load is recorded: backends
		// attach the recorder to each tab as they create it.
		reporter, ok := comp.(backends.PageDiagnosticsReporter)
		if !ok {
			_ = comp.Close()
			return nil, fmt.Errorf("backend_not_supported: backend %q does not record page diagnostics; omit diagnostics or use local, browserbase, steel, or browser-engine", backend)
		}
		reporter.EnablePageDiagnostics()
	}
	if opener, ok := comp.(backends.SessionOpener); ok {
		if err := opener.OpenSession(openOpts); err != nil {
			_ = comp.Close()
			if proxyPolicy.External != nil {
				// Cloud APIs may echo a rejected proxy URL in their error body.
				// Keep credentials out of agent-visible tool errors.
				return nil, fmt.Errorf("OpenSession: backend %q could not open with proxy profile %q", backend, proxyPolicy.State.ProfileName)
			}
			if resume && requestedBackendSessionID != "" {
				return nil, providerAttachError(backend, requestedBackendSessionID, err)
			}
			return nil, fmt.Errorf("OpenSession: %w", err)
		}
	} else {
		if openOpts.ContextID != "" || openOpts.SessionID != "" || openOpts.Proxy != nil || !openOpts.Environment.IsEmpty() {
			_ = comp.Close()
			return nil, fmt.Errorf("backend %q does not support context_id/session_id/proxy", backend)
		}
		if openOpts.URL != "" {
			if _, err := comp.Execute(backends.Action{Type: "navigate", URL: openOpts.URL}); err != nil {
				_ = comp.Close()
				return nil, fmt.Errorf("navigate: %w", err)
			}
		}
	}

	id := newSessionID()
	now := time.Now()
	sess := &session{
		comp:             comp,
		backend:          backend,
		presentation:     presentationOptions,
		backendSessionID: backendSessionID(comp),
		appContextID:     rc.AppContextID,
		contextName:      rc.ContextName,
		initialURL:       openOpts.URL,
		persist:          rc.Persist,
		extractionOnly:   boolArgDefault(args, "extraction_only", false),
		diagnostics:      diagnosticsRequested,
		timeout:          effectiveTimeout,
		proxy:            proxyPolicy.State,
		environment:      environmentOptions,
		openedAt:         now,
		lastUsed:         now,
	}
	if reporter, ok := comp.(backends.ProviderSessionStateReporter); ok {
		stateCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		state, stateErr := reporter.ProviderSessionState(stateCtx)
		cancel()
		if stateErr == nil {
			sess.providerState = state
		} else if ctx != nil {
			ctx.Logger().Warn("provider session lifecycle unavailable", "session_id", id, "backend", backend, "err", stateErr.Error())
		}
	}
	if reporter, ok := comp.(backends.EnvironmentReporter); ok {
		if effective, probeErr := reporter.EffectiveEnvironment(); probeErr == nil {
			sess.effectiveEnvironment = &effective
		} else if ctx != nil {
			ctx.Logger().Warn("effective browser environment unavailable", "session_id", id, "backend", backend, "err", probeErr.Error())
		}
	}
	if recordingSupported(backend) && sess.backendSessionID == "" && usingProductionBackendFactory() {
		_ = comp.Close()
		return nil, fmt.Errorf("backend %q did not return a provider session id", backend)
	}
	if ctx == nil || ctx.AppDB() == nil {
		_ = comp.Close()
		return nil, errors.New("computer session history is unavailable")
	}
	sess.projectID = ctx.CurrentProject()
	if err := storeProviderLease(ctx, id, comp, cfg); err != nil {
		_ = comp.Close()
		return nil, err
	}
	if err := dbPutSession(ctx.AppDB(), sessionRecord(id, sess, "active", "", nil)); err != nil {
		_ = comp.Close()
		return nil, err
	}
	if err := dbAppendNavigation(ctx.AppDB(), id, currentURL(comp), activeTabTitle(comp), now); err != nil {
		_, _ = a.finalizeSession(ctx, id, sess, "failed", "navigation_history_failed", "session.closed")
		return nil, err
	}

	if rc.AppContextID != "" {
		providerID := contextID(comp)
		if providerID != "" && providerID != rc.ProviderContextID && ctx != nil && ctx.AppDB() != nil {
			updated, err := dbUpdateContext(ctx.AppDB(), rc.AppContextID, map[string]any{"provider_context_id": providerID})
			if err != nil {
				_, _ = a.finalizeSession(ctx, id, sess, "failed", "context_update_failed", "session.closed")
				return nil, fmt.Errorf("update context provider id: %w", err)
			}
			rc.ProviderContextID = updated.ProviderContextID
		}
		if ctx != nil {
			dbTouchContext(ctx.AppDB(), rc.AppContextID)
		}
	}
	sess.actionMu.Lock()
	defer sess.actionMu.Unlock()
	a.reg.put(id, sess)

	if ctx != nil {
		ctx.Logger().Info("browser_open", "session_id", id, "backend", backend)
	}
	payload := a.sessionEventPayload(id, sess)
	payload["resume"] = resume
	emitEvent(ctx, "session.opened", payload)
	out := a.sessionOutput(id, sess)
	out["view_handoff"] = map[string]any{
		"component_field": "view", "present_once": true, "phase": "progress",
		"next_step": "If the user asks to see the browser while you work, send the returned view now in one progress message before further browsing, even for a quick task. Reuse that mounted view; do not attach it again in final. Close normally, then reference its saved final frame.",
	}
	return out, nil
}

func (a *App) resolveBackend(ctx *sdk.AppCtx, args map[string]any) (string, error) {
	settings, err := currentSettings(ctx)
	if err != nil {
		return "", err
	}
	requested := strings.TrimSpace(stringArg(args, "backend"))
	if requested == "" {
		return settings.DefaultBackend, nil
	}
	requested = normalizeBackend(requested)
	if !isSessionBackend(requested) {
		return "", fmt.Errorf("backend %q is not supported", requested)
	}
	if settings.LockBackend && requested != settings.DefaultBackend {
		if ctx != nil {
			ctx.Logger().Warn("computer provider override ignored",
				"requested_backend", requested,
				"default_backend", settings.DefaultBackend)
		}
		return settings.DefaultBackend, nil
	}
	return requested, nil
}

// sessionInfo is the shape each row in browser_list / /api/sessions
// reports. Kept tight: session_id + provenance + the URLs the
// operator needs to identify or open the session.
type sessionInfo struct {
	ProjectID            string                         `json:"project_id,omitempty"`
	Target               *api.SessionTarget             `json:"target,omitempty"`
	Capabilities         api.Capabilities               `json:"capabilities"`
	SessionID            string                         `json:"session_id"`
	BackendSessionID     string                         `json:"backend_session_id,omitempty"`
	Backend              string                         `json:"backend"`
	PresentationMode     string                         `json:"presentation_mode,omitempty"`
	Status               string                         `json:"status"`
	RecordingSupported   bool                           `json:"recording_supported"`
	RecordingStatus      string                         `json:"recording_status"`
	ContextID            string                         `json:"context_id,omitempty"`
	AppContextID         string                         `json:"app_context_id,omitempty"`
	ContextName          string                         `json:"context_name,omitempty"`
	Persist              bool                           `json:"persist"`
	TimeoutSeconds       int                            `json:"timeout_seconds,omitempty"`
	SessionAgeSeconds    int                            `json:"session_age_seconds,omitempty"`
	ProviderExpiresAt    string                         `json:"provider_expires_at,omitempty"`
	ProviderStatus       string                         `json:"provider_status,omitempty"`
	CurrentURL           string                         `json:"current_url"`
	DebugURL             string                         `json:"debug_url,omitempty"`
	StreamURL            string                         `json:"stream_url,omitempty"`
	ActiveTabID          string                         `json:"active_tab_id,omitempty"`
	Tabs                 []backends.TabInfo             `json:"tabs,omitempty"`
	TabCount             int                            `json:"tab_count,omitempty"`
	Width                int                            `json:"width"`
	Height               int                            `json:"height"`
	OpenedAt             string                         `json:"opened_at"`
	LastUsedAt           string                         `json:"last_used_at"`
	ClosedAt             string                         `json:"closed_at,omitempty"`
	CloseReason          string                         `json:"close_reason,omitempty"`
	Proxy                SessionProxyState              `json:"proxy"`
	Environment          *backends.EnvironmentOptions   `json:"environment,omitempty"`
	EffectiveEnvironment *backends.EffectiveEnvironment `json:"effective_environment,omitempty"`
	Usage                *sessionUsageInfo              `json:"usage,omitempty"`
}

type sessionUsageInfo struct {
	Status     string `json:"status"`
	ProxyBytes *int64 `json:"proxy_bytes,omitempty"`
	MeasuredAt string `json:"measured_at,omitempty"`
}

func (a *App) toolBrowserList(ctx *sdk.AppCtx, _ map[string]any) (any, error) {
	return map[string]any{"sessions": a.scopedSessions(ctx, a.listSessions())}, nil
}

// listSessions snapshots the registry under the lock and projects
// each row into the public shape. Network/IO methods (DebugURL on
// browserbase reads cached state, local Chrome's reads chromedp
// state) are called outside the lock to avoid blocking other tools
// on a slow getter.
func (a *App) listSessions() []sessionInfo {
	a.reg.mu.Lock()
	rows := make(map[string]*session, len(a.reg.m))
	for id, s := range a.reg.m {
		rows[id] = s
	}
	a.reg.mu.Unlock()
	out := make([]sessionInfo, 0, len(rows))
	for id, s := range rows {
		if a.lockActiveSession(id, s) != nil {
			continue
		}
		out = append(out, a.sessionInfo(id, s))
		s.actionMu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OpenedAt > out[j].OpenedAt })
	return out
}

func (a *App) listUISessions(ctx *sdk.AppCtx, limit int) ([]sessionInfo, error) {
	return a.listUISessionsPage(ctx, limit, 0)
}

func (a *App) listUISessionsPage(ctx *sdk.AppCtx, limit, offset int) ([]sessionInfo, error) {
	active := a.scopedSessions(ctx, a.listSessions())
	if ctx == nil || ctx.AppDB() == nil {
		return active, nil
	}
	history, err := dbListProjectSessionsPage(ctx.AppDB(), callerProject(ctx), limit, offset)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(active))
	for _, row := range active {
		seen[row.SessionID] = struct{}{}
	}
	out := make([]sessionInfo, 0, len(active)+len(history))
	out = append(out, active...)
	for _, row := range history {
		if !projectVisible(ctx, row.ProjectID) {
			continue
		}
		if _, ok := seen[row.ID]; ok || row.Status == "active" {
			continue
		}
		out = append(out, historicalSessionInfo(row))
	}
	return out, nil
}

func historicalSessionInfo(row *ComputerSession) sessionInfo {
	currentURL := row.CurrentURL
	if currentURL == "" {
		currentURL = row.InitialURL
	}
	closedAt := ""
	if row.ClosedAt != nil {
		closedAt = *row.ClosedAt
	}
	return sessionInfo{
		Target: row.Target, Capabilities: row.Capabilities, ProjectID: row.ProjectID,
		SessionID:          row.ID,
		BackendSessionID:   row.BackendSessionID,
		Backend:            row.Backend,
		Status:             row.Status,
		RecordingSupported: recordingSupported(row.Backend),
		RecordingStatus:    row.RecordingStatus,
		AppContextID:       row.AppContextID,
		ContextName:        row.ContextName,
		CurrentURL:         currentURL,
		Width:              row.Width,
		Height:             row.Height,
		OpenedAt:           row.OpenedAt,
		LastUsedAt:         row.UpdatedAt,
		ClosedAt:           closedAt,
		CloseReason:        row.CloseReason,
		Proxy: SessionProxyState{
			Mode:        row.ProxyMode,
			Provider:    row.ProxyProvider,
			ProfileID:   row.ProxyProfileID,
			ProfileName: row.ProxyProfileName,
			Country:     row.ProxyCountry,
			StickyScope: row.ProxyStickyScope,
		},
		Environment: environmentPointer(row.Environment),
		Usage:       sessionUsageFromRow(row),
	}
}

func (a *App) sessionInfo(id string, s *session) sessionInfo {
	disp := s.comp.DisplaySize()
	providerExpiresAt := s.providerState.ExpiresAt
	if s.backend == "mobile" {
		if r, ok := s.comp.(backends.ProviderSessionStateReporter); ok {
			if state, err := r.ProviderSessionState(context.Background()); err == nil {
				providerExpiresAt = state.ExpiresAt
			}
		}
	}
	if s.timeout > 0 {
		if providerExpiresAt == "" {
			providerExpiresAt = s.openedAt.Add(time.Duration(s.timeout) * time.Second).UTC().Format(time.RFC3339)
		}
	}
	startedAt := s.openedAt
	if providerStarted, err := time.Parse(time.RFC3339Nano, s.providerState.StartedAt); err == nil {
		startedAt = providerStarted
	}
	tabs := tabsFor(s.comp)
	return sessionInfo{
		Target: targetFor(s.backend, s.comp), Capabilities: capabilitiesFor(s.backend, s.comp), ProjectID: s.projectID,
		SessionID:            id,
		BackendSessionID:     sessionBackendID(s),
		Backend:              s.backend,
		PresentationMode:     firstNonEmpty(s.presentation.Mode, "fast"),
		Status:               "active",
		RecordingSupported:   recordingSupported(s.backend),
		RecordingStatus:      activeRecordingStatus(s.backend),
		ContextID:            contextID(s.comp),
		AppContextID:         s.appContextID,
		ContextName:          s.contextName,
		Persist:              s.persist,
		TimeoutSeconds:       s.timeout,
		SessionAgeSeconds:    max(0, int(time.Since(s.openedAt).Seconds())),
		ProviderExpiresAt:    providerExpiresAt,
		ProviderStatus:       s.providerState.Status,
		CurrentURL:           currentURL(s.comp),
		DebugURL:             debugURL(s.comp),
		StreamURL:            streamURL(s.comp),
		ActiveTabID:          activeTabID(s.comp),
		Tabs:                 tabs,
		TabCount:             len(tabs),
		Width:                disp.Width,
		Height:               disp.Height,
		OpenedAt:             startedAt.UTC().Format(time.RFC3339),
		LastUsedAt:           s.usedAt().UTC().Format(time.RFC3339),
		Proxy:                s.proxy,
		Environment:          environmentPointer(s.environment),
		EffectiveEnvironment: s.effectiveEnvironment,
	}
}

func environmentPointer(value backends.EnvironmentOptions) *backends.EnvironmentOptions {
	if value.IsEmpty() {
		return nil
	}
	copy := value
	return &copy
}

func (a *App) sessionOutput(id string, s *session) map[string]any {
	return a.sessionInfoOutput(a.sessionInfo(id, s))
}

func (a *App) historicalSessionOutput(row *ComputerSession) map[string]any {
	return a.sessionInfoOutput(historicalSessionInfo(row))
}

func (a *App) sessionInfoOutput(info sessionInfo) map[string]any {
	out := map[string]any{
		"target": info.Target, "target_kind": info.Capabilities.TargetKind, "capabilities": info.Capabilities,
		"session_id":                    info.SessionID,
		"backend_session_id":            info.BackendSessionID,
		"backend":                       info.Backend,
		"presentation_mode":             info.PresentationMode,
		"presentation_cursor_supported": info.Backend != "service" && info.Backend != "mobile",
		"status":                        info.Status,
		"recording_supported":           info.RecordingSupported,
		"recording_status":              info.RecordingStatus,
		"context_id":                    info.ContextID,
		"app_context_id":                info.AppContextID,
		"context_name":                  info.ContextName,
		"persist":                       info.Persist,
		"timeout_seconds":               info.TimeoutSeconds,
		"effective_timeout_seconds":     info.TimeoutSeconds,
		"session_age_seconds":           info.SessionAgeSeconds,
		"provider_expires_at":           info.ProviderExpiresAt,
		"provider_status":               info.ProviderStatus,
		"expires_at":                    info.ProviderExpiresAt,
		"current_url":                   info.CurrentURL,
		"debug_url":                     info.DebugURL,
		"stream_url":                    info.StreamURL,
		"active_tab_id":                 info.ActiveTabID,
		"tabs":                          info.Tabs,
		"tab_count":                     info.TabCount,
		"width":                         info.Width,
		"height":                        info.Height,
		"opened_at":                     info.OpenedAt,
		"session_started_at":            info.OpenedAt,
		"last_used_at":                  info.LastUsedAt,
		"proxy":                         info.Proxy,
		"environment_applied":           info.Environment != nil,
		"environment_verified":          info.EffectiveEnvironment != nil && info.EffectiveEnvironment.Verified,
		"view":                          a.browserViewReference(info.SessionID),
	}
	if info.Status != "active" {
		out["closed"] = true
	}
	if info.ClosedAt != "" {
		out["closed_at"] = info.ClosedAt
	}
	if info.CloseReason != "" {
		out["close_reason"] = info.CloseReason
		out["provider_close_reason"] = info.CloseReason
	}
	if info.Environment != nil {
		out["environment"] = info.Environment
	}
	if info.EffectiveEnvironment != nil {
		out["effective_environment"] = info.EffectiveEnvironment
		out["effective_locale"] = info.EffectiveEnvironment.Locale
		out["effective_timezone"] = info.EffectiveEnvironment.Timezone
	}
	if info.Usage != nil {
		out["usage"] = info.Usage
	}
	return out
}

func (a *App) browserViewReference(sessionID string) map[string]any {
	view := map[string]any{
		"app":  "computer",
		"name": "browser-view",
		"props": map[string]any{
			"session_id": sessionID,
		},
	}
	if a.installID > 0 {
		view["resource"] = sdk.AppResourceRef{InstallID: a.installID, ResourceType: "computer.browser_session", ResourceID: sessionID}
	}
	return view
}

func (a *App) toolBrowserScreenshot(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	if err := a.authorizeSessionProject(ctx, stringArg(args, "session_id")); err != nil {
		return nil, err
	}
	shotArgs := mapWithDefault(args, "action", "screenshot")
	if _, ok := shotArgs["annotate"]; !ok {
		if _, ok := shotArgs["som"]; !ok {
			shotArgs["annotate"] = false
		}
	}
	out, err := a.toolComputerUse(ctx, shotArgs)
	if err != nil {
		return nil, err
	}
	m := out.(map[string]any)
	res := map[string]any{
		"png_b64":        pngBase64(m["screenshot"]),
		"masked":         rawArgPresent(args, "mask"),
		"screenshot":     m["screenshot"],
		"screenshot_url": a.sessionResourceURL(ctx, stringArg(args, "session_id"), "screenshot"),
		"current_url":    m["current_url"],
		"width":          m["width"],
		"height":         m["height"],
	}
	if som, ok := m["som"]; ok {
		res["som"] = som
	}
	if rawArgPresent(args, "mask") {
		// screenshot_url serves a fresh, unmasked capture of the live page;
		// a masked result must not point at it.
		delete(res, "screenshot_url")
	}
	for _, key := range []string{
		"observation_truncated", "coverage_incomplete", "omitted_target_count",
		"media_embed_status", "media_player_visible", "media_iframe_visible", "media_thumbnail_visible",
		"media_thumbnail_url", "media_duration_text", "media_duration_seconds", "media_configuration_present",
		"media_error_text", "media_iframe_src", "media_provider", "draft_save_state", "draft_save_text",
	} {
		if value, ok := m[key]; ok {
			res[key] = value
		}
	}
	return compactComputerObservation(res, args), nil
}

func (a *App) toolBrowserExtract(_ *sdk.AppCtx, args map[string]any) (any, error) {
	sessionID := strings.TrimSpace(stringArg(args, "session_id"))
	if sessionID == "" {
		return nil, errors.New("session_id required")
	}
	body := extractRequest{Formats: stringSliceArg(args, "formats")}
	if rawArgPresent(args, "max_chars") {
		value := intArg(args, "max_chars")
		body.MaxChars = &value
	}
	if value, ok := boolArg(args, "readability"); ok {
		body.Readability = &value
	}
	if rawArgPresent(args, "wait_ms") {
		value := intArg(args, "wait_ms")
		body.WaitMS = &value
	}
	opts, err := normalizeExtractOptions(body)
	if err != nil {
		return nil, err
	}
	return a.extractSessionDOM(sessionID, opts)
}

func (a *App) extractSessionDOM(sessionID string, opts extractOptions) (map[string]any, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("session id required")
	}
	sess, ok := a.reg.get(sessionID)
	if !ok {
		return nil, fmt.Errorf("%w: %s", errExtractSessionNotFound, sessionID)
	}
	if err := a.lockActiveSession(sessionID, sess); err != nil {
		return nil, err
	}
	defer sess.actionMu.Unlock()
	extractor, ok := sess.comp.(backends.DOMExtractor)
	if !ok {
		return nil, fmt.Errorf("%w for backend %q", errExtractUnsupported, sess.backend)
	}
	formats := opts.Formats
	if len(formats) == 0 {
		formats = []string{"text"}
	}
	responseLimit := opts.MaxChars
	if responseLimit <= 0 {
		responseLimit = defaultExtractChars
	}
	res, err := extractor.ExtractDOM(backends.ExtractOptions{
		Formats:     formats,
		MaxChars:    responseLimit,
		Readability: opts.Readability,
		WaitMS:      opts.WaitMS,
	})
	if err != nil {
		return nil, fmt.Errorf("rendered DOM extraction: %w", err)
	}
	fields := []extractResponseField{
		{Key: "session_id", Value: sessionID},
		{Key: "backend", Value: sess.backend},
		{Key: "current_url", Value: firstNonEmpty(res.URL, currentURL(sess.comp))},
	}
	fields = appendNonEmptyExtractField(fields, "title", res.Title)
	fields = appendNonEmptyExtractField(fields, "description", res.Description)
	fields = append(fields, extractResponseField{Key: "rendered", Value: res.Rendered})
	fields = appendNonEmptyExtractField(fields, "extraction_backend", res.ExtractionBackend)
	if bID := backendSessionID(sess.comp); bID != "" {
		fields = append(fields, extractResponseField{Key: "backend_session_id", Value: bID})
	}
	if tabID := activeTabID(sess.comp); tabID != "" {
		fields = append(fields, extractResponseField{Key: "active_tab_id", Value: tabID})
	}
	addedFormats := map[string]bool{}
	for _, format := range formats {
		outputKey := format
		if format == "json" {
			outputKey = "structured_data"
		}
		if addedFormats[outputKey] {
			continue
		}
		addedFormats[outputKey] = true
		switch format {
		case "text":
			fields = appendNonEmptyExtractField(fields, "text", res.Text)
		case "markdown":
			fields = appendNonEmptyExtractField(fields, "markdown", res.Markdown)
		case "html":
			fields = appendNonEmptyExtractField(fields, "html", res.HTML)
		case "links":
			fields = appendNonEmptyExtractField(fields, "links", res.Links)
		case "images":
			fields = appendNonEmptyExtractField(fields, "images", res.Images)
		case "regions":
			fields = appendNonEmptyExtractField(fields, "regions", res.Regions)
			disp := sess.comp.DisplaySize()
			fields = append(fields,
				extractResponseField{Key: "width", Value: disp.Width},
				extractResponseField{Key: "height", Value: disp.Height},
			)
		case "metadata":
			fields = appendNonEmptyExtractField(fields, "metadata", res.Metadata)
		case "structured_data", "json":
			fields = appendNonEmptyExtractField(fields, "structured_data", res.StructuredData)
		}
	}
	return limitExtractResponse(fields, responseLimit), nil
}

type extractResponseField struct {
	Key   string
	Value any
}

func appendNonEmptyExtractField(fields []extractResponseField, key string, value any) []extractResponseField {
	if value == nil {
		return fields
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.String, reflect.Array, reflect.Slice, reflect.Map:
		if rv.Len() == 0 {
			return fields
		}
	}
	return append(fields, extractResponseField{Key: key, Value: value})
}

// limitExtractResponse treats max_chars as a cap on the complete serialized
// response, not a separate allowance for every requested representation.
func limitExtractResponse(fields []extractResponseField, maxChars int) map[string]any {
	if maxChars <= 0 {
		maxChars = defaultExtractChars
	}
	full := make(map[string]any, len(fields))
	for _, field := range fields {
		full[field.Key] = field.Value
	}
	if jsonObjectSize(full) <= maxChars {
		return full
	}
	if maxChars < len(`{"truncated":true}`) {
		return map[string]any{}
	}

	ordered := prioritizeExtractResponseFields(fields)
	reservedTruncatedFields := extractResponseFieldKeys(ordered)
	var out map[string]any
	for range len(fields) + 1 {
		var truncatedFields []string
		out, truncatedFields = buildLimitedExtractResponse(ordered, reservedTruncatedFields, maxChars)
		if sameExtractFieldKeys(truncatedFields, reservedTruncatedFields) {
			return out
		}
		reservedTruncatedFields = truncatedFields
	}
	return out
}

func prioritizeExtractResponseFields(fields []extractResponseField) []extractResponseField {
	ordered := make([]extractResponseField, 0, len(fields))
	for _, field := range fields {
		if !isLargeExtractResponseField(field.Key) {
			ordered = append(ordered, field)
		}
	}
	for _, field := range fields {
		if isLargeExtractResponseField(field.Key) {
			ordered = append(ordered, field)
		}
	}
	return ordered
}

func isLargeExtractResponseField(key string) bool {
	switch key {
	case "html", "text", "markdown":
		return true
	default:
		return false
	}
}

func extractResponseFieldKeys(fields []extractResponseField) []string {
	keys := make([]string, 0, len(fields))
	for _, field := range fields {
		keys = append(keys, field.Key)
	}
	return keys
}

func sameExtractFieldKeys(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func buildLimitedExtractResponse(fields []extractResponseField, reservedTruncatedFields []string, maxChars int) (map[string]any, []string) {
	out := map[string]any{
		"truncated":        true,
		"truncated_fields": reservedTruncatedFields,
	}
	if jsonObjectSize(out) > maxChars {
		return map[string]any{"truncated": true}, extractResponseFieldKeys(fields)
	}

	truncatedFields := make([]string, 0, len(fields))
	for _, field := range fields {
		out[field.Key] = field.Value
		if jsonObjectSize(out) <= maxChars {
			continue
		}
		delete(out, field.Key)
		truncatedFields = append(truncatedFields, field.Key)
		if partial, ok := fitExtractValue(out, field.Key, field.Value, maxChars); ok {
			out[field.Key] = partial
		}
	}
	return out, truncatedFields
}

func fitExtractValue(base map[string]any, key string, value any, maxChars int) (any, bool) {
	switch typed := value.(type) {
	case string:
		runes := []rune(typed)
		low, high := 0, len(runes)
		for low < high {
			mid := (low + high + 1) / 2
			base[key] = string(runes[:mid])
			if jsonObjectSize(base) <= maxChars {
				low = mid
			} else {
				high = mid - 1
			}
		}
		delete(base, key)
		if low == 0 {
			return nil, false
		}
		return string(runes[:low]), true
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for itemKey := range typed {
			keys = append(keys, itemKey)
		}
		sort.Strings(keys)
		partial := map[string]any{}
		for _, itemKey := range keys {
			partial[itemKey] = typed[itemKey]
			base[key] = partial
			if jsonObjectSize(base) > maxChars {
				delete(partial, itemKey)
			}
		}
		delete(base, key)
		if len(partial) == 0 {
			return nil, false
		}
		return partial, true
	}

	rv := reflect.ValueOf(value)
	if !rv.IsValid() || rv.Kind() != reflect.Slice {
		return nil, false
	}
	low, high := 0, rv.Len()
	for low < high {
		mid := (low + high + 1) / 2
		partial := rv.Slice(0, mid).Interface()
		base[key] = partial
		if jsonObjectSize(base) <= maxChars {
			low = mid
		} else {
			high = mid - 1
		}
	}
	delete(base, key)
	if low == 0 {
		return nil, false
	}
	return rv.Slice(0, low).Interface(), true
}

func jsonObjectSize(value map[string]any) int {
	encoded, err := json.Marshal(value)
	if err != nil {
		return maxExtractChars + 1
	}
	return len(encoded)
}

func (a *App) toolComputerUse(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return a.toolComputerUseCaller(context.Background(), ctx, args)
}
func (a *App) toolComputerUseCaller(callCtx context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	if err := a.authorizeSessionProject(ctx, stringArg(args, "session_id")); err != nil {
		return nil, err
	}
	id := stringArg(args, "session_id")
	if id == "" {
		return nil, fmt.Errorf("session_id required")
	}
	action := stringArg(args, "action")
	if action == "" {
		return nil, fmt.Errorf("action required")
	}
	sess, ok := a.reg.get(id)
	if !ok {
		return nil, computerUseFailure("session_not_active", id, nil, action,
			"app session is not active",
			"Open a new browser_session using context_id or context_name, then retry from a fresh screenshot.",
			nil)
	}
	timeout := 2 * time.Minute
	// A 3000-byte Android draft needs at least 75 paced writes plus screen reads.
	// Keep any earlier caller deadline, including the actor run limit.
	if action == "native_type" && sess.backend == "mobile" {
		if text := stringArg(args, "text"); len(text) > 256 || strings.Contains(text, "\n") {
			timeout = 10 * time.Minute
		}
	}
	requestCtx, cancelRequest := context.WithTimeout(callCtx, timeout)
	defer cancelRequest()
	if err := a.lockActiveSessionCaller(requestCtx, id, sess); err != nil {
		return nil, err
	}
	defer sess.actionMu.Unlock()
	if bound, ok := sess.comp.(interface{ BindRequest(context.Context) func() }); ok {
		defer bound.BindRequest(requestCtx)()
	}
	if action == "verify_input" {
		return verifyInput(id, sess, args)
	}
	if rawArgPresent(args, "recovery_id") {
		return nil, errors.New("recovery_id is only valid for verify_input")
	}
	if action == "batch" && (rawArgPresent(args, "recovery_selector") || rawArgPresent(args, "recovery_text")) {
		return nil, errors.New("declare the recovery condition on the individual batch step")
	}
	if err := validateBackendAction(sess.comp, args); err != nil {
		return nil, err
	}
	if out := navigationActionGuard(id, sess, args); out != nil {
		return out, nil
	}

	if strings.HasPrefix(action, "native_") {
		native, ok := sess.comp.(interface {
			NativeGuardedWithOptions(string, string, []string, string, string, map[string]string, int, mobile.NativeOptions) (string, error)
		})
		if !ok {
			return nil, errors.New("native actions require a supported Mobile session")
		}
		values := map[string]string{}
		if raw, supplied := args["native_values"]; supplied {
			m, ok := raw.(map[string]any)
			if !ok {
				return nil, errors.New("native_values must be an object of strings")
			}
			if len(m) > 12 {
				return nil, errors.New("at most 12 native value guards are supported")
			}
			for key, value := range m {
				text, ok := value.(string)
				if !ok || key == "" || len(key) > 500 || len(text) > 4096 {
					return nil, errors.New("invalid native value guard")
				}
				values[key] = text
			}
		}
		checked := map[string]bool{}
		if raw, supplied := args["native_checked"]; supplied {
			m, ok := raw.(map[string]any)
			if !ok {
				return nil, errors.New("native_checked must be an object of booleans")
			}
			if len(m) > 12 {
				return nil, errors.New("at most 12 native checked guards are supported")
			}
			for key, value := range m {
				want, ok := value.(bool)
				if !ok || key == "" || len(key) > 500 {
					return nil, errors.New("invalid native checked guard")
				}
				checked[key] = want
			}
		}
		if action == "native_read_list" {
			reader, ok := sess.comp.(interface {
				NativeReadList(string, []string, map[string]string, mobile.ListReadOptions) (mobile.ListRead, error)
			})
			if !ok {
				return nil, errors.New("native_read_list requires an Android Mobile session")
			}
			if stringArg(args, "native_target") != "" || stringArg(args, "text") != "" {
				return nil, errors.New("native_read_list reads one native_container; it takes no native_target or text")
			}
			res, err := reader.NativeReadList(stringArg(args, "native_app"), stringSliceArg(args, "native_required"), values, mobile.ListReadOptions{
				Container: stringArg(args, "native_container"),
				Rows:      stringArg(args, "native_rows"),
				MaxItems:  intArg(args, "max_items"),
				MaxSwipes: intArg(args, "max_swipes"),
				Direction: stringArg(args, "direction"),
				Checked:   checked,
			})
			if err != nil {
				return nil, err
			}
			out := map[string]any{"success": true, "session_id": id, "stopped": res.Stopped, "swipes": res.Swipes, "screens": res.Screens}
			if stringArg(args, "native_rows") == "text" {
				out["text"] = res.Text
			} else {
				rows := res.Rows
				if rows == nil {
					rows = []mobile.ListRow{}
				}
				out["rows"] = rows
			}
			if res.Detail != "" {
				out["detail"] = res.Detail
			}
			return out, nil
		}
		if (rawArgPresent(args, "native_rows") && action != "native_scroll_to") || rawArgPresent(args, "max_items") {
			return nil, errors.New("max_items is only valid for native_read_list; native_rows for native_read_list and native_scroll_to")
		}
		opts := mobile.NativeOptions{Checked: checked}
		if action == "native_scroll_to" {
			opts.Container = stringArg(args, "native_container")
			opts.Direction = stringArg(args, "direction")
			opts.MaxSwipes = intArg(args, "max_swipes")
			opts.Rows = stringArg(args, "native_rows")
		} else if rawArgPresent(args, "max_swipes") {
			return nil, errors.New("max_swipes is only valid for native_scroll_to and native_read_list")
		} else if rawArgPresent(args, "native_container") {
			if action != "native_tap" && action != "native_read" {
				return nil, errors.New("native_container is only valid for native_scroll_to, native_read_list, native_tap and native_read")
			}
			if opts.Container = stringArg(args, "native_container"); opts.Container == "" {
				return nil, errors.New("native_container must name one list")
			}
		}
		if raw, supplied := args["native_state"]; supplied && raw != nil {
			state, ok := raw.(bool)
			if !ok {
				return nil, errors.New("native_state must be a boolean")
			}
			opts.State = &state
		}
		if action == "native_type_secure" && (!sess.extractionOnly || (stringArg(args, "observation") != "" && stringArg(args, "observation") != "none")) {
			return nil, errors.New("native secure input requires a private session without observation")
		}
		input := stringArg(args, "text")
		if action == "native_type_secure" && stringArg(args, "password") != "" {
			input = stringArg(args, "password")
		}
		value, err := native.NativeGuardedWithOptions(action, stringArg(args, "native_app"), stringSliceArg(args, "native_required"), stringArg(args, "native_target"), input, values, intArg(args, "duration"), opts)
		if err != nil {
			if action == "native_tap_if_present" && errors.Is(err, mobile.ErrNativeScreenMarkerAbsent) {
				return map[string]any{"success": true, "skipped": true, "session_id": id}, nil
			}
			return nil, err
		}
		out := map[string]any{"success": true, "session_id": id}
		if action == "native_read" || action == "native_select" {
			out["native_value"] = value
		}
		if action == "native_scroll_to" {
			out["target_visible"] = true
		}
		return out, nil
	}
	if action == "prepare_upload" {
		return sess.prepareUpload(args, ctx.DataDir())
	}
	if action == "navigate" {
		if !validToolNavigationURL(stringArg(args, "url")) {
			return nil, computerUseFailure("invalid_navigation", id, sess, action,
				"navigate requires a usable absolute URL",
				"Pass action=navigate with an absolute http(s) URL in url.", nil)
		}
	}
	if (action == "navigate" || action == "back" || action == "reload") && sess.backend == "service" {
		return nil, computerUseFailure("backend_not_supported", id, sess, action,
			fmt.Sprintf("backend %q does not expose verifiable navigation", sess.backend),
			"Use local, Browserbase, Steel, or browser-engine for navigate, back, and reload.", nil)
	}
	if err := validateClickTargetArgs(action, args); err != nil {
		return nil, computerUseFailure("invalid_target", id, sess, action,
			err.Error(),
			"Call computer_use(action=\"screenshot\", som=true), then click a visible label >= 1, or pass coordinate=\"x,y\".",
			nil)
	}
	if action == "wait" && (intArg(args, "duration") < 0 || intArg(args, "duration") > 30000) {
		return nil, fmt.Errorf("duration must be milliseconds between 0 and 30000")
	}
	if err := validateStableArgs(action, args); err != nil {
		return nil, computerUseFailure("invalid_wait", id, sess, action,
			err.Error(),
			"Use action=wait_for_stable with quiet_ms=1500 and timeout_ms between quiet_ms and 30000.",
			nil)
	}
	if err := validateObservationArgs(action, args); err != nil {
		return nil, observationRecoveryFailure(id, sess, action, args, err)
	}
	if err := validateSelectOptionArgs(action, args); err != nil {
		return nil, computerUseFailure("invalid_target", id, sess, action,
			err.Error(),
			"Call computer_use(action=\"screenshot\", som=true), then use action=select_option with label=N or selector plus text/value.",
			nil)
	}
	if err := validateSetCheckedArgs(action, args); err != nil {
		return nil, computerUseFailure("invalid_target", id, sess, action,
			err.Error(),
			"Call computer_use(action=\"screenshot\", som=true), then use action=set_checked with label=N or selector plus checked=true|false.",
			nil)
	}
	if err := validateSetTemporalArgs(action, args); err != nil {
		return nil, computerUseFailure("invalid_target", id, sess, action,
			err.Error(),
			"Call computer_use(action=\"screenshot\", som=true), then use action=set_temporal with label=N or selector plus value.",
			nil)
	}
	if err := validateSetTextArgs(action, args); err != nil {
		return nil, computerUseFailure("invalid_target", id, sess, action,
			err.Error(),
			"Call computer_use(action=\"screenshot\", som=true), then use action=set_text with label=N or selector plus text.",
			nil)
	}
	if tabID := stringArg(args, "tab_id"); tabID != "" {
		tc, ok := sess.comp.(backends.TabController)
		if !ok {
			return nil, fmt.Errorf("backend %q does not support tabs", sess.backend)
		}
		if err := tc.SwitchTab(tabID); err != nil {
			return nil, fmt.Errorf("switch tab %s: %w", tabID, err)
		}
	}
	if action == "select_option" && rawArgPresent(args, "value") && stringArg(args, "value") == "" {
		args["values"] = []string{""}
	}
	if action == "read_element" {
		return a.computerUseReadElement(ctx, id, sess, args)
	}
	if action == "video_frames" {
		return a.computerUseVideoFrames(ctx, id, sess, args)
	}
	if action == "batch" {
		return a.toolComputerUseBatchLocked(ctx, id, sess, args)
	}
	conditions, conditionsErr := waitConditionsArg(args["conditions"])
	if conditionsErr != nil {
		return nil, computerUseFailure("invalid_wait", id, sess, action, conditionsErr.Error(), "Pass valid declarative wait_for conditions.", conditionsErr)
	}
	conditions, conditionsErr = hydrateWaitTargetConditions(sess, conditions)
	if conditionsErr != nil {
		return nil, computerUseFailure("invalid_wait", id, sess, action, conditionsErr.Error(), "Take a fresh semantic observation and use its current target_id.", conditionsErr)
	}

	act := backends.Action{
		ReadOnly: boolArgDefault(args, "read_only", false),
		Type:     action,
		ToX:      intArg(args, "to_x"), ToY: intArg(args, "to_y"), AppID: stringArg(args, "app_id"),
		Label:              intArg(args, "label"),
		Selector:           stringArg(args, "selector"),
		Text:               stringArg(args, "text"),
		Value:              stringArg(args, "value"),
		Texts:              stringSliceArg(args, "texts"),
		Values:             stringSliceArg(args, "values"),
		Mode:               stringArg(args, "mode"),
		NewlineMode:        stringArg(args, "newline_mode"),
		Key:                stringArg(args, "key"),
		Direction:          stringArg(args, "direction"),
		Amount:             intArg(args, "amount"),
		URL:                strings.TrimSpace(stringArg(args, "url")),
		Duration:           intArg(args, "duration"),
		QuietMS:            intArg(args, "quiet_ms"),
		TimeoutMS:          intArg(args, "timeout_ms"),
		Match:              strings.TrimSpace(stringArg(args, "match")),
		Conditions:         conditions,
		ExpectedText:       strings.TrimSpace(stringArg(args, "expected_text")),
		ExpectedEffect:     strings.TrimSpace(stringArg(args, "expected_effect")),
		ConfirmConsequence: strings.TrimSpace(stringArg(args, "confirm_consequence")),
		TargetID:           strings.TrimSpace(stringArg(args, "target_id")),
		SOMRevision:        intArg(args, "som_revision"),
		ExpectedName:       strings.TrimSpace(stringArg(args, "expected_name")),
		ExpectedRole:       strings.TrimSpace(stringArg(args, "expected_role")),
		Presentation:       sess.presentation,
	}
	if checked, ok := boolArg(args, "checked"); ok {
		act.Checked = checked
	}
	if action == "click" || action == "double_click" {
		act.EnforceConsequence = true
		act.ClickResult = &backends.ClickResult{}
	}
	act.X, act.Y = coordinateArg(args)
	// Some model/tool serializers populate an omitted optional integer with its
	// schema minimum (label=1). When the caller also supplied a coordinate, the
	// coordinate is the unambiguous explicit target and must win over that
	// synthetic label value.
	if (action == "click" || action == "double_click") && strings.TrimSpace(stringArg(args, "coordinate")) != "" {
		act.Label = 0
		act.Selector = ""
		act.GuardDangerousCoordinate = true
	} else if action == "click" && strings.TrimSpace(act.Selector) != "" {
		// A selector is an explicit compatibility target and must beat optional
		// integer defaults synthesized by tool serializers. Label-only behavior
		// remains unchanged when selector is absent.
		act.Label = 0
	}
	if err := attachWorkflowConstraint(ctx, sess, &act); err != nil {
		return nil, computerUseFailure("workflow_constraint_rejected", id, sess, action, err.Error(), "Use the operator-authorized workflow; ordinary tool calls cannot broaden its constraint.", err)
	}
	if err := resolveStableActionTarget(sess, &act); err != nil {
		var mismatch *stableTargetMismatchError
		if errors.As(err, &mismatch) {
			actualName := firstNonEmpty(mismatch.Target.AccessibleName, mismatch.Target.Text)
			code := "expected_name_mismatch"
			providedKey := "provided_name"
			actualKey := "actual_accessible_name"
			retryKey := "expected_name"
			if mismatch.Field == "role" {
				code = "expected_role_mismatch"
				providedKey = "provided_role"
				actualKey = "actual_role"
				retryKey = "expected_role"
			}
			retry := map[string]any{
				"action":        action,
				"target_id":     mismatch.Target.ID,
				"som_revision":  sess.somRevision,
				"expected_name": actualName,
			}
			if mismatch.Target.Role != "" {
				retry["expected_role"] = mismatch.Target.Role
			}
			retry[retryKey] = mismatch.Actual
			return map[string]any{
				"session_id": id, "success": false, "failed": true, "status": "rejected",
				"action_completed": false, "error_code": code,
				"target_id": mismatch.Target.ID, "som_revision": sess.somRevision,
				providedKey: mismatch.Provided, actualKey: mismatch.Actual,
				"target_role": mismatch.Target.Role, "visible_text": mismatch.Target.Text,
				"suggested_retry": retry,
				"text":            "The semantic guard rejected the supplied expectation. Retry only if the returned accessible name and role match the intended control.",
			}, nil
		}
		return nil, computerUseFailure("stale_or_mismatched_target", id, sess, action, err.Error(),
			"Take a fresh screenshot and use its current target_id/som_revision or scroll_regions entry.", err)
	}
	if action == "scroll" {
		if regions := ambiguousScrollRegions(sess, act, args); regions != nil {
			return nil, ambiguousScrollFailure(id, sess, act.Direction, regions, nil, 0)
		}
	}
	if (action == "click" || action == "double_click" || action == "upload_file") && act.Selector == "" && act.Label > 0 && !hasSetOfMarkLabel(sess.comp, act.Label) {
		return nil, computerUseFailure("invalid_target", id, sess, action,
			fmt.Sprintf("Set-of-Mark label %d is not present in the latest annotated screenshot", act.Label),
			"Take a fresh screenshot with annotate=true, then use one of its current labels.",
			nil)
	}
	var uploadMeta map[string]any
	var uploadCleanup func()
	if action == "upload_file" {
		if sess.backend != "local" && sess.backend != "browserbase" {
			return nil, computerUseFailure("backend_not_supported", id, sess, action,
				fmt.Sprintf("backend %q does not support upload_file yet", sess.backend),
				"Use local or Browserbase for file uploads, or ask the user to upload manually.",
				nil)
		}
		files, meta, cleanup, err := sess.takeUpload(args)
		if err != nil {
			return nil, computerUseFailure("invalid_file_source", id, sess, action,
				err.Error(),
				uploadFileRecoverHint(args),
				nil)
		}
		act.Files = files
		uploadMeta = meta
		uploadCleanup = cleanup
		defer uploadCleanup()
	}
	sess.failedUploadPhase = ""
	if action == "select_option" && sess.backend != "local" && sess.backend != "browserbase" && sess.backend != "steel" && sess.backend != "browser-engine" {
		return nil, computerUseFailure("backend_not_supported", id, sess, action,
			fmt.Sprintf("backend %q does not support select_option yet", sess.backend),
			"Use local, Browserbase, Steel, or browser-engine for select_option, or use screenshot plus click/key fallback.",
			nil)
	}
	if (action == "set_checked" || action == "set_temporal" || action == "set_text") && sess.backend != "local" && sess.backend != "browserbase" {
		return nil, computerUseFailure("backend_not_supported", id, sess, action,
			fmt.Sprintf("backend %q does not support %s yet", sess.backend, action),
			"Use local or Browserbase for this DOM-targeted action, or use screenshot plus click/key/type fallback.",
			nil)
	}
	if action == "click" && act.Selector != "" && sess.backend != "local" && sess.backend != "browserbase" && sess.backend != "steel" && sess.backend != "browser-engine" {
		return nil, computerUseFailure("backend_not_supported", id, sess, action,
			fmt.Sprintf("backend %q does not support selector-targeted click", sess.backend),
			"Use local, Browserbase, Steel, or browser-engine for selector click; otherwise use a screenshot label or coordinate.",
			nil)
	}
	if action == "wait_for_stable" && sess.backend == "service" {
		return nil, computerUseFailure("backend_not_supported", id, sess, action,
			fmt.Sprintf("backend %q does not expose DOM stability signals", sess.backend),
			"Use local, Browserbase, Steel, or Browser Engine for wait_for_stable, or use a bounded wait followed by a fresh screenshot.",
			nil)
	}
	if action == "wait_for" && sess.backend == "service" {
		return nil, computerUseFailure("backend_not_supported", id, sess, action,
			fmt.Sprintf("backend %q does not expose DOM outcome signals", sess.backend),
			"Use local, Browserbase, Steel, or Browser Engine for wait_for, or use a bounded wait followed by a fresh observation.", nil)
	}

	receipt, receiptErr := prepareInputReceipt(sess, args)
	if receiptErr != nil {
		return nil, failedInput(id, sess, action, api.BeforeInput(receiptErr), nil, nil, 0)
	}
	if action == "navigate" || action == "back" || action == "reload" {
		sess.pendingReceipt = nil
	}
	beforeURL := currentURL(sess.comp)
	var downloadEvents backends.DownloadEventSource
	var downloadCursor uint64
	if source, supported := sess.comp.(backends.DownloadEventSource); supported {
		downloadEvents = source
		downloadCursor = source.DownloadEventCursor()
	}
	beforeTabs := []backends.TabInfo(nil)
	if action == "click" || action == "double_click" {
		beforeTabs = tabsFor(sess.comp)
	}
	var shot []byte
	var err error
	screenshotSkipped := false
	includeSOM := action == "screenshot" && boolArgDefault(args, "include_som", false)
	annotate := annotateArg(args, true)
	if !slices.Contains(capabilitiesFor(sess.backend, sess.comp).Observations, "som") {
		annotate = false
	}
	if includeSOM {
		annotate = true
	}
	var waitResult *backends.WaitResult
	if action == "screenshot" {
		restoreMask, maskErr := applyScreenshotMask(id, sess, args)
		if maskErr != nil {
			return nil, maskErr
		}
		shot, err = screenshotWithOptions(sess.comp, annotate)
		if restoreMask != nil {
			restoreMask()
		}
	} else if action == "wait_for" || action == "wait_for_stable" {
		observed, waitErr := executeSemanticWait(sess, act)
		waitResult = &observed
		err = waitErr
		screenshotSkipped = true
	} else if canExecuteActionOnly(sess, action) {
		err = sess.comp.(backends.ActionOnlyExecutor).ExecuteAction(act)
		screenshotSkipped = true
	} else {
		// Preserve the backend Execute contract for older implementations, but
		// do not copy its image into every MCP action result. The live frame is
		// available from screenshot_url and explicit screenshot/batch calls.
		_, err = sess.comp.Execute(act)
		screenshotSkipped = true
	}
	if err != nil {
		if action == "upload_file" {
			if reporter, ok := sess.comp.(backends.UploadPhaseReporter); ok {
				sess.failedUploadPhase = reporter.LastUploadPhase()
			}
		}
		if out := a.navigationFailure(ctx, id, sess, action, err); out != nil {
			return out, nil
		}
		if !api.InputNotDispatched(err) && isSessionUnhealthyError(err) {
			return nil, a.closeUnhealthySession(ctx, id, sess, action, err)
		}
		// A masked/controlled temporal field can reject or rewrite a value while
		// still yielding essential diagnostics. app-sdk errors cannot carry a
		// structured data payload, so return an explicit unsuccessful action
		// observation rather than discarding the requested/actual values.
		if action == "set_temporal" {
			if result := temporalResultFor(sess.comp); result != nil && result.ErrorCode != "" {
				markSemanticSnapshotDirty(sess, action)
				observationDelta, observeErr := refreshSemanticObservation(sess)
				a.recordSessionNavigation(ctx, id, sess)
				afterURL := currentURL(sess.comp)
				payload := a.sessionActionPayload(id, sess, act, args)
				payload["success"] = false
				payload["status"] = "rejected"
				payload["failed"] = true
				payload["action_completed"] = false
				mergeTemporalResultPayload(payload, result)
				mergeSemanticObservationPayload(payload, sess, observationDelta)
				mergeTemporalRecoveryPayload(payload, result, sess.comp)
				if observeErr != nil {
					payload["observation_error"] = observeErr.Error()
				}
				emitEvent(ctx, "session.action", payload)
				out := map[string]any{
					"session_id": id, "current_url": afterURL,
					"screenshot_url":       a.sessionResourceURL(ctx, id, "screenshot"),
					"screenshot_available": true, "post_action_screenshot": "not_embedded",
					"success": false, "failed": true, "status": "rejected", "action_completed": false,
					"text":      "The temporal value was not accepted. Inspect temporal_actual_value, temporal_validity, temporal_placeholder, and temporal_format_hint before retrying; open a visible semantic date grid when direct entry is unavailable.",
					"next_step": "Retry set_temporal using the returned format_hint, or take a fresh semantic screenshot and choose a current date-grid target_id.",
				}
				mergeTemporalResultPayload(out, result)
				mergeSemanticObservationPayload(out, sess, observationDelta)
				mergeTemporalRecoveryPayload(out, result, sess.comp)
				if observeErr != nil {
					out["observation_error"] = observeErr.Error()
				}
				return out, nil
			}
		}
		// Custom comboboxes can legitimately open and reveal a constrained
		// option set without finding the requested value. Preserve that live
		// state as a typed unsuccessful observation instead of collapsing it
		// into the same generic backend error as a missing native option.
		if action == "select_option" {
			if result := selectResultFor(sess.comp); result != nil && result.ErrorCode != "" {
				if result.ErrorCode == "selection_unverified" {
					failure := failedInput(id, sess, action, err, receipt, nil, 0)
					failure.details["error_code"] = result.ErrorCode
					mergeSelectResultPayload(failure.details, result)
					return nil, failure
				}
				markSemanticSnapshotDirty(sess, action)
				observationDelta, observeErr := refreshSemanticObservation(sess)
				a.recordSessionNavigation(ctx, id, sess)
				afterURL := currentURL(sess.comp)
				payload := a.sessionActionPayload(id, sess, act, args)
				payload["success"] = false
				payload["status"] = "rejected"
				payload["failed"] = true
				payload["action_completed"] = false
				payload["error_code"] = result.ErrorCode
				mergeSelectResultPayload(payload, result)
				mergeSemanticObservationPayload(payload, sess, observationDelta)
				if observeErr != nil {
					payload["observation_error"] = observeErr.Error()
				}
				emitEvent(ctx, "session.action", payload)
				out := map[string]any{
					"session_id": id, "current_url": afterURL,
					"screenshot_url":       a.sessionResourceURL(ctx, id, "screenshot"),
					"screenshot_available": true, "post_action_screenshot": "not_embedded",
					"success": false, "failed": true, "status": "rejected", "action_completed": false,
					"error_code": result.ErrorCode,
					"text":       "The requested option is not available in the resolved control. Inspect control_kind, menu_open, current_value, and visible_options before deciding whether to retry.",
				}
				if api.InputNotDispatched(err) {
					out["action_dispatched"] = false
					out["inspection_required"] = false
				}
				mergeSelectResultPayload(out, result)
				mergeSemanticObservationPayload(out, sess, observationDelta)
				if observeErr != nil {
					out["observation_error"] = observeErr.Error()
				}
				return out, nil
			}
		}
		var consequenceErr *clickguard.ConsequenceError
		if errors.As(err, &consequenceErr) {
			a.recordSessionNavigation(ctx, id, sess)
			out := a.consequenceRejectionPayload(ctx, id, sess, act, consequenceErr)
			emitEvent(ctx, "session.action", out)
			return out, nil
		}
		if navigationMayWrite(action) {
			if action != "upload_file" {
				return nil, failedInput(id, sess, action, err, receipt, nil, 0)
			}
			if fileupload.Dispatched(sess.failedUploadPhase) != "false" {
				sess.inputUncertain = true
			}
		}
		if isActionTimeoutError(err) {
			return nil, computerUseFailure("action_timeout", id, sess, action,
				"browser action timed out",
				"Take a fresh screenshot. If the page is frozen, close this session and reopen from context.",
				err)
		}
		return nil, computerUseFailure("backend_error", id, sess, action,
			fmt.Sprintf("browser action failed: %v", err),
			"The input may have been dispatched. Inspect a fresh screenshot before deciding whether another input is needed.",
			err)
	}
	var downloadsStarted []backends.Download
	if downloadEvents != nil {
		downloadsStarted = downloadEvents.DownloadsStartedSince(downloadCursor)
	}
	tabEvent := tabFollowResult{}
	if len(beforeTabs) > 0 && (action == "click" || action == "double_click") {
		tabEvent = autoFollowNewTab(sess.comp, beforeTabs)
	}
	markSemanticSnapshotDirty(sess, action)
	observation := observationArg(args, action)
	if !slices.Contains(capabilitiesFor(sess.backend, sess.comp).Observations, "som") && observation == "som_delta" {
		observation = "screenshot"
	}
	if (action == "click" || action == "double_click") && act.ClickResult != nil && act.ClickResult.Dangerous {
		// Consequential clicks always return a fresh lightweight semantic delta,
		// even when ordinary clicks default to no post-action observation.
		observation = "som_delta"
	}
	if observation == "none" && !rawArgPresent(args, "observation") &&
		(action == "click" || action == "double_click") && strings.EqualFold(act.ExpectedRole, "gridcell") {
		observation = "som_delta"
	}
	var observationDelta map[string]any
	if action != "screenshot" && observation != "none" {
		observeAnnotate := slices.Contains(capabilitiesFor(sess.backend, sess.comp).Observations, "som") && (observation == "som_delta" || annotateArg(args, true))
		observedShot, observeErr := observeBrowser(sess.comp, observation, observeAnnotate)
		if observeErr != nil {
			return nil, computerUseFailure("backend_error", id, sess, action,
				"browser action completed but semantic observation failed; do not repeat the input",
				"Call computer_use(action=screenshot) to retrieve the latest browser state.", observeErr)
		}
		if observeAnnotate {
			observationDelta = setOfMarkDelta(sess)
		}
		if observation == "screenshot" {
			shot = observedShot
			screenshotSkipped = false
		}
	}
	var mediaObservation *backends.MediaObservation
	var mediaObservationErr error
	if waitResult != nil && waitResult.Media != nil {
		mediaObservation = waitResult.Media
	} else if action == "screenshot" || observation != "none" {
		mediaObservation, mediaObservationErr = mediaObservationFor(sess.comp)
	}
	afterURL := currentURL(sess.comp)
	if action == "back" && !navigationURLChanged(beforeURL, afterURL) {
		return nil, computerUseFailure("navigation_ineffective", id, sess, action,
			"browser history did not move to a different URL",
			"Take a fresh screenshot and use action=navigate with an explicit URL if the destination is known.", nil)
	}
	// A navigate is effective when the URL moved, or when the browser rests on
	// the requested document. Fragments are client-side state: SPAs commonly
	// rewrite ?screen=x to ?screen=x#/x, and navigating to the current document
	// is a reload rather than a failure.
	if action == "navigate" && slices.Contains(capabilitiesFor(sess.backend, sess.comp).Observations, "url") && !navigationURLChanged(beforeURL, afterURL) && !navigationURLsSameDocument(act.URL, afterURL) {
		return nil, computerUseFailure("navigation_ineffective", id, sess, action,
			fmt.Sprintf("browser remained at %q", afterURL),
			"Check the URL, then retry action=navigate once or take a fresh screenshot for redirects and blockers.", nil)
	}
	if action == "navigate" && act.ReadOnly {
		sess.navigationBlocked = false
	}
	a.recordSessionNavigation(ctx, id, sess)
	disp := sess.comp.DisplaySize()
	payload := a.sessionActionPayload(id, sess, act, args)
	stableQuietMS := act.QuietMS
	if stableQuietMS == 0 {
		stableQuietMS = 1500
	}
	if action == "upload_file" && uploadMeta != nil {
		uploadMeta["upload_phase"] = fileupload.PhaseAssigned
		uploadMeta["site_upload_dispatched"] = true
	}
	for k, v := range uploadMeta {
		payload[k] = v
	}
	if screenshotSkipped {
		payload["screenshot_available"] = true
		payload["post_action_screenshot"] = "not_embedded"
	}
	recovery := screenshotRecoveryFor(sess.comp)
	var selectResult *selectinput.Result
	if action == "select_option" {
		selectResult = selectResultFor(sess.comp)
	}
	var checkedResult *checkedinput.Result
	if action == "set_checked" {
		checkedResult = checkedResultFor(sess.comp)
	}
	var temporalResult *temporalinput.Result
	if action == "set_temporal" {
		temporalResult = temporalResultFor(sess.comp)
	}
	var textResult *textinput.SetResult
	if action == "set_text" {
		textResult = textResultFor(sess.comp)
	}
	var scrollResult *backends.ScrollResult
	if action == "scroll" {
		scrollResult = scrollResultFor(sess.comp)
	}
	mergeSelectResultPayload(payload, selectResult)
	mergeCheckedResultPayload(payload, checkedResult)
	mergeTemporalResultPayload(payload, temporalResult)
	mergeTextResultPayload(payload, textResult)
	mergeScrollResultPayload(payload, scrollResult)
	mergeClickResultPayload(payload, act)
	if observationDelta != nil {
		payload["som_delta"] = observationDelta
		payload["som_revision"] = sess.somRevision
		mergeRenderedControlValues(payload, observationDelta)
	}
	mergeScreenshotRecoveryPayload(payload, recovery)
	mergeTabFollowPayload(payload, tabEvent)
	mergeNavigationDiagnostics(payload, sess, action)
	mergeNavigationDelta(payload, action, beforeURL, afterURL, act.URL)
	if waitResult != nil {
		mergeWaitResultPayload(payload, *waitResult)
		highlightMediaDespiteUnmatchedText(payload, act, waitResult)
		if action == "wait_for_stable" {
			payload["quiet_ms"] = stableQuietMS
		}
	}
	mergeMediaObservationPayload(payload, mediaObservation)
	mergeDownloadsStartedPayload(payload, downloadsStarted)
	if mediaObservationErr != nil {
		payload["media_observation_error"] = mediaObservationErr.Error()
	}
	emitEvent(ctx, "session.action", payload)
	out := map[string]any{
		"session_id":     id,
		"current_url":    afterURL,
		"screenshot_url": a.sessionResourceURL(ctx, id, "screenshot"),
	}
	if tabID := activeTabID(sess.comp); tabID != "" && (action == "screenshot" || tabEvent.Switched || stringArg(args, "tab_id") != "") {
		out["active_tab_id"] = tabID
	}
	if action == "screenshot" {
		out["width"] = disp.Width
		out["height"] = disp.Height
	}
	mergeNavigationDiagnostics(out, sess, action)
	mergeNavigationDelta(out, action, beforeURL, afterURL, act.URL)
	if action == "navigate" && !slices.Contains(capabilitiesFor(sess.backend, sess.comp).Observations, "url") {
		delete(out, "url_changed")
		out["navigation_verified"] = false
	}
	mergeWorkflowSummary(out, act)
	if waitResult != nil {
		mergeWaitResultPayload(out, *waitResult)
		highlightMediaDespiteUnmatchedText(out, act, waitResult)
		if action == "wait_for_stable" {
			out["quiet_ms"] = stableQuietMS
		}
	}
	mergeMediaObservationPayload(out, mediaObservation)
	mergeDownloadsStartedPayload(out, downloadsStarted)
	if mediaObservationErr != nil {
		out["media_observation_error"] = mediaObservationErr.Error()
	}
	if screenshotSkipped {
		out["text"] = fmt.Sprintf("Success: %s action completed. Latest visual state is available at screenshot_url.", action)
		if waitResult != nil && waitResult.TimedOut {
			out["text"] = "Wait timed out without proving the requested condition. This does not mean an earlier browser action failed. Inspect the returned signals or request another observation."
		}
		out["screenshot_available"] = true
		out["post_action_screenshot"] = "not_embedded"
		out["next_step"] = "Call computer_use(action=screenshot) when visual grounding is needed."
	} else {
		mime := imageMIME(shot)
		out["text"] = fmt.Sprintf("Success: %s action completed. Screenshot attached.", action)
		out["screenshot"] = binaryEnvelope(shot, mime)
		out["mime_type"] = mime
	}
	if highlighted, _ := out["media_detected_despite_unmatched_text"].(bool); highlighted {
		out["text"] = "The requested text condition did not match, but a rendered media block is visible. Inspect media provider/source and the screenshot before deciding whether the embed is correct."
		out["next_step"] = "Verify media_provider, media_iframe_src, thumbnail/duration, and the visual player; do not retry the embed automatically."
	}
	if action == "scroll" && scrollResult != nil {
		if !scrollResult.Moved {
			out["text"] = "Scroll was dispatched, but no scrollable region moved. The target may already be at its boundary or may be wrong."
			out["navigation_progress"] = false
			out["next_step"] = "This scroll revealed no new content. Inspect the existing controls; do not count reaching a boundary as new navigation progress."
		} else if scrollResult.WrongTarget {
			out["text"] = "Scroll moved a different region than requested; inspect scroll.actual_target_id before continuing."
			out["navigation_progress"] = false
		} else {
			out["navigation_progress"] = true
		}
	}
	if includeSOM && !screenshotSkipped {
		out["som"] = setOfMarkFor(sess.comp)
	}
	if action == "screenshot" && !screenshotSkipped && annotate {
		out["som_delta"] = setOfMarkDelta(sess)
		out["som_revision"] = sess.somRevision
		out["scroll_regions"] = scrollRegionsFor(sess.comp)
		if targets := safetySetOfMarkFor(sess.comp); len(targets) > 0 {
			out["safety_targets"] = targets
		}
	}
	if observationDelta != nil {
		out["som_delta"] = observationDelta
		out["som_revision"] = sess.somRevision
		mergeRenderedControlValues(out, observationDelta)
		out["scroll_regions"] = scrollRegionsFor(sess.comp)
		if targets := safetySetOfMarkFor(sess.comp); len(targets) > 0 {
			out["safety_targets"] = targets
		}
		if boolArgDefault(args, "include_som", false) {
			out["som"] = setOfMarkFor(sess.comp)
		}
	}
	for k, v := range uploadMeta {
		out[k] = v
	}
	mergeSelectResultPayload(out, selectResult)
	mergeCheckedResultPayload(out, checkedResult)
	mergeTemporalResultPayload(out, temporalResult)
	mergeTextResultPayload(out, textResult)
	mergeScrollResultPayload(out, scrollResult)
	mergeClickResultPayload(out, act)
	if observationDelta != nil {
		if added, ok := observationDelta["added"]; ok {
			out["revealed_targets"] = added
		}
	}
	mergeScreenshotRecoveryPayload(out, recovery)
	mergeTabFollowPayload(out, tabEvent)
	return compactComputerObservation(out, args), nil
}

func (a *App) closeUnhealthySession(ctx *sdk.AppCtx, id string, sess *session, action string, cause error) error {
	a.reg.remove(id)
	extra := map[string]any{"action": action}
	closeReason, errorCode := "session_unhealthy", "session_unhealthy"
	if sess != nil {
		if reporter, ok := sess.comp.(backends.ProviderSessionStateReporter); ok {
			stateCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			state, stateErr := reporter.ProviderSessionState(stateCtx)
			cancel()
			if stateErr == nil {
				sess.providerState = state
				extra["provider_status"] = state.Status
				extra["provider_started_at"] = state.StartedAt
				extra["provider_expires_at"] = state.ExpiresAt
				if state.CloseReason != "" {
					closeReason = state.CloseReason
				}
			}
		}
		if closeReason == "session_unhealthy" && sess.timeout > 0 && !sess.openedAt.IsZero() && !time.Now().Before(sess.openedAt.Add(time.Duration(sess.timeout)*time.Second)) {
			closeReason = "provider_session_expired"
		}
	}
	if closeReason == "provider_session_expired" {
		errorCode = closeReason
	}
	if cause != nil {
		extra["error"] = cause.Error()
	}
	if sess != nil && action == "upload_file" && sess.failedUploadPhase != "" {
		extra["upload_phase"] = sess.failedUploadPhase
		extra["site_upload_dispatched"] = fileupload.Dispatched(sess.failedUploadPhase)
	}
	if _, err := a.finalizeSession(ctx, id, sess, "failed", closeReason, "session.closed", extra); err != nil && ctx != nil {
		ctx.Logger().Warn("persist unhealthy browser session", "session_id", id, "err", err.Error())
	}
	return computerUseFailure(errorCode, id, sess, action,
		"browser session is no longer usable",
		reopenSessionRecoverHint(sess),
		cause)
}

func canExecuteActionOnly(sess *session, action string) bool {
	if sess == nil || action == "screenshot" {
		return false
	}
	_, ok := sess.comp.(backends.ActionOnlyExecutor)
	return ok
}

func canExecuteBatchActionOnly(sess *session, action string) bool {
	if action == "scroll" {
		_, ok := sess.comp.(backends.ActionOnlyExecutor)
		return ok
	}
	return canExecuteActionOnly(sess, action)
}

func (a *App) toolComputerUseBatchLocked(ctx *sdk.AppCtx, id string, sess *session, args map[string]any) (any, error) {
	steps, err := batchStepArgs(args["steps"])
	if err != nil {
		return nil, computerUseFailure("invalid_batch", id, sess, "batch", err.Error(),
			"Pass 1-20 ordered click/double_click/scroll/wait/wait_for/wait_for_stable step objects.", err)
	}
	beforeURL := currentURL(sess.comp)
	beforeTabs := tabsFor(sess.comp)
	var downloadEvents backends.DownloadEventSource
	var downloadCursor uint64
	if source, supported := sess.comp.(backends.DownloadEventSource); supported {
		downloadEvents = source
		downloadCursor = source.DownloadEventCursor()
	}
	completed := make([]map[string]any, 0, len(steps))
	completedCount := 0
	batchTimedOut := false
	batchHadConsequence := false
	lastConsequenceStep := -1
	var mediaObservation *backends.MediaObservation
	for index, step := range steps {
		action := strings.TrimSpace(stringArg(step, "action"))
		switch action {
		case "click", "double_click":
			if err := validateClickTargetArgs(action, step); err != nil {
				return nil, computerUseFailure("invalid_batch_step", id, sess, "batch",
					fmt.Sprintf("step %d: %v", index+1, err), "Take a fresh screenshot and use a current label, selector, or explicit coordinate.", err)
			}
		case "wait_for", "wait_for_stable":
			if sess.backend == "service" {
				return nil, computerUseFailure("backend_not_supported", id, sess, "batch", action+" is unavailable on service backend", "Use a browser backend with DOM outcome signals.", nil)
			}
			if err := validateStableArgs(action, step); err != nil {
				return nil, computerUseFailure("invalid_batch_step", id, sess, "batch", fmt.Sprintf("step %d: %v", index+1, err), "Use declarative conditions for wait_for, or quiet_ms for wait_for_stable.", err)
			}
		case "scroll":
			if strings.TrimSpace(stringArg(step, "direction")) == "" {
				return nil, computerUseFailure("invalid_batch_step", id, sess, "batch",
					fmt.Sprintf("step %d: scroll requires direction", index+1), "Use up, down, left, or right.", nil)
			}
		case "wait":
			if duration := intArg(step, "duration"); duration < 0 || duration > 30000 {
				return nil, fmt.Errorf("step %d: duration must be milliseconds between 0 and 30000", index+1)
			}
		default:
			return nil, computerUseFailure("invalid_batch_step", id, sess, "batch",
				fmt.Sprintf("step %d uses unsupported action %q", index+1, action), "Use click, double_click, scroll, wait, wait_for, or wait_for_stable inside a batch.", nil)
		}
		conditions, conditionErr := waitConditionsArg(step["conditions"])
		if conditionErr != nil {
			return nil, computerUseFailure("invalid_batch_step", id, sess, "batch", fmt.Sprintf("step %d: %v", index+1, conditionErr), "Pass valid declarative wait_for conditions.", conditionErr)
		}
		conditions, conditionErr = hydrateWaitTargetConditions(sess, conditions)
		if conditionErr != nil {
			return nil, computerUseFailure("invalid_batch_step", id, sess, "batch", fmt.Sprintf("step %d: %v", index+1, conditionErr), "Use a current target_id from the latest semantic observation.", conditionErr)
		}

		act := backends.Action{
			Type: action, Label: intArg(step, "label"), Selector: stringArg(step, "selector"),
			Direction: stringArg(step, "direction"), Amount: intArg(step, "amount"),
			Duration: intArg(step, "duration"), QuietMS: intArg(step, "quiet_ms"), TimeoutMS: intArg(step, "timeout_ms"),
			Match: strings.TrimSpace(stringArg(step, "match")), Conditions: conditions,
			ExpectedText:       strings.TrimSpace(stringArg(step, "expected_text")),
			ExpectedEffect:     strings.TrimSpace(stringArg(step, "expected_effect")),
			ConfirmConsequence: strings.TrimSpace(stringArg(step, "confirm_consequence")),
			TargetID:           strings.TrimSpace(stringArg(step, "target_id")), SOMRevision: intArg(step, "som_revision"),
			ExpectedName: strings.TrimSpace(stringArg(step, "expected_name")), ExpectedRole: strings.TrimSpace(stringArg(step, "expected_role")),
			Presentation: sess.presentation,
		}
		if action == "click" || action == "double_click" {
			act.EnforceConsequence = true
			act.ClickResult = &backends.ClickResult{}
		}
		act.X, act.Y = coordinateArg(step)
		if (action == "click" || action == "double_click") && strings.TrimSpace(stringArg(step, "coordinate")) != "" {
			act.Label, act.Selector, act.GuardDangerousCoordinate = 0, "", true
		} else if action == "click" && strings.TrimSpace(act.Selector) != "" {
			act.Label = 0
		}
		if err := attachWorkflowConstraint(ctx, sess, &act); err != nil {
			return nil, computerUseFailure("workflow_constraint_rejected", id, sess, action, err.Error(), "Use the operator-authorized workflow; ordinary tool calls cannot broaden its constraint.", err)
		}
		if err := resolveStableActionTarget(sess, &act); err != nil {
			return nil, computerUseFailure("invalid_batch_step", id, sess, "batch",
				fmt.Sprintf("step %d: %v", index+1, err), "Take a fresh screenshot and rebuild the batch from current stable targets.", err)
		}
		if action == "scroll" {
			if regions := ambiguousScrollRegions(sess, act, step); regions != nil {
				return nil, ambiguousScrollFailure(id, sess, act.Direction, regions, completed, index+1)
			}
		}
		if (action == "click" || action == "double_click") && act.Selector == "" && act.Label > 0 && !hasSetOfMarkLabel(sess.comp, act.Label) {
			return nil, computerUseFailure("invalid_batch_step", id, sess, "batch",
				fmt.Sprintf("step %d: Set-of-Mark label %d is stale or absent", index+1, act.Label), "Take a fresh screenshot and rebuild the batch from current labels.", nil)
		}

		receipt, receiptErr := prepareInputReceipt(sess, step)
		if receiptErr != nil {
			return nil, failedInput(id, sess, action, api.BeforeInput(receiptErr), nil, completed, index+1)
		}
		var waitResult *backends.WaitResult
		if action == "wait_for" || action == "wait_for_stable" {
			observed, waitErr := executeSemanticWait(sess, act)
			waitResult = &observed
			err = waitErr
		} else if canExecuteBatchActionOnly(sess, action) {
			err = sess.comp.(backends.ActionOnlyExecutor).ExecuteAction(act)
		} else {
			_, err = sess.comp.Execute(act)
		}
		if err != nil {
			var consequenceErr *clickguard.ConsequenceError
			if errors.As(err, &consequenceErr) {
				out := a.consequenceRejectionPayload(ctx, id, sess, act, consequenceErr)
				out["batch_step"] = index + 1
				out["completed_steps"] = len(completed)
				out["steps"] = completed
				emitEvent(ctx, "session.action", out)
				return out, nil
			}
			if navigationMayWrite(action) {
				return nil, failedInput(id, sess, action, err, receipt, completed, index+1)
			}
			return nil, computerUseFailure("batch_step_failed", id, sess, "batch",
				fmt.Sprintf("step %d (%s) failed after %d completed steps: %v", index+1, action, len(completed), err),
				"No later steps were executed. Take a fresh screenshot and inspect the live target state before retrying.", err)
		}
		markSemanticSnapshotDirty(sess, action)
		stepResult := map[string]any{"index": index + 1, "action": action, "status": "completed"}
		if waitResult != nil {
			mergeWaitResultPayload(stepResult, *waitResult)
			highlightMediaDespiteUnmatchedText(stepResult, act, waitResult)
			if waitResult.Media != nil {
				mediaObservation = waitResult.Media
			}
			if waitResult.TimedOut {
				stepResult["status"] = "timed_out"
				batchTimedOut = true
			}
		}
		if action == "scroll" {
			mergeScrollResultPayload(stepResult, scrollResultFor(sess.comp))
		}
		mergeClickResultPayload(stepResult, act)
		completed = append(completed, stepResult)
		if act.ClickResult != nil && act.ClickResult.Dangerous {
			batchHadConsequence = true
			lastConsequenceStep = len(completed) - 1
		}
		if action == "wait_for" && lastConsequenceStep >= 0 && waitResult != nil {
			consequenceStep := completed[lastConsequenceStep]
			verified := waitResult.Matched && !waitResult.TimedOut
			consequenceStep["outcome_verified"] = verified
			if verified {
				consequenceStep["outcome_status"] = "verified"
			} else {
				consequenceStep["outcome_status"] = "not_observed"
				consequenceStep["critical"] = true
				consequenceStep["do_not_repeat_action"] = true
			}
			lastConsequenceStep = -1
		}
		if batchTimedOut {
			break
		}
		completedCount++
	}

	tabEvent := autoFollowNewTab(sess.comp, beforeTabs)
	observation := observationArg(args, "batch")
	if batchHadConsequence && observation == "none" {
		observation = "som_delta"
	}
	var shot []byte
	var delta map[string]any
	if observation != "none" {
		observeAnnotate := observation == "som_delta" || annotateArg(args, true)
		shot, err = observeBrowser(sess.comp, observation, observeAnnotate)
		if err != nil {
			return nil, computerUseFailure("backend_error", id, sess, "batch", "batch completed but final observation failed", "Call action=screenshot to retrieve the latest frame.", err)
		}
		if observeAnnotate {
			delta = setOfMarkDelta(sess)
		}
		if observedMedia, observeMediaErr := mediaObservationFor(sess.comp); observeMediaErr == nil && observedMedia != nil {
			mediaObservation = observedMedia
		}
	}
	a.recordSessionNavigation(ctx, id, sess)
	afterURL := currentURL(sess.comp)
	out := map[string]any{
		"session_id": id, "current_url": afterURL, "text": "Success: batch completed.",
		"steps": completed, "completed_steps": completedCount,
		"screenshot_url": a.sessionResourceURL(ctx, id, "screenshot"),
	}
	if batchTimedOut {
		out["timed_out"] = true
		out["text"] = "Batch stopped at a timed-out wait. Earlier completed steps were not rolled back; no later steps were executed."
	}
	if observation == "screenshot" {
		mime := imageMIME(shot)
		out["screenshot"] = binaryEnvelope(shot, mime)
		out["mime_type"] = mime
		if !batchTimedOut {
			out["text"] = "Success: batch completed. One final screenshot attached."
		}
	}
	if delta != nil {
		out["som_delta"] = delta
		if added, ok := delta["added"]; ok {
			out["revealed_targets"] = added
		}
		out["scroll_regions"] = scrollRegionsFor(sess.comp)
		if targets := safetySetOfMarkFor(sess.comp); len(targets) > 0 {
			out["safety_targets"] = targets
		}
		if boolArgDefault(args, "include_som", false) {
			out["som"] = setOfMarkFor(sess.comp)
		}
	}
	mergeNavigationDelta(out, "batch", beforeURL, afterURL, "")
	mergeMediaObservationPayload(out, mediaObservation)
	mergeTabFollowPayload(out, tabEvent)
	var downloadsStarted []backends.Download
	if downloadEvents != nil {
		downloadsStarted = downloadEvents.DownloadsStartedSince(downloadCursor)
	}
	mergeDownloadsStartedPayload(out, downloadsStarted)
	eventPayload := map[string]any{"session_id": id, "action": "batch", "completed_steps": completedCount, "timed_out": batchTimedOut, "current_url": afterURL}
	mergeDownloadsStartedPayload(eventPayload, downloadsStarted)
	emitEvent(ctx, "session.action", eventPayload)
	return compactComputerObservation(out, args), nil
}

func batchStepArgs(raw any) ([]map[string]any, error) {
	if typed, ok := raw.([]map[string]any); ok {
		if len(typed) == 0 || len(typed) > 20 {
			return nil, fmt.Errorf("steps must contain between 1 and 20 objects")
		}
		return typed, nil
	}
	items, ok := raw.([]any)
	if !ok || len(items) == 0 || len(items) > 20 {
		return nil, fmt.Errorf("steps must contain between 1 and 20 objects")
	}
	out := make([]map[string]any, 0, len(items))
	for i, item := range items {
		step, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("step %d must be an object", i+1)
		}
		out = append(out, step)
	}
	return out, nil
}

func (a *App) toolBrowserClose(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	if err := a.authorizeSessionProject(ctx, stringArg(args, "session_id")); err != nil {
		return nil, err
	}
	id := stringArg(args, "session_id")
	if id == "" {
		return nil, fmt.Errorf("session_id required")
	}
	sess, ok := a.reg.remove(id)
	if !ok {
		out := map[string]any{
			"closed":     false,
			"session_id": id,
			"view":       a.browserViewReference(id),
		}
		if ctx != nil && ctx.AppDB() != nil {
			row, err := dbGetSessionMetadata(ctx.AppDB(), id)
			switch {
			case err == nil && row.Status != "active":
				out["already_closed"] = row.Status != "cleanup_pending"
				out["cleanup_pending"] = row.Status == "cleanup_pending"
				out["status"] = row.Status
				out["recording_status"] = row.RecordingStatus
				if usage := sessionUsageFromRow(row); usage != nil {
					out["usage"] = usage
				}
			case err != nil && !errors.Is(err, sql.ErrNoRows):
				return nil, err
			}
		}
		return out, nil
	}
	sess.actionMu.Lock()
	defer sess.actionMu.Unlock()
	row, err := a.finalizeSession(ctx, id, sess, "closed", "explicit_close", "session.closed")
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"closed":           true,
		"session_id":       id,
		"status":           row.Status,
		"recording_status": row.RecordingStatus,
		"view":             a.browserViewReference(id),
	}
	if usage := sessionUsageFromRow(row); usage != nil {
		out["usage"] = usage
	}
	return out, nil
}

type tabFollowResult struct {
	Switched   bool
	NewTabs    []backends.TabInfo
	AfterCount int
}

func autoFollowNewTab(comp backends.Computer, before []backends.TabInfo) tabFollowResult {
	tc, ok := comp.(backends.TabController)
	if !ok {
		return tabFollowResult{}
	}
	after, err := tc.ListTabs()
	if err != nil {
		return tabFollowResult{}
	}
	newTabs := newTabsSince(before, after)
	result := tabFollowResult{NewTabs: newTabs, AfterCount: len(after)}
	if len(newTabs) != 1 {
		return result
	}
	if err := tc.SwitchTab(newTabs[0].ID); err != nil {
		return result
	}
	result.Switched = true
	return result
}

func newTabsSince(before, after []backends.TabInfo) []backends.TabInfo {
	seen := map[string]bool{}
	for _, tab := range before {
		if tab.ID != "" {
			seen[tab.ID] = true
		}
	}
	out := make([]backends.TabInfo, 0)
	for _, tab := range after {
		if tab.ID == "" || seen[tab.ID] {
			continue
		}
		out = append(out, tab)
	}
	return out
}

func mergeTabFollowPayload(payload map[string]any, result tabFollowResult) {
	if len(result.NewTabs) > 0 {
		payload["new_tabs"] = result.NewTabs
		payload["tab_count"] = result.AfterCount
	}
	if result.Switched {
		payload["switched_tab"] = true
	}
}

func mergeDownloadsStartedPayload(payload map[string]any, started []backends.Download) {
	if len(started) == 0 {
		return
	}
	compact := make([]map[string]any, 0, len(started))
	for _, download := range started {
		item := map[string]any{
			"id":       download.ID,
			"filename": download.Filename,
			"status":   download.Status,
		}
		if download.MIMEType != "" {
			item["mime_type"] = download.MIMEType
		}
		compact = append(compact, item)
	}
	payload["downloads_started"] = compact
	payload["download_next_step"] = "Call browser_download(action=wait) for the download id; only a completed result may be exported with action=get."
}

func mergeNavigationDelta(payload map[string]any, action, beforeURL, afterURL, requestedURL string) {
	changed := navigationURLChanged(beforeURL, afterURL)
	if changed {
		payload["previous_url"] = beforeURL
		payload["url_changed"] = true
	}
	switch action {
	case "navigate":
		payload["navigation"] = "navigate"
		payload["requested_url"] = requestedURL
		if !changed {
			payload["url_changed"] = false
			if navigationURLsSameDocument(requestedURL, beforeURL) {
				payload["reloaded"] = true
			}
		}
	case "back":
		payload["navigation"] = "back"
		payload["previous_url"] = beforeURL
		payload["url_changed"] = changed
	case "reload":
		payload["navigation"] = "reload"
		payload["reloaded"] = true
		payload["url_changed"] = changed
	}
}

func (a *App) toolBrowserDiagnostics(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	id := stringArg(args, "session_id")
	if id == "" {
		return nil, fmt.Errorf("session_id required")
	}
	if err := a.authorizeSessionProject(ctx, id); err != nil {
		return nil, err
	}
	sess, ok := a.reg.get(id)
	if !ok {
		return nil, fmt.Errorf("session %s not found", id)
	}
	since := intArg(args, "since")
	if since < 0 {
		return nil, fmt.Errorf("since must be a non-negative cursor")
	}
	if err := a.lockActiveSession(id, sess); err != nil {
		return nil, err
	}
	defer sess.actionMu.Unlock()
	reporter, ok := sess.comp.(backends.PageDiagnosticsReporter)
	if !ok || !sess.diagnostics {
		return map[string]any{"session_id": id, "enabled": false, "exceptions": []string{}, "console_errors": 0,
			"requests": []backends.PageRequestDiagnostic{}, "truncated": false, "cursor": 0,
			"text": "Diagnostics were not enabled for this session. Open a new session with diagnostics=true."}, nil
	}
	snap := reporter.PageDiagnostics(uint64(since), boolArgDefault(args, "clear", false))
	return map[string]any{
		"session_id":     id,
		"enabled":        true,
		"exceptions":     snap.Exceptions,
		"console_errors": snap.ConsoleErrors,
		"requests":       snap.Requests,
		"truncated":      snap.Truncated,
		"cursor":         snap.Cursor,
	}, nil
}

// computerUseReadElement answers read-only element queries (text, value,
// visibility) that wait_for can only answer as yes/no. It does not dispatch
// input, so it neither dirties the semantic snapshot nor records navigation.
func (a *App) computerUseReadElement(ctx *sdk.AppCtx, id string, sess *session, args map[string]any) (any, error) {
	const action = "read_element"
	reader, ok := sess.comp.(backends.ElementReader)
	if !ok {
		return nil, computerUseFailure("backend_not_supported", id, sess, action,
			fmt.Sprintf("backend %q does not support read_element", sess.backend),
			"Use local, Browserbase, Steel, or browser-engine for read_element, or use wait_for with a text condition.", nil)
	}
	selector := strings.TrimSpace(stringArg(args, "selector"))
	if selector == "" {
		return nil, computerUseFailure("invalid_target", id, sess, action,
			"read_element requires selector", "Pass action=read_element with a CSS selector.", nil)
	}
	all := boolArgDefault(args, "all", false)
	res, err := reader.ReadElement(selector, backends.ElementReadOptions{All: all, VisibleOnly: !boolArgDefault(args, "include_hidden", true)})
	if err != nil {
		if errors.Is(err, elementread.ErrInvalidSelector) {
			return nil, computerUseFailure("invalid_target", id, sess, action, err.Error(),
				"Pass a valid CSS selector.", err)
		}
		if isSessionUnhealthyError(err) {
			return nil, a.closeUnhealthySession(ctx, id, sess, action, err)
		}
		return nil, computerUseFailure("backend_error", id, sess, action, err.Error(),
			"Take a fresh screenshot, then retry read_element once.", err)
	}
	out := map[string]any{
		"success":    true,
		"session_id": id,
		"action":     action,
		"selector":   res.Selector,
		"count":      res.Count,
		"found":      res.Count > 0,
		"visible":    false,
	}
	if url := currentURL(sess.comp); url != "" {
		out["current_url"] = url
	}
	if len(res.Elements) > 0 {
		first := res.Elements[0]
		out["tag"] = first.Tag
		out["text"] = first.Text
		out["visible"] = first.Visible
		if first.Value != nil {
			out["value"] = *first.Value
		}
		if first.ValueRedacted {
			out["value_redacted"] = true
		}
		if first.Redacted {
			out["redacted"] = true
		}
		if len(first.Attributes) > 0 {
			out["attributes"] = first.Attributes
		}
		if first.Checked != nil {
			out["checked"] = *first.Checked
		}
		if first.Truncated {
			out["truncated"] = true
		}
	}
	if all {
		out["elements"] = res.Elements
		out["elements_truncated"] = res.Count > len(res.Elements)
	}
	return out, nil
}

func navigationURLChanged(beforeURL, afterURL string) bool {
	if strings.TrimSpace(beforeURL) == "" || strings.TrimSpace(afterURL) == "" {
		return false
	}
	return !navigationURLsEquivalent(beforeURL, afterURL)
}

func navigationURLsEquivalent(left, right string) bool {
	normalize := func(raw string) string {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil {
			return strings.TrimSpace(raw)
		}
		u.Scheme = strings.ToLower(u.Scheme)
		u.Host = strings.ToLower(u.Host)
		if (u.Scheme == "http" || u.Scheme == "https") && u.Path == "" {
			u.Path = "/"
		}
		return u.String()
	}
	return normalize(left) == normalize(right)
}

// navigationURLsSameDocument reports whether two URLs address the same
// document, ignoring the fragment. It is deliberately narrower in use than
// navigationURLsEquivalent: back/history still treat #a -> #b as a move.
func navigationURLsSameDocument(left, right string) bool {
	return navigationURLsEquivalent(stripURLFragment(left), stripURLFragment(right))
}

func stripURLFragment(raw string) string {
	raw = strings.TrimSpace(raw)
	if i := strings.IndexByte(raw, '#'); i >= 0 {
		return raw[:i]
	}
	return raw
}

func validToolNavigationURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

type selectResultReporter interface {
	LastSelectResult() *selectinput.Result
}

type checkedResultReporter interface {
	LastCheckedResult() *checkedinput.Result
}

type temporalResultReporter interface {
	LastTemporalResult() *temporalinput.Result
}

type textResultReporter interface {
	LastTextResult() *textinput.SetResult
}

func selectResultFor(comp backends.Computer) *selectinput.Result {
	reporter, ok := comp.(selectResultReporter)
	if !ok {
		return nil
	}
	return reporter.LastSelectResult()
}

func checkedResultFor(comp backends.Computer) *checkedinput.Result {
	reporter, ok := comp.(checkedResultReporter)
	if !ok {
		return nil
	}
	return reporter.LastCheckedResult()
}

func temporalResultFor(comp backends.Computer) *temporalinput.Result {
	reporter, ok := comp.(temporalResultReporter)
	if !ok {
		return nil
	}
	return reporter.LastTemporalResult()
}

func textResultFor(comp backends.Computer) *textinput.SetResult {
	reporter, ok := comp.(textResultReporter)
	if !ok {
		return nil
	}
	return reporter.LastTextResult()
}

func mergeSelectResultPayload(payload map[string]any, result *selectinput.Result) {
	if result == nil {
		return
	}
	payload["select_kind"] = result.Kind
	if result.ControlKind != "" {
		payload["select_control_kind"] = result.ControlKind
		payload["control_kind"] = result.ControlKind
	}
	payload["select_mode"] = result.Mode
	payload["select_multiple"] = result.Multiple
	if len(result.RequestedOptions) == 1 {
		payload["requested_option"] = result.RequestedOptions[0]
	} else if len(result.RequestedOptions) > 1 {
		payload["requested_options"] = result.RequestedOptions
	}
	if result.ControlText != "" {
		payload["select_control_text"] = result.ControlText
	}
	payload["previous_value"] = result.PreviousValue
	payload["current_value"] = result.CurrentValue
	payload["menu_open"] = result.MenuOpen
	payload["option_available"] = result.OptionAvailable
	payload["recoverable"] = result.Recoverable
	if len(result.Matched) > 0 {
		payload["select_matched"] = result.Matched
	}
	if len(result.Selected) > 0 {
		payload["select_selected"] = result.Selected
	}
	if len(result.Options) > 0 {
		payload["select_options"] = result.Options
		visible := make([]string, 0, len(result.Options))
		for _, option := range result.Options {
			if option.Visible {
				visible = append(visible, option.Text)
			}
		}
		payload["visible_options"] = visible
	}
	if result.ErrorCode != "" {
		payload["select_error_code"] = result.ErrorCode
	}
	if result.ErrorMessage != "" {
		payload["select_error"] = result.ErrorMessage
	}
}

func refreshSemanticObservation(sess *session) (map[string]any, error) {
	if sess == nil || sess.comp == nil {
		return nil, errors.New("browser session is unavailable")
	}
	if err := refreshSemantics(sess.comp); err != nil {
		return nil, err
	}
	return setOfMarkDelta(sess), nil
}

func mergeSemanticObservationPayload(payload map[string]any, sess *session, delta map[string]any) {
	if payload == nil || sess == nil || delta == nil {
		return
	}
	payload["som_delta"] = delta
	payload["som_revision"] = sess.somRevision
	payload["scroll_regions"] = scrollRegionsFor(sess.comp)
	if added, ok := delta["added"]; ok {
		payload["revealed_targets"] = added
	}
	mergeRenderedControlValues(payload, delta)
}

func mergeRenderedControlValues(payload map[string]any, delta map[string]any) {
	if payload == nil || delta == nil {
		return
	}
	changed, ok := delta["changed"].([]backends.SetOfMarkTarget)
	if !ok {
		return
	}
	values := make([]map[string]any, 0)
	for _, target := range changed {
		if target.CurrentValue == nil {
			continue
		}
		values = append(values, map[string]any{
			"target_id": target.ID, "accessible_name": firstNonEmpty(target.AccessibleName, target.Text),
			"role": target.Role, "value": *target.CurrentValue,
		})
	}
	if len(values) == 0 {
		return
	}
	payload["rendered_values"] = values
	if len(values) == 1 {
		payload["rendered_value"] = values[0]["value"]
	}
}

func mergeCheckedResultPayload(payload map[string]any, result *checkedinput.Result) {
	if result == nil {
		return
	}
	payload["checked_kind"] = result.Kind
	payload["checked"] = result.Checked
	payload["checked_previous"] = result.PreviousChecked
	payload["checked_changed"] = result.Changed
	payload["target_id"] = result.TargetID
	payload["accessible_name"] = result.AccessibleName
	payload["verified"] = result.Verified
	payload["action_dispatched"] = result.ActionDispatched
	payload["do_not_repeat_action"] = result.ActionDispatched
	if result.Selector != "" {
		payload["checked_selector"] = result.Selector
	}
	if result.Role != "" {
		payload["checked_role"] = result.Role
	}
	if result.Label != "" {
		payload["checked_label"] = result.Label
	}
}

func mergeTemporalResultPayload(payload map[string]any, result *temporalinput.Result) {
	if result == nil {
		return
	}
	payload["temporal_kind"] = result.Kind
	payload["temporal_value"] = result.Value
	payload["temporal_previous_value"] = result.PreviousValue
	payload["temporal_changed"] = result.Changed
	payload["temporal_requested_value"] = result.RequestedValue
	payload["temporal_normalized_value"] = result.NormalizedValue
	payload["temporal_actual_value"] = result.ActualValue
	payload["previous_value"] = result.PreviousValue
	payload["current_value"] = result.ActualValue
	payload["rendered_value"] = result.ActualValue
	payload["temporal_verified"] = result.Verified
	payload["temporal_date_like"] = result.DateLike
	payload["temporal_validity"] = result.Validity
	if result.Placeholder != "" {
		payload["temporal_placeholder"] = result.Placeholder
	}
	if result.Pattern != "" {
		payload["temporal_pattern"] = result.Pattern
	}
	if result.FormatHint != "" {
		payload["temporal_format_hint"] = result.FormatHint
	}
	if result.Strategy != "" {
		payload["temporal_strategy"] = result.Strategy
	}
	if result.ErrorCode != "" {
		payload["temporal_error_code"] = result.ErrorCode
	}
	if result.ErrorMessage != "" {
		payload["temporal_error"] = result.ErrorMessage
	}
	if result.Selector != "" {
		payload["temporal_selector"] = result.Selector
	}
	if result.Label != "" {
		payload["temporal_label"] = result.Label
	}
	if result.InputType != "" {
		payload["temporal_input_type"] = result.InputType
	}
	if len(result.RecoveryTargets) > 0 {
		payload["temporal_recovery_targets"] = result.RecoveryTargets
	}
}

func mergeTemporalRecoveryPayload(payload map[string]any, result *temporalinput.Result, comp backends.Computer) {
	if payload == nil || result == nil || len(result.RecoveryTargets) == 0 {
		return
	}
	all := setOfMarkFor(comp)
	matched := make([]backends.SetOfMarkTarget, 0, len(result.RecoveryTargets))
	seen := map[string]bool{}
	for _, recovery := range result.RecoveryTargets {
		for _, target := range all {
			actual := firstNonEmpty(target.AccessibleName, target.Text)
			if !strings.EqualFold(strings.TrimSpace(actual), strings.TrimSpace(recovery.Name)) {
				continue
			}
			if recovery.Role != "" && target.Role != "" && !strings.EqualFold(recovery.Role, target.Role) {
				continue
			}
			if !seen[target.ID] {
				resolved := target
				if resolved.Role == "" {
					resolved.Role = recovery.Role
				}
				matched = append(matched, resolved)
				seen[target.ID] = true
			}
		}
	}
	if len(matched) > 0 {
		payload["recovery_targets"] = matched
		payload["next_step"] = "Use a current recovery_targets target_id with action=click and its exact accessible_name, then choose the desired semantic date gridcell."
	}
}

func mergeTextResultPayload(payload map[string]any, result *textinput.SetResult) {
	if result == nil {
		return
	}
	payload["text_kind"] = result.Kind
	payload["text_value"] = result.Value
	payload["text_previous_value"] = result.PreviousValue
	payload["text_changed"] = result.Changed
	payload["text_mode"] = result.Mode
	payload["text_newline_mode"] = result.NewlineMode
	payload["text_rendered"] = result.RenderedText
	payload["text_paragraphs"] = result.Paragraphs
	payload["text_verified"] = result.Verified
	payload["text_verification"] = result.Verification
	if result.Selector != "" {
		payload["text_selector"] = result.Selector
	}
	if result.Label != "" {
		payload["text_label"] = result.Label
	}
	if result.InputType != "" {
		payload["text_input_type"] = result.InputType
	}
}

func mergeScrollResultPayload(payload map[string]any, result *backends.ScrollResult) {
	if result == nil {
		return
	}
	payload["scroll"] = result
	payload["scroll_moved"] = result.Moved
	payload["scroll_wrong_target"] = result.WrongTarget
	payload["scroll_actual_target_id"] = result.ActualTargetID
	payload["scroll_requested_target_id"] = result.RequestedTargetID
	payload["scroll_actual_target_name"] = result.ActualTargetName
	payload["scroll_requested_target_name"] = result.RequestedTargetName
}

func mergeClickResultPayload(payload map[string]any, act backends.Action) {
	if payload == nil || act.ClickResult == nil || !act.ClickResult.Dangerous {
		return
	}
	payload["detected_effect"] = act.ClickResult.DetectedEffect
	payload["legacy_destructive_effect"] = act.ClickResult.LegacyEffect
	payload["expected_effect"] = clickguard.CanonicalEffect(act.ExpectedEffect)
	payload["consequence_confirmed"] = act.ClickResult.Confirmed
	payload["action_dispatched"] = act.ClickResult.ActionDispatched
	payload["outcome_verified"] = false
	payload["outcome_status"] = "semantic_observation_returned"
	payload["do_not_repeat_action"] = true
	if act.ClickResult.TargetName != "" {
		payload["target_name"] = act.ClickResult.TargetName
	}
	if act.ClickResult.TargetRole != "" {
		payload["target_role"] = act.ClickResult.TargetRole
	}
}

func (a *App) consequenceRejectionPayload(ctx *sdk.AppCtx, id string, sess *session, act backends.Action, rejection *clickguard.ConsequenceError) map[string]any {
	out := map[string]any{
		"session_id": id, "success": false, "failed": true, "status": "rejected",
		"action":           act.Type,
		"action_completed": false, "action_dispatched": false, "error_code": rejection.Code,
		"detected_effect":       rejection.DetectedEffect,
		"expected_effect":       rejection.ExpectedEffect,
		"confirm_consequence":   rejection.ConfirmConsequence,
		"consequence_confirmed": false,
		"current_url":           currentURL(sess.comp),
		"screenshot_url":        a.sessionResourceURL(ctx, id, "screenshot"),
		"text":                  rejection.Error(),
	}
	if rejection.Target.AccessibleName != "" {
		out["actual_accessible_name"] = rejection.Target.AccessibleName
	} else if rejection.Target.Text != "" {
		out["actual_accessible_name"] = rejection.Target.Text
	}
	if rejection.Target.Role != "" {
		out["target_role"] = rejection.Target.Role
	}
	if rejection.WorkflowID != "" {
		out["workflow_id"], out["allowed_effect"], out["scheduled_at"] = rejection.WorkflowID, rejection.AllowedEffect, rejection.ScheduledAt
		out["next_step"] = "Keep the authorized resource, scheduled date, time and timezone. Configure scheduling and use its Schedule control. Ordinary click arguments cannot broaden this operator-owned workflow."
	} else if rejection.Code == "semantic_intent_mismatch" {
		out["next_step"] = "Do not retry this target. Take a fresh semantic screenshot and choose a control whose detected consequence matches the intended operation, or stop."
	} else {
		out["next_step"] = "Compare the detected consequence with the authorized task. If they differ, choose the matching operation or stop; never copy a confirmation merely to clear the rejection."
	}
	return out
}

func screenshotRecoveryFor(comp backends.Computer) *backends.ScreenshotRecoveryInfo {
	reporter, ok := comp.(backends.ScreenshotRecoveryReporter)
	if !ok {
		return nil
	}
	return reporter.LastScreenshotRecovery()
}

func setOfMarkFor(comp backends.Computer) []backends.SetOfMarkTarget {
	reporter, ok := comp.(backends.SetOfMarkReporter)
	if !ok {
		return nil
	}
	return reporter.LastSetOfMark()
}

func safetySetOfMarkFor(comp backends.Computer) []backends.SetOfMarkTarget {
	all := setOfMarkFor(comp)
	out := make([]backends.SetOfMarkTarget, 0, len(all))
	for _, target := range all {
		if target.Disabled || target.Loading || target.Dangerous {
			out = append(out, target)
		}
	}
	return out
}

func scrollReporterFor(comp backends.Computer) backends.ScrollReporter {
	reporter, _ := comp.(backends.ScrollReporter)
	return reporter
}

func scrollRegionsFor(comp backends.Computer) []backends.ScrollRegion {
	if reporter := scrollReporterFor(comp); reporter != nil {
		return reporter.ScrollRegions()
	}
	return nil
}

func scrollResultFor(comp backends.Computer) *backends.ScrollResult {
	if reporter := scrollReporterFor(comp); reporter != nil {
		return reporter.LastScrollResult()
	}
	return nil
}

func resolveStableActionTarget(sess *session, action *backends.Action) error {
	if sess == nil || action == nil {
		return nil
	}
	if action.SOMRevision > 0 && action.SOMRevision != sess.somRevision {
		return fmt.Errorf("target revision %d is stale; current revision is %d", action.SOMRevision, sess.somRevision)
	}
	if sess.somDirty && strings.HasPrefix(action.TargetID, "scroll_") {
		return fmt.Errorf("semantic snapshot is stale after a page-changing action; current labels and target ids must be refreshed")
	}
	if action.Type == "scroll" && strings.HasPrefix(action.TargetID, "scroll_") {
		for _, region := range scrollRegionsFor(sess.comp) {
			if region.ID != action.TargetID {
				continue
			}
			if action.ExpectedName != "" && !strings.EqualFold(strings.TrimSpace(action.ExpectedName), strings.TrimSpace(region.Name)) {
				return fmt.Errorf("expected target name %q but scroll region is %q", action.ExpectedName, region.Name)
			}
			if action.ExpectedRole != "" && !strings.EqualFold(strings.TrimSpace(action.ExpectedRole), strings.TrimSpace(region.Role)) {
				return fmt.Errorf("expected target role %q but scroll region is %q", action.ExpectedRole, region.Role)
			}
			return nil
		}
		return fmt.Errorf("scroll region %q is not present in the latest screenshot", action.TargetID)
	}
	if action.TargetID == "" && action.Label <= 0 {
		return nil
	}
	var target *backends.SetOfMarkTarget
	for _, candidate := range setOfMarkFor(sess.comp) {
		if (action.TargetID != "" && candidate.ID == action.TargetID) || (action.TargetID == "" && candidate.Label == action.Label) {
			copy := candidate
			target = &copy
			break
		}
	}
	if target == nil {
		if action.TargetID != "" {
			return fmt.Errorf("target_id %q is not present in the latest screenshot", action.TargetID)
		}
		return nil
	}
	if sess.somDirty {
		return fmt.Errorf("semantic snapshot is stale after a page-changing action; current labels and target ids must be refreshed")
	}
	if action.ExpectedName != "" {
		actual := firstNonEmpty(target.AccessibleName, target.Text)
		if !strings.EqualFold(strings.TrimSpace(action.ExpectedName), strings.TrimSpace(actual)) {
			return &stableTargetMismatchError{Field: "name", Provided: action.ExpectedName, Actual: actual, Target: *target}
		}
	}
	if action.ExpectedRole != "" && !strings.EqualFold(strings.TrimSpace(action.ExpectedRole), strings.TrimSpace(target.Role)) {
		return &stableTargetMismatchError{Field: "role", Provided: action.ExpectedRole, Actual: target.Role, Target: *target}
	}
	if action.ExpectedRole == "" {
		action.ExpectedRole = target.Role
	}
	action.Label = target.Label
	if action.Type == "scroll" {
		action.TargetID = ""
	} else {
		// Preserve the exact live element reference registered by the semantic
		// snapshot. The backend rejects it if a framework replaces the node.
		if strings.HasPrefix(target.ID, "som_") {
			action.TargetID = target.ID
		} else {
			// AX-only and cross-frame targets cannot expose a page-world element
			// reference; they retain the established label/coordinate guard.
			action.TargetID = ""
		}
	}
	return nil
}

type stableTargetMismatchError struct {
	Field    string
	Provided string
	Actual   string
	Target   backends.SetOfMarkTarget
}

func (e *stableTargetMismatchError) Error() string {
	if e == nil {
		return "semantic target mismatch"
	}
	return fmt.Sprintf("expected target %s %q but current target is %q", e.Field, e.Provided, e.Actual)
}

// setOfMarkDelta returns only semantic/geometry changes since the previous
// annotated frame. Stable target IDs make this useful across spinner and
// re-render transitions without repeatedly sending the entire SoM payload.
func setOfMarkDelta(sess *session) map[string]any {
	current := setOfMarkFor(sess.comp)
	previous := sess.somPrevious
	next := make(map[string]backends.SetOfMarkTarget, len(current))
	added := make([]backends.SetOfMarkTarget, 0)
	changed := make([]backends.SetOfMarkTarget, 0)
	for _, target := range current {
		key := target.ID
		if key == "" {
			key = fmt.Sprintf("legacy_label_%d", target.Label)
		}
		next[key] = target
		old, ok := previous[key]
		if !ok {
			added = append(added, target)
		} else if !reflect.DeepEqual(old, target) {
			changed = append(changed, target)
		}
	}
	removed := make([]string, 0)
	for key := range previous {
		if _, ok := next[key]; !ok {
			removed = append(removed, key)
		}
	}
	sort.Strings(removed)
	sess.somPrevious = next
	sess.somRevision++
	sess.somDirty = false
	out := map[string]any{
		"revision": sess.somRevision,
		"added":    added,
		"changed":  changed,
		"removed":  removed,
	}
	if len(added) == 0 && len(changed) == 0 && len(removed) == 0 {
		out["unchanged"] = true
	}
	return out
}

func markSemanticSnapshotDirty(sess *session, action string) {
	if sess == nil {
		return
	}
	switch action {
	case "click", "double_click", "type", "key", "scroll", "wait", "wait_for", "wait_for_stable",
		"navigate", "back", "reload", "upload_file", "select_option", "set_checked", "set_text", "set_temporal":
		sess.somDirty = true
	}
}

func executeSemanticWait(sess *session, action backends.Action) (backends.WaitResult, error) {
	waiter, ok := sess.comp.(backends.StabilityWaiter)
	if !ok {
		return backends.WaitResult{}, fmt.Errorf("backend %q does not expose browser wait signals", sess.backend)
	}
	var result backends.WaitResult
	var err error
	if action.Type == "wait_for" {
		result, err = waiter.WaitForOutcome(action.Conditions, action.Match, action.QuietMS, action.TimeoutMS)
	} else {
		result, err = waiter.WaitForStable(action.QuietMS, action.TimeoutMS)
	}
	if err != nil {
		var timeoutErr *stability.TimeoutError
		if errors.As(err, &timeoutErr) {
			return timeoutErr.Result, nil
		}
	}
	return result, err
}

func mergeWaitResultPayload(payload map[string]any, result backends.WaitResult) {
	payload["stable"] = result.Stable
	payload["matched"] = result.Matched
	payload["timed_out"] = result.TimedOut
	payload["waited_ms"] = result.WaitedMS
	if result.Match != "" {
		payload["match"] = result.Match
	}
	if result.CurrentURL != "" {
		payload["observed_url"] = result.CurrentURL
	}
	if len(result.Conditions) > 0 {
		payload["conditions"] = result.Conditions
	}
	payload["loading_indicators"] = result.LoadingIndicators
	payload["inflight_requests"] = result.InflightRequests
	payload["loading_frames"] = result.LoadingFrames
	mergeMediaObservationPayload(payload, result.Media)
}

func mediaObservationFor(comp backends.Computer) (*backends.MediaObservation, error) {
	observer, ok := comp.(backends.MediaObserver)
	if !ok {
		return nil, nil
	}
	observation, err := observer.ObserveMedia()
	if err != nil {
		return nil, err
	}
	return &observation, nil
}

func mergeMediaObservationPayload(payload map[string]any, observation *backends.MediaObservation) {
	if observation == nil {
		return
	}
	payload["media_embed_status"] = firstNonEmpty(observation.EmbedStatus, "unknown")
	payload["media_player_visible"] = observation.PlayerVisible
	payload["media_iframe_visible"] = observation.IframeVisible
	payload["media_thumbnail_visible"] = observation.ThumbnailVisible
	payload["media_configuration_present"] = observation.ConfigurationPresent
	payload["draft_save_state"] = firstNonEmpty(observation.DraftSaveState, "unknown")
	if observation.ThumbnailURL != "" {
		payload["media_thumbnail_url"] = observation.ThumbnailURL
	}
	if observation.DurationText != "" {
		payload["media_duration_text"] = observation.DurationText
	}
	if observation.DurationSeconds > 0 {
		payload["media_duration_seconds"] = observation.DurationSeconds
	}
	if observation.ErrorText != "" {
		payload["media_error_text"] = observation.ErrorText
	}
	if observation.IframeSrc != "" {
		payload["media_iframe_src"] = observation.IframeSrc
	}
	if observation.Provider != "" {
		payload["media_provider"] = observation.Provider
	}
	if observation.DraftSaveText != "" {
		payload["draft_save_text"] = observation.DraftSaveText
	}
}

func highlightMediaDespiteUnmatchedText(payload map[string]any, action backends.Action, result *backends.WaitResult) {
	if result == nil || result.Media == nil || result.Media.EmbedStatus != "loaded" {
		return
	}
	for index, condition := range action.Conditions {
		if condition.Type != "text_present" {
			continue
		}
		matched := false
		for _, observed := range result.Conditions {
			if observed.Index == index {
				matched = observed.Matched
				break
			}
		}
		if !matched {
			payload["media_detected_despite_unmatched_text"] = true
			payload["observation_note"] = "The requested text was not observed, but a rendered media block is visible. Inspect media provider/source and screenshot before deciding whether the embed is correct."
			return
		}
	}
}

func observationArg(args map[string]any, action string) string {
	mode := strings.ToLower(strings.TrimSpace(stringArg(args, "observation")))
	if mode != "" {
		return mode
	}
	switch action {
	case "batch":
		return "screenshot"
	case "scroll", "wait_for", "wait_for_stable", "select_option", "set_checked", "set_text", "set_temporal":
		return "som_delta"
	default:
		return "none"
	}
}

func hydrateWaitTargetConditions(sess *session, conditions []backends.WaitCondition) ([]backends.WaitCondition, error) {
	if len(conditions) == 0 {
		return conditions, nil
	}
	targets := setOfMarkFor(sess.comp)
	for index := range conditions {
		condition := &conditions[index]
		if condition.Type != "target_present" && condition.Type != "target_absent" && condition.Type != "target_state" {
			continue
		}
		for _, target := range targets {
			if target.ID != condition.TargetID {
				continue
			}
			condition.Name = firstNonEmpty(target.AccessibleName, target.Text)
			condition.Role = target.Role
			break
		}
		if condition.Name == "" {
			return nil, fmt.Errorf("wait_for target_id %q is not present in the latest semantic snapshot", condition.TargetID)
		}
	}
	return conditions, nil
}

func hasSetOfMarkLabel(comp backends.Computer, label int) bool {
	if label <= 0 {
		return false
	}
	for _, target := range setOfMarkFor(comp) {
		if target.Label == label {
			return true
		}
	}
	return false
}

func mergeScreenshotRecoveryPayload(payload map[string]any, info *backends.ScreenshotRecoveryInfo) {
	if info == nil || !info.Recovered {
		return
	}
	payload["screenshot_recovered"] = true
	payload["screenshot_recovery"] = info.Strategy
	if info.PreviousTabID != "" {
		payload["screenshot_recovery_previous_tab_id"] = info.PreviousTabID
	}
	if info.ActiveTabID != "" {
		payload["screenshot_recovery_active_tab_id"] = info.ActiveTabID
	}
	if info.URL != "" {
		payload["screenshot_recovery_url"] = info.URL
	}
	if info.Cause != "" {
		payload["screenshot_recovery_cause"] = info.Cause
	}
}

// ─── Background reaper ─────────────────────────────────────────────

func (a *App) reaper(ctx *sdk.AppCtx) {
	t := time.NewTicker(reapInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.reconcileProviderCleanup(ctx)
			a.pruneSessionHistory(ctx)
			rows := a.reapIdleSessions(ctx, idleTTL)
			for _, row := range rows {
				reason := "idle_timeout"
				if row.ProviderExpired {
					reason = "provider_timeout"
				}
				ctx.Logger().Info("reaped browser session", "session_id", row.ID, "reason", reason, "idle_ttl", idleTTL.String())
			}
		}
	}
}

func (a *App) reapIdleSessions(ctx *sdk.AppCtx, ttl time.Duration) []reapedSession {
	rows := a.reg.reapIdleDetails(ttl)
	for _, row := range rows {
		reason := "idle_timeout"
		if row.ProviderExpired {
			reason = "provider_timeout"
		}
		row.sess.actionMu.Lock()
		_, err := a.finalizeSession(ctx, row.ID, row.sess, "reaped", reason, "session.reaped", map[string]any{
			"idle_seconds": int(row.Idle.Seconds()),
			"reap_reason":  reason,
		})
		row.sess.actionMu.Unlock()
		if err != nil && ctx != nil {
			ctx.Logger().Warn("persist reaped browser session", "session_id", row.ID, "err", err.Error())
		}
	}
	return rows
}

// ─── Helpers ───────────────────────────────────────────────────────

func emitEvent(ctx *sdk.AppCtx, topic string, data map[string]any) {
	if ctx == nil {
		return
	}
	ctx.Emit(topic, data)
}

func recordingSupported(backend string) bool {
	return backend == "browserbase" || backend == "steel"
}

func activeRecordingStatus(backend string) string {
	if recordingSupported(backend) {
		return "recording"
	}
	return "unsupported"
}

func sessionBackendID(s *session) string {
	if s == nil {
		return ""
	}
	if s.backendSessionID != "" {
		return s.backendSessionID
	}
	return backendSessionID(s.comp)
}

func sessionRecord(id string, s *session, status, closeReason string, closedAt *time.Time) *ComputerSession {
	now := time.Now().UTC()
	row := &ComputerSession{
		Target: targetFor(s.backend, s.comp), Capabilities: capabilitiesFor(s.backend, s.comp), ProjectID: s.projectID,
		ID:               id,
		Backend:          s.backend,
		BackendSessionID: sessionBackendID(s),
		AppContextID:     s.appContextID,
		ContextName:      s.contextName,
		InitialURL:       s.initialURL,
		CurrentURL:       currentURL(s.comp),
		Status:           status,
		CloseReason:      closeReason,
		RecordingStatus:  activeRecordingStatus(s.backend),
		OpenedAt:         s.openedAt.UTC().Format(time.RFC3339Nano),
		UpdatedAt:        now.Format(time.RFC3339Nano),
		ProxyMode:        s.proxy.Mode,
		ProxyProvider:    s.proxy.Provider,
		ProxyProfileID:   s.proxy.ProfileID,
		ProxyProfileName: s.proxy.ProfileName,
		ProxyCountry:     s.proxy.Country,
		ProxyStickyScope: s.proxy.StickyScope,
		Environment:      s.environment,
	}
	if s.comp != nil {
		display := s.comp.DisplaySize()
		row.Width = display.Width
		row.Height = display.Height
	}
	if closedAt != nil {
		value := closedAt.UTC().Format(time.RFC3339Nano)
		row.ClosedAt = &value
		if recordingSupported(s.backend) {
			row.RecordingStatus = "processing"
		}
	}
	return row
}

var sessionUsageLookupTimeout = 4 * time.Second

func collectSessionUsage(comp backends.Computer) (backends.SessionUsage, error) {
	reporter, ok := comp.(backends.SessionUsageReporter)
	if !ok {
		return backends.SessionUsage{Status: backends.SessionUsageUnsupported}, nil
	}
	usageCtx, cancel := context.WithTimeout(context.Background(), sessionUsageLookupTimeout)
	defer cancel()
	usage, err := reporter.SessionUsage(usageCtx)
	if err != nil {
		return backends.SessionUsage{Status: backends.SessionUsageUnavailable}, err
	}
	if usage.Status == "" {
		usage.Status = backends.SessionUsageReady
	}
	if usage.Status == backends.SessionUsageReady {
		if usage.ProxyBytes == nil {
			return backends.SessionUsage{Status: backends.SessionUsageUnavailable}, errors.New("session usage reporter returned ready without proxy bytes")
		}
		if usage.MeasuredAt.IsZero() {
			usage.MeasuredAt = time.Now().UTC()
		}
	}
	return usage, nil
}

func applySessionUsage(row *ComputerSession, usage backends.SessionUsage) {
	if row == nil {
		return
	}
	row.UsageStatus = usage.Status
	row.ProxyBytes = usage.ProxyBytes
	row.UsageMeasuredAt = nil
	if !usage.MeasuredAt.IsZero() {
		value := usage.MeasuredAt.UTC().Format(time.RFC3339Nano)
		row.UsageMeasuredAt = &value
	}
}

func sessionUsageFromRow(row *ComputerSession) *sessionUsageInfo {
	if row == nil || row.UsageStatus == "" {
		return nil
	}
	out := &sessionUsageInfo{Status: row.UsageStatus, ProxyBytes: row.ProxyBytes}
	if row.UsageMeasuredAt != nil {
		out.MeasuredAt = *row.UsageMeasuredAt
	}
	return out
}

func (a *App) finalizeSession(ctx *sdk.AppCtx, id string, s *session, status, closeReason, event string, extras ...map[string]any) (*ComputerSession, error) {
	if s == nil {
		return nil, fmt.Errorf("session %s is unavailable", id)
	}
	a.providerCleanupMu.Lock()
	defer a.providerCleanupMu.Unlock()
	snapshotCtx, snapshotCancel := context.WithTimeout(context.Background(), 5*time.Second)
	unbind := func() {}
	if bound, ok := s.comp.(interface{ BindRequest(context.Context) func() }); ok {
		unbind = bound.BindRequest(snapshotCtx)
	}
	payload := a.sessionEventPayload(id, s)
	active := sessionRecord(id, s, "active", "", nil)
	if !s.extractionOnly {
		if shot, err := screenshotWithOptions(s.comp, false); err == nil && len(shot) > 0 {
			active.FinalScreenshot = shot
			active.FinalScreenshotMIME = imageMIME(shot)
		} else if err != nil && ctx != nil {
			ctx.Logger().Warn("final browser screenshot failed", "session_id", id, "err", err.Error())
		}
	}
	snapshotCancel()
	unbind()
	var persistErr error
	if ctx == nil || ctx.AppDB() == nil {
		persistErr = errors.New("computer session history is unavailable")
	} else {
		persistErr = dbPutSession(ctx.AppDB(), active)
	}
	if ctx != nil && ctx.AppDB() != nil {
		_, err := ctx.AppDB().Exec(`UPDATE computer_provider_leases SET pending=1,terminal_status=? WHERE session_id=?`, status, id)
		persistErr = errors.Join(persistErr, err)
	}
	s.clearPreparedUpload()
	closeErr := s.comp.Close()
	if closeErr != nil {
		persistErr = errors.Join(persistErr, fmt.Errorf("cleanup_pending: %w", closeErr))
		status = "cleanup_pending"
	} else if ctx != nil && ctx.AppDB() != nil {
		_, err := ctx.AppDB().Exec(`UPDATE computer_provider_leases SET pending=0,terminal_status='released' WHERE session_id=?`, id)
		persistErr = errors.Join(persistErr, err)
	}
	usage, usageErr := collectSessionUsage(s.comp)
	if usageErr != nil && ctx != nil {
		ctx.Logger().Warn("browser session usage unavailable", "session_id", id, "backend", s.backend, "err", usageErr.Error())
	}
	closedAt := time.Now().UTC()
	row := *active
	row.Status = status
	row.CloseReason = closeReason
	row.UpdatedAt = closedAt.Format(time.RFC3339Nano)
	closedValue := closedAt.Format(time.RFC3339Nano)
	row.ClosedAt = &closedValue
	if recordingSupported(row.Backend) {
		row.RecordingStatus = "processing"
	} else {
		row.RecordingStatus = "unsupported"
	}
	applySessionUsage(&row, usage)
	if ctx != nil && ctx.AppDB() != nil {
		if err := dbPutSession(ctx.AppDB(), &row); err != nil {
			persistErr = errors.Join(persistErr, err)
		}
	}
	payload["status"] = row.Status
	payload["close_reason"] = row.CloseReason
	payload["recording_supported"] = recordingSupported(row.Backend)
	payload["recording_status"] = row.RecordingStatus
	payload["closed_at"] = closedValue
	if usageInfo := sessionUsageFromRow(&row); usageInfo != nil {
		payload["usage"] = usageInfo
	}
	for _, extra := range extras {
		for key, value := range extra {
			payload[key] = value
		}
	}
	emitEvent(ctx, event, payload)
	return &row, persistErr
}

func (a *App) sessionEventPayload(id string, s *session) map[string]any {
	info := a.sessionInfo(id, s)
	return map[string]any{
		"session_id":          info.SessionID,
		"backend_session_id":  info.BackendSessionID,
		"backend":             info.Backend,
		"presentation_mode":   info.PresentationMode,
		"status":              info.Status,
		"recording_supported": info.RecordingSupported,
		"recording_status":    info.RecordingStatus,
		"context_id":          info.ContextID,
		"app_context_id":      info.AppContextID,
		"context_name":        info.ContextName,
		"persist":             info.Persist,
		"timeout_seconds":     info.TimeoutSeconds,
		"provider_expires_at": info.ProviderExpiresAt,
		"current_url":         info.CurrentURL,
		"active_tab_id":       info.ActiveTabID,
		"tabs":                info.Tabs,
		"tab_count":           info.TabCount,
		"width":               info.Width,
		"height":              info.Height,
		"opened_at":           info.OpenedAt,
		"last_used_at":        info.LastUsedAt,
		"proxy":               info.Proxy,
	}
}

func (a *App) sessionActionPayload(id string, s *session, act backends.Action, args map[string]any) map[string]any {
	payload := a.sessionEventPayload(id, s)
	mergeWorkflowSummary(payload, act)
	payload["action"] = act.Type
	switch act.Type {
	case "click", "double_click":
		if act.Selector != "" {
			payload["selector"] = act.Selector
		}
		if act.Label > 0 {
			payload["label"] = act.Label
		}
		if hasCoordinateArg(args) {
			payload["coordinate"] = fmt.Sprintf("%d,%d", act.X, act.Y)
		}
	case "type":
		payload["text_length"] = len([]rune(act.Text))
	case "key":
		if act.Key != "" {
			payload["key"] = act.Key
		}
	case "scroll":
		if act.TargetID != "" {
			payload["target_id"] = act.TargetID
		}
		if act.Label > 0 {
			payload["label"] = act.Label
		}
		if act.ExpectedName != "" {
			payload["expected_name"] = act.ExpectedName
		}
		if act.ExpectedRole != "" {
			payload["expected_role"] = act.ExpectedRole
		}
		if act.Direction != "" {
			payload["direction"] = act.Direction
		}
		if act.Amount != 0 {
			payload["amount"] = act.Amount
		}
	case "wait":
		if act.Duration != 0 {
			payload["duration"] = act.Duration
		}
	case "upload_file":
		if act.Selector != "" {
			payload["selector"] = act.Selector
		}
		if act.Label > 0 {
			payload["label"] = act.Label
		}
		if hasCoordinateArg(args) {
			payload["coordinate"] = fmt.Sprintf("%d,%d", act.X, act.Y)
		}
	case "select_option":
		if act.Selector != "" {
			payload["selector"] = act.Selector
		}
		if act.Label > 0 {
			payload["label"] = act.Label
		}
		if hasCoordinateArg(args) {
			payload["coordinate"] = fmt.Sprintf("%d,%d", act.X, act.Y)
		}
		if act.Text != "" {
			payload["text"] = act.Text
		}
		if act.Value != "" {
			payload["value"] = act.Value
		}
		if len(act.Texts) > 0 {
			payload["texts"] = act.Texts
		}
		if len(act.Values) > 0 {
			payload["values"] = act.Values
		}
		if act.Mode != "" {
			payload["mode"] = act.Mode
		}
	case "set_checked":
		if act.Selector != "" {
			payload["selector"] = act.Selector
		}
		if act.Label > 0 {
			payload["label"] = act.Label
		}
		if hasCoordinateArg(args) {
			payload["coordinate"] = fmt.Sprintf("%d,%d", act.X, act.Y)
		}
		payload["checked_requested"] = act.Checked
	case "set_temporal":
		if act.Selector != "" {
			payload["selector"] = act.Selector
		}
		if act.Label > 0 {
			payload["label"] = act.Label
		}
		if hasCoordinateArg(args) {
			payload["coordinate"] = fmt.Sprintf("%d,%d", act.X, act.Y)
		}
		if act.Value != "" {
			payload["value"] = act.Value
		} else if act.Text != "" {
			payload["text"] = act.Text
		}
	case "set_text":
		if act.Selector != "" {
			payload["selector"] = act.Selector
		}
		if act.Label > 0 {
			payload["label"] = act.Label
		}
		if hasCoordinateArg(args) {
			payload["coordinate"] = fmt.Sprintf("%d,%d", act.X, act.Y)
		}
		if act.Text != "" {
			payload["text"] = act.Text
		} else if act.Value != "" {
			payload["value"] = act.Value
		}
		if act.Mode != "" {
			payload["mode"] = act.Mode
		}
		if act.NewlineMode != "" {
			payload["newline_mode"] = act.NewlineMode
		}
	case "screenshot":
		payload["annotate"] = annotateArg(args, true)
	}
	return payload
}

func reapedSessionEventPayload(row reapedSession) map[string]any {
	return map[string]any{
		"session_id":          row.ID,
		"backend_session_id":  row.BackendSessionID,
		"backend":             row.Backend,
		"context_id":          row.ContextID,
		"app_context_id":      row.AppContextID,
		"context_name":        row.ContextName,
		"persist":             row.Persist,
		"timeout_seconds":     row.TimeoutSeconds,
		"provider_expires_at": providerExpiresAt(row.OpenedAt, row.TimeoutSeconds),
		"current_url":         row.CurrentURL,
		"width":               row.Width,
		"height":              row.Height,
		"opened_at":           row.OpenedAt.UTC().Format(time.RFC3339),
		"last_used_at":        row.LastUsedAt.UTC().Format(time.RFC3339),
		"idle_seconds":        int(row.Idle.Seconds()),
		"proxy":               row.Proxy,
	}
}

func contextEventPayload(rec *ComputerContext) map[string]any {
	if rec == nil {
		return map[string]any{}
	}
	return map[string]any{
		"id":                  rec.ID,
		"name":                rec.Name,
		"backend":             rec.Backend,
		"provider_context_id": rec.ProviderContextID,
		"persist_default":     rec.PersistDefault,
		"auto_created":        rec.AutoCreated,
		"created_at":          rec.CreatedAt,
		"updated_at":          rec.UpdatedAt,
		"last_used_at":        rec.LastUsedAt,
	}
}

func providerExpiresAt(opened time.Time, timeoutSeconds int) string {
	if timeoutSeconds <= 0 {
		return ""
	}
	return opened.Add(time.Duration(timeoutSeconds) * time.Second).UTC().Format(time.RFC3339)
}

func settingsEventPayload(settings ComputerSettings) map[string]any {
	return map[string]any{
		"default_backend":          settings.DefaultBackend,
		"lock_backend":             settings.LockBackend,
		"default_proxy_mode":       settings.DefaultProxyMode,
		"default_proxy_profile_id": settings.DefaultProxyProfile,
		"lock_proxy_policy":        settings.LockProxyPolicy,
	}
}

func resolveContextListBackend(ctx *sdk.AppCtx, requested string) (string, error) {
	requested = strings.TrimSpace(strings.ToLower(requested))
	switch requested {
	case "", "all", "*":
		return "", nil
	case "default", "auto":
		settings, err := currentSettings(ctx)
		if err != nil {
			return "", err
		}
		if !isContextBackend(settings.DefaultBackend) {
			return "", nil
		}
		return settings.DefaultBackend, nil
	default:
		backend := normalizeBackend(requested)
		if !isContextBackend(backend) {
			return "", fmt.Errorf("backend %q does not support managed contexts", requested)
		}
		return backend, nil
	}
}

func contextBackends(rows []*ComputerContext) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, row := range rows {
		if row == nil || row.Backend == "" || seen[row.Backend] {
			continue
		}
		seen[row.Backend] = true
		out = append(out, row.Backend)
	}
	sort.Strings(out)
	return out
}

func newSessionID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "br_" + hex.EncodeToString(b[:])
}

func newContextID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "ctx_" + hex.EncodeToString(b[:])
}

func appDB(ctx *sdk.AppCtx) *sql.DB {
	if ctx == nil {
		return nil
	}
	return ctx.AppDB()
}

func currentSettings(ctx *sdk.AppCtx) (ComputerSettings, error) {
	db := appDB(ctx)
	if db == nil {
		return defaultComputerSettings(), nil
	}
	return dbGetSettings(db)
}

func normalizeBackend(backend string) string {
	if backend == "" {
		backend = "local"
	}
	return backend
}

func marshalMetadata(v any) (string, error) {
	if v == nil {
		return "{}", nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("metadata: %w", err)
	}
	if string(raw) == "null" {
		return "{}", nil
	}
	return string(raw), nil
}

func createProviderContext(ctx *sdk.AppCtx, backend string) (string, error) {
	switch backend {
	case "browserbase":
		return createBrowserbaseContext(ctx)
	case "local", "browser-engine":
		return newContextID(), nil
	case "steel":
		// Steel creates a profile id from the first session opened with
		// persistProfile=true. The app row is created now and updated
		// with that provider id after browser_session(open) returns.
		return "", nil
	default:
		return "", fmt.Errorf("backend %q does not support managed contexts", backend)
	}
}

func deleteProviderContext(ctx *sdk.AppCtx, backend, providerID string) error {
	switch backend {
	case "browserbase":
		return deleteBrowserbaseContext(ctx, providerID)
	case "local", "browser-engine", "steel":
		return fmt.Errorf("provider deletion is not implemented for backend %q; delete without delete_provider to unlink the app row", backend)
	default:
		return fmt.Errorf("backend %q does not support managed contexts", backend)
	}
}

func createBrowserbaseContext(ctx *sdk.AppCtx) (string, error) {
	fields := integrationFields(ctx, "browserbase")
	apiKey := firstNonEmpty(fields["api_key"], fields["BROWSERBASE_API_KEY"], os.Getenv("BROWSERBASE_API_KEY"))
	projectID := firstNonEmpty(fields["project_id"], fields["BROWSERBASE_PROJECT_ID"], os.Getenv("BROWSERBASE_PROJECT_ID"))
	if apiKey == "" {
		return "", fmt.Errorf("browserbase: api_key is required to create a context")
	}
	body := map[string]any{}
	if projectID != "" {
		body["projectId"] = projectID
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest("POST", "https://api.browserbase.com/v1/contexts", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-BB-API-Key", apiKey)
	resp, err := providerhttp.New(30 * time.Second).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("browserbase create context: HTTP %d: %s", resp.StatusCode, string(b))
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("browserbase create context decode: %w", err)
	}
	if out.ID == "" {
		return "", fmt.Errorf("browserbase create context: empty id")
	}
	return out.ID, nil
}

func deleteBrowserbaseContext(ctx *sdk.AppCtx, providerID string) error {
	fields := integrationFields(ctx, "browserbase")
	apiKey := firstNonEmpty(fields["api_key"], fields["BROWSERBASE_API_KEY"], os.Getenv("BROWSERBASE_API_KEY"))
	if apiKey == "" {
		return fmt.Errorf("browserbase: api_key is required to delete a context")
	}
	req, err := http.NewRequest("DELETE", "https://api.browserbase.com/v1/contexts/"+providerID, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-BB-API-Key", apiKey)
	resp, err := providerhttp.New(30 * time.Second).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 && resp.StatusCode != http.StatusNotFound {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("browserbase delete context: HTTP %d: %s", resp.StatusCode, string(b))
	}
	return nil
}

func backendConfig(ctx *sdk.AppCtx, args map[string]any, backend string, width, height int, environmentOptions backends.EnvironmentOptions) backends.Config {
	cfg := backends.Config{Type: backend, Width: width, Height: height, Timeout: effectiveSessionTimeout(backend, intArg(args, "timeout"))}
	switch backend {
	case "browserbase":
		fields := integrationFields(ctx, "browserbase")
		cfg.APIKey = firstNonEmpty(fields["api_key"], fields["BROWSERBASE_API_KEY"], os.Getenv("BROWSERBASE_API_KEY"))
		cfg.ProjectID = firstNonEmpty(fields["project_id"], fields["BROWSERBASE_PROJECT_ID"], os.Getenv("BROWSERBASE_PROJECT_ID"))
		cfg.KeepAlive = false
		cfg.Region = stringArg(args, "region")
		if boolArgDefault(args, "solve_captchas", false) {
			cfg.SolveCaptchas = true
		}
	case "steel":
		fields := integrationFields(ctx, "steel")
		cfg.APIKey = firstNonEmpty(fields["token"], fields["api_key"], fields["STEEL_API_KEY"], os.Getenv("STEEL_API_KEY"))
		cfg.ProxyURL = firstNonEmpty(stringArg(args, "proxy_url"), os.Getenv("STEEL_PROXY_URL"))
		cfg.UseProxy = boolArgDefault(args, "use_proxy", false)
		cfg.BlockAds = boolArgDefault(args, "block_ads", false)
		cfg.SolveCaptcha = boolArgDefault(args, "solve_captcha", false)
		cfg.Region = stringArg(args, "region")
		cfg.UserAgent = environmentOptions.UserAgent
	case "browser-engine":
		fields := integrationFields(ctx, "browser-engine")
		cfg.APIKey = firstNonEmpty(fields["BROWSER_API_KEY"], fields["api_key"], fields["token"], os.Getenv("BROWSER_API_KEY"), os.Getenv("NEXT_PUBLIC_BROWSER_API_KEY"))
		cfg.URL = firstNonEmpty(fields["BROWSER_API_URL"], fields["base_url"], os.Getenv("BROWSER_API_URL"))
		cfg.InitialURL = stringArg(args, "initial_url")
		cfg.UserAgent = environmentOptions.UserAgent
		cfg.ProxyEnabled = boolArgDefault(args, "proxy_enabled", false)
		cfg.ProxyCountry = stringArg(args, "proxy_country")
		cfg.BrowserProjectID = intArg(args, "browser_project_id")
	case "local":
		cfg.ProxyURL = firstNonEmpty(stringArg(args, "proxy_url"), os.Getenv("APTEVA_LOCAL_PROXY_URL"))
	case "service":
		cfg.URL = os.Getenv("APTEVA_BROWSER_SERVICE_URL")
	}
	return cfg
}

func usingProductionBackendFactory() bool {
	return reflect.ValueOf(newBackend).Pointer() == reflect.ValueOf(backends.New).Pointer()
}

func validateBackendConfigured(cfg backends.Config) error {
	switch cfg.Type {
	case "browserbase":
		if strings.TrimSpace(cfg.APIKey) == "" {
			return fmt.Errorf("backend_not_configured: browserbase api_key is required")
		}
	case "steel":
		if strings.TrimSpace(cfg.APIKey) == "" {
			return fmt.Errorf("backend_not_configured: steel api_key is required")
		}
	case "browser-engine":
		if strings.TrimSpace(cfg.APIKey) == "" {
			return fmt.Errorf("backend_not_configured: browser-engine api_key is required")
		}
	case "service":
		if strings.TrimSpace(cfg.URL) == "" {
			return fmt.Errorf("backend_not_configured: service backend_url is required")
		}
	case "local":
		if err := validateLocalChromeConfigured(); err != nil {
			return err
		}
	}
	return nil
}

func validateLocalChromeConfigured() error {
	if chromeBin := strings.TrimSpace(os.Getenv("CHROME_BIN")); chromeBin != "" {
		if _, err := os.Stat(chromeBin); err != nil {
			return fmt.Errorf("backend_not_configured: local Chrome binary %q is not available: %w", chromeBin, err)
		}
		return nil
	}
	candidates := []string{"google-chrome", "chromium-browser", "chromium", "chrome"}
	switch runtime.GOOS {
	case "darwin":
		candidates = append(candidates,
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		)
	case "windows":
		return nil
	}
	for _, candidate := range candidates {
		if strings.Contains(candidate, "/") {
			if _, err := os.Stat(candidate); err == nil {
				return nil
			}
			continue
		}
		if _, err := exec.LookPath(candidate); err == nil {
			return nil
		}
	}
	return fmt.Errorf("backend_not_configured: local Chrome is not installed or not in PATH; use browserbase or configure CHROME_BIN")
}

func providerAttachError(backend, providerSessionID string, err error) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "Invalid Session ID"),
		strings.Contains(msg, "TIMED_OUT"),
		strings.Contains(msg, "not RUNNING"),
		strings.Contains(msg, "not attachable"):
		return fmt.Errorf("provider_session_expired: %s provider session %s is not attachable; open a new browser session with context_id or context_name instead: %w", backend, providerSessionID, err)
	default:
		return fmt.Errorf("OpenSession: %w", err)
	}
}

func integrationFields(ctx *sdk.AppCtx, role string) map[string]string {
	if ctx == nil {
		return nil
	}
	b := ctx.IntegrationFor(role)
	if b == nil || b.ConnectionID == 0 {
		return nil
	}
	creds, err := ctx.PlatformAPI().GetConnectionCredentials(b.ConnectionID)
	if err != nil || creds == nil {
		if err != nil {
			ctx.Logger().Warn("integration credentials unavailable", "role", role, "err", err.Error())
		}
		return nil
	}
	return creds.Fields
}

func currentURL(c backends.Computer) string {
	if si, ok := c.(backends.SessionInfo); ok {
		return si.CurrentURL()
	}
	return ""
}

func backendSessionID(c backends.Computer) string {
	if si, ok := c.(backends.SessionInfo); ok {
		return si.SessionID()
	}
	return ""
}

func contextID(c backends.Computer) string {
	if ci, ok := c.(backends.ContextInfo); ok {
		return ci.ContextID()
	}
	return ""
}

// debugURL pulls the backend's debug URL via the anonymous interface
// each concrete backend (local Chrome, browserbase, steel,
// browserengine) implements. Returns "" if the backend doesn't
// expose one. Operators use this to attach DevTools / open the
// vendor's live viewer.
func debugURL(c backends.Computer) string {
	if dbg, ok := c.(interface{ DebugURL() string }); ok {
		return dbg.DebugURL()
	}
	return ""
}

func streamURL(c backends.Computer) string {
	if stream, ok := c.(interface{ StreamURL() string }); ok {
		return stream.StreamURL()
	}
	return ""
}

func activeTabTitle(c backends.Computer) string {
	activeID := activeTabID(c)
	for _, tab := range tabsFor(c) {
		if tab.ID == activeID || tab.Active {
			return tab.Title
		}
	}
	return ""
}

func (a *App) recordSessionNavigation(ctx *sdk.AppCtx, id string, sess *session) {
	if ctx == nil || ctx.AppDB() == nil || sess == nil || sess.comp == nil {
		return
	}
	if err := dbAppendNavigation(ctx.AppDB(), id, currentURL(sess.comp), activeTabTitle(sess.comp), time.Now()); err != nil {
		ctx.Logger().Warn("computer navigation history failed", "session_id", id, "err", err.Error())
	}
}

func tabsFor(c backends.Computer) []backends.TabInfo {
	tc, ok := c.(backends.TabController)
	if !ok {
		return nil
	}
	tabs, err := tc.ListTabs()
	if err != nil {
		return nil
	}
	return tabs
}

func activeTabID(c backends.Computer) string {
	if tc, ok := c.(backends.TabController); ok {
		return tc.ActiveTabID()
	}
	return ""
}

func stringArg(args map[string]any, k string) string {
	if v, ok := args[k].(string); ok {
		return v
	}
	return ""
}

func stringSliceArg(args map[string]any, k string) []string {
	switch v := args[k].(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s := strings.TrimSpace(fmt.Sprint(item)); s != "" || k == "values" {
				out = append(out, s)
			}
		}
		return out
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return nil
		}
		var parsed []string
		if strings.HasPrefix(s, "[") && json.Unmarshal([]byte(s), &parsed) == nil {
			return parsed
		}
		return []string{s}
	default:
		return nil
	}
}

func intArg(args map[string]any, k string) int {
	switch v := args[k].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		return n
	}
	return 0
}

func boolArgDefault(args map[string]any, k string, def bool) bool {
	if v, ok := boolArg(args, k); ok {
		return v
	}
	return def
}

func boolPtrArg(args map[string]any, k string) *bool {
	if v, ok := boolArg(args, k); ok {
		return &v
	}
	return nil
}

func annotateArg(args map[string]any, def bool) bool {
	if v, ok := boolArg(args, "annotate"); ok {
		return v
	}
	if v, ok := boolArg(args, "som"); ok {
		return v
	}
	return def
}

func boolArg(args map[string]any, k string) (bool, bool) {
	switch v := args[k].(type) {
	case bool:
		return v, true
	case string:
		switch strings.ToLower(strings.Trim(v, `"`)) {
		case "true", "1", "yes", "on":
			return true, true
		case "false", "0", "no", "off":
			return false, true
		}
	}
	return false, false
}

func coordinateArg(args map[string]any) (int, int) {
	if coord := strings.TrimSpace(stringArg(args, "coordinate")); coord != "" {
		parts := strings.Split(coord, ",")
		if len(parts) == 2 {
			x, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
			y, _ := strconv.Atoi(strings.TrimSpace(parts[1]))
			return x, y
		}
	}
	return intArg(args, "x"), intArg(args, "y")
}

func hasClickTargetArg(args map[string]any) bool {
	if strings.TrimSpace(stringArg(args, "target_id")) != "" {
		return true
	}
	if strings.TrimSpace(stringArg(args, "selector")) != "" {
		return true
	}
	if intArg(args, "label") > 0 {
		return true
	}
	return hasCoordinateArg(args)
}

func validateClickTargetArgs(action string, args map[string]any) error {
	if action != "click" && action != "double_click" {
		if strings.TrimSpace(stringArg(args, "expected_text")) != "" {
			return fmt.Errorf("expected_text is only valid for click or double_click")
		}
		if strings.TrimSpace(stringArg(args, "expected_effect")) != "" || strings.TrimSpace(stringArg(args, "confirm_consequence")) != "" {
			return fmt.Errorf("expected_effect and confirm_consequence are only valid for click or double_click")
		}
		return nil
	}
	expectedEffect := clickguard.CanonicalEffect(stringArg(args, "expected_effect"))
	confirmation := clickguard.CanonicalEffect(stringArg(args, "confirm_consequence"))
	if !validClickEffect(expectedEffect) {
		return fmt.Errorf("unsupported expected_effect %q", stringArg(args, "expected_effect"))
	}
	if !validClickEffect(confirmation) || (confirmation != "" && !clickguard.IsConsequentialEffect(confirmation)) {
		return fmt.Errorf("confirm_consequence must be an irreversible consequence class, got %q", stringArg(args, "confirm_consequence"))
	}
	if rawArgPresent(args, "label") && intArg(args, "label") <= 0 && strings.TrimSpace(stringArg(args, "target_id")) == "" && !(action == "click" && strings.TrimSpace(stringArg(args, "selector")) != "") {
		return fmt.Errorf("label=%d is not clickable; label must be a positive label from the latest screenshot", intArg(args, "label"))
	}
	if !hasClickTargetArg(args) {
		if action == "click" {
			return fmt.Errorf("click requires label or target_id from the latest screenshot, selector, or coordinate=\"x,y\" for targets without a badge")
		}
		return fmt.Errorf("double_click requires label=N from the latest screenshot, or coordinate=\"x,y\" for targets without a badge")
	}
	return nil
}

func validClickEffect(effect string) bool {
	switch effect {
	case "", "navigation_only", "open_configuration", "save_draft",
		"immediate_external_commit", "scheduled_external_commit", "message_send",
		"financial_action", "delete", "permission_change", "account_change":
		return true
	default:
		return false
	}
}

func validateStableArgs(action string, args map[string]any) error {
	conditions, err := waitConditionsArg(args["conditions"])
	if err != nil {
		return err
	}
	match := strings.ToLower(strings.TrimSpace(stringArg(args, "match")))
	if action != "wait_for_stable" && action != "wait_for" {
		if intArg(args, "quiet_ms") != 0 || intArg(args, "timeout_ms") != 0 || len(conditions) > 0 || match != "" {
			return fmt.Errorf("quiet_ms, timeout_ms, conditions, and match are only valid for wait_for or wait_for_stable")
		}
		return nil
	}
	if action == "wait_for" && len(conditions) == 0 {
		return fmt.Errorf("wait_for requires at least one condition")
	}
	if action == "wait_for_stable" && len(conditions) > 0 {
		return fmt.Errorf("conditions are only valid for wait_for")
	}
	if action == "wait_for_stable" && match != "" {
		return fmt.Errorf("match is only valid for wait_for")
	}
	if match != "" && match != "any" && match != "all" {
		return fmt.Errorf("match must be any or all")
	}
	quietMS := intArg(args, "quiet_ms")
	timeoutMS := intArg(args, "timeout_ms")
	if quietMS != 0 && (quietMS < 100 || quietMS > 10000) {
		return fmt.Errorf("quiet_ms must be between 100 and 10000")
	}
	if timeoutMS != 0 && (timeoutMS < 500 || timeoutMS > 30000) {
		return fmt.Errorf("timeout_ms must be between 500 and 30000")
	}
	if quietMS > 0 && timeoutMS > 0 && timeoutMS < quietMS {
		return fmt.Errorf("timeout_ms must be greater than or equal to quiet_ms")
	}
	return nil
}

func validateObservationArgs(action string, args map[string]any) error {
	raw, present := args["observation"]
	if !present || raw == nil || raw == "" {
		return nil
	} // legacy mechanically populated defaults
	if action == "screenshot" {
		return fmt.Errorf("observation is not valid for screenshot; omit it and use annotate/include_som directly")
	}
	text, ok := raw.(string)
	if !ok {
		return fmt.Errorf("observation must be a string: none, som_delta, or screenshot")
	}
	mode := strings.ToLower(strings.TrimSpace(text))
	if mode != "none" && mode != "som_delta" && mode != "screenshot" {
		return fmt.Errorf("observation must be none, som_delta, or screenshot")
	}
	return nil
}

func waitConditionsArg(raw any) ([]backends.WaitCondition, error) {
	if raw == nil {
		return nil, nil
	}
	if text, ok := raw.(string); ok {
		text = strings.TrimSpace(text)
		if text == "" {
			return nil, nil
		}
		var decoded []any
		if err := json.Unmarshal([]byte(text), &decoded); err != nil {
			return nil, fmt.Errorf("conditions must be an array of objects")
		}
		raw = decoded
	}
	items, ok := raw.([]any)
	if !ok {
		if typed, typedOK := raw.([]map[string]any); typedOK {
			items = make([]any, len(typed))
			for i := range typed {
				items[i] = typed[i]
			}
		} else {
			return nil, fmt.Errorf("conditions must be an array of objects")
		}
	}
	if len(items) == 0 {
		return nil, nil
	}
	if len(items) > 8 {
		return nil, fmt.Errorf("conditions must contain between 1 and 8 objects")
	}
	out := make([]backends.WaitCondition, 0, len(items))
	for index, item := range items {
		mapped, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("condition %d must be an object", index+1)
		}
		condition := backends.WaitCondition{
			Type: strings.ToLower(strings.TrimSpace(stringArg(mapped, "type"))), Value: strings.TrimSpace(stringArg(mapped, "value")),
			Selector: strings.TrimSpace(stringArg(mapped, "selector")), TargetID: strings.TrimSpace(stringArg(mapped, "target_id")),
			State: strings.ToLower(strings.TrimSpace(stringArg(mapped, "state"))),
			Op:    strings.ToLower(strings.TrimSpace(stringArg(mapped, "op"))),
		}
		condition.CaseSensitive, _ = boolArg(mapped, "case_sensitive")
		switch condition.Type {
		case "url_changed", "url_equals", "url_contains", "text_present", "text_absent":
			if condition.Value == "" {
				return nil, fmt.Errorf("condition %d type %s requires value", index+1, condition.Type)
			}
		case "selector_present", "selector_absent":
			if condition.Selector == "" {
				return nil, fmt.Errorf("condition %d type %s requires selector", index+1, condition.Type)
			}
		case "selector_text":
			if condition.Selector == "" {
				return nil, fmt.Errorf("condition %d type selector_text requires selector", index+1)
			}
			if condition.Op == "" {
				condition.Op = "equals"
			}
			if condition.Op != "equals" && condition.Op != "contains" {
				return nil, fmt.Errorf("condition %d type selector_text requires op=equals|contains", index+1)
			}
			if _, supplied := mapped["value"]; !supplied || (condition.Op == "contains" && condition.Value == "") {
				return nil, fmt.Errorf("condition %d type selector_text requires value", index+1)
			}
		case "target_present", "target_absent":
			if condition.TargetID == "" {
				return nil, fmt.Errorf("condition %d type %s requires target_id", index+1, condition.Type)
			}
		case "target_state":
			if condition.TargetID == "" {
				return nil, fmt.Errorf("condition %d type target_state requires target_id", index+1)
			}
			switch condition.State {
			case "ready", "loading", "enabled", "disabled", "checked", "unchecked":
			default:
				return nil, fmt.Errorf("condition %d type target_state requires state=ready|loading|enabled|disabled|checked|unchecked", index+1)
			}
		case "media_present", "media_error":
			// Media conditions intentionally carry no caller-provided selector or
			// provider assertion. They describe visible terminal evidence only.
		default:
			return nil, fmt.Errorf("condition %d has unsupported type %q", index+1, condition.Type)
		}
		out = append(out, condition)
	}
	return out, nil
}

func validateSelectOptionArgs(action string, args map[string]any) error {
	if action != "select_option" {
		return nil
	}
	if strings.TrimSpace(stringArg(args, "selector")) == "" && strings.TrimSpace(stringArg(args, "target_id")) == "" && intArg(args, "label") <= 0 && !hasCoordinateArg(args) {
		return fmt.Errorf("select_option requires label=N, selector, or coordinate=\"x,y\"")
	}
	if strings.TrimSpace(stringArg(args, "text")) == "" &&
		!rawArgPresent(args, "value") &&
		len(stringSliceArg(args, "texts")) == 0 &&
		len(stringSliceArg(args, "values")) == 0 {
		return fmt.Errorf("select_option requires text/texts or value/values")
	}
	return nil
}

func validateSetCheckedArgs(action string, args map[string]any) error {
	if action != "set_checked" {
		return nil
	}
	if strings.TrimSpace(stringArg(args, "selector")) == "" && strings.TrimSpace(stringArg(args, "target_id")) == "" && intArg(args, "label") <= 0 && !hasCoordinateArg(args) {
		return fmt.Errorf("set_checked requires label=N, selector, or coordinate=\"x,y\"")
	}
	if rawArgPresent(args, "label") && intArg(args, "label") <= 0 {
		return fmt.Errorf("label=%d is not valid; label must be a positive label from the latest screenshot", intArg(args, "label"))
	}
	if _, ok := boolArg(args, "checked"); !ok {
		return fmt.Errorf("set_checked requires checked=true or checked=false")
	}
	return nil
}

func validateSetTemporalArgs(action string, args map[string]any) error {
	if action != "set_temporal" {
		return nil
	}
	if strings.TrimSpace(stringArg(args, "selector")) == "" && strings.TrimSpace(stringArg(args, "target_id")) == "" && intArg(args, "label") <= 0 && !hasCoordinateArg(args) {
		return fmt.Errorf("set_temporal requires label=N, selector, or coordinate=\"x,y\"")
	}
	if rawArgPresent(args, "label") && intArg(args, "label") <= 0 {
		return fmt.Errorf("label=%d is not valid; label must be a positive label from the latest screenshot", intArg(args, "label"))
	}
	if strings.TrimSpace(stringArg(args, "value")) == "" && strings.TrimSpace(stringArg(args, "text")) == "" {
		return fmt.Errorf("set_temporal requires value")
	}
	return nil
}

func validateSetTextArgs(action string, args map[string]any) error {
	if action != "set_text" {
		return nil
	}
	if strings.TrimSpace(stringArg(args, "selector")) == "" && strings.TrimSpace(stringArg(args, "target_id")) == "" && intArg(args, "label") <= 0 && !hasCoordinateArg(args) {
		return fmt.Errorf("set_text requires label=N, selector, or coordinate=\"x,y\"")
	}
	if rawArgPresent(args, "label") && intArg(args, "label") <= 0 {
		return fmt.Errorf("label=%d is not valid; label must be a positive label from the latest screenshot", intArg(args, "label"))
	}
	if !rawArgPresent(args, "text") && !rawArgPresent(args, "value") {
		return fmt.Errorf("set_text requires text")
	}
	mode := strings.ToLower(strings.TrimSpace(stringArg(args, "mode")))
	if mode != "" && mode != "replace" && mode != "append" {
		return fmt.Errorf("set_text mode must be replace or append")
	}
	newlineMode := strings.ToLower(strings.TrimSpace(stringArg(args, "newline_mode")))
	if newlineMode != "" && newlineMode != "preserve" && newlineMode != "compact" {
		return fmt.Errorf("set_text newline_mode must be preserve or compact")
	}
	return nil
}

func hasCoordinateArg(args map[string]any) bool {
	if strings.TrimSpace(stringArg(args, "coordinate")) != "" {
		return true
	}
	if _, ok := args["x"]; ok {
		_, yOK := args["y"]
		return yOK
	}
	if _, ok := args["y"]; ok {
		_, xOK := args["x"]
		return xOK
	}
	return false
}

func rawArgPresent(args map[string]any, key string) bool {
	_, ok := args[key]
	return ok
}

func isSessionUnhealthyError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, api.ErrSessionExpired) {
		return true
	}
	msg := strings.ToLower(err.Error())
	unhealthy := []string{
		"context canceled",
		"target closed",
		"browser has disconnected",
		"websocket: close",
		"no active session",
	}
	for _, needle := range unhealthy {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

func isActionTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "action_timeout") ||
		strings.Contains(msg, "deadline exceeded") ||
		strings.Contains(msg, "timed out")
}

func computerUseFailure(code, id string, sess *session, action, message, recover string, cause error) error {
	if action == "upload_file" && (code == "invalid_target" || code == "stale_or_mismatched_target") {
		recover = "Upload was not dispatched. Call computer_use(action=\"screenshot\", include_som=true), then retry action=upload_file using the visible Browse/upload control's fresh label or target_id and som_revision, plus the original source_url/base64/file_path and filename. Optional expected_name/expected_role guard a label/target_id; omit expected_text, expected_effect, and confirm_consequence. Do not click Browse or reuse a broad selector such as button."
	}
	var uploadParts []string
	if action == "upload_file" && sess != nil && sess.failedUploadPhase != "" {
		dispatched := fileupload.Dispatched(sess.failedUploadPhase)
		uploadParts = []string{"upload_phase=" + sess.failedUploadPhase, "site_upload_dispatched=" + dispatched}
		switch dispatched {
		case "false":
			recover = "The file never reached the site. Inspect the upload control before retrying."
		case "unknown", "true":
			recover = "The file may already have reached the site (site_upload_dispatched=" + dispatched + "). Do not upload again blindly: " + recover + " Then check the site for an existing draft or uploaded file, and retry upload_file only if there is none."
		}
	}
	parts := []string{fmt.Sprintf("%s: %s", code, message)}
	parts = append(parts, uploadParts...)
	if id != "" {
		parts = append(parts, "session_id="+id)
	}
	if action != "" {
		parts = append(parts, "action="+action)
	}
	if sess != nil {
		if sess.backend != "" {
			parts = append(parts, "backend="+sess.backend)
		}
		if sess.appContextID != "" {
			parts = append(parts, "context_id="+sess.appContextID)
		}
		if sess.contextName != "" {
			parts = append(parts, fmt.Sprintf("context_name=%q", sess.contextName))
		}
	}
	if recover != "" {
		parts = append(parts, "recover="+recover)
	}
	if cause != nil {
		parts = append(parts, fmt.Sprintf("cause=%q", cause.Error()))
	}
	return errors.New(strings.Join(parts, "; "))
}

func reopenSessionRecoverHint(sess *session) string {
	if sess != nil {
		if sess.appContextID != "" {
			return fmt.Sprintf("Call browser_session(action=\"open\", context_id=\"%s\"), then take a fresh screenshot before retrying.", sess.appContextID)
		}
		if sess.contextName != "" {
			return fmt.Sprintf("Call browser_session(action=\"open\", context_name=\"%s\"), then take a fresh screenshot before retrying.", sess.contextName)
		}
	}
	return "Open a new browser_session using the same context_id or context_name, then take a fresh screenshot before retrying."
}

func uploadFileRecoverHint(args map[string]any) string {
	if strings.TrimSpace(stringArg(args, "source_url")) != "" {
		return "The Computer app could not fetch source_url. Use a globally reachable URL, retry if the URL is temporary, or pass base64/file_path instead."
	}
	return "Pass exactly one of source_url, base64, or file_path. For base64, also pass filename."
}

func prepareUploadFiles(args map[string]any) ([]string, map[string]any, func(), error) {
	filePath := strings.TrimSpace(stringArg(args, "file_path"))
	sourceURL := strings.TrimSpace(stringArg(args, "source_url"))
	b64 := strings.TrimSpace(stringArg(args, "base64"))
	sources := 0
	for _, s := range []string{filePath, sourceURL, b64} {
		if s != "" {
			sources++
		}
	}
	if sources != 1 {
		return nil, nil, func() {}, fmt.Errorf("upload_file requires exactly one of source_url, base64, or file_path")
	}
	if filePath != "" {
		info, err := os.Stat(filePath)
		if err != nil {
			return nil, nil, func() {}, fmt.Errorf("file_path: %w", err)
		}
		if info.IsDir() {
			return nil, nil, func() {}, fmt.Errorf("file_path %q is a directory", filePath)
		}
		return []string{filePath}, uploadFileMeta(filePath, info.Size(), stringArg(args, "mime_type"), "file_path"), func() {}, nil
	}
	if sourceURL != "" {
		return prepareUploadFileFromURL(sourceURL, args)
	}
	return prepareUploadFileFromBase64(b64, args)
}

func prepareUploadFileFromURL(rawURL string, args map[string]any) ([]string, map[string]any, func(), error) {
	return prepareUploadFileFromURLLimit(rawURL, args, maxUploadBytes, 45*time.Second)
}

func prepareUploadFileFromURLLimit(rawURL string, args map[string]any, limit int64, timeout time.Duration, stagingRoot ...string) ([]string, map[string]any, func(), error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, nil, func() {}, fmt.Errorf("source_url must be http or https")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	resp, err := fetchUploadSourceURL(ctx, rawURL)
	if err != nil {
		return nil, nil, func() {}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, func() {}, fmt.Errorf("source_url HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return nil, nil, func() {}, fmt.Errorf("source file exceeds browser transport limit of %d bytes; use an explicitly configured local browser for larger files", limit)
	}
	filename := firstNonEmpty(stringArg(args, "filename"), filenameFromContentDisposition(resp.Header.Get("Content-Disposition")), filepath.Base(u.Path), "upload.bin")
	filename = safeUploadFilename(filename)
	var tmpPath string
	var cleanup func()
	if len(stagingRoot) > 0 {
		tmpPath, cleanup, err = createUploadTempPathAt(stagingRoot[0], filename)
	} else {
		tmpPath, cleanup, err = createUploadTempPath(filename)
	}
	if err != nil {
		return nil, nil, func() {}, err
	}
	tmp, err := os.Create(tmpPath)
	if err != nil {
		cleanup()
		return nil, nil, func() {}, err
	}
	limited := io.LimitReader(resp.Body, limit+1)
	n, copyErr := io.Copy(tmp, limited)
	closeErr := tmp.Close()
	if copyErr != nil {
		cleanup()
		return nil, nil, func() {}, copyErr
	}
	if closeErr != nil {
		cleanup()
		return nil, nil, func() {}, closeErr
	}
	if n > limit {
		cleanup()
		return nil, nil, func() {}, fmt.Errorf("source file exceeds browser transport limit of %d bytes", limit)
	}
	mimeType := firstNonEmpty(stringArg(args, "mime_type"), resp.Header.Get("Content-Type"))
	return []string{tmpPath}, uploadFileMeta(filename, n, mimeType, "source_url"), cleanup, nil
}

func fetchUploadSourceURL(ctx context.Context, rawURL string) (*http.Response, error) {
	resp, err := doUploadSourceGET(ctx, sourceURLHTTPClient, rawURL)
	if err == nil {
		return resp, nil
	}
	if ctx.Err() != nil {
		return nil, err
	}
	ipv4Resp, ipv4Err := doUploadSourceGET(ctx, sourceURLIPv4HTTPClient, rawURL)
	if ipv4Err == nil {
		return ipv4Resp, nil
	}
	publicResp, publicErr := doUploadSourceGET(ctx, sourceURLPublicDNSHTTPClient, rawURL)
	if publicErr == nil {
		return publicResp, nil
	}
	return nil, fmt.Errorf("%w; IPv4 retry failed: %v; public DNS retry failed: %v", err, ipv4Err, publicErr)
}

func doUploadSourceGET(ctx context.Context, client *http.Client, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	return client.Do(req)
}

func ipv4OnlyTransport() http.RoundTripper {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		base = &http.Transport{}
	}
	tr := base.Clone()
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		return dialer.DialContext(ctx, "tcp4", address)
	}
	return tr
}

func publicDNSTransport() http.RoundTripper {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		base = &http.Transport{}
	}
	tr := base.Clone()
	resolver := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialer := net.Dialer{Timeout: 5 * time.Second}
			if conn, err := dialer.DialContext(ctx, "udp", "1.1.1.1:53"); err == nil {
				return conn, nil
			}
			return dialer.DialContext(ctx, "udp", "8.8.8.8:53")
		},
	}
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Resolver:  resolver,
	}
	tr.DialContext = dialer.DialContext
	return tr
}

func prepareUploadFileFromBase64(raw string, args map[string]any) ([]string, map[string]any, func(), error) {
	filename := safeUploadFilename(firstNonEmpty(stringArg(args, "filename"), "upload.bin"))
	mimeType := stringArg(args, "mime_type")
	if strings.HasPrefix(raw, "data:") {
		if comma := strings.Index(raw, ","); comma >= 0 {
			header := raw[:comma]
			raw = raw[comma+1:]
			if strings.HasPrefix(header, "data:") {
				if semi := strings.Index(header, ";"); semi > len("data:") {
					mimeType = firstNonEmpty(mimeType, header[len("data:"):semi])
				}
			}
		}
	}
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(raw)
	}
	if err != nil {
		return nil, nil, func() {}, fmt.Errorf("base64 decode: %w", err)
	}
	if len(decoded) > maxUploadBytes {
		return nil, nil, func() {}, fmt.Errorf("base64 file exceeds %d bytes", maxUploadBytes)
	}
	tmpPath, cleanup, err := createUploadTempPath(filename)
	if err != nil {
		return nil, nil, func() {}, err
	}
	tmp, err := os.Create(tmpPath)
	if err != nil {
		cleanup()
		return nil, nil, func() {}, err
	}
	if _, err := tmp.Write(decoded); err != nil {
		_ = tmp.Close()
		cleanup()
		return nil, nil, func() {}, err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return nil, nil, func() {}, err
	}
	return []string{tmpPath}, uploadFileMeta(filename, int64(len(decoded)), mimeType, "base64"), cleanup, nil
}

func createUploadTempPath(filename string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "apteva-upload-*")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	return filepath.Join(dir, filename), cleanup, nil
}

func uploadFileMeta(filename string, size int64, mimeType, source string) map[string]any {
	return map[string]any{
		"uploaded":    true,
		"filename":    filepath.Base(filename),
		"size_bytes":  size,
		"mime_type":   strings.TrimSpace(strings.Split(mimeType, ";")[0]),
		"file_source": source,
	}
}

func filenameFromContentDisposition(v string) string {
	if v == "" {
		return ""
	}
	_, params, err := mime.ParseMediaType(v)
	if err != nil {
		return ""
	}
	return params["filename"]
}

func safeUploadFilename(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	if name == "." || name == "/" || name == "" {
		name = "upload.bin"
	}
	name = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r
		case r >= 'A' && r <= 'Z':
			return r
		case r >= '0' && r <= '9':
			return r
		case r == '.', r == '-', r == '_':
			return r
		default:
			return '-'
		}
	}, name)
	name = strings.Trim(name, ".-")
	if name == "" {
		return "upload.bin"
	}
	return name
}

func sessionUnhealthyEventPayload(id string, sess *session, action string, cause error) map[string]any {
	payload := map[string]any{
		"session_id":   id,
		"action":       action,
		"close_reason": "session_unhealthy",
	}
	if sess == nil {
		return payload
	}
	payload["backend"] = sess.backend
	payload["backend_session_id"] = backendSessionID(sess.comp)
	payload["context_id"] = contextID(sess.comp)
	payload["app_context_id"] = sess.appContextID
	payload["context_name"] = sess.contextName
	payload["persist"] = sess.persist
	payload["timeout_seconds"] = sess.timeout
	payload["provider_expires_at"] = providerExpiresAt(sess.openedAt, sess.timeout)
	payload["opened_at"] = sess.openedAt.UTC().Format(time.RFC3339)
	payload["last_used_at"] = sess.usedAt().UTC().Format(time.RFC3339)
	if sess.comp != nil {
		disp := sess.comp.DisplaySize()
		payload["width"] = disp.Width
		payload["height"] = disp.Height
	}
	if cause != nil {
		payload["error"] = cause.Error()
	}
	return payload
}

func mapWithDefault(args map[string]any, k string, v any) map[string]any {
	out := make(map[string]any, len(args)+1)
	for key, val := range args {
		out[key] = val
	}
	if _, ok := out[k]; !ok {
		out[k] = v
	}
	return out
}

// applyScreenshotMask hides inputs and secret-bearing text before a
// screenshot when args carry mask. It fails closed: an unsupported backend or
// a failed mask never falls through to an unmasked capture. Error messages
// never include secret values.
func applyScreenshotMask(id string, sess *session, args map[string]any) (func(), error) {
	raw, present := args["mask"]
	if !present || raw == nil {
		return nil, nil
	}
	spec, ok := raw.(map[string]any)
	if !ok {
		return nil, computerUseFailure("invalid_mask", id, sess, "screenshot", "mask must be an object {inputs?, secrets?}", "Pass mask={inputs:true, secrets:[...]}.", nil)
	}
	mask := backends.ScreenshotMask{}
	if inputs, ok := boolArg(spec, "inputs"); ok {
		mask.Inputs = inputs
	}
	if rawSecrets, ok := spec["secrets"]; ok && rawSecrets != nil {
		list, ok := rawSecrets.([]any)
		if !ok {
			if typed, typedOK := rawSecrets.([]string); typedOK {
				for _, v := range typed {
					list = append(list, v)
				}
			} else {
				return nil, computerUseFailure("invalid_mask", id, sess, "screenshot", "mask.secrets must be an array of strings", "Pass mask.secrets as an array of strings.", nil)
			}
		}
		for _, item := range list {
			secret, ok := item.(string)
			if !ok {
				return nil, computerUseFailure("invalid_mask", id, sess, "screenshot", "mask.secrets must be an array of strings", "Pass mask.secrets as an array of strings.", nil)
			}
			mask.Secrets = append(mask.Secrets, secret)
		}
	}
	if err := screenmask.Validate(mask); err != nil {
		return nil, computerUseFailure("invalid_mask", id, sess, "screenshot", err.Error(), "Pass at most 20 non-empty secrets.", nil)
	}
	masker, ok := sess.comp.(backends.ScreenshotMasker)
	if !ok {
		return nil, computerUseFailure("backend_not_supported", id, sess, "screenshot",
			fmt.Sprintf("backend %q cannot mask screenshots", sess.backend),
			"Omit mask, or use local, Browserbase, Steel, or browser-engine.", nil)
	}
	restore, err := masker.MaskForScreenshot(mask)
	if err != nil {
		return nil, computerUseFailure("mask_failed", id, sess, "screenshot", "screenshot masking failed; no screenshot was captured", "Retry once, or skip the screenshot.", nil)
	}
	return restore, nil
}

func screenshotWithOptions(comp backends.Computer, annotate bool) ([]byte, error) {
	if c, ok := comp.(backends.ScreenshotWithOptions); ok {
		return c.ScreenshotWithOptions(backends.ScreenshotOptions{Annotate: annotate})
	}
	return comp.Screenshot()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func imageMIME(b []byte) string {
	if len(b) >= 8 && b[0] == 0x89 && b[1] == 0x50 && b[2] == 0x4e && b[3] == 0x47 {
		return "image/png"
	}
	if len(b) >= 3 && b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff {
		return "image/jpeg"
	}
	return "application/octet-stream"
}

// pngBase64 preserves the legacy PNG contract while the canonical envelope
// retains the original format (usually JPEG).
func pngBase64(raw any) string {
	envelope, _ := raw.(map[string]any)
	encoded, _ := envelope["base64"].(string)
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return ""
	}
	if imageMIME(data) == "image/png" {
		return encoded
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return ""
	}
	var output bytes.Buffer
	if png.Encode(&output, img) != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(output.Bytes())
}

func binaryEnvelope(b []byte, mime string) map[string]any {
	return map[string]any{
		"_binary":  true,
		"base64":   base64.StdEncoding.EncodeToString(b),
		"mimeType": mime,
		"size":     len(b),
	}
}

func schemaObject(props map[string]any, required []string) map[string]any {
	out := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func strictSchemaObject(props map[string]any, required []string) map[string]any {
	out := schemaObject(props, required)
	out["additionalProperties"] = false
	return out
}

func sessionEnvironmentSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"description":          "ADVANCED QA/device-emulation override only. Omit this entire object for normal navigation, read-only audits, saved-login contexts, and ordinary agent browsing. Use it only when the task explicitly requires a specific user agent, locale/languages, timezone, geolocation, device scale, mobile, or touch profile. Never populate its fields with guessed or schema-default values. Proxy country controls network egress separately and does not infer these values.",
		"additionalProperties": false,
		"properties": map[string]any{
			"user_agent": map[string]any{"type": "string"},
			"locale":     map[string]any{"type": "string", "description": "BCP-47 locale, for example fr-FR."},
			"languages":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": 10},
			"timezone":   map[string]any{"type": "string", "description": "IANA timezone, for example Europe/Paris."},
			"geolocation": map[string]any{
				"type": "object", "additionalProperties": false,
				"properties": map[string]any{
					"latitude":   map[string]any{"type": "number", "minimum": -90, "maximum": 90},
					"longitude":  map[string]any{"type": "number", "minimum": -180, "maximum": 180},
					"accuracy":   map[string]any{"type": "number", "minimum": 0, "maximum": 100000, "description": "Accuracy radius in meters; default 100."},
					"permission": map[string]any{"type": "string", "enum": []string{"grant", "prompt", "deny"}, "description": "Geolocation permission state; default grant."},
				},
				"required": []string{"latitude", "longitude"},
			},
			"device_scale_factor": map[string]any{"type": "number", "minimum": 0.5, "maximum": 4, "description": "Advanced device emulation only. Omit for ordinary browsing; the normal value is 1."},
			"mobile":              map[string]any{"type": "boolean"},
			"touch":               map[string]any{"type": "boolean", "description": "Advertise touch capability; Computer agent actions continue using real mouse events."},
			"max_touch_points":    map[string]any{"type": "integer", "minimum": 1, "maximum": 20, "description": "Requires touch=true."},
		},
	}
}

// ─── HTTP handlers ─────────────────────────────────────────────────

func appCtxForRequest(r *http.Request, args map[string]any) *sdk.AppCtx {
	ctx := globalCtx
	if ctx == nil {
		return nil
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if projectID == "" {
		projectID = strings.TrimSpace(r.Header.Get("X-Apteva-Project-ID"))
	}
	if projectID == "" && args != nil {
		projectID = firstNonEmpty(stringArg(args, "_project_id"), stringArg(args, "project_id"))
	}
	if projectID == "" {
		return ctx
	}
	return ctx.WithProject(projectID)
}

func (a *App) handleContextsCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		args := map[string]any{"backend": r.URL.Query().Get("backend")}
		out, err := a.toolContextList(appCtxForRequest(r, args), args)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, out)
	case http.MethodPost:
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil && err.Error() != "EOF" {
			httpErr(w, http.StatusBadRequest, "bad JSON body: "+err.Error())
			return
		}
		if body == nil {
			body = map[string]any{}
		}
		out, err := a.toolContextCreate(appCtxForRequest(r, body), body)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, out)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *App) handleContextItem(w http.ResponseWriter, r *http.Request) {
	id := pathContextID(r.URL.Path)
	if id == "" {
		httpErr(w, http.StatusBadRequest, "context id required")
		return
	}
	switch r.Method {
	case http.MethodGet:
		args := map[string]any{"id": id}
		out, err := a.toolContextGet(appCtxForRequest(r, args), args)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, out)
	case http.MethodPatch:
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil && err.Error() != "EOF" {
			httpErr(w, http.StatusBadRequest, "bad JSON body: "+err.Error())
			return
		}
		if body == nil {
			body = map[string]any{}
		}
		body["id"] = id
		out, err := a.toolContextUpdate(appCtxForRequest(r, body), body)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, out)
	case http.MethodDelete:
		args := map[string]any{
			"id":              id,
			"delete_provider": r.URL.Query().Get("delete_provider"),
		}
		out, err := a.toolContextDelete(appCtxForRequest(r, args), args)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, out)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *App) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		out, err := a.toolSettingsGet(appCtxForRequest(r, nil), nil)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, out)
	case http.MethodPatch:
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil && err.Error() != "EOF" {
			httpErr(w, http.StatusBadRequest, "bad JSON body: "+err.Error())
			return
		}
		if body == nil {
			body = map[string]any{}
		}
		out, err := a.toolSettingsUpdate(appCtxForRequest(r, body), body)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, out)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *App) handleListSessions(w http.ResponseWriter, r *http.Request) {
	view := r.URL.Query().Get("view")
	if view != "" && view != "all" && view != "active" && view != "history" {
		httpErr(w, 400, "view must be all, active, or history")
		return
	}
	limit, offset := 100, 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 500 {
			httpErr(w, 400, "limit must be between 1 and 500")
			return
		}
		limit = n
	}
	if raw := r.URL.Query().Get("offset"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			httpErr(w, 400, "offset must be nonnegative")
			return
		}
		offset = n
	}
	ctx := appCtxForRequest(r, nil)
	if view == "active" {
		writeJSON(w, map[string]any{"sessions": a.scopedSessions(ctx, a.listSessions())})
		return
	}
	if view == "history" {
		if ctx == nil || ctx.AppDB() == nil {
			writeJSON(w, map[string]any{"sessions": []sessionInfo{}, "has_more": false})
			return
		}
		history, err := dbListProjectEndedSessionsPage(ctx.AppDB(), callerProject(ctx), limit+1, offset)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		hasMore := len(history) > limit
		if hasMore {
			history = history[:limit]
		}
		rows := make([]sessionInfo, 0, len(history))
		for _, row := range history {
			if !projectVisible(ctx, row.ProjectID) {
				continue
			}
			rows = append(rows, historicalSessionInfo(row))
		}
		writeJSON(w, map[string]any{"sessions": rows, "limit": limit, "offset": offset, "next_offset": offset + len(rows), "has_more": hasMore})
		return
	}
	rows, err := a.listUISessionsPage(ctx, limit, offset)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]any{"sessions": rows, "limit": limit, "offset": offset, "next_offset": offset + limit})
}

func (a *App) handleOpenSession(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && err.Error() != "EOF" {
		httpErr(w, http.StatusBadRequest, "bad JSON body: "+err.Error())
		return
	}
	if body == nil {
		body = map[string]any{}
	}
	if stringArg(body, "action") == "" {
		body["action"] = "open"
	}
	out, err := a.toolBrowserSessionContext(r.Context(), appCtxForRequest(r, body), body)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, out)
}

func (a *App) handleCloseSession(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/sessions/")
	id = strings.TrimSuffix(id, "/")
	if id == "" {
		httpErr(w, http.StatusBadRequest, "session id required")
		return
	}
	args := map[string]any{"session_id": id}
	out, err := a.toolBrowserClose(appCtxForRequest(r, args), args)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, out)
}

func (a *App) handleSessionTabs(w http.ResponseWriter, r *http.Request) {
	id := pathSessionID(r.URL.Path, "/tabs")
	if id == "" {
		httpErr(w, http.StatusBadRequest, "session id required")
		return
	}
	args := map[string]any{"action": "tabs", "session_id": id}
	out, err := a.toolBrowserSession(appCtxForRequest(r, args), args)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, out)
}

func (a *App) handleSwitchTab(w http.ResponseWriter, r *http.Request) {
	id, tabID := pathSessionTabID(r.URL.Path, "/switch")
	if id == "" || tabID == "" {
		httpErr(w, http.StatusBadRequest, "session id and tab id required")
		return
	}
	args := map[string]any{"action": "switch_tab", "session_id": id, "tab_id": tabID}
	out, err := a.toolBrowserSession(appCtxForRequest(r, args), args)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, out)
}

func (a *App) handleCloseTab(w http.ResponseWriter, r *http.Request) {
	id, tabID := pathSessionTabID(r.URL.Path, "")
	if id == "" || tabID == "" {
		httpErr(w, http.StatusBadRequest, "session id and tab id required")
		return
	}
	args := map[string]any{"action": "close_tab", "session_id": id, "tab_id": tabID}
	out, err := a.toolBrowserSession(appCtxForRequest(r, args), args)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, out)
}

func (a *App) handleComputerUse(w http.ResponseWriter, r *http.Request) {
	id := pathSessionID(r.URL.Path, "/use")
	if id == "" {
		httpErr(w, http.StatusBadRequest, "session id required")
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && err.Error() != "EOF" {
		httpErr(w, http.StatusBadRequest, "bad JSON body: "+err.Error())
		return
	}
	if body == nil {
		body = map[string]any{}
	}
	body["session_id"] = id
	out, err := a.toolComputerUseCaller(r.Context(), appCtxForRequest(r, body), body)
	if err != nil {
		var repair *actionRecoveryError
		if errors.As(err, &repair) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			writeJSON(w, repair.details)
			return
		}
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, out)
}

func (a *App) handleInternalSessionExtract(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(r.Header.Get(internalAppCallerHeader)) == "" {
		httpErr(w, http.StatusForbidden, "internal app caller required")
		return
	}
	sessionID := pathInternalExtractSessionID(r.URL.Path)
	if sessionID == "" {
		httpErr(w, http.StatusBadRequest, "session id required")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var body extractRequest
	if err := decoder.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		httpErr(w, http.StatusBadRequest, "bad JSON body: "+err.Error())
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		httpErr(w, http.StatusBadRequest, "bad JSON body: expected one JSON object")
		return
	}
	opts, err := normalizeExtractOptions(body)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	out, err := a.extractSessionDOM(sessionID, opts)
	if err != nil {
		switch {
		case errors.Is(err, errExtractSessionNotFound):
			httpErr(w, http.StatusNotFound, err.Error())
		case errors.Is(err, errExtractUnsupported):
			httpErr(w, http.StatusNotImplemented, err.Error())
		default:
			httpErr(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	writeJSON(w, out)
}

func normalizeExtractOptions(body extractRequest) (extractOptions, error) {
	opts := extractOptions{Readability: true}
	if body.MaxChars != nil {
		opts.MaxChars = *body.MaxChars
	}
	if opts.MaxChars < 0 {
		opts.MaxChars = 0
	} else if opts.MaxChars > maxExtractChars {
		opts.MaxChars = maxExtractChars
	}
	if body.Readability != nil {
		opts.Readability = *body.Readability
	}
	if body.WaitMS != nil {
		opts.WaitMS = *body.WaitMS
	}
	if opts.WaitMS < 0 {
		opts.WaitMS = 0
	} else if opts.WaitMS > maxExtractWaitMS {
		opts.WaitMS = maxExtractWaitMS
	}

	seen := make(map[string]struct{}, len(body.Formats))
	for _, raw := range body.Formats {
		format := strings.ToLower(strings.TrimSpace(raw))
		switch format {
		case "text", "markdown", "html", "links", "images", "regions", "metadata", "structured_data", "json":
		default:
			return extractOptions{}, fmt.Errorf("unsupported extraction format %q", raw)
		}
		if _, ok := seen[format]; ok {
			continue
		}
		seen[format] = struct{}{}
		opts.Formats = append(opts.Formats, format)
	}
	return opts, nil
}

// handleSessionScreenshot streams the current clean frame for an active
// session and the durable final frame after the browser has closed.
func (a *App) handleSessionScreenshot(w http.ResponseWriter, r *http.Request) {
	rest := pathSessionID(r.URL.Path, "/screenshot")
	if rest == "" {
		httpErr(w, http.StatusBadRequest, "session id required")
		return
	}
	sess, ok := a.reg.peek(rest)
	if !ok {
		ctx := appCtxForRequest(r, nil)
		if ctx == nil || ctx.AppDB() == nil {
			httpErr(w, http.StatusNotFound, "session not found")
			return
		}
		row, err := dbGetSession(ctx.AppDB(), rest)
		if err != nil || len(row.FinalScreenshot) == 0 {
			httpErr(w, http.StatusNotFound, "session screenshot not found")
			return
		}
		contentType := firstNonEmpty(row.FinalScreenshotMIME, imageMIME(row.FinalScreenshot))
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "private, no-store")
		_, _ = w.Write(row.FinalScreenshot)
		return
	}
	if err := a.lockActiveSession(rest, sess); err != nil {
		httpErr(w, http.StatusConflict, err.Error())
		return
	}
	defer sess.actionMu.Unlock()
	if binder, ok := sess.comp.(interface{ BindRequest(context.Context) func() }); ok {
		defer binder.BindRequest(r.Context())()
	}
	annotate := boolArgDefault(map[string]any{
		"annotate": r.URL.Query().Get("annotate"),
		"som":      r.URL.Query().Get("som"),
	}, "annotate", false)
	if r.URL.Query().Get("annotate") == "" && r.URL.Query().Get("som") != "" {
		annotate = boolArgDefault(map[string]any{"som": r.URL.Query().Get("som")}, "som", false)
	}
	shot, err := screenshotWithOptions(sess.comp, annotate)
	if err != nil {
		httpErr(w, http.StatusBadGateway, "screenshot: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", imageMIME(shot))
	// No-cache so the panel's cache-busting query-string isn't even
	// needed — but we set it anyway for proxies that don't pass it
	// through.
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(shot)
}

func (a *App) handleSessionPresentation(w http.ResponseWriter, r *http.Request) {
	id := pathSessionID(r.URL.Path, "/presentation")
	if id == "" {
		httpErr(w, http.StatusBadRequest, "session id required")
		return
	}
	ctx := appCtxForRequest(r, nil)
	var info sessionInfo
	if sess, ok := a.reg.peek(id); ok {
		if err := a.lockActiveSession(id, sess); err != nil {
			httpErr(w, http.StatusConflict, err.Error())
			return
		}
		info = a.sessionInfo(id, sess)
		sess.actionMu.Unlock()
	} else {
		if ctx == nil || ctx.AppDB() == nil {
			httpErr(w, http.StatusNotFound, "session not found")
			return
		}
		row, err := dbGetSessionMetadata(ctx.AppDB(), id)
		if err != nil {
			httpErr(w, http.StatusNotFound, "session not found")
			return
		}
		info = historicalSessionInfo(row)
	}
	writeJSON(w, map[string]any{
		"session":        info,
		"screenshot_url": a.sessionResourceURL(ctx, id, "screenshot"),
		"stream_url":     a.sessionResourceURL(ctx, id, "stream"),
		"timeline_url":   a.sessionResourceURL(ctx, id, "timeline"),
		"recording_url":  a.sessionResourceURL(ctx, id, "recording"),
	})
}

func (a *App) handleSessionTimeline(w http.ResponseWriter, r *http.Request) {
	id := pathSessionID(r.URL.Path, "/timeline")
	ctx := appCtxForRequest(r, nil)
	if id == "" {
		httpErr(w, http.StatusBadRequest, "session id required")
		return
	}
	if ctx == nil || ctx.AppDB() == nil {
		httpErr(w, http.StatusServiceUnavailable, "session history unavailable")
		return
	}
	steps, err := dbListNavigation(ctx.AppDB(), id)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]any{"session_id": id, "steps": steps})
}

func (a *App) handleSessionStream(w http.ResponseWriter, r *http.Request) {
	id := pathSessionID(r.URL.Path, "/stream")
	if id == "" {
		httpErr(w, http.StatusBadRequest, "session id required")
		return
	}
	ctx := appCtxForRequest(r, nil)
	if sess, ok := a.reg.peek(id); ok {
		if err := a.lockActiveSession(id, sess); err != nil {
			httpErr(w, http.StatusConflict, err.Error())
			return
		}
		liveURL := streamURL(sess.comp)
		backend := sess.backend
		sess.actionMu.Unlock()
		if liveURL != "" {
			writeJSON(w, map[string]any{"kind": "iframe", "url": liveURL, "backend": backend, "status": "active"})
			return
		}
		writeJSON(w, map[string]any{"kind": "snapshot", "url": a.sessionResourceURL(ctx, id, "screenshot"), "backend": backend, "status": "active"})
		return
	}
	if ctx == nil || ctx.AppDB() == nil {
		httpErr(w, http.StatusNotFound, "session not found")
		return
	}
	row, err := dbGetSessionMetadata(ctx.AppDB(), id)
	if err != nil {
		httpErr(w, http.StatusNotFound, "session not found")
		return
	}
	writeJSON(w, map[string]any{"kind": "final", "url": a.sessionResourceURL(ctx, id, "screenshot"), "backend": row.Backend, "status": row.Status})
}

func (a *App) sessionResourceURL(ctx *sdk.AppCtx, sessionID, resource string) string {
	path := "/api/apps/computer/sessions/" + url.PathEscape(sessionID) + "/" + strings.Trim(resource, "/")
	return a.withRecordingQuery(path, ctx, "", "")
}

func pathSessionID(path, suffix string) string {
	rest := strings.TrimPrefix(path, "/sessions/")
	rest = strings.TrimSuffix(rest, suffix)
	return strings.Trim(rest, "/")
}

func pathInternalExtractSessionID(path string) string {
	const prefix = "/internal/sessions/"
	const suffix = "/extract"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return ""
	}
	id := strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix)
	if id == "" || strings.Contains(id, "/") {
		return ""
	}
	return id
}

func pathSessionTabID(path, suffix string) (string, string) {
	rest := strings.TrimPrefix(path, "/sessions/")
	rest = strings.TrimSuffix(rest, suffix)
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) != 3 || parts[1] != "tabs" {
		return "", ""
	}
	return parts[0], parts[2]
}

func pathContextID(path string) string {
	rest := strings.TrimPrefix(path, "/contexts/")
	return strings.Trim(rest, "/")
}

func writeJSON(w http.ResponseWriter, payload any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}

func httpErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func main() { sdk.Run(&App{}) }

func (s *session) usedAt() time.Time {
	s.lastUsedMu.Lock()
	defer s.lastUsedMu.Unlock()
	return s.lastUsed
}

// Lock order: never hold the registry mutex while waiting for actionMu.
// A queued request must revalidate membership because close removes first.
func (a *App) lockActiveSession(id string, s *session) error {
	return a.lockActiveSessionCaller(context.Background(), id, s)
}

func (a *App) lockActiveSessionCaller(ctx context.Context, id string, s *session) error {
	if err := s.actionMu.LockContext(ctx); err != nil {
		return err
	}
	a.reg.mu.Lock()
	active := a.reg.m[id] == s
	a.reg.mu.Unlock()
	if !active {
		s.actionMu.Unlock()
		return fmt.Errorf("session_not_active: %s", id)
	}
	return nil
}

func refreshSemantics(comp backends.Computer) error {
	if observer, ok := comp.(interface{ RefreshSemantics() error }); ok {
		return observer.RefreshSemantics()
	}
	_, err := screenshotWithOptions(comp, true)
	return err
}
func observeBrowser(comp backends.Computer, mode string, annotate bool) ([]byte, error) {
	if mode == "som_delta" {
		return nil, refreshSemantics(comp)
	}
	return screenshotWithOptions(comp, annotate)
}

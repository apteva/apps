---
name: how-to-use-computer
triggers:
  - browser_session
  - computer_use
  - browser_download
  - computer_context_create
  - computer_context_list
  - computer_context_get
  - computer_proxy_profile_list
  - browser_recording
  - dialog
  - modal
  - embed
  - compose
  - "cookie banner"
  - "login form"
---

# Computer — chat attachments + web-browsing guide

## Open sessions with the smallest useful call

For ordinary browsing, send only `action="open"` and the destination or saved
context. A generic new-page call is:

```json
{"action":"open","url":"https://example.com"}
```

To reopen saved state, use `context_id` or the exact `context_name` instead of
adding provider, proxy, viewport, or environment defaults. Omit every optional
field that the task did not explicitly request. In particular, do not send an
`environment` object for routine navigation, audits, or saved-login sessions.

Environment, viewport, backend, proxy, and presentation fields remain available
on the same tool for explicit QA, device, location, routing, or demonstration
requirements. When one is needed, send only the requested subfields. The normal
device scale is `1`; omit `device_scale_factor` unless the task asks for device
emulation. Computer filters mechanically populated defaults and reports them in
`ignored_arguments` and `argument_warnings`. Unknown arguments are rejected
instead of being silently honored.

### Remote Chrome

When the user requests the configured remote machine, open with
`{"action":"open","backend":"remote","url":"https://example.com"}`.
Use the returned session ID with the usual Computer tools. The operator
chooses the machine. If its private worker is unavailable, report the error
and keep the requested placement. Never substitute another browser.
After Computer restarts, try `browser_session(action="reconnect", session_id=...)`
for a previously live remote tab. Take a fresh screenshot before continuing.
If reconnection is refused, check the outcome before attempting further work.
Never replay a prior input to restore the page.

### Session lifetime is not an action timeout

For cloud browsers, omit `timeout` unless the user explicitly requests a
maximum provider-session lifetime. Omission uses 1,800 seconds (30 minutes).
`timeout` is a wall-clock limit for the entire browser session: the provider
terminates the browser when it expires even if the agent is actively browsing.
Never set `timeout=60` to bound a page load, click, wait, or task. Use the
relevant `computer_use` action's `timeout_ms` for short operation waits.
Even when the whole task is expected to take about one minute, omit `timeout`;
estimated task duration is not authorization to shorten the browser lifetime.

## Physical mobile sessions and saved contexts

`browser_session` also opens Mobile v0.3.2+ through `backend="mobile"`:

```json
{"action":"open","backend":"mobile","device_id":"iphone-test"}
```

Discover exact device ids and complete signing setup in Mobile. To save a
reusable binding, use `computer_context_create` with `backend="mobile"`, a
name, and `target={"kind":"mobile","device_id":"iphone-test"}`. An optional
`target.app_id` launches that app when opened. Alternatively, pass the same
target with `context_name` and `auto_create_context=true` to `browser_session`.
Reopen with only `action="open"` and `context_name` or `context_id`.

Mobile contexts belong to the calling project and bind an exact device.
They retain the phone's shared app data; they do not isolate accounts, reset
data, or restore an earlier screen. Session results report these guarantees
under `capabilities.context`. Do not override a saved context's target at open.

Inspect `capabilities.actions`, `keys` and `observations` before acting.
Mobile supports screenshot, click using pixel `coordinate`, type, key, scroll,
swipe (pixel coordinate start plus `to_x`/`to_y`), home, launch_app/stop_app
(`app_id`), navigate and bounded wait. Keys are home/enter, plus back on Android.
Take a new screenshot after rotation before sending coordinates. Native
navigation dispatch does not prove the final URL; verify the screenshot.

Mobile has no Computer DOM/SoM, browser profile, proxy override, viewport
emulation, upload, tab, or semantic wait support. Do not send labels, selectors,
semantic expectations, consequence confirmations or `dialog`: unsupported requests
are rejected rather than silently ignored. Use a screenshot to inspect results.
Recordings, installation, native UI inspection, setup, and smoke tests remain
available through Mobile's own tools. Mobile timeout is a renewable lease in
seconds (30..3600, default 900), not the cloud browser wall-clock limit.
Computer retries only explicit runner-preparation responses for a bounded startup
window. A result with success=false and error_code=mobile_starting has no session
handle; retry open after retry_after_ms. needs_user_action means an operator must
complete the reported phone authorization or setup step before retrying.
error_code=mobile_device_busy means another session holds the phone; no session
was opened and retrying is safe. Retry after retry_after_ms, or open with
wait_seconds (up to 300) to have Computer wait for the phone. Waiting callers for
the same device_id stand in one line and the oldest gets the phone first; while
anyone is in line, an open without wait_seconds is refused (waiting_callers).
A wait that ends in line reports queue_position. If your own earlier Computer
session may still hold the phone, close that session instead of waiting. The
Enable UI Automation switch and the separate per-session XCTest passcode prompt
are distinct. Never request or enter the device passcode for the operator.
Transport failures and input actions are never automatically replayed.

If a phone input fails with `action_dispatched=false`, nothing reached the
phone: correct it and try again. If its outcome is unknown, further inputs are
blocked but reading is not. Take a `screenshot` (or use `native_read` or
`native_read_list`); its result carries `input_recovery.arguments`. Decide from
that screen whether the input took effect, then call `computer_use` with those
arguments plus `outcome="applied"` or `outcome="not_applied"`. Never answer
from memory: if the screen does not show it, look further first. After
`applied`, the same input is refused until you have looked at the screen again.
A "screen dimensions changed" or "screen size or rotation changed" error means
the phone was rotated, not that a target is absent.
Close the Computer session when finished to release the Mobile device lease.

Android selection (Mobile 0.8.0+, listed in `capabilities.actions` only when
supported). Scope a selector to one list row with `ROW >> PART`, e.g.
`"Page name >> android.widget.RadioButton"`: PART is matched inside the single
clickable row that ROW belongs to. `native_checked` guards the required
checked state before any action (`{"Other page >> android.widget.RadioButton":
false}` catches a default selection). `native_select` taps a checkable target
only when needed and confirms the new state: `native_value` is `changed` or
`unchanged`, so it is safe to repeat. `native_scroll_to` swipes inside one
scrollable `native_container` until `native_target` is visible; it never taps
and fails at the end of the list or after `max_swipes` (default 8).

In a list whose entries are not clickable rows, such as a feed where every
post repeats Comment and Like, pass `native_container` to `native_tap` or
`native_read` (capability `native_list_target`): `native_target` is then
`ITEM >> PART`, where ITEM (exact text, id or description, such as the
author's name) must appear in exactly one entry of the list and PART must be
one enabled control or element inside that entry, e.g. `"Ana Lopez >>
Comment"`. Entries are the list's items as `native_read_list` groups them.
The tapped point must lie inside the list, so a toolbar drawn over the
list's edge is never tapped; otherwise nothing is tapped. When another button
inside a tappable row covers the row's centre, Computer taps the matched
element itself, or nothing if that is covered too. To bring that control
into view first, give `native_scroll_to` the same target with
`native_rows: "items"`: it swipes until the entry's PART is inside the list.

`native_read_list` (Mobile 0.8.0+) reads the visible text of one scrollable
`native_container`, such as a feed, search results or a profile. It never
taps. `native_rows` groups the rows: `items` (default, one row per list entry;
single-child wrappers are skipped), `clickable` (one row per tappable row) or
`text` (the whole list as one text in reading order, screens joined where they
overlap). `max_items` 1-50 (default 20), `max_swipes` 0-10 (default 0, the
current screen only), `direction` down or up. Each row is its visible text and
labels in screen order without duplicates. A row cut off by the list's edge is
reported, flagged `partial`, only when no later screen shows it whole.
`stopped` says why reading ended: `end_of_list`, `max_items`, `max_swipes`,
`time_limit` (about 25 s), `size_limit` (64 KB) or `screen_changed` (a screen
marker or `native_values` guard stopped matching on a later screen; the rows
read before are returned). Text-entry and password fields are never read.

On Android, `native_type` types up to 3000 bytes of printable ASCII (no
percent) into an empty editable field. LF line breaks require a multiline
field and Mobile 0.14.0+. Computer splits text into pieces of up to 40 bytes.
Allow a second plus a screen read for each piece and each Enter.
Computer verifies the draft after each write. If a partial piece
stops growing for 1.5 seconds, it can send only the missing
suffix up to twice. Inspect the field before retrying an interrupted action.
`native_replace` sets any text up to 4096 bytes without line breaks or control
characters (tab allowed); Unicode or text over 256 bytes needs Mobile 0.11.0+.
After typing, Computer confirms the focused field is the one it typed into and
holds the new text, so a target found by its placeholder (`"Add a comment...
>> android.widget.EditText"`) still verifies once the placeholder is gone.

## Browser downloads are a three-step lifecycle

A click only dispatches the page action. When it starts a download,
`computer_use` may return compact `downloads_started` metadata with a `dl_*`
id. That is not completion. Use the same browser session to wait and export:

```json
{"action":"wait","session_id":"br_...","download_id":"dl_..."}
```

Only after the browser reports `status="completed"`, retrieve the captured
bytes:

```json
{"action":"get","session_id":"br_...","download_id":"dl_..."}
```

Core replaces that binary response with a compact `blobref://...` handle.
Pass the handle to Storage, archive extraction, or document-processing tools.
Do not refetch the source URL: authenticated, POST-generated, signed, and
`blob:` downloads may only be reproducible from the browser's captured bytes.
If a click did not surface an id, call `browser_download(action="list")`.
Retrieve downloads before closing the browser session; Computer deletes local
download bytes at session close and does not unzip or interpret them.

## SoM badge colors

Every interactive element on a screenshot has a colored numeric badge:

- **ORANGE** — text inputs, textareas, contenteditable, selects.
  *Need to type? Click an orange badge.*
- **GREEN** — buttons, `role=button`, submit controls.
  *Need to click an action? Look at green badges.*
- **BLUE** — `<a href>`, `role=link`. Navigation.
- **GRAY** — generic `onclick` / `tabindex` wrappers. Prefer the
  more specific neighbour.

Lower label number = higher priority. When two labels match your
goal, pick the lowest.

`browser_screenshot` is for clean capture/export screenshots and defaults to
no Set-of-Mark labels. Use `computer_use(action="screenshot")` for navigation,
or pass `annotate=true` to `browser_screenshot` only when labels are desired.

Screenshot arguments are action-specific: use
`computer_use(action="screenshot", annotate=true, include_som=true, compact=true)`
and **omit `observation`**. `observation="som_delta"` is a post-action refresh
for non-screenshot actions such as scroll or wait; it is never a screenshot mode.

Use `compact=true` for iterative observations. Full metadata occurs once in
`som` or `som_delta`; `added_ids`, `changed_ids`, `revealed_target_ids` and
`safety_target_ids` reference those targets. Reuse the known target map and its
revision until refreshed. Explicit screenshots still return fresh pixels.
Without compact, the legacy response remains available to existing app clients.
Target arrays have a 64 KiB budget in compact mode. If `observation_truncated`
or `coverage_incomplete` is true, do not infer absence; narrow/scroll the view
and inspect again. Preserve safety state and verify the outcome before writing.

When the structured SoM is requested with `include_som=true`, every target can
also report `accessible_name`, `disabled`, `loading`, `dangerous`, and
`destructive_effect`. Disabled and loading controls remain visible in SoM so
their unresolved state is explicit; do not click them. Screenshot responses
also return a compact `safety_targets` subset by default whenever any control
is disabled, loading, or consequential.

For autosave, spinner, `aria-busy`, or other transitional UI, call
`computer_use(action="wait_for_stable", quiet_ms=1500, timeout_ms=10000)` and
then take a fresh screenshot. Label clicks are checked against the live target
again at dispatch time. For the rare raw-coordinate click, pass
`expected_text` when the intended target has consequences such as Publish,
Send, Delete, or Pay. Computer rejects a loading/disabled target, a changed
accessible name, or a consequential coordinate without that confirmation.

If something opened over a labelled target since the screenshot, the click is
refused and names the covering element. Close it, take a fresh screenshot, and
click again. A target that scrolled out of view is brought back first, so take
a fresh screenshot before the next coordinate click.

### JavaScript dialogs

The browser answers native dialogs at once, because an open one freezes the
page, and lists them in `dialogs`. `alert` and leave-page dialogs are accepted.
`confirm` and `prompt` are dismissed, which means the action behind them did
not go ahead. When the task authorizes what the dialog asks, repeat the click or
key with `dialog="accept"`, plus `dialog_text` for a prompt. The choice applies
to the next question only.

### Wait for media terminal state, not one guessed message

After submitting a video/audio/embed URL, wait for either a rendered media
block or an explicit rejection:

```json
{"action":"wait_for","session_id":"br_...","conditions":[{"type":"media_present"},{"type":"media_error"}],"match":"any","timeout_ms":30000}
```

`media_present` matches browser-visible rendered-player evidence;
`media_error` matches an explicit rejected-media banner. Screenshot and wait
observations report `media_embed_status` (`loading`, `loaded`, `rejected`, or
`unknown`), visible player/iframe, thumbnail and duration evidence,
media-configuration controls, error text, iframe source or normalized provider
when available, and `draft_save_state`.

These signals prove what the browser rendered, not that it is the correct
asset. When status is `loaded`, inspect the screenshot plus `media_provider`,
`media_iframe_src`, thumbnail, and duration before continuing. When an expected
error string is absent but Computer reports a rendered media block, do not
submit the URL again automatically; verify the player first. This avoids
duplicate embeds caused by treating “no error text” as “nothing happened.”

## Read page state and page errors (checks and tests)

- **Read an element** without changing the page:
  `computer_use(action="read_element", selector="#status")` returns
  `{found, count, visible, text, value?, attributes?}` for the first match.
  Hidden elements are included by default (`include_hidden=false` counts
  visible matches only); `all=true` returns up to 20 matches. Password fields
  and elements marked `sensitive` / `data-sensitive` / `data-test-sensitive`
  never return text or value.
- **Wait for text** instead of polling: a `wait_for` condition
  `{"type":"selector_text","selector":"#status","value":"ready","op":"equals"}`
  (or `op:"contains"`). Hidden elements count; sensitive fields never match.
- **Page errors** are opt-in: open with
  `browser_session(action="open", diagnostics=true)`, then
  `browser_diagnostics(session_id, since?, clear?)` returns exception
  messages, a console error count, and failed requests / HTTP responses
  >= 400 as `{method, origin, path, status}`. No query strings, headers or
  bodies are recorded. Pass the returned `cursor` as `since` for newer
  problems only.
- **Masked screenshots**: `browser_screenshot(session_id, mask={inputs:true,
  secrets:["..."]})` hides form fields and any text containing a secret for
  that capture only, then restores the page. Secrets are never stored or
  returned; a masked result has no `screenshot_url`.
- A `navigate` whose destination differs only by `#fragment` (an app
  rewriting `?screen=x` to `?screen=x#/x`) succeeds; navigating to the current
  document reports `reloaded: true`.

## See what a video shows (video_frames)

Text observations describe a page, not what a video shows. To look at a video
(a reel, a product demo, a recording), copy its frames:

`computer_use(action="video_frames", session_id, every_seconds=3)` or
`at_seconds=[0.5, 5, 12]`.

- Frames come back as images after a JSON summary (`frames[i].actual_s`,
  `width`/`height`, `duplicate_of`, `low_resolution`). Describe them right
  away: images are shown once and not kept in conversation history.
- It works with a popup over the player and needs no seek bar: frames are
  read inside the page at the video's own resolution (`max_edge`, default
  1024). It sends no input; the video is paused and muted while copying and
  its time, speed, mute and play state are restored (`video.restored`).
- Up to 24 frames per call (`max_frames`, default 12). Times past the end are
  listed under `skipped`; extra times set `truncated: true`.
- Several videos on the page (reel feeds preload the next ones): the playing
  video is preferred. If it still can't tell, it fails with `ambiguous_video`
  and lists `candidates` with `nearby_text`; retry with `video_index`.
- `min_height=720` retries frames decoded at a low streaming quality once.
- Unsupported: videos inside cross-origin iframes (YouTube embeds), DRM
  (`drm_protected`), live streams, and sites that forbid copying frames
  (`frame_capture_blocked`). Fall back to `action=screenshot` for those.
- Keep the default `format=jpeg` and `images=mcp`. `images=inline` returns
  base64 inside the JSON (capped at 4 MiB) and is meant for app callers.

## Present one persistent browser view

Opening or driving a browser does not create an attachment automatically.
Copy the complete `view` object returned by `browser_session` open/status/close
into the Conversations message components. It includes the trusted Computer
install, `computer.browser_session` resource type, session ID, and renderer props.
Do not rebuild it from the calling app's install ID or strip its resource locator.

For ongoing work, attach that view once in a progress message immediately after
opening the session. Later progress messages and the final reply should refer to
the existing view without attaching it again.

If the user asks to see/show/watch the browser **while you work**, the progress
handoff is required even for a quick read: send the complete returned `view` now,
before scrolling or further browsing. Do not postpone it to final. Only a short
task with no live-view request and no progress message may attach once in final.
An explicit refresh keeps the same resource locator. The host handles pinning, floating placement and reuse.

The view follows the session while live and displays the saved final frame after
closure, including historical sessions. Pinning, hiding, resizing or unmounting
it does not extend browser lifetime. Close the browser normally when finished
unless the user explicitly asks to keep it open; Computer owns that cleanup.
The `screenshot-with-som` component remains available for an explicitly requested
annotated snapshot, using `screenshot_url` and optional `som` marks.

The older names `browser-card`, `screenshot-with-som`, `live-view`, and
`navigation-timeline` remain compatibility aliases for existing transcripts.
Use the canonical names above for new messages.

## Session cleanup

Treat browser sessions like resources you open and close.

- If you open a browser session for a task, close it when the task is done.
- Close after the final screenshot, final data extraction, or successful
  form/action completion.
- Use `browser_session(action="close", session_id=...)`.
- Do not close when the user explicitly asked to keep the browser open, when
  waiting for human input in the live page, or when the next immediate step
  still needs the same session.
- For persisted contexts, closing is the clean handoff point for saving
  provider/browser state.
- Browserbase and Steel record hosted sessions automatically. After closing,
  call `browser_recording(session_id=...)`; retry while its status is
  `processing`, then use the returned app-owned playlist URL when `ready`.
- Local, Browser Engine, and service sessions currently return
  `status="unsupported"` for recordings.

## Presentation mode for recordings

Open a session with `presentation_mode="demo"` when the browser is performing
a user-facing walkthrough or recording:

```
browser_session(
  action="open",
  backend="browserbase",
  presentation_mode="demo",
  url="https://example.com"
)
```

- The default `fast` mode is a strict presentation no-op and preserves normal
  automation timing and behavior.
- On local, Browserbase, Steel, and Browser Engine backends, demo mode adds an
  in-page cursor and click pulse, types short `computer_use(action="type")`
  text character by character, shows a brief cue over every supported
  structured control change (`upload_file`, `select_option`, `set_checked`,
  `set_temporal`, and `set_text`), and holds each completed action long enough
  to read in a live view or recording.
- Browserbase and Steel provider recordings capture the in-page presentation
  layer. Local and Browser Engine expose it in their live browser views but do
  not currently produce recordings.
- Service backends get the paced typing and holds without an in-page cursor,
  because their wire protocol does not expose a browser DOM connection.
- For visible short-form entry in a demo, click the field and use `type`. Keep
  using `set_text` for long content, rich editors, or exact bulk replacement;
  those actions remain atomic and get a post-action visual cue.
- Presentation elements use `pointer-events: none`, are hidden from
  accessibility APIs, and never focus, scroll, click, type, or dispatch browser
  input events. The real agent action and its resolved target stay unchanged.
- Presentation rendering is best-effort. If a restricted page prevents the
  overlay from being injected, the underlying action still runs.

## Web-browsing patterns

## Structured controls first

Use the specialized DOM actions before falling back to human-like
click/key sequences:

- For native `<select>`, dropdowns, ARIA `role=combobox`, `role=listbox`,
  and multiselect controls, use `computer_use(action="select_option", ...)`
  first. Do not click options one by one or use ArrowDown/Enter unless
  `select_option` fails.
- Pass the control's SoM `label` or a CSS `selector`, then the desired
  `text`/`value`; for several options use `texts`/`values`.
- Custom button comboboxes are opened and inspected automatically. If the
  requested option is unavailable, Computer returns a typed unsuccessful
  result with `control_kind`, `menu_open`, `current_value`, and
  `visible_options`; do not retry an option that is absent and
  `recoverable=false`.
- For multiselects, use `mode="replace"` to set the exact selection,
  `mode="add"` to add, `mode="remove"` to unselect, or `mode="toggle"`
  only when the requested final state is genuinely a toggle.
- For checkboxes, radios, and switches, use
  `computer_use(action="set_checked", checked=true|false, ...)` instead
  of clicking and guessing the final state.
- For long text fields, textareas, contenteditable editors, or public
  message/post composers, use
  `computer_use(action="set_text", text="...", mode="replace", ...)`
  instead of click + `Control+A` + `type`. Use `newline_mode="compact"`
  when blank paragraph gaps are not desired.
- For date/time scheduler fields, use
  `computer_use(action="set_temporal", value="2026-07-01", ...)` or
  `value="11:00 AM"` when the field can be targeted directly. Prefer a fresh
  `target_id` plus `expected_name`; an accessible name derived from a
  `<label>` is not an `aria-label` CSS attribute. Computer converts ISO dates
  for confidently detected masked text fields and returns requested/actual
  values, `format_hint`, placeholder, and browser validity. A mask that
  reverts the normal setter gets one trusted-key fallback; a remaining
  rejection includes associated semantic `recovery_targets` such as its
  Choose date button.
- If the page shows separate date and time fields, set them separately with
  their own current semantic target. Use a combined date-time value only when
  the page has one actual datetime field. If direct entry is rejected, refresh
  SoM and choose the visible calendar `role=gridcell` with its current
  `target_id` and `expected_name`. Calendar-grid clicks return the rendered
  field value and a compact `som_revision` immediately.
- If `expected_name` differs from the target's accessible name, use the
  returned `suggested_retry` only after confirming that its full name and role
  describe the intended control. The mismatch never dispatches a click.

Examples:

```json
{"action":"select_option","session_id":"br_...","label":19,"texts":["Leather seats","Front seat warmers"],"mode":"replace"}
```

```json
{"action":"select_option","session_id":"br_...","label":19,"text":"Front seat warmers","mode":"remove"}
```

```json
{"action":"set_checked","session_id":"br_...","label":7,"checked":false}
```

## Persistent contexts

Use app contexts when cookies/storage should survive across sessions.

- Create or import with `computer_context_create(name, backend?,
  provider_context_id?, persist_default?)`.
- List existing contexts with `computer_context_list()` without a `backend`
  first. That returns all saved contexts across Local, Browserbase, Steel, and
  Browser Engine. Use `backend=default` for the Computer app default provider,
  or a concrete backend only when the user explicitly asks for it.
- Reopen with `browser_session(action="open", context_name=..., backend=...)`
  or `browser_session(action="open", context_id=<app_context_id>)`.
- Prefer reopening by `context_id` from `computer_context_list`; it avoids
  guessing which provider owns the saved state. `context_name` works when the
  name is unique across providers.
- For a new saved context and immediate session, call
  `browser_session(action="open", context_name=..., auto_create_context=true,
  persist=true)`.
- Always provide a meaningful `context_name` when creating a reusable saved
  context. If omitted with `auto_create_context=true`, the app creates a
  generated fallback name for recovery, but agents should not rely on it.
- `provider_context_id` is the raw Browserbase context / Steel profile /
  Browser Engine context id. Prefer app `context_id` or `context_name` unless
  importing an existing provider context.
- `persist=false` means load the context read-only for that session.

## Proxy routing

Proxy choice is agent-driven unless the operator locked the Computer app's
proxy policy. Keep the tool contract provider-neutral:

- Omit proxy arguments, or use `proxy_mode="auto"`, when no location or
  routing requirement exists.
- Use `proxy_mode="direct"` only when the task explicitly requires bypassing
  every configured or backend-managed proxy.
- Use `proxy_mode="managed"` plus an optional two-letter `proxy_country` for
  the selected browser backend's own proxy network.
- Use `computer_proxy_profile_list()` before selecting
  `proxy_mode="profile"`. Pass the returned profile id or exact unique name in
  `proxy_profile`; never invent a profile or request its credentials.
- A profile may accept an optional two-letter `proxy_country` override and
  `proxy_sticky="rotating"|"session"|"context"`. Context stickiness requires
  an app-managed `context_id` or `context_name`, so the same browser identity
  deterministically gets the same provider session tag.
- Session results expose only the safe routing summary (mode, profile name,
  country, stickiness). Proxy URLs, usernames, passwords, and integration
  tokens are resolved privately by Computer and must never be requested or
  copied into the conversation.

**Cookie / consent banners.** Dismiss FIRST. Look for "Accept",
"Accept all", "OK", "Agree", "Got it". Some live in closed shadow
DOM but the AX-tree fallback surfaces them.

**Login forms.** Email/username (orange, topmost) → type → click
"Continue"/"Next" (green) → password if shown → submit. Some sites
skip the password step if cookies/IP are trusted.

**Floating modals** (overlay + Cancel/X at corner). Click ONLY inside
the modal's box. Sidebar / page-behind labels are visually covered.

**Inline panels** (no overlay; replaces a section of the page). Common
when clicking "Video" / "Link" / "Embed" toolbar buttons in editors —
the picker takes over the area where the body editor was. Click the
input INSIDE the panel, type, press `Enter` to commit. Most pickers
auto-commit on Enter — there's often NO visible "Insert" button.

**Search auto-suggest.** Type → `ArrowDown` + `Enter` to pick a
suggestion, or just `Enter` for the raw query.

**Lazy-loaded content.** If your target is below the fold or the
page seems incomplete, inspect the returned `scroll_regions` before scrolling.
When multiple regions can move in that direction, `target_id` is required.
Copy the intended returned ID (including `scroll_document` only when it was
actually returned); never guess it or scroll the editor just to move the page.
Use `computer_use(action="scroll", direction="down", target_id="<returned ID>", compact=true)`.
An ambiguity rejection has not dispatched that scroll. Use its structured
`scroll_regions` and recovery guidance. For a partial batch, inspect `steps`,
`completed_steps` and `failed_step`; never replay earlier completed inputs.

**Form errors.** Rejected input shows red text/icon near the field.
Read it before retrying.

**Click did nothing.** Two consecutive screenshots identical after a
click → press `Escape`, take a fresh screenshot, retry with a
different label (the click likely hit an invisible overlay).

## Composers (post / blog / comment editors)

**`/new` URLs allocate server state.** `/posts/new`, `/compose`,
`/create` create a draft on first visit then redirect to
`/posts/<id>/edit`. Each visit spawns a duplicate. Recover
IN-PLACE — don't navigate to /new again as a "reset".

**Body editor vs picker buttons.** Body = ORANGE, large empty area,
placeholder like "Start writing…". Pickers = GREEN, small icon
toolbar items that open inline panels. To type post content, click
the orange body area first; clicking pickers opens menus.

**Publish is usually two clicks.** First "Publish" opens a
confirmation step (visibility / schedule / audience). The post is
NOT live until you click the inner Publish/Confirm. After publish,
dismiss any share/success modal before reading the final URL.

## What NOT to do with chat attachments

- **Ask the operator a question.** Components are render-only. For
  human-in-the-loop input, call `pace(1h)` and emit a marker like
  `AWAITING_CODE` — the operator's reply arrives as a console-
  injected message which you read on resume.
- **Persistent dashboards.** Belong in the operator panel.
- **Replace a tool call.** Always run the tool first; the component
  summarises what the tool already did.

### Read-only navigation recovery

For a known read-only page load, use `computer_use(action="navigate", url=...,
read_only=true)`. Browserbase captures top-frame redirects and network errors,
and can retry a transient failure once in a new page in the same browser
context and provider session. A new page does not guarantee a new HTTP/2
connection. URLs in diagnostics omit credentials, query values and fragments;
CDP does not expose raw HTTP/2 reset/GOAWAY frames.

On `navigation_failed`, coverage is incomplete. Do not infer absence or create
content. Inspect diagnostics and a screenshot. Subsequent writes are blocked
until a successful explicit read-only navigation or an explicit context reopen
after inspection. Never use `read_only` to acknowledge an uncertain write.

Local Chrome can retry a transient initial connection failure twice before
navigation. No startup retry repeats a page action. When a native dropdown is
replaced during selection, Computer checks the live control and its selected
values without firing another change event.

If `action_dispatched=false` and `retryable=true`, inspect fresh targets and
correct the rejected input. In a batch, check `failed_action_dispatched` and
retry only the failed step. Never repeat earlier completed steps.

On a phone, follow "Physical mobile sessions" above instead of this section.
For a browser input with a known, specific confirmation, declare both
`recovery_selector` and `recovery_text` on the original action or click step.
For example, use `"#round-result"` and `"Round 42 recorded"`. Use a unique
selector and exact non-sensitive text that is absent before the action.
If the outcome becomes uncertain, call `computer_use` with the returned
`recovery.arguments` (`action="verify_input"`, session_id and recovery_id).
This reads the same tab and URL. Only a new, visible, unique match clears
the input block. Continue with the next step once verified. Never repeat
the original action. Screenshots, reads and manual acknowledgements cannot
clear the block. Without a verified result, inspect the outcome and reopen
the context explicitly if needed. Uploads require separate inspection.

When `upload_file` fails, the error says how far the file got:
`upload_phase` (`staging`, `resolving`, `assigning`) and `site_upload_dispatched`.
`false` means the site never received the file: reopen and retry. `unknown` (the
browser died while the page's input took the file) or `true` means the site may
already hold it: reopen the context, look for an existing draft or uploaded file,
and retry only if there is none. A successful upload returns
`site_upload_dispatched: true`.

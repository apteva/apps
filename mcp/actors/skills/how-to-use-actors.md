# Actors

Actors v0.2 adds schema version 2 crawl actors. Computer owns browser JavaScript and browser challenges; the crawl engine owns the durable URL frontier and datasets.

Use Actors to save and repeatedly execute browser workflows. Use Web separately for one-off search, extraction, crawl, research and snapshots. Actors calls Computer directly; installing Web is unnecessary.

1. Create a definition with `actors_save`. To update one, pass its `id`, or its `name` with `expected_revision`; an existing name alone is refused. Omitted `enabled` and `description` keep their saved values. Schema version 1 accepts either `steps` (the implicit `run` operation) or `operations` mapping names to `steps` and `output_schema`. Both share defaults, presets, browser options, allowed hosts and limits.
2. Use `actors_run` with `actor_id`, optional `revision`, `operation`, `preset` and `input`. It returns a queued run ID. Poll `actors_run_get`; tool submission success is not execution success.
3. Read committed rows with `actors_dataset_read(run_id, after?, limit?)`. Pass the returned `next_cursor` as `after`. Partial rows remain readable after failure. Successful runs also include private JSONL/CSV export references.
4. Save repeatable inputs with `actors_task_save`, which pins the actor revision. Run with `actors_task_run`. Editing the actor does not silently change a saved task.
5. Use `actors_schedule` for Jobs-owned schedules. Schedules pin a revision at creation and support operation, preset or preset-pool selection, input, and schedule overrides. `actors_schedules` lists them; `actors_unschedule` cancels them.

For multi-page crawls, use `actors_crawl_save` with `schema_version: 2`. Start from `examples/crawl-template.json` and replace the host, selectors, fields, routes and datasets. A crawl definition contains `seeds`, named `routes`, `datasets`, and optional `frontier` settings. Each route extracts records from CSS-selected nodes and may `follow` URL fields into another route. Crawls retry truncated rendered HTML with larger bounded responses (up to 5 MB) and reject pages that remain incomplete. Computer must support the matching 5 MB extraction ceiling; older builds still cap at 1 MB and fail incomplete. Use `actors_crawl_run`, `actors_crawl_status`, `actors_frontier_list`, and `actors_crawl_resume` to monitor or resume the durable queue. Materialized named datasets are read with `actors_dataset_query` and are keyed by each dataset's `key` field. The UFCStats file is an optional site-specific fixture used for tests and demonstrations.

Supported v1 actions: `goto`, `click`, `fill`/`set_text`, `upload_file`, `key`, `scroll`, `wait`, `wait_for`, `extract`, `paginate`, `assert_url`, `assert_element`, and `screenshot`. `read_video_frames` (Actors 0.10.0, Computer 0.16.0+, browser backends) saves frames of a page video: set `video_frames` with either `at_seconds` (up to 24 times) or `every_seconds` plus optional `start_seconds`, `end_seconds` and `max_frames` (up to 24); `min_height: 720` asks Computer to wait for a sharper rendition; frames still below it, usually the first seconds of an adaptive stream, are flagged `low_resolution`. Each frame becomes a dataset row. To look at them, call `actors_run_frames(run_id, offset?, limit?)`: it returns frame times as text and the frames as images (up to 12 per call); describe what you need in the same turn, then pass `next_offset` for more. `fill` and `set_text` accept either a CSS selector or a semantic SOM locator (`text`, `role`, `exact`, `som_only`). `upload_file` uses the same locator and accepts exactly one of `source_url`, `base64`, or `file_path`, with optional `filename` and `mime_type`; its result is returned under `media`. Use semantic locators for upload controls and composers so the action is tied to the live page. Crawl routes use rendered HTML and CSS selectors, durable URL fan-out, and dataset transforms: `trim`, `lowercase`, `integer`, `number`, `date`, `duration_seconds`, `ratio_landed`, and `ratio_attempted`. Arbitrary JavaScript and unbounded control flow are not part of the actor definition; Computer executes browser JavaScript for pages that require it.

Omit browser.backend to respect Computer's configured default. Explicit supported backend names are local, browserbase, steel, browser-engine, service and mobile, subject to that backend's browser capabilities. For a saved login, use a Computer-owned `browser.context_id` from Computer's context tools; Actors forces persistence for that context. Account signup and login are user-defined workflows. Do not put passwords or cookies in definition defaults, presets, or input: definitions and inputs are retained in run history. Templates such as `{{context_id}}` can reference a non-secret context ID.

Use assertions to detect expired login or unexpected pages. A failed login assertion fails this release's run; reconnect through Computer and explicitly retry. Do not imply that automatic authentication pause/resume exists. Account locking covers Actors runs within this installation, not unrelated Computer clients.

Runs have page/item/time limits and bounded exports (32 MiB per run). One worker executes runs within a single app process. Interrupted running work is marked failed on restart rather than automatically replaying browser actions. Click, key and pagination steps are not automatically retried. Full-run retries explicitly repeat the saved workflow; inspect any external side effects first.

All site-specific behavior belongs in user definitions. Examples are optional and are never installed on mount. There are no built-in Patreon workflows.

For hosted video posts, enter `{{video_url}}` using semantic `fill` in the site's embed URL control. Use `wait_for` with `conditions: [{"type":"media_present"}]`, optional `match: "all"` and additional URL/text/selector/target conditions, and `timeout_ms` between 500 and 30000. Unmatched or timed-out waits fail the run before publishing. A successful media wait returns embed provider, iframe URL and thumbnail URL under `media`. See `examples/video-url-publisher.json`; video providers and site controls remain user inputs. For Bunny Stream, construct the player URL from `videoLibraryId` and `guid` returned by the Bunny integration: `https://iframe.mediadelivery.net/embed/{videoLibraryId}/{guid}`. No provider-specific defaults are installed.

Form operations support semantic `set_checked` (`checked` boolean), `select_option` (exactly one of `value`, `values`, `text`, or `texts`, with optional `mode`), and `set_temporal` (`value` ISO date or displayed time). A `scroll` step accepts an observed scroll-region `target_id` and optional `expected_name`/`expected_role` guards. For the observed document region, use `target_id: "scroll_document"`, `expected_name: "Document"`, and `expected_role: "document"`; nested regions require their own current observed IDs. Omitted targets retain Computer's ambiguity checks. Extraction accepts `readability: false` to include navigation/dialogs and an optional field `pattern` (Go regexp; first capture becomes the extracted value before numeric conversion). A consequential `click` may include `once_key: "{{request_id}}"`. The key is reserved durably for that actor and operation before the attempt. Completed or uncertain attempts block later attempts using the same key, including explicit run retries; inspect the original run before intentionally issuing a different key. Keys do not guarantee the external site committed a click; use outcome waits. A click with `expected_effect: "open_configuration"` (no `once_key`) can add `opens: {conditions, match?, timeout_ms?}` (same conditions as `wait_for`): the engine waits for the dialog or picker, rechecks briefly, and clicks once more only if it never appeared and the page did not change (Actors 0.11.0). Prefer it to a bare click followed by `wait_for` for pickers and dialogs that sometimes ignore the first click.

Targeted scrolls refresh their semantic observation automatically, require the selected region to remain present with the declared identity, and forward the current semantic revision to Computer. They never substitute a different region when the selected one disappears or changes.

Since Actors 0.11.0, `inspect_views` waits (within `timeout_ms`) until a view shows item rows or its verified empty state; `ready_selector` alone no longer counts, so no extra `wait_for` is needed after navigating to a view. A list that never renders fails as "view did not finish loading".

For library/account duplicate inspection, prefer named `read_only:true`
operations using `observe_page` and `inspect_views` (Actors 0.2.16+). The engine
rejects write actions in read-only operations. Sites and account/tier rules
remain in definitions and caller input. `observe_page` returns current URL,
configured account fields, visible navigation with observed URLs and semantic
control labels. Raw extraction retries a larger HTML budget and refuses
remaining truncation.

An `inspect_views` run must be completed AND return
`coverage.inspection_complete=true`, `more_results_remaining=false`, all
required checked views, matching context/account and complete per-view end
(and configured total-count) evidence before claiming absence. Read the full
dataset with cursors; the run preview is bounded. A failed, inaccessible,
truncated, stalled or budget-limited scan preserves partial rows and incomplete
coverage. An empty partial list never authorizes a new write. Reconcile any
existing exact record URLs and prior accepted write runs independently. Never
switch contexts or use a generic run to bypass a failed inspection.
Since 0.5.1, `inspect_views` navigations are sent to Computer as `read_only`
(Computer 0.9.2+ may retry a transient Browserbase failure once in a fresh
page). A navigation that still fails ends the run with incomplete coverage;
inspect it instead of re-running a write.

Read that coverage from the compact receipt. The final `actors_dataset_read`
page of a finished run (`has_more=false`) includes `run_summary`, and
`actors_run_get` with `detail:"summary"` returns the same receipt: status,
operation, actor revision, timings, `dataset_count`, failure and effect evidence,
and compact `coverage` (required/checked views, per-view `unique_items` and
`expected_total`, completion, remaining-results flag, identity, context, end
evidence and the final pagination round). It omits the definition snapshot,
input, preview rows, traces and per-round pagination IDs; use the default
`detail:"full"` only for diagnostics. A page without `run_summary` is either not
the last page or belongs to an active run, never proof of completion.

Collection reads can use `read_views.entry_query` for safely encoded URL parameters and `views[].use_entry_page:true` for a URL that is already the desired collection. `empty_text_pattern` verifies an empty-state message. Next-control pagination can use `end_when_next_absent:true` with an exact SOM name and DOM `next.selector`; absence must remain stable after the verified view is ready. Read pagination reveals controls through verified document scroll targets and revalidates `navigation_only` in Computer before clicking.

Fields with `many:true` and a selector return ordered arrays, including attributes and resolved URLs. `assert_values.equals_exact` preserves case and whitespace; `greater_than` and `greater_than_field` can establish that a saved server record is newer than a pre-action baseline. See `examples/adultfolio-control.json` for an editable messaging workflow with identity, recipient, idempotency and saved-message checks.

`greater_than_or_equal` and `less_than_or_equal` enforce inclusive numeric bounds against literal or runtime values; missing, nonnumeric and nonfinite values fail. A consequential click may set `once_scope` to share its durable `once_key` namespace with another operation in the same actor. Without it the namespace remains the operation name. Keep both the scope and logical request key stable across revisions and retries. A failed/uncertain send must be reconciled with a read-only saved-record verifier; an unsuccessful Computer result is never proof that no action occurred.

Read-only operations may opt into `read_views.allow_partial:true` for a bounded page preview. Only a verified page/pagination bound can return a successful partial result; inaccessible views, identity mismatches, stalled pagination and truncation still fail. The output remains explicitly incomplete and cannot authorize a write or `select_record`. Pagination max_pages accepts a template, allowing caller-controlled page windows.

Inspect a pinned actor with `actors_get(id, revision)`; use its returned `retrieved_revision` and operation names, not the latest actor description, when assessing support. A missing revision is a failure.

A repair uses `actors_run_recover`, not a changed request/idempotency key. First inspect the failed run and explicitly review the replacement revision. Obtain a fresh complete read-only duplicate check using the replacement's configured recovery inspection operation in the original context, reading every dataset cursor. Pass `id`, `revision`, `reviewed:true` and `duplicate_check_run_id`. Unknown or successful original outcomes, consequence reservations, wrong contexts, incomplete/stale coverage or matching records block recovery; never bypass these checks. Recovery retains logical inputs and once keys and performs another fresh inspection as a linked child run before continuing.

## Saved logins (contexts)

`actors_context_list(actor_id?)` shows which saved logins an actor can run as.
Saved logins are Computer contexts; Actors stores only their ids. Each entry has
`context_id`, its Computer `name` and `backend` (`in_computer:false` when Computer
no longer has it), `used_by` (actors, `default`, and preset names whose
`context_id` resolves to it), `last_run`, and `last_completed_run` with that
run's scalar `expected_*` inputs, such as `expected_store_id` or
`expected_creator_identity`. An operation that asserts those values only
completes when the page matched, so they name the account the login last
proved to be. Omit `actor_id` to also list saved contexts no actor uses yet.
It scans the 2000 most recent runs (`runs_scanned`) and returns no
credentials. If Computer cannot be reached, entries still come back from
definitions and runs, with `computer_error`.

Prefer one preset per account (its `context_id` plus the `expected_*` identity
inputs), so callers choose an account by preset name instead of a raw context id.


For a pinned named operation, call `actors_get(id=..., revision=..., operation=...)`.
Read the complete compact operation and its shared execution settings; verify
`retrieved_revision`, `complete` and `step_count`. Do not infer that an operation
is absent from a large full-definition preview. A missing operation/revision or
incomplete response must stop execution; never substitute the latest pin.
Unqualified `actors_get` and `actors_list` are bounded metadata discovery only.
Follow their operation/list cursors when present. Full JSON editing/debugging
requires `actors_definition_export` with an explicit revision. Export chunks
must be fully assembled and hash/byte-count verified. An oversized exact
operation returns `complete:false` and its export reference, never partial
steps; ordinary workers should obtain only the named operation they need.

For approved label aliases, `assert_values` accepts an exact `canonical_map`
with `equals`/`equals_field`; preserve raw extracted labels, and inspect
`assertion_evidence`. Unknown labels are errors. Never infer provider equivalence.
Use `effect_phase:"prepare"` only on a guarded opener click that opens a
reversible dialog. Preserve Computer's effect classification: a financial
opener still requires financial acknowledgement; an open_configuration click
omits irreversible acknowledgement. `click_verified` cannot be preparation. Use `commit` on the
guarded final consequential click. Inspect both progress flags and effects; a
preparation guard is still not authorization for automatic retry/recovery.

For incremental inbox reads, use the operation's opt-in continuation support.
Pass `output.continuation.ref` back as `input.continuation_ref` at the same actor,
revision, operation and context before expiry. This continues the live read;
keep prior datasets because resumed rows are a delta. An expired, consumed,
changed or unavailable cursor is an error; do not silently start again. Close
unused refs with `actors_read_close`. Inspect `coverage.views[].pagination`
for target identity, before/after IDs, loading, errors and stop_reason.
`no_change_control_present` means incomplete history, never end-of-history.

For native-image verification (0.2.37+), use `observe_json` to read saved typed
attachment references and ordered IDs in the authenticated browser. Do not infer
attachment count/order from generated classes, thumbnails or CDN paths. Verify
exact count, distinct IDs, filenames/readiness and unchanged IDs after reload.
`document_evidence` and `failed_condition` retain useful native-media diagnostics.

Existing-draft recovery requires the creation operation's `recovery.existing`
contract, a fresh complete `duplicate_check_run_id`, and a fresh read-only
`resource_check_run_id`. `actors_run_recover` binds the same draft to the failed
run's original uploads, copy/access inputs and durable effect scope. Use named
`inspect_image_draft`/`inspect_gallery_draft` and the corresponding saved-draft
preflight. Dedicated `publish_*_draft` operations are `recovery_only`; never call
ordinary retry/new creation to recover media. Keep Catalog originals and process
actual-live predecessor requirements. See `examples/patreon-native-image-drafts.md`.


Reviewed same-draft copy amendments (0.2.39): `actors_run_recover` may receive
`reviewed_copy` only for explicitly approved text fields declared by the selected
revision's `recovery.existing.reviewed_copy_fields` (input to observed-field map).
First use a separately reviewed draft-only preparation operation, then run the
canonical read-only resource inspection with the amended text and original other
inputs. Its exact observed-value assertion and fresh completed run are required.
The recovery records original/amended text in provenance; duplicate identity,
creator, access, ordered media and original publish-once keys remain fixed.
No copy amendment is allowed in ordinary recovery or in the commit-only resume
operation. This capability does not itself authorize editing or publishing.

Named operations may declare `browser` to fully replace the actor browser configuration (no field inheritance). Use a distinct runtime variable such as `{{onboarding_context_id}}` for onboarding. `required_explicit_inputs: [onboarding_context_id]` rejects missing, null or blank values before browser allocation; defaults, presets and schedule overrides cannot satisfy it. The caller creates an isolated saved Computer context and supplies its non-secret ID. `actors_get(..., operation=...)` returns the effective browser and explicit input requirements. Existing operations continue using shared browser settings. This does not provide credential storage or automatic email verification: keep passwords and verification tokens out of actor input and snapshots.

For credential fields, use `fill_secret` with a normal locator and a non-secret `secret_ref`. The reference resolves only at dispatch from encrypted install `browser_secrets`, indexed first by project ID, then reference. Each entry requires `value`, exact `context_id`, exact HTTPS `host`, and RFC3339 `expires_at`; missing/expired/cross-project/cross-context/cross-host references fail before input. Literal `text`/`value` and optional secret fills are rejected. Raw values are not added to definition/input snapshots; fill errors suppress text-bearing backend diagnostics, and Actors screenshots are disabled after secret input. Computer/provider recording and telemetry have their own retention rules. Keep credential selectors out of extraction fields. Email retrieval, secret provisioning and signup-state reconciliation belong to the caller/process, not to site-specific engine code.

For an emailed verification link, `goto_secret` uses the same expiring secret reference after opening the bound saved context. It permits only HTTPS on the current bound host, suppresses URL-bearing errors and in-flight progress, and retains only the resulting origin (no path, query or fragment). Secret input and navigation steps are not automatically retried.


## Mobile screen workflows (v0.4.0)

Requires Computer 0.8.0 and its Mobile binding (Mobile 0.3.2+). Select
`browser.backend: mobile` with `device_id`, `target`, or a Computer-owned
Mobile `context_id`. A target uses `kind: mobile`, `device_id`, optional
`platform`, `physical`, and `mode: screen`. Saved contexts bind the exact device
and project. They reuse shared device/app data; they do not isolate accounts
or restore snapshots. Use explicit `launch_app` steps instead of target.app_id.
Browser proxy, viewport and emulation settings are unavailable for Mobile.

```json
{
  "schema_version": 1,
  "browser": {"backend": "mobile", "target": {"kind": "mobile", "device_id": "YOUR_DEVICE_ID", "mode": "screen"}},
  "allowed_hosts": ["example.com"],
  "limits": {"max_duration_seconds": 180, "step_retries": 0},
  "steps": [
    {"action": "open"},
    {"action": "goto", "url": "https://example.com/"},
    {"action": "screenshot", "label": "Mobile page"}
  ]
}
```

`open` acquires a session without navigating; a first `goto` also opens one.
Actors checks the complete operation against Computer's returned capabilities
before sending navigation or input. Supported steps: `open`, `goto`,
`screenshot`, `wait`, `tap` (`x`, `y`), `swipe` (`x`, `y`, `to_x`, `to_y`),
`type` (`text`), `key` (`key`), `scroll` (`direction`, `amount`), `home`,
`launch_app`/`stop_app` (`app_id`), and local `assert_inputs`.
Coordinates are integer pixels in a fresh Computer screenshot, including zero;
they may be templated. Keys are capability-dependent (`home`, `enter`, and
Android `back`). Empty allowed_hosts is permitted for native-only operations;
web navigation still requires an allowed host. Screen inputs are unavailable
in read_only operations.

DOM/SoM locators, extraction, form controls, uploads, semantic consequence
guards and crawls are rejected for Mobile. Existing selector-based actors,
including KDP, require a browser backend. Screen inputs have no semantic target
verification; inspect screenshots to choose coordinates. Mobile steps are not
automatically retried. A failed or timed-out input retains possible external
write/reconciliation evidence before any explicit retry.

Runs resolve saved contexts to device IDs before enqueueing. Different contexts
for the same phone share a device queue lock across projects; unrelated devices
and browser sessions can use other worker slots. If a saved target changes while
queued, execution fails before opening a session. Failed cleanup quarantines the
device until its existing lease expires. Mobile itself also owns device leases
across other callers. Run details show the resolved device and normal queue and
execution timing. Closing a session preserves device app data.

When another caller (an agent using Computer, a Mobile test run) holds the
phone, the open step waits for it (Actors 0.15.0 with Computer 0.19.0+): up to
`browser.device_wait_seconds` (0 to 300; 0 fails at once), default 120 s, and
never past the run's remaining time minus 30 s. The run's progress shows that it
is waiting for the phone. If the phone stays busy the run fails with
`mobile_device_busy: phone <device> is in use by another session (waited N s)`;
nothing was opened, so `actors_run_retry` is safe. Other Computer startup
results (for example `mobile_authorization_required`) fail with their own code
and message. Older Computer releases don't wait: Actors opens once more without
the wait and fails at once if the phone is busy.

Native Mobile steps (0.5.0) act on accessibility elements, not coordinates:
`native_assert`, `native_wait`, `native_tap`, `native_tap_badged`,
`native_tap_if_present`, `native_type`, `native_replace`,
`native_type_secret` and keypad `native_type_private`. Every step names
`native_app` and 1–12 `native_required` on-screen markers; input steps need an
exact `native_target`. Secret steps need `private_screen: true`, a saved
`browser.context_id`, and a `browser_secrets` entry bound to that context and
`native_app` (no host). Private operations save no screenshots. Computer must
report the native actions in its Mobile capabilities or the run fails before
input.

Android selection (Actors 0.9.0, Computer 0.15.0, Mobile 0.8.0):
`native_select` sets a radio/checkbox `native_target` to `native_state`
(default true) and only taps when needed; `native_scroll_to` swipes inside
`native_container` (`direction` down/up, `max_swipes` 1–20) until
`native_target` is visible; `native_checked: {"<selector>": true}` on any native
step refuses to act unless those controls have that state. Use row-scoped
selectors like `"{{name}} >> android.widget.RadioButton"` to pick a row by its
label; templates render in guard keys. Guard a final submit tap with
`native_checked` so the run cannot submit a default or stale selection.

List reads (Actors 0.12.0, Computer 0.17.0, Android): `native_read_list`
reads the visible text of one `native_container` list without tapping and
saves one dataset item per row in `verified_field` (row strings joined by
newlines). Pick `native_rows`: `items` for list entries such as feed posts,
`clickable` for tappable rows such as search results, `text` for one item with
the whole list such as a profile. Page with `max_swipes` (0–10) and
`direction`; bound with `max_items` (1–50, default 20); use `min_items` to fail
on an empty or short list. A screen change while paging fails the step and
saves nothing. `native_replace` now takes up to 4096 bytes of single-line
Unicode (Computer 0.17.0, Mobile 0.11.0). Android `native_type` accepts
1–3000 bytes of printable ASCII excluding percent with Computer 0.22.0+.
LF line breaks require a multiline field and Mobile 0.14.0+. Keep
`native_required` markers stable and check the draft with `native_values`.
Inspect interrupted input before retrying. iOS keeps its 256-byte single-line limit.

Native sends and list entries (Actors 0.13.0): put `once_key:
"{{request_id}}"` (optionally `once_scope`) on the `native_tap` that sends,
posts or pays; a repeated key is refused before the tap, even after a failed
or uncertain attempt, so read the app's state before issuing a new key. Check
the destination with `native_values` before that tap. To tap one entry's copy
of a control repeated in every list entry (a feed post's Comment), add
`native_container` to `native_tap` or `native_read` and use `"{{author}} >>
Comment"`: ITEM must be in exactly one entry of that list (Computer 0.18.0+).
Scroll to it first with `native_scroll_to`, the same target and
`native_rows: "items"`.


### Platform variants

An operation may use `variants` keyed by `ios`, `android`, or `web` instead of
`steps`. Inspect `actors_get` with actor ID, revision, operation and `platform`
for that implementation. Run the same logical operation with `input.platform`
or an existing platform preset. Omitted platform is inferred only from the
configured browser/device/context. Missing variants and mismatches fail before
session allocation; do not fall back to another platform or replay a write.
Only the selected implementation needs its input variables. Runs pin its steps
and exact context/device and report `platform` in receipts. Implementations
still need supported Computer/Mobile actions and separate outcome verification.

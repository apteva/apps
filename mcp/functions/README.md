# Functions 1.31.0

**New in 1.31.0:** a per-function `capture` setting (`full`, `metadata`, `none`) limits what call history stores of each call's data, and `functions_invocations_purge` clears earlier calls. See [Captured call data (1.31.0)](#captured-call-data-1310).

**1.30.0:** the panel drops its Storage tab and storage banner (storage health stays in the API, `functions_storage` and `storage.alert` events); capacity settings are under Performance.

**1.29.0:** legacy databases convert themselves so freed space returns to disk; see [STORAGE_MANAGEMENT.md](STORAGE_MANAGEMENT.md#automatic-conversion-129).

**1.28.0:** a redesigned panel. See [Panel (1.28.0)](#panel-1280).

**1.27.0:** invocation cleanup keeps up with busy installs, and retention is an install setting. See [Invocation history on busy installs (1.27.0)](#invocation-history-on-busy-installs-1270).

**1.26.0:** performance reports stay fast on large histories. See [Performance reports on large histories (1.26.0)](#performance-reports-on-large-histories-1260).

**1.25.0:** `functions_invoke` can fail like an ordinary tool. See [Failing calls and parsed responses (1.25.0)](#failing-calls-and-parsed-responses-1250).

**1.24.0:** invocation history privacy. See [Stored responses and log access (1.24.0)](#stored-responses-and-log-access-1240).

**1.23.0:** authenticated invocations and Function URLs can run a stage. **1.22.0:** named stages. See [Stages (1.22.0)](#stages-1220).

**New in 1.20.0:** snapshot restore. When an Apteva runtime is restored from a
snapshot, the app SDK moves every `project_id` to the new runtime before
Functions mounts; function, version and invocation ids do not change, so API
routes and principals that name function ids keep resolving, and copied build
artifacts are reused. The restore hook maps the installation ids in invocation
policies (`authenticated_callers[].installation_id`) and audit identities to
the restored installs, rewrites environment values and issuers that embed the
old runtime's public URL, and points `build_dir` at the copied artifact.

**1.19.0:** new functions reuse healthy workers after authenticated and ordinary requests.
Existing functions preserve their previous isolation behavior. See
[worker isolation and warm targets](TRUSTED_INVOCATIONS.md#isolation-audit-and-session-lifecycle).

**Fixed in 1.17.1:** project-wide cursor reads use a dedicated
project/ID index and fetch telemetry only after selecting the page. First index
creation requires a maintenance window; see [query behavior, rollout and measured
validation](HISTORY_PERFORMANCE.md).

**New in 1.17.0:** project-wide Live logs with error and function filters,
expandable invocation details, live/pause controls, and a configurable Function
activity widget. Add the widget to Home or a custom Page. Custom Page support
requires Apteva **0.82.1** or later.

**New in 1.16.0:** performance rankings and slow-call diagnostics in the panel
and MCP. Compare call volume, total execution time, average/p95 latency,
queue waits and errors over a selected period, then inspect individual calls.
`functions_performance`, `functions_slow_invocations` and the expanded
`functions_logs` response provide the same diagnostics to agents.

**Fixed in 1.14.1:** business event fields such as a new user’s `password` pass through unchanged. Credential validation applies to identity claims; authenticated request bodies remain excluded from invocation history. Trusted admission and nested propagation remain enforced.

**New in 1.14.0:** generic trusted principal admission, bounded nested propagation, and invocation identities. Existing invocation methods remain available by default. See [the caller contract, configuration, and compatibility notes](TRUSTED_INVOCATIONS.md).

**New in 1.13.0:** parallel execution/downstream accounting without CPU-learning gates; unset function concurrency follows resource capacity while explicit policies and all recovery, streaming, and capacity APIs are preserved. See [behavior and tests](AUTOMATIC_ADMISSION.md).

**New in 1.11.3:** configurable soft protocol-buffer admission, bounded bursts and queueing, with API and themed panel controls. See [protocol settings and local evidence](SOFT_PROTOCOL.md).

**New in 1.11.2:** indexed active-work recovery, process ownership, and runtime startup/drain APIs. The companion platform handover change is not released with this app. See [startup recovery and validation](STARTUP_RECOVERY.md).

**Fixed in 1.11.1:** nested calls can borrow unused shared protocol-buffer capacity beyond their protected allowance, while the hard total limit remains enforced. See [regression evidence](NESTED_PROTOCOL_VALIDATION.md).

**New in 1.11.0:** memory admission defaults to **soft**: measured Linux worker usage plus a safety margin determines capacity, while per-worker cgroup limits remain hard. Full allowances are retained for starting or unmeasured workers. Strict reservation remains an explicit option. See [capacity settings and API](CAPACITY_API.md#soft-memory-admission-default) for migration behavior, pressure errors and safety bounds.

Lambda-style serverless functions for Apteva. Each function is an
immutable, built **version** served by a pool of **warm worker
processes**: the runtime boots once, loads your handler, and then
serves invocations over a socketpair — no per-request process spawn,
cold starts only when no suitable worker is available.

## Captured call data (1.31.0)

Every call is recorded in `function_invocations`. By default the record keeps
the first 4 KiB of the input event, up to 64 KiB of the response (as
`store_responses` allows), 16 KiB of console output and the error message,
in plain text, until retention removes them. For functions that handle
personal data, set `capture` on `functions_create` / `functions_update` or in
the panel's function Settings:

| `capture` | Input event | Response | Console output | Error | Caller identity | Status, timing, exit code, trigger |
| --- | --- | --- | --- | --- | --- | --- |
| `full` (default) | kept | as `store_responses` allows | kept | kept | kept | kept |
| `metadata` | not stored | not stored | kept | kept | kept | kept |
| `none` | not stored | not stored | not stored | error type only (e.g. `timeout`, `error`) | not stored | kept |

- **Use `none` for any function that receives personal data.** Console output
  and error messages often echo the input (an upstream integration error
  usually quotes the request), so `none` keeps neither. With `metadata`, the
  function's author is responsible for not logging personal data.
- `capture` is the outer limit: `metadata` and `none` override
  `store_responses`; under `full`, `store_responses` decides response bodies
  as before.
- The caller always gets the full result; only the stored copy changes. The
  call row itself is always kept: with only its metadata, it is the audit
  record. It stacks with retention: whatever is captured is still removed
  after the retention days.
- Records say what they left out: `capture` and `payload_note` on
  `functions_invocations` / `functions_logs`, and a note in the panel's call
  details instead of empty fields.
- Changing `capture` never touches earlier calls. To clear them, run
  `functions_invocations_purge` with `id` (or `name`) and optionally `before`
  (RFC 3339 time or `YYYY-MM-DD`, default now). It clears the input, response,
  console output, error message, resource records and caller identity of that
  function's finished calls, keeps the rows as summaries, and runs with
  SQLite `secure_delete` so the cleared content is overwritten in the file.
  It then empties the WAL (old page copies) if no reader holds it within a
  second, and reports `wal_cleared`; when false, later checkpoints overwrite
  them. Copies already in backups are not affected.

## Panel (1.28.0)

- **Functions** (default tab): every function with its calls, errors, p95
  time over the last 24 hours, and when it was last called. Search from the
  header; filter by Active, Disabled, Failing (errors in 24 h) or Unused (no
  call in 30 days); sort by any column. Call numbers come from the
  performance report (the 200 busiest functions) and `GET /last-calls`.
- **Function page**: opens in place of the list, with Overview (24-hour
  numbers, runtime readiness, recent calls), Code & versions (live code,
  versions, build failures, deploy), Stages, Settings (Function URL,
  environment, limits, stored responses, enable/disable, delete) and Test
  (invoke console).
- **Activity**: the live call log, with relative times, errors highlighted,
  and call details in a side drawer. The badge shows when the newest call
  was made.
- **Performance**: function ranking and slow calls, with capacity and memory
  settings at the bottom.

Storage health is not shown in the panel (since 1.30.0); read it with
`GET /storage` or the `functions_storage` tool.

`GET /last-calls` returns `{"last_calls": {"<function id>": "<started_at>"}}`
for the project, one indexed lookup per function.

## Invocation history on busy installs (1.27.0)

Each call is stored as an invocation record. Cleanup removes details after
`success_details_days` / `failure_details_days` and whole records after
`invocation_retention_days`. Before 1.27.0 it cleared at most one small batch
per step every 5 seconds, so an install with thousands of calls a minute
never caught up and its database kept growing. Cleanup now keeps taking short
batches until nothing is due or its budget is spent, and runs with a larger
catch-up budget while rows are due. See
[STORAGE_MANAGEMENT.md](STORAGE_MANAGEMENT.md#keeping-up-with-busy-installs-1270).

**Install settings.** `invocation_retention_days` (default 30),
`success_details_days` (default 7; 0 stores successful calls as summaries),
`failure_details_days` (default the history days) and `storage_warn_gib`
(default 10) can be set per install. Empty keeps the default or the matching
`APTEVA_FUNCTIONS_*` environment variable.

**High-volume functions.** Set `store_responses: errors_only` on a function
whose successful calls need no history, such as UI data endpoints. Its
successful calls keep only their summary (status, timing and response size);
failed calls keep everything. Before 1.27.0 errors_only dropped only the
response body.

**Existing large databases.** Faster cleanup stops the growth, but SQLite does
not shrink a file by itself unless it was created in incremental auto-vacuum
mode (`functions_storage` shows `auto_vacuum`). Returning the space of an
already large file takes a one-time `VACUUM` with the app stopped, as described
in STORAGE_MANAGEMENT.md.

## Performance reports on large histories (1.26.0)

`functions_performance` and `functions_slow_invocations` read only timing
columns. Before 1.26.0 they could time out on a project with millions of
calls, even when filtered to one function:

- The function filter was written so SQLite could not use the function's
  index, so a single-function report walked the whole project's window.
- `execution_ms`, `queue_ms` and the other timings were added after the event,
  response, stderr and error columns, so reading them loaded each row's stored
  payload.

1.26.0 adds the function filter only when a function is named, and replaces
`ix_inv_fn` and `ix_inv_proj` with `ix_inv_fn_timing` and `ix_inv_proj_timing`.
They have the same leading keys plus the timing columns, so both reports run
from the index alone and the number of indexes is unchanged. The slow-calls
report picks its page from the index first, then loads only those rows.

Report queries stop after 8 seconds, or a second before the caller's own
deadline. A report that runs out of time returns `query_too_slow: … narrow
since/until or name a function` instead of `context deadline exceeded`.

**Upgrading a large install:** the first start of 1.26.0 builds both indexes
before the app serves calls, reading every invocation row while holding the
database write lock. On a large history this takes minutes. Upgrade in a quiet
window, as described in [HISTORY_PERFORMANCE.md](HISTORY_PERFORMANCE.md).

## Failing calls and parsed responses (1.25.0)

By default `functions_invoke` returns every finished run as a successful tool
call, and the caller reads `status`. Two opt-in arguments change that:

- `fail_on_error: true` returns a tool error when the run ends with any
  status other than `ok` (`error`, `timeout`, `canceled`,
  `upstream_timeout`). Callers that only check for errors, such as app actions
  and Jobs `app_tool` targets (and `CallAppResult` in Go), then see the
  failure. The message is
  `function <name> failed: status <status>, invocation <id>[, <error>]`. It
  never includes console output; the handler's error text is filtered for
  keys and tokens and capped at 512 bytes. The invocation is recorded as
  usual, so `functions_logs` with that id shows the details.
- `parse_response: true` adds `response_json`, the handler's output parsed
  as JSON, next to the unchanged `response` string, so callers can use paths
  such as `response_json.addon`. It is left out when the response is not
  JSON. It is opt-in because it doubles the result size, and results are
  limited to 8 MiB.

```json
{"app_name": "functions", "tool_name": "functions_invoke",
 "args": {"name": "mail-provision", "fail_on_error": true, "parse_response": true,
          "event": {"account_id": "{{account.id}}"}}}
```

`functions_invoke` does not take an `idempotency_key` argument; pass one
inside `event` if the handler needs it.

## Stored responses and log access (1.24.0)

- **Authenticated calls** (`functions_invoke_authenticated`) no longer keep
  their response body in invocation history, just as their request was
  already omitted. The record keeps status, `response_bytes` and timings, and
  `response_omitted` says why the body is missing. The caller always receives
  the full response.
- **`store_responses`** per function (`functions_create` / `functions_update`,
  panel settings): `auto` (default: unauthenticated bodies kept, authenticated
  not), `never`, `errors_only` (failed calls only) or `always`. Bodies stored
  for authenticated calls or under `errors_only` have anything that looks
  like a key or token (credential-named fields, Bearer/Basic values, common
  key and JWT shapes) replaced with `[redacted]`. This is a best-effort
  filter: a secret with no recognizable name or shape is kept, so use `never`
  for functions that return secrets. Console output and error text of
  authenticated calls get the same filter.
- **Retention:** `APTEVA_FUNCTIONS_SUCCESS_DETAILS_DAYS=0` keeps summaries
  only for successful calls. Cleanup timings, adaptive batching and the
  `storage.alert` event are described in
  [STORAGE_MANAGEMENT.md](STORAGE_MANAGEMENT.md#cleanup-budget-1240).
- **`logs.read` permission:** `functions_logs` (request, return value,
  console output, error, caller identity) requires it. Invocation lists
  (`functions_invocations`, `GET /invocations`) no longer include caller
  identity; performance and slow-call tools were already summary-level. Grants apply to agents and app callers; the dashboard's
  invocation detail view is unchanged. With the platform's default allow
  policy nothing changes until an agent's grants deny `logs.read` or its
  installation defaults to deny.
- Migration 013 only adds columns (no rewrite, no maintenance window).

## Stages (1.22.0)

One stable function keeps immutable versions; a **stage** is a free-text
name (for example `staging`, `production`) that points the function at one
version and carries its own settings. A release is: deploy a version
without going live, promote `staging`, test, then promote `production` to
the same version. Functions without stages behave exactly as before.

Stage names match `^[a-z0-9][a-z0-9-]{0,39}$` and carry no built-in meaning.
Each stage stores `version`, `previous_version`, `vars` (string map layered
over the function `env`; stored and masked the same way as `env`), optional
`access` and `limits` overrides (`timeout_ms`, `max_memory_mb` and the
function `limits` fields; omitted fields inherit the function), `status`
(`active` | `paused`) and `rev` (bumped on every change).

Tools (also on HTTP, shown in brackets):

- `functions_stage_set {function, stage, version?, vars?, access?, limits?, status?, expected_rev?}`
  creates a stage (`version` required) or updates its settings. It never
  changes an existing stage's version. Same settings again is a no-op.
  [`POST /functions/<id>/stages`]
- `functions_stage_list {function}` [`GET /functions/<id>/stages`]
- `functions_stage_delete {function, stage, expected_rev?}`; a missing stage is
  a no-op. [`DELETE /functions/<id>/stages/<stage>`]
- `functions_stage_promote_many {stage, items: [{function, version, expected_rev?}]}`
  points one stage of several functions at new versions in one transaction;
  any bad item (missing function, version or stage, unready version,
  duplicate, `expected_rev` mismatch) changes nothing. One item is a single
  promote. The replaced version becomes `previous_version`. Promoting to the
  current version is a no-op. [`POST /stages/promote`]
- `functions_stage_rollback {stage, functions: [name | id | {function, expected_rev?}]}`
  moves each stage back to its previous version, all-or-nothing; it fails if
  any has no previous version. Current and previous swap, so a second
  rollback undoes the first. [`POST /stages/rollback`]
- `functions_versions_prune {function, keep}` deletes old versions, keeping
  the newest `keep` plus the active version, every version a stage references
  (current or previous) and versions a worker is using.
  [`POST /functions/<id>/versions/prune`]
- `functions_deploy {..., activate?}`: `activate: false` builds and
  boot-validates the version without making it active. A deploy never moves
  a stage. Identical content (source hash, `package_json`, source reference)
  returns the existing ready version with `reused: true`; with
  `activate: true` that version is activated instead of building a copy.

`function` accepts a name or an integer id. `functions_get` lists a
function's stages. Invocation history, `functions_logs` and slow-call
reports record the `stage` and `version_id` of each call.

Invocation rules:

- `functions_invoke {name, stage}` (HTTP: `/fn/<name>?stage=`) runs the
  stage's version with function `env` + stage `vars`, and stage `access` /
  `limits` overrides. An unknown stage is an error (no fallback) and a
  paused stage refuses. `version` instead runs that ready version with the
  function's own settings. `stage` and `version` are mutually exclusive;
  neither runs the active version as before. Workers see
  `APTEVA_FUNCTION_STAGE`.
- Nested calls (`context.call("functions", "functions_invoke", ...)`) inherit
  the caller's stage when the callee has a stage of that name (a paused one
  refuses); otherwise the callee runs its active version. An explicit
  `stage` or `version` in the nested input wins.
- Each stage or pinned version runs in its own worker pool keyed by version
  and effective configuration, so different stage settings never share a
  worker. Changing or promoting a stage retires its workers. Stages are not
  warmed proactively; their artifacts are prepared on first call.
- 1.23.0: `functions_invoke_authenticated` accepts the same `stage` /
  `version`. Admission (invocation policy, principal `function_ids`) is by
  function id and covers every stage of that function. Function URLs serve
  the active version unless `function_url.stage` is set; the stage is part
  of the URL's configuration, never chosen by the public caller. An unknown
  stage answers 404 and a paused one 409.

## Build diagnostics in 1.10.1

Go telemetry is disabled inside the isolated build home. Build errors preserve cancellation/disk-watchdog causes and cgroup memory/OOM/PID counters before cleanup; standard-library cache preparation uses the same sandbox limits. Pair with Fleet 0.10.9 for deployment calls with a 150-second budget. See [findings and regression evidence](FLEET_BUILD_REPORT.md).

## Capacity and integration deadlines in 1.10.0

See [Capacity and memory API](CAPACITY_API.md) for per-call measurements, live function usage, configurable admission limits and integration deadlines. The Functions changes ship in 1.10.0. End-to-end provider cancellation also requires the accompanying server patch; upgrading Functions alone does not update the gateway.

## Runtime preparation in 1.9.0

Active functions have their runtime artifacts prepared after startup and checked
again every 30 seconds. Preparation rebuilds missing or incompatible artifacts
from the immutable source snapshot. Explicit priority functions run first,
followed by public Function URLs and other active functions.

Proactive process warming defaults to zero. Deploy and rollback still boot a
process to validate the handler before activation. Without a warm target that
validation process is retired, and workers started by actual requests can stay
in the idle pool until their idle timeout or until capacity is needed.

Set `limits.warm_workers` on a function to maintain an optional idle target.
It is best effort, capped by `limits.max_idle_workers` when set, and subject to
the shared process, memory and background preparation limits. Live requests can
evict idle workers under pressure. Warming runs module initialization or Go
`init()` and never invokes the request handler.

Function list/detail responses expose `runtime_readiness` independently of deployment `build_status`:

- `preparing`: waiting or preparing the active version/configuration.
- `prepared`: artifacts are available; worker boot has not been validated (build-only operation).
- `ready`: current artifacts are available and worker boot was validated.
- `failed`: preparation failed; `error` explains what to fix before retrying.
- `inactive`: disabled or has no active deployment.

The object also includes `version_id`, `fingerprint`, `build_ms`, `worker_start_ms`, `boot_validated` and a snapshot of `warm_workers`. Ready does not guarantee a worker remains warm: normal idle eviction only starts a process on the next request, without recompiling. App `/health` covers the management service; callers switching critical endpoint traffic should check that function's runtime readiness first. Requests arriving before readiness can wait on the shared background preparation job within their invocation deadline. Canceling one request does not cancel preparation for other callers. Queue saturation is explicit and bounded.

Use `functions_prepare` with `id` or `name`, optional `warm` (default true), and `wait` (default false). `warm:false` prepares artifacts only; `warm:true` also validates/starts a worker. HTTP equivalent: `POST /functions/<id>/prepare?project_id=<project>&warm=true&wait=true`. The response contains `runtime_readiness`; a successful HTTP response acknowledges the operation, so check its state. Failed preparation can be retried after correcting the cause. This operation creates no invocation row and does not call the handler. Dependency installation scripts, Node module initialization, and Go `init()` may execute during build/boot; it is not a guarantee of zero external side effects.

Persistent artifacts live below `APTEVA_DATA_DIR/functions-build`. Without `APTEVA_DATA_DIR`, the temporary cache cannot survive restart. Fingerprints are runtime-specific and use executable contents instead of absolute paths or timestamps; an unrelated Go/npm change no longer invalidates dependency-free Node artifacts. The 1.9.0 fingerprint format causes a one-time background rebuild of older artifacts. Relocated compatible artifacts are reused and saved build paths refreshed. Legacy repository source snapshots can be recovered from verified relocated artifacts. Restore the database and its artifact storage together, then restart the app.

Operator settings:

| Setting | Meaning |
|---|---|
| `APTEVA_FUNCTIONS_PREPARE_WORKERS=2` | Background preparation concurrency (1–8), additionally bounded by global build/worker/memory limits |
| `APTEVA_FUNCTIONS_PREPARE_FIRST=project/name,project/other` | Explicit dashboard/webhook entry points to prioritize before other functions |

Preparation queues hold at most 32 priority and 64 ordinary jobs. The scanner reads functions in pages of 100 and applies backpressure. `/capabilities` includes the current preparation queue length and actual artifact build count. No new database migration is required for 1.9.0.

The panel exposes preparation controls, actionable failures, runtime readiness and invocation timings. For 1.9.0 invocations, the existing `build_ms` field measures time waiting for shared preparation; the preparation result contains the actual build duration. `queue_ms` is worker admission, `cold_start_ms` is request-time worker startup, and `execution_ms` includes handler execution **and downstream app calls**. These fields do not claim to isolate upstream service latency. Cancellation statuses distinguish `canceled` (caller cancellation/runtime shutdown), `upstream_timeout` (parent deadline), and `timeout` (the function's own deadline).

## Performance overview and agent diagnostics

The panel opens with **Performance**. Choose a period (1h, 6h, 24h, 7d or
30d) and rank functions by calls, total execution time, average/p95 execution
or total latency, queue wait, errors or error rate. Table headings also select
the ranking. Each row links to the function and its **Slow calls**. That view
can filter a function, completion status and minimum duration, sort by total
time, execution time or queue wait, and expand a call's timings, downstream
resources and logs. Refresh takes a new snapshot; pagination keeps the original
time window.

The panel also includes a project-wide **Live logs** view. It shows recent
invocations from every function, supports all/error/running/successful and
per-function filters, and expands a row to show the stored return value,
console output, error, timings and downstream resources. New invocation rows
refresh through `invocation.started` and `invocation.completed` app events,
with a small polling fallback when the event connection is unavailable.
The same activity feed is exported as the `function-activity` dashboard
widget; its settings choose the default status filter and row count.

The HTTP equivalent is `GET /invocations` with optional `status` (`errors`,
`ok`, `running`, `error`, `timeout`, `canceled`, `upstream_timeout`),
`function_id`, `limit` and `cursor`. List responses include `function_name`
and safe status/error summaries; fetch `/invocations/<id>` for the full stored
log. A running invocation has a live resource snapshot but its final console
output and error are available after completion.

Agents can use the same reports directly:

```javascript
// Busiest functions over the last day:
functions_performance({"window":"24h","sort":"calls","limit":10})

// Functions with the slowest p95 handler + downstream execution:
functions_performance({"window":"7d","sort":"p95_execution_ms","limit":10})

// Calls taking at least one second, across the project:
functions_slow_invocations({"window":"24h","sort":"duration_ms","min_ms":1000,"limit":20})

// Drill into a returned function_id and then an invocation id:
functions_slow_invocations({"name":"my-function","window":"24h","sort":"queue_ms"})
functions_logs({"invocation_id":123})
```

For global installations, include `_project_id` in MCP arguments. Project
installations always use their own project scope. Both reports accept optional
`id` or `name`, and custom RFC3339 `since` (inclusive) and `until` (exclusive)
timestamps instead of a preset; ranges must be positive and at most 30 days.
`functions_slow_invocations` returns `next_cursor`; send it as `cursor` with
the same function, sort, status and minimum filters. The cursor keeps the
original time bounds. Ranking results expose `function_count` and `has_more`
when the requested top list is truncated; their totals cover all matching
functions. Both tools default to 50 results and allow up to 200.

`functions_logs` includes `duration_ms`, `build_ms`, `queue_ms`,
`cold_start_ms`, `execution_ms`, `version_id` and `resources` (including stored
downstream-call timings), alongside the existing output and identity fields.
Reports contain timing summaries only; they do not load payloads, logs,
principals, source code or environment values.

The HTTP equivalents are `GET /performance` and `GET /invocations/slow` on
the sidecar, routed through `/api/apps/functions/`, with `project_id` in the
query for a global installation. HTTP and MCP use the same report code.

Measurements use retained invocations **started** inside the selected window.
Latencies use completed calls, including errors and cancellations; running
calls are counted but have no finalized latency. p95 is exact nearest rank
(the smallest measured latency covering at least 95% of completed calls).
`error_rate` is errors / completed calls, excluding caller cancellations from
the error count. Call rate is calls / window minutes. **Total execution time
is summed wall time, including downstream calls, not CPU time**; parallel
calls can exceed the period's elapsed time. No raw-history sampling is used.
Retention can make older periods incomplete, and timing breakdowns recorded
before their introduction can be zero. Queries are cancellable and have a
15-second budget.

See [preparation regression and performance results](PREPARATION_RESULTS.md). These changes move cold-build work ahead of traffic; they do not make the compiler or downstream apps inherently faster.

## Upgrading to 1.8.1

Requires Apteva **0.50.2 or newer**. This patch embeds app-sdk v0.76.0 and declares a **1,800-second startup budget**. Health stays HTTP 503 with initialization progress until schema recovery and mounting finish; it becomes 200 only when the app is ready. Initialization cancellation rolls back the active migration transaction.

Migration 005 from 1.8.0 could leave committed columns without its completion receipt after a timeout. Version 1.8.1 recovers every committed prefix of that migration automatically: it checks existing column definitions, preserves existing function and artifact identities, fills only missing identities, creates and validates the invocation index, and commits the repair with the original receipt. A completed 005 is skipped. No invocation history is deleted to speed up the upgrade.

For a failed 1.7.0 → 1.8.0 upgrade, take a consistent database backup and upgrade directly to 1.8.1. Do not manually add the 005 receipt or regenerate existing identities. Index creation scans invocation history and needs free space for its index, SQLite temporary files and transaction journal; startup time depends on data and storage performance. A binary fallback does not reverse previously committed schema changes.

The SQL runner now handles migrations 001–004; `migration.go` applies 005 inside `OnMount`, before any app route is available. Keep future migrations that depend on 005 in that ordered schema-aware runner. The original 1.8.0 SQL is retained under `testdata/` for interruption regression tests, not startup execution.

Run `GOWORK=off go test -run TestExecutionMigration -race .` for every interrupted statement prefix, cancellation rollback and schema conflict tests. `scripts/test-migration-upgrade.py` boots actual app binaries, recreates the reported partial state, kills the app during index creation, verifies rollback, holds a real SQLite writer past the old timeout, retries, checks integrity/identities/receipt, and creates and invokes a function. See its command-line help for a 9.42 GB synthetic fixture.

## Upgrading from 1.7.0

This release improves execution and callback performance and fixes deployment, concurrency, isolation, streaming and panel issues. See [the audit and performance report](AUDIT_FIXES.md) for measurements and validation.

Linux installations must provide delegated cgroup v2 and Landlock ABI 6 (Linux 6.12+). Configure storage quotas or bounded volumes for artifacts and temporary files. Unary/protocol frames are limited to 8 MiB; read APIs mask secrets and paginate results, and SSE clients must check the terminal event. Review the execution and read-API sections below before upgrading.

## The handler contract

**node** — a module that default-exports a handler:

```js
export default async function handler(event, context) {
  // event: the JSON payload (HTTP body, cron, or functions_invoke arg)
  // return any JSON — that's the response
  return { hello: event?.name ?? "world" };
}
```

**go** — `package main` with a `Handle` func and **no `main()`**. The
harness supplies `main()` and the `Context` type; `go build` compiles
them together at deploy:

```go
package main

import "encoding/json"

func Handle(event json.RawMessage, ctx *Context) (any, error) {
  return map[string]any{"hello": "world"}, nil
}
```

Either way, `context` / `ctx` gives you:

- **`context.call(app, tool, input)`** (`ctx.Call` in Go) — invoke
  another Apteva app's MCP tool. The sidecar mediates it; your code
  never holds a platform token.
  `await context.call("tables", "rows_insert", {...})`.
  Node only: pass `{ install_id: <id> }` as a fourth argument to reach
  one exact installation when the project has several installs of that
  app (`context.call("telephony", "telephony_call_get", { call_id },
  { install_id: 124 })`). Without it the platform uses the project's
  default installation. Not supported for `functions` and `tables`.
- **`context.integration(conn, tool, input)`** (`ctx.Integration` in
  Go) — invoke a tool on an integration connection (Pushover, Slack,
  Resend, anything in the integrations catalog). `conn` is either a
  numeric connection id or an app slug ("pushover") — the sidecar
  resolves slugs to the single matching connection in this project.
  `await context.integration("pushover", "pushover_send_notification",
  { message: "hi" })`. Returns the upstream tool's response data;
  errors when the upstream returns non-success or the slug doesn't
  match exactly one connection (multi-match returns the candidate
  ids — pass the explicit id to disambiguate).
- **`context.env`** — a *scrubbed* environment: your function's own
  `env` map plus a small host allowlist (`PATH`, locale and TLS
  certificate settings). `HOME` and temporary directories are private. The
  sidecar's secrets (`APTEVA_APP_TOKEN`, gateway URL) are **not** here.
- **`context.log(...)`**, **`context.functionName/functionId/runtime`**.
- **`context.stream` / `context.sse`** — incrementally write HTTP response
  chunks or Server-Sent Events. Go handlers use `ctx.StreamStart`,
  `ctx.StreamWrite`, `ctx.SSE`, and `ctx.SSEComment`.

Top-level / package-level code runs once per worker (cold start) —
put client setup there; it's reused across warm invocations.

## Streaming HTTP responses

Streaming is available on `/fn/<name>` and Function URL HTTP invocations.
The first chunk is flushed immediately through API Gateway. The
`functions_invoke` MCP tool remains unary and returns a capped preview when a
streaming handler is invoked manually or by a job.

Node SSE example:

```js
export default async function handler(event, context) {
  await context.sse.send({ phase: "started" }, { event: "progress" });
  await context.sse.send({ phase: "complete" }, { event: "progress" });
}
```

Node handlers can stream arbitrary bytes with
`await context.stream.start({statusCode, headers})` followed by
`await context.stream.write(chunk)`.

Go SSE example:

```go
func Handle(event json.RawMessage, ctx *Context) (any, error) {
  if err := ctx.SSE("progress", map[string]any{"phase": "started"}); err != nil {
    return nil, err
  }
  if err := ctx.SSE("progress", map[string]any{"phase": "complete"}); err != nil {
    return nil, err
  }
  return nil, nil
}
```

Go handlers can stream arbitrary bytes with `ctx.StreamStart` and
`ctx.StreamWrite`. Handler completion closes the response stream.

## Lifecycle: deploy ≠ invoke

- **Deploy** (`functions_create` for v1, `functions_deploy` after) —
  creates an immutable version, runs `npm install` once if the
  version ships a `package_json`, then validates a sandboxed boot before activation. A lockfile and resolved source snapshot are persisted. Rebuilds use `npm ci`. Rollbacks also validate before activation. A newer deployment or rollback supersedes an older build still in progress.
- **Invoke** — routes the event to a warm worker for the active
  version (cold-starts one if the pool is empty). A new deploy drains
  the previous version's workers.

## Runtimes

- **node** — interpreted; Node 18+ ships a global `fetch`, so
  functions can make outbound HTTP with no dependency. `package_json`
  deps are `npm install`ed once at deploy.
- **go** — compiled; deploy runs `go build`, and the harness is
  compiled into the worker binary. apteva-server already needs a Go
  toolchain on PATH to build kind:source apps, so the runtime is
  guaranteed present. stdlib only for now — third-party Go modules
  are a planned follow-on.

bun is out (its `node:net` can't adopt the inherited socketpair fd);
python is a planned follow-on.

## Triggers

- **HTTP** — `POST /api/apps/functions/fn/<name>`; the request body is
  the event, the handler's return value is the response.
- **Cron** — pair with the Jobs app: an `http` target at
  `app: "functions", path: "/fn/<name>"`.
- **Manual** — the `functions_invoke` MCP tool, or the panel's invoke
  console.

## MCP tools

`functions_create` (creates + deploys v1), `functions_deploy`,
`functions_rollback`, `functions_versions`, `functions_update`
(metadata only — env, limits, status), `functions_delete`,
`functions_list`, `functions_get`, `functions_invoke`,
`functions_invocations`, `functions_logs`, `functions_versions_prune`,
and the stage tools `functions_stage_set`, `functions_stage_list`,
`functions_stage_delete`, `functions_stage_promote_many`,
`functions_stage_rollback` (see [Stages](#stages-1220)).

## Examples

### Create a function (deploys v1)

```json
// functions_create
{
  "name": "hello-world",
  "runtime": "node",
  "source": "export default async (event) => ({ hello: event?.name ?? 'world' });"
}
```

```bash
curl -X POST https://<host>/api/apps/functions/fn/hello-world \
  -H 'Content-Type: application/json' -d '{"name":"Marco"}'
# → {"hello":"Marco"}
```

### A function with dependencies

```json
// functions_create
{
  "name": "report",
  "runtime": "node",
  "source": "import ky from 'ky';\nexport default async (e) => ({ status: (await ky.get(e.url)).status });",
  "package_json": "{\"dependencies\":{\"ky\":\"^1.0.0\"}}"
}
```

`npm install` runs once at deploy — never on the invoke path.

### Call another app

```js
export default async function handler(event, context) {
  const { ids } = await context.call("tables", "rows_insert", {
    table: "leads", rows: [{ email: event.email }],
  });
  return { inserted: ids[0] };
}
```

More worked examples — simple JSON returns and Tables-app
interaction — live in [`examples/`](./examples).

### Deploy a new version, then roll back

```json
// functions_deploy  →  builds v2, makes it active
{ "name": "hello-world", "source": "export default async () => ({ v: 2 });" }

// functions_rollback  →  active version back to v1
{ "name": "hello-world", "version": 1 }
```

## Isolation and capacity

On Linux, dependency builds and warm workers pass through the binary's
credential-free sandbox helper. It applies Landlock filesystem rules,
`no_new_privs`, a deny-list seccomp filter, process/file limits, private
HOME/tmp directories, and read-only artifacts. Cgroup v2 CPU, process and
memory limits require a delegated writable cgroup v2 root by default. Required isolation needs scoped Landlock signals/abstract sockets (ABI 6, Linux 6.12+) and the native amd64/arm64 syscall ABI. The helper remains on one OS thread through exec. Builds fail closed when these requirements cannot be met.

Useful operator settings:

- `APTEVA_FUNCTIONS_CGROUP_ROOT` — delegated cgroup v2 directory.
- `APTEVA_FUNCTIONS_REQUIRE_CGROUP=true` (Linux default) — fail closed without hard cgroups. Set false only for trusted development inside an independently limited container.
- `APTEVA_FUNCTIONS_REQUIRE_SANDBOX=false` — emergency Linux compatibility
  escape hatch; Linux otherwise fails closed if Landlock/seccomp cannot load.
- `APTEVA_FUNCTIONS_MAX_WORKERS` (defaults to memory budget / 16 MiB, capped at 1024), `APTEVA_FUNCTIONS_MAX_QUEUE=256`,
  `APTEVA_FUNCTIONS_MAX_QUEUE_PER_FUNCTION=64`, and
  `APTEVA_FUNCTIONS_MAX_BUILDS=2` — process-wide backpressure.
- `APTEVA_FUNCTIONS_MAX_DOWNSTREAM_CALLS=16` — concurrent
  `context.call`/`context.integration` fan-out per invocation.
- `APTEVA_FUNCTIONS_INVOCATION_RETENTION_DAYS=30` — audit-log retention.

macOS local development keeps the same Node/Go contracts and resource/env
scrubbing, but does not provide Linux kernel isolation.

## What's deferred

- **python runtime** — needs its own harness; same socketpair
  protocol, so it's additive.
- **third-party Go modules** — go functions are stdlib-only for now;
  a future version takes a user-supplied `go.mod`.

## Local development

```bash
cd apps/mcp/functions
go build .
GOWORK=off go test -count=1 -timeout=20m .  # real Node and Go workers
APTEVA_PROJECT_ID=test ./functions       # binds to :8080
```

Panel source is `ui/FunctionsPanel.tsx`; the worker harness is
`harness/node.mjs` (embedded into the binary). Rebuild the panel with
`bun run scripts/build-panels.ts` from `apps/`.

## Execution limits, cancellation and access

The request deadline covers admission, rebuild, worker boot and execution. Production app/integration callbacks use context-aware HTTP with a shared keep-alive transport. This app-local adapter uses the public SDK callback endpoints because SDK v0.76.0 still lacks context parameters. Custom legacy SDK clients keep a downstream slot until their actual operation returns. Cancellation cannot undo an upstream side effect already accepted; use atomic operations/idempotency for retries.

`access` optionally narrows installation grants: `{"apps":["tables.rows_list"],"integrations":["pushover.*"]}`. An explicit empty array denies that class of call; `null` inherits installation grants. Numeric connection IDs require matching numeric policy rules. Updating environment, memory or access drains workers with stale configuration. Handler background work after completion is unsupported; invocation-scoped logging, calls and streams reject it.

HTTP events are limited to 1 MiB; CRUD bodies to 2 MiB. Protocol frames and complete unary results are limited to 8 MiB, including their JSON envelope. Larger content should use storage references or streaming (64 KiB chunks). Serialization/size errors return explicit errors. Stored response previews are capped at 64 KiB, logs at 16 KiB and event previews at 4 KiB; the caller's unary response is not truncated. Native stdout/stderr is best-effort; use `context.log` / `ctx.Log` for invocation-scoped attribution. Environment secrets are redacted from stored logs and public URL tokens from stored request paths.

SSE streams end with `apteva.complete` or `apteva.error` carrying `{status,error,invocation_id}`. Clients must treat a stream missing its terminal event as incomplete. Arbitrary byte streams use the status trailer and abort the HTTP stream on failure. Headers may already be 200 when a handler fails. The browser console displays chunks incrementally, caps its display, supports cancel, and recognizes the SSE terminal status. Jobs HTTP targets should use unary handlers unless their dispatcher validates the terminal event or trailer; HTTP 200 alone cannot prove streamed execution succeeded.

Invocation rows are created before execution and finalized with actual elapsed time, version ID, configuration digest, truncation and build/queue/cold-start/execution timings. Interrupted builds/invocations become failed/error at restart. Legacy repo versions recover matching source snapshots from old artifacts when available; if both snapshot and artifacts are missing and the repository changed, invocation refuses the drift and requires an explicit redeploy.

Additional operator settings (defaults):

| Setting | Meaning |
|---|---|
| `APTEVA_FUNCTIONS_TOTAL_MEMORY_MB=4096` | Memory reservation budget for all live workers, including idle workers |
| `APTEVA_FUNCTIONS_PROTOCOL_MEMORY_MB=128` | In-flight protocol payload reservations; JSON decoding adds overhead, so also limit sidecar container memory |
| `APTEVA_FUNCTIONS_MAX_DOWNSTREAM_TOTAL=64` | Process-wide downstream operations, retained until actual completion |
| `APTEVA_FUNCTIONS_MAX_BUILD_QUEUE=16` | Bounded build admission |
| `APTEVA_FUNCTIONS_TEMP_MB=128` | Per-worker temporary-file budget, checked every 250 ms |
| `APTEVA_FUNCTIONS_BUILD_DISK_MB=1024` | Temporary build budget, checked every 250 ms |
| `APTEVA_FUNCTIONS_ARTIFACT_MB=512` | Maximum published artifact size |
| `APTEVA_FUNCTIONS_TOTAL_ARTIFACT_MB=4096` | Artifact admission budget |
| `APTEVA_FUNCTIONS_KEEP_VERSIONS=20` | Retain at least the newest 20 versions; prune older inactive versions after seven days |
| `APTEVA_FUNCTIONS_STDLIB_CACHE` | Optional trusted standard-library seed directory (default under build base) |

Polling disk usage is not an instantaneous hard quota. Configure filesystem/project quotas or bounded volumes for both `APTEVA_DATA_DIR` and the sidecar temporary directory when running untrusted writers. Cgroups do not enforce disk quotas. `/capabilities` exposes configured isolation requirements and current process/memory/downstream counters; successful worker validation confirms kernel setup for that worker.

Go builds receive independent copies of a trusted standard-library cache compiled with matching flags. Untrusted function builds never populate or modify that shared seed. Build-cache scratch files are removed before publishing immutable artifacts. Harness/build fingerprints invalidate stale artifacts after upgrades.

## Read APIs and performance verification

Function lists omit source, environment values and URL tokens. Function detail masks secrets unless `include_secrets=true` (MCP) or `include_secrets=1` (HTTP) is explicitly requested. Function/version/invocation lists return `next_cursor`; pass it as `cursor` for the next page. Invocation lists are summaries; `/invocations/<id>` and `functions_logs` return stored previews. The panel fetches independent details concurrently and rejects stale selection responses.

Run the opt-in workload with `GOWORK=off GOMAXPROCS=4 FUNCTIONS_PERFORMANCE=1 go test -run '^TestPerformance$' -count=1 -v`. It measures real local HTTP invocation and app callbacks with fixed 2 ms downstream latency, first-use/deploy time, p50/p95, allocation bytes and failed requests. `BenchmarkEventRead` isolates HTTP event parsing. Compare identical workloads with release `functions/v1.7.0`; retain error counts and interleave runs on a shared host. Faster first invocation partly reflects boot validation performed during deployment, not elimination of boot cost.

## Database storage and retention

See [STORAGE_MANAGEMENT.md](STORAGE_MANAGEMENT.md) for bounded reclamation, separate
summary/detail retention, storage health metrics, and the required offline first
upgrade/conversion procedure. Defaults keep successful payloads for 7 days and
summaries/failure details for 30 days. Migration 010 builds history indexes and
must first run with every runtime and invocation producer stopped.

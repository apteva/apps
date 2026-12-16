# Environments

This directory contains the Environments sidecar and its dashboard panel.

## Release 0.14.1

The builder supports registry names and version constraints alongside project
installs. The Apps tab lists the configured sources even while stopped.
Save for next start leaves a live runtime alone. Save and restart asks for
confirmation before discarding the current runtime. A failed start keeps the
saved definition ID for retry. Retry stop preserves the requested stopped state.

Seed steps can reuse an app. Step numbers are zero-based, matching `$ref`.
Removing a referenced step requires updating its dependents first. Removing an
unreferenced step renumbers subsequent references. Invalid JSON blocks saving.
When adding a connection changes network or integration settings, the builder
shows the change and offers to restore the previous settings.

Create now rejects an existing ID (HTTP 409). Use PUT, PATCH or
`environment_update` to change it. For state and event equality assertions a
missing field fails even if the expected value is null. Explicit null still
matches null. A missing runtime in a list must be confirmed by an individual
lookup before the worker expires a run.

The panel uses optional HTTP query parameters to keep polling small. Existing
requests without them retain their full responses.

- `GET /api/runs/{id}/inspect?view=overview` loads live runtime state only.
  Use `view=network` for edge calls or `view=activity&agent={alias}` for telemetry.
- `GET /api/runs/{id}/voice-calls?view=summary` returns up to 25 items. Pass
  the returned `next` ID as `before` for the next page. Fetch the selected call
  at `/api/runs/{id}/voice-calls/{call_id}` for transcript and metrics.
- `GET /api/runs/{id}/protocol-fixtures/{fixture}?after=0` returns the latest
  100 events in ascending order. Pass the last event ID as `after` to read
  the next 100. The panel retains up to 200 recent events.

## Updates and lifecycle

`environment_update`, HTTP PATCH, and HTTP PUT preserve omitted definition fields.
Fields within `spec` are merged; a supplied array replaces that array, so `[]`
explicitly clears it. Updating an unknown definition returns an error.

Runs whose runtime cleanup fails stay `stopping`. Reconciliation retries cleanup
before permitting a replacement runtime for the same definition. Reconciliation
processes all active runs independently of the 200-entry history list.

Failed provisioning and cleanup attempts use persisted exponential backoff,
starting at 30 seconds and capped at 15 minutes. After five consecutive failures,
the definition enters `degraded` state and automatic reconciliation stops. A
successful running-runtime health check clears the failure streak. An explicit
`environment_start`, dashboard Retry, or definition update clears the terminal
state and permits another bounded sequence. Set
`ENVIRONMENTS_RECONCILE_FAILURE_THRESHOLD` to a value from 1 through 1000 to
change the default threshold of five.

## Seeds

Seeds run in spec order when an environment starts. A seed can consume what an
earlier seed created by putting a reference object anywhere in its `input`:

```json
{"seeds": [
  {"app": "crm", "tool": "contact_create", "input": {"name": "Ada"}},
  {"app": "crm", "tool": "activity_log",
   "input": {"contact_id": {"$ref": "0.contact.id"}, "kind": "note", "body": "hi"}}
]}
```

`$ref` is `"<index>.<path>"`: the index of an earlier seed, then a dotted path
into its result. An empty path (`"0"`) references the whole result. References
resolve anywhere in the input tree, including inside arrays, and a `$ref` object
must carry no other keys.

A reference that cannot resolve fails the run at the seed that carries it rather
than passing an unresolved object to the tool. Referencing a later seed, the seed
itself, or a malformed index is rejected when the definition is written. The path
walks objects only — it cannot index into an array.

## Assertions and voice evidence

`mcp_tool_call` requires `mcp` and matches names qualified by that server. Omitting
`tool` means any tool in that namespace; unqualified names do not count.

The runtime telemetry API returns at most 1,000 events without historical paging.
Assertions return an explicit error when that window is saturated. Voice calls
collect incremental, overlapping windows and deduplicate by event ID, preserving
previously observed events throughout the call. A saturated window marks evidence
incomplete and causes the call to fail rather than publish a misleading result.
The recorded failure explains the missing evidence.

Carrier callback events without a `.failed` suffix represent successful HTTP
acceptance. Rejected or undelivered callbacks include status/error details in a
`.failed` event and fail the simulated call.

Voice completion is a request to finish both sides: the last caller audio must
be forwarded, the receptionist must complete its reply, and paced playback must
be acknowledged before the simulation is complete. `final_reply_contains` can
optionally require case-insensitive phrases in that final reply. There is no
fixed goodbye phrase. A caller disconnect stops additional caller speech while
the target/carrier leg keeps capturing its final reply for up to ten seconds.
An unheard final reply is reported as `caller_closed_prematurely`, with separate
reply completion and playback evidence.

Results include `final_exchange` with generated, forwarded, and acknowledged
audio byte counts, response completion, transcript completeness, and the closing
reason. Transcript turns carry `final` or `partial` status; delayed revisions
replace the same transcript ID rather than adding a second turn. Source/target
transcript counts describe provider segmentation only. Recognition matches
finalized content in order across merged or split receiver turns, ignoring case
and punctuation. `pending_caller_turns` and `pending_receptionist_turns` count
source utterances whose finalized content has no match, rather than subtracting
turn counts. Separate `caller_recognition_status` and
`receptionist_recognition_status` report complete, partial, missing, or unknown
recognition evidence. Different wording remains an explicit recognition gap;
it does not prove audio loss. The legacy
`caller_response_generated_not_delivered` flag now requires measured unforwarded
caller audio, rather than a speech-recognition count mismatch.

After closing, telemetry is polled for persisted thread finalization, with a
separate ten-second deadline and an explicit `finalization_timeout` if the
evidence never arrives. Newer Core provides per-item utterance completion and
transcript metadata. Older Core uses provider-final transcript events, listening
state, playback receipts, and persisted `thread.done` events. A partial simulation
does not erase successful booking or ownership evidence in tool results; these
outcomes should be evaluated separately from simulation completeness.

## Microphone transport and cancellation

`microphone_mode` is `auto` by default. Direct audio follows the negotiated
renderer contract (`audio_protocol=1`, `X-Apteva-Audio-Session`); an explicit
continuous-input requirement takes precedence over continuous-conversation mode.
The simulated carrier supplies continuous microphone input by default. Explicit
`continuous` and `discontinuous` modes are available for controlled fixtures.
Unsupported formats or capability contracts fail setup with an attributable error.

Microphone input uses one paced writer per destination: 24 kHz mono PCM16
(960 bytes per 20 ms), or 8 kHz PCMU (160 samples per 20 ms). Silence is generated
on demand before speech, after the VAD tail, and through backend waits. It is
never queued as catch-up audio or counted as generated speech, activity, playback
or turn delivery. Existing noisy-input VAD commit tails remain intact. Playback
receipts and scoped interruptions preserve their session generation.

Each call exposes `input_transport`, keyed by relay leg, with connection/first
input times, first-input delay, input bytes/frames, idle and speech durations,
smallest/largest gaps and maximum pacing lateness. These measure simulator writes;
they do not by themselves prove receipt at the provider or resolve its startup
errors.

Stopping a run persists `stopping` before cancelling admitted voice operations.
The admission gate and active operation records are durable across serving
processes. Media closes immediately; callbacks, thread finalization and available
results get an independent shared 15-second cleanup budget. Runtime destruction
waits for handlers and persisted active operations, with a 20-second forced
cleanup deadline. Forced, partial and failed cleanup remain explicit; original
voice errors are retained separately. Cancellation also runs the finalizer during
startup and failed carrier setup. An operator-cancelled call is `cancelled` and
emits `environment.voice_call.cancelled`.

Repeated stops preserve the first terminal timestamp. `environment_run_get`
returns stored metadata, voice results and `shutdown` even after runtime deletion,
with an explicit `runtime_state`. Unexpected live lookup/callback errors remain
visible. Evals 0.9.6 consumes this shutdown contract.

## Performance and retention

The reconciliation worker keeps its 15-second interval. It polls lifecycle
metadata without selecting or decoding `spec_json`, including when it reloads
state after recovery or records a failure. Stopped, healthy active, backed-off,
and degraded definitions do not decode specs on idle ticks. An eligible start
loads only that definition's current specification and rechecks its state;
updates take effect on the next start or recovery without a decoded-spec cache.

Benchmark the previous idle path against the metadata path with 20 structured
specifications totaling 4,025,080 bytes:

```sh
GOWORK=off go test -run '^$' -bench BenchmarkIdleReconcileLargeDefinitions -benchmem -count=3
```

The catalog is cached for one minute per install; concurrent refreshes are
coalesced, and independent upstream reads run concurrently. The panel polls live
state every five seconds and catalogs every minute. Fixture decoration is batched.

Set `ENVIRONMENTS_RETENTION_DAYS` on the sidecar to a positive day count to enable
history cleanup. Unset or `0` disables deletion (the default). Each reconciliation
removes at most 100 terminal runs older than the cutoff, including their voice
recordings, call results, fixture state, and events. Active runs, runs with an
unfinished voice call, environment definitions, and reusable snapshots are kept.
If file removal fails, database records are retained so cleanup can retry.

## Validation

From this directory:

```sh
GOWORK=off go test -race -cover ./...
GOWORK=off go vet ./...
cd ui
bun install --frozen-lockfile
bun test
```

From the apps repository root, rebuild the shipped panel:

```sh
bun run scripts/build-panels.ts --app environments
```

## Manual clock

Environment runs use wall time by default. To test date-dependent behavior,
create a run with a manual clock:

```json
{
  "spec": {
    "version": 1,
    "clock": {"mode": "manual", "initial_time": "2030-01-01T00:00:00Z"},
    "http_mocks": [
      {"host": "example.test", "path": "/status", "body": {"phase": "before"}, "expires_at": "2030-01-02T00:00:00Z"},
      {"host": "example.test", "path": "/status", "body": {"phase": "after"}, "available_at": "2030-01-02T00:00:00Z"}
    ]
  }
}
```

Pass this to `environment_run_create`, then call
`environment_clock_advance` with the returned `run_id` and
`to: "2030-01-02T00:00:00Z"`. `environment_clock_get` returns the current
time and advancement history. Advancing to the current time or earlier fails.
An agent in a manual-clock run has a read-only `environment_clock_get` tool.

Integration fixtures accept the same `available_at` and `expires_at` fields.
The start is inclusive and the expiry is exclusive. Dated responses take
precedence over undated fallback responses. Overlapping dated responses for
the same request are rejected. Without a matching response, the runtime uses
its existing network or integration mode behavior.

Cloned apps using the updated SDK can call `ctx.Now()` or
`ctx.EnvironmentTime()` to read the server-owned clock. Apps calling Go's
`time.Now()` directly still see wall time. LLM calls, network deadlines, and
runtime expiry also continue to use wall time. Snapshots retain the clock,
its advancement history, and the fixture rules; restoring one starts a new
run at the captured logical time.

### Terminal evidence and silent connections

`final_exchange.thread_finalization` and `cleanup.thread_finalization` record
thread termination and local transcript persistence separately. The collector
examines every terminal event, including a legacy `thread.done` following a
`realtime.thread_ended` that still reports pending provider transcripts. Optional
runtime receipts reporting `local_finalization.status` are also honored. Existing
Core versions remain supported without runtime changes. A failed explicit
receipt or unrepaired legacy transcript write error remains
`finalization_failed`; missing receipts remain subject to the bounded cleanup
deadline and `finalization_timeout`.

Successfully saving interrupted transcript fragments is clean local shutdown,
while recognition, final reply and playback can still be incomplete. Cancellation
retains its cancelled outcome. Idle incoming audio uses the call context and
configured maximum duration as its policy: a healthy silent WebSocket has no
independent two-minute read deadline, and cancellation closes the read promptly.

Voice callers are spawned with `start_paused: false`; Evals applies the same
policy to voice targets. The existing startup pause is instance-wide and would
also freeze delegated work. Main can therefore run during a voice test; the
harness does not claim main is frozen or issue a manual global resume. Explicit
startup pauses for text workflows keep their existing instance-wide semantics.

## Named runtime targets (0.9.0)

`EnvironmentSpec.targets` maps names such as `frontend`, `api`, and `auth` to
`{app,path}` public route prefixes. `environment_run_targets` resolves them from
the running runtime and the run's persisted target snapshot. Later definition
edits do not change active run targets. Seeds can use `{"$target":"frontend"}`
to inject the new URL, alongside earlier-seed `$ref` syntax. Unknown target
references and path traversal are rejected before startup.

## Paginated definition lists (0.10.0 contract change)

`environment_list` and `GET /api/environments` now return a page object, not an
array. There is no legacy unbounded mode. The default limit is 50; explicit
limits must be integers from 1 through 200. Omit the cursor on the first request
(or use JSON `null` for MCP), then pass the returned opaque `next_cursor`:

```json
{"limit":50,"cursor":null}
```

```json
{"items":[{"id":"env_example","name":"Example","desired_state":"stopped","reconcile_status":"healthy","spec_version":1,"created_at":"2026-11-14T08:00:00Z","updated_at":"2026-11-14T08:05:00Z","active_run":null}],"next_cursor":null,"has_more":false}
```

HTTP uses `?limit=50&cursor=<url-encoded-token>`. Invalid limits, empty or
malformed cursors are rejected. Listings select only summary columns and at most
`limit + 1` definitions in SQL. A partial unique run index permits at most one
compact active-run summary per definition. Listing never loads specifications,
fixture payloads, error bodies, transcripts, recordings or the runtime inventory.
`environment_get`, the single-definition HTTP GET and lifecycle operations
continue to read the complete original specification.

Pages use indexed, immutable `(created_at DESC, id DESC)` ordering. Lifecycle
updates do not move records between pages. Deletions disappear, including a
removed cursor anchor without invalidating its continuation. New creations ahead
of the cursor are visible after restarting traversal; inserts behind it can
appear later. This is keyset pagination, not a snapshot of concurrent writes.

The 512 KiB budget conservatively includes direct JSON and its escaped MCP
JSON-as-text representation, with an 8 KiB reserve for pagination metadata and
ordinary protocol-envelope overhead. The response can contain fewer items than
requested; continue using `next_cursor` until `has_more` is false. Byte-budget
cuts always resume after the last emitted item. IDs are limited to 512 bytes and
names to 16,384 bytes. SQL bounds legacy fields before loading them into Go;
oversized legacy summaries fail explicitly rather than being truncated or
silently omitted. Retrieve and update such a definition by its known ID.

The dashboard navigates summary pages and fetches detail only for the selected
environment. Resource counts and fixture configuration live in the detail view.
Request diagnostics record item count, payload bytes, duration and rejection
reason, without logging specifications or credentials. Evals 0.10.0 supports the
new contract; upgrade the two apps together.

Regression coverage includes 1,000 structured 201,254-byte specifications,
allocation bounds, forbidden payload-column access, cursor traversal across
lifecycle changes, byte-budget continuations, unchanged detail specifications,
per-install isolation, and concurrent HTTP/MCP requests through a real sidecar.
Run with `GOWORK=off go test ./...`; `-short` skips the sidecar subprocess test.
`GOWORK=off go test -run '^$' -bench BenchmarkDefinitionListLargeSpecifications
-benchmem` compares the same page size across 10 and 1,000 stored definitions.

## Spec digests and pinned runs (0.11.0)

`environment_get`, `environment_create`, `environment_update` and each
`environment_list` item report `spec_digest`: the canonical digest of the stored
specification. It is the lowercase hex SHA-256 of the stored spec JSON decoded
with numbers preserved (`UseNumber`) and re-encoded by Go's `encoding/json`, so
object keys are sorted and insignificant whitespace is dropped. Key order and
number spelling in a request (`1.0`, `1e0`, `1`) do not change it, because specs
are normalised when stored. `spec_version` is only changed by callers;
`spec_digest` changes whenever the stored spec content changes. Definitions
saved before 0.11.0 are backfilled when the sidecar mounts.

`environment_run_create` accepts exactly one of an inline `spec` (unchanged) or
a pinned stored definition:

```json
{"kind":"test","request_id":"run_release_42","environment_id":"env_shop",
 "spec_version":3,"spec_digest":"<64 lowercase hex>",
 "seed_vars":{"candidate_digest":"sha256:..."}}
```

`spec_version` and `spec_digest` are required with `environment_id`. If either
differs from the current definition, nothing starts and the call fails with
`environment env_shop: pinned v3/abc123def456, found v4/0f1e2d3c4b5a`
(12-character digest prefixes). On a match the run uses that stored spec, after
`seed_vars` substitution, and passes through exactly the same validation and
startup path as an inline spec.

`seed_vars` holds up to 16 string values. Names match `^[a-z][a-z0-9_]{0,63}$`;
values are at most 4,096 bytes and contain no CR or LF. Inside `seeds[].input`
only, a JSON string that is exactly `{{name}}` is replaced by the value, and
`{{name}}` inside a longer string is replaced textually. Unknown `{{...}}`
placeholders are left unchanged. Object keys are never rewritten.

The run reports `environment_id`, `spec_version` and `spec_digest` in the
`environment_run_create` reply and in `run` from `environment_run_get`. A pinned
run is not the definition's active run: it does not appear as `active_run`, is
not reconciled or stopped by the definition's lifecycle, and is stopped with
`environment_run_stop` like an inline run. Inline-spec runs omit the pin fields.

## Simulated integrations (0.12.0)

An integration binding can run the integration's own simulation from the
integrations catalog (its `mock` section) instead of a dead fake connection.
Apps in the run call the fake provider through their usual tools; it keeps
provider state and sends signed webhooks back to the apps. This needs Apteva
0.100.16 or later. On an older server a `simulate` binding is created as an
ordinary fake connection, and the trigger and state tools fail.

```json
"integration_bindings": [
  {"app": "telephony", "role": "carrier", "slug": "telnyx", "simulate": true,
   "seed": {"phone_numbers": [{"phone_number": "+15550100001"}]}}
]
```

- `seed` pre-loads simulation collections and requires `simulate`.
- Environments rejects `seed` without `simulate`, a `simulate` binding without
  `slug`, two simulated bindings for the same slug, app and role, and a
  simulated `carrier` binding for an app that also has the deprecated
  `telephony-carrier` protocol fixture. When the run starts, the platform
  rejects an integration with no simulation and unknown seed collections.
- `simulate` and `seed` are part of the stored spec, so they change
  `spec_digest`.
- `environment_catalog` cannot yet say which integrations have a simulation or
  which triggers each one has. Those come from the integration's catalog entry.

`environment_integration_trigger` causes a provider-side event:

```json
{"run_id":"run_1","slug":"telnyx","trigger":"incoming_call",
 "input":{"to":"+15550100001","from":"+15550100999"},"wait":true,"timeout_ms":10000}
```

It returns the provider's `result` and each webhook `delivery` (event, app,
target path, state, attempts, HTTP status, error). `app` and `role` are needed
only when the run simulates the same integration for more than one binding.
`wait` waits for the webhooks this trigger emitted, not for the ones the apps
cause in reaction. An event the simulation rejects, such as a call to a number
it does not hold, is a tool error carrying the provider's response body.

`environment_integration_state` returns the simulation's `collections` (for
example `calls`, `phone_numbers`) and every webhook delivery so far.

### `integration_state` assertions

```json
{"run_id":"run_1","type":"integration_state","slug":"telnyx",
 "collection":"calls","where":{"to":"+15550100001"},
 "require":{"state":"answered"},"timeout_ms":15000}
```

```json
{"run_id":"run_1","type":"integration_state","slug":"telnyx","deliveries":true,
 "where":{"app":"telephony"},
 "require":{"state":"delivered","status":{"gte":200,"lt":300}},"match":"all"}
```

- Give exactly one of `collection` or `deliveries: true`.
- `where` selects records and `require` is checked on each selected record.
  Keys are dotted paths. A value is either a literal compared for equality or
  an object of operators: `eq`, `ne`, `in` (list), `gt`, `gte`, `lt`, `lte`,
  `exists` (bool), `contains` (substring). An object whose keys are not all
  operators is compared as a literal.
- `match`: `any` (default) passes when at least `min_count` (default 1)
  selected records satisfy `require`; `all` needs at least `min_count`
  selected records and every one satisfying it; `none` passes when no
  selected record satisfies it.
- `timeout_ms` (up to 60000) polls the state every 250 ms until the assertion
  passes. Without it the state is checked once.
- `actual` reports `total`, `selected`, `satisfied` and up to five `samples`:
  the selected records for `any`, the violating ones for `all` and `none`.

### Deprecated: `telephony-carrier` protocol fixture

The `telephony-carrier` pack adds a hand-written "Simulated Twilio carrier"
binding. It keeps working for stored environments, and `environment_catalog`
marks it `deprecated`. New specs should bind the carrier integration with
`simulate: true`. The pack will be removed once no stored environment uses it.
`environment_voice_call` (a simulated caller talking to a realtime agent) is
separate and unchanged.

## App settings and run agents in seeds (0.13.0)

### `app_config`

A run's app copies are new installs with no settings of their own. `app_config`
sets them by app name and `config_schema` field, before each copy first starts,
so nothing restarts:

```json
"app_config": {"telephony": {"softphone_webrtc_enabled": "true"}}
```

- Values are strings, as apps read them: booleans are `"true"` or `"false"`.
  A JSON `true` is rejected.
- Environments checks the shape (at most 32 apps, 128 settings per app, values
  up to 16 KiB). When the run starts, the platform rejects a key that is not in
  the app's `config_schema`, a boolean that is not `"true"`/`"false"`, a select
  value outside its options, and an app that is not in the run.
- Settings are not copied from the source install. Secrets are not marked in
  `config_schema` and some text fields hold credentials, so a run only gets the
  settings its spec names.
- `app_config` is part of the stored spec, so it changes `spec_digest`.
- This needs Apteva with runtime app settings. An older server ignores the
  field and copies start with empty settings.

### `$agent` in seeds

A seed input can use `{"$agent": "<alias>"}` for the runtime id of the run's
agent with that alias, for example to make a Telephony routing destination
send unanswered calls to an AI agent in the run:

```json
"agents": [{"alias": "fallback", "source_agent_id": 5, "provider": "openai", "model": "gpt-realtime"}],
"seeds": [
  {"app": "telephony", "tool": "telephony_destinations_create",
   "input": {"name": "AI fallback", "kind": "ai", "config": {"agent_id": {"$agent": "fallback"}}}}
]
```

A routing flow that rings the advisers first and falls back to that
destination is then seeded with the usual `telephony_flows_*` tools.

- Agents referenced this way start before the seeds; other agents still start
  after them.
- The alias must belong to an agent in the spec. Agents without an alias cannot
  be referenced.
- Run agents have their own ids. A run's apps can only use the run's agents: the
  platform refuses an agent from another project, including the source agent.
- Fix the agent's `provider` and `model` for repeatable runs. There is no
  recorded model fixture for voice agents.

## Apps by name (0.14.0)

`app_install_ids` copies apps the project has installed. `apps` runs an app the
project has not installed, so a run can test it against simulated
integrations without a real account. For example, Telephony normally needs a
verified carrier connection before it can be installed; a run can instead start
it by name with a simulated Telnyx carrier:

```json
"apps": [{"name": "telephony", "version": ">=0.27.1"}],
"integration_bindings": [{"app": "telephony", "role": "carrier", "slug": "telnyx", "simulate": true}],
"app_config": {"telephony": {"sip_enabled": "true"}}
```

- The platform resolves each name the way it resolves required app
  dependencies: a running install in the project (or a global one), the local
  app cache, the registry, then a development checkout. `version` is an
  optional semver constraint such as `">=0.27.1"` or `"0.27.1"`.
- Nothing is installed in the project. The run's copy starts with empty
  settings and no connections; set them with `app_config` and
  `integration_bindings`.
- An app may come from `app_install_ids` or `apps`, not both. The two lists
  name at most 16 apps together.
- A snapshot records the apps a run added by name, and a run from that
  snapshot that names no apps runs them again.
- `apps` is part of the stored spec, so it changes `spec_digest`.
- This needs Apteva with runtime apps by name. An older server ignores the
  field; Environments then fails the run, naming the missing apps, instead of
  starting it without them.

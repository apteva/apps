# API Gateway

API Gateway exposes project APIs backed by Functions, installed apps, HTTP
origins, or safe AppBus invalidation streams.

## OpenAPI and restricted keys (0.17.0)

### OpenAPI per API and configuration

`api_update` (and `api_config_create`, as an override) takes an `openapi`
object:

| Field | Values | Default |
|---|---|---|
| `mode` | `off`, `generated`, `document` | `off` |
| `visibility` | `public`, `authenticated` | `public` |
| `path` | fixed gateway path | `/openapi.json` |
| `title`, `description`, `version` | info fields | API name, `config-<id>` or `live` |
| `base_path` | e.g. `/v1`, appended to the server URL | none |

- `generated` builds an OpenAPI 3.1 document from the enabled routes:
  `:id` becomes `{id}`, `*` becomes `{path}`, `ANY` expands to the five
  common methods, and each operation gets its security (API key header,
  Bearer) and `x-required-scopes`. Routes can carry `summary`,
  `description`, `tags`, `operation_id`, `deprecated`, `request_schema`
  and `response_schema` through `api_route_add`.
- `document` serves an owner-supplied OpenAPI 3.1 document
  (`openapi_document`, at most 2 MiB, checked for shape only). The owner's
  `info`, `security` and `x-required-scopes` are kept; the gateway only
  fills what is missing and reports mismatches as warnings (an operation
  with no route, a route with no operation, documented scopes that differ
  from the route's).
- Settings and document are copied into each configuration, so promoting
  or rolling back a stage moves the spec with the routes.
- The document is served at `path` with GET/HEAD only, an `ETag`
  (304 on `If-None-Match`) and `Cache-Control: max-age=60`. With
  `visibility: authenticated` any active key of the API can read it (its
  stage and IP limits apply), or any credential the API's default policy
  accepts. Requests are logged with target kind `openapi`.
- `api_openapi_get` returns the rendered document, its URL and warnings
  for the live API, a `stage_id` or a `configuration_id`.

With `mode: off` (the default) nothing changes: the path is routed as
before.

### Restricted API keys

`api_key_create` and `api_key_update` take limits, either top level or in
a `limits` object:

| Limit | Meaning | Refusal (403 `code`) |
|---|---|---|
| `allowed_stages` | stage names the key works on; stage-less requests are refused | `stage_not_allowed` |
| `allowed_cidrs` | client IP ranges; a single IP becomes /32 or /128 | `ip_not_allowed` |
| `read_only` | GET, HEAD and OPTIONS only | `method_not_allowed` |
| `allowed_methods` | e.g. `["GET","POST"]` (`ANY` is refused) | `method_not_allowed` |
| `allowed_routes` | `"METHOD /pattern"` or `"/pattern"`, matched like routes | `route_not_allowed` |

- The client IP is only the address the platform signs
  (`sdk.ClientIPFromRequest`); forwarded headers are never trusted, and a
  request with no signed address is refused when `allowed_cidrs` is set.
- Limits apply to header keys, Bearer keys and WebSocket tickets alike.
- Error bodies are `{"error": "...", "code": "..."}`; the request log
  records `[code] message`.

`api_key_update` changes an active key's `name`, `scopes`, `claims`,
`metadata`, `expires_at` (empty or null removes it), limits or
`template`. A limit field given replaces only itself; null clears it.
Every update closes the key's open WebSockets and event streams (close
code 4005 "credential changed") and drops its unused tickets, so
connections are checked again against the new values. Pass `actor` to
record who made the change in the app log.

### Key templates

`api_key_template_save` / `_list` / `_delete` manage named presets per API:
scopes, claims, limits, `ttl_seconds` and `usage_plan_id`. `api_key_create`
and `api_key_update` take `template` (name or id): its values are copied
onto the key, explicit fields in the same call win, and the key keeps the
template id. Changing or deleting a template never changes existing keys.
If attaching the template's usage plan fails on create, the key and its
secret are still returned with `usage_plan_error`.

### API keys as Bearer tokens

On `any_of` policies that accept API keys, `Authorization: Bearer
aptv_api_...` is now treated as an API key instead of being sent to the
JWT or authorizer methods. Sending both a Bearer key and `X-API-Key` is a
400.

## Function route stages (0.15.0)

A `function` route may set `stage` (via `api_route_add`), the Functions stage
it invokes. It accepts a literal name or the same placeholders as targets:

```json
{ "target_kind": "function", "target_ref": "fx-ui-api", "stage": "{{stage.vars.functions_stage}}" }
```

The value is resolved per stage-served request and sent to Functions as
`stage` (the `?stage=` proxy parameter for public routes, the `stage` input of
`functions_invoke_authenticated` for authenticated ones, which needs Functions
1.23.0). It is never sent as a raw placeholder: a missing variable, a resolved
value that is not a valid stage name (`^[a-z0-9][a-z0-9-]{0,39}$`), or a
templated stage on a request not served by an API stage fails with
`stage_config_error` without calling Functions. A value that resolves to empty
runs the function's active version. Functions refuses unknown or paused
stages. Admission (`function_ids`) is unchanged: it is by function id and
covers every stage. Request logs record the resolved `target_stage`.

## Stage variables and rollback (0.14.0)

A stage may carry `vars`, a JSON object of string values set with
`api_stage_create` or `api_stage_update` (an update replaces the whole map).
For requests served by a stage hostname, a route's `target_ref`, `target_path`
and the string values of its `events` configuration may reference:

- `{{stage.name}}` — the stage's name
- `{{stage.vars.<key>}}` — a stage variable; keys use letters, digits, `_` or
  `-` and start with a letter or `_`

So one immutable configuration can serve `staging` and `production` with
different backends:

```json
{ "target_kind": "http", "target_ref": "{{stage.vars.backend}}", "target_path": "/{{stage.name}}/orders" }
```

Placeholders are checked when routes are written and when configurations are
snapshotted; any `{{stage...}}` other than the two forms above is rejected.
Other `{{...}}` text is left alone. Creating, updating, promoting or rolling
back a stage fails when its configuration references a variable the stage
does not define. If a variable is still missing at request time, or the
resolved target is not a valid target, the request fails with HTTP 500 and
`error_code: stage_config_error` (logged) and never substitutes an empty
string. Values are plain strings (at most 2048 bytes, no line breaks, no
placeholders) and are not re-expanded. Requests that do not go through a stage
leave placeholders untouched. Vars are configuration, not secrets: they are
returned by stage reads and resolved targets appear in request logs.

Every promote or rollback records the replaced configuration in
`previous_configuration_id`. `api_stage_rollback` with only `stage_id` returns
to it (a second rollback goes forward again) and errors when the stage has no
previous configuration; pass `configuration_id` to pick one. Promoting to the
configuration the stage already serves changes nothing.

Each stage has a `rev`, bumped on every change. `api_stage_update`,
`api_stage_promote` and `api_stage_rollback` accept an optional `expected_rev`;
on a mismatch they return a rev conflict and change nothing. Promote and
rollback read, check and move the stage in one transaction. Snapshot restore
rewrites old runtime URLs inside stage vars like other stored URLs.

## Snapshot restore (0.13.0)

When an Apteva runtime is restored from a snapshot, the app SDK moves every
`project_id` to the new runtime before the gateway mounts; API, route, key,
configuration and stage ids do not change. Function targets keep naming their
function and authenticated routes keep Functions' `function_ids`, which the
Functions restore preserves. The restore hook rewrites URLs that embed the old
runtime's public URL (HTTP route targets and app authorizer issuers).
Browser-origin policies and stage exposures are registered again at mount.

## Alternative authentication methods (0.12.0)

An API or route can use `auth.kind: any_of` to accept either a bearer session
or a scoped API key. One request selects one verifier by credential location
and reaches the same backend with its verified identity. The dashboard exposes
this policy as **Bearer session or API key**. See
[the authentication configuration](AUTHORIZATION.md#alternative-authentication-methods)
for method settings and credential carriers.

## Generic API credentials (0.10.0)

API keys remain API-scoped opaque secrets, but may now carry an optional
generic `subject_type`/`subject_id`, bounded verified `claims`, exact
case-sensitive `scopes`, an RFC3339 expiration, management-only `metadata`, and
an external credential identifier. The gateway assigns the authoritative
principal subject (`api_key:<internal-id>`); application identifiers remain
opaque values and no subject type or identifier format is hard-coded.

```json
{
  "api_slug": "commerce",
  "name": "order client",
  "subject_type": "service",
  "subject_id": "worker-42",
  "claims": { "tenant_id": "tenant-a", "region": "eu" },
  "scopes": ["orders:read", "orders:write"],
  "expires_at": "2027-01-01T00:00:00Z",
  "external_id": "credential-42",
  "idempotency_key": "issue-42"
}
```

The plaintext secret is returned only for a newly created credential. Retrying
the same issuance key returns the existing metadata with `created: false` and
no secret; reusing it with different arguments is rejected. Existing keys have
empty identity, claims, and scopes with no expiration, so existing routes are
unchanged. A route opts into scope enforcement explicitly:

```json
{ "kind": "api_key", "required_scopes": ["orders:write"] }
```

All listed scopes are required. Metadata is never forwarded. Functions receive
only the gateway-owned identity plus the stored generic claims, subject fields,
and scopes, and continue to own business authorization and billing-sensitive
decisions.

Optional usage plans attach a token-bucket `rate_limit`, `interval_seconds`, and
`burst` to a key. They are operational traffic controls, not subscriptions,
entitlements, billing quotas, or durable usage ledgers. Buckets are local to an
API app process and reset when that process restarts; deployments requiring a
strict cross-replica commercial limit must enforce it in shared infrastructure.

## Optional configurations and stages (0.9.0)

Existing APIs remain mutable and continue to resolve exactly as before. The
`api_config_create` tool creates an immutable snapshot of the current API and
its routes; `api_config_clone` creates another immutable version without
changing the live API. `api_stage_create` then points a named stage at a
configuration. If the stage has a hostname, requests for that hostname use the
stage's configuration; otherwise the stage is management-only.

`api_stage_promote` and `api_stage_rollback` atomically move the stage pointer
between configurations. Stage CORS/auth JSON can override the snapshot's
defaults, while API keys remain API-scoped. Stages are deliberately opt-in:
legacy API hostnames, slug URLs, route mutations, keys, and logs retain their
existing semantics when no stage hostname is configured.

See [AUTHORIZATION.md](AUTHORIZATION.md) for configurable authorizers, normalized
principals, trusted Function request envelopes, and CORS for resumable streams.

## AppBus invalidation routes

Use `target_kind: app_events` to turn events from any installed app into an
authenticated public SSE endpoint. The source app and allowed topics are fixed
in the route. The public client cannot select another AppBus lane.

```json
{
  "api_slug": "sales",
  "method": "GET",
  "path_pattern": "/events",
  "target_kind": "app_events",
  "target_ref": "tables",
  "auth": { "kind": "api_key" },
  "events": {
    "topics": ["row.inserted", "row.updated", "row.deleted"],
    "match": { "data.table": "ventes" },
    "output": { "type": "invalidate", "resource": "ventes" },
    "coalesce_ms": 200
  }
}
```

The endpoint emits an initial `ready` event that tells the client to reload its
atomic endpoint. Matching AppBus events are coalesced and projected to the
static `output` object:

```text
event: ready
data: {"type":"ready","revalidate":true}

id: 42
event: invalidate
data: {"type":"invalidate","resource":"ventes"}
```

Raw AppBus payloads, project IDs, install IDs, row IDs, and other internal data
are never forwarded. `match` accepts at most 16 `data.*` comparisons. A
comparison can be an exact JSON scalar or a bounded `in` allowlist:

```json
{
  "topics": ["row.*"],
  "match": {
    "data.table": {
      "in": ["appels", "ventes", "prospects", "rapports"]
    }
  },
  "output": {
    "type": "invalidate",
    "table": "$data.table"
  }
}
```

An output may project a complete `$data.*` value only when the same path is
constrained by an exact or `in` matcher. This preserves the allowlist boundary:
unmatched fields and arbitrary event payload data cannot be exposed. Projection
tokens embedded inside larger strings are not expanded, and `output.type` must
remain static.

Coalescing is keyed by the rendered output. If several allowed resources change
inside one window, each resource receives one invalidation in AppBus sequence
order; repeated changes to the same resource collapse into one frame. Topic
patterns can be exact, `prefix.*`, or `*`. Streams require `api_key`,
`auth_jwt`, `authorizer`, or `any_of`; public event routes are rejected. Clients can reconnect with
`Last-Event-ID` or `since`, and the endpoint sends 15-second heartbeat comments.

API Gateway shares one internal AppBus connection per project and source app,
fans it out to public clients, bounds per-client buffers, and treats
invalidations as level-triggered. Slow or reconnecting clients use the initial
`ready` event to recover by reloading current state.

## 0.6.0 upgrade behavior

This release is based on `api/v0.5.0` and pins `app-sdk` to `v0.74.1`.
Its manifest targets Apteva 0.42.3 or newer. The embedded manifest is the same
file used for installation. See [VALIDATION.md](VALIDATION.md) for tested scope
and [PERFORMANCE.md](PERFORMANCE.md) for reproducible measurements.

- Management operations use the authenticated project context. Conflicting
  `project_id` / `_project_id` arguments are rejected. Global installations
  need the selected project in the platform request; a direct management call
  still requires the SDK's sidecar authentication.
- Auth policies must be JSON objects with `kind: public`, `api_key`, or
  `auth_jwt`; `{}` inherits the API policy. Existing malformed policies fail
  closed. JSON strings containing valid policy objects remain supported.
- Credentials in `Authorization`, `Cookie`, `X-API-Key`, internal Apteva and
  forwarding headers, and gateway routing/key query parameters are removed
  before forwarding. Function events receive a verified identity object.
  Upstreams that previously depended on implicit credential forwarding need
  their authentication design updated.
- App targets require an installed, bound app, declared dependency, or the
  optional `upstream` integration binding. Creation checks its `/health`
  callback. Dispatch uses the outbound token and resolved project through the
  platform's bound-app callback. Public Function routes use that HTTP callback contract. Authenticated
  Function routes use the app-only `functions_invoke_authenticated` MCP
  callback with configured `auth.function_ids`; see [AUTHORIZATION.md](AUTHORIZATION.md).
- Lower route priority wins; at equal priority, literal segments beat named
  parameters, which beat terminal `*`; exact methods beat `ANY` for equal
  path specificity. Exact paths beat a catch-all with an empty suffix. Zero
  priority is valid. Wildcards must be terminal. Root patterns stay `/`.
  Encoded path segments and configured upstream query parameters are preserved.
- HTTP/app redirects are returned to the caller. SSE headers and chunks flush
  immediately. Upgrades (including WebSockets) are explicitly rejected.
  Interrupted responses terminate the client connection and record an error.
- Structured function responses require `statusCode` (200–599), optional
  `headers`, and `body`; objects with a normal `body` field alone remain JSON.
  Header values may be strings or arrays of strings. Invalid envelopes produce
  a gateway error. HTTP errors and empty upstream responses retain their status.

## Resource bounds and lifecycle

HTTP/app request bodies stream with an 8 MiB limit. Buffered function input is
limited to 1 MiB and nonstreaming function output to 2 MiB; overflow fails
explicitly. Management JSON is limited to 1 MiB. Body reads have a 30-second
limit and auth calls five seconds. Upstream response headers use the route
budget, with no separate header cutoff.
Route timeouts accept integer milliseconds from 1 to 300,000 (default 30,000).
Streaming writes have a 15-second deadline. These are fixed implementation
bounds in this candidate, rather than per-route configuration options.

A sidecar admits at most 256 concurrent gateway requests, including at most
128 public AppBus streams. Each shared source hub retains 256 events, with a
64-event queue per subscriber and 512 KiB maximum aggregate SSE frame. Overflow,
upstream loss, or sequence reset closes affected clients; reconnecting clients
must honor `ready` by reloading current state. `coalesce_ms: 0` means immediate
invalidation. Key revocation, API/route mutation and deletion cancel affected
streams; JWT streams expire with their verified token.

Route snapshots are immutable, invalidated on mutations, and refreshed after
one minute. At most 1,024 API snapshots are retained per database. Response
buffers and identical event projections are reused. Key last-use timestamps
are sampled at most once per minute; key validity itself is checked every time.

Diagnostic request logs use a bounded 512-entry queue and transactions of up
to 64 rows. Reading logs drains queued entries first. Retention removes entries
older than seven days and converges on a 100,000-entry cap through bounded
batches. Saturation drops diagnostic entries and emits a warning; logs are not
a durable billing/audit ledger. Shutdown drains the queue. Logs have request
IDs, credential redaction, and an ID cursor (`before_id`) for stable pagination.
API deletion atomically removes its routes, keys and logs, while preventing a
finishing request from recreating deleted logs.

Browser-origin synchronization and hostname cleanup are persisted and retried
every 30 seconds, including after restart or deletion. The panel preserves
advanced CORS fields and explicit disablement, shows pending/error state,
cancels stale selection loads, and only enables actions on current rows.

DNS automation selects the longest managed zone, uses A/AAAA/CNAME appropriately,
and refuses unrelated conflicting records. Existing compatible records remain
externally owned. Cleanup checks the recorded ID, name, type and value before
removing a gateway-created record; records predating this migration are not
claimed or deleted. External DNS edits can race provider calls: the Domains API
has no compare-and-swap/create-only operation, so use manual mode when other
systems simultaneously manage the same record. Failed cleanup remains visible
and retryable. A hostname cannot be claimed by a second API while its prior
owner or cleanup record exists.

## Upstream deadlines and correlation

For `function`, `http`, and `app` routes, `timeout_ms` is the configurable total
request budget (default 30,000 ms, range 1–300,000 ms). It starts before
authorization and includes request forwarding, upstream queueing/preparation, execution, and
response transfer. Response headers may arrive at any point within that budget;
there is no separate 10-second header cutoff. Authentication and upload read
limits are also independently capped and cannot extend the route budget. `app_events` retains its streaming policy.

Set a route budget to cover the intended upstream work **and** queue/preparation
and transfer time. For example, a 45,000 ms route can allow a 30,000 ms Function
invocation plus forwarding/transfer headroom. Functions currently starts its own
`timeout_ms` before preparation and admission, so its queue consumes its own
invocation budget too; increasing the Gateway budget does not extend that
Functions deadline. `limits.queue_timeout_ms` independently limits Functions
admission waiting. A shorter outer deadline always wins; no stage resets it.

Gateway deadline errors are JSON with `error`, `error_code`, and `request_id`:

| Code | Meaning | HTTP |
|---|---|---|
| `gateway_timeout` | Route's total budget expired | 504 |
| `queue_timeout` | Functions reported that its admission wait expired | 504 |
| `upstream_timeout` | Upstream execution/service or an incoming deadline expired | 504 |
| `client_cancelled` | Incoming request was cancelled | 499 in logs; no response can be delivered to a disconnected browser |

Capacity rejection without waiting remains a capacity error, not a timeout.
Functions retains the specific resource constraint in its error details and
adds `queue_timed_out` when waiting, rather than admission itself, failed.
When streaming headers have already been sent, the Gateway logs the classified
failure and aborts the response; it cannot replace the committed status/body
with JSON. Client cancellation continues through the upstream HTTP context.

The Gateway creates `X-Request-ID` and replaces any client-provided value.
Functions receives it both as an HTTP header and `event.request_id`, persists it
in invocation resources, and includes it in completion logs. Calls to Tables
carry `_request_id` as diagnostic metadata through the MCP bridge; Tables strips
it before operation validation and emits it with tool name, project, duration,
and success/error. Correlation metadata does not grant access or carry query
arguments, user data, credentials, or tokens. This complete correlation path
requires the corresponding Functions and Tables changes as well as the Gateway.

Run the real-duration regression with:

```sh
API_LONG_UPSTREAM=1 GOWORK=off GOTOOLCHAIN=go1.26.6 go test -race -run TestUpstreamHeaderBudgetRealDurations -v .
```

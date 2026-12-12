# Agent to Agent

The A2A app gives Apteva agents one tool surface for local and remote
communication. It preserves the local task ledger and live-thread delivery,
and adds A2A JSON-RPC transport between configured Apteva installations and
public third-party agents.

Install one global A2A app per participating Apteva installation. That app is
the installation's A2A node: it owns the stable node ID, generates cards for
local attached agents, stores inbound authoritative tasks and outbound task
records, and communicates with configured peer installations.

## Project overview (v0.8.0)

The authenticated overview export counts active exchanges, requests waiting
for input and completed exchanges. Counts follow the existing task ledger.
The export omits participants, correlations and message content.

## Live team activity (v0.7.0)

This version needs a server that supports AppBus activity mappings from
app-sdk v0.131.0 and a dashboard with Live team. Install or refresh the app
manifest on that server. Earlier strict manifest readers reject these fields.

An ordinary `agent_ask` is a consultation. When B assigns work from incoming
task 12 to a different agent C, B can call

```json
{"to":"C","message":"Prepare the report","intent":"delegation","parent_task_id":"12"}
```

B receives a new task ID and waits for C's reply, then answers A on task 12.
The parent must be an open ask received by B in the current project.
A consultation may also specify a parent. Transferring work between threads
of one agent keeps the original task and creates no agent handoff.

The `collaboration` mapping uses `task.created` for the first message and
`task.updated` for subsequent legs. The task ID correlates each pair and
the root task ID groups the chain. Live team sees A → B sent, B → C handoff,
C → B replied and B → A replied. A responder's failure report is a reply.
An unsuccessful direct delivery produces a failed action. A queued retry
keeps its event ID. Remote agents, automatic timeouts and terminal topic
aliases never produce local movements. Only identity and correlation metadata
reach the activity feed.

## Theme and layout correction (v0.6.1)

The panel follows the compact layout used by Tasks and CRM. It uses the host's
`--font-base`, radius, shadow, and palette tokens, including terminal/clean
identity changes and dark/light mode switches. All four views use the full
available width with standard panel padding. The header, metric cards, rows,
and controls are compact; short exchange lists no longer stretch to match the
adjacent column. The browser suite covers all four theme/mode combinations,
wide screens, mobile layouts, and a single-exchange overview.

## Network workspace (v0.6.0)

The project panel now opens on **Overview**, with all-time project totals,
active exchanges, requests waiting for input, delivery/sync retries, and recent
activity. Select a metric or exchange to inspect the underlying work.

- **Agents:** search local A2A-attached agents and cached remote agents by name,
  capability, or installation. Inspect Agent Cards and jump to an agent's
  exchanges. The optional network map shows configured installations and public
  agents; selecting a connection opens its directory.
- **Exchanges:** search the complete project ledger, including message content;
  filter by agent, connection, status, and UTC creation dates. Results paginate
  in groups of 30. Details include a message timeline, returned text, structured
  data and file artifacts, remote sync context, and links to local agent threads.
- **Connections:** guided public-card and node setup, cached agent lists,
  credential-presence indicators, explicit discovery checks, and editable
  inbound discovery/invocation grants for operator-managed nodes.

Connections are installation-wide; local agents, totals, and exchanges are
project-scoped. Remote entries are labeled cached, and checks are timestamped.
A successful discovery check does not assert that task execution works.

## Local access organigram (v0.6.4)

The **Access** view composes a project communication organigram. It shows which
attached local agents may start work with one another and lets an operator edit
target-owned rules for discovery, new work, one-way messages, and task
continuation. The editor offers a compatibility default, all attached agents,
a selected allowlist, or nobody. A missing local rule preserves the trusted
project behavior from earlier releases; a saved rule opts that target into
explicit access control. Existing accepted tasks can still finish after new
work is revoked.

Remote node connections continue to use their installation-wide discovery and
invocation grants. Both local rules and remote grants are evaluated before
delivery, and remote task inspection/cancellation also requires the current
invocation grant.
Connections start as "Not checked" each time the panel is opened. Failed checks
keep the last cached directory available. Successful checks hide agents no
longer advertised while preserving the routing records used by existing tasks.

## Unanswered local asks

Local asks default to a 10-minute response lease, configured with
`task_timeout_seconds`. A `working` reply refreshes the lease, so an agent can
keep a long-running request alive with progress updates. Once the lease
expires, the worker atomically records a `failed` timeout reply and sends it to
the original requester; if that notification cannot be delivered, it remains
in the normal pending-delivery retry queue. The panel marks open requests as
**Overdue · awaiting response** before the worker closes them.

This timeout applies only to local tasks. Remote tasks remain open for their
remote A2A lifecycle and expose polling failures or pending delivery state for
operator action. A saved reply with failed delivery is never treated as an
unanswered request.

No dashboard rebuild is needed: the panel bundles its own scoped CSS and uses
the dashboard's theme variables. Migration 007 adds directory visibility while
preserving existing tasks, messages, peers, and routing records.

Authenticated operator endpoints added or expanded:

```text
GET   /overview?project_id=...
GET   /network?project_id=...
GET   /network/card?project_id=...&address=a2a:...
GET   /access?project_id=...
PATCH /access?project_id=...  {"target_agent_id":42,"action":"invoke","mode":"selected","subject_ids":[41]}
GET   /tasks?project_id=...&q=...&status=...&peer=...&agent_address=agent:41&from=YYYY-MM-DD&to=YYYY-MM-DD&limit=30&offset=0
POST  /connections/{id}/check?project_id=...
PATCH /connections/{id}?project_id=...  {"discover_agents":[],"invoke_agents":[]}
```

`/tasks` returns `total`, `limit`, and `offset` alongside `tasks`. Task rows add
request previews, message and pending-delivery counts, retry counts, and local
thread references. Overview totals cover the full ledger, independently of
pagination. Directory and message failures are visible and retryable.

## Agent flow

1. `agents_discover` searches local agents and every configured connection.
   Passing `card_url` also discovers a public Agent Card directly in the same
   call and caches it as a connection.
2. Every returned `address` is immediately accepted by `agent_send` and
   `agent_ask`.
3. `agent_get` is optional and returns the complete current Agent Card.
4. Remote replies are synchronized into the originating local thread.

Agents never receive peer credentials or raw routing configuration.

Incoming asks are dispatched by the recipient's main thread. Small,
self-contained requests can be completed there. Larger or long-running work
should be assigned to a suitable existing worker or a newly spawned focused
worker; an arbitrary idle conversation thread is not an owner. A delegated
worker claims the original task with a `working` reply before doing domain work
and sends its terminal result with the same task ID, so the responder thread
and delivery path remain traceable.

## Connections and peer registry

Every remote installation is a generic peer in `a2a_peers`; there are no
Fleet-, hub-, or tenant-specific peer types. Peer credentials are encrypted
with the installation's A2A key before they are written to the app database.
Set `A2A_MASTER_KEY` to a base64-encoded 32-byte key to provide that key from a
secret manager; otherwise A2A creates `a2a-peer.key` beside its database.

The project panel's **Connections** view adds either:

- a public Agent Card URL, with an optional outbound bearer token; or
- another Apteva A2A node, with its reciprocal pairing token and grants.

Both use the existing peer and remote-card cache tables. Public cards are
validated before storage, must use HTTPS, cannot redirect, and cannot target a
private network. Public-agent HTTP connections resolve and check the destination
at dial time and connect directly to that checked IP. For local test servers
only, set `allow_loopback_public_agents=true`; it defaults to false and does not
permit other private networks. An anonymous public card never becomes an inbound
credential. Agent discovery preserves operator-supplied connection credentials.

Node connections added in the panel default to no inbound access. Choose explicit
discovery and invocation grants; `*` explicitly grants all exposed agents across
the installation. Remote access requires a current A2A attachment, including on
platforms that do not report attachment metadata (which fail closed).

Bound apps can reconcile relationships without exposing administrative tools
to agents:

```text
node_info
peer_upsert
peer_remove
```

These operations are `app_only`. A peer created through `peer_upsert` is owned
by the authenticated calling app install, and no other app install can update
or remove it. This lets a lifecycle controller such as Fleet pair nodes while
A2A remains the direct discovery and message transport.

## Manual peer configuration

Automation is not required. Configure each participating global A2A app with a
reciprocal entry in the encrypted `peers_json` install setting:

```json
[
  {
    "id": "main",
    "name": "Main instance",
    "base_url": "https://agents.example.com/api/apps/a2a",
    "token": "a-unique-high-entropy-shared-token",
    "discover_agents": ["Support"],
    "invoke_agents": ["Support"]
  }
]
```

`discover_agents` and `invoke_agents` are target-side grants for requests
arriving from this peer. Entries may contain `"*"`, a local agent name, a
local numeric agent ID, or the generated opaque card ID. Empty lists deny the
action.

Each relationship should use a different token. HTTPS is required except for
loopback development URLs.

`peers_json` remains a backwards-compatible desired-state input for
operator-managed peers. At mount, A2A imports and reconciles those entries into
the same registry without overwriting peers owned by an app install.

## HTTP surface

Peer-authenticated routes:

```text
GET  /api/apps/a2a/directory/agents
GET  /api/apps/a2a/agent-cards/{card_id}
POST /api/apps/a2a/agents/{card_id}
```

Apteva-node JSON-RPC supports A2A 1.0 `SendMessage`, `GetTask`, and
`CancelTask`, including the wrapped `SendMessage` response. The historical
`message/send`, `tasks/get`, and `tasks/cancel` aliases remain for existing
Apteva nodes. Outbound node calls fall back only on an explicit method-not-found
response, never on timeouts or ambiguous failures.

Agent Cards advertise JSON-RPC with streaming and push notifications disabled.
The origin app polls open remote tasks and delivers state changes through the
existing local A2A event mechanism.

For third-party cards, the client negotiates from the card: modern A2A v1 uses
`SendMessage` and the `A2A-Version` header; legacy v0.3 cards use the older
wire shape. Synchronous public replies are written immediately to the same
outbound task ledger. Text, structured, and file artifact payloads are retained
with the task, and their content is included in delivered results. Follow-ups
use the same response adapter as initial sends. Following up a terminal outbound
task starts a new tracked task within its existing remote context.

Apteva-to-Apteva one-way sends use the `apteva.one_way` request metadata flag;
the receiver records a completed message without requesting a reply. Other A2A
services may process one-way sends according to their own task semantics.

Reply state, content, and pending delivery are stored atomically. Failed local
notifications retry even after completion. Delivery is at least once: a crash
after the platform accepts an event but before acknowledgement can repeat that
event. Polling selects least-recently-polled tasks, uses four concurrent network
requests with a four-second project budget, and backs failed tasks off for
30–240 seconds. Directory refreshes do not renew cached Agent Card lifetimes.

## Tests

Run deterministic app tests with `GOWORK=off go test -mod=readonly -race ./...`.
From the apps repository root, run `bun install --frozen-lockfile` and
`bun run test:a2a-ui` for the React interaction tests. Run
`bunx playwright test --config mcp/a2a/playwright.config.ts` for browser coverage
of desktop/mobile layouts, themes, navigation, artifacts, setup, and recovery.
The browser suite uses synthetic data on loopback only; run
`bun run mcp/a2a/ui/preview-server.ts` to inspect that preview manually.
Build the shipped bundle with `bun run scripts/build-panels.ts --app a2a`.
 Run the real-agent suite
with the topology-capable CLI from this app directory:

```sh
apteva test --tier 3 --provider openai-codex --model gpt-6.1-sol ./scenarios
```

The suite covers same-project communication, global-install project isolation,
two-node request/reply and follow-up flows, peer grants, a hub connected to two
independent tenant nodes, a Fleet-style tenant agent contacting a main-node
agent, direct recipient-main handling, focused-worker dispatch that avoids an
unrelated idle conversation worker, and an Apteva agent talking to a live
public third-party A2A agent.

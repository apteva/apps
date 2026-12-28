# Instances

[Native apps on Apple silicon](docs/native-macos.md) · [Server integration guide](docs/server-darwin-handoff.md)

SSH credential storage and upgrade behavior: [encrypted SSH vault](docs/ssh-credential-storage.md).

Macs, machines behind a router (reverse tunnels), public SSH for those machines and online status: [details](docs/macos-and-reverse-tunnels.md).

Compute-host inventory for Apteva. Manages the local machine + remote VPS
instances under one MCP/REST surface.

## OVH catalog transfer (0.12.1)

OVH's current dedicated catalog exceeds the gateway's regular 10 MB JSON cap.
The integration's `*_catalog_download` tools carry JSON in a binary envelope;
Instances enforces a 32 MiB decoded cap and caches a compact projection shared
by concurrent catalog requests. Repeated per-option price arrays are omitted
from the fleet catalog; the final provider quote still includes all charges.
Refresh the OVH integration catalog to obtain the three download tools.

## OVH compute products (0.12.0)

OVH now includes Public Cloud VMs, standalone VPS, standard dedicated servers and
Eco bare metal. Catalogs come from the account's current billing subsidiary;
locations, hardware options and available Linux images stay provider-driven.
Product metadata supplies hardware facts. Catalog availability is indicative:
OVH validates the selected plan, options and stock during quoting/checkout.

Refresh the `ovhcloud` integration catalog before updating/using this release.
The catalog preserves existing Public Cloud tool names and adds order carts,
service delivery, VPS/dedicated installation and cancellation operations. Select
EU, CA or US in the connection's public `api_endpoint` field (EU default).
`service_name` remains the Public Cloud project ID and is optional for standalone
VPS/dedicated-only accounts. Tokens must allow the chosen product APIs and, for
contract orders, `/me` and the relevant order/billing routes. Project-only tokens
can still use Public Cloud when contract/catalog permissions are unavailable.
An unavailable product family does not hide the others on that endpoint.

Provisioning in the panel first displays **Review order**, including OVH's
itemized total, taxes, hardware/license choices, commitment and contract terms.
**Place order** checks that the quote is unchanged, then charges the configured
OVH payment method. It does not waive the cooling-off period. Delivery can take
hours or await payment/account verification. Linux installation and generated
SSH-key access happen only on the service identified by that exact paid order.
Normal setup, monitoring, commands, file transfer, tunnels and native deployment
then use the existing host paths. Physical/VPS disks use their offer options;
Public Cloud block volumes cannot attach to standalone VPS/dedicated hosts.

API/MCP callers use `instance_quote` with a unique `ovh.request_key`, then send the
same input and returned `ovh.quote_id` to `instance_create`. Contract size IDs are
`ovh/vps/<plan>`, `ovh/baremetalServers/<plan>` or `ovh/eco/<plan>`, and locations
use `ovh/<product>/<datacenter>`. `ovh.addons` maps family names to arrays of option
plan codes (one entry for an exclusive family). Optional per-addon configuration
is under `ovh.addon_configurations[optionCode]`. All fields and human descriptions
are discovered in `server_types[].ovh_offer`; no plan codes are hardcoded.

The durable order journal handles duplicate requests and restart recovery.
Uncertain checkout or reinstall responses are never replayed automatically.
Recovery inspects the recorded cart/order/task and generated SSH identity; if OVH
cannot expose an unambiguous result, the row stays pending for operator
reconciliation. Cancellation can require the token OVH emails its account
administrator: the panel and `instance_order_status action=confirm_termination`
consume it without storing it. Inventory remains until provider absence is
verified; cancelling an undelivered order never installs the eventual server.
Unused local quote records expire after seven days and are capped per account;
paid/unresolved orders are retained. Provider carts expire independently.

This release does not add a common app API for provider VM snapshots, S3 buckets
or paid hardware upgrades; the integration exposes their provider primitives,
while existing native app-data snapshots and Public Cloud data volumes continue
to work. Dedicated OSes requiring custom images or Windows credentials are not
advertised as eligible Linux installations.

Validation uses official API schemas/public catalogs and local provider fixtures,
including UI review, duplicate purchase prevention, interrupted checkout/install,
exact service ownership, regional permissions, cancellation/token redaction and
provider comparison. No paid OVH resources were ordered and production was not
updated during release validation.

## Native large-state transfer (0.10.0)

The native backend implements Server's negotiated `state_transfer` contract with
independent 8 GiB archive/expanded defaults, 16 GiB hard ceilings, streamed
validation, state filesystem metadata, disk preflight and bounded progress.
Existing restore ownership, stopped-writer, SHA-256, SQLite WAL and crash-recovery
protections remain in force. Headerless clients keep the 512 MiB legacy policy.
See [configuration, Server compatibility and progress](runtime/snapshot-limits.md).

## Why

Several apps need to "run a workload somewhere": Live Link's self-vps
tunnel needs a public-IP machine for the tunnel server; Deploy's planned
SSHRuntime ships releases to a VPS; Backup wants an off-host target;
future Containers/Database/MQTT/game-server apps all want a Linux box.

Instead of each app binding cloud-provider integrations directly and
duplicating provisioning + SSH plumbing, they bind **Instances** as a
`kind: app` integration and call:

```
instance_run_command(host_id, cmd)
instance_upload_file(host_id, path, content_b64)
instance_metrics(host_id)
```

`host_id=0` is the **local Apteva machine**, auto-seeded at app mount.
Other ids are remote hosts provisioned via one of the bound cloud integrations or
registered as externally managed SSH machines.

## Tools

| Tool | Purpose |
|---|---|
| `instance_list_providers` | List bound provider connections and the configured default. |
| `instance_create` | Provision compute through the bound provider, including VPS, GPU Pods, Scaleway Dedibox, and Apple silicon. |
| `instance_register` | Register an existing SSH host, including a Mac, and generate its dedicated SSH key. |
| `instance_get` | Fetch one instance row |
| `instance_list` | List all instances; optional `provider` / `status` filters |
| `instance_destroy` | Terminate managed upstream + remove row, or only forget an external host (refused for local id 0) |
| `instance_public_ssh_pause` | Cut or restore public SSH on a tunnel machine without contacting it; keeps the port and limits. |
| `instance_run_command` | Shell command. Local: in-process exec. Remote: SSH. Other apps can send up to 64 KiB of `stdin`. |
| `instance_upload_file` | Write a file. Local: filesystem (path-allowlisted to `<dataDir>/local-files/`). Remote: SCP-equivalent over SSH. |
| `instance_wait_ready` | Poll until SSH reachable. |
| `instance_metrics` | Latest continuously collected snapshot plus collector health/freshness. |
| `instance_metrics_history` | Bounded history with original 250ms CPU/core peaks and timestamps, averages, threshold durations and coverage. |
| `instance_metrics_incidents` | List spike recordings or retrieve one incident with best-effort process attribution. |
| `instance_monitoring` | Read collector version/health or set `enabled` per host. |
| `instance_storage_capabilities` | Describe boot/data support, storage classes, tiers, and lifecycle operations for a provider. |
| `instance_list_storage_types` | List generic storage tiers and their provider-native mappings. |
| `instance_volume_create` | Create a managed data volume, optionally attaching and preparing it inside the guest. |
| `instance_volume_list` / `instance_volume_get` | Inspect volumes tracked by Instances. |
| `instance_volume_attach` / `instance_volume_detach` | Attach or retain data storage independently of compute; detach safely unmounts prepared filesystems first. |
| `instance_volume_prepare` | Safely format-if-blank, persist by UUID, mount, and verify an attached Linux data block volume over SSH. |
| `instance_volume_resize` | Grow a provider volume; shrinking is refused. |
| `instance_volume_delete` | Delete a detached app-managed data volume with explicit confirmation. |
| `object_storage_list_providers`, `object_storage_list_plans` | Discover bound object-storage providers, locations, and tiers. |
| `object_storage_create` | Provision object storage and return its S3 credentials once. |
| `object_storage_get`, `object_storage_list` | Inspect managed object-storage resources without exposing secrets. |
| `object_storage_rotate_credentials` | Rotate credentials and return the new secret once. |
| `object_storage_destroy` | Delete provider storage and revoke its managed credentials with explicit confirmation. |

## Local instance (id=0)

Auto-seeded at `OnMount`. Always `provider='local'`, `status='ready'`,
`public_ipv4='127.0.0.1'`. Cannot be created or destroyed via the public
API — only `ensureLocalInstance` touches it.

`instance_run_command` on local routes to `exec.Command("sh", "-c", ...)`
with a 30s default timeout.

`stdin` (also on `POST /api/instances/<id>/run`) sends text to the command's
standard input exactly as given: UTF-8, up to 64 KiB, no newline added, then
closed. Use it for secrets, which the command line would show in `ps`.
Instances never stores or logs it. Calls made by an agent with `stdin` are
refused, because the platform records agents' tool inputs. Output is returned
as is, so the command must not print the secret, and must not pass it on as an
argument to another program.

`instance_upload_file` writes under
`<dataDir>/local-files/` with path-allowlist + traversal guards.

## Managed remote instances

An install can bind multiple cloud providers at once and choose one per
catalog or provisioning request; the configured default is used when no
provider is specified. The app has provider adapters for Hetzner, DigitalOcean, Clouding.io, UpCloud, Contabo, Vultr,
AWS EC2, Scaleway, Huawei Cloud, Linode, OVHcloud, and RunPod. Catalog,
provisioning, SSH readiness, recovery, and deletion are normalized into the
same instance contract.

## Storage model

Storage uses independent `role` and `storage_class` dimensions. `boot` versus
`data` describes what the disk does; `local`, `block`, `network`, or
`ephemeral` describes how the provider implements it. A Scaleway SBS boot disk
is therefore `role=boot` and `storage_class=block`.

Omitting `storage` from `instance_create` preserves the provider/image default.
Providers that support configurable boot storage accept
`storage.boot.size_gb`, `storage_class`, `tier`, and `delete_policy`.
`provider_type` remains an advanced provider-native override. Provider/type
catalog rows expose boot-storage constraints so unsupported combinations are
rejected before provisioning. Data volumes default to
`delete_policy=retain`; app-owned volumes can instead use `with_instance`.
Destroy first detaches retained data volumes and only deletes managed volumes
whose policy is `with_instance`. Existing/external volumes are never formatted
or deleted implicitly.

For Scaleway, `storage_class=local` maps to `l_ssd` and is offered only on
server types with non-zero local-storage capacity, such as DEV1-L. Block-only
types such as POP2 accept `storage_class=block`, which maps to `sbs_volume`.
The chosen image must use a compatible local or SBS root snapshot. Readiness
persists the provider-reported boot volume and verifies both its native type and
size, then checks that the guest root filesystem expanded to use the requested
space. Image-derived root-volume requests never send empty-volume fields. A
full-capacity local request, such as DEV1-L with 80 GB, omits the volume map so
Scaleway creates the marketplace image's maximum local root disk. Smaller local
and explicit block roots send only `size` and `volume_type`.

Scaleway server deletion snapshots the attached root-volume identity first,
deletes the server, waits for the root volume to detach, and then deletes an
app-managed boot volume whose policy is `with_instance`. Local `l_ssd` roots use
the Instance API while SBS roots use the Block API. A retained boot volume is
detached from the instance inventory instead of being silently discarded.

Guest activation is provider-neutral. `instance_volume_prepare` discovers the
attached device through stable `/dev/disk/by-id` identifiers and a strict size
fallback. It refuses ambiguous devices, partitions, unsupported filesystems,
and unknown signatures. With `format_if_blank=true`, a genuinely blank device
can be formatted as ext4 or XFS, mounted at a dedicated path, recorded in
`/etc/fstab` by filesystem UUID, assigned an owner/mode, and verified. The same
`prepare` object can be passed to `instance_volume_create` or
`instance_volume_attach`; create defaults `format_if_blank` to true because the
volume was just created, while attach defaults it to false for retained data.

For example, a media host can create usable storage in one call:

```json
{
  "instance_id": 42,
  "name": "media-data",
  "size_gb": 80,
  "delete_policy": "retain",
  "prepare": {
    "filesystem": "ext4",
    "mount_path": "/srv/media",
    "owner": "1000:1000"
  }
}
```

The returned volume reports `guest_ready=true` only after the mount is
verified. Higher-level apps can use the persisted `mount_path` as their data
directory or container bind-mount source.

A normal VPS provision:

1. Generates a per-instance Ed25519 SSH keypair.
2. Persists the row at `status='provisioning'`.
3. Calls the bound provider's create tool and installs the public key through
   cloud-init, user data, or the provider's native SSH-key mechanism.
4. Records `provider_id` + public IPv4 from the response.
5. Background goroutine probes SSH readiness; flips to `status='ready'`
   when the box accepts the key (typically 30-60s).

`instance_destroy` calls the matching provider delete tool and removes the
row. A 404/410 from upstream is treated as success (already gone). Contabo
does not expose immediate deletion, so Destroy is not advertised there.

Destroy is strictly ID-bound: the app only calls `server_delete` with
the `provider_id` captured from the original `server_create` response.
If a sidecar restart interrupts provisioning before that ID is
persisted, the row is marked error and the operator must inspect
the provider manually; Instances will not infer or recover a server by name.

### Scaleway Apple silicon

Scaleway Mac minis are normalized as `bare_metal` instances with
`platform=macos` (or Linux for Asahi types). Catalog rows use namespaced type
and image IDs so they cannot be sent accidentally to Scaleway's virtual
Instance API.

For each Mac, Instances creates one project-scoped IAM SSH key, records only
the returned key ID privately, and deletes exactly that key after the matching
Mac is deleted. Provisioning uses a non-renewing 24-hour commitment. The
mandatory minimum allocation is exposed as `deletable_at`; Destroy remains
disabled until that timestamp. No account password is stored.

### Scaleway Dedibox

Dedibox offers are exposed as `dedibox/<offer-id>` server types and normalized
as `bare_metal` Linux hosts. They reuse the bound Scaleway connection and its
default project. Provisioning creates one project-scoped IAM SSH key, orders the
physical server, follows the returned service until hardware delivery, selects
the requested Linux release from the server-compatible OS catalog, installs it,
and waits for SSH. The service and SSH-key IDs are retained privately so a
restart can resume provisioning and Destroy terminates only the matching
subscription and owned key.

### Scaleway Elastic Metal

Elastic Metal offers are exposed as `elastic-metal/<offer-id>` server types,
separately from virtual Instances, Dedibox, and Apple silicon. Catalog discovery
includes live stock, dedicated CPU/RAM, included local disks, hourly pricing,
compatible cloud-init operating systems, and supported zones. Provisioning uses
the hourly offer, validates Scaleway's default partitioning schema, optionally
applies RAID, installs the selected OS, and waits for both SSH and cloud-init.

Destroy uses provider APIs even when the guest is unreachable. Managed Flexible
IPs are deleted by default and can be explicitly retained. Scaleway continues
billing a powered-off Elastic Metal server until it is fully deleted.

## Existing servers and automatic setup

Use **Add your server** in the Instances panel or the existing MCP tool:

```json
{
  "name": "Home server",
  "ssh_host": "192.168.1.20",
  "ssh_user": "apteva",
  "setup": { "baseline": true, "docker": true, "runtimes": true }
}
```

Pass this to `instance_register`. The response contains the instance and an
`authorization.command` to run locally on the server. On Ubuntu/Debian this
command installs/enables SSH, creates the account if missing, and authorizes
its dedicated SSH key. When software setup is selected, the command grants
that account passwordless sudo; Docker access also gives control of the host.
Existing SSH accounts can instead authorize `authorization.public_key` manually.
Use `instance_register({"id": 123})` to recover the same command and identity.
Do not repeat a new registration when the ID already exists.

`instance_wait_ready({"id": 123})` starts/verifies connectivity and waits for
setup to finish. The sidecar also resumes pending external registrations on
startup and every 30 seconds. `instance_get` and `instance_list` expose
`setup.requested`, `setup.status`, `setup.stage`, `setup.completed`, detected OS
and architecture, verified capabilities, and the last setup error. No new MCP
tools are required.

The same optional `setup` object is accepted by `instance_create`. Cloud hosts
complete their provider-specific readiness checks before the shared setup runs.
Omitting setup on cloud creation preserves existing behavior. Omitting setup on
external registration performs discovery and SSH/file/metrics verification
without installing packages. Discovery supports Linux and macOS. The options below describe Ubuntu/Debian.
See [macOS setup](docs/macos-and-reverse-tunnels.md) for Mac prerequisites.

- `apps` enables managed app hosting on Linux or Apple silicon with passwordless sudo for the management account.

- `baseline`: install missing common utilities and prepare an Apteva data directory.
- `docker`: Instances installs Docker if missing, enables its service, authorizes
  the SSH user, and verifies daemon access and a disposable container over a fresh
  SSH session. The Containers app is not called or modified.
- `runtimes`: Instances installs distribution-provided Node.js, npm, and Go if
  missing, verifies their commands, and records versions. Existing installations
  are reused. This prepares language tools; it does not install an Apteva tenant,
  promise app-specific runtime versions, or call Fleet.

All software setup runs directly through Instances' existing SSH implementation.
Neither Containers nor Fleet bindings or updates are required. The optional VPN
connection flow below uses the VPN app's existing tools without changing that app.

Setup does not advertise Docker/language-tool readiness until all selected steps pass.
`instance_wait_ready({"id":123,"retry":true,"async":true})` retries a failed
setup or rechecks an already-ready host. Supply `setup` to change desired
capabilities. Setup is additive: unchecking an option does not uninstall software.
Scripts reuse existing installations, can run again after interruption, and
never format a disk. Progress is durable; an interrupted step reruns rather than
trusting stale success. Retry does not reprovision a cloud resource. Provider
creation failures must be resolved separately.

### Home servers behind a router

Bind the existing **VPN** app to Instances and install a reachable WireGuard
server using `vpn_install`. Instances must have network access to that VPN
subnet (run it on the VPN server host or configure routing to the subnet).
Then call `instance_register` with `vpn:true` instead of `ssh_host`.

Instances reuses `vpn_status`, `vpn_peer_list`, `vpn_peer_add`, and
`vpn_peer_config`. The returned local enrollment command installs the generated
WireGuard client configuration, enables it on boot, and configures SSH. It
contains a VPN credential: keep it private. Instances stores only the peer
reference and SSH address; VPN retains ownership of its keys. Resume reuses the
same peer. Enrollment leaves the home machine's default internet route and DNS
unchanged, and refuses configurations with executable WireGuard hooks.

The VPN endpoint must be reachable from home. There is no NAT relay or automatic
route installation on the Instances host. A firewall blocking SSH on the VPN
interface must be adjusted by the host administrator. SSH readiness remains
pending until the path works; it never falsely reports a disconnected host ready.

HTTP routes mirror the MCP operations: `POST /api/instances-register`,
`POST /api/instances` with setup, and `POST /api/instances/<id>/wait-ready` with
`retry`, `setup`, or `async`. The UI uses these same handlers.

External hosts support commands, file transfer, SSH tunnels, and metrics after
platform discovery. `instance_destroy` forgets their row without deleting or
shutting down the machine. If enrollment created a VPN peer it revokes that peer
first. Software, the SSH account, and its authorized key remain on the server;
remove them locally when decommissioning access. Instances never uninstalls an
existing workload as a side effect of forgetting a host.

## Object storage

Instances provisions storage through its existing bound cloud-provider connection,
then configures the bucket directly using signed S3 HTTPS requests. It creates no
S3 integration or platform connection and saves no secret credentials. The shared
bucket setup pipeline works with both supported provisioning providers, Scaleway
and Vultr.

```json
{
  "request_key": "media-production-storage",
  "name": "Media",
  "provider": "vultr",
  "region": "2",
  "bucket": "my-private-media-bucket",
  "setup": {
    "private": true,
    "cors_origins": ["https://app.example.com"]
  }
}
```

Pass this to `object_storage_create`. Use region/cluster and plan values from
`object_storage_list_plans`. The response includes the resource, setup status,
endpoint, signing region, bucket, access key, and secret key. Save the credentials:
get/list never returns the secret again. Credentials are also returned when bucket
setup fails, so the same credentials can be used to retry.

Setup creates the bucket, verifies an owner-only ACL and absence of a public
bucket policy, applies CORS and reads it back, then tests upload/download/delete.
Only verified setup reaches `ready`. Origins must be exact HTTP(S) origins;
empty origins disable CORS. Allowed methods are GET, HEAD, PUT, POST, DELETE;
headers are unrestricted and ETag is exposed. CORS does not grant unauthenticated
access. Public buckets are unsupported. Unsupported provider operations remain
visible as setup failures.

Every Vultr resume first refreshes the existing subscription, normalizes its
HTTPS endpoint, and keeps the provisioning cluster separate from S3 signing
region `us-east-1`. Provisioning delays remain pending. When Vultr returns its
current credentials, Instances can resume by id alone without rotating keys.
Caller-supplied credentials take precedence and are checked against S3.

Resume with `{"id":123,"credentials":{"access_key_id":"...",
"secret_access_key":"..."}}`. The original endpoint is taken from the tracked
resource. To configure an older subscription, also pass `setup:{}` and optionally
`bucket`. Existing buckets are reused only when Instances has recorded ownership.
Reusing a `request_key` resumes the same resource instead of buying another one.
If credentials were lost, explicitly pass `rotate_credentials:true` to replace
provider keys; this invalidates previous keys. Retrying never rotates implicitly.
The UI offers these same choices. To change CORS, include `setup.cors_origins` on
the resume request. Setup progress and verification-object identity are durable;
credentials stay in request memory only.

`provision_only:true` skips bucket configuration and returns provider credentials.
`object_storage_rotate_credentials` returns replacement credentials once. Destroy
uses the provider API; Scaleway buckets must be empty (retry an interrupted setup
to remove its verification object first). Scaleway keys are project-wide, so use
a dedicated provider project for isolation. Vultr keys belong to its subscription.

Version 0.5.1 removes the S3 catalog and managed-connection dependency introduced
in 0.5.0. No integration catalog refresh or new credential-management permission
is needed for bucket setup.

## Diagnostics and reconciliation

Provisioning records explicit ProviderCreate, Boot, Network, SSH, CloudInit,
Storage, Rollback, and Delete stages while preserving the primary failure and
any later cleanup failure separately. Failed resources are retained for
diagnosis by default.

`instance_compare_provider` compares a tracked server with its live provider
state. `instance_provider_inventory` lists Scaleway virtual Instances, Elastic
Metal servers, volumes, Flexible IPs, and Object Storage buckets and reports
untracked server, volume, and bucket IDs. `instance_storage_benchmark` performs
a bounded 256 MiB write benchmark, removes its temporary file, and saves the
result.

## Continuous monitoring (v0.6.0)

v0.7.6 runs routine database retention once per minute across all hosts, with
bounded indexed deletion batches. Covering incident indexes keep cleanup and
detail-budget checks away from recording payload pages. Incident count/detail
limits still apply when incidents are imported, and SQLite enforces the same
hard storage cap between maintenance passes. Sampling, peak aggregation and
collector 0.6.5 are unchanged. Existing databases gain the indexes automatically.


v0.6.5 adds plot-wide hover tooltips to the CPU/memory and I/O wait charts,
including detailed spike recordings. Tooltips show the bucket timestamp,
observed averages, and recorded peaks with their original timestamps. Arrow
keys navigate samples, Home/End jump to the edges, Escape closes the tooltip,
and touch users can tap a bucket. Missing observations remain gaps. This adds
no monitoring samples and keeps the same storage limits.

v0.6.4 fixes the native panel failing to load with a missing `jsxDEV` export.
The panel build explicitly uses production JSX and validates the shipped bundle
against the dashboard's shared React runtime contract. I/O wait charts and all
existing monitoring data remain available with the same sampling and limits.

v0.6.3 adds a separate **I/O wait history** chart below the CPU/memory chart,
using the selected history range. It shows observed-time weighted averages,
recorded peaks with their original timestamps, and a labeled percentage scale
that adjusts to make small spikes visible. Detailed spike recordings also show
I/O wait at the original 250ms sampling interval. Missing observations stay gaps.
This uses existing stored measurements without adding samples or changing retention.

v0.6.2 reduces checkpoint CPU and allocation cost by caching compressed completed
seconds and closed incident records. The cache is capped at 8 MiB and expires with
its source data. Checkpoints keep the same JSON/gzip format, including compatibility
with older collectors, the 32 MiB spool cap, and the ten-second save interval.
Per-record gzip members trade a larger (still bounded) spool for less recurring CPU
work. CPU sampling remains 250 ms with the same history and incident retention.

Performance can be checked against a retained spool:

```sh
GOWORK=off INSTANCES_MONITOR_BENCH_SPOOL=/path/spool.json.gz go test ./internal/monitor -run '^$' -bench BenchmarkSpoolSave -benchmem
```

v0.6.1 fixes idle CPU samples being rejected on long-running hosts due to
floating-point cancellation in cumulative CPU counters. Collector upgrades preserve
existing recordings; genuine sampling gaps remain visible in retained history.

Monitoring is enabled by default for every instance. On app mount, and every
five seconds afterward, Instances reconciles the inventory. Ready Linux/macOS
AMD64/ARM64 SSH hosts receive the version-pinned Go collector automatically;
new and temporarily unreachable hosts are retried without recreating them.
Collectors are downloaded by the app from the `instances/v0.6.5` GitHub release,
verified against the SHA-256 values embedded in this source, and uploaded over
SSH. No compiler, public listening port, or platform credential is installed
on the host. Linux requires systemd; macOS uses a launch daemon. Service
installation requires root or passwordless sudo on the configured SSH account.
The service runs as that account. Errors are visible through the UI/API/MCP;
monitoring failure does not change the instance's lifecycle state.

The local host is sampled inside the Instances sidecar. Remote services keep
running through sidecar restarts and host reboots. Host files live in
`$HOME/.local/share/apteva-instances-monitor/` with owner-only permissions;
exports use a private Unix socket over the existing SSH transport. CPU reads
are independent of slower filesystem/process observations. Resources are
sampled every second and disk capacity every 30 seconds. Remote collectors
sample CPU every 250ms and are imported every two seconds while the host is
viewed (a live, history or incident read in the last minute) and every ten
seconds otherwise; a catch-up backlog is drained at once. The in-process local
sampler reads CPU every second, and every 250ms while viewed or while an
incident is open.

CPU counter deltas cover consecutive approximately 250ms intervals. The
collector records total CPU, busiest-core usage, user/system CPU, I/O wait and
VM steal separately, without double-counting Linux guest CPU. It records memory,
swap, interface throughput, load, uptime, process count, disk capacity and disk
I/O. A system-wide disk I/O history value is the maximum device rate, rather
than a sum that double-counts partitions and their parent disks. Resource
observations have their own timestamp/error. Delayed CPU samples over 500ms
are excluded from fine history rather than represented as precise 250ms peaks.
Sampling cannot reconstruct the instantaneous amplitude of shorter bursts.

The separate `<DataDir>/monitoring.db` stores one packed record per host and
bucket. Imports are merged in memory and committed per host every ten seconds;
live status and latest reads include pending data, and history and incident
reads commit it first. Every tier is updated transactionally from original
one-second summaries; replay is idempotent. Open incidents are re-exported with
their recordings on every import; their summary follows each commit while the
recording blob is rewritten at most once a minute and when the incident closes. Each metric retains its observed-duration
weighted sum, minimum, maximum and original peak timestamp. CPU also retains
observed time above 80%/95%. Missing observations remain gaps, never zeros.

| Resolution | Normal retention | Approximate records per host |
|---|---|---:|
| 1 second, preserving 250ms peaks | 1 hour | 3,600 |
| 1 minute | 48 hours | 2,880 |
| 5 minutes | 14 days | 4,032 |
| 1 hour | 90 days | 2,160 |
| 1 day | 1 year | 365 |

Normal steady-state storage is approximately 13,000 records per host. The
512MiB global budget can shorten that retention; the API/UI reports budget
evictions and available history. The database runs in WAL mode with
`synchronous=NORMAL`, reserves space for its bounded WAL, uses a page allocation
ceiling and reclaims expired pages.
Under allocation pressure it evicts oldest incident detail first, then oldest
fine history and finally older summaries. Every range query defaults to at
most 600 buckets; `max_points` is capped at 3,600. Automatic resolution selects
a retained tier that fits the range and response limit. Explicit over-large
requests fail instead of silently truncating the end of the chart.

CPU >=90% in a measurement window, any core >=95% for one second, or sustained
low available memory/high I/O wait opens an incident. A ring preserves two
minutes before the trigger, then five minutes after recovery. Hysteresis merges
fluctuating overload; sustained incidents are capped rather than recorded
forever. A one-second process-counter observation after the trigger captures
up to five processes (names/PIDs only, no command lines or environment).
Attribution is best effort: a short-lived process may exit before observation.

Remote spools retain up to one hour of second-level readings and 50 incidents,
with a 32MiB compressed ceiling. They are saved atomically every ten seconds;
a crash may lose the most recent unsaved tail. Imports catch up in bounded
batches after reconnect. Longer outages appear as gaps. Incident detail has a
30-day age limit, a 16MiB per-host limit and a shared global limit. Central
incident metadata is capped at 200 records per host. Expired detail is marked
explicitly; retained rollup peaks remain available within their own retention.

`instance_metrics` and `GET /api/instances/<id>/metrics` share the same stored
live snapshot and `monitoring` status. No sample yet produces `metrics: null`.
Old snapshots retain their original timestamp; health becomes stale after 15s.
The UI refreshes live values every 2s while visible and history every 10s when
expanded. History charts show averages, CPU/core peaks, memory, actual timestamps
and gaps. Incident detail and monitoring controls are available in the UI.

Additional REST endpoints:

- `GET /api/instances/<id>/metrics/history?from=<RFC3339>&to=<RFC3339>&resolution=auto&max_points=600`
- `GET /api/instances/<id>/metrics/incidents?limit=50`
- `GET /api/instances/<id>/metrics/incidents?incident_id=<id>`
- `GET /api/instances/<id>/monitoring`
- `POST /api/instances/<id>/monitoring` with `{"enabled":false}` or `true`

Disabling monitoring persists the setting and asynchronously stops the host
service. Failed stop attempts are reported and retried. Re-enabling starts the
collector again. Forgetting an external host stops app-side imports; its
already-installed collector service may remain on that host and can be removed
with systemctl/launchctl using the service names above.

Build collector release assets with
`bun run collector/build.ts /absolute/output-directory`; it emits four binaries,
`SHA256SUMS`, and updates `collector/checksums.json`. Rebuild app binaries after
that step so they embed the correct checksums. Attach all five files to the
GitHub release matching the app/source/collector version.

## Home widgets (0.22.0)

Three widgets for the dashboard Home, on a project's Home and on All projects.
Machines are global, so every Home sees the same list.

| Widget | Shows | Settings |
|---|---|---|
| Machines | Every machine with a health dot, CPU, memory and disk bars and uptime; at full size also load and network. Problems first. | `problems_only`, `max_machines` (half size, default 6) |
| Machine incidents | Machines that are offline, in error or not reporting, then CPU spikes from every machine with peak, duration and top process. | `hours` (default 24), `max_incidents` (half size, default 6) |
| Machine trend | CPU (average, peak, busiest core) and memory for one machine over 1 h, 24 h or 7 d, with averages and time over 80% CPU. | `instance_id` (default this server), `range` |

How health is decided (`GET /api/instances-summary`):

- **error**: the instance is in error. **offline**: a remote machine whose
  presence check fails. **pending**: not ready yet.
- **critical** at 95% and **warning** at 80% CPU, memory or disk; **warning**
  for an ongoing whole-machine CPU spike or a failing or stale collector.
  Single-core spikes do not mark a machine.
- Thresholds are checked only against a sample under 2 minutes old; an older
  sample shows as "Last metrics … ago".
- Disk is the fullest real data volume. Device, kernel, snap, boot and macOS
  system or simulator mounts are skipped; on macOS `/System/Volumes/Data` is
  used instead of the sealed `/`.
- Machines being removed are counted, not listed.

The widgets read stored samples only: no SSH, and they never put a machine on
fast sampling (the trend chart reads history with `passive=1`). A row or
incident opens the Instances page with `instance_id`, which expands that
machine.

Endpoints:

- `GET /api/instances-summary`: machines with `health`, `reasons`, `metrics`
  and `counts` (`total`, `online`, `offline`, `problems`, `removing`).
- `GET /api/instances-incidents?hours=24&limit=50`: incidents across machines,
  newest first, without recordings, with `total` for the whole window.
- `GET /api/instances/{id}/metrics/history?passive=1`: history without
  marking the machine as watched.

## Naming

"Instance" here = compute machine (AWS/Vultr/EC2-style). Apteva-core
has its own internal "instance" concept (a thinking-loop running per
project) — same word, different scope, no code overlap. A future
apteva-server release renames core's concept to "agent" and removes
the linguistic collision.

## Current limitations

- Multiple different providers and multiple accounts of the same provider can
  be selected by connection ID for provisioning requests.
- In-place resizing is currently available only for Hetzner.
- Reboot-persistent remote monitoring requires systemd/launchd and root or passwordless sudo; unsupported hosts expose a monitoring error.

## Tests

```bash
go test ./...
```

Real provider provisioning is opt-in and requires separately scoped test
credentials; unit tests never create billable resources.

## Native deployment backend

Instances can implement Server-managed native Linux app deployments through
`apteva.runtime-backend/v1`. See [the native backend contract and trial guide](runtime/README.md)
for artifact staging, placement, ownership, private connectivity and supported scope.

### Automatic managed package deployment (0.7.1)

The native backend advertises the generic files-v1 package delivery extension
and artifact-independent target inspection. Server selects the target platform
and supplies its configured reachable gateway automatically. `inspect-target`
checks host identity, architecture, ABI, libraries and gateway reachability
without creating a deployment or requiring a package. Package references are
verified against sealed metadata and executable hashes. Dynamic requirements
are verified from the sealed descriptor against the actual host before prepare
and again before a new start. Existing manually staged artifacts remain supported.
No cloud host, firewall, DNS or public media configuration is changed by these
operations. Stop/delete still preserve installation data and unrelated services.


## Native backend target discovery and stopped state transfer (0.8.0)

The native backend exposes protected, paginated target discovery and read-only
preflight without execution IDs. Linux/macOS controllers also support bounded,
verified tar.gz snapshots/restores of stopped persistent data, including SQLite
WAL state, durable restore receipts and interrupted-swap recovery. Server retains
migration and routing decisions. Monitoring and collector 0.6.5 are unchanged.
See [the protocol and limits](runtime/README.md#stopped-state-transfer-080).


## Efficient native inspection (0.8.1)

Routine native deployment inspections use one isolated, reusable SSH session per
host, combine remote process/restore checks, and query related systemd properties
once. Verified restore completion is persisted; each controller revalidates it on
first use and after identity changes or inconsistent observations. Partial restore
retries and crash recovery remain supported. An explicit Ubuntu setup option,
`suppress_dynamic_motd`, adds PAM's `noupdate` option without disabling authentication.
It defaults to false and affects SSH login-message generation across that host.
See [staging measurements and limits](runtime/inspection-performance.md).

## Full Vultr compute catalog (0.9.0)

Vultr discovery now includes all virtual/GPU plan families and the separate
bare-metal catalog, with shared metadata for hardware, stock, regional pricing
and boot requirements. Bare metal uses the appropriate lifecycle API. Diskless
VX1 boot blocks are explicitly sized, verified, inventoried and cleaned up or
retained according to policy. Unavailable and preemptible-only plans remain
visible with a reason. The UI uses the generic catalog fields for physical
labels, accelerators, availability and required boot choices.

Existing servers must refresh their Vultr integration catalog before upgrading;
no Server binary rebuild is required. See [setup, scope and validation](runtime/vultr-catalog.md).
Monitoring and the collector remain unchanged. No production update is performed
by publishing this release.


## Clouding.io and UpCloud (0.11.0)

Bind the new `clouding` or `upcloud` integration to the `provider` role. Server must refresh its integration catalog after updating; the definitions live in `apteva/integrations`. Existing instances and monitoring are unchanged.

Both adapters provide Linux host catalogs, provisioning, generated SSH access, readiness/restart recovery, optional setup, monitoring, file transfer, commands, tunnels and destruction through the existing API/MCP/UI. The native deployment backend can use these hosts once SSH/systemd readiness is verified. Windows and UpCloud GPU/diskless plans are excluded. Account/provider quotas still apply.

Clouding is physically in Barcelona (`barcelona`). It uses live CPU/RAM flavors, including fractional vCPU allocations, a separately selected boot disk from its volume-size catalog, and Linux images supporting public-key authentication without uploading private keys. Configure an existing `firewall_id` on the provider connection, or let Instances select an existing firewall allowing public SSH. Instances never modifies shared firewall rules. Its generated public key is tracked and removed only after server deletion and key-ownership verification. Separate data volumes are not supported by this adapter.

UpCloud discovers public zones (including Madrid when returned by the account), MaxIOPS-backed non-GPU plans and eligible Linux templates. It supports configurable boot disks and managed data-volume creation/attach/detach/growth/deletion. Guest formatting is deliberately unavailable because the guest serial does not contain the complete storage UUID. Destroy confirms shutdown, retains unrelated attached disks, and removes only the boot disk identified by a durable unique ownership marker and recorded UUID. It never uses blanket attached-storage deletion. Interrupted delete responses can be retried; unknown create outcomes retain inventory for operator reconciliation rather than creating duplicates.

Complete provider quotes are unavailable in this increment: catalog `price_known` is false and costs are not fabricated from CPU-only prices. Clouding compute/disk pricing is separate and UpCloud pricing is zone-specific. Raw provider cost APIs are available in their integration catalogs.

### Managed provider firewalls (0.13.0)

Firewall management is opt-in and provider-neutral. Clouding (IPv4), Hetzner
Cloud, DigitalOcean, Vultr (VMs and bare metal), and Linode legacy-config hosts
are implemented. Query `instance_firewall_capabilities` for the actual target;
other providers/products, including Linode interface-based firewalls, return an
explicit unsupported error. Provider API availability does not imply that every
product has an Instances adapter.

Policies are inbound allow lists with default-deny inbound and unrestricted
outbound traffic. Rules specify `protocol` (`tcp`, `udp`, `icmp`), inclusive
`port_start`/`port_end` for TCP/UDP, and explicit `source_cidrs`. IPv6 is checked
against target capabilities. The effective rule count, including SSH and every
workload owner, must fit the provider limit. Each host retains at most 64 owners
and one managed firewall; policies are replaced in place rather than appended
on every call.

For example, callers can supply this optional field to `instance_create`:

```json
{
  "firewall": {
    "management_cidrs": ["203.0.113.10/32"],
    "rules": [
      {"protocol":"tcp", "port_start":8080, "source_cidrs":["0.0.0.0/0"]},
      {"protocol":"udp", "port_start":10000, "port_end":10031, "source_cidrs":["0.0.0.0/0"]}
    ]
  }
}
```

Use a reachable controller/admin CIDR, replacing the documentation address.
Omitting `management_cidrs` preserves public SSH with key authentication
(`0.0.0.0/0`, plus `::/0` where supported). The instance's actual SSH port is
always retained. Management CIDRs are fixed at first adoption; changing them is
an explicit host-administration task. ICMP can be allowed explicitly where
required for network diagnostics or MTU discovery.

- `instance_firewall_apply {id, owner, firewall}` sets that owner's desired rules.
- `instance_firewall_release {id, owner}` removes only that owner's requirements.
- `instance_firewall_get {id, refresh?}` reads intent; `refresh:true` also checks
  provider rules and attachment without modifying anything.
- HTTP equivalents: `GET/PUT/DELETE /api/instances/<id>/firewall` (`owner` query
  parameter for DELETE), and `GET /api/instances-firewall-capabilities`.

The instance-creation owner (`instance`) and backend-owned `native:<deployment>`
owners are reserved. Overlapping requirements are deduplicated and retained
until the final owner releases them. Releasing the last workload leaves the SSH
baseline firewall attached. Destroying the host also cleans up its owned
firewall. Existing shared profiles are never edited or deleted. Adopting an
existing host with attached firewalls requires `replace_existing:true`; only
that host's recorded attachments are replaced. Newly appearing attachments
require a new explicit takeover request.

The native backend advertises `firewall_policies:true` and accepts
`options.firewall` using the same schema. `expose_declared_ports:true` explicitly
allows manifest listeners publicly; extra `rules` can describe UDP/TCP ranges.
The controller must supply this opt-in option—existing Server deployments do
not silently gain public ports. Start applies and verifies the effective policy
before starting the service; confirmed stop/delete releases that deployment's
rules. The private control port is protected from every owner's policy. Target
inspection and prepare do not alter provider firewall state.

A desired policy and creation identity are journaled before provider mutations.
Lost creation responses are recovered by the unique ownership name without
replaying an uncertain create. Pending operations recover once after controller
restart and through explicit retries. Rules are verified before replacing prior
attachments, shared attachments prevent owned-group mutation, and pending
provider rollout is not reported as confirmed. Applied policies are not polled
by normal metrics or execution-health inspection.

The Linux guest firewall remains externally managed: Instances does not flush
iptables/nftables/UFW or claim that provider verification proves end-to-end
reachability. Existing host rules must permit the requested traffic, and live
connectivity still needs to be tested when a server is provisioned.

Refresh the provider integration catalog before using these tools. Release
0.13.0 requires the new `firewall_*` operations in the Clouding, Hetzner,
DigitalOcean, Vultr and Linode definitions. Missing operations fail preflight
before compute is ordered. No firewall is created for requests that omit the
optional policy.

## Ingress provider 0.15.0

Public deployment ingress is coordinated by Server through one independent
provider contract. Instances supplies the Caddy host adapter; its native compute
backend no longer provisions or publishes public routes. Fresh preparation and
explicit existing-proxy adoption feed the same publication operation. Use the
matching Server controller changes before upgrading public deployments; app
updates do not rewrite existing proxies. See the [contract, migration, safety and
validation guide](runtime/ingress-provider.md).

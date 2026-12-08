# Backup

Backup captures restorable Apteva database snapshots and stores them on local
disk, AWS S3, or Cloudflare R2. It also supports per-tenant snapshots when a
Fleet app is bound.

## Coverage

On current servers, the platform scope contains the server database, managed
app data (including stopped apps), agent data, and managed custom MCP sources.
Legacy format-v1 snapshots contain the platform database and running app
sidecar databases only. External storage, unmanaged repositories, and host
configuration remain outside this archive.

Local destinations carry a `.apteva-backup-destination` marker. Servers with snapshot-exclusion support
exclude those directories from platform snapshots; older servers still require
cloud storage or a destination outside the server configuration directory to
avoid recursively including previous archives.

A Fleet tenant scope contains the selected local tenant's managed config
directory. Hosted Fleet tenants are reported as unsupported until remote
snapshot transport is implemented.

## Features

- Immediate and cron-scheduled backups through the Jobs app
- Full gzip/tar validation before an object is accepted as restorable
- Policy- and scope-isolated object keys and retention
- Prefix-scoped local, AWS S3, and Cloudflare R2 retention scans
- Optional age encryption using an install-configured passphrase
- SHA-256 verification before every restore
- Per-tenant Fleet backup and restore for local tenants
- Soft-deleted destinations, preserving historical restore metadata
- Durable run progress with interrupted-run recovery and bounded failed history
- Destination health checks and partial-restore reporting
- App-authorized streaming with separate snapshot and restore permissions

## Performance and resource limits

The HTTP Run now action commits a durable queued run and returns HTTP 202;
progress and failures appear in run history. Repeated clicks reuse an existing
queued/running backup for the same destination and scope. Scheduled jobs use the
same queue.
Only one operation executes per Backup process. Since 0.3.8 a backup or
restore fails when it makes no progress for 30 minutes, not after a fixed
time, so large archives on slow links can finish. Server-side preparation
before the first response byte keeps its own two-hour limit, and a 48-hour cap
bounds any single operation. Temporary archives live in a per-install folder
under the system temp directory that is emptied when Backup starts, so files
left by a crash or OOM kill do not fill the disk; stale `.tmp` uploads in local
destinations are removed on the next write.

Archive data streams through bounded buffers. Backup keeps one compressed
archive on disk to validate gzip/tar before upload. The separate server streaming improvements stage one SQLite database at a time
and compute hashes while streaming, but those changes are not shipped in
Backup v0.3.8. Until that server update is released and deployed, platform
snapshots still use the installed server's existing copy/VACUUM implementation.
There is no stop-the-platform phase; independent databases and changing files
are not captured as one cross-database transaction.

Temporary and local-destination writes preserve a 512 MiB free-space reserve,
checked before and during writes. A local destination additionally needs room
for the new object while the validated temporary archive still exists. Keep
sufficient headroom for the largest SQLite copy, compressed archive, retained
objects, and live WAL growth; unrelated disk writers are outside this budget.

Platform creation and restore share ceilings: 64 GiB compressed, 256 GiB
expanded, 128 GiB per file, 10,000 tar entries including the manifest, and a
4 MiB manifest. Oversized or incomplete archives fail before upload/success.
Fleet has its own extraction limits. Cloud multipart sizes account for S3's
10,000-part limit, including encrypted streams; upload concurrency and buffers
are bounded and checked against available Linux/container memory.

Passphrase encryption retains age's default scrypt strength and its fixed
256 MiB derivation allocation. Linux memory preflight accounts for host and
cgroup limits, ancestor groups, reclaimable inactive file cache, upload buffers,
and headroom; a small container receives a clear failure before allocation.
Encryption does not allocate memory proportional to archive size. Old Backup
archives remain readable; imported age files with work factors above Backup's
standard factor 18 are rejected to prevent multi-gigabyte derivation allocations.

Fleet v0.10.13 backups prepare a signed download immediately and snapshot local
tenant databases online during download. They do not stop or restart the tenant.
Regular files must remain stable while read; cancellation or a capture failure
leaves an invalid stream rather than a misleading successful partial archive.

## Scheduling

Backup requires the Jobs app. Each policy creates a Jobs `app_tool` target that
calls `backup.backup_now` with the policy ID. Policy creation is atomic from the
operator's perspective: if Jobs registration fails, the incomplete policy is
removed. Scheduled calls commit a durable queued run before acknowledging Jobs. A
single dispatcher processes queued policies when the backup/restore lock is
available; pending requests survive restarts. Repeated ticks for an already
queued policy share that pending run.

Backup and restore operations are serialized within each Backup process. The
separate server update adds exclusion across callers; this app release alone
does not change the server's concurrency behavior.
Scheduled backups wait
in the durable queue; conflicting interactive operations are rejected so platform snapshots cannot overlap a destructive
restore or run several full-database VACUUM operations at once.

Retention applies independently to each policy and scope. New policies use
random storage identities so deleting and recreating a policy cannot reuse an
old archive namespace. The replacement backup is committed before pruning;
failed result writes preserve both the uploaded object and its predecessors. A value of `0` keeps
all backups. Ad-hoc runs are stored under their own namespace and are not pruned
by scheduled policies.

Failed and interrupted run rows are retained for 90 days by default. Set
`failed_history_retention_days` to `0` to retain them indefinitely. Successful
history remains tied to the stored object and scheduled retention policy.

## App data (0.3.8; provider tools 0.3.9; tool tags 0.3.10)

Some apps keep live data outside SQLite (the Database app's AptevaDB and
Pebble stores, for example). A platform snapshot copies those files raw while
they change, so the copy may not be usable. The `app_data` scope asks the app
itself for a consistent archive instead.

Backup reuses the provider's own backup tools. A provider is listed in
Backup's `app_data_provider` role (`compatible_app_names`; `database` today)
and the operator binds it to Backup. The provider says which of its tools to
use by tagging them in its own `apteva.yaml`:

```yaml
provides:
  mcp_tools:
    - name: db_backup
      meta: {io.apteva/backup: start, io.apteva/backupArgs: {install_wide: true}}
    - name: db_backups_list
      meta: {io.apteva/backup: status}
    - name: db_backup_restore
      meta: {io.apteva/backup: restore}
```

`io.apteva/backup` is `start`, `status` or `restore`, at most one tool each;
`io.apteva/backupArgs` is an object of fixed arguments Backup sends that tool.
Tagged tools must not be `app_only`, since those are left out of `tools/list`.
Backup reads the tags before each backup and restore by sending `tools/list`
to `/api/apps/callback/apps/<name>/proxy/mcp`. A provider installed in a
project is reached in that project; this needs an Apteva server with
apteva/server#145. A provider with no tags gets the default tools below.

Backup then runs the same flow for every provider:

1. **Start.** Call the provider's backup tool. A reply with `archive_url`
   (or `download_url`) is ready to download. A reply with
   `{id, state: "running"}` is followed with step 2.
2. **Wait.** Call the provider's status tool with `{id, download: true}`
   every few seconds. The reply is the backup itself or a list under
   `backups` that holds it, with `state` `running`, `done` or `failed`. A
   `done` backup carries `download_url` (or `downloadUrl`): a one-time link to
   the finished backup as a gzip tar with `manifest.json` at its root. If the
   reply reports `bytesDone`, it has to keep moving within Backup's 30-minute
   idle limit.
3. **Download** the link, verify the archive, encrypt and store it.
4. **Restore.** Call the provider's restore tool with `prepare_stream: true`;
   it returns `{upload_url}`. Backup POSTs the verified (and decrypted)
   archive there; the response body is the JSON restore report
   (`partial_failure` / `failures` are surfaced like other restores).

Links must be HTTPS, or HTTP on a loopback address. Without tags, or for a
tagged tool without `io.apteva/backupArgs`, Backup sends
`{scope_kind: "app_data", scope_id: <app>}` (plus `supports_streaming: true`
on start). An untagged provider must offer `app_backup_snapshot`, answering
with a link, and `app_backup_restore`. A provider that tags no restore tool
can be backed up but not restored through Backup.

Adding a provider is tags in its own yaml and its name in Backup's
`compatible_app_names`; no Backup code.

Backup checks the binding when a policy or run is created and again before
every snapshot and restore, so unbinding a provider stops both. App-data
backups use the same destinations, encryption, scheduling, retention and
verification as every other scope; objects live under `app_data/<app>/`.
Until a provider supports its part, its scope appears in the panel but runs
fail with the provider's error.

## Cloud Storage

Cloud destinations use the install's optional `cloud_storage` binding and read
credentials through the SDK's restricted credential API. Supported connection
types are:

- AWS S3
- Cloudflare R2

One cloud account can be bound to a Backup install. Multiple destinations can
use different buckets or key prefixes within that account. Credentials are not
stored in Backup's database.

Local destinations remain on the Apteva host and are not disaster recovery on
their own. Keep at least one off-host destination or a separate host snapshot.

## Encryption

Set `encryption_passphrase` in the app configuration to encrypt new objects
with age before upload. The stored object's SHA-256 digest is recorded and
verified before decryption and restore.

Encryption streams directly into the destination after the plaintext archive
has been validated, avoiding a second full encrypted temporary file.

For portable platform recovery, use a passphrase of at least 12 characters
without line breaks. Backup sends it through authenticated headers on the existing app callback
routes so format-v2 servers wrap the original server encryption key inside the
archive. The app pins SDK v0.107.0; a compatibility adapter also supports older streaming clients.
Backup rejects new encrypted platform snapshots if the server did not wrap the
key. This requires a server with format-v2 recovery support; no SDK release is needed. Unencrypted
snapshots still require the original server key on a fresh host. Older archives
are not retroactively updated: age encryption alone did not preserve that key.

Keep the passphrase outside the Apteva host. Losing it makes encrypted backups
unrecoverable; changing it does not re-encrypt old backups, so restores require
the passphrase used when each backup was created.

## Restore Semantics

Current format-v2 recovery stages all captured data and activates it on the
next `apteva-server` restart. Legacy format-v1 restores replace app databases
live and stage the platform database for restart.
Fleet restores validate the archive's provider, tenant ID, and tenant slug
before replacing the selected tenant directory.

Access to Backup REST, MCP, and inter-app routes is enforced by Apteva Server.
The separate Server changes restricting these routes to administrators and
administrator-owned Jobs calls are not included in Backup v0.3.5.

The global Backup installation uses its own install token through dedicated
platform callback routes. It never receives an administrator API key and it
cannot access the management snapshot routes. Snapshot and restore are separate
approved permissions, and every restore requires explicit operator confirmation.
Older servers without the app-authorized streaming capability are rejected with
a clear upgrade error; Backup does not fall back to an administrator credential.

The restore report is inspected entry by entry. If the platform applies some
databases but rejects others, Backup reports a partial restore and lists the
failed entries instead of presenting the operation as fully successful.

History uses indexed cursor pagination, with no 500-run navigation ceiling.
UTC timestamps include an explicit timezone; the panel also handles legacy
SQLite timestamps as UTC.

Deleting a destination hides it from new runs but preserves its configuration
for historical restores. A destination referenced by a policy cannot be
deleted until the policy is removed.

## Development

```bash
cd mcp/backup
go test ./...
go build .
```

The panel source is `ui/BackupPanel.tsx`; rebuild panel artifacts from the apps
repository root with:

```bash
bun run scripts/build-panels.ts
```


## Optional Instances source

Bind `instances_provider` to the Instances app. It is optional: Backup's
platform and Fleet flows work without it, and Instances has no dependency on
Backup. This is a global administrator workflow through the Server's protected
Backup surface. Booking-scoped customer access is not implemented here.

Select an instance, enter 1–32 non-overlapping absolute folder paths, and use
**Check host and folders**. Supported hosts are registered, ready remote SSH
instances with command, upload and tunnel capabilities, running macOS or Linux
on amd64 or arm64. No language runtime or compiler is required on the host. Provider names do not establish backup support. Source symlinks,
special files, root/virtual filesystems and changing files are rejected.

The method preserves regular-file contents, directories, ordinary POSIX modes
and modification times. It does not preserve ownership, ACLs, extended
attributes, resource forks, symlinks, or full-machine bootability. Use a quiet
source directory; this is not a filesystem snapshot or a database-consistency
mechanism. Restore ownership belongs to the SSH user.

Backup downloads the matching native Go worker from this version’s GitHub
release assets and checks its embedded SHA-256 checksum. It sends that executable
through `instance_upload_file`, verifies it again on the host, and starts it
through `instance_run_command`. The helper is built with `CGO_ENABLED=0`.
The worker binds only the remote loopback address; Backup transfers archive
bytes through `instance_open_tunnel`, using an operation-specific bearer token.
No archive bytes go through MCP command output or base64 file responses, and
Backup never obtains SSH keys. As with existing Fleet tunnel consumers, Backup
and Instances must share a network namespace where Instances' loopback tunnel
is reachable. Separate network namespaces are reported as unavailable.

The worker materializes a gzip archive in a private `/tmp/apteva-backup-<uid>`
operation directory. Backup streams it into its existing verification,
encryption and local/S3/R2 destination pipeline. Allow disk space for a source
archive on the host and a temporary archive on Backup's host. Temporary worker
files are removed on successful completion, or when the two-hour worker limit
expires. The host-side worker still applies that two-hour limit to a folder
backup in 0.3.8 (its binary is unchanged from 0.3.7). A powered-off host cannot run expiry cleanup until it starts again.

Both scheduled and immediate instance backups enter the durable SQL queue.
Restart reconciliation reuses the run and remote operation IDs; a completed
remote archive is reused after transfer interruption. **Retry same recovery
point** requeues a failed instance run without generating another recovery
point. If temporary remote data has expired, capture starts again under that
same pending run. Completed recovery points are never retried or overwritten
by this action. Jobs scheduling, destinations, install-configured encryption
and policy retention remain owned by Backup.

Object prefixes include the administrator namespace, pinned Instances binding
and host identity, instance ID, and random policy identity. Host deletion does
not delete recovery points. Restore can select another compatible registered
host without querying the original host. Every restore requires confirmation
and a **new** absolute target directory with an existing parent; existing data
is never overwritten. Archive integrity, member paths and types are checked
before staged files are activated with an atomic no-replace rename. Restored
folders are numbered `0`, `1`, etc.; `.apteva-recovery.json` maps them to original
source paths and records the restore operation for retry reconciliation.

Policy scope example:

```json
{
  "kind": "instance",
  "id": "41",
  "source_app": "instances",
  "config": {"method": "folders", "paths": ["/Users/operator/Documents"]}
}
```

`backup_now` / `backup_schedule` use `scope_kind`, `scope_id`, `source_app`,
and `source_config` for the same fields. `backup_restore` adds `target_path`
and optional `target_instance_id` alongside `run_id` and `confirm: true`.
Since 0.3.8 `backup_restore` is app-only: agents cannot list or call it, so a
restore always starts from the Backup panel.
`backup_now` with `retry_run_id` retries a failed instance run.

Worker regression tests are included in `go test ./...`. To build all four
helper release assets, run `go run ./cmd/build-helpers -version <release> -out /tmp/backup-helper-assets`.
Backup 0.3.8 reuses the unchanged 0.3.7 helper binaries; `helper-assets.json`
still points at the `backup/v0.3.7` release assets and their checksums.
Commit the resulting `helper-assets.json` and attach those exact binaries to
the matching Backup release before publishing its registry entry.
Go tests exercise the real worker and HTTP streams through a local test adapter
for Instances, including encrypted archives larger than the generic file-tool
limit, replacement restore, metadata, restart reconciliation, and retry reuse.
They do not contact a registered production host.

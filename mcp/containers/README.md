Containers manages individual Docker workloads locally and on hosts supplied by the Instances app. The newest changes are listed first.

## v0.9.0

A rebuilt panel, much lighter health checks, and nine reliability fixes.

Fixes:

- **The panel uses the default host.** New containers created in the panel
  always went to the local machine, whatever `default_host_id` said.
- **A lost connection no longer blocks a container.** When Docker or the
  host did not answer one check, the workload became `error` and commands
  were refused. It now keeps its status and gets `health_status:
  unreachable`. `error` is kept for containers that really are gone.
- **Log retention cannot jam.** 100 old runs in stopped containers used to
  stop clean-up for everything else. Expired output is now always dropped,
  and run folders are removed in one call per container once it runs.
- **Destroy is fast after many runs.** It no longer cleans each old run
  separately after the container that held them is gone.
- **Retries work at the run limit.** A repeated `idempotency_key` (or tool
  call) returns the accepted run even with 64 runs active.
- **Start-up survives one bad container.** A failed clean-up of an old shell
  session is logged instead of keeping the app from starting.
- **Volume size checks leave no helpers behind** when they are cancelled.
- **HTTP errors are classed by type, not by words.** Docker failures are no
  longer reported as HTTP 400.
- **Environment values stay off the command line.** Creates pass them in
  private files, removed right after, on local and remote hosts. The two
  exceptions are values that hold line breaks or are over 60 KB and whose
  name would change the `docker` command itself (such as `PATH`).

Performance:

- One inspect call per host and poll instead of one per container. Services
  are checked over HTTP directly; a helper container is only used when that
  is not possible, and then every 2 minutes while the result is steady.
- A host that does not answer is retried after 30 seconds, then less and
  less often, up to every 5 minutes.
- One slow host no longer holds up creates on other hosts.
- New setting `record_retention_days` (default 90): finished run records,
  events, and destroyed containers without a retained volume are deleted
  after that. The first clean-up runs an hour after the app starts, so raise
  it right after upgrading to keep older history.
- Successful Docker commands are only logged when they take over 5 seconds.

Panel:

- A compact list with one clear state per container, and a details page with
  overview, logs, runs and volumes.
- Logs update live, with search, copy and a choice of length. Runs show their
  command, result, exit code, time and duration.
- "New container" is its own page. Errors are explained in plain words, with
  the technical text behind them. Deleting volumes warns that it is permanent.
- Host warnings are shown, and a hidden tab stops polling.

## v0.8.3

Remote Docker setup works on Debian 13 hosts.

- **Installs the Docker command on Debian 13.** Debian 13 moved the
  `docker` command out of `docker.io` into `docker-cli`, which `docker.io`
  only recommends. On hosts that skip recommended packages (such as the
  Hetzner Debian images) the setup installed the daemon but no `docker`
  command and failed with a bare `exit status 127`. It now installs
  `docker-cli` when `docker` is still missing after `docker.io`. Older
  Debian and Ubuntu releases, where `docker.io` includes the command, are
  unchanged. Hosts already stuck in this state are repaired on the next run.
- **Clearer setup errors.** When setup still cannot get Docker working, the
  error says why: `docker CLI missing after install`, or the last lines of
  `docker version` (for example a daemon that does not respond).
- **No more stuck helper containers.** When a health check (or another
  short helper run) hit its deadline while Docker was still creating the
  helper, the helper was left in `Created` forever: the run was killed, the
  cleanup found nothing yet, and Docker finished the create afterwards.
  Cancelled helpers are now removed by name until their `docker run`
  returns, so a late create is caught too. Leftovers from earlier versions
  can be removed with `docker rm $(docker ps -aq --filter
  name=containers-helper- --filter status=created)`.

## v0.8.2

A failed `containers_run` no longer blocks its name.

- **Failed creates free the name.** When a `containers_run` fails (image, network,
  volume, file injection or `docker run`) and everything it made on the host
  was removed, the record is retired as `destroyed`, keeping `last_error`
  and a `create_retired` event. A second `containers_run` with the same name
  and owner then works. If the host cleanup itself failed, the record stays
  in `error` so nothing on the host is forgotten; the next create with that
  name retries the destroy and only reports a conflict if the host is still
  unreachable.
- **Old failed records are cleared.** Records left in `error` without a
  container by earlier versions are destroyed when the same owner creates
  that name again. Other owners' records and workloads that did start are
  never touched. This also covers dashboard creates, which keep their error
  record visible until then.
- **`idempotency_key` on `containers_run`.** A retry with the same key
  returns the existing workload instead of starting another; the same key
  with a different name or image is a conflict. Keys are per project and
  owner. After a failed create the key is free again, so a retry starts a
  fresh create. Before, the field was rejected as unknown.
- A name clash now returns a clear conflict instead of a raw SQLite
  `UNIQUE constraint failed` error.

## v0.8.1

Reported addresses that match where workloads actually listen.

- **Bind-aware URLs.** `public_url` and `health_url` use a port's
  `bind_addr` when it is one specific address (for example a private or
  WireGuard IP). Only wildcard binds (`0.0.0.0`, `::`) use the remote
  machine's public IP. Before, every remote workload was reported at the
  public IP, where a privately bound port does not listen. Loopback ports on
  a remote machine still get no URL; IPv6 public addresses are no longer
  bracketed twice.
- **Ports follow restarts.** Docker picks a new automatic host port
  (`host_port` 0) on every start and restart. The stored ports, `public_url`
  and `health_url` are now refreshed after `containers_start`,
  `containers_restart` and on every health check, which also catches restarts
  Docker or the host does on its own. The ports come from the same
  `docker inspect` the health check already runs, so remote workloads need no
  extra round trip. A change records a `ports_changed` event. URLs stored by
  older versions are recomputed once per workload after an upgrade.
- `health_url` is informational: the health check itself runs inside the
  container's network on its own host, local or remote.

## v0.8.0

Command runs and volume copies on remote hosts (workloads placed on an
Instances host with `instance_id`/`host_id`). Containers reaches those hosts
only through the Instances app (`instance_run_command`, `instance_upload_file`,
`instance_download_file`), so every remote step is an SSH round trip.

- **Remote command runs.** `containers_exec_start`, `_get`, `_logs` and
  `_cancel` now work on remote workloads. They use the same run script as local
  runs; a run's state (pid, output, byte count, exit code) lives in its folder
  inside the container, so runs are picked back up after a Containers restart
  like local ones.
  - Env values never appear on the host's command line. They are uploaded as a
    private file, copied into the run's 0700 folder, and read only by the
    command's own subshell, which deletes it.
  - Status is checked from 1 s, backing off to every 5 s while a run keeps
    going, instead of every 500 ms.
  - Output is copied to a private host file once and read in pages under the
    1 MiB command-output cap, base64-encoded so binary output survives.
  - A run whose runner disappears without an exit code (container restarted
    or killed from outside) is reported as exit 125 and its processes are
    killed, as for a vanished local run.
- **Remote volume copies.** `containers_volume_import` and
  `containers_volume_export` use the same scripts as local ones, through a
  private host folder, and pause the workload on its host while copying.
  Remote archives are limited to 16 MiB (the Instances transfer limit); a
  `max_archive_bytes` above that is refused up front for remote workloads.
- **Local only, unchanged.** Persistent shell sessions (`session_key`) are
  refused on remote workloads with a clear error, since the terminal is held
  open inside the Containers process. Standalone volumes stay local.
- **Remote host setup** is cached for 10 minutes instead of 1, so active runs
  no longer re-run the Docker setup script about once a minute per host.
- **Remote error messages** now include the command's own output (Docker's
  message) instead of only "Process exited with status N", so "No such
  container" and similar cases are recognised remotely too.
- The run script records its runner pid and takes an optional env file; local
  runs pass none and behave as before.
- Tests: a fake Instances app runs every remote command on the test machine
  against real Docker (`RUN_CONTAINERS_TESTS=1`): env with quotes and
  newlines, 1.5 MB paged output, exit codes, cancel of setsid children, lost
  runner, gone container, archive round trip with ownership, pause/resume
  around a remote import, and the full app path for a remote workload.

## v0.7.1

Two fixes found in review of 0.7.0.

- **Hardened workloads never run as root.** 0.7.0 refused only the strings
  `root` and `0`, but Docker also reads `00` or `000:1000` as uid 0, and an
  image can give any account name uid 0. Hardened workloads, and commands run
  in them, now accept only a numeric `uid` or `uid:gid` with a nonzero uid.
  User names are refused there; non-hardened workloads are unchanged.
- **Imports leave existing folders alone.** Archives often list files without
  their folders; tar creates those folders while unpacking, and 0.7.0 copied
  their owner and mode onto matching existing folders (for example a
  `1000:1000` `src` became root-owned). Imports now create only missing
  folders, with the archived mode and owner (or `owner` when given), and copy
  files and symlinks into place. Existing folders keep their mode and owner
  at every level, not only the target.

## v0.7.0

Users, file ownership and shared volumes for multi-user sandboxes. Local
workloads only; every change is additive.

- **Run a command as a chosen user.** `containers_exec_start` takes `user`
  (name or `uid[:gid]`) and `umask` (for example `022`). Without `umask`,
  commands keep the private `077` default. Hardened workloads refuse `root` and
  `0`. A session belongs to the user that opened it; use another `session_key`
  for another user. Cancelling, reading output and the restart cleanup run as
  the command's own user, so a capability-less workload can still kill
  everything that user started.
- **Ownership on import.** `containers_volume_import` takes `owner`
  (numeric `uid:gid`), applied to every imported entry and every folder the
  import creates.
- **Import mode change.** Folders the import creates are now `0755` so other
  users can read them, and the existing target folder
  keeps its own mode and owner instead of taking the archive root's. Imported
  entries keep their archived modes. Without `owner`, imported entries keep
  the archive's own uid:gid, as before.
- **Standalone volumes.** `containers_volume_create` (idempotent by name per
  owner, optional `labels`), `containers_volume_list` (label and
  `owner_app_name` filters, optional size) and `containers_volume_delete`.
  Mount one with `containers_run` `volumes[].volume_id`, optionally
  `read_only`; several workloads can mount it at once. Destroying a workload
  never deletes it, even with `delete_volumes`. Delete is refused while any
  live workload or any Docker container, running or stopped, still uses it.
  Standalone volumes are not counted in per-workload usage.
- Real-Docker tests (`RUN_CONTAINERS_TESTS=1`) cover two users sharing a
  folder (readable, not writable), import ownership and modes, and a volume
  shared read-write and read-only that outlives both workloads.

## v0.6.0

Sandbox features for running untrusted code (used by Workspaces).

- **Network modes.** `network_mode` on `containers_run`: `default` (the
  per-workload bridge network with internet, unchanged), `none` (no network
  interface besides loopback), or `registry_only` (an internal Docker network
  whose only route out is a per-workload tinyproxy that allows `egress_allow`
  hosts and denies everything else; default allow list `registry.npmjs.org`).
  Entries are `host`, `*.domain`, or `host:port`. Proxy variables
  (`HTTP(S)_PROXY`, `npm_config_*proxy`) are set on the container and on every
  execution. Direct connections cannot bypass the proxy because the internal
  network has no gateway. Published ports require `default`.
- **Switching between commands.** `containers_network_set` (app-only) moves a
  running workload between modes without restarting it, disconnecting before
  connecting so a stricter mode never overlaps a looser one. Typical flow:
  `registry_only` to install, then `none` to test. Non-default workloads are
  created stopped, moved to their network, then started.
- **Mounts.** `volumes[].read_only` mounts with `:ro`. `volumes[].shared_from`
  mounts the same-named volume of another live workload owned by the same
  caller on the same host (read-only only), which is how a test-phase workload
  reads what a prepare-phase workload wrote, without recreating the prepare
  workload. Borrowed mounts are never deleted, retained, or measured by the
  borrower. `tmpfs: [{mount_path, size_mb}]` adds size-limited tmpfs mounts.
  Injected files and archive imports into read-only volumes are rejected.
- **Hardening.** `hardened: true` drops all Linux capabilities, sets
  `no-new-privileges`, makes the root filesystem read-only (adding a 256 MB
  `/tmp` tmpfs so executions keep working), lowers the process cap to 256, and
  requires a non-root `user`. `read_only_rootfs` and `pids_limit` (16-4096,
  default 512) are also available on their own.
- **No Docker socket or platform token.** Workload volumes are always named
  volumes; a source that would become a host bind mount is refused. The
  sidecar's `APTEVA_APP_TOKEN` is rejected in env, files, and execution argv.
  Hardened workloads and their executions also reject `DOCKER_HOST` and
  `APTEVA_*` environment variables.
- **Process-tree kill.** Every execution and persistent session now marks its
  processes with `APTEVA_PROCESS_TREE`. Cancellation and session close kill
  marked processes too, so commands that `setsid` and double-fork away from the
  tree no longer survive. Processes that clear their environment are only
  reachable through the parent tree.
- **Tests.** Real-Docker tests prove `none` blocks traffic, `registry_only`
  allows the registry (including a real package install) and blocks other
  hosts, direct sockets, and look-alike domains, read-only and shared mounts
  reject writes, hardening removes capabilities, `pids_limit` is enforced,
  destroy removes the proxy and internal network, and cancellation reaches
  detached descendants.

Upgrade: migration `006_sandbox.sql` adds `read_only` and `shared_from` to
`containers_volumes`. Existing workloads keep `network_mode: default` and the
512 process cap. The first `registry_only` workload on a host builds the local
`apteva-containers-egress` image from `alpine:3.20` (needs internet once).


## v0.5.2

Source imports can update a running workspace after dependency installation.
Only destination paths touched by the archive are checked for symlinks, so
unrelated `node_modules/.bin` links are preserved. Writes through destination
symlinks remain rejected; the workload remains paused during validation and
copy. Replacing a file also breaks pre-existing hardlinks rather than modifying
the linked file. Real-Docker regressions cover all three cases.


## v0.5.1

Accept SDK `_project_id` routing metadata separately from the strict Docker
run specification. Ownership still comes from authenticated caller context;
all other unknown run fields remain rejected. SDK pinned to v0.77.0.


Run `RUN_CONTAINERS_TESTS=1 ./scripts/verify.sh` from this directory to run Go tests with the race detector, disposable Docker integration tests, vet, UI interaction tests, TypeScript checks, panel/source-map generation, and vulnerability scanning. Omit `RUN_CONTAINERS_TESTS=1` to skip Docker tests. Dependencies: Go 1.25.13 or newer, Bun, and a running local Docker daemon. Go commands use `GOWORK=off` so validation uses the pinned SDK v0.75.0, rather than a neighboring development checkout. Set `GOCACHE` to a dedicated writable directory if another task is clearing the shared cache.

Behavior and limits:

- HTTP requests use the selected install and trusted project identity supplied by the authenticated server proxy. Operators can manage all workloads in their authorized project; MCP callers additionally require matching app ownership. A missing project never grants wildcard access. The sidecar must remain behind the authenticated Apteva proxy.
- Omit `health_path` for container-state reporting alone. HTTP readiness checks are opt-in, with `health_scheme` (`http`/`https`) and optional `health_port`. Set `disable_health_check: true` to disable a blueprint's HTTP check. Probes run inside the workload's Docker network namespace. Docker's own image HEALTHCHECK still applies.
- Port `host_port: 0` asks the target daemon to allocate a port. The app records the resulting TCP/UDP binding. Remote loopback bindings are not advertised as public URLs.
- `destroy` preserves volume records unless `delete_volumes` is requested and deletion succeeds. To reuse one, supply `volumes: [{"name":"data","mount_path":"/data","retained_from":"wrk_..."}]`. The source must be destroyed and on the same host. Ownership transfers atomically; two replacements cannot claim the same volume. The panel supports reuse and subsequent deletion. Archive tools continue to resolve retained volumes. Metadata already erased by an older release is not guessed or automatically recreated: inspect the original workload's stored volume names and confirm Docker volume existence before repairing those historical records.
- Injected files retain private modes (default 0600) and inherit the workload UID/GID. `files[].owner` accepts an explicit numeric `uid:gid`. Images without a shell/user lookup utilities should provide an explicit owner. Named identities are resolved against the workload image, not the helper image.
- Execution and archive transfer are **local-only**. Execution requires POSIX shell utilities; native Windows and shell-less images are not supported. `argv` preserves the chosen executable and arguments. Use `shell_command` with `session_key` to preserve `/bin/sh` variables and current directory. Standard input is closed; interactive input is not supported. Commands may be multiline and up to 64 KiB; combined argv/environment is limited to 1 MiB.
- Shell state is process-local. On app restart, recorded running commands are reconciled and orphaned PTY process trees from this implementation are terminated. Legacy 0.4.0 PTYs did not record process-control identities; stopping/restarting those workloads is the reliable way to clear any pre-upgrade orphan processes. Detached services should redirect output and use workload supervision if they must survive session cleanup. Cancellation escalates to process-tree termination when necessary.
- Maximums are 16 concurrently creating workloads, 1,000 non-destroyed workloads, 64 active executions, and 64 shell sessions per app process. Idle sessions close after 30 minutes; operators and app owners can explicitly close idle sessions. Workload memory/CPU zero means unlimited, with a 512-PID ceiling. These controls are not a hardened sandbox for hostile workloads.
- Execution capture retains a bounded tail (1 MiB by default, at most 2 MiB), records the full captured byte count, and reports truncation. Temporary spool files can briefly require approximately twice the tail limit plus a small chunk. Workload logs use Docker's local driver with three 10 MiB rotated files. Output retention defaults to 24 hours. Failed runtime cleanup keeps its identity for retry; stopped workloads may need to resume before execution files can be deleted.
- Archive defaults are 8 MiB compressed, 128 MiB payload, and 20,000 entries, with bounded decompression, helper memory, and temporary storage. Imports reject traversal and pre-existing destination symlinks. Import/export briefly pause a running workload for a consistent operation; a durable resume record allows recovery after sidecar interruption. Imports are validated before writing but are not transactional filesystem snapshots: an I/O failure during the final copy can leave a partial import.
- Remote cancellation waits for the bounded Instances RPC to settle before cleanup. The current Instances API has no direct cancel operation. Failed/interrupted creates retain a labelled-container cleanup job for 20 minutes to catch late daemon results; transient cleanup failures keep the job for retry. A workload in this cleanup window cannot be restarted; create a replacement with a new identity. Retained volumes are never deleted by this late-result sweep.
- Blueprint omission inherits defaults; explicit empty ports/volumes/files/environment clears them, and an explicitly supplied zero resource object clears resource limits. Nonempty environment overrides merge by key. Workload and retained-volume lists are paginated; execution history exposes the latest 100 records and loads output on demand.
- Automatic route publishing, DNS, certificates, scheduled backups, and multi-container blueprint orchestration are not implemented by this app. Manifest integration hints now identify these as reserved integrations.

The additive `005_reliability.sql` migration adds execution shell semantics, query indexes, and durable archive/creation cleanup records. Back up the app database before deploying any release. See [FIXES.md](FIXES.md) for the audit mapping and validation evidence.

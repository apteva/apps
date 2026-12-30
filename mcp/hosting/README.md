# Hosting

Runs tenants. A tenant is one thing running for one buyer: a container, a
machine from a pool, a machine created on demand, or a phone from a phone
pool. Hosting does not sell
anything. Prices, checkout, invoices and subscriptions belong to the SaaS app
(or any other caller), which calls Hosting's tools.

Dependencies, all optional:

- `containers` for container tenants and workloads on machines.
- `instances` for machines (pool hosts and on-demand servers).
- `mobile` for phone pools (Android phones on ADB).

Hosting subscribes to no events and calls no billing app.

## Model

- **Product**: what runs (Apteva, a Docker image, WordPress, SSH access).
- **Profile**: where it runs. `backend` is `container`, `machine_pool`
  (needs `pool_key`) or `machine_on_demand` (needs `settings.provider` and
  `settings.server_type`).
- **Pool**: a set of Instances hosts of one platform (`macos` or `linux`),
  or, with `managed_by: mobile`, a set of Android phones that the Mobile app
  drives (see [Phone pools](#phone-pools)). New pools start with execution
  switched off.
- **Machine**: one Instances host (or one phone) in a pool. States: `quarantined`,
  `preparing`, `available`, `reserved`, `assigned`, `suspended`, `cleaning`,
  `maintenance`. A machine is for sale only when it is available, online,
  validated and its pool allows execution.
- **Tenant**: keyed by the caller's `external_ref`. Creating it twice returns
  the same tenant, and resumes it if it was suspended (so a SaaS
  `account_active` after a late payment brings it back). While it is being
  released, create fails until the release finishes. Once released, the
  reference can be used again.
- **Run** (operation): the ordered steps of a machine change (provision,
  suspend, resume, release, reinstall, inspect, clean). Runs are leased,
  ordered per tenant and machine, and a failed step quarantines the machine.
  A failed run is retried only with `reviewed: true`.

## How a caller uses it

```
hosting_availability            profile → for_sale, free machines
hosting_reservation_create      hold a pool machine during checkout
hosting_tenant_create           external_ref, profile, owner_email, ssh_keys?
hosting_tenant_suspend/resume   on non-payment and recovery
hosting_tenant_release          on cancellation; confirm = tenant id
hosting_tenant_usage            usage source for metered billing
```

Mapping for SaaS fulfillment actions (`external_ref` = `{{account.id}}`):

| SaaS event | Hosting call |
|---|---|
| `account_active` | `hosting_tenant_create` (store the returned tenant id) |
| `account_resumed` | `hosting_tenant_resume` |
| `account_past_due`, `account_suspended` | `hosting_tenant_suspend` |
| `account_cancelled` | `hosting_tenant_release` with `confirm` = the stored tenant id |

A hold made with `hosting_reservation_create` is used by
`hosting_tenant_create` for the same profile and `external_ref` even without
`reservation_id`. A held machine that went offline, lost validation or whose
pool stopped execution is not assigned: the hold is dropped and another
machine (or the waiting line) is used.

`hosting_tenant_release` and `hosting_tenant_reinstall` need `confirm` equal to
the tenant id. Changing a tenant's profile (a plan change such as M4 to M4
Pro) is not supported in place: release the tenant and create a new one.

### Waiting line and presale

When no machine is free, a pool tenant waits (`waiting_for_machine`) and gets
the next machine that comes on sale, oldest order first. A new order never
takes a free machine while someone in the same pool is waiting or holds a
presale place. A tenant suspended while waiting keeps its place.

`presale_limit` on a machine_pool profile (`hosting_profile_upsert`) sets how
many orders it takes ahead of hardware:

- not set (null): the waiting line has no limit and availability counts free
  machines only (the behaviour before 2.3.0).
- `0`: only free machines are sold; `hosting_tenant_create` fails when none
  is free.
- `5`: up to 5 customers may wait. It counts customers waiting and open
  presale holds for that profile, so after 5 bookings it is full, and when a
  Mac arrives and the first waiting customer moves to it, one place opens
  again.

`hosting_availability` reports `available = machines + presale`: `machines`
free now and not promised to anyone waiting in the pool, `presale` places
left under the limit, plus `presale_limit`, `presale_note` (free text such
as "ready within 2 hours"; Hosting does not know when hardware arrives) and
`ready_within_minutes`, the active promise in minutes, so a site can build
its own wording and stay in step with the number.

`hosting_reservation_create` holds a free machine when there is one;
otherwise it makes a presale hold (`presale: true`, no machine) while the
limit has room, and fails when there is none. Presale holds expire like
other holds. `hosting_tenant_create` with a presale hold puts the tenant in
the waiting line even when the limit was lowered since. Setting the limit
back to `0` stops new orders ahead; customers already waiting keep their
place. `hosting.tenant.active` fires when the tenant's machine is ready;
read `hosting_tenant_get` for the SSH command to send the customer.

Container tenants are ready when `hosting_tenant_create` returns. Machine
tenants return `provisioning` (or `waiting_for_machine` when the pool is
empty) and become `active` in the background; read `hosting_tenant_get` for
the SSH command.

## Phone pools

A pool with `managed_by: mobile` rents Android phones through the Mobile
app. Hosting uses Mobile's tools as they are (`mobile_devices`,
`mobile_session`, `mobile_device`) and keeps no phone logic of its own. Mac
and Linux pools work as before; both kinds can exist side by side.

```
hosting_pool_upsert         key=phones, managed_by=mobile   (platform android)
hosting_machine_add         pool_key=phones, device_ref=<id from mobile_devices>
hosting_machine_update      validated=true, confirm=<machine id>
hosting_machine_inspect     records the baseline the first time, verifies it
hosting_profile_upsert      backend machine_pool, pool_key=phones, product ssh-access
                            settings (optional): require_unlocked_handover,
                            clear_system_apps, wipe_mode, require_managed
```

Phone pools need Mobile 0.12.0 or later.

- **Lock**: renting a phone opens an exclusive Mobile session (caller_ref
  `hosting-tenant:<tenant id>`, one hour) that Hosting renews every minute.
  Nobody else can open a session on that phone while it is rented.
- **Customer access**: `hosting_tenant_get` returns `device`: `managed_by`,
  `device_ref`, `session_id`, `online`. It is the only place the session id
  appears: tenant lists, machine views, events and run logs show
  `session_held` instead, and a session Hosting opened to inspect or clean
  a phone is never shown to a tenant. The customer drives the phone with
  Mobile's tools and that session id. If Mobile ends the session (the phone
  was away past Mobile's offline grace), Hosting opens a new one and emits
  `hosting.tenant.access_updated` with `reason: session_reopened`: read the
  tenant again for the new id.
- **Handover**: on create and resume, after opening the session, Hosting
  calls Mobile's `wake`. A phone with a PIN, pattern or password
  (`phone_locked`), or whose lock state Mobile cannot read
  (`lock_unknown`), is not handed over: its session is stopped, the phone
  is quarantined, and the tenant moves to another free phone in the pool.
  With none free the run fails: a new rental goes `failed`, a resume goes
  back to `suspended`. Either way `hosting.tenant.handover_failed` fires
  (`reason`, `moved`, `to_machine_id`). Remove the lock and retry the
  failed run (`hosting_operation_retry`, reviewed=true). Profile setting
  `require_unlocked_handover: false` skips the check.
- **Suspend** stops the session; **resume** opens a new one. Restart,
  reinstall and SSH keys do not apply to phones.
- **Release** (and `hosting_machine_clean`): stop the session, open a new
  one, run Mobile's `clean` with `clear_data` = every third-party app in the
  baseline plus the system apps in the pool's profiles' `clear_system_apps`
  (in batches of 50, Mobile's limit), then `reboot`, then `verify_clean` in
  the same session. The reboot closes anything still running, so the check
  covers the state the next renter gets. Each system app must also be in
  Mobile's `clean_system_apps` (with a remote runner: its
  `-clean-system-apps` flag, the app setting only covers local phones);
  Mobile refuses any other, and the release fails. `verify_clean` cannot see app
  data, so the release fails if Mobile does not report every app's data
  cleared, and also if `clean` lists anything in `not_undone` (a PIN or a
  Bluetooth pairing the renter added, which Mobile cannot remove).
  When clean, reboot or verify fails, the whole reset runs once more by
  itself (`auto_retries` and a `retrying` line in the run log). It does not
  when a second try cannot help: a system app missing from Mobile's list, a
  PIN, a Bluetooth pairing, an extra user, a session someone ended, or a
  Mobile without `reboot`. After that a failed
  release quarantines the phone and emits `hosting.machine.quarantined`; a phone that still differs from its
  baseline (including `lock_changed`) is quarantined with the differences;
  otherwise it goes back on sale.
- **Inspect** records the baseline only when the phone has none. Pass
  `capture_baseline: true` to record it again, and only on a phone set up
  exactly as it should be sold: the baseline is what "clean" means. Inspect
  refuses a phone whose baseline has a PIN, pattern or password
  (`lock: secure`), more than one user, or that Mobile recorded before
  0.12.0 (coverage below 2: run inspect with `capture_baseline: true`).
- **Prepared phones**: with profile setting `require_managed: true` Hosting
  sells only phones enrolled with Mobile's `prepare`; on any other phone
  Mobile cannot remove a Google account or a PIN the renter added. If one
  active profile of the pool sets it, it holds for every phone in the pool:
  inspect, clean and release refuse to put an unprepared phone on sale (a
  release still completes for the renter; the phone is cleaned, then
  quarantined). Each
  new rental checks again that the phone is prepared and its management
  helper answers; if not, the phone is quarantined and the renter moves to
  another free phone (`hosting.tenant.handover_failed`, reason
  `phone_not_prepared`). Resume does not check: the phone then holds the
  renter's own accounts. Prepare first, then inspect with
  `capture_baseline: true`: prepare deletes the old baseline. Inspect also
  **cleans** a prepared phone (app data and newer files), because Mobile
  verifies one only in the session that cleaned it.
- **Wipe mode**: `deep_clean` (the default and only mode). Mobile has no
  throwaway-user sessions, so `wipe_mode: ephemeral_user` is refused.
- **Health**: every minute Hosting reads `mobile_devices`. A phone Mobile does
  not list as ready, configured or busy is offline and not sold. When Mobile
  cannot be reached, phones go off sale without alerts.
- **Degraded**: a tenant is `active` only while Hosting sees its phone
  working, so callers can bill `active` tenants. The first check that finds
  the phone offline, taken by another session or without a session for the
  renter, or that cannot reach Mobile, makes it `degraded`
  (`degraded_since`); the next good check makes it `active` again.
  `hosting.tenant.degraded` follows only after `degraded_after_minutes`
  (default 5; at once when another session took the phone), and
  `hosting.tenant.recovered` only if it was sent. The minute sweep never
  changes a tenant or opens a session once a run (a release, suspend, swap)
  has been requested for it. `hosting_tenant_swap` (confirm = tenant id)
  moves the tenant to a free phone in the same pool and quarantines the old
  one; a `device_stop` run ends the old session, retried while Mobile cannot
  be reached. Clean the old phone and run inspect to sell it again.

Limits:

- **The session id is a bearer.** Whoever has it drives the phone, and
  `mobile_session list` shows every session of the project to anyone with
  Mobile tools there. Renters must not get Mobile tool access in the project
  Hosting runs in; give them the session id through your own front end.
- **Clean is not a factory reset.** It removes apps added since the baseline,
  clears the data of baseline apps, the clipboard, and new downloads and
  screenshots. Accounts added to the phone show up as differences and stop
  the phone from being sold, but nothing removes them automatically. Rent
  phones for app testing, not to strangers who will sign in to personal
  accounts.
- Android phones on Mobile's ADB driver only (clean and verify_clean need
  ADB).

## Administrator access and Screen Sharing

Off by default. A profile on a macOS pool of Instances hosts takes:

| Setting | Values | Meaning |
|---|---|---|
| `customer_role` | `standard` (default), `admin` | `admin`: the customer's account may use `sudo`. Needs a pool with `admin_access` |
| `screen_sharing` | `false` (default), `true` | the customer may open the desktop, through SSH |
| `offline_alert_minutes` | 0 to 10080 | send `hosting.machine.unreachable` after this long. 0 is off. Unset: 15 for admin tenants, off for others. Any pool of Instances hosts |

A tenant keeps the role and Screen Sharing it was created with; changing the
profile affects new tenants only. Needs Instances 0.24.0 or later.

The rule behind all of this: once a customer has had administrator rights,
trust nothing that runs on the Mac, or is reported by it, until it was wiped
from outside.

```
hosting_pool_upsert         key=admin-macs, platform=macos, admin_access=true
hosting_pool_set_execution  key=admin-macs, enabled=true
hosting_machine_add         pool_key=admin-macs, instance_id, serial, management_user, enable_public_ssh=true
hosting_machine_update      validated=true, confirm=<machine id>
hosting_machine_inspect
hosting_profile_upsert      settings: {"customer_role": "admin", "screen_sharing": true}
```

- **An `admin_access` pool** takes only reverse-tunnel Macs with a serial
  number and no `public_host` set by hand, because Instances' public SSH is
  the only connection Hosting can close without the Mac. Hosting installs no
  reset helpers there, and inspect and handover fail while reset helpers,
  `recovery.plist`, a password file or `recovery-handoff` are on the Mac.
  Keep nothing else of value on it, and give each Mac its own management
  password.
- **Handover**: the account is set up and verified over the management
  tunnel; public SSH is opened last.
- **Suspend and release** first pause public SSH in Instances, at once, even
  behind another run, on a quarantined Mac or with execution switched off.
  A failed pause is retried until it works and never counts as done. Disabling
  the account on the Mac is then tried once; when that fails the run still
  finishes, with the reason in its log (`skipped`) and an
  `access.revoke_failed` tenant event.
- **Failures of a key change or a restart** do not quarantine the Mac: an
  administrator can cause them. Setting an empty key list asks the Mac to
  remove access, so use suspend to be sure.
- **Password**: `hosting_tenant_password_set` sets the account's password,
  for `sudo` and Screen Sharing. SSH stays key-only. The password reaches the
  machine on standard input and is not stored, logged, returned or put in an
  event. A failed or interrupted call has to be made again. Agents cannot
  call it. A Function or app that forwards a password must not record its
  inputs. `password_set` means "set through Hosting": the customer can
  change it on the Mac.
- **Screen Sharing** has no public port. `access.screen_sharing_command`
  opens an SSH tunnel; then the customer opens `access.screen_sharing_url`.
  Only the customer's account may use it. macOS may only allow control of the
  screen after Screen Sharing was turned on once in System Settings, so do
  that while preparing the Mac.
- **Reinstall** runs nothing: it emits `hosting.tenant.reinstall_requested`
  once and returns `manual_required`. Support does it by releasing the tenant
  and creating a new one with the same `external_ref`.

**Wipe before resale.** A Mac is marked `wipe_required` when it is given to an
admin tenant, not when the tenant leaves. While marked it cannot be sold,
held, inspected, cleaned or removed, and its serial cannot be added as another
machine. After the release:

1. Remove the old instance from Instances.
2. Erase the Mac and reinstall macOS from outside its running system. Check
   that Activation Lock is off and disk encryption is as expected, and set a
   new management password.
3. Add the Mac to Instances as a new machine with public SSH on.
4. `hosting_machine_wipe_confirm` with the new `instance_id`, `actor`,
   `confirm` = the machine id and all four `confirmations` true. Hosting checks
   that the old instance is gone and that the new one was created after the
   customer was cut off. Who, when and what stays in the machine's `wipe_log`.
5. `hosting_machine_inspect`. The Mac is sold only after it passes.

## Machine scripts

`scripts/<platform>/customer-access.sh` creates the customer account
(`hst_<20 hex>`), installs keys in `/etc/ssh/apteva-hosting-keys`, and
revokes or verifies access. On macOS, `wipe.sh`, `reinstall.sh` and
`verify-clean.sh` are installed to `/usr/local/libexec/apteva-hosting/` and
their hashes are pinned at inspect. Release of a macOS pool machine runs
revoke → wipe → verify clean (polled) → reinstall Hosting's SSH profile and
helpers → check clean → back on sale. Linux pools have no automatic reset yet:
a released Linux machine is quarantined for manual cleaning.

Erase is refused on machines not marked `validated` (needs `confirm` equal to
the machine id). Validate a machine only after testing its erase and recovery
by hand. A machine with `expected_os` set (a version prefix such as `15` or
`15.3`, or `ubuntu 24.04` on Linux) is checked at inspect, provision and
reinstall.

A machine is online when Instances reports it `ready` and, on Instances
versions that report it, `connected`. Hosting refreshes this every minute.

## Customer endpoint

The address a customer connects to is stored on the machine
(`public_host`, `public_port`), separately from the address Instances uses
to reach it. It depends on the instance's `connect_mode`:

- `reverse_tunnel` (a Mac behind NAT, Instances 0.19+): Instances' public SSH
  (`public_ssh.host`/`port`). Turn it on with
  `instance_public_ssh_set(id, enabled=true)` in Instances, or pass
  `enable_public_ssh: true` to `hosting_machine_add`. A tunnel instance from
  Instances older than 0.19 is refused unless a `public_host` is given.
- `vpn`: the instance's public IPv4. Without one the machine has no endpoint.
- otherwise: the public IPv4, else the SSH host. A loopback address is never
  used.

A machine without an endpoint keeps an `endpoint_issue`, is never for sale
(`not_for_sale` in the machine list says why) and cannot be inspected. Its
tenants see `access.issue` instead of an SSH command. Hosting re-reads
endpoints every minute, so a changed tunnel port reaches tenants' commands
on the next refresh. Setting `public_host` with `hosting_machine_update`
fixes the endpoint by hand (`endpoint_source: manual`) and refresh leaves it
alone; setting it to an empty string hands it back to Instances. Hosting
does not subscribe to `instance.public_ssh_changed`.

**Tunnel Macs are never erased automatically**: erasing removes the tunnel
and Instances' key, so the machine could not come back. Release on a tunnel
Mac revokes the customer's access, then quarantines the machine for a
manual clean; `hosting_machine_clean`, `hosting_tenant_reinstall` and
`force_clean` are refused on it. After cleaning it by hand, run inspect to
put it back on sale.

Runs hold a 3-minute lease that a running step renews every minute, so a slow
step (creating an instance, pulling an image, erasing a Mac) is never run
twice. Starting a workload on a machine is adopted by name if an earlier
attempt started it without saving its id.

When a failure leaves a machine tenant stuck (machine quarantined, or the
tenant in suspending, resuming, releasing or failed), an operator settles it
with `hosting_tenant_resolve`: `resume`, `release`, or `force_clean` (erase a
validated macOS machine without revoking first). It needs `reviewed: true`
and `confirm` equal to the tenant id.

## Alerts

Hosting emits events that Messaging or a Function can turn into an email or
chat message. Nothing needs polling.

| Event | When |
|---|---|
| `hosting.operation.failed` | a run failed (step and error included); its machine is quarantined, except after a password, or a key change or restart of an admin tenant |
| `hosting.machine.offline` / `hosting.machine.online` | the minute refresh sees a machine drop off or come back. Not sent while the machine is being erased (state `cleaning`): that run reports its own failure |
| `hosting.machine.unreachable` / `hosting.machine.recovered` | a rented Mac or server was offline for `offline_alert_minutes`, and when it is back. Once per outage, with `machine_id`, `tenant_id`, `external_ref`, `profile`, `since`. Time in which Instances could not be asked does not count |
| `hosting.machine.management_lost` / `hosting.machine.management_restored` | Hosting's own login or `sudo` failed three checks in a row (one every 10 minutes) on an online Mac rented to an administrator, and when it works again. Same fields |
| `hosting.machine.wipe_confirmed` | an operator confirmed the full wipe of a Mac (`actor`, `instance_id`, `old_instance_id`) |
| `hosting.tenant.password_set` | a password was set through Hosting (never the password) |
| `hosting.tenant.reinstall_requested` | an admin tenant asked for a reinstall, which support does by hand. Once per tenant |
| `hosting.machine.quarantined` | a run failed on a machine (a phone that failed its handover included), or a phone was swapped away from its tenant |
| `hosting.tenant.degraded` / `hosting.tenant.recovered` | a rented phone is unusable, or cannot be checked, for longer than `degraded_after_minutes`, or held by someone else (at once); and when that is over. Shorter drops only change the tenant's status |
| `hosting.tenant.swapped` | `hosting_tenant_swap` moved a tenant to another phone (`from_device_ref`, `device_ref`) |
| `hosting.tenant.handover_failed` | a phone could not be handed over on create or resume (`reason`: `phone_locked` or `lock_unknown`); `moved` says whether the tenant went to another phone (`to_machine_id`, `to_device_ref`) or the run failed (`not_moved_reason`) |
| `hosting.tenant.waiting` | a paid order started waiting for a machine (none free): `tenant_id`, `external_ref`, `profile`, `owner_email`, `due_at`, `ready_within_minutes`. Sent once per order, never when a machine is free at once. The moment to fetch a machine |
| `hosting.tenant.assigned` | a waiting order got a machine and its setup started (`machine_id`, `due_at`, `waited_minutes` since the order) |
| `hosting.tenant.stuck` | once per situation: a waiting tenant past its `due_at` (`reason: presale_due`), or a tenant still provisioning, suspending, resuming or releasing after `stuck_after_minutes` (default 180; `reason: status:<status>`) |

The promise made to customers who wait is set on a pool profile in minutes
(`presale_ready_minutes`, for example 120) or in whole days
(`presale_ready_days`). When both are set, minutes win; setting minutes to
null brings the days back. A tenant that has to wait gets `due_at` = order
time + the promise, in ISO 8601 UTC (`2026-12-18T14:32:00Z`) in every reply
and event. The date is fixed at order time; changing the profile later does
not move it. The check runs every minute, so `hosting.tenant.stuck` fires
within about a minute of `due_at`. When a waiting order is served,
`hosting.tenant.active` carries `waited_minutes` (order to ready).

Promises run round the clock: there are no service hours.

Erase failures name the missing piece in plain words (for example "device
management re-enrollment not verified in the receipt", or "Mac unreachable
… stopped at the setup screens"). Inspect refuses a Mac with Activation
Lock on.

**Unattended erase needs device management.** After an erase the Mac has
no user, SSH key or Instances connection. It only comes back on its own
through Automated Device Enrollment with an MDM that skips the setup screens
and restores the management account and SSH access, then writes the receipt
that `verify-clean.sh` checks. Hosting does not ship that part: build and
test it on the first machine before marking machines `validated`.

## Operator

The panel has three views: tenants (create, suspend, resume, restart,
reinstall, swap phone, release, run log), machines (pools, phone pools,
execution switch, add, inspect, validate, maintenance, quarantine, clean,
remove, reviewed retry, resolve a stuck tenant, confirm a wipe)
and profiles (with availability).

## Upgrading to 2.11.0

Rented phones become `degraded` at the first failed check, also when Mobile
cannot be reached or gives no clear answer; before, the tenant stayed
`active`, and was billed, for `degraded_after_minutes` or for as long as
Mobile was down. The setting now only delays the event. Callers that act on
the `degraded` status will see it for short drops too. Migration 014 adds
two columns.

## Upgrading to 2.10.0

- New phone profile setting `require_managed`, off by default. Turn it on
  before adding phones. For phones already on sale, run inspect again: until
  then an unprepared one is only refused when somebody rents it.
- Inspect passes on phones enrolled with Mobile's `prepare`. In 2.9.0 it
  always failed on them (`app_data_unverified`).

The system apps given to `prepare` are cleared by every clean of that phone,
so `clear_system_apps` can stay empty. If you set both, every app must be in
Mobile's `clean_system_apps`, or cleans fail. No migration.

## Upgrading to 2.9.0

Phone resets (release, `hosting_machine_clean`, `force_clean`) now restart
the phone between clean and verify, and start over once by themselves when
that fails. Macs and containers are unchanged. Migration 013 adds one column.

1. Upgrade the Mobile app and its runner together to 0.17.2 or later first.
   With an older one every reset fails at `device_reboot` and quarantines
   the phone.
2. A phone must reconnect by itself after a restart. Test one release per
   model and connection: wireless debugging can switch off on a restart.
3. To clear system apps, list them in Mobile first, then in the profile's
   `clear_system_apps`. `hosting_profile_upsert` replaces all settings, so
   send the existing ones too.

`hosting_operation_retry` on a phone reset now repeats the whole reset
instead of continuing at the failed step. Runs already in progress keep the
steps they started with.

Hosting sends no email or push itself: subscribe to
`hosting.machine.quarantined` (`machine_id`, `pool_key`, `device_ref`,
`reason`) for alerts. It fires after the second failure, not the first, and
not for `hosting_machine_quarantine`.

## Upgrading to 2.8.0

Migration 012 only adds columns. Existing pools, profiles and tenants keep
working as before: administrator access, Screen Sharing and the new offline
alert are off until a profile sets them. A machine whose public SSH is paused
in Instances is no longer sold or held (`not_for_sale`: `public SSH paused`),
and `access.issue` says so to its tenant.

Administrator access needs Instances 0.24.0 or later. Try it on a separate
pool, on a real Mac, before enabling it on a live profile.

## Upgrading to 2.7.0

Migration 011 adds `presale_ready_minutes` to profiles (empty: existing
profiles keep their days promise). New events `hosting.tenant.waiting` and
`hosting.tenant.assigned`; `hosting.tenant.active` carries `waited_minutes`
for an order that waited.

`due_at` is now returned as ISO 8601 UTC (`2026-12-18T14:32:00Z`) instead of
`2026-12-18 14:32:00`, in tenant replies and in `hosting.tenant.stuck`.
Callers that parse it with a fixed layout must accept the new one.

## Upgrading to 2.6.0

Phone pools now need Mobile 0.12.0. No migration.

- Create and resume check that the phone is usable (Mobile's `wake`) and
  move the tenant to another free phone when it is locked
  (`hosting.tenant.handover_failed`). Opt out per profile with
  `require_unlocked_handover: false`.
- Phones already on sale keep their baseline only if Mobile 0.12.0
  recorded it: the next inspect of a phone with an older baseline fails
  and asks for `capture_baseline: true`. Rentals and releases do not
  re-check the baseline coverage.
- Inspect refuses phones with a PIN, pattern or password, or more than one
  user.
- Profiles take `clear_system_apps`; list the same apps in Mobile's
  `clean_system_apps` setting first, or releases fail and quarantine the
  phone.
- A release fails when Mobile's clean reports anything it could not undo.

## Upgrading to 2.5.1

2.5.1 fixes phone pools from 2.5.0:

- Release cleared the data of only the first 50 baseline apps. All are now
  cleared in batches, and a release fails if any is not.
- The minute sweep could bring back a tenant being released, open a session
  in the middle of a release, or show Hosting's cleaning session to the
  tenant. Its writes now hold only while no run is requested.
- Swap could race a release, and left the old phone's session alive for up
  to an hour when stopping it failed. Swap and every tenant run now start
  only if the tenant is unchanged, and a run stops the old session.
- The session id appeared in machine views and tenant lists. It now
  appears only in `hosting_tenant_get`.

Migration 010 adds `device_session_owner` to machines and records it for
phones rented under 2.5.0, so their sessions keep being renewed and shown
to the tenant.

## Upgrading to 2.5.0

Migration 009 rebuilds `hosting_pools` (adds `managed_by`, allows platform
`android`) and `hosting_machines` (`instance_id` may be empty for phones;
adds `device_ref` and `device_session`). Existing pools, machines and
tenants are kept as they are. Tenant and machine events from phone pools
carry `managed_by` and `device_ref`. Nothing changes for Mac and Linux
pools.

## Upgrading to 2.4.1

2.4.1 fixes checks in the machine scripts that never failed (a check
written as `! cmd`, or as the first part of `a && b`, is ignored by
`set -e`). Run inspect on every macOS pool machine after upgrading so the
new reset scripts are installed and their hashes pinned. A test rejects
both patterns in `scripts/`.

## Upgrading from 1.x

Migration 004 turns plans into container profiles, maps `deleted` tenants to
`released` and `stopped` to `suspended`, and keeps container tenants running.
A plan whose product row is missing gets an archived placeholder product, and
a tenant whose plan row is missing gets an archived placeholder profile, so
the migration never fails on them. Released tenants give their hostname back
(migration 005 does this for databases that already ran 004), so their slugs
can be used again.

Breaking changes:

- **Nothing enforces payment on existing tenants any more.** 1.x suspended
  paid container and WordPress tenants from Subscriptions events; 2.x
  subscribes to no events. Their Auth and LLM add-ons stay live too. Migrated
  tenants have an empty `external_ref`: link each one to its SaaS account with
  `hosting_tenant_update` (`external_ref` = the account id) and add SaaS
  fulfillment actions for those plans, or review them by hand.
- **Orders fulfillments are no longer completed.** 1.x created orders for
  paid invoices and completed them through `hosting_fulfillment_provision`.
  An Orders fulfillment of type `hosting_tenant_provision` created by an old
  flow now stays open; close it in Orders.
- **Renamed and removed tools.** `hosting_tenant_delete` is now
  `hosting_tenant_release` (and needs `confirm`), `hosting_plan_list` is
  `hosting_profile_list`, and `hosting_usage_get` is `hosting_tenant_usage`.
  Customer, checkout, invoice,
  add-on, metering and fulfillment tools are removed; the old tables stay in
  the database untouched.

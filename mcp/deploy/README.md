# Deploy

Build and release services, Android, universal iOS, and native macOS apps for Apteva projects.

Takes a code repo (from the **Code** app or a local path) and turns it
into a built, supervised, URL-addressable process. Builds can run on
the Deploy host, a Git-independent Apteva capsule runner, Codemagic,
or GitHub Actions.

## Surfaces

- **MCP tools** for deployments, environments, builds, releases,
  promotions, rollouts, domains, logs, retention, and health
- **REST surface** at `/api/apps/deploy/api/*` for the dashboard panel
- **Deploy panel** — list of deployments, status cards, log tail,
  build/release/stop/destroy buttons
- **Event bus** — `deploy.created`, `deploy.build.{started,
  succeeded, failed, cancelled}`, `deploy.release.{live, stopped, crashed,
  failed}`, `deploy.destroyed`

## Isolated release tests

Bind Tests 0.2.0 or newer and add `tests_gate` to the target environment's
target configuration. Pin the suite and fixture revisions returned by
`tests_release_spec`.

```json
{
  "tests_gate": {
    "suite_id": 42,
    "suite_revision": "<suite SHA-256>",
    "fixture_revision": "<fixture SHA-256>"
  }
}
```

Deploy reads the sealed build digest and asks Tests for an exact verdict. A
release request queues a missing run and returns its ID. Retry promotion after
the run passes. An interrupted, failed or mismatched verdict blocks release.
Service promotion checks the verdict again before marking the candidate live.
Use `deploy_candidate_digest` to inspect a succeeded build's verified digest.
An Environments fixture loader and independently measured candidate probe
connect the exact retained artifact to its isolated test runtime.

## Source kinds (pluggable)

| Kind     | `source_ref`                       | Status        |
|----------|------------------------------------|---------------|
| `code`   | Code app repo slug                 | Supported |
| `local`  | Absolute path on the deploy host   | Supported |

## Frameworks (pluggable)

| Framework | Build                                                  | Runtime                                  |
|-----------|--------------------------------------------------------|------------------------------------------|
| `go`      | `go build -o app . ` (CGO disabled)                    | exec the compiled binary                 |
| `node`    | `<pm> install` + `<pm> run build` (if defined)         | `<pm> run start` (override via start_cmd) |
| `bun` | Bun install/build | Bun start script |
| `static`  | (none) or `build_cmd` → `dist/`                        | separately supervised HTTP server             |
| `blank`   | optional `build_cmd`                                   | requires `start_cmd`                     |
| `android` | Gradle bundle task or `build_cmd` -> signed `.aab`       | Google Play track                        |
| `ios`     | Xcode archive/export or `build_cmd` -> `.ipa`            | TestFlight or App Store                  |
| `macos`   | Xcode archive/export or `build_cmd` -> signed `.pkg`     | TestFlight or Mac App Store              |

Auto-detected from the source tree (`go.mod` → `go`, `package.json` →
`node`, `index.html` → `static`, etc.) when `framework` is empty. The
node builder picks `<pm>` from lockfiles in priority order:
`bun.lock` / `bun.lockb` → bun, `pnpm-lock.yaml` → pnpm, `yarn.lock` → yarn,
otherwise npm.

## Mobile releases

Set `target_kind` and `framework` to `android`, `ios`, or `macos`. App targets
reuse the existing deployment -> environment -> build -> release records;
they do not create a parallel deployment model.

One universal `ios` deployment covers iPhone and iPad when the Xcode target
supports device families 1 and 2. A native Mac app uses a distinct `macos`
deployment and signed `.pkg`; it may share the App Store Connect app record
and bundle ID with iOS. Build numbers, processed builds, store versions, and
review submissions are selected by platform.

For Code app sources that refer to sibling repositories, `source_extra_json`
can assemble independently verified snapshots into one capsule:

```json
{
  "dependencies": [
    {"slug": "apteva-client-sdk", "path": "apteva-client-sdk", "snapshot_id": "<pinned Code snapshot ID>"}
  ]
}
```

The application is built from `app/`; dependencies are extracted beside it.
Thus `../apteva-client-sdk` resolves in Xcode and Gradle without a local
checkout or package-registry credentials. A dependency can also select a
`subdir`. Omitting `snapshot_id` captures the current Code snapshot at build
start. The signed capsule includes all selected repositories, and runner
contracts receive `build_subdir: app` or `APTEVA_SOURCE_BUILD_SUBDIR=app`.

For macOS, Codemagic defaults to uploading the signed `.pkg` on its macOS
runner and Deploy tracks the `MAC_OS` build in App Store Connect. An explicit
`artifact_mode: file` requires a macOS Deploy host to inspect the downloaded
package with `pkgutil` before it can be used for a local upload.

Google Play release, listing and tester observations are cached in SQLite for
five minutes, scoped by connection, package and observation configuration.
Concurrent refreshes share the same observation. Cached responses preserve
their original check time; they do not manufacture new publication evidence.
The API and panel expose observation age, stale status and the next retry time.

Completed Google Play releases and available TestFlight builds are excluded
from background polling, even when an older workflow still says `publishing`.
The worker reconciles those workflows to `completed` using persisted provider
results, preserving their configuration and evidence without opening an edit.
Failed and stopped mobile workflows are reconciled locally as well. Pending
uploads, staged rollouts and reviews continue to sync. Explicit release sync
remains available and still honors the observation cache and account cooldown.
For older Play releases whose `external_status` was overwritten by `sync_error`,
saved `availability.publication: completed` can close the workflow locally.
The release must remain live, the saved audience must match its channel when
present, and no partial rollout may be configured. The sync error, stale-check
warning, observation timestamps and cooldown remain unchanged; this is not a
new provider verification. Missing, malformed or mismatched evidence leaves
the release pending.

Google Play quota failures (HTTP 429 and quota-specific 403 responses) and HTTP
503 responses persist an account-level retry deadline. `Retry-After` seconds
and HTTP dates, plus Google `RetryInfo.retryDelay`, are honored. Exponential
backoff uses a one-minute base, a one-hour base for daily-limit failures, a
six-hour exponential cap and connection jitter. Provider-requested deadlines
can exceed that cap. Authentication and ordinary permission errors do not
activate quota backoff. Deadlines and observations survive sidecar restarts.
The specific `Daily edit creation quota exceeded` message is recognized even
when Google labels the response HTTP 403 `PERMISSION_DENIED` or `forbidden`.
This receives the daily-limit cooldown; unrelated permission errors do not.

All Deploy-managed Play edits are serialized per connection/package across
processes sharing the install's data directory, from creation through upload
and commit/cleanup. Read observations defer while cloud-managed store uploads
are active. Successful commits and adopted cloud uploads invalidate cached
observations; observations cannot repopulate an older snapshot after a commit.
Mutations and ambiguous commits are never automatically replayed. While a
refresh is paused, last-known data is explicitly stale and does not count as
new provider verification. Changes made externally through Play Console remain
subject to Google's edit invalidation rules and the observation cache window.

Android `target_config_json` supports:

```json
{
  "package_name": "com.example.app",
  "module": "app",
  "variant": "release",
  "version_strategy": "auto",
  "version_name": "1.2.3",
  "gradle_args": []
}
```

The default build runs `:app:bundleRelease`. Bind `play_store` to a
Google Play Developer connection for publishing. Deploy creates or imports
one durable upload identity per project and package name, stores its PKCS#12
payload encrypted, and signs unsigned bundles after the build. An existing
signature must match the managed certificate. AAB uploads stream from disk
and retry once after a platform-managed OAuth refresh.

iOS `target_config_json` supports:

```json
{
  "bundle_id": "com.example.app",
  "scheme": "App",
  "team_id": "TEAMID",
  "version_strategy": "auto",
  "version_name": "1.2.3",
  "app_store_app_id": "123456789"
}
```

#### Apps with extensions, a Watch app or an App Clip

Deploy reads the app's signed parts and their entitlements from the Xcode
project, or from `project.yml` when XcodeGen generates it. Signing setup then
registers a bundle ID, turns on capabilities and creates a profile for each
part, all with one certificate. It turns on push notifications, App Groups and
iCloud itself.

Apple's API cannot attach an App Group or an iCloud container to a bundle ID.
When a new profile lacks something the app asks for, setup returns
`action_required` with the exact steps for Apple's portal. Run setup again
afterwards. An app that was already set up keeps its working profiles until
the new ones are complete.

If a bundle ID comes from an `.xcconfig` file or a template, list every signed
part yourself:

```json
{
  "bundle_id": "com.example.app",
  "signed_targets": [
    {"name": "App", "bundle_id": "com.example.app", "entitlements": "App/App.entitlements"},
    {"name": "Widgets", "bundle_id": "com.example.app.widgets", "entitlements": "Widgets/Widgets.entitlements"}
  ]
}
```

These apps need the `local` or `runner` build backend. New signing setups on
other build providers are refused. After the export, Deploy checks the
signature, profile, version and entitlements of every part and lists the parts
under `signed_bundles` in the artifact manifest.

With `version_strategy: auto`, Deploy reads the bound store, reserves the next
iOS build number or Android version code in its database, snapshots it on the
build, and sends the same immutable values to every local or cloud backend.
Explicit `build_number` and `version_code` values retain the previous manual
behavior.

Bind `app_store` to an App Store Connect connection containing Issuer ID,
Key ID, and the `.p8` private key. The default build requires macOS and
Xcode and uses automatic provisioning. Release channels are `internal`
or `external` TestFlight and `production` App Store. Deploy polls App
Store processing, assigns the processed build to a TestFlight group or
App Store version, and can submit the production version for review.
When Apple rejects a version, Deploy reuses its unresolved review submission
and existing item, selects the replacement build, marks the rejected item
resolved, and resubmits idempotently.

`deploy_release_sync` refreshes a mobile release after submission. For App
Store releases it records the review submission and item states, the exact
build attached to the reviewed version, the latest processed build, and an
App Store Connect link when action is required. Apple's API does not expose
Resolution Center message text, attachments, or replies, so those details
remain provider-console actions. Google Play releases use the same sync tool
and reconcile the published version code against the selected track.

`deploy_store_sync` also refreshes the latest production release and returns
the same provider-neutral `review_outcome`. This keeps review diagnostics
visible when newer internal or TestFlight releases have displaced the
production release from the normal recent-release list. A valid provider-side
content-rights declaration satisfies legacy store documents that predate the
local declaration field; explicitly confirmed desired values still require an
exact provider match.

Use `deploy_promote` to move the same Android version code or iOS build
from a test channel to production without rebuilding. `deploy_rollout`
changes a staged Google Play production fraction; `deploy_halt` halts a
Play rollout or expires a TestFlight build.

Mobile promotion refreshes provider state and runs strict store preflight
before changing a release track. Pass `validate_only: true` to stage and
validate the exact promotion without committing it. Google Play validation
uses a temporary edit that is always deleted; the result distinguishes local
readiness, provider validation, and candidate-specific production access.

Test audiences are managed through Deploy rather than by calling store
integrations directly:

- `deploy_distribution_status` reads the current provider-backed audience.
- `deploy_distribution_update` reconciles the desired audience and saves it once
  the provider accepts it. A refused update saves nothing.
- iOS channels accept individual tester emails and safely add them to managed
  TestFlight groups. Existing tester access is not removed automatically.
- Android test tracks accept Google Group addresses and use exact replacement,
  including explicit empty-list removal. Google Play's publishing API does not
  expose the Play Console's individual email lists.
- Android release publishing applies the configured Google Groups in the same
  Play edit as the release, then verifies the committed state. Custom testing
  tracks are supported.

Desired tester identifiers and an optional non-secret install/opt-in URL are
stored in the provider-neutral store document. Provider credentials remain in
the bound integrations, and App Store Connect or Google Play remains the
provider state of record.

## Cloud build backends

Build execution is selected per environment and snapshotted onto each
build. Existing deployments default to `local`.

### Run builds through Instances

Deploy v0.35.0 supports managed capsule runners on macOS and Linux, on arm64
and amd64. Use Instances v0.21.2 or newer and a dedicated non-root SSH account.
Builds execute arbitrary project code with the account's permissions. Only
share a runner between mutually trusted projects. Install the toolchain on
the host, including Xcode for iOS. The host needs outbound HTTPS access to
GitHub releases and your Apteva public URL.

1. Bind the optional Instances dependency to the desired installation.
   In Deploy settings, set `runner_instance_grants` to a comma-separated
   list of approved pairs such as `project-a:8,project-b:12`.
2. Select `runner` as the environment's build backend. Set
   `build_backend_config_json` to `{"instance_id":8}`. Leave `runner_url`
   and `runner_token_env` unset. Set `source_base_url` if needed.
3. For an unsigned iOS check, use an Xcode project with a shared scheme and
   set `target_config_json` to `{"scheme":"RunnerSmoke","smoke_only":true}`.
   Build without releasing. The artifact includes the simulator app ZIP.
4. For signed iOS builds the default is to return an IPA. Explicitly setting
   `"artifact_mode":"store_upload"` uploads a signed Apple package during
   the build itself. Deploy requires an Apple delivery ID before recording
   the upload. Check App Store Connect before retrying an ambiguous upload.
   Use this mode for macOS packages when Deploy runs on Linux.

For a headless Mac, Deploy v0.35.1 uses an isolated keychain even when
the SSH user has no default keychain. It verifies the profile against the
team, bundle and certificate, then uses manual distribution signing for iOS.
It cleans up its profile files and temporary keychain when the build ends.

If a runner reported a missing delivery ID after a successful Apple upload,
check App Store Connect first. For a build without a release request, run
`deploy_reconcile_apple_upload` with its `build_id` while the runner still
retains the job (24 hours). Deploy requires a validated Apple build with
the same delivery UUID, app, platform, version and build number. It then
retrieves the original artifact without uploading again or assigning testers.

Deploy downloads the matching release asset on the host, verifies its
SHA-256, and starts a loopback-only process in `~/.apteva/deploy-runners/`.
It authenticates the runner through an Instances tunnel before sending
credentials. Poll and cancel operations reopen the tunnel if necessary.
The runner accepts one build at a time. Stop submitting work and let jobs
finish before revoking a grant. Removing a grant blocks future access by
that project. The installed binary and job cache remain on the host.

For releases, update the manifest and `instanceRunnerVersion`, run
`./build-runners.sh /tmp/deploy-assets`, commit `runners.sha256`, and attach
the four binaries to the matching GitHub release before updating the registry.

### Git-independent capsule runner

The `runner` backend sends a complete, signed source capsule directly to
another Deploy binary running in capsule-runner mode. It does not create,
clone, or require any Git repository. The runner verifies the capsule's
exact size and SHA-256 before extraction, uses Deploy's existing builders,
and returns a ZIP artifact over its authenticated HTTP API.

Start a runner on a macOS build host:

```bash
export APTEVA_RUNNER_TOKEN="$(openssl rand -hex 32)"
./deploy --capsule-runner \
  --listen 127.0.0.1:9075 \
  --data-dir "$HOME/.apteva/deploy-runner" \
  --concurrency 1
```

Expose it through HTTPS for a remote Deploy installation. Plain HTTP is
accepted only for a loopback runner. Configure an environment with:

```json
{
  "runner_url": "https://build-mac.example.com",
  "source_base_url": "https://apteva.example.com",
  "source_url_ttl_seconds": 7200,
  "artifact_mode": "file",
  "artifact_name": "apteva-build"
}
```

Set `build_backend` to `runner`. Configure the same secret in Deploy's
`runner_token` setting and the runner's `APTEVA_RUNNER_TOKEN` environment
variable. The Deploy sidecar may also receive `APTEVA_RUNNER_TOKEN` directly;
`runner_token_env` can select another environment-variable name. The token is
never stored in deployment or build records.

The runner accepts jobs idempotently, supports status, cancellation, logs,
and authenticated artifact retrieval, retains terminal job output for 24
hours, and marks interrupted builds failed after a runner restart. Source
capsules remain owned by Deploy and are removed when the build reaches a
terminal state.

For an unsigned iOS compile test, add `"smoke_only": true` to
`target_config_json`. Signed iOS and Android jobs receive build-only signing
material from Deploy's encrypted identity vault. Codemagic receives the same
identity revision through a secure variable group; capsule runners receive it
inside their authenticated job request. Store publishing still happens
through Deploy after it retrieves the IPA or AAB.

The vault key is stored as `.mobile-signing-vault-key` in Deploy's DataDir
with mode `0600`; backups must preserve both that file and `deploy.db`.
Normal REST and MCP status responses return certificate metadata only.
Sensitive recovery ZIP downloads require an explicit confirmed POST and are
never exposed through MCP tools.

### Provider-neutral cloud contract

All cloud adapters use `apteva.build/v1`. The contract carries the immutable
build ID, target kind, framework, build command, environment, target config,
source mode, artifact mode, artifact name, and requested store channel.
Bundle builds also carry a signed source URL, exact byte size, SHA-256, and
format. The contract is encoded as normal provider variables for Codemagic and
opt-in `workflow_dispatch` inputs for GitHub Actions.

Managed Android signing adds the provider-neutral
`apteva.mobile-signing/v1` artifact contract. A provider must return signing
evidence with the AAB. Deploy preserves that evidence while staging the file,
then independently verifies the PKCS#7 signature, the signed JAR manifest,
every payload digest, and the signer certificate fingerprint before marking
the build successful. Verification is pure Go and does not require a JDK on
the Deploy host.

Mobile bundle builds run a strict source preflight before a provider job is
created. iOS checks the project, populated AppIcon asset catalog, orientations,
bundle ID, and store version. Android checks the Gradle/manifest structure,
launcher icon, package name, and store version code. Set `"preflight":"off"`
only for workflows that intentionally perform those checks themselves.

The maintained Codemagic adapter is in `runners/codemagic/`. It contains one
`apteva-mobile-capsule` workflow for iOS and Android. Codemagic still requires a
Git-backed application, but that repository is a shared bootstrap containing
only this adapter. User application source remains in Deploy's signed capsule;
there is no per-application Git repository or workflow.

`deploy_cloud_backend_setup` (or
`POST /api/deployments/:id/cloud-backend/setup`) discovers or creates that
shared Codemagic application and writes the environment's provider config.
Provider bootstrapping is behind a separate adapter interface so another cloud
builder can implement setup without changing deployment, build, or release
records.

### Integration-backed providers

Bind Codemagic or GitHub integrations to the `cloud_build` role before using
their respective backends.

Codemagic example:

```json
{
  "app_id": "codemagic-app-id",
  "workflow_id": "apteva-mobile-capsule",
  "branch": "main",
  "instance_type": "mac_mini_m4",
  "source_mode": "bundle",
  "artifact_mode": "store_upload",
  "store_channel": "internal",
  "groups": ["ios-signing", "app-store"]
}
```

For iOS and macOS, `deploy_mobile_signing_setup` automates the provider setup that can
be automated:

1. Register or reuse the Apple Bundle ID.
2. Wait with `action_required` until the operator creates the App Store
   Connect app record for that Bundle ID.
3. Reuse an active certificate and private key from the same project and Apple
   account, or generate a new key and CSR when no compatible identity exists.
4. Create an App Store provisioning profile for this app.
5. Deliver the App Store Connect API key and certificate private key directly
   to the selected build provider's secure secret store.
6. Add the provider secret group to this environment's build configuration.

Deploy stores durable signing identities and encrypted private material in its
app database. The encryption key is a separate `0600` file in Deploy's DataDir;
backups require both. Provider setup records contain resource IDs, the provider
secret reference, the public-key fingerprint, and status. Calling setup again
is idempotent; pass `rotate: true` to create and activate a replacement before
removing the old Apple profile. Existing Apple certificates are retained because
other apps may use them.

Codemagic is the first `mobileSigningProvider` adapter. Additional build
providers implement the same secret-delivery interface while reusing the
provider-independent Apple lifecycle. The provider adapter delivers managed signing material through secure stored
secrets or masked per-build credentials. Local and capsule runners receive
the same managed identity.

Apple still requires an operator to accept agreements, create/download the
initial App Store Connect API key, and create the App Store app record. App
privacy, legal, review, and required store metadata also remain operator-owned.

Codemagic's API still requires a bootstrap application, workflow, and branch
or tag. The shared bootstrap is only an adapter host; `source_mode: bundle`
keeps the actual application Git-independent.

GitHub Actions example:

```json
{
  "owner": "acme",
  "repo": "mobile-app",
  "workflow_id": "build.yml",
  "ref": "main",
  "artifact_mode": "file",
  "artifact_name": "apteva-build",
  "artifact_file": "app-release.aab",
  "contract_inputs": true,
  "inputs": {"configuration": "release"}
}
```

`contract_inputs` is opt-in because GitHub rejects undeclared
`workflow_dispatch` inputs. A workflow using it must declare the lowercase
`apteva_*` inputs corresponding to the standard `APTEVA_*` contract variables.

`artifact_mode` defines the provider-neutral output contract:

| Mode | Contract |
|------|----------|
| `bundle` | The named ZIP artifact is unpacked as the service/static build output. |
| `file` | The named artifact is staged as one file; use for Android AAB, iOS IPA, or macOS PKG. Runner/GitHub ZIP containers are unpacked and `artifact_file` selects the output when they contain multiple files. Deploy can apply Android upload signing after retrieval. Mac package inspection requires a macOS Deploy host. |
| `store_upload` | The workflow signs and uploads iOS or macOS to App Store Connect, or Android to Google Play. Deploy adopts the result. Android requires `target_config_json.version_code`; direct Play upload also records the exact `store_channel`. |
| `none` | The workflow has no deployable output. |

The capsule runner serves authenticated artifact and log routes directly.
Codemagic reads short-lived artifact URLs from the completed build.
GitHub Actions expects a workflow artifact named `apteva-build` unless
overridden. Every workflow must declare the configured inputs and the required
`apteva_deploy_run_id` input. Use that input as its run name so concurrent
dispatches can be matched safely:

```yaml
run-name: ${{ inputs.apteva_deploy_run_id }}
on:
  workflow_dispatch:
    inputs:
      apteva_deploy_run_id:
        type: string
        required: true
```

This correlation input is required even when `contract_inputs` is false.
Discovery never selects an unrelated run by timestamp and expires after
15 minutes if the workflow does not honor this contract.
The `cloud_build_sync` worker polls providers, persists provider job
IDs/status, stages outputs, and performs a requested release only after
the build succeeds. `deploy_build_cancel` and
`POST /api/builds/:id/cancel` cancel active provider jobs.

## Store listings

Store preparation is independent from the build backend. Codemagic, GitHub
Actions, a capsule runner, or a local build produces the artifact; the App
Store Connect and Google Play adapters own listing metadata, media, compliance
readiness, submission, observation, and release.

One `mobile_store_configs` row per deployment environment stores a versioned,
provider-neutral desired document and the latest non-secret observed provider
state. Store media uses relative paths under
`/data/store-assets/<deployment>/<environment>/`; files removed from the
document are pruned when it is saved.

The common document includes localized listing text, review details, category,
a structured content-rating questionnaire, privacy declarations, release mode,
territories, pricing, rollout settings, and test-channel audiences.
Provider-only request bodies remain
available under `provider_extensions`. Images are decoded before apply and
validated against Apple display targets or Google icon, feature-graphic, and
screenshot constraints. iPad screenshot requirements are inferred from the
Xcode project, explicit Info.plist, or built IPA.

Content ratings use independent `violence_cartoon_fantasy`, `violence_realistic`,
`violence_graphic_realistic`, `sexual_content` and `sexual_content_graphic`
levels. `health_wellness` is a boolean. Apple receives each answer separately;
fantasy violence never implies realistic or graphic violence. Exact Apple
answers in `classification.age_declaration` take precedence over the generic
questionnaire. Legacy `violence: NONE` and non-graphic `sexual_content: NONE`
can safely fill absent categories with `NONE`. Other combined legacy answers
require explicit category answers or exact Apple declarations before apply.
Legacy health/wellness levels are accepted on read and converted to booleans.

Apple age-rating validation is pinned to the published OpenAPI 4.5.1 schema
in `schemas/apple-age-rating-4.5.1.json`, with its upstream JSON digest recorded.
All 13 frequency questions and 11 boolean questions have independent mapping
tests. The six optional advanced fields are `kidsAgeBand`, `ageRatingOverride`
(deprecated), `ageRatingOverrideV2`, `koreaAgeRatingOverride`,
`gracRatingClassificationNumber` and `developerAgeRatingInfoUrl`. Advanced
answers are checked for field names, types, enum values and URI syntax before
provider calls. Documented nullable values remain supported. Invalid answers
block classification apply while remaining editable in a draft. Classification
is verified only when every requested answer matches Apple's readback;
legacy frequency spellings are compared semantically. No rating is inferred
from another question, and calculated age ratings remain Apple's decision.

The workflow is:

1. `deploy_store_update` saves metadata, media references, review details,
   classification, privacy, and distribution settings.
2. Upload media through `POST /api/deployments/<id>/store-assets`.
3. `deploy_store_plan` or `deploy_store_preflight` reports blocking findings,
   including exact binary/listing version mismatches.
4. `deploy_store_apply` reconciles supported provider resources, reads them
   back, and persists normalized provider readiness.
5. `deploy_release` attaches the exact build and optionally submits it.
6. `deploy_store_sync` refreshes observed provider state.
7. `deploy_store_release_approved` releases an Apple-approved version waiting
   for manual developer release (`pending_developer_release`). Apple-held
   versions (`pending_apple_release`) are not eligible for this action.
   Sync older releases showing `approved_pending_release` to refresh Apple's
   actual state before requesting release.
   An accepted release request is recorded as `release_requested`, not `live`.
   A later sync must confirm distribution; acceptance alone does not confirm
   public availability.

Store media can be reconciled independently with `media_kinds` (for example,
`["icon"]`). With `allow_partial`, each valid media kind is committed in its
own provider transaction while missing or invalid kinds are returned in the
`blocked` result. This keeps Android Play icons, feature graphics, screenshots,
and their iOS equivalents independent without deleting unselected media.

Review demo passwords are one-shot apply inputs. Deploy sends them to Apple and
stores only that one has been configured. Apple privacy answers and Google Play
App Content declarations remain explicit human attestations because their full
questionnaires are not writable through the publishing APIs.

Google listing localizations, contact details, and other compatible selected
scopes share one validated Play edit. App details are always written as a
complete resource so a partial apply cannot erase another scope's values.
Google listings and images are read back using their native response shapes;
text is compared field-by-field and media by SHA-256. Data Safety is outside
the Play edit transaction, so its provider acknowledgement is tracked
separately. Pricing, App Content, and any provider-unavailable declarations are
reported as manual requirements rather than successful provider writes.

## Runtime targets (pluggable)

`LocalRuntime` supervises artifacts in separate process groups, including
static servers. It allocates candidate ports, verifies listener ownership on
Linux/macOS, and switches routing before retiring the previous service.
An explicit `port_hint` requires downtime; failed replacement restores the
previous release intent and schedules recovery. Stop allows five seconds for
SIGTERM before escalating the verified group to SIGKILL.

Process identity is persisted so PID/port reuse cannot authorize stopping an
unrelated service. Existing 0.24.8 processes can be adopted only when listener
ownership and launch time match their release records. Recovery restarts the
intended artifact and configuration, never the latest unpromoted build.

Local workloads share the Deploy user's filesystem and OS privileges. Only
trusted code should use this runtime; environment filtering is not OS isolation.
Container/user isolation and hard CPU/memory/disk quotas require a separate
runtime. `DockerRuntime` and `SSHRuntime` are not implemented.

### Recovery and health checks

A build promoted from staging retains its source environment. After a
supervisor restart, Deploy checks the current release and running intent,
verifies the build belongs to the deployment, and starts that artifact with
the saved production configuration. Readiness must pass before the new
release takes traffic. A newer build alone cannot change the recovery target.

After a failed boot recovery, the worker retries up to three times with
minimum delays of 5, 10 and 20 seconds. It checks every five seconds.
A stop cancels recovery. A new operator release or five minutes of stable
service clears the retry counter. The counter resets on supervisor restart.
The running intent and last failure survive in the database. Poll
`deploy_health` or `GET /api/health` for unexpected stops, paused retries
and the failure reason.

### Public domains and aliases

Deploy manages ingress for the primary domain and adds `www` for a
registrable apex such as `example.co.uk`. Subdomains such as
`api.example.co.uk` get no implicit alias. Point each alias's DNS at the
ingress server. The automatic alias feature manages routes and leaves
registrar records unchanged. If another service owns `www`, set
`disable_www` to true on the apex environment.

Merge these optional fields into the environment's `target_config_json`
using Edit config or `deploy_env_update`.

```json
{
  "domain_aliases": ["docs.example.co.uk"],
  "public_health": {
    "path": "/ready",
    "expected_codes": [200],
    "content_signature": "example-service-ready"
  }
}
```

All aliases switch to the new port before the old process retires. Deploy
checks for route drift every 15 seconds and emits `deploy.route.mismatch`
when repairing a changed target. Conflicting claims block the affected
route. Allocation checks platform ingress and skips ports that remain
routed after cleanup. If the inventory is unavailable, allocation fails
and reports the error.

Once a minute, Deploy checks each live hostname over HTTPS from the
supervisor host. The default path is `/` and any 2xx response passes.
Redirects must stay on HTTPS within the deployment's hostnames. An
explicitly expected redirect code is checked directly. Use a unique literal
signature in the first 1 MiB of the response to detect a different application
returning the same status code. Set `public_health.disabled` to true for a
private site. Ingress ownership checks still apply.

The health response includes `public_checks` with timestamps and reports
failures as `public_unhealthy`. The panel displays each affected hostname
for the selected environment. Alert subscribers can listen for
`deploy.public_health.failed` and `deploy.public_health.recovered`. Public
probe failures alone do not restart a healthy process.

## Operation contracts

Local HTTP/MCP build submission returns a pending build immediately. Observe
`deploy_status`, build events, or build detail until completion; a returned build
is not proof of success. A requested release is durable and idempotent. Local
builds have a configurable timeout (default 1,800 seconds), cancellation and
interrupted-build reporting after restart. Cloud cancellation remains queued
until the provider confirms it, including jobs discovered after cancellation.
Stop also clears queued automatic releases for that environment.

Migration 013 adds durable environment intent, immutable release configuration,
process identity, automatic release references, encrypted signing revisions and
ingress retry work. HTTP detail and `deploy_status` expose `routing.state` and
`routing.error` separately from process readiness. The panel shows the selected
environment and rejects obsolete detail/signing/store responses.

Android rotation stages an encrypted revision before changing provider secrets,
then activates it only after successful provisioning. Previous revisions remain
recoverable with the database and vault key. iOS signing resources are locked
across Deploy processes, preexisting profiles are restored, and cleanup removes
only the build's keychain from the current search list.

Downloaded and locally staged AAB/IPA metadata must match the requested binary
identifier and version. Android managed certificate/signature checks remain
mandatory. IPA identity checking is not an independent Apple code-signature or
trust-chain validator; Xcode and App Store Connect still perform those checks.
TestFlight is reported available only after Apple reports `IN_BETA_TESTING`;
assignment to a beta group alone is insufficient. Failed processing and modern
App Store states are visible, and interrupted review preparation is retried.

A build Apple is still processing is checked after 1, 2, 5, 5 and 10 minutes and
then every 15 minutes, and fails after 48 hours as `processing_timeout`. An
assigned build or a version in App Store review stays in progress. Deploy checks
it after 1, 5, 15 and 30 minutes and then hourly, returning to the start of that
schedule when Apple's answer changes or a manual release is requested.
`deploy_release_sync` checks immediately. Waiting on TestFlight ends when Apple
reports the build available or expired, or a newer release supersedes it. Only a
processed build that no group accepted within 48 hours fails, as
`testflight_assignment_timeout`.

When Apple holds an internal build at `READY_FOR_BETA_TESTING` and its group has
no testers, the release records `tester_access: no_testers` and a
`tester_warning`, and `deploy_release_sync` returns the warning. The panel shows
this as `0 · no testers`. An empty group is the likely cause, not a confirmed one.
Deploy keeps only the tester count on the release.

Artifact reads and release starts hold a retention lock. Retention also pins
requested releases and recovery artifacts; newly discovered orphan directories
receive a grace period. ZIP extraction is limited to 100,000 entries and 2 GiB
expanded data (1 GiB for runner source capsules), rejects duplicate/special files
and escaping links, and preserves confined relative runtime symlinks.

Static builds and automatically detected Bun/Node static exports generate
deterministic Brotli and gzip sidecars before pipeline tests and artifact
sealing. The static server negotiates `Accept-Encoding` quality values, preserves
the original MIME type, sets `Content-Encoding` and `Vary: Accept-Encoding`, and
uses a separate strong ETag for each representation. GET, HEAD, conditional
requests and byte ranges operate on the selected representation.

Common content-hashed JS/CSS/font/image/wasm filenames receive
`public, max-age=31536000, immutable`; HTML, `version.json` and other mutable
filenames use `no-cache` so clients revalidate. Missing asset URLs return a real
404, while navigation still supports directory indexes, custom `404.html` and
the SPA index fallback. Existing external servers selected by `start_cmd` keep
their own delivery behavior.

Hashed assets and their compressed sidecars are copied into a separate
`/data/static-assets/<deployment_id>/<environment_id>/<release_id>/` cache.
The current snapshot plus five previous snapshots are retained, with snapshots
older than 30 days pruned when a static release starts. Restarts and rollbacks
refresh their snapshot. Old tabs can load previous chunks during this retention
window even after build-artifact pruning. Only hashed assets are eligible for
fallback; old HTML and mutable files are never served. The first release after
upgrading also seeds the previously active build's assets. Artifact trees and
their attestations remain unchanged during serving and retention.

Node, Bun, and blank artifact staging remaps absolute links into the temporary
source tree to relative links within the staged artifact. Links outside the
source tree fail with their path; artifact attestation still checks every link.

Log tails read at most the last 1 MiB. Build logs rotate at 16 MiB with one backup;
runtime logs use periodic copy/truncate rotation so services can survive sidecar
restarts. This is not a hard disk quota, and copy/truncate can lose concurrent
log bytes. The panel polls logs sequentially and stops periodic polling for
terminal records or hidden tabs. Retention summaries are cached for one minute.

## Local development

```bash
cd mcp/deploy
go build .
APTEVA_PROJECT_ID=test DEPLOY_DATA_DIR=/tmp/deploy ./deploy
curl http://localhost:8080/health
```

## Tests

```bash
GOWORK=off go test ./...
GOWORK=off go test -race -tags=integration ./... -timeout=300s
bun test ui/requestGate.test.ts
(cd ui/tests && bun install && bun run typecheck && bunx playwright install chromium && bun test)
apteva test ./scenarios/            # tier 3, ~3min — real LLM
```

Tier 2 spawns the deploy sidecar, materialises a tiny Go fixture in
a temp dir, then runs the full
init→build→release→fetch→stop→destroy round-trip. Requires `go` on
PATH (the build step shells out to it).

## Storage layout

```
/data/deploy.db                                metadata
/data/builds/<build_id>/src/                   unpacked source
/data/builds/<build_id>/source.zip             active cloud-build source capsule
/data/builds/<build_id>/source-capsule.json    capsule hash and expiry
/data/builds/<build_id>/dist/                  build output
/data/builds/<build_id>/build.log              build stdout/stderr
/data/releases/<release_id>/runtime.log        runtime or store release log
/data/store-assets/<deployment>/<environment>/ listing screenshots, previews, attachments
```

## Configuration

| Key                     | Default                  | Notes                                   |
|-------------------------|--------------------------|-----------------------------------------|
| `port_range_start`      | `7100`                   | First port the supervisor may assign (skips macOS AirPlay on 5000/7000) |
| `port_range_end`        | `7999`                   | Last port the supervisor may assign     |
| `max_build_concurrency` | `2`                      | Hard cap on simultaneous builds         |
| `build_timeout_seconds` | `1800` | Local build deadline |

The `code` source kind reaches the Code app over `PlatformClient.CallApp`
(MCP `repos_export`); install-time binding to a code app fills the
`code` role declared in this app's manifest.

## Out of scope for v0.1

- Docker / container builds — `LocalRuntime` only
- Remote deploy targets — `SSHRuntime` lives in v0.2
- Build caches — every `deploy_build` is a cold build
- Resource caps (CPU/mem) — supervised process inherits the host's
  limits; add via `setrlimit` when it matters

The corrective audit and test coverage are tracked in [AUDIT_FIXES.md](AUDIT_FIXES.md).

## Generic command pipelines

Source snapshots, preparation commands, artifact tests, target-specific accounts,
integration publishers and release policies are described in
[GENERIC_PIPELINES.md](GENERIC_PIPELINES.md). The
[Steamworks configuration example](examples/steamworks-target.json) uses the
existing integration catalog tools; Deploy contains no Steam HTTP client or game
engine-specific build implementation.

### Codemagic build logs

`deploy_logs` and the build-log REST endpoint combine Deploy's local summary
with authenticated Codemagic step output, including nested script logs and
historical failed builds. A 15-second cache avoids repeated provider requests
from dashboard polling. If the provider is unavailable, the local summary is
returned with an explicit provider-log warning. Provider tokens and signed log
URLs are not included in returned logs.

## Switching mobile build providers

Deploy supports Codemagic, Bitrise and Appcircle through the same native source
capsule contract. `requires.integrations.cloud_build` declares `mode: multiple`
and compatible slugs `codemagic`, `github`, `bitrise`, `appcircle`. Bind as many
accounts as needed, then set `build_backend` and `build_backend_config_json` per
deployment environment. `connection_id` selects an exact bound account; it is
required when multiple accounts for the selected provider are bound. Builds
freeze that selection, so rebinding cannot redirect polling or cancellation.

Bitrise configuration:

```json
{"connection_id":123,"app_id":"APP_SLUG","workflow_id":"apteva-mobile-capsule","branch":"main","source_mode":"bundle","artifact_mode":"file","artifact_file":"Moonhorde.ipa"}
```

Appcircle configuration:

```json
{"connection_id":456,"profile_id":"PROFILE_UUID","configuration_id":"CONFIG_UUID","workflow_id":"WORKFLOW_UUID","branch_id":"ADAPTER_BRANCH_UUID","source_mode":"bundle","artifact_mode":"file","artifact_file":"Moonhorde.ipa"}
```

Both use the maintained [adapter repository](https://github.com/apteva/deploy-build-adapter).
Bitrise loads `bitrise.yml`; Appcircle uses the documented Git Clone → Custom
Script → Export Build Artifacts workflow in `runners/appcircle/README.md`.
Create/authorize the provider's adapter app or profile first, then
`deploy_cloud_backend_setup` validates and saves its configuration. Supply
`provider`, `connection_id`, and `build_backend_config_json`. Appcircle's updated
connector catalog must include `update_build_configuration` and `get_last_commit`.

Run `deploy_mobile_signing_setup` after changing providers. Existing managed
Apple/Android identities are reused. Bitrise receives masked per-build signing
secrets; Appcircle receives a versioned secret group attached to a dedicated
configuration, preserving unrelated settings and previous groups. Provider
metadata and public build variables never store private signing values. Apple
workers install the exact certificate and matching profile; they do not create
new identities. `artifact_mode: file` returns the signed IPA/AAB; Deploy's store
release flow uses the bound App Store Connect or Google Play account afterward.

The recipe remains in `target_config_json.pipeline`: preparation, toolchain
versions, build directory, outputs and tests are identical across providers.
Bun/Rust and pinned XcodeGen are prepared before recipe commands. XcodeGen is
also available to export commands that generate Xcode projects themselves.
Apple builds need macOS; Android supports macOS/Linux. Configure requested
Xcode/Java/etc. versions on the provider runner; mismatches fail preparation.
Declared native filenames, final-artifact tests, immutable evidence, and Deploy
attestation retain the same validation on every backend. `deploy_logs`, build
logs and deployment build-log HTTP routes include provider step output.

A real signed build and store upload still require connected provider accounts
and the platform toolchains; hermetic adapter tests do not certify those services.

### Portable Apple signing

Deploy's `app_store` integration owns Apple provisioning and publishing; build
providers receive the certificate/private key and the app-specific profile.
Setup reuses a compatible active certificate within the same project, Apple
issuer, and platform before requesting another Apple certificate. Private keys
are retained in the encrypted Deploy vault and never retrieved from Apple.
Import an existing `.p12`/`.pfx` or Deploy signing-recovery `.zip` in the signing
panel. The import endpoint accepts multipart `keystore` and optional
`store_password`, with `inspect_only=true` for a public preview. Replacing a
key requires `confirm_replace=true`. Imports verify key/certificate matching,
validity, and membership in the selected Apple account; profiles in recovery
archives are ignored and regenerated for the selected app.

Managed signing works with local, capsule runner, Codemagic, Bitrise, Appcircle,
and GitHub Actions backends. GitHub uses sealed, revision-scoped repository
secrets and requires repository Actions secrets write permission. Its adapter
workflow accepts a JSON contract rather than a long list of dispatch inputs:

```json
{"owner":"YOUR_OWNER","repo":"deploy-build-adapter","workflow_id":"apteva-mobile-capsule.yml","ref":"main","source_mode":"bundle","contract_input":"apteva_contract","artifact_mode":"file","artifact_file":"app.ipa"}
```

Use `runners/github-actions/apteva-mobile-capsule.yml` or the corresponding
workflow in the shared adapter repository. Changing `build_backend` and its
account/config does not change the Apple identity; run signing setup to prepare
it for the newly selected provider. Already-ready Bundle IDs remain immutable.

# Server integration for Instances 0.23.0

## Goal

Deploy a private app or owned executor component to a verified Apple silicon Mac through the existing native backend. Keep the parent app on its current host. Use a disposable Mac for end-to-end testing. Production placement is a separate operator decision.

## Package preparation

1. In `apps_runtime_package_types.go` extend `runtimePackagePlatform` to accept exactly `darwin-arm64` alongside the existing Linux platforms. Validate the Darwin package spec with empty ABI and system libraries, no CGO and no Linux host profiles.
2. In `apps_runtime_package_build.go` use the approved, revision-pinned sources with `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0`. Include the same approved app assets and capabilities as for Linux. Partition builds and cached packages by OS, architecture, approved inputs and revision.
3. Dispatch executable validation by target OS for built and prebuilt packages, including the final unconditional call to `runtimePackageELFRequirements` and any ELF-only archive validation. Preserve the Linux path. For Darwin, require a thin 64-bit ARM Mach-O executable, macOS target, executable text, entry point and embedded signature. See `validateMacExecutable` in Instances. Preserve Go's ad hoc signature and exact bytes. Reject other platforms, unsigned files, path collisions and Linux dependency descriptors. Retain revision checks, archive and per-file digests, registration, upload and sealing. Keep errors from `deliverRuntimePackage` bounded and sanitized.
4. Check any shared SDK manifest validators and UI platform lists for Linux-only restrictions. Use Server's existing private backend client. No public runtime routes are needed.

## Target selection and scheduling

- In `apps_runtime_automatic.go` and `apps_runtime_preflight_target.go` accept `darwin-arm64` with format `binary` and empty ABI. Keep host key, platform and ABI pinned between inspection and prepare. Offer only listed, verified targets. Reinspect before scheduling.
- Extend backend capability and inspection decoding to retain `describe.platform_capabilities["darwin-arm64"]` and `inspect-target.macos`. These override global Linux capabilities. The latter contains `os_version`, `cpu_cores`, `available_memory_mb`, `available_disk_mb`, optional `ffmpeg_path` and `ffprobe_path`, and `capabilities`. The service manager is `launchd`. Allow launchd diagnostics and display the actual failure without assuming systemd.
- Enforce exclusive placement. Before stopping anything, reject unsupported migration, snapshots, Linux host profiles, managed ingress or firewall and process limits. Omit `state_transfer` on ordinary deployments. Continue passing authenticated environment, resource policy for supported cooperative settings and the correct install, deployment, generation and project identities.
- In `apps_runtime_controller.go` use the exclusive component sequence for all Darwin placements. Prepare first, drain the old service, wait for confirmed stop, then start the new generation in standby when supported. Verify authenticated health, manifest, capabilities and status through the SSH-backed endpoint before activation and routing. On an uncertain stop, reconcile before starting another writer. For restart or rollback, issue a new deployment with the same install, target and state reference. Retain the previous package. Reconcile exited jobs after a host restart. Never reuse a retired deployment ID.

## Acceptance checks

Test Linux amd64 and arm64 regressions, macOS preflight, cross-build and verified prebuilt delivery, architecture mismatch, invalid signatures, missing tools and rejected options. On a disposable Apple silicon host verify UID isolation, system launchd, reverse SSH, log redaction, failed upgrades, rollback and data retention across restarts and removal.

For the first worker, use Media's pinned Media Executor release (0.15.1 for Media 0.17.3). Require executable FFmpeg and FFprobe paths on the worker or explicit verified configuration. The executor's automatic installer supports Linux only. Check unauthenticated rejection, standby, activation, a small render, cancellation, drain and restart. Keep the existing worker in place until the replacement passes and rollout is approved.

# Native apps on Apple silicon

Instances 0.23.0 supports registered `darwin-arm64` machines through the private native runtime backend. Managed placement also needs [Darwin support in Server](server-darwin-handoff.md). Installing Instances alone does not move an app, install a worker, change an existing Mac or grant host access.

## Prepare a machine

1. Register a macOS machine over direct SSH or the existing [reverse tunnel](macos-and-reverse-tunnels.md). For an existing machine, open **Setup** on its card.
2. Select **Run Apteva apps on this Mac (Apple silicon)**. The enrollment command grants passwordless sudo to the SSH management account. Treat that key and any tunnel credential as privileged. For an existing host, use **Check / apply setup** to save the selection. If sudo is missing, use **Show connection command** after saving, run the refreshed command locally on the Mac and retry setup.
3. Wait for successful verification. Setup checks architecture, Apple system utilities including launchctl, Perl and codesign, and discovers FFmpeg and FFprobe in `/opt/homebrew/bin`, `/usr/local/bin` and `/usr/bin`. For Media Executor, both must be installed and accessible to the service account. Other apps can run without them. Setup does not install these tools.
4. Use Server placement to select the verified machine. The Mac must be able to reach the authenticated gateway's health endpoint. The control listener binds to IPv4 loopback and goes through the existing SSH connection. No public SSH or HTTP port is required.

## Operation

Instances checks the pinned SSH identity, the hardware UUID and SSH host key digest, available memory and disk, and the platform on deployment. It verifies checksums and a thin arm64 macOS Mach-O executable. The Mac checks the code signature before launch. Ad hoc Go signatures provide integrity. Server remains responsible for source and package trust.

Each installation has a hidden, login-disabled service account. Files live under `/Library/Apteva/native/<backend-install>/inst-<app-install>`. The root-owned release tree and private data directory are separate. A system launchd job runs the executable as the service account. The environment travels over SSH stdin and is kept in an owner-only file until stop. Private logs are bounded to 1 MiB per release, with up to 100 lines per response. Inspection checks the job, PID, user, executable, listener, RSS and CPU before Server uses the authenticated control API.

Only one generation can run per install. Prepare the replacement, drain the active version, confirm stop, then start and activate the replacement. Restart and rollback use a fresh deployment ID and generation on the same machine. A job does not relaunch itself on failure or reboot. Server must reconcile and restart it. If stop cannot be confirmed, inspect the service and its remaining processes before retrying. Removal retires a stopped release and preserves the account, ownership records and data. A software rollback does not revert data migrations.

Phase 1 excludes Intel Macs, Docker on macOS, host package profiles, managed ingress and firewall changes, process limits, snapshots and cross-machine state transfer. Use self-contained executables with no Linux library requirements.

## Local integration test

On an Apple silicon development Mac with FFmpeg and FFprobe, build a trusted Media Executor 0.15.1 executable with `CGO_ENABLED=0`. From the Instances directory run `python3 runtime/test-mac-launch.py /absolute/path/to/media-executor`. This starts temporary jobs in the current user's launchd session, uses a temporary data directory and removes the jobs afterward. It exercises two generations, ownership, authentication, process inspection, activation, draining and cleanup. System-domain setup, UID provisioning, SSH and reboot recovery need separate validation on a disposable managed host.

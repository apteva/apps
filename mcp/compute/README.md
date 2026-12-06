# Compute

Compute queues short-lived shell jobs for bound Apteva apps. The project dashboard shows waiting jobs in priority order, active jobs, and recent outcomes. Select a run to see its captured output. Project editors can request cancellation from the dashboard.

## Run jobs

Install Compute with Containers 0.8.3 or later and a local Docker host. A submitting app declares `platform.apps.call` and binds Compute in `requires.apps`, then calls `compute_submit` using its authenticated SDK project context. Each app installation reads and cancels its own jobs through MCP. Scope each idempotency key to a logical submission. Retries reuse the job ID and emit one queue event.

Jobs run as a non-root user in separate, network-disabled workloads with a read-only root filesystem and writable `/tmp`. The runner image defaults to `alpine:3.23`. Operators can configure a trusted image with `/bin/sh` and `sleep`. Job paths are inside the container. `timeout_s` covers command execution, with a separate bounded provisioning step. Use `env` for non-secret inputs. Captured output is visible in the project dashboard.

An accepted cancellation can remain in `cancelling` while Containers removes the sandbox. Interrupted jobs are reconciled on the next boot. On the first upgrade from 0.1.x, unfinished jobs are marked failed so their previous host commands cannot run under the new executor. Submit fresh jobs with container paths after upgrading. Finished job history stays available.

## Verify

```sh
GOWORK=off go test -race ./...
GOWORK=off COMPUTE_DOCKER_TESTS=1 go test -v -run TestDockerEndToEnd
bun test ui/ComputePanel.test.tsx
bun run ../../scripts/build-panels.ts --app compute
```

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

## RunPod Serverless targets

Bind a project-scoped RunPod integration connection to Compute's **RunPod Serverless** role. In Compute's installation settings, set **Execution targets** to a JSON array. Use the existing queue-based endpoint ID and its Apteva connection ID. Every target requires an `allowed_apps` list. A global installation also needs an explicit `project_id` for each target.

```json
[
  {
    "project_id": "project-id",
    "name": "text-inference",
    "executor": "runpod",
    "connection_id": 41,
    "endpoint_id": "existing-queue-endpoint",
    "allowed_apps": ["media"],
    "max_in_flight": 2,
    "queue_timeout_s": 600
  }
]
```

A bound caller submits through `compute_submit`:

```json
{
  "kind": "invoke",
  "target": "text-inference",
  "input": { "prompt": "Summarize this document" },
  "idempotency_key": "summary-doc-42-v1",
  "wait_ms": 2000,
  "timeout_s": 120
}
```

`wait_ms` defaults to zero and accepts up to 5,000 ms. It controls when the call returns the job. The execution timeout accepts 5–86,400 seconds. The target's queue timeout covers waiting in Compute and waiting for a RunPod worker. `compute_get` returns the structured JSON under `job.result`. Use artifact references for results above 256 KiB. Monitor the queue at RunPod through its read-only endpoint health operation. This supports a minimum worker count of zero.

Local shell slots and RunPod target slots are independent. Changing a target affects new jobs. Existing jobs and idempotent retries keep the captured route and upstream job ID. Use a fresh key for a new invocation after changing a target. If a submission response is lost, `submission_unknown` signals that RunPod may have accepted the job. Check the provider before deciding to submit again. `outcome_unknown` means Compute could not establish the result of a known upstream job. Wait for in-flight RunPod jobs to finish before downgrading to a Compute release without RunPod support.

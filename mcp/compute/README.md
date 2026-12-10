# Compute

Compute queues short-lived shell jobs and structured invocations for bound Apteva apps. The project dashboard shows waiting jobs in priority order, active jobs, and recent outcomes. Select a run to see its captured output. Project editors can request cancellation from the dashboard when the executor supports it.

## Run jobs

Shell jobs use Containers 0.8.3 or later and a local Docker host. A submitting app declares `platform.apps.call` and binds Compute in `requires.apps`, then calls `compute_submit` using its authenticated SDK project context. Each app installation reads and cancels its own jobs through MCP. Scope each idempotency key to a logical submission. Retries reuse the job ID and emit one queue event.

Jobs run as a non-root user in separate, network-disabled workloads with a read-only root filesystem and writable `/tmp`. The runner image defaults to `alpine:3.23`. Operators can configure a trusted image with `/bin/sh` and `sleep`. Job paths are inside the container. `timeout_s` covers command execution, with a separate bounded provisioning step. Use `env` for non-secret inputs. Captured output is visible in the project dashboard.

An accepted cancellation can remain in `cancelling` while Containers removes the sandbox. Interrupted jobs are reconciled on the next boot. On the first upgrade from 0.1.x, unfinished jobs are marked failed so their previous host commands cannot run under the new executor. Submit fresh jobs with container paths after upgrading. Finished job history stays available.

## Verify

```sh
GOWORK=off go test -race ./...
GOWORK=off COMPUTE_DOCKER_TESTS=1 go test -v -run TestDockerEndToEnd
bun test ui/ComputePanel.test.tsx
bun run ../../scripts/build-panels.ts --app compute
```

## Invoke a target

In Compute's installation settings, set **Execution targets** to a JSON array. Each entry defines a target name, an executor, and an `allowed_apps` list. A global installation requires an explicit `project_id` for each target. `max_in_flight` defaults to 1 and `queue_timeout_s` defaults to 600. Job priority and capacity are shared across destinations for the same project and target name.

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

`wait_ms` defaults to zero and accepts up to 5,000 ms. When the wait ends, the caller receives the current job and can retrieve the structured JSON under `job.result` through `compute_get`. The execution timeout accepts 5–86,400 seconds. Use artifact references for results above 256 KiB.

To move a workload, replace the target's configuration and keep its name and input contract. New jobs use the updated destination. Existing jobs and idempotent retries use the stored route. Use a fresh key for a new invocation after changing a target. Shell executor slots and invocation target slots are independent.

### Private jobs

Submit with `"kind": "invoke_private"` to keep a job's input and result out of Compute's database, events, logs, and dashboard. Compute saves only the status, timing, and routing. Compute releases before 0.8.1 reject this kind without saving anything.

Adding `"private": true` to an `invoke` submission does the same, but releases before 0.8.0 ignore the flag and save the text.

- The submitting app reads the result through `compute_submit` or `compute_get` for 10 minutes after the job succeeds. Private jobs also report `result_available`. An `ok` job with `result_available: false` finished, and its result is gone.
- A restart loses everything in memory. Unsent jobs fail and sent jobs are never resent. A RunPod queue job with a saved ID keeps running. After a restart, a private job's idempotency key is refused.
- Compute holds up to 64 MiB for private jobs and refuses new ones above that. The refusal is a normal result, `{"accepted": false, "code": "private_memory_full"}`, and means that this submission created no job. Accepted invoke submissions return `accepted: true`. If an earlier attempt with the same key ended in a network error, that attempt may still arrive.
- `owner_ref`, `idempotency_key`, and `resource_class` are still saved. Keep private text out of them.

This covers Compute only. Workers and RunPod keep whatever their own configuration keeps, and RunPod queue endpoints hold inputs and results on RunPod's servers. RunPod calls also pass through Apteva Server, which can save up to 500 characters of a failed provider response in its integration usage records.

### RunPod Serverless

Bind a project-scoped RunPod integration connection to Compute's **RunPod Serverless** role. Use the existing queue-based endpoint ID and its Apteva connection ID.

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

The queue timeout covers waiting in Compute and waiting for a RunPod worker. Monitor the queue at RunPod through its read-only endpoint health operation. This supports a minimum worker count of zero. If a submission response is lost, `submission_unknown` signals that RunPod may have accepted the job. `outcome_unknown` means Compute could not establish the result of a known upstream job by its retrieval deadline. Active RunPod jobs keep their stored connection, endpoint, and upstream job ID across an upgrade.

#### RunPod direct chat

For a load-balanced RunPod endpoint serving OpenAI-compatible chat completions, set `mode` to `direct`. Use an Apteva Server build that supports validated hostname templates, install the RunPod catalog entry that declares `hostname_param` for `chat_completion`, and bind the RunPod connection. Queue-based targets may omit `mode` or set it to `queue`.

```json
[
  {
    "name": "qwen-35b-chat",
    "executor": "runpod",
    "mode": "direct",
    "connection_id": 41,
    "endpoint_id": "your-load-balanced-endpoint",
    "allowed_apps": ["llm"]
  }
]
```

LLM Gateway sends the same invocation target and non-streaming chat payload. Compute sends one chat request through the bound connection and stores the complete JSON response, including `choices` and `usage`, in `job.result`. The execution deadline covers the cold start and generation, up to 450 seconds. Direct chat can be cancelled before dispatch. If the reply is lost after dispatch, the job becomes `outcome_unknown` and Compute does not replay the request.

### Direct HTTP

Set the worker's HTTP(S) origin in `url` and its fixed invocation route in `path`. The path defaults to `/invoke`.

```json
[
  {
    "project_id": "project-id",
    "name": "text-inference",
    "executor": "http",
    "url": "https://workers.example.com",
    "path": "/v1/inference",
    "credential_ref": "inference-worker",
    "allowed_apps": ["media"]
  }
]
```

### Instances

Bind the **Instances** app role and point the target at an existing remote instance and its worker port. Exact installation routing requires Apteva 0.100.13 or later. Compute and Instances share a loopback network namespace for the tunnel. Compute opens or reuses the tunnel when it dispatches the job. If it cannot connect to the tunnel, it resolves the port once more before trying to send the request.

```json
[
  {
    "project_id": "project-id",
    "name": "text-inference",
    "executor": "instances",
    "instance_id": 91,
    "target_port": 8090,
    "path": "/v1/inference",
    "credential_ref": "inference-worker",
    "allowed_apps": ["media"]
  }
]
```

### HTTP worker contract

Both worker executors send the caller's `input` as a JSON POST and expect a terminal 2xx response with a valid JSON body. The body becomes `job.result`. Compute sends a stable invocation ID in `X-Apteva-Invocation-ID` and `Idempotency-Key`, plus the Unix deadline in milliseconds in `X-Apteva-Deadline-Ms`. Workers can use the ID for correlation or deduplication and the deadline to stop work on time.

For an optional bearer token, store the project-specific value in the secret **Worker credential references** setting, for example `{"project-id":{"inference-worker":"YOUR_TOKEN"}}`. The job stores the reference. Direct HTTP targets with credentials require HTTPS outside loopback. Compute follows no redirects.

Compute can cancel a worker job before it sends the POST. After dispatch, HTTP workers have no cancellation operation. A lost response or a restart during an active POST may leave the job in `outcome_unknown`, with no automatic replay. HTTP 202 and 5xx responses also leave the result unconfirmed. Drain in-flight invocation jobs before downgrading to a Compute version that lacks their executor.

## Managed RunPod targets

Compute can provision named queue and load-balanced direct RunPod Serverless endpoints from digest-pinned worker images. Eligibility comes from the **Managed target policy** installation setting. Configure the approved apps, bounds, and destinations per project. For example:

```json
{
  "project-id": {
    "managers": ["media"],
    "connections": [41],
    "image_prefixes": ["example/worker@"],
    "gpu_pools": ["AMPERE_16"],
    "max_targets": 1,
    "max_workers": 1,
    "direct_operations": ["chat_completion"],
    "artifact_prefixes": ["https://assets.example.com/models/"],
    "config_keys": ["MODEL_VARIANT"]
  }
}
```

The connection must be bound to Compute and allow Serverless reads and writes. The active RunPod catalog must provide v2 list, create, get, update, delete, and worker status operations. Queue operations continue to use RunPod's inference API.

A bound manager calls `compute_target_apply` with a `spec` object:

```json
{
  "spec": {
    "name": "document-render",
    "executor": "runpod",
    "connection_id": 41,
    "image": "example/worker@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
    "gpu_pool": "AMPERE_16",
    "max_workers": 1,
    "idle_timeout_s": 30,
    "timeout_s": 120,
    "allowed_apps": ["media"]
  }
}
```

Omit `mode` or set it to `queue` for the queue API. For a direct target, set `mode: "direct"` and add a `serving` object to the specification. This example uses a worker with an OpenAI-compatible chat handler:

```json
{
  "mode": "direct",
  "serving": {
    "port": 8080,
    "health_port": 8080,
    "health_path": "/health",
    "operation": "chat_completion"
  },
  "artifacts": {
    "model": {
      "url": "https://assets.example.com/models/model.gguf",
      "sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
    }
  },
  "config": { "MODEL_VARIANT": "compact" },
  "zero_idle_cost": true,
  "min_workers": 0,
  "flashboot": true
}
```

The operation must appear in the project's `direct_operations` policy and in the active RunPod catalog. Use an Apteva Server and catalog that expose validated hostname templates. Choose operations with a fixed worker route, an `endpointId` hostname parameter, and a synchronous JSON response. A managed target pins the operation. Compute forwards workload fields through the bound connection and supplies the endpoint ID. For chat, pass the usual non-streaming request. For other operations, follow their workload schema. Successful JSON is available as `job.result`. If the result is uncertain, Compute records `outcome_unknown` and returns that job on an idempotent retry. Job details include `provider_http_status` and `provider_request_id` when available.

The worker image starts its own server. RunPod receives the readiness path and ports as `HEALTH_CHECK_PATH`, `PORT`, and `PORT_HEALTH`. The latter defaults to the serving port and the path defaults to `/ping`. The optional `config` fields become environment variables and must use operator-approved non-secret keys. The optional artifacts are passed as a JSON object in `APTEVA_ARTIFACTS`. The image is responsible for retrieving artifacts and verifying their SHA-256 digests. FlashBoot is optional. RunPod's v2 management API does not expose a provider-managed model cache.

The apply call returns the target identity, requested revision, and current state. Poll `compute_target_get` with `{"target":"document-render"}` until the target is ready. It reports the deployed revision, effective scaling, running worker count, and timestamped worker states. A target can remain ready while its workers are scaled down. Status calls read the management API so they leave scaled-down workers dormant. Each managed endpoint uses zero minimum workers, one GPU per worker, and no attached persistent volumes. RunPod bills for startup, execution, and the wait before scale-down.

Use the same target name in `compute_submit`. Compute snapshots the endpoint for each accepted job. Reapplying an equivalent specification returns the existing target. For a changed revision, Compute drains accepted jobs, updates the owned endpoint, and verifies the settings and worker rollout before accepting new jobs. Changing the serving mode of an existing deployment requires a new target name. If a create response is lost, Compute searches for the recorded deployment name and verifies the configuration before attaching it. An unresolved create stays visible for reconciliation.

Call `compute_target_delete` with the target name to close admission and drain accepted jobs before deletion. Only the original managing app installation can mutate a managed target. Compute confirms deletion through a management read. Once the target reports `deleted`, an authorized app can use the same name to apply a fresh deployment. New submissions resolve to that deployment. Existing jobs keep their original deployment, and an idempotent retry still returns the original job. Operator-configured targets continue to use their existing configuration.

The optional `TestManagedRunPodLive` test uses a new database and a disposable endpoint with one maximum worker. It requires `COMPUTE_RUNPOD_LIVE=1`, a local Server at port 5280, and the environment variables `COMPUTE_RUNPOD_ADMIN_KEY_FILE`, `COMPUTE_RUNPOD_INSTALL_ID`, `COMPUTE_RUNPOD_CONNECTION_ID`, `COMPUTE_RUNPOD_PROJECT`, and `COMPUTE_RUNPOD_WORKER_IMAGE`. By default the image must be a queue worker that responds to a hello-world greeting. To test direct mode, set `COMPUTE_RUNPOD_DIRECT_OPERATION` to an installed operation for a disposable worker that serves on port 5000, responds to `/ping` for readiness, and echoes the prompt in a JSON response. The test creates a billable workload and retires it after verification.

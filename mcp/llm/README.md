# LLM Gateway

## Deploy a text worker from LLM Gateway

Bind Compute 0.8.0 or later under **Compute model workers**. In the project's Compute managed target policy, authorize the `llm` app, the integration connection, the worker image, GPU pool and serving operation. For direct RunPod chat, use a digest-pinned image that starts its own chat server and an approved `chat_completion` operation. Compute owns the RunPod credentials.

In **Deployments**, enter the target name and its Compute specification, then select **Apply deployment**. LLM gives the target to Compute with `allowed_apps: ["llm"]` and `zero_idle_cost: true`. Compute validates the project policy and worker settings. Include approved artifacts and non-secret settings in the spec if the image needs them. Status polling reads Compute's management state and leaves a dormant worker asleep.

When the requested revision is ready, select **Publish model** to create a gateway name. Use **Test → Gateway models** to send a request. To replace a deleted worker, wait for **deleted**, then apply the same target name with the original or updated settings. The existing public model continues to use that name. Compute keeps earlier jobs linked to their original deployment.

## Serve a text model through Compute

Use Apteva 0.100.13 or later. Bind the Compute installation in LLM Gateway's **Compute model workers** setting. In that installation, configure a project target named `qwen-35b-chat` and include `llm` in its `allowed_apps`. Compute owns the worker destination and credentials.

Register the public name through `llm_public_models_upsert` in the same project:

```json
{
  "name": "qwen-35b",
  "routes": [
    {
      "provider": "compute",
      "model": "qwen-35b-chat",
      "worker_model": "qwen4-35b-uncensored"
    }
  ],
  "input_modalities": ["text"]
}
```

To try an enabled public model in the dashboard, open the LLM Gateway installation that owns it. In **Test**, select **Gateway models** under **Provider**, choose the public model name, enter a prompt, and click **Run**.

Set `context_window` to the worker's configured context length. The optional `worker_model` field supplies the model ID sent to the runtime. Omit it for a dedicated worker that selects its model internally. Clients use the public name in their ordinary request:

```json
{"model":"qwen-35b","messages":[{"role":"user","content":"Hello"}],"max_tokens":64}
```

Chat Completions, non-streaming Responses, and `llm_chat_complete` share this route. The worker receives an OpenAI-compatible chat request and returns a completed chat response with `choices` and preferably `usage.prompt_tokens` and `usage.completion_tokens`. Compute's structured input and inline result each have a 256 KiB limit. Gateway reservations, policies, and settlements apply to Compute requests.

For an HTTP or Instances target serving llama.cpp, set Compute's worker path to `/v1/chat/completions`. These executor types require a Compute build with portable target support. Compute v0.3.1 supports a queue-based RunPod target whose handler accepts the chat payload and returns the completion as its output. Managed RunPod load-balancing endpoints use Compute's direct mode. Switching a target's executor preserves the client's model name.

## What is stored

Prompts, replies and provider error text are never written to the database, events or logs. A failed request records an error code and, when the provider sent one, its HTTP status. The codes are `provider_error`, `rate_limited`, `timeout`, `cancelled`, `auth_failed`, `invalid_request`, `invalid_response`, `unavailable` and `unknown`. Callers still receive the original error, except through a public model name.

Every Compute job is sent as private, so Compute keeps its prompt and reply in memory only. This needs Compute 0.8.0 or later: upgrade Compute before LLM Gateway. If an older Compute accepts a job, the gateway stops sending it prompts until the gateway restarts, but that first job has already been saved. If Compute no longer holds the reply of a finished job, the request fails with `unknown`.

While the customer is connected, the gateway retries an unreachable Compute for up to two minutes with the same key. If Compute refuses a job for lack of memory, the gateway tries the next route. If the customer disconnects or the gateway restarts, the request is closed as failed, is never sent again and is not billed. The gateway asks Compute to cancel the job, but a job that is already running may finish.

Version 0.9.0 removes error text saved by earlier versions and rewrites the database file once. Backups made before the upgrade keep the old text.

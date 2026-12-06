# LLM Gateway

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

For an HTTP or Instances target serving llama.cpp, set Compute's worker path to `/v1/chat/completions`. These executor types require a Compute build with portable target support. Compute v0.3.1 supports a queue-based RunPod target whose handler accepts the chat payload and returns the completion as its output. RunPod load-balancing endpoints serving HTTP use the HTTP executor. Switching a target's executor preserves the client's model name.

# media-studio

## Brand production profiles

Supply both `brand_id` and `production_profile` to `media_generate` to resolve a named production profile from the optionally bound Editorial app. Profiles can require an asset kind and provider, plus an approved Persona Studio identity/style. HeyGen profiles require `kind=avatar`; conflicting generic video, provider, avatar and voice requests fail before dispatch. Bind Editorial and Persona Studio to use this path. Existing unscoped calls retain their behavior. Cache reuse is namespaced by the resolved policy and identity.

## HeyGen Avatar 6 in 0.13.1

Select a supported avatar look and choose Avatar 6 or Avatar 6 Turbo. The Fast checkbox doubles the estimated cost and resets when you switch engines.

For `media_estimate` and `media_generate`, use `kind: "avatar"` with the same `options` object. Set `engine` to `heygen-avatar-6` or `heygen-avatar-6-turbo`. Set `service_tier` to `fast` to opt in, or omit it for standard billing. The default resolution is `1080p`. A 60-second Fast estimate for Avatar 6 uses these options.

```json
{"engine": "heygen-avatar-6", "service_tier": "fast", "estimated_duration_seconds": 60}
```

[HeyGen API pricing](https://help.heygen.com/en/articles/10060327-heygen-api-pricing-credits-explained) is prorated by output duration. Media Studio estimates the duration from the script when you omit `estimated_duration_seconds`.

| Engine | 1080p standard / Fast | 2K standard / Fast |
| --- | --- | --- |
| Avatar 6 | $6 / $12 per minute | $8.70 / $17.40 per minute |
| Avatar 6 Turbo | $3 / $6 per minute | $5.25 / $10.50 per minute |

## Music in 0.13.0

Install the music integrations from Apteva Integrations 0.63.0 and bind one or more connections to `music_provider`. Existing single ElevenLabs bindings continue to work. Suno requires a server with the bound music MCP adapter and an authorized Suno connection. The server update also supports large Lyria audio responses.

Use `media_models` with `{"kind":"music"}` and pass a returned model ID to `media_generate`. The Music tab uses this same path. A request for an unavailable provider fails before submission. Omit the model to use the configured default connection. Generation and plan creation can use provider credits.

```json
{
  "kind": "music",
  "model": "mureka:mureka-9.6",
  "prompt": "Original instrumental score",
  "duration": 120,
  "options": {"instrumental": true},
  "cache_key": "project-score-v1"
}
```

- **Eleven Music** defaults to `elevenlabs:music_v2_5`. For editable plans, use `options.create_plan` and optionally `source_composition_plan`. Review the returned plan and pass it as `options.composition_plan` with the same model. A finished plan supplies its own timing and accepts an optional seed. Existing section plans select `music_v1` when no model is supplied. Prompt duration ranges from 3 to 600 seconds.
- **Mureka** uses `mureka:mureka-9.6`. Provide `options.lyrics` for vocals or choose instrumental. Request one track, with duration omitted or 120–300 seconds. The worker polls the original song or instrumental task.
- **Lyria** uses `gemini:lyria-4`. Duration guides the prompt. Set `options.source_audio` to an instrumental Storage reference like `storage:23`, or use `options.edit_generation_id` for an earlier track in the same project and connection. Edit requests reuse signed turns stored privately with each generation and incur a new request. Each saved edit retains its own conversation history. MP3 is the default and `options.output_format` accepts `wav`.
- **Suno** discovers compatible generation tools, model choices and status tools after OAuth. Use the ID from the model list. `suno:auto` uses the provider default when no model list is advertised. The connector must expose a supported schema and return structured audio, an audio URL, or a job identifier. If the result is ambiguous, check the Suno library before resubmitting.

When the response includes `_meta.job_id`, call `media_job_get` with that ID until the job completes or fails. Keep the same cache key for retries of one request and use a new key for changed inputs. Retrieve the result through `media_get` or `media_history`. Bind Storage for durable exports. The default folder is `/.generated/music/`.

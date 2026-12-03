# API Gateway 0.17.0: OpenAPI specs and restricted API keys (revised proposal)

This is the proposal as built. It folds in the review of the first draft.
First user: Flexylead (staging `api.test.flexylead.com`, then production).

## Goals

1. Partners can fetch an accurate OpenAPI document for the API version a
   stage actually serves.
2. Owners can hand out API keys that only do what the partner needs.
3. API keys sent as `Authorization: Bearer` work on mixed policies.

## Changes from the first draft

| First draft | Revised | Why |
|---|---|---|
| OpenAPI settings on the stage | Settings and document live on the API and are copied into each configuration; `api_config_create` can override them | Stages point at immutable configurations; the spec has to move with promote and rollback, like the routes |
| `allowed_routes` as route ids | Route patterns (`"GET /orders/:id"` or `"/orders"`) | Route ids change between configurations; patterns survive promote |
| IP allowlist from `X-Forwarded-For` | Only the platform-signed client IP (`sdk.ClientIPFromRequest`); no signed address means refused | Forwarded headers can be forged by the caller |
| No stage limit | `allowed_stages` | A staging key must not work on production when both share the API |
| Document mode rewrites security | The owner's `security`, `x-required-scopes` and `info.version` are kept; the gateway fills gaps and warns on mismatch | The owner's document is the contract |
| Generic 403 | Body `{"error","code"}` with `stage_not_allowed`, `ip_not_allowed`, `method_not_allowed`, `route_not_allowed`; log shows `[code]` | Partners and support need to tell refusals apart |
| Audit table for key changes | App log line `api key updated` with fields and optional `actor` | No new tables without a reader |
| Key update leaves streams open | `api_key_update` closes the key's WebSockets/SSE (4005 "credential changed") and drops its tickets | Open connections must not outlive a narrowed key |

## OpenAPI

- `openapi`: `mode` (`off` default, `generated`, `document`), `visibility`
  (`public` default, `authenticated`), `path` (`/openapi.json`), `title`,
  `description`, `version`, `base_path`.
- `generated`: OpenAPI 3.1 from enabled routes, with per-route `summary`,
  `description`, `tags`, `operation_id`, `deprecated`, `request_schema`,
  `response_schema`, and security/scopes from the effective auth policy.
- `document`: owner-supplied 3.1 document (max 2 MiB, shape-checked).
- Served with GET/HEAD, ETag/304, `Cache-Control: max-age=60`, CORS as
  the API; logged as target kind `openapi`.
- `info.x-apteva-configuration-id` and `info.x-apteva-stage` identify what
  is served; `servers` is the stage hostname or the platform proxy path.
- `api_openapi_get` renders for the live API, a stage or a configuration,
  with warnings. `api_config_create` returns `openapi_warnings`.

## Restricted keys

- Limits: `allowed_stages`, `allowed_cidrs`, `read_only`,
  `allowed_methods`, `allowed_routes` (64 entries max each). Checked in
  that order, before scopes, for header keys, Bearer keys and WebSocket
  tickets.
- Templates (`api_key_template_save/list/delete`): scopes, claims,
  limits, `ttl_seconds`, `usage_plan_id`. Copied onto the key at create or
  update; later template changes do not touch existing keys.
- `api_key_update`: name, scopes, claims, metadata, expiry, limits,
  template.

## Bearer fix

On `any_of` policies that accept API keys, `Bearer aptv_api_...` is checked
as an API key. Bearer plus `X-API-Key` together is a 400.

## Out of scope

YAML output, full OpenAPI schema validation, per-key quotas beyond usage
plans, a developer portal UI, and stage-level OpenAPI overrides.

## Compatibility

Migration 009 adds columns with "off" defaults. Existing APIs serve no spec
and existing keys have no limits until changed. The one behaviour change is
the Bearer fix: a `Bearer aptv_api_...` on an `any_of` policy that used to
fail with 401 now authenticates as the key.

## Rollout

1. Release 0.17.0; upgrade dev and check.
2. Flexylead staging: generated spec on `api.test.flexylead.com`, a
   read-only partner key from a template.
3. Flexylead production after sign-off.

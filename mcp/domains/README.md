# Domains

DNS, domain inventory, and registration through Porkbun or Spaceship for Apteva projects. See [the release notes](RELEASE_NOTES.md) for release requirements.

- Domains are pinned to a connection or explicitly unmanaged. `domain_update` changes the pin and clears notes. Unknown domains retain default-provider compatibility for existing inter-app callers; a failed inventory read never falls back to a default.
- `domain_records_set` supports `mode:create` (append), `mode:ensure` (preserve an existing value, including TTL), and `mode:upsert` (the compatibility default). `record_id` targets exactly one record. UI mutations include optimistic connection/record snapshots.
- `domain_records_list` returns provider capabilities. Unsupported write types remain readable, with exact deletion available where the adapter can preserve the provider's identity. Internationalized input must already be ASCII/Punycode.
- For Namecheap zones whose response omits mail routing, supply the current `namecheap_email_type`: `MX` (custom), `MXE`, `FWD` (forwarding), or `OX` (Private Email). The panel requires this selection when needed. Whole-zone writes preserve that choice and CAA fields.
- Registration requires `domain_registration_prepare`, review of the returned quote and explicit purchase confirmation, then `domain_register`. `domain_registration_status` inspects pending intents, cancels unsubmitted ones, or reads registrar ownership (`owned: true/false`). Resume uncertain purchases only with the original token; no automatic fresh purchase follows a timeout.
- OVHcloud (`ovhcloud`) and Gandi (`gandi`) connections manage DNS only. OVH records are edited by id, and every change ends with `zone_refresh`; a failed refresh is returned as an error because the change is saved but not live. Gandi LiveDNS stores RRsets, so record IDs are derived from the value, edits rewrite the whole name/type set, and TTL (300–2592000) applies to every value in it.
- `domain_dns_recovery` lists interrupted Spaceship replacements and can reconcile one by reading provider state. Unresolved recoveries block further DNS mutations for the domain. `domain_sync` refreshes Porkbun registration expiry.

## Checks

```sh
GOWORK=off go test -race -cover ./...
GOWORK=off go vet ./...
bun install --frozen-lockfile
bun run typecheck
bun run build
bun run test:ui
```

`bun run build` rebuilds only this app's panel. Browser tests use headless Chrome and mock all app/provider requests. The Go tests use a temporary SQLite database and stub providers.

## Spaceship purchases

Bind a Spaceship connection to `registrar_provider` (or the default DNS role). Grant `domains:read`, `domains:billing`, `contacts:read`, and `asyncoperations:read`. Use `save_contact` in the integration to create a contact, or obtain existing contact IDs from `get_domain_info`. Restricted TLDs can require contact attributes, supplied through the existing integration contact-attribute tools.

The purchase flow is `domain_registration_prepare` followed by explicit confirmation and `domain_register`. Preparation accepts `contacts` (registrant required; missing admin, tech and billing default to it; attribute IDs optional), `years` (1–10), renewal/privacy settings, and `accept_account_rate:true`. The UI can use one existing contact ID for all roles, with optional attribute IDs.

Spaceship's documented registration endpoint bills the account's current rates. It has **no dry run, standard-domain price quote, maximum-price field, or documented idempotency key**. The confirmation therefore displays account-rate consent rather than a fabricated quote. Premium registrations are rejected. Check current pricing in Spaceship before confirming.

A `202` response means accepted, not registered. The app stores the exact approved request and async operation ID in SQLite. `domain_register` on a submitted token or `domain_registration_status` polls the stored operation; it never sends the registration POST again. Only successful operation status and matching account ownership add the domain to inventory. Failed operations remain in the audit record.

A reply of 400, 401, 403, 404, 422 or 429 marks the purchase `failed`, saves the HTTP status and Spaceship's reason, and allows a new prepare and confirmation (after a wait for 429). A timeout, platform or transport error, 409, 5xx, or a 202 without an operation ID leaves an `unknown` outcome and blocks another purchase. `domain_registration_resolve` closes an unknown or interrupted order as failed. It checks ownership first, requires confirmation that the submission created no order or charge, and records who closed it and when. If the account already owns the domain, it also requires the separate order that bought it.

Deploy the paired Spaceship catalog and integration executor change **before** enabling purchases. That update preserves `spaceship-async-operationid` as `operation_id` in the JSON result of empty HTTP 202 responses, without forwarding unrelated headers. Migration 006 retains the existing purchase history and adds immutable request options, billing mode, and operation ID.

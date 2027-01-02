# Billing release notes

## 0.18.0

- Manual payment and refund dialogs reuse a transaction ID on retry.
  Overpayments require credit confirmation. Fractional cents are rejected.
- Invoice previews use the submitted unit cents and tax basis points.
  New invoices display and apply the configured tax rate when left blank.
- Calendar due dates remain unchanged across time zones and become overdue
  on the next UTC day. Exact timestamp deadlines retain their time.
- The invoice panel shows per-currency summaries, open balances and overdue
  indicators. Search includes customer names. Both lists use server pagination,
  debounced search, and a single-column detail view in narrow panels.
- Keyboard controls, native modal focus, and retry actions improve navigation.
- Migration 013 indexes the due-date sort. Successful writes and nearby
  change events share a refresh.

## 0.17.0

- The Revenue widget can be set to quarter width (`supported_sizes:
  [quarter, half, full]`; the default stays half, so existing layouts do not
  change). At quarter width it shows revenue this month in compact money,
  its change against last month, a small line of net revenue per month over
  the Period setting, and a red dot when invoices are overdue. The tile links
  to the Billing page on a project's Home.
- On All projects the quarter tile shows the total across projects in the
  currency `/stats` picks, with no project or currency select; those stay in
  the half and full layouts. Three-quarter keeps the half layout, as before.
- Loading shows a skeleton of the tile's height; a failed refresh keeps the
  last number and shows a retry icon. No Go, route or migration changes.

## 0.16.0

- Offer event history for `payment.recorded` and `invoice.refunded`
  (app-sdk v0.125.0, `history: true`). A reader such as Analytics pages
  through a project's past payments and refunds, oldest first, with the same
  event ids (`payment:<id>`) as live delivery, dated by `received_at`.
  Payloads are built with the live payload builder: payment fields as
  recorded, invoice fields as the invoice is now. `invoice.paid` offers no
  history.
- Deliver ledger events through the app-sdk event outbox (app-sdk v0.127.0):
  added in the writing transaction, published with `PublishAppEvent` and
  their event id, retried with backoff, in order per invoice. On first start
  the rows of `billing_outbox` move to the SDK outbox with their delivery
  state; sent events are never sent again. The reconcile worker no longer
  delivers events.
- Migration 012 rewrites every `payments.received_at` to RFC3339 UTC, and the
  matching `received_at` in queued payment events. Payments stored as
  `2025-12-12 07:15:44.703+00` were missing from the Revenue widget's monthly
  totals; they are now counted.
- Requires Apteva 0.100.36 or later (`min_apteva_version`): older servers
  reject the `history` manifest field.

## 0.15.0

- Add a `revenue` dashboard widget (`dashboard.home`, project and All
  projects Home). It shows revenue this month against last month, revenue
  over the last 6, 12 or 24 months against the previous period, outstanding
  and overdue balances on open invoices, and a chart of net revenue per
  month. Revenue is payments received net of refunds, bucketed by UTC month,
  one currency at a time with a currency switch when a project bills in
  several.
- On All projects the widget adds up every project the platform lists for
  the signed-in viewer, with a project filter and revenue by project
  (coloured with the project's colour when the dashboard supplies it).
  Delegated application users get 403; a project outside the list gets 403.
- New read-only HTTP route `GET /stats?months=6|12|24[&currency=][&scope=global][&project_id=]`.
  No new tools, permissions or migrations.

## 0.14.0

- Mark the 11 tools that never write with the MCP `readOnlyHint`, so the
  platform can run them across every project an agent's grant allows
  (`project_id: "*"`). `invoices_render_pdf`, provider session tools and every
  create, update, void, refund, send or collect tool stay unmarked.
- Pass `_project_id` on catalog price and product lookups. A global Billing
  install previously sent none, so `price_id` line items failed with catalog's
  "project_id required".
- Point `runtime.source.ref` at `billing/v0.14.0`. It had stayed on
  `billing/v0.13.0`, so source installs of 0.13.1 and 0.13.2 built 0.13.0
  code; this release ships their changes too.
- Read `payment_methods_list` from the read pool. No new tools, arguments or
  database migrations.

## 0.13.2

- Return Storage’s signed invoice PDF URL and expiry instead of constructing an
  authenticated relative path. Preserve Storage’s URL and project routing.
- Upload new invoice PDFs privately through the existing `invoices_render_pdf`
  tool; the linked Storage install supplies the signed-link TTL.
- Preserve PDF bytes when upload fails and distinguish a missing Storage
  binding from other failures. If signing fails after upload, retain the saved
  file ID and report `shareable=false` so callers can retry `files_get_url`.
- Clarify linking, expiry, partial failures, and authenticated direct PDF routes.
- Correct the startup version log and pin app-sdk v0.95.0. No new tools or
  database migrations.

Validation: race-enabled Tier 1 tests, real Billing/Storage integration tests
(including missing, tampered, and expired signatures), go vet, and two live-agent
Tier 3 scenarios covering signed delivery and missing bindings, three runs each,
plus three customer-search regression runs. All checks use the clean release
checkout and published SDK modules without the workspace overlay.

## 0.13.1

- Improve the existing `customers_search` tool with exact-match ranking,
  literal phrase matching, and labelled broader token candidates when no phrase
  matches. Preserve project isolation, deleted-customer filtering, and pagination.
- Add optional `include_context=true` for invoice totals and balances by currency,
  invoice status counts, and recent payments in the same call. Context pages are
  capped at 20 customers; broader candidates require identity confirmation.
- Clarify customer-first account reviews and invoice text-search semantics.
  Make integer-cent units explicit to prevent incorrect currency amounts.
- Pin app-sdk v0.93.0. No new tools or database migrations.

Validated with the complete Tier 1 suite using the published SDK without the
workspace overlay, plus three live-agent OpenCode Go scenario runs. Each review
used exactly two customer searches, no invoice/context follow-up calls, and no
billing writes; amounts and candidate identity were checked.

## 0.13.0

- Recover ambiguous Stripe operations with durable idempotent requests, a verified
  webhook inbox, invoice payment coordination, and a transactional event outbox.
- Record immutable provider amounts, overpayment credits, allocated refunds,
  monotonic statuses, and explicit collection holds after commercial refunds.
- Enforce saved-method ownership, preserve detached-method tombstones, snapshot
  issued identities, and allocate invoice numbers through transactional sequences.
- Correct currency precedence, historical settlement dates, validation, lifecycle
  guards, mixed-currency totals, draft metadata retention, and global install scope.
- Add paginated server search/history, stale-response protection, install-aware
  actions, refund status display, and bounded PDF pagination.
- Split backend/UI modules, use read pools and indexed timestamps, and reduce
  repeated catalog calls and event refreshes.

Requires app-sdk v0.75.0 (pinned) and Apteva server v0.27.4 or newer.
Migration 011 flags duplicate emails without merging financial histories; existing
issued snapshots preserve the current identity with migration provenance. Unknown
legacy provider outcomes need review. Consumers must deduplicate event_id and use
payment.recorded for individual payments; invoice.paid is a settlement transition.

Validated with unit, race, local-sidecar integration, SDK migration, Stripe HTTP
contract, component, type-check, PDF layout, and 10,000-invoice benchmark checks.
No live Stripe transactions were used. PDF fonts remain CP-1252; HTML print is
available for other scripts. This release does not add a credit-note system.

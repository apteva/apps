# Billing (v0.18.0)

Customers, invoices, and payments for Apteva agents and human teams.

## Billing panel

The Invoices tab shows net receipts and the paid invoice count for the current
UTC month, plus current outstanding and overdue balances. Choose a currency
when more than one has activity. Filters affect the list only. Date-only
deadlines include the whole UTC day. Timestamp deadlines retain their instant.

A blank tax rate on a new invoice uses the configured default. Enter 0 for
an explicit zero rate. Unit prices and percentages accept two decimal places.

Record payment and Record refund enter completed transactions in the ledger.
Neither action moves funds. Retry a failed submission in the same dialog to
reuse its transaction ID. If you closed the dialog after losing the connection,
check the ledger before starting another transaction. API and MCP clients
should supply a unique `external_id` per transaction and reuse the same
method and ID on retry. Requests without an ID remain independent entries.

## Current capabilities

- **Customers** with billing address, tax IDs, soft-delete + merge.
- **Customer account lookup** through the existing `customers_search` tool:
  exact name/email matches rank first; unmatched multiword queries return
  labelled token candidates. `include_context=true` includes balances and
  recent payments in the same response, capped at 20 customers per page.
- **Invoices** with line items and an explicit lifecycle
  (draft → open → paid / void / uncollectible). The invoice issuer remains
  local; Stripe can process its outstanding balance through Checkout. An
  optional `accounting_date` records the invoice's posting date independently
  from its creation, finalization, due, and payment timestamps.
- **Payments and refunds** for Stripe, wire, cash, check, and other methods,
  with provider-ID idempotency, historical `received_at` support, authoritative
  invoice `paid_at`, overpayment credits, and explicit collection holds after refunds.
- **Automatic invoice collection** through a reusable saved payment method,
  with caller-stable idempotency, durable attempts, and webhook reconciliation.
- **Append-only audit log** per invoice for status transitions.
- **Stripe Checkout payment links** reconciled against persisted expected
  amount/currency/session records before invoice state changes. All Stripe
  calls use the bound integration; the platform owns webhook registration,
  encrypted signing-secret storage, and signature verification.
- **Reusable payment methods** through provider-hosted setup sessions.
- **PDF + print view** at `GET /invoices/{id}/pdf` (server-rendered
  via gofpdf — Helvetica, A4, no font embedding) and
  `GET /invoices/{id}/print` (self-contained HTML for browser-driven
  Save-as-PDF). Agents call `invoices_render_pdf` to get bytes back
  as base64, or with `save_to_storage=true` to push the file into
  the linked Storage app via cross-app SDK calls. New files are private;
  the response includes an expiring signed `url` and `expires_at`. Check
  `saved` / `shareable`; upload failures preserve the PDF bytes for delivery.
- **REST surface** at `/api/apps/billing/*` for the dashboard panel.
- **Billing panel** (React + Tailwind) at `slot: project.page`,
  plus inline `invoice-card` and `customer-card` components for
  chat attachments.
- **Two install scopes**:
  - `project` — one install per Apteva project, physical isolation.
  - `global` — one install across all projects, isolation by
    `project_id` partition column.

## Deferred

- Subscriptions / recurring billing.
- Stripe Tax / Avalara.
- Multi-currency on a single invoice.
- Quotes.
- Reporting (MRR / ARR / aging).

## Local development

```bash
cd mcp/billing
go build .
APTEVA_PROJECT_ID=test ./billing     # smoke run; binds to :8080
curl http://localhost:8080/health
```

See `migrations/001_init.sql` for the full schema and `tool_schema.go` for the tool surface.

## Tests

Three tiers, like the other apps. Tier 1 runs on every commit; tier 2
on pre-merge CI; tier 3 nightly + before a release.

```bash
go test ./...                       # tier 1, ~330ms — pure + DB ops, in-process
go test -tags integration ./...     # tier 2, ~2s — real binary, real HTTP
apteva test ./scenarios/            # tier 3, ~3min — live agent + LLM
```

The suite includes unit, real-sidecar integration, and live-agent scenarios.

## Integrity and recovery

Stripe create requests are persisted before dispatch with an immutable request and a
namespaced provider idempotency key. Only one provider payment operation can hold an
invoice at a time. A timeout remains unresolved until reconciliation; it does not
mean the charge failed. A worker retries unsent claims, known provider operations,
verified webhook inbox entries, and event deliveries every 30 seconds. Unknown
operations older than 23 hours require review instead of a fresh charge. Inspect
`billing_reconciliation_status` for pending operations and delivery counts.

Use the same caller key and parameters when retrying collection, payment sessions,
or refunds. Refund requests reserve the source payment's remaining refundable
balance. Refunds hold collection by default; use `reopen_invoice=true` only when
the refunded amount should remain owed. A later commercial refund keeps the hold,
even if an older reopen event is replayed. `invoices_resume_collection` explicitly
releases a hold; `invoices_cancel_payment` verifies and cancels an active provider
object; `invoices_delete` deletes an unissued draft.

Invoice finalization captures issuer, customer, and document fields for PDF/print.
Zero-total documents settle immediately; negative-total documents require a separate
credit adjustment. Tax treatment is explicit (`standard`, `exempt`, or
`reverse_charge`); nonstandard treatments require zero tax at finalization. Currency
precedence is explicit input, consistent catalog currency, customer preference,
then installation default. Catalog conflicts are rejected. Totals use `by_currency`;
legacy scalar totals are only present for a single currency.

Customer/invoice/payment searches accept `limit` and `offset`, with `has_more`.
Invoice search runs on the server. `invoices_history` and `GET /invoices/:id/history`
page through payments, audit entries, and refund requests, each with its own
continuation flag. Offset pages are stable for an unchanged result set; concurrent
inserts can shift later pages.

Ledger events are added to the app-sdk event outbox, in the transaction that writes
the ledger, with stable `event_id` values. The SDK delivers them with retries and
backoff; events about one invoice keep their order.
`payment.recorded` and `invoice.refunded` describe money movements; `invoice.paid`
is a settlement transition. Delivery is acknowledged and at least once: downstream
consumers must deduplicate `event_id`. Customer notifications remain ordinary SDK
notifications. Independent reads use the SDK read pool; catalog lookups are
memoized per request, UI catalog requests expire after 30 seconds, and event-driven
refreshes coalesce over 150 ms.

Payment events are published with their `event_id` as the platform event id.
`payment.recorded` and `invoice.refunded` also offer event history (`history: true`):
a subscriber holding `platform.events.history` can page through every past payment
of a project, oldest first, with the same `event_id` and payload as live delivery.
Payloads are built from the tables by the live path's builder: payment fields as
recorded, invoice fields as the invoice is now. `RecordedAt` is the
payment's `received_at`. Payments with no invoice are left out. `invoice.paid` has
no history.

## Upgrade and verification notes

On first start, 0.16.0 moves the rows of its own `billing_outbox` table into the
SDK outbox (`_apteva_outbox`) with their ids and delivery state: undelivered events
are still sent, delivered ones never again. `billing_outbox` is then empty and
unused; it stays so an older version still finds it. The reconcile worker no longer
delivers events. `billing_reconciliation_status` reports `pending_events` and
`refused_events` for the whole app.

Migration 012 rewrites `payments.received_at` to RFC3339 UTC. Older versions stored
some values as `2025-12-12 07:15:44.703+00` or with a space and no offset; SQLite
could not read the first form, so `/stats` left those payments out. The copies of
`received_at` inside queued payment events are brought in line; event ids and other
fields are unchanged.

Migration 011 flags duplicate normalized emails using `email_conflict` and
`metadata.billing_email_conflict`. It preserves customer IDs and financial history;
resolve these identities deliberately. Pending pre-upgrade payment paths acquire
legacy locks until reconciliation. Existing issued invoices receive snapshots
marked `migration-current-identity`: prior names/addresses already overwritten
cannot be reconstructed from the current database.

Billing v0.13.0 pins app-sdk v0.75.0, which makes schema changes and their
receipts atomic, including legacy transaction-wrapped migrations. It requires
Apteva server v0.27.4 or newer for the Stripe refund/cancellation/recovery catalog
contracts. Release notes describe the schema and event-consumer compatibility
changes.

Additional checks:

```sh
go test -race ./...
go vet ./...
go test -run '^$' -bench BenchmarkInvoiceSearch10000 -benchmem
cd tests/browser
bun install --frozen-lockfile
bun test panel.test.tsx
```

Component tests use reversed network responses and mocked API requests. The local
sidecar and Stripe executor contract tests do not create live Stripe transactions.
PDF pagination covers 80 line items; built-in Helvetica remains limited to CP-1252.
Use the HTML print surface for names requiring other scripts. Catalog price-picker
coverage remains bounded by the Catalog app's existing list/detail API limits.

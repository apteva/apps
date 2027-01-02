# Bills (v0.6.0)

Vendors, bills, and bill payments for Apteva agents and human teams.
The accounts-payable mirror of the `billing` app — money OUT instead
of money in.

## What's in v0.6.0

- The dashboard shows balances in each original currency. Due this week
  covers today through Sunday in UTC. Paid this month uses payment dates
  and subtracts refunds and reversals. Invoice trends use invoice dates.
  Combined charts use indicative May 2026 rates and appear only when
  all currencies have a rate. No exchange rate changes the ledger.
- Sort the bill list by invoice, vendor, due date, balance or status.
  Balance sorting groups currencies first. Bulk approval handles received
  bills, and scheduling handles approved bills. Both act on checked rows
  on the current page. Each bill is submitted separately. Failed rows
  remain selected for review. These actions do not initiate bank transfers.
- Credits reduce the outstanding amount without counting as payments.
  Payment amounts must be positive integers in minor units. Omitting the
  amount from a paid upload records the full total. W-9 enforcement also
  applies to paid uploads. Duplicate invoice numbers for the same vendor
  are checked after upload, before bill creation. The file remains in Storage.
- Vendor context exposes `lifetime.by_currency`. Scalar amounts are omitted
  for mixed-currency vendors. Bill detail includes `adjustments`.
  `GET /bills/{id}/payments` accepts a nonnegative `offset` in 100-row pages.
- Migration 005 replaces the invoice sort index and adds expression indexes
  for money event history. It does not rewrite existing bills or payments.

## What's in v0.5.0

Event history for the two money topics, so a reader such as Analytics can
fill in what happened before it subscribed, and money events moved to the
app-sdk event outbox. Requires Apteva 0.100.36 or later.

- **`bill.payment_recorded` and `bill.adjusted` are marked `history: true`.**
  Bills implements `EventHistory`. Payments come from positive
  `bill_payments` rows, recorded at `sent_at`, with ID `bill-payment:<id>`.
  Adjustments come from `bill_adjustments`, recorded when the adjustment was
  recorded, with ID `bill-adjustment:<id>`. Refunds and reversals appear only
  as `bill.adjusted`. `bill.paid` has no history.
- **Same IDs and payloads as live events.** Payloads are built with the code
  the live path uses: payment and adjustment fields as recorded, the bill
  snapshot as the bill is now.
- **Paging.** A (time, id) cursor, `since` inclusive, `until` exclusive, at
  most 500 events a page. Stored times in different formats (RFC3339, plain
  dates, SQLite timestamps) sort correctly.
- **The SDK outbox delivers money events.** They are added to the app-sdk
  event outbox in the transaction that records the money. The SDK publishes
  them with `PublishAppEvent` and their event IDs, in the background, retries
  with backoff, and keeps a bill's events in order. The `bills-outbox` worker
  is gone. On first start the rows of `bills_outbox` move to the SDK outbox
  with their delivery state; the table then stays empty.
- **`POST /payments/republish` is removed.** Event history replaces it.

## What's in v0.4.0

Money events are now complete and reliable enough for a consumer such as
Analytics to build spending from events alone.

- **Payment fields.** `bill.payment_recorded` and `bill.paid` carry the
  payment itself, named like Billing's `payment.recorded`: `event_id`,
  `payment_id`, `payment_amount_cents`, `payment_method`,
  `payment_currency` and `sent_at`, next to the bill snapshot.
  `bill.paid` is sent only by the payment that settles the bill.
- **Refunds and reversals.** `bill.adjusted` carries `adjustment_id`,
  `adjustment_kind`, `adjustment_amount_minor` and `adjustment_reason`.
  Refunds and reversals also carry their negative payment
  (`payment_amount_cents` < 0); credits carry no cash fields. Their
  `sent_at` is when the adjustment was recorded.
- **Bills created already paid** (the create tool, `POST /bills` and
  create-from-file) now send `bill.added` and `bill.payment_recorded`,
  plus `bill.paid` only when the payment covers the bill. The bill and its
  payment are written in one transaction.
- **Outbox.** Money events are written to `bills_outbox` in the
  transaction that records the money and delivered with acknowledgment,
  right away and by the `bills-outbox` worker every 30s until they
  succeed. Event IDs are stable (`bill-payment:<id>`,
  `bill-payment:<id>:paid`, `bill-adjustment:<id>`); a request_key retry
  sends nothing new.
- **Republish.** `POST /payments/republish[?since=YYYY-MM-DD]` requeues
  `bill.payment_recorded` for every payment and `bill.adjusted` for every
  adjustment in the project, with the original event IDs and
  `republished: true`. It is an HTTP route for signed-in users, not an MCP
  tool, so agents can't run it; delegated application users get 403.
- `bill.added`, `bill.updated` and `bill.scheduled` are now declared in
  the manifest.

New migration `004_outbox.sql`. No new tools or permissions.

## What's in v0.3.0

Adds a `spending` dashboard widget (`dashboard.home`, project and All
projects Home), the counterpart of Billing's Revenue widget. It shows money
spent this month against last month, spending over the last 6, 12 or 24
months against the previous period, bills still to pay (received, approved,
scheduled, net of payments and credits) and the overdue part, a chart of
spending per month, and the vendors paid most in the period. Spending is
bill payments recorded, net of vendor refunds and payment reversals,
bucketed by UTC month of `sent_at`, one currency at a time with a currency
switch. Disputed and void bills are not counted as to pay.

On All projects the widget adds up every project the platform lists for the
signed-in viewer, with a project filter and spending by project (coloured
with the project's colour when the dashboard supplies it). Delegated
application users get 403; a project outside the list gets 403.

New read-only HTTP route
`GET /stats?months=6|12|24[&currency=][&scope=global][&project_id=]`.
No new tools, permissions or migrations.

## What's in v0.2.6

Adds agent project-grant support for all-project reads. Seven tools declare
`read_only: true` in the manifest; app-sdk v0.115.0 exposes them with the
standard MCP `readOnlyHint` so the platform can run a `project_id: "*"`
call across the agent's own project and every project its grant reaches:
`vendors_search`, `vendors_get`, `vendors_get_context`, `bills_search`,
`bills_get`, `bills_get_obligation`, and `bill_payments_list`.

Attach a globally installed Bills app to a project agent, then configure
its project grant in the agent view: chosen projects or "All projects you
can edit". Both the agent's owner and the grant's author must retain editor
access. Projects with their own Bills install are excluded. The server
authorizes each call, injects `_project_id` for each project, and combines
all-project replies into one entry per project. Bills keeps its existing
project partitioning; it does not query every project's rows directly.

Write tools still target one authorized project per call. PDF rendering is
not marked read-only because `save_to_storage=true` uploads a file. No new
tools, tool arguments, or database migrations.

## What's in v0.2.5

PDF invoice OCR now renders filled AcroForm fields, including vendor
details, line items, totals, and due dates. Previously, Bills sent the
blank template to the vision model when those values lived in form
widgets. PDFium bitmap buffers are now released after each page is
encoded, preventing them from accumulating across uploads. Codex still
uses GPT-6 Luna with low thinking through the existing integration.

## What's in v0.2.4

Codex invoice OCR now defaults to `gpt-6-luna` with low thinking,
using the existing device-login Codex integration and native Responses
call. The model override remains available. This applies to new uploads
without changing existing bill records.

## What's in v0.2.3

Codex invoice OCR defaults to `gpt-6.1-sol` with medium thinking.
Bills uses the native `responses_create` tool so the reasoning setting
reaches Codex unchanged, and reads the final assistant output from the
Responses envelope. The `ocr_llm_model` override remains available.
Codex's subscription runtime manages its output budget; the max-token
configuration applies to Anthropic and OpenCode.

## What's in v0.2.2

Codex invoice extraction now omits the unsupported `temperature`
parameter. If extraction fails, dashboard uploads and
`bills_create_from_file` return the extraction error without creating
a bill. The document remains in Storage for retry. Selecting a vendor
can no longer turn an extraction failure into a zero-amount bill.
Agent uploads also recognize an automatically bound vision integration
without requiring a separate `ocr_provider` setting.

## What's in v0.1.31

Improves OCR vendor matching when historical duplicate vendor rows
share the same canonical name. If exactly one matching vendor has a
usable vendor-owned email/domain and the others have malformed or
missing emails, Bills now auto-selects the high-quality match instead
of forcing an explicit `vendor_id`.

## What's in v0.1.30

Keeps the OCR vendor-email protection generic. Tests and release notes
now use neutral example domains, and the OCR prompt describes the
vendor as the company issuing the invoice rather than using any
customer-specific examples.

## What's in v0.1.29

Fixes OCR vendor email handling when invoices show the customer's
email in the Bill-to block. Bills now ignores extracted vendor emails
that do not match the extracted vendor identity. The OCR prompt also
explicitly tells models to omit
`vendor.email` when only the customer email is visible.

## What's in v0.1.28

Fixes amount-only OCR line items for token/usage invoices with
sub-cent unit rates. When a model returns a valid line `amount_cents`
but an unrepresentable fractional `unit_price_cents`, Bills now stores
that row as quantity `1` at the row amount instead of multiplying the
row amount by the original token quantity.

## What's in v0.1.27

Fixes LLM OCR parsing for invoices that include very small unit rates
such as token-based AI usage bills. Some models returned fractional
values in integer-cent fields like `unit_price_cents`; Bills now
coerces those known integer fields instead of discarding the whole OCR
result. This preserves the extracted vendor, invoice date, invoice
number, and total for token-based usage invoices.

## What's in v0.1.26

Improves OCR date extraction for EU invoices. Bills now passes the
uploaded storage filename into the vision prompt and explicitly tells
the model to resolve ambiguous numeric dates by issuer locale, using
ISO dates in filenames as a tie-breaker. Example: a German vendor PDF
named `Vendor_2026-04-03_123.pdf` with printed date `03/04/2026`
should extract `2026-04-03`, not `2026-03-04`.

## What's in v0.1.25

Improves Bills data loading in two places:

- OCR vendor resolution now checks exact/canonical vendor names across
  the whole project before falling back to fuzzy search. This avoids
  missing an existing vendor just because it was outside the old
  five-result fuzzy search window.
- The Bills panel now requests 200 bills per page, matching the
  backend cap, so "All bill dates" shows substantially more history
  before pagination.

## What's in v0.1.24

Improves multi-page PDF OCR. Bills now renders up to 10 PDF pages by
default for LLM OCR, exposes `max_pages` as an install setting, and
the extraction prompt explicitly tells the model to read every page
and prefer the final payable amount / amount due over page subtotals,
line amounts, tax-only amounts, or previous balances.

## What's in v0.1.23

Fixes global-install Bills + global-install Storage flows by passing
the resolved `_project_id` through every Bills-to-Storage app call:
uploads, attachment validation, OCR byte fetches, and rendered voucher
saves. This fixes the production `storage.files_upload: project_id
missing` failure when creating bills from PDFs.

Also allows OpenAI Codex as a `vision_llm` integration. Codex uses the
device-login integration path, not a provider API key, and defaults to
`gpt-5.5` for invoice OCR.

## What's in v0.1.22

The Bills panel now has a bill-date range filter with quick presets:
past month, last 3 months, last 6 months, and this year. The filter
uses the vendor invoice date shown in the UI, with created-at fallback
for undated bills, so the list and date filter use the same concept
of "bill date."

## What's in v0.1.21

The bills list now sorts by the vendor invoice date, newest first,
instead of by the last updated timestamp. This keeps recently edited
older bills from jumping above newer bills in the panel. Bills without
an invoice date stay after dated bills, with stable created-at/id
fallback ordering.

## What's in v0.1.9

LLM-OCR is now provider-aware — the `vision_llm` binding accepts
`anthropic-api` (recommended, ~3s/page with Claude Haiku 4.5),
`opencode-go` (Qwen3.6 Plus default, flat-rate plan), or
`openai-codex` (gpt-5.5 default, device-login subscription runtime).
Bills branches on `bound.AppSlug` to build the right request shape:

- **anthropic-api** → Anthropic Messages API: `system` as top-level
  field, single user message with image content blocks before text,
  response in `content[0].text` (parser handles ```json fences)
- **opencode-go / openai-codex** → OpenAI-compatible
  chat-completion: `messages` array with system message + user message
  with image_url parts, response in `choices[0].message.content` with
  reasoning_content fallback for reasoning-shaped models

Provider-aware defaults via the new `ocr_llm_model` config field
(empty = pick per provider): `claude-haiku-4-5-20251001` for
Anthropic, `qwen3.6-plus` for OpenCode Go (was `kimi-k2.6` —
Qwen tested cleaner shape and similar speed), and `gpt-5.5` for
OpenAI Codex.

Plus pipeline observability — INFO logs at every stage of
bills_create_from_file's OCR flow (request received → upload →
ocr dispatch → storage fetch → render → vision_llm call → parse →
bill create) — and parser fix for reasoning-model `reasoning_content`
fallback.

## What's in v0.1.8

Pipeline observability for the LLM-OCR path — INFO logs at every
stage of bills_create_from_file's OCR flow so we can see exactly
where it stops when something goes wrong.

## What's in v0.1.7

OCR fetch via storage's new files_get_content tool (storage v0.9.5+)
fixes the multi-storage-install routing bug. Default storage folders
now dot-prefixed per storage's skill convention. Empty-state drop-zone
icon swapped from emoji to monochrome SVG.

## What's in v0.1.6

UX patch: the bills tab's empty state was just "No bills." text —
no visible affordance that you could drop a PDF to draft one.
Users couldn't discover the upload flow without already knowing
about it. Replaced with a real drop-zone card: 📄 icon, "Drop a
PDF here or click to upload", with a hidden file input wired to
the same OCR-first submit-then-fallback flow as drag-drop. The
"+ New" button still works for starting a bill blank.

The full-pane drag overlay still triggers on dragenter (unchanged).

## What's in v0.1.5

UX patch: **binding the integration is now the on switch**. Previously
operators had to bind OpenCode Go in the dashboard *and* set
`ocr_provider="llm"` in the install Settings tab — two-step config
that nobody discovered. Now `ocr_provider=""` (the default) auto-
detects: if `vision_llm` is bound, the LLM path runs; if not, OCR
is off.

New `ocr_provider` modes:
- `""` (default) — auto: LLM if bound, else off
- `"llm"` — force LLM (errors if not bound; for installs that want
  the binding loss to surface as a hard error rather than silent
  manual fallback)
- `"off"` — force off, even if bound (escape hatch)
- `"<slug>"` — sidecar app, unchanged

No code outside `callOCR` changed. Single-line behavior addition
plus updated config_schema description + skill doc.

## What's in v0.1.4

UX patch on the v0.1.3 LLM-OCR path — the dashboard's drop-PDF flow
no longer prompts for a vendor when OCR can resolve one. Two changes:

- **Backend**: `bills_create_from_file` and `POST /bills/from-file`
  now treat `vendor_id` as optional when an OCR provider is
  configured (let `resolveVendorFromExtraction` fill it). The "still
  missing post-OCR" error message now points at the actual gap —
  OCR disabled, OCR errored, or OCR ran but found no vendor.
- **Panel**: dropping a PDF on the bills tab uploads immediately
  instead of opening the vendor-pick modal. Modal still appears as a
  fallback when the backend tags the response with `vendor_id
  required` (i.e. OCR couldn't resolve). The "+ New" button (no file
  context) still goes through the modal directly.

## What's in v0.1.3

Adds **`ocr_provider="llm"` mode** on top of v0.1.2 — a built-in
vision-LLM path that runs inline (no separate sidecar app required).

- New manifest binding: `requires.integrations.[{role: vision_llm,
  compatible_slugs: [opencode-go], ...}]`. Bind OpenCode Go in the
  dashboard and pick a vision-capable model (Kimi K2.6 is the
  default).
- New file `ocr_llm.go` with the embedded path: storage fetch via
  signed URL → PDF render via PDFium-WASM → OpenAI-shape chat
  completion → JSON parse → same `ExtractedInvoice` shape that
  drives v0.1.2's auto-fill.
- PDFium-WASM via `klippa-app/go-pdfium` (Wazero runtime, BSD
  license). No CGO, no external system deps; ~10 MB binary delta.
  Lazy-init pool so the OnMount path is unchanged.
- New permissions in the manifest: `net.egress` (signed-URL fetch),
  `platform.connections.execute` (bound integration call),
  `platform.apps.call` (storage cross-app calls).
- Bills' own surface didn't change: 20 MCP tools, 5 tables, same
  `bills_create_from_file` contract.

The OpenCode Go subscription provides flat-rate access to Kimi K2.6
+ other vision models — typically cheaper than per-page Mindee
billing for moderate AP volume.

## What's in v0.1.2

Adds **inline OCR auto-fill** on top of v0.1.1:
- New `ocr_provider` config field. Set to a slug ("mindee",
  "veryfi", …) of an installed integration that exposes the
  standard `extract_invoice(file_id)` tool. Empty (default) =
  OCR disabled.
- When set, `bills_create_from_file` and `POST /bills/from-file`
  automatically extract vendor + line items + dates + totals before
  creating the bill row. **No new MCP tools, no new DB tables.**
- Caller-supplied args always win. Extraction only fills gaps.
- Vendor auto-match: by extracted email (upsert) → unique name match
  → auto-create. Ambiguous name match errors with candidate ids.
- Audit log entry `extracted` records the provider, filled field
  list, vendor resolution path, and provider-reported cost.
- Panel: small "Auto-filled by OCR" banner on bill detail when the
  bill carries an `extracted` audit entry.
- Failures are non-fatal — OCR errors fall back to manual fields.

The capability shape: any integration that exposes
`extract_invoice(file_id)` returning the documented `ExtractedInvoice`
JSON shape (see `ocr.go`) works as an OCR provider. Catalog-side
adapters map per-provider responses (Mindee's nested invoice fields,
Veryfi's flat shape, Document AI's entities, etc.) into the
normalised form bills consumes.

## What's in v0.1.1

Adds **PDF attachments** on top of v0.1.0:
- 3 new MCP tools: `bills_attach_file`, `bills_detach_file`,
  `bills_create_from_file` (one-shot upload + create).
- 4 new REST endpoints: `POST /bills/from-file` (multipart or JSON),
  `POST /bills/{id}/attach` (multipart upload + link),
  `POST /bills/{id}/attach/link` (JSON link existing), `DELETE
  /bills/{id}/attach` (unlink).
- Cross-app integration: bills calls `storage.files_get` for
  validation and `storage.files_upload` for the bytes path.
- Dashboard panel: drop-zone overlay on the Bills tab + vendor-pick
  modal; "Original document" section on bill detail with drop zone,
  Open / Replace / Remove buttons.

## What's in v0.1.0

- **Vendors** with billing address, tax IDs, default payment method
  + terms, W-9 received marker, soft-delete + merge.
- **Bills** with line items and an explicit lifecycle:
  `received → approved → scheduled → paid`, plus `disputed`
  (vendor needs to issue a corrected invoice) and `void` (we entered
  by mistake). Per-bill `provider` field (`local` only in v0.1.0;
  bank-rail providers land in v0.2) frozen at create.
- **Bill payments** for outbound money — wire, check, cash, ach,
  card.
- **Append-only audit log** per bill for status transitions + payments.
- **20 MCP tools** covering vendor CRUD + bill lifecycle +
  payment recording + voucher PDF rendering + PDF attachment
  (3 added in v0.1.1).
- **REST surface** at `/api/apps/bills/*` for the dashboard panel.
- **Bills panel** at `slot: project.page` plus inline `bill-card`
  and `vendor-card` chat components.
- **PDF voucher** at `GET /bills/{id}/pdf` — OUR copy for filing,
  not for sending to the vendor. Includes the vendor's own invoice
  number + our internal reference + payment trail.

## What's deferred

- **OCR / LLM extraction** of received PDFs — `bills_attach_file` lands
  in v0.1.1 with auto-fill of vendor / total / due / line items.
- **Inbound email integration** (forward to `bills@your-domain` →
  draft bill) lands in v0.1.2 once the messaging app gates this.
- **Bank-rail providers** (Mercury / Wise / Bill.com) — actually move
  money via API. v0.2.
- **Multi-step approvals** (manager OK + finance OK). v0.2 adds a
  `bill_approvals` table; v0.1.0 uses single-step approval recorded
  in the bill row + audit log.
- **Recurring bills** (rent, subscriptions). v0.2.
- **1099 generation / vendor tax forms.** v0.2.
- **Currency conversion** on payment when bill currency ≠ payment
  currency. v0.2 adds `fx_rate` on the payment row.

## Local development

```bash
cd mcp/bills
go build .
APTEVA_PROJECT_ID=test ./bills     # smoke run; binds to :8080
curl http://localhost:8080/health
```

See `migrations/001_init.sql` for the full schema and `main.go`'s
`MCPTools()` for the tool surface.

## Tests

Same three-tier convention as the other apps.

```bash
go test ./...                       # tier 1, ~500ms — pure + DB ops, in-process
go test -tags integration ./...     # tier 2, ~2s — real binary, real HTTP
apteva test ./scenarios/            # tier 3, ~3min — live agent + LLM
```

Counts today: 71 tier 1 tests · 10 tier 2 tests · 7 tier 3 scenarios.

## Relationship to `billing`

The two apps share patterns deliberately (lifecycle as state machine,
provider frozen at create, audit log per row, integer cents + basis
points for tax) but stay fully separate — different DBs, different
panels, different tool surfaces. See the bills v0.1 design doc for
the rationale on splitting AR + AP into two apps.

## Generic source obligations (0.2.0)

`bills_create_obligation` creates an unapproved (`received`) supplier bill using
an immutable `source_key`. It atomically records the key and bill. Identical
retries return the existing bill; different payloads conflict. It cannot accept
paid-on-create arguments or move money. Optional `existing_bill_id` explicitly
adopts a matching historical bill without changing its amounts or payments.
`bills_get_obligation` returns the bill, recorded payments, supporting documents,
credits and outstanding balance. Source-linked bills are immutable even before
approval; use explicit adjustments or void/replacement.

`bills_record_adjustment` (also POST `/bills/{id}/adjustments`) records an explicit
credit, received refund or reversal of an incorrect payment record. It requires
a stable `request_key`, positive `amount_minor` and reason. Original bill and
payment records remain intact. Credits cannot exceed the original bill total;
refunds/reversals cannot exceed net recorded payments. A credit alone is not a
payment. Partially paid bills cannot be voided. No adjustment executes a transfer.

`bill_payments_record` accepts `request_key` for retry safety, as does POST
`/payments`; the panel retains pending keys across interrupted requests. Partial
payments emit `bill.payment_recorded`; `bill.paid` is emitted only when covered.
Balances deduct explicit credits. Monetary fields retain their historical `_cents`
names for compatibility and represent integer currency minor units; formatting
uses currency precision, including zero-decimal JPY and three-decimal KWD.

`bills_attach_file` supports `append_only=true` to retain multiple supporting
files without replacing the primary invoice. Inter-app callers can supply
`expected_storage_install_id` to prevent linking a different installation's file.

# SaaS

Catalog products define independently sold SaaS products. Multiple SaaS plans
may point to prices under the same Catalog product and can be changed within
that product. Moving an account to a different Catalog product requires a
separate purchase or an explicit migration workflow. The SaaS panel exposes
this boundary with separate product and plan selectors and product-level
account filtering.

Shared SaaS access control for Apteva apps.

New paid plans default to `metadata.collection_method=charge_automatically`.
Set it explicitly to `send_invoice` for manual collection. Automatic plans save
the payment method during the first hosted checkout, then ask Billing to collect
later renewal invoices. The v0.8.1 migration pins older paid plans that omitted
this setting to `send_invoice`, so upgrading does not change their behavior.

SaaS generalizes the access, lifecycle, and live-usage parts that worked
well in Hosting without assuming every sold product is a container. Apps
such as CRM and Storage stay installed once; SaaS sells access to them
through Auth organizations, Entitlement grants, plan limits, and live
usage gauges.

## Boundaries

- Catalog owns product and price records.
- Billing owns invoices, customers, and payment links.
- Subscriptions owns recurring lifecycle state.
- Auth owns organizations, users, clients, and sessions.
- Entitlements owns grants and limits.
- SaaS owns plan composition, account state, and live usage gauges.
- Target apps own their own domain data and expose ordinary tools.

CRM is an optional companion. When installed, SaaS upserts each customer by
email through `contacts_upsert_by_channel`, stores the resulting contact ID,
and retries failed synchronization without blocking customer creation or
checkout. This sync follows the SaaS customer boundary: Auth identities such
as invited members, administrators, and service accounts are not implicitly
treated as CRM contacts.

SaaS does not install apps, run containers, or expose domains. Hosting can
become a target later through its existing tools, but SaaS does not modify
or depend on Hosting.

SaaS declares dynamic app calls so operators can meter whichever installed
apps they configure in usage sources. Target apps are still ordinary apps;
they do not need SaaS-specific hooks.

## The SaaS page (0.21.0)

The project page has four tabs:

- **Overview**: monthly revenue (plan price × active accounts), account
  counts by status, a **Needs attention** list (past-due, suspended, failed
  and awaiting-payment accounts, plus failed fulfillment runs, checkouts and
  plan changes) and one card per product.
- **Products**: each product's plans with price, access, limits, included
  usage, usage sources and fulfillment actions, the add-ons offered on them,
  and account counts that open the filtered account list.
- **Accounts**: a searchable, filterable table. **New account** starts a
  checkout. An account page shows usage and allowances, charges, history
  (with a retry for failed fulfillment), details, wallet (top-up and
  automatic top-up), add-ons (add, change quantity, past-allowance rule,
  cancel), API keys, custom metadata and an access check, with suspend,
  resume / reactivate, change plan (with an add-on preview) and cancel (at
  period end or now).
- **Activity**: everything that happened, newest first, or only failures.

`saas_activity_list {account_id?, kind?, problems?, limit, offset}` is the
feed behind History and Activity: events, fulfillment runs, checkouts and
plan changes in one list (`kind` is `event`, `fulfillment`, `checkout` or
`plan_change`; `problems: true` keeps failed runs, checkouts and plan
changes). `saas_account_list` (and `GET /accounts`) take `q` to search slug
and owner email (substring, case-insensitive) or an exact account id.

Panel styling uses only Tailwind classes the dashboard already ships; grid
templates go through inline styles. A test fails on bracket classes such as
`grid-cols-[340px_1fr]`, which prod's dashboard CSS doesn't contain.

## Products and plans (0.20.0)

Start with `saas_product_list`: one row per Catalog product (`product_id`,
`name`, `slug`) with its plans in short form, the number of add-ons offered
on any of them, and account counts (`total`, `by_status`). Plans with no
Catalog product are grouped in one last row with `no_product: true`.

Each short plan has `key`, `name`, `billing_mode`, `catalog_product_id` and
`catalog_product`, `catalog_price_id` and `price` (`unit_amount_cents`,
`currency`, `interval`, `interval_count`, `nickname`), `subscription_required`,
`addons` and `accounts`. Prices come from one `catalog_prices_list` call; if
Catalog doesn't answer, plans keep `catalog_price_id` only.

`saas_plan_list` returns the same short plans, sorted by key:

- `catalog_product_id`: only that product's plans; `0` for plans with no
  product.
- `limit` (default 50, max 200) and `offset`; the result has `total` and
  `has_more`.
- `detail: true` returns full plans (metadata, features, limits, usage
  sources, actions), at most 20 per page. Before 0.20.0 this was the only
  form, with every plan at once.

`saas_plan_get {plan_key}` still returns one plan in full.

## Checkout

`saas_checkout_create` is the paid-sale entrypoint. For a paid plan it:

- creates or links the Billing customer;
- resolves the Catalog price;
- reserves an optional Catalog discount from the plan or `discount_code`;
- creates an idempotent Subscription and durable checkout record;
- passes Catalog's immutable discount application to Subscriptions and redeems
  the reservation after the Subscription is durable;
- creates the first subscription cycle and prepares its lines through
  Subscriptions before asking Billing to create the invoice;
- returns a payment link and leaves the account `past_due`, or returns a
  setup link for a card-required trial without creating an invoice;
- grants Entitlements during provisioning, while access checks only allow
  `active` accounts.

This keeps the sales flow inside SaaS without moving invoices, payments,
subscriptions, auth, or product data out of their owner apps.

`metadata` (an object, at most 16 KB as JSON; since 0.18.1) is merged into the
new account's metadata on every checkout path. SaaS-owned keys win:
`checkout_id`, `subscription_id`, `checkout_status`, `trial_ends_at`,
`payment_required_at` and `payment_method_missing`. A repeated call with the
same `idempotency_key` returns the existing checkout and account and ignores
its `metadata`. It is stored on the account only, not sent to Billing or
Subscriptions, and it is returned by `saas_account_get` and
`saas_account_list`, so don't put secrets in it.

Plans may set `catalog_discount_id` for one automatic promotion. Public checkout
may instead provide one `discount_code`; automatic and code discounts do not
stack. SaaS stores reservation and pricing state for recovery, while Catalog
owns eligibility and redemption limits and Subscriptions owns application by
billing cycle. Billing receives only the final prepared line items from
Subscriptions. Checkout responses include `discount` and `pricing` summaries
when a promotion applies.

If Subscriptions prepares a zero-total cycle, SaaS marks that cycle paid and
activates it without creating a Billing invoice or payment link. This covers
100% promotions without inventing a zero-value payment.

Paid plans with `trial_days > 0` and
`trial_requires_payment_method: false` in plan or Catalog price metadata
start as no-card trials. SaaS creates a `trialing` Subscription, activates
the account, runs fulfillment immediately, and does not call Billing until
payment is required at trial end.

When Subscriptions publishes `subscription.cycle_due`, SaaS prepares the
period lines through Subscriptions, creates and finalizes the Billing invoice,
links the invoice to the subscription cycle, and creates its payment link. The
operation is checkpointed by subscription cycle so delivery retries resume at
the last completed step. When Billing publishes `invoice.paid`, SaaS marks the
cycle paid and asks Subscriptions to transition to `active`; the resulting
`subscription.active` event activates and fulfills the SaaS account.

`saas_checkout_get` returns the durable status and current payment/setup URL.
Administrative manual payments use the separately permission-gated
`saas_checkout_mark_paid` tool. Public checkout cannot override plan pricing,
trial policy, provider, billing/auth IDs, lifecycle dates, or payment state.
When Billing publishes `invoice.paid` during an administrative payment, the
tool and event handler share the same idempotent operation: the loser waits for
the winner and returns the completed checkout instead of a false duplicate
payment error. `method` is checked before anything is recorded: `wire`
(default), `cash`, `check`, `other` or `stripe`, with `manual` accepted as
`other`.

### Conversion event

When a checkout's first invoice is paid, SaaS emits `saas.checkout.paid` once
with `checkout_id`, `account_id`, `plan_key`, `invoice_id`, `subscription_id`,
`amount_cents`, `currency`, `paid_at` and `idempotency_key`
(`saas:checkout_paid:<checkout_id>`). A `checkout.paid` row in the account
history is the durable guard, so a replayed `invoice.paid` or a payment
recovery never emits twice; consumers should still dedupe on the key. Free,
zero-total and trial activations do not emit it. Subscribe a Function or
webhook to it to send one server-side Purchase event per paid checkout.

### Auth org per account

Provisioning creates one Auth org per account by default. Products whose users
sign in to a shared org of their own set plan metadata `auth_org: "none"`: no
org is created and `auth_org_id` stays empty (reconcile does not create one).
On such a plan, `create_owner_user: true` needs the shared org passed as
`auth_org_id`, and fulfillment action args cannot reference `auth_org`.

## Plan Changes

`saas_account_change_plan` upgrades or downgrades an active subscription-backed
account between plans attached to the same Catalog product. A move to another
product is intentionally rejected because it may require a separate data and
fulfillment migration.

SaaS validates the product boundary, asks Subscriptions to create a durable
item replacement, coordinates any Billing invoice and payment link, replaces
Entitlements, and runs the target plan's `plan_upgraded`, `plan_downgraded`, or
`plan_changed` fulfillment action. The account plan is committed only after
those steps succeed. Subscriptions remains authoritative for item history,
cycle-effective changes, generic proration, and discount continuation.

Changes can be `immediate` or `next_cycle`. Immediate upgrades support
`prorate`, `charge_full`, and `none`; any positive adjustment is held until
Billing confirms payment. Next-cycle changes use `none` and are applied by the
Subscriptions due worker. Existing discounts can be `preserve`d or `drop`ped.
Immediate prorated downgrades are rejected until Billing provides a generic
credit-note workflow; operators can schedule them for the next cycle instead.

Every request requires an `idempotency_key`. `saas_plan_change_get` returns the
durable state and payment URL, and the recovery worker resumes interrupted
Billing, Subscriptions, Entitlements, and fulfillment steps without creating a
second invoice or subscription transition. Completion emits
`saas.account.plan_changed`.

SaaS exposes `saas.read`, `saas.checkout`, and `saas.admin` permissions. Plan,
fulfillment, account-management, usage-write, and manual-payment tools require
`saas.admin`; customer checkout requires `saas.checkout`.

## Cancelling accounts

`saas_account_cancel` cancels the account and then asks Subscriptions to cancel
the linked subscription (`subscriptions_cancel`, with the caller's `actor` and
an optional `reason`, default `account_cancelled`).

When the plan metadata sets `cancel_at_period_end: true` and the account has a
subscription, the cancel is scheduled instead (v0.13.0): the subscription is
cancelled at period end, the account stays `active` with access, and its
metadata records `cancel_scheduled` (`requested_at`, `reason`, `actor`,
`cancel_at`). When Subscriptions reports `subscription.ended`, the account
moves to `cancelled` and the plan's `account_cancelled` actions run (for
example releasing a hosted machine). Pass `immediate: true` to cut access at
once, including on an account whose cancel is already scheduled.

A cancel now (v0.21.1) means now for the subscription too. With
`immediate: true`, or for an account that never paid its first invoice (still
awaiting its first payment, no trial), the subscription is cancelled with
`at_period_end: false` whatever the plan says, and SaaS closes what is still
open: for each unpaid invoice it created for the account (checkout, renewal,
plan change, add-on or credit pack) it cancels the payment session
(`invoices_cancel_payment`) and voids the invoice (`invoices_void`, reason
"Account cancelled"). Paid, partly paid and draft invoices are left alone.
Open checkouts and their commerce operations move to `cancelled`, and the
`subscription.cancel_requested` event lists `voided_invoice_ids`. An immediate
cancel after one already sent at period end replaces it. The decision is
stored with the request (`subscription_cancel.at_period_end`), so a retry or
reconcile never turns a cancel now into one at period end. A Billing failure
leaves the request `failed` and the worker retries the whole step.

If a payment still lands on a cancelled account's invoice, SaaS does not
reactivate the account or its subscription: the commerce operation moves to
`paid_after_cancel` and an `invoice.paid_after_cancel` event flags the refund.
An `invoice.voided` or failed payment on a cancelled account never moves it
or its subscription to `past_due`. Requires Billing 0.13.0 or later.

"Never paid" (v0.21.2) is read from the durable records, not only
`checkout_status` in the account metadata: a paid SaaS invoice, a paid billing
operation, an active or trialing checkout, or a `checkout.paid` /
`invoice.paid` event means the account has paid, so its default cancel waits
for the period end. Values a plan action stores (`store`) are written onto the
account's current metadata in one transaction, so a slow fulfillment that
finishes after the checkout completed no longer restores an old
`checkout_status`.

The request is recorded in the account metadata under `subscription_cancel`
(`requested`, `done` or `failed`, with attempts and the last error). A failed
call never rolls the account back: it is retried by a repeated
`saas_account_cancel`, by `saas_account_reconcile`, and by the
`subscription-cancel-sync` worker every 10 minutes. The worker also cleans up
accounts cancelled before v0.12.1 whose subscriptions are still active.
Reconciling a cancelled account only ensures the subscription is cancelled; it
does not restore plan access.

A cancel reported by Subscriptions (`subscription.cancelled` / `.ended`) is
marked as done and never sent back. A `subscription.cycle_due` renewal for a
cancelled account creates no invoice: SaaS records `renewal.skipped` and cancels
the stray subscription immediately.

### Grace period and reactivation (0.15.0)

Two plan metadata fields control what happens after a cancel:

- `cancel_grace_days` (default 0): the account's API keys stay valid for
  that many days. The account is `cancelled` (not allowed), and
  `saas_access_check` returns `cancel_grace_until` so a service can keep
  some access (for example read-only mail) until then. When the grace ends
  (right away when it is 0) the `cancel-grace` worker revokes the keys and
  runs the plan's `account_grace_ended` actions once, for example to retire
  an add-on's data, and emits `saas.account.grace_ended`.
- `reactivation`: `never` (default), `within_grace` (needs
  `cancel_grace_days`) or `always`. When allowed, `saas_account_resume`
  makes a cancelled account active again, clears the grace and runs the
  `account_resumed` actions (provisioning again, so they should be safe to
  repeat). Paid and subscription plans come back through a new subscription
  (`saas_subscription_sync`), not a manual resume.

`saas_fulfillment_run` on a `failed` account moves it on once every required
action of that transition succeeds: an activation resumes provisioning (its
finished steps are skipped) and ends `active`; other transitions complete to
their target status. `last_error` is cleared and the result has
`recovered: true`.

## Recovery and account browsing

The checkout recovery worker resumes failed billing preparation and paid-invoice
activation, including expired processing leases. Billing inputs are saved before
external calls so retries retain the original cycle dates, collection policy,
and checkout redirect URLs. Existing operations without saved inputs recover
their dates from prepared lines or the original Subscription cycle. Recovery
does not start another collection attempt for an invoice simply awaiting payment;
Billing owns collection retries. Active leases are left alone, and polling is
paced so unavailable operations do not prevent other accounts from recovering.

Delayed collection-failure events are checked against the current Billing
invoice before changing access. An invoice that is now paid retains paid access;
actual refunds and voids still follow the configured policy.

Plan-change recovery polls all pending changes fairly, including when more than
100 changes are scheduled or awaiting payment. The panel pages accounts in groups
of 50 and shows account/status totals for the entire filtered result. Changing a
filter returns to the first page.

## Fulfillment Actions

Plans can define generic lifecycle actions. SaaS calls the configured
app/tool, expands `{{...}}` templates from the account/customer/plan
context, and stores selected output fields in account metadata. Actions
default to `once_per_transition`; set `execution_policy` to `always` only
for operations that are explicitly safe to repeat. SaaS reserves each run
before calling the target and builds a deterministic `idempotency_key`.
For app actions the key is passed only when the target tool lists
`idempotency_key` in its input schema (read once from the app's MCP
`tools/list` and cached for 10 minutes); tools that reject unknown fields,
such as `containers_run`, never receive it. If the tool list cannot be read,
the key is left out (v0.13.2). `integration_execute` actions always receive
it.

`account_past_due` actions do not run while the account is still in its
initial paid checkout (`checkout_status` is `processing` or
`awaiting_payment` and there was no trial): such an account never had
access, so there is nothing to suspend. SaaS records a
`fulfillment.skipped` event instead. Once the first invoice is paid, later
renewal failures run them as usual, and so does a failed first charge after
a trial (v0.13.1).

```json
{
  "plan_key": "container-pro",
  "event": "account_active",
  "app_name": "containers",
  "tool_name": "containers_create",
  "args": {
    "name": "saas-{{account.slug}}",
    "image": "nginx:alpine",
    "env": {
      "SAAS_ACCOUNT_ID": "{{account.id}}"
    }
  },
  "store": {
    "metadata.workload_id": "workload.id"
  }
}
```

Later lifecycle actions can use stored metadata:

```json
{
  "plan_key": "container-pro",
  "event": "account_past_due",
  "app_name": "containers",
  "tool_name": "containers_stop",
  "args": {
    "workload_id": "{{account.metadata.workload_id}}"
  }
}
```

Supported lifecycle events are `account_active`, `account_past_due`,
`account_suspended`, `account_resumed`, `account_cancelled`, `plan_upgraded`,
`plan_downgraded`, and `plan_changed`. Metered plans also have
`credit_exhausted`, `credit_grace_ended` and `credit_restored` (see Metered
Usage Sources).

Fulfillment inputs and outputs are persisted as `redacted` by default. Common
credential fields are removed recursively, and actions can name additional
sensitive paths:

```json
{
  "persist_input": "redacted",
  "persist_output": "none",
  "sensitive_input_paths": ["provider.credentials"],
  "sensitive_output_paths": ["session.exchange_code"]
}
```

Persistence modes are `redacted`, `none`, and `full`. `full` must be selected
explicitly. Actions using `persist_output: none` cannot configure `store`
mappings because there would be no durable response available to resume the
mapping after an interrupted call. Sensitive output values cannot be mapped
into account metadata.

Historical cleanup runs in transactions of at most 128 records, checkpointing
each batch. Sanitized records are indexed by persistence version and skipped on
subsequent mounts. Changing an action's persistence mode or sensitive paths
invalidates that action's history so the next mount applies the new policy.

### Running a Function (0.15.0)

A Function is an ordinary app action on `functions_invoke` (Functions
1.25.0 or later). `fail_on_error` makes a failed or timed-out run fail the
action, and `parse_response` returns the handler's JSON as `response_json`
for `store` to read. `{{run.idempotency_key}}` passes the action's key into
the event, so the Function can make the operation safe to repeat:

```json
{
  "plan_key": "apteva-one",
  "event": "account_active",
  "app_name": "functions",
  "tool_name": "functions_invoke",
  "args": {
    "name": "apteva-mail-provision", "fail_on_error": true, "parse_response": true,
    "event": {"op": "provision", "account_id": "{{account.id}}", "slug": "{{account.slug}}", "idempotency_key": "{{run.idempotency_key}}"}
  },
  "store": {"metadata.addons.mail": "response_json.addon"}
}
```

`{{run.idempotency_key}}` and `{{run.event}}` work in any action's args, for
tools that name their idempotency field differently or don't declare one
(SaaS only adds `idempotency_key` itself to tools that declare it).

### Integration-backed fulfillment

`saas_connection_ensure` is the one-time credential-ingestion boundary. It
sends supplied fields directly to Server's encrypted, app-owned connection
store. With `account_id`, SaaS writes only the resulting numeric connection ID
to account metadata. Without `account_id`, it creates a project-wide provider
connection and returns its ID. Raw credentials must never be placed in plan
action arguments.

An action with `execution_kind: integration_execute` reads that numeric ID and
calls the configured integration tool. An optional `managed` block describes
restricted provider grants and a remote app bundle. Grant delivery tokens are
assembled only in memory and are excluded from persisted fulfillment input and
output.

Generic integration actions receive the fulfillment `idempotency_key` in their
outgoing input, including actions using an explicit `input` object. Configure a
target tool that honors this key for operations that must not be repeated.
Managed provisioning continues to use its stable `request_id` instead.
Revoked managed grants are disabled on the controller before the remote
provisioning request is sent, so the delegated token is revoked even if the
customer's instance is unreachable. A controller revocation failure leaves the
fulfillment action retryable and prevents remote delivery.

```json
{
  "plan_key": "phone",
  "event": "account_active",
  "execution_kind": "integration_execute",
  "tool_name": "provision_apply",
  "args": {
    "connection_id": "{{account.metadata.instance_connection_id}}",
    "managed": {
      "tenant_id": "{{account.id}}",
      "grants": [{
        "grant_id": "phone",
        "provider_connection_id": 72,
        "app_slug": "twilio",
        "allowed_tools": ["calls_create"]
      }],
      "bundle": {
        "bundle_id": "phone",
        "apps": [{
          "key": "telephony",
          "manifest_url": "https://example.com/telephony/apteva.yaml"
        }]
      }
    }
  }
}
```

The fulfillment run supplies the remote request ID and bundle revision. A
retry reuses the same desired-state operation, while a later lifecycle
transition receives a newer revision.

## Live Usage

Plan usage sources point at app tools and tell SaaS where to read the
quantity. For CRM contact count, SaaS can call the existing
`contacts_search` tool and read `total`:

```json
{
  "plan_key": "crm-pro",
  "app_name": "crm",
  "tool_name": "contacts_search",
  "feature_key": "crm:contacts",
  "read_path": "total",
  "call_args": { "limit": 1, "offset": 0 }
}
```

For apps that already expose gauges, the compatibility format is still:

```json
{
  "usage": [
    { "feature_key": "crm:contacts", "quantity": 812 },
    { "feature_key": "crm:seats", "quantity": 4 }
  ]
}
```

`saas_usage_sync` stores those values as current snapshots. It does not
write them to Entitlements' additive `usage_record` stream, because live
gauges such as contact count or storage size can go down.

Each source is synchronized independently with bounded concurrency and a
timeout. Successful complete responses replace the source's prior
generation; failed responses preserve the last good gauges and update the
source failure state. Access checks return `usage_unknown` when a configured
source has never succeeded or is older than its freshness threshold.

SaaS persists quota state per account and feature. The default warning
threshold is 80%; set `metadata.warning_threshold_percent` on a plan limit
to use another value from 1 through 99. Successful pulled or manually
recorded usage updates emit transition-only events:

- `saas.quota.approaching` when usage enters the warning range.
- `saas.quota.reached` when usage equals the limit.
- `saas.quota.exceeded` when usage is above the limit.
- `saas.quota.recovered` when usage moves down to a less severe state.

Repeated usage updates in the same state do not emit duplicate events. Event
payloads include the account, customer, plan, feature, quantity, limit,
percentage, threshold, and previous/current state. Quotas remain scoped to a
SaaS account (tenant); `auth_user_id` identifies its owner but does not make
the quota user-specific.

## Metered Usage Sources (0.22.0)

A usage source marked `metered` is charged, not only compared with limits. No
billing Function per product is needed:

```json
{
  "plan_key": "phone",
  "app_name": "hosting",
  "tool_name": "rental_totals",
  "read_path": "minutes",
  "metered": true,
  "meter": "phone:minutes",
  "meter_source_app": "phones"
}
```

`meter_source_app` (default: `app_name`) and `meter` name a meter of the plan
that has only a `unit_price_id`. The plan needs a wallet (prepaid, or
`credits_unit`). Omitted `metered`, `count_only`, `meter` and
`meter_source_app` keep their stored value.

**The source must return a running total per account that never goes down**,
including resources that were already released. Every minute SaaS charges the
new total minus the last charged total: included usage first, then the wallet.

- The first reading only sets the starting point. A new account is read when
  it is created. A changed `read_path` or `call_args`, or time in which the
  source was not metered, also starts from a new reading.
- Parts of a unit are charged once the unit is complete.
- A total that goes down charges nothing and raises an error. Charging goes on
  when the total is above the last charged one again, or after
  `saas_metered_usage_reset` takes the next reading as a new starting point.
- A failed or unreadable reading charges nothing; the next good one catches up.
- `saas.usage.metering_failed` is sent once per problem: at once for a lower
  total, a refused charge or a missing price, and after 5 failures in a row
  for a source or Credits that does not answer.
- Each charge is saved before Credits is called, with a fixed request id, and
  the new total is saved together with the result. A crash in between is
  finished with the same id, so nothing is charged twice or skipped.
- Suspended accounts are still charged. Cancelled ones are read for one more
  hour (up to a day while the source fails), so the final minutes are charged.
  A plan change charges the last minutes at the old price first.

### When credit runs out

SaaS charges the whole units the account can pay for. The rest stays due and
is taken from the next top-up. The plan's `credit_exhausted` actions run at
once. Set `credit_grace_minutes` in the plan metadata to run
`credit_grace_ended` actions that long after. A top-up that pays for at least
one unit cancels them; the balance is read again right before they run, and
they wait while it cannot be read. `credit_restored` actions then run, for
example to resume a paused service. If the usage still due uses up the top-up,
credit runs out again and a new delay starts.

Actions get `{{credit.meter}}`, `{{credit.exhausted_at}}` and
`{{credit.grace_ends_at}}`. Failed ones are retried. The events are
`saas.credit.exhausted`, `saas.credit.grace_ended` and `saas.credit.restored`.

A frozen wallet, a spending cap or an add-on rule is not a lack of credit:
those charges are refused and reported, the usage stays due, and no credit
actions run.

### Count only

`count_only: true` records what would be charged, including the use of the
allowance, without charging it or running credit actions.
`saas_metered_usage_get` returns the sums (`totals.counted`, and `since`) to
compare with an existing billing Function. Setting `count_only: false` charges
only what comes after the last counted total. Turn the old Function off first,
or both will charge.

## Account and Billing Reporting

`saas_account_get` and `saas_account_list` return the account's nested SaaS
customer and a generic Billing summary. The account and customer retain their
own `created_at` dates. Billing summaries include first and last positive
payment dates, payment and paid-invoice counts, net totals grouped by currency,
the latest linked invoice, and projection freshness/completeness.

Account listing supports `customer_email`, `plan_key`, `status`,
`created_before`, `created_after`, `has_paid`, `paid_since`, `paid_until`,
`last_paid_before`, and `last_paid_after`, plus `limit` and `offset`. Date
filters are RFC3339. For example, callers identify accounts older than two
calendar months by calculating that boundary and passing it as
`created_before`.

Since 0.19.0, `metadata_key` lists accounts that have that top-level metadata
key, and `metadata_key` + `metadata_value` (string, number or boolean) only
those where it equals the value, e.g. which account owns a chosen name. It
filters with `json_extract` on the project's accounts (no index).

### Account metadata (0.19.0)

`saas_account_metadata_set {account_id, metadata}` merges top-level keys into
an existing account's metadata, on any plan and in any status. It is for what
a customer chooses after signup (a name, a region, a display name).

- A `null` value removes the key. An object value replaces that key whole;
  nested objects are not merged.
- Refused keys: those SaaS writes (`checkout_id`, `subscription_id`,
  `checkout_status`, trial, past-due and cancel state, `provisioning`,
  `included_usage_state`, plan change keys, `connections`, `addons`) and the
  first segment of any path a plan's or add-on's actions store results to.
  `saas_checkout_create` drops the same keys from its `metadata`.
- At most 16 KB of JSON per call. Keys can't contain quotes or backslashes.
- The merge is one SQL `UPDATE` (`json_set` / `json_remove`), so keys SaaS
  writes at the same time are kept. An action that read the account before
  this call and stores its result afterwards can still write the whole
  metadata back; avoid setting keys while the account is provisioning.
- Nothing makes a value unique across accounts: reserve it elsewhere first
  (e.g. create the mailbox), then store it here.
- Returns `{account, set, unset}` and emits `saas.account.metadata_changed
  {account_id, set, unset}`. Requires `saas.admin`.

Account metadata is returned by `saas_account_get` and `saas_account_list`;
don't store secrets in it.

Billing remains authoritative. SaaS already consumes Billing invoice lifecycle
events; on a linked invoice event it calls `billing.invoices_get` and replaces
only its local query projection for that invoice and its payments. Listing is
therefore a bounded local query rather than an N+1 set of Billing calls.
`saas_billing_sync` repairs or backfills linked invoices, and the checkout
recovery worker incrementally backfills projections missing after an upgrade.
`billing_sync_pending` and each summary's `data_complete` flag expose unfinished
backfill explicitly.

### Prepaid credit packs

Catalog defines one-time metered prices (`meter_key` + `unit_size`). Use
`saas_credit_pack_checkout_create` to send an account through the generic
Checkout/Billing flow. SaaS stores only the durable linkage and snapshots the
credit quantity; it grants Entitlements credits after a confirmed
`invoice.paid` using `billing:invoice:{invoice_id}:credit_grant`. Refunds append
negative compensating transactions keyed by payment/refund identity.
`saas_credit_balance` and `saas_credit_transactions` are facades over
Entitlements, and `saas_account_get` includes best-effort credits and
entitlement reporting alongside live gauges.

An `invoice.paid` event activates access only after Billing confirms that the
invoice status is actually `paid`. Partial payments update the reporting
projection but leave the subscription and account payment state unchanged.

## Prepaid Plans

`billing_mode: prepaid` accounts are active without a subscription; access
depends on the balance of a Credits wallet. Plan metadata:

| Key | Meaning |
|---|---|
| `credits_unit` | Required. Wallet unit, e.g. `usd` (Credits keeps currencies in micro-units: 1 usd = 1,000,000). |
| `signup_credit` | Optional promo credit granted once at activation (idempotent by `saas:signup:<account>`). |
| `signup_credit_expires_days` | Optional expiry for the signup credit. |
| `low_balance_threshold` | Wallet `low_threshold`; Credits emits `credits.balance.low` below it. |
| `max_output_tokens_estimate` | Output tokens assumed when a request sets no limit (default 4096). |
| `input_estimate_margin_pct` | Percent added to the estimated input tokens when pricing a hold (default 20; 0 turns it off; must not be negative). |
| `credential_provider` | `{app, create_tool, list_tool, revoke_tool}` for account API keys. Defaults to llm's `llm_tokens_*`. |

Activation adds a `credits_wallet` provisioning step (wallet ensure plus the
signup grant). `saas_access_check` also reads the wallet and returns
`allowed: false, reason: no_credit` when nothing is available.

### Meters

`saas_plan_meter_set` links `(plan_key, source_app, meter)` to Catalog
metered prices for `input`, `output`, `cached_input` and `per_request`. SaaS
only links; Catalog owns the prices, and SaaS caches them for the process
because they never change once created. `meter` is usually `model:<name>`;
`model:*` is the plan's default when no exact meter matches. Prices must be
metered, active and in the plan's `credits_unit`.

Catalog stores whole cents, so token prices use a large `unit_size` (for
$0.075 per million tokens: 75 cents per 10,000,000). A price of C cents per
U units costs `C * 10000 / U` micro-units each; every request is rounded up
once to whole micro-units. Cached input tokens are part of the input count
and use the cached price when set, otherwise the input price.

### Admission hook

Account keys point llm's admission hook at SaaS:

- `saas_usage_authorize` — reads `token_metadata.account_id` from a 5-second
  account cache, prices the worst case (estimated input plus the plan's
  `input_estimate_margin_pct`, default 20%, rounded up once; max output; one
  request) and calls `credits_reserve` with reference
  `<source_app>/request/<request_id>` and scope `project:<token_metadata.project>`.
  Returns `{allow: true, admission_ref: <hold_id>, max_output_tokens}` or a
  refusal. `max_output_tokens` is the output limit the hold was priced on: the
  request's own limit, else the plan's `max_output_tokens_estimate` (default
  4096). llm caps the provider request at it, so output never overruns the hold.

  | Reason | HTTP | error_type |
  |---|---|---|
  | No credit (`no_credit`) or cap reached (`cap_reached`) | 429 | `insufficient_quota` |
  | Account not active, wallet frozen, key not linked | 403 | `permission_error` |
  | Model has no price (`no_price`) | 400 | `invalid_request_error` |

- `saas_usage_settle` — prices the actual counts and calls `credits_commit`,
  or `credits_release` when the request failed. Retries are safe: Credits
  deduplicates by hold. If the meter disappeared since authorize, the hold is
  committed in full.

Each call is one cached lookup plus one Credits call: no Entitlements check,
usage sync or CRM. Both are generic: another app with the same hook passes
its own `source_app` (and optionally `meter`) and adds meters for it.

### Account API keys

`saas_account_keys_create` (label, optional `project` such as Production,
optional `prefix`/`scopes`) calls the credential provider with
`metadata: {account_id, project}` and the SaaS admission hook, stores only
the token id, and returns the secret once. `saas_account_keys_list` and
`saas_account_keys_revoke` are scoped to the account. Suspended accounts are
refused at authorize; cancelling an account revokes its keys.

Account spaces (Production / Staging / Development) are not modelled in SaaS:
`project` is a free-text label carried in token metadata and used as the
Credits cap scope, so caps per space work through `credits_caps_set`.

**Other credential providers (0.15.0).** `credential_provider` works on any
plan, not only prepaid ones. `args` are fixed inputs added to every create,
list and revoke call; SaaS's own fields win, and a caller's `scopes` replace
default ones. `arg_names` renames SaaS's fields for providers that call them
something else. `result_paths` say where the create response holds the
key's `id`, `secret` and `display`; without them SaaS reads llm's
`{id, token, display}`. Keys on the API Gateway:

```json
{
  "credential_provider": {
    "app": "api",
    "create_tool": "api_key_create",
    "list_tool": "api_key_list_by_subject",
    "revoke_tool": "api_key_revoke",
    "args": {"api_slug": "apteva", "scopes": ["mail:send", "mail:read"]},
    "arg_names": {"label": "name", "token_id": "id"},
    "result_paths": {"id": "key.id", "secret": "secret", "display": "key.key_prefix"}
  }
}
```

The key's subject is the account (`saas_account` / account id), which the
gateway passes to Functions. A key created without a label is named
`<account slug> key`, on the provider and on the SaaS key row.

`saas_account_get` and `saas_account_list` include the Credits wallet for
prepaid accounts. Top-ups, caps and the statement are called on Credits
directly (`credits_topup_create`, `credits_caps_set`, `credits_entries_list`).

## Included Usage

A plan can include a recurring allowance per meter, such as 60 free minutes
a month (v0.14.0). Set it in the plan metadata:

```json
{
  "included_usage": [
    {"source_app": "telephony", "meter": "call:minutes", "amount": 60, "unit": "minutes", "period": "month"}
  ]
}
```

- `source_app` defaults to `llm`. `meter` matches exactly, or `<kind>:*` as
  a fallback, like plan meters.
- `unit` names the allowance's own Credits wallet for the account. It must
  differ from the plan's `credits_unit` and be unique within the plan
  (use `call_minutes` / `video_minutes` for two minute allowances).
- `period` is `month` (UTC calendar month, the default) or `billing_cycle`
  (the subscription's current period; paid subscription plans only).
  Allowances always expire at the period end (`expires: period_end`).

**Grants.** Each period SaaS calls `credits_grant` into the allowance wallet
with `expires_at` = period end, priority 1 and
`source_ref = saas:included:acct:<account>:meter:<app>/<meter>:period:<start>:plan:<plan>:upto:<amount>`,
so a retry never grants twice. Grants run when an account is activated or
resumed, after a plan change, after a paid renewal, on the first
`saas_usage_authorize` or access check of a new period (so there is no gap
at the period boundary), and from the `included-usage` worker (every 10
minutes, most overdue first, until no account is due). Each account is
checked again at its period end; one whose grant failed or whose billing
cycle has lapsed is retried after 10 minutes, doubling up to 6 hours.
Free plans get calendar-month grants without any payment event.

**Plan changes.** Only the difference over what the period already covers
is added (60 to 100 adds 40). Unused allowance still live from another
period counts toward it: moving from a free plan's month (20 of 60 used) to
a 600-minute billing-cycle plan grants 560, not 600. That carry-over is
fixed when the period is first seen. A downgrade adds nothing and never
takes back credit. Changing a plan's `included_usage` rechecks every account
on the plan, so raising 60 to 90 grants 30 within one worker pass.

**Spending.** Quantity meters report `estimated_quantity` to
`saas_usage_authorize` and `quantity` to `saas_usage_settle`. Authorize
holds what the allowance can cover and prices only the rest from the paid
wallet through the meter's `unit_price_id` (set with `saas_plan_meter_set`).
When the allowance is used up and the plan has no paid price for the meter
(free plans), the request is refused with reason `included_exhausted`.
Paid credit is spent from the plan's wallet (see "Wallets on any plan"
below); a plan without a wallet can use metered usage up to its allowance
only. Without
`estimated_quantity` one unit is assumed, so usage is always tracked.
Quantity holds last `hold_seconds` (default 24 hours, at most 7 days).
Authorize returns `max_quantity`: the allowance left plus what the paid
balance buys at the unit price; stop the session there.

Settle takes the actual quantity from the allowance first, up to what it
has left (never a shortfall on the allowance). The rest is priced at the
unit price and charged to the paid wallet, through the paid hold when there
is one, or directly (also when a hold expired during a long session; Credits
records a shortfall only if the paid balance runs out). Pass `request_id` so
a retried settle replays instead of charging again. Usage past the
allowance with no price (free plans) is returned as `unbilled_quantity`.
The admission ref is `inc:<allowance hold>:<units held>:<paid
hold or 0>`; plain hold ids from earlier versions still settle.

**Reporting.** `saas_account_included_usage` returns, per allowance,
`included`, `used`, `remaining`, `period_start` and `resets_at`, plus the
paid balance (`paid`) for any plan with a wallet ("42 of 60 free minutes
left, resets 1 Dec"). An allowance whose meter has a unit price also returns
`overage`: `{price_micros, unit_amount_cents, unit_size, exact, unit,
quantity_unit, quantity}`, the price per unit as set in Catalog, rounded up
to whole micro-units of `unit` (`exact` is false when rounding happened),
and the units charged past the allowance this period ("then $0.02 per
email; 12 extra emails this month").
`saas_access_check` adds `included_usage`, and a prepaid account with no
paid credit stays allowed while an allowance has units left.
`saas_usage_get` with `account_id` adds `included_usage` and `paid_balance`.

### Wallets on any plan (0.16.0)

A plan has a paid wallet when it is prepaid or its metadata sets
`credits_unit` (for example `"usd"`), so a free or subscription plan can
include an allowance and charge usage past it:

```json
{
  "credits_unit": "usd",
  "included_usage": [
    {"source_app": "mail", "meter": "email:send", "amount": 3000, "unit": "emails"}
  ]
}
```

- `saas_plan_meter_set` works on any plan with a wallet and refuses plans
  without one.
- Activation creates the wallet. Accounts activated before the plan had a
  wallet get it on their first paid charge.
- Customers top up through Credits (`credits_topup_create` on the account's
  `credits_unit` wallet), not through Entitlements credit packs.
- Past the allowance, authorize holds the priced remainder on the wallet;
  an empty wallet is refused with `no_credit`, and a meter with no price
  stays `included_exhausted`.
- Settle returns `overage_quantity`, and each charged unit is counted once
  per period (a retried settle doesn't count it again).

Plan limits' `reset_interval` is deprecated: Entitlements stores it but never
resets usage. Use `included_usage` for recurring allowances.

## Add-ons (0.17.0)

An account can buy add-ons on top of its plan, one by one. An add-on can
sell any mix of a monthly fee, an included allowance with a price per unit
past it, features it turns on and limits it raises.

**Definition.** `saas_addon_upsert` (read with `saas_addon_get`, list with
`saas_addon_list`); only the fields passed change:

```json
{
  "key": "mail", "name": "Mail", "category": "communication",
  "catalog_price_id": 31,
  "credits_unit": "usd",
  "quantity": {"min": 1, "max": 3},
  "included_usage": [{"source_app": "mail", "meter": "email:send", "amount": 3000, "unit": "emails"}],
  "features": ["custom_domain"],
  "limits": {"storage_gb": 10},
  "plans": [],
  "overage_default": {"mode": "pay", "monthly_limit_micros": 5000000},
  "metadata": {"icon": "mail"}
}
```

- `catalog_price_id` is a recurring monthly Catalog price per unit of
  quantity, in `credits_unit`. Leave it out for a free add-on.
- An add-on is offered on plans with a wallet in its `credits_unit`, limited
  to `plans` when set.
- Meters: `saas_plan_meter_set` with `addon_key` instead of `plan_key`. For
  accounts that have the add-on, its price wins over the plan's.
- Actions: `saas_plan_action_add` with `addon_key`, on `addon_activated`,
  `addon_cancelled` and `addon_grace_ended`. Templates also get
  `{{addon.key}}`, `{{addon.quantity}}`, `{{addon.args.*}}`; `store` writes
  account metadata as before (e.g. `metadata.addons.mail`).
- `overage_default` is stored on each account add-on as `settings`; the
  pause/ask/pay rules are not enforced yet.

**Buying.** `saas_account_addon_activate {account_id, addon_key, quantity,
payment, args, idempotency_key}`:

- `payment: "wallet"` (the default when priced) holds the fee for the rest of
  the current period (the subscription's cycle, or the UTC month), runs the
  `addon_activated` actions, then takes it. It renews from the wallet at each
  period end. An empty wallet returns `{activated: false, reason:
  "no_credit", http_status: 402}` and activates nothing. A renewal the wallet
  can't pay starts grace.
- `payment: "card"` adds the add-on as an item on the account's subscription
  (accounts without one must use the wallet). The rest of the cycle is
  prorated; when there is something to pay the result has `checkout_url` and
  status `awaiting_payment`, and the add-on activates on `invoice.paid`.
- A failed action leaves status `failed` with a short `error` and nothing
  charged from the wallet; the same call with the same `idempotency_key`
  retries. A card add-on whose actions fail after payment stays on the
  subscription until it is cancelled (no automatic refund).
- While `active` (or `cancelling`) an add-on grants: its allowance (x
  quantity) is added to the plan's for the same meter, its features are
  granted (Entitlements source `saas_addon`), and each limit is the plan's
  value plus the add-on's x quantity (a plan value of 0, unlimited, stays
  unlimited). `saas_account_included_usage` entries carry `addon_key`,
  `addon_amount` and the add-on's `overage` price.

**Cancelling.** `saas_account_addon_cancel {account_id, addon_key,
at_period_end=true}` runs `addon_cancelled` actions and keeps the add-on
until the period end (`cancelling`; a card item leaves the subscription at
the next cycle, no refund). Then it is in `grace` for the plan's
`cancel_grace_days` (nothing granted, resources kept), then
`addon_grace_ended` actions run and it is `removed`. Buying it again during
grace brings it back with its `metadata.addons` state, without running
`addon_activated` again. The `addons` worker (every 10 minutes) moves
add-ons along and renews wallet add-ons.

**Listing.** `saas_account_addons_list {account_id, available}` returns each
add-on's status (`provisioning`, `awaiting_payment`, `active`, `failed`,
`cancelling`, `grace`, `removed`), quantity, price, payment, period,
settings, the features and limits it grants now, and `state` (account
`metadata.addons.<key>`). `available: true` adds the add-ons the plan can
buy.

**Plan changes.** Card add-on items are resent with the new plan item
(Subscriptions replaces every item on a change), and limits keep the
add-ons' share. Since 0.18.0 a plan change no longer refuses: see below.

**Charges.** `saas_account_charges_list {account_id, since, limit}` lists,
newest first, paid invoices (`plan`, `addon` for card add-ons, `topup` for
wallet top-ups, with `receipt_url`) and wallet charges (`addon` fees, and
`usage` grouped per add-on or meter per day). Rows are `{at, description,
amount_micros, currency, kind, addon_key?, receipt_url?}`. Refunds are not
listed yet.

Events: `saas.addon.activated`, `saas.addon.failed`, `saas.addon.cancelled`,
`saas.addon.grace_ended`.

## Add-ons (0.18.0)

**Past the allowance.** Each account add-on has a rule, starting from the
add-on's `overage_default`:

| mode | past the allowance |
|---|---|
| `pay` | charged to the wallet; `monthly_limit_micros` caps it per period (0 = no cap), then `addon_limit_reached` |
| `ask` | refused with `approval_required` until `saas_account_addon_allow` (rest of the period, or `until`) |
| `pause` | refused with `addon_paused` |

`saas_account_addon_settings_set {account_id, addon_key, mode?,
monthly_limit_micros?}` sets it. The rule belongs to the add-on that prices
the meter (or supplies the whole allowance). Denials carry `addon_key`.
`saas_account_included_usage` entries gain `rule {addon_key, mode,
monthly_limit_micros, spent_micros, allowed, allowed_until}`. The first
request past an allowance in a period emits `saas.usage.exhausted`
`{account_id, source_app, meter, unit, included, period_start, resets_at,
priced, addon_key?, rule?}`, once per account, meter and period.

**Quantity.** `saas_account_addon_update {account_id, addon_key, quantity,
idempotency_key}`. An increase is charged now for the rest of the period:
from the wallet (`updated:false` with a reason when it can't pay), prorated
on the subscription for card add-ons, or a one-off invoice for card add-ons
without a subscription. When the customer must pay it returns
`checkout_url` and `pending`, and applies on `invoice.paid`. A decrease
applies when the paid period ends, with no refund (`pending.at`). Applying
runs `addon_quantity_changed` actions and emits
`saas.addon.quantity_changed`.

**Card add-ons without a subscription.** `payment: card` on an account with
no subscription no longer refuses: SaaS invoices the rest of the period
(`card_mode: invoice`), charges the saved card or returns a payment link
that saves it, and activates on `invoice.paid`. Each next period the worker
invoices the full fee and charges the saved card; the period advances once
paid. A failed charge starts grace; paying that invoice brings the add-on
back without re-running actions.

**Add-ons a plan includes.** Plan `metadata.included_addons` lists add-on
keys or `{key, quantity}`. Accounts on the plan get those add-ons'
allowances, meters, features and limits like bought ones (listed with
`source: plan`, `payment: included`). They can't be bought or cancelled on
that plan. Changing the list re-grants the plan's accounts.

**Plan changes.** Instead of refusing, a completed plan change:
- carries add-ons the target offers (card items move with the plan item);
- cancels add-ons the target doesn't offer at the end of their paid period
  (`addon_cancelled` actions run; `saas.addon.cancelled` has
  `reason: plan_change`);
- retires purchases the target includes (removed, no actions, no more
  charges; the plan keeps granting them).

An add-on the old plan included and the new one doesn't stops granting at
once (recorded as `addon.plan_inclusion_ended`; no grace actions run).
`saas_plan_change_addons {account_id, plan_key}` previews all of this.

**Wallet.** `saas_account_wallet_topup {account_id, amount_cents,
idempotency_key}` starts a paid top-up (Credits `credits_topup_create`;
the credit lands on `invoice.paid`) and returns `checkout_url`; it saves the
card unless `save_payment_method: false`.
`saas_account_wallet_settings_set {account_id, low_threshold_micros?,
auto_topup?: {enabled, amount_cents, below_micros?}}` sets the low-balance
threshold and automatic top-up (Credits `auto_reload`, charged to the saved
card).

**List.** `saas_account_addons_list` entries add `description`,
`catalog_price_id`, `definition_metadata`, `rule` and `pending`.

## Transactional Email

When the optional messaging app is installed, SaaS emails the account owner
at four points: the hosted payment link when a manual-collection cycle (or an
automatic-collection fallback without a reusable payment method) creates one,
a receipt when an invoice is paid, a failed-payment notice on
`invoice.payment_failed` and `invoice.payment_action_required` (voided and
refunded invoices are operator actions and stay silent), and a trial-ending
reminder swept every 10 minutes for active accounts whose `trial_ends_at`
falls within the next 48 hours.

Prepaid accounts also get a low-balance notice on `credits.balance.low` (at
most one per account per day) and a top-up receipt on `credits.topup.paid`.

Every send is best-effort and never blocks payment collection or activation.

Since v0.13.1 every email is first stored in an outbox (`saas_email_outbox`),
then sent through `messaging.send_message` with `channel: "email"`, the
owner's plain address and an idempotency key:

- **Sender.** Set `email_from` (and optionally `email_from_name`) in the
  plan metadata. Without it, messaging uses the project's default email
  sender. Either way the address must be a verified, sending-enabled sender
  in messaging for that project, or the send fails.
- **Outcome.** A messaging status of `failed` (or an error) is recorded as
  `notification.failed`; anything else, including `pending`, is recorded as
  `notification.sent`. A `pending` email is never retried, so the customer
  never gets it twice.
- **Retries.** The `email-outbox` worker (every 2 minutes) retries failed
  emails with backoff from 2 minutes up to 6 hours, and gives up after 10
  attempts (outbox status `abandoned`). After an error it reuses the same
  idempotency key; after a stored `failed` message it uses `<key>:retry:N`,
  because messaging returns the stored failed row for a repeated key.

The trial reminder marks `trial_reminder_sent_at` in account metadata once
delivered; failed attempts are throttled to one per six hours until the
window closes, on top of the outbox backoff.

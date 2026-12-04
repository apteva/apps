package main

import (
	"database/sql"
	"encoding/json"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

// v0.21.2: a paid account's default cancel waits for the period end, even
// when its metadata still says awaiting_payment.

// paidPeriodEndAccount checks out and pays a plan that cancels at period end,
// with an account_active action that stores a value and an account_cancelled
// action.
func paidPeriodEndAccount(t *testing.T, pf *platformStub) (*App, *sdk.AppCtx, *sql.DB, *Account, *Account) {
	t.Helper()
	ctx, db := newTestCtx(t, pf)
	app := &App{}
	setupPaidCRMPlan(t, app, ctx)
	if _, err := app.toolPlanUpsert(ctx, map[string]any{
		"key": "crm-pro", "name": "CRM Pro", "billing_mode": "paid", "catalog_product_id": 7001, "catalog_price_id": 8001,
		"subscription_required": true, "metadata": map[string]any{"cancel_at_period_end": true},
	}); err != nil {
		t.Fatal(err)
	}
	for _, action := range []map[string]any{
		{"plan_key": "crm-pro", "event": "account_active", "app_name": "containers", "tool_name": "containers_create",
			"args": map[string]any{"name": "{{account.slug}}", "image": "nginx"}, "store": map[string]any{"metadata.workload_id": "workload.id"}},
		{"plan_key": "crm-pro", "event": "account_cancelled", "app_name": "containers", "tool_name": "containers_destroy",
			"args": map[string]any{"workload_id": "{{account.metadata.workload_id}}"}},
	} {
		if _, err := app.toolPlanActionAdd(ctx, action); err != nil {
			t.Fatal(err)
		}
	}
	out, err := app.toolCheckoutCreate(ctx, map[string]any{"owner_email": "buyer@example.com", "slug": "buyer", "plan_key": "crm-pro"})
	if err != nil {
		t.Fatal(err)
	}
	before := mustSingleAccount(t, db) // snapshot taken before the payment
	checkout := out.(map[string]any)["checkout"].(*Checkout)
	if _, err := app.toolCheckoutMarkPaid(ctx, map[string]any{"checkout_id": checkout.ID, "amount_cents": 2900, "method": "manual"}); err != nil {
		t.Fatal(err)
	}
	return app, ctx, db, before, mustSingleAccount(t, db)
}

// The race seen on prod: a fulfillment that started before the payment
// stores its output after the checkout completed. It must not put
// checkout_status back to awaiting_payment.
func TestV0212_StaleFulfillmentStoreKeepsCheckoutActive(t *testing.T) {
	pf := paidInvoicePlatformStub()
	app, ctx, db, before, _ := paidPeriodEndAccount(t, pf)
	defer db.Close()
	if strArg(mapFromAny(before.Metadata), "checkout_status") != "awaiting_payment" {
		t.Fatalf("snapshot checkout_status=%v", mapFromAny(before.Metadata)["checkout_status"])
	}
	action := PlanAction{Store: json.RawMessage(`{"metadata.tenant_id":"tenant.id"}`)}
	if err := app.applyFulfillmentStore(ctx, "proj-test", before, action, map[string]any{"tenant": map[string]any{"id": "htn_1"}}); err != nil {
		t.Fatal(err)
	}
	meta := mapFromAny(mustSingleAccount(t, db).Metadata)
	if strArg(meta, "checkout_status") != "active" || strArg(meta, "tenant_id") != "htn_1" || strArg(meta, "workload_id") == "" {
		t.Fatalf("metadata after stale store=%v", meta)
	}
}

func assertScheduledPeriodEndCancel(t *testing.T, app *App, ctx *sdk.AppCtx, db *sql.DB, pf *platformStub, acct *Account) {
	t.Helper()
	before := len(pf.calls)
	out, err := app.toolAccountCancel(ctx, map[string]any{"account_id": acct.ID, "reason": "customer asked"})
	if err != nil {
		t.Fatal(err)
	}
	if !boolArg(out.(map[string]any), "scheduled") {
		t.Fatalf("paid account cancel must be scheduled: %+v", out)
	}
	calls := subscriptionCancelCalls(pf.calls[before:])
	if len(calls) != 1 || calls[0].Input["at_period_end"] != true {
		t.Fatalf("cancel calls=%+v", calls)
	}
	stored := mustSingleAccount(t, db)
	if stored.Status != StatusActive {
		t.Fatalf("account status=%s, want active until period end", stored.Status)
	}
	if hasCall(pf.calls[before:], "containers:containers_destroy") || len(voidCalls(pf.calls[before:])) != 0 {
		t.Fatalf("cancel actions or voids ran before the period end: %+v", pf.calls[before:])
	}
}

// The reporter's test: a paid account on a cancel-at-period-end plan,
// cancelled without immediate.
func TestV0212_PaidAccountDefaultCancelWaitsForPeriodEnd(t *testing.T) {
	pf := paidInvoicePlatformStub()
	app, ctx, db, _, acct := paidPeriodEndAccount(t, pf)
	defer db.Close()
	assertScheduledPeriodEndCancel(t, app, ctx, db, pf, acct)
}

// Same, for accounts already hit by the race: metadata says awaiting_payment
// but the invoice was paid.
func TestV0212_PaidAccountWithStaleMetadataStillWaitsForPeriodEnd(t *testing.T) {
	pf := paidInvoicePlatformStub()
	app, ctx, db, _, acct := paidPeriodEndAccount(t, pf)
	defer db.Close()
	if _, err := db.Exec(`UPDATE saas_accounts SET metadata_json=json_set(metadata_json, '$.checkout_status', 'awaiting_payment') WHERE id=?`, acct.ID); err != nil {
		t.Fatal(err)
	}
	acct = mustSingleAccount(t, db)
	if !accountAwaitingFirstPayment(acct) || dbAccountAwaitingFirstPayment(db, "proj-test", acct) {
		t.Fatal("the durable check must see the paid invoice")
	}
	assertScheduledPeriodEndCancel(t, app, ctx, db, pf, acct)
}

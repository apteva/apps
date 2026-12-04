package main

import (
	"database/sql"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

// v0.21.1: an account cancelled now cancels its subscription now and voids
// its unpaid invoices.

// awaitingPaymentAccount seeds an account in its first paid checkout: the
// checkout and commerce operation wait for invoice 285.
func awaitingPaymentAccount(t *testing.T, app *App, ctx *sdk.AppCtx, db *sql.DB, slug string, atPeriodEnd bool) *Account {
	t.Helper()
	acct := cancelTestAccount(t, app, ctx, db, slug, 19, boolPtr(atPeriodEnd))
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT OR IGNORE INTO saas_customers (id, project_id, email, billing_customer_id) VALUES (501, 'proj-test', 'o@example.com', 501)`)
	exec(`UPDATE saas_accounts SET metadata_json=json_set(metadata_json, '$.checkout_status', 'awaiting_payment') WHERE id=?`, acct.ID)
	exec(`INSERT INTO saas_checkouts (id, project_id, idempotency_key, request_fingerprint, customer_id, account_id, plan_key, slug, owner_email, subscription_id, invoice_id, status)
		VALUES ('chk_`+slug+`', 'proj-test', 'k-`+slug+`', 'f', 501, ?, ?, ?, 'o@example.com', 19, 285, 'awaiting_payment')`, acct.ID, acct.PlanKey, slug)
	exec(`INSERT INTO saas_commerce_operations (project_id, operation_key, account_id, subscription_id, cycle_id, billing_customer_id, invoice_id, checkout_id, status)
		VALUES ('proj-test', 'subscription:19:cycle:1', ?, 19, 1, 501, 285, 'chk_`+slug+`', 'awaiting_payment')`, acct.ID)
	fresh, err := dbAccountGet(db, "proj-test", acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	return fresh
}

func checkoutStatus(t *testing.T, db *sql.DB, id string) string {
	t.Helper()
	var s string
	if err := db.QueryRow(`SELECT status FROM saas_checkouts WHERE id=?`, id).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func opStatus(t *testing.T, db *sql.DB, invoiceID int64) string {
	t.Helper()
	var s string
	if err := db.QueryRow(`SELECT status FROM saas_commerce_operations WHERE invoice_id=?`, invoiceID).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func voidCalls(calls []callAppCall) []int64 {
	var ids []int64
	for _, c := range calls {
		if c.App == "billing" && c.Tool == "invoices_void" {
			ids = append(ids, int64FromAny(c.Input["invoice_id"]))
		}
	}
	return ids
}

// 1. immediate:true on a plan that cancels at period end cancels now.
func TestV0211_ImmediateCancelOverridesPlanPeriodEnd(t *testing.T) {
	pf := &platformStub{}
	ctx, db := newTestCtx(t, pf)
	defer db.Close()
	app := &App{}
	acct := cancelTestAccount(t, app, ctx, db, "imm", 701, boolPtr(true))
	out, err := app.toolAccountCancel(ctx, map[string]any{"account_id": acct.ID, "immediate": true})
	if err != nil {
		t.Fatal(err)
	}
	calls := subscriptionCancelCalls(pf.calls)
	if len(calls) != 1 || calls[0].Input["at_period_end"] != false {
		t.Fatalf("immediate cancel must cancel now: %+v", calls)
	}
	state := mapFromAny(out.(map[string]any)["subscription_cancel"])
	if state["at_period_end"] != false || strArg(state, "status") != subscriptionCancelDone {
		t.Fatalf("state=%+v", state)
	}
}

// 2. An account that never paid its first invoice is cancelled now, even
// without immediate and on a plan that cancels at period end.
func TestV0211_UnpaidFirstInvoiceCancelsNow(t *testing.T) {
	pf := &platformStub{}
	ctx, db := newTestCtx(t, pf)
	defer db.Close()
	app := &App{}
	acct := awaitingPaymentAccount(t, app, ctx, db, "unpaid", true)
	out, err := app.toolAccountCancel(ctx, map[string]any{"account_id": acct.ID})
	if err != nil {
		t.Fatal(err)
	}
	if boolArg(out.(map[string]any), "scheduled") {
		t.Fatalf("an unpaid account must not keep a scheduled cancel: %+v", out)
	}
	stored, _ := dbAccountGet(db, "proj-test", acct.ID)
	if stored.Status != StatusCancelled {
		t.Fatalf("status=%s", stored.Status)
	}
	calls := subscriptionCancelCalls(pf.calls)
	if len(calls) != 1 || calls[0].Input["at_period_end"] != false {
		t.Fatalf("unpaid account must cancel its subscription now: %+v", calls)
	}
}

// 3+4. Cancel now cancels the payment session, voids the unpaid invoice,
// closes the checkout and the commerce operation, and logs the voided ids.
func TestV0211_CancelNowVoidsUnpaidInvoiceAndClosesCheckout(t *testing.T) {
	pf := &platformStub{}
	ctx, db := newTestCtx(t, pf)
	defer db.Close()
	app := &App{}
	acct := awaitingPaymentAccount(t, app, ctx, db, "void", false)
	if _, err := app.toolAccountCancel(ctx, map[string]any{"account_id": acct.ID, "immediate": true}); err != nil {
		t.Fatal(err)
	}
	if countCalls(pf.calls, "billing", "invoices_cancel_payment") != 1 {
		t.Fatalf("payment session not cancelled: %+v", pf.calls)
	}
	if ids := voidCalls(pf.calls); len(ids) != 1 || ids[0] != 285 {
		t.Fatalf("void calls=%v", ids)
	}
	if s := checkoutStatus(t, db, "chk_void"); s != commerceStatusCancelled {
		t.Fatalf("checkout status=%s", s)
	}
	if s := opStatus(t, db, 285); s != commerceStatusCancelled {
		t.Fatalf("op status=%s", s)
	}
	stored, _ := dbAccountGet(db, "proj-test", acct.ID)
	if strArg(mapFromAny(stored.Metadata), "checkout_status") != commerceStatusCancelled {
		t.Fatalf("account checkout_status=%v", mapFromAny(stored.Metadata)["checkout_status"])
	}
	var payload string
	if err := db.QueryRow(`SELECT payload_json FROM saas_events WHERE account_id=? AND event_type='subscription.cancel_requested'`, acct.ID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if !jsonContains(payload, `"voided_invoice_ids":[285]`) {
		t.Fatalf("event payload=%s", payload)
	}
}

// 5. A void failure leaves the cancel failed; the sweep retries it now, not
// at period end.
func TestV0211_VoidFailureRetriedBySweepWithSameDecision(t *testing.T) {
	pf := &platformStub{failures: map[string]int{"billing:invoices_void": 1}}
	ctx, db := newTestCtx(t, pf)
	defer db.Close()
	app := &App{}
	acct := awaitingPaymentAccount(t, app, ctx, db, "retry", true)
	out, err := app.toolAccountCancel(ctx, map[string]any{"account_id": acct.ID, "immediate": true})
	if err != nil {
		t.Fatal(err)
	}
	state := mapFromAny(out.(map[string]any)["subscription_cancel"])
	if strArg(state, "status") != subscriptionCancelFailed || state["at_period_end"] != false {
		t.Fatalf("first attempt state=%+v", state)
	}
	if err := app.retryPendingSubscriptionCancels(ctx); err != nil {
		t.Fatal(err)
	}
	stored, _ := dbAccountGet(db, "proj-test", acct.ID)
	state = subscriptionCancelState(stored)
	if strArg(state, "status") != subscriptionCancelDone {
		t.Fatalf("sweep state=%+v", state)
	}
	calls := subscriptionCancelCalls(pf.calls)
	if len(calls) != 2 || calls[1].Input["at_period_end"] != false {
		t.Fatalf("retry must keep the cancel now: %+v", calls)
	}
	if ids := voidCalls(pf.calls); len(ids) != 2 {
		t.Fatalf("void calls=%v", ids)
	}
}

// An immediate cancel after a cancel scheduled at period end cancels now.
func TestV0211_ImmediateAfterScheduledCancel(t *testing.T) {
	pf := &platformStub{}
	ctx, db := newTestCtx(t, pf)
	defer db.Close()
	app := &App{}
	acct := cancelTestAccount(t, app, ctx, db, "sched", 702, boolPtr(true))
	out, err := app.toolAccountCancel(ctx, map[string]any{"account_id": acct.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !boolArg(out.(map[string]any), "scheduled") {
		t.Fatalf("expected a scheduled cancel: %+v", out)
	}
	if _, err := app.toolAccountCancel(ctx, map[string]any{"account_id": acct.ID, "immediate": true}); err != nil {
		t.Fatal(err)
	}
	calls := subscriptionCancelCalls(pf.calls)
	if len(calls) != 2 || calls[0].Input["at_period_end"] != true || calls[1].Input["at_period_end"] != false {
		t.Fatalf("cancel calls=%+v", calls)
	}
	stored, _ := dbAccountGet(db, "proj-test", acct.ID)
	if stored.Status != StatusCancelled || subscriptionCancelState(stored)["at_period_end"] != false {
		t.Fatalf("status=%s state=%+v", stored.Status, subscriptionCancelState(stored))
	}
	// A repeated immediate cancel after that sends nothing more.
	if _, err := app.toolAccountCancel(ctx, map[string]any{"account_id": acct.ID, "immediate": true}); err != nil {
		t.Fatal(err)
	}
	if n := len(subscriptionCancelCalls(pf.calls)); n != 2 {
		t.Fatalf("calls=%d after done", n)
	}
}

// Paid invoices are never voided.
func TestV0211_PaidInvoiceLeftAlone(t *testing.T) {
	pf := &platformStub{invoiceStatusByID: map[int64]string{285: "paid"}}
	ctx, db := newTestCtx(t, pf)
	defer db.Close()
	app := &App{}
	acct := awaitingPaymentAccount(t, app, ctx, db, "paid", false)
	if _, err := app.toolAccountCancel(ctx, map[string]any{"account_id": acct.ID, "immediate": true}); err != nil {
		t.Fatal(err)
	}
	if ids := voidCalls(pf.calls); len(ids) != 0 || countCalls(pf.calls, "billing", "invoices_cancel_payment") != 0 {
		t.Fatalf("paid invoice touched: %+v", pf.calls)
	}
}

// A payment that lands after the cancel does not reactivate the account or
// its subscription; it is flagged for a refund.
func TestV0211_PaymentAfterCancelDoesNotReactivate(t *testing.T) {
	pf := &platformStub{}
	ctx, db := newTestCtx(t, pf)
	defer db.Close()
	app := &App{}
	acct := awaitingPaymentAccount(t, app, ctx, db, "late", false)
	// Payment succeeded at the provider just before the cancel.
	pf.failureMessages = map[string]string{"billing:invoices_cancel_payment": "payment already succeeded and has been reconciled"}
	if _, err := app.toolAccountCancel(ctx, map[string]any{"account_id": acct.ID, "immediate": true}); err != nil {
		t.Fatal(err)
	}
	if len(voidCalls(pf.calls)) != 0 {
		t.Fatal("a paid invoice must not be voided")
	}
	pf.invoiceGetStatus = "paid"
	pf.invoiceGetAmountPaid = 2900
	pf.invoiceGetTotal = 2900
	before := len(pf.calls)
	if err := app.handleInvoicePaid(ctx, sdk.Event{Event: "invoice.paid", ProjectID: "proj-test", Data: map[string]any{"id": 285}}); err != nil {
		t.Fatal(err)
	}
	for _, c := range pf.calls[before:] {
		if c.Tool == "subscriptions_update_status" || c.Tool == "subscriptions_resume" {
			t.Fatalf("paid-after-cancel must not touch the subscription: %+v", c)
		}
	}
	stored, _ := dbAccountGet(db, "proj-test", acct.ID)
	if stored.Status != StatusCancelled {
		t.Fatalf("status=%s", stored.Status)
	}
	if s := opStatus(t, db, 285); s != commerceStatusPaidAfterCancel {
		t.Fatalf("op status=%s", s)
	}
	var n int
	_ = db.QueryRow(`SELECT count(*) FROM saas_events WHERE account_id=? AND event_type='invoice.paid_after_cancel'`, acct.ID).Scan(&n)
	if n != 1 {
		t.Fatalf("paid_after_cancel events=%d", n)
	}
	// Redelivery records nothing new.
	if err := app.handleInvoicePaid(ctx, sdk.Event{Event: "invoice.paid", ProjectID: "proj-test", Data: map[string]any{"id": 285}}); err != nil {
		t.Fatal(err)
	}
	_ = db.QueryRow(`SELECT count(*) FROM saas_events WHERE account_id=? AND event_type='invoice.paid_after_cancel'`, acct.ID).Scan(&n)
	if n != 1 {
		t.Fatalf("paid_after_cancel events after redelivery=%d", n)
	}
}

// The invoice.voided event from our own void does not move the cancelled
// account or its subscription to past_due.
func TestV0211_VoidedEventKeepsAccountCancelled(t *testing.T) {
	pf := &platformStub{}
	ctx, db := newTestCtx(t, pf)
	defer db.Close()
	app := &App{}
	acct := awaitingPaymentAccount(t, app, ctx, db, "voidevt", false)
	if _, err := app.toolAccountCancel(ctx, map[string]any{"account_id": acct.ID, "immediate": true}); err != nil {
		t.Fatal(err)
	}
	pf.invoiceGetStatus = "void"
	before := len(pf.calls)
	if err := app.handleInvoiceCollectionFailed(ctx, sdk.Event{Event: "invoice.voided", ProjectID: "proj-test", Data: map[string]any{"id": 285}}); err != nil {
		t.Fatal(err)
	}
	for _, c := range pf.calls[before:] {
		if c.Tool == "subscriptions_update_status" {
			t.Fatalf("voided event moved the subscription: %+v", c)
		}
	}
	stored, _ := dbAccountGet(db, "proj-test", acct.ID)
	if stored.Status != StatusCancelled {
		t.Fatalf("status=%s", stored.Status)
	}
}

func jsonContains(payload, fragment string) bool {
	return strings.Contains(strings.ReplaceAll(payload, " ", ""), fragment)
}

package main

import (
	"encoding/json"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// SaaS v0.18.0: rules past an add-on's allowance, quantity changes, card
// add-ons without a subscription, add-ons a plan includes, plan changes that
// carry or cancel add-ons, and wallet top-ups.

func (e *addonEnv) authorize(id string, n int64) map[string]any {
	e.t.Helper()
	out, err := e.app.toolUsageAuthorize(e.ctx, map[string]any{"request_id": id, "source_app": "mail", "meter": "email:send", "estimated_quantity": n, "token_metadata": map[string]any{"account_id": e.acct.ID}})
	if err != nil {
		e.t.Fatal(err)
	}
	return asMap(e.t, out)
}

func (e *addonEnv) row() *AccountAddon {
	e.t.Helper()
	row, err := dbAccountAddonGet(e.ctx.AppDB(), projectID(e.ctx, nil), e.acct.ID, "mail")
	if err != nil || row == nil {
		e.t.Fatalf("row=%v err=%v", row, err)
	}
	return row
}

func (e *addonEnv) settings(args map[string]any) {
	e.t.Helper()
	args["account_id"], args["addon_key"] = e.acct.ID, "mail"
	if _, err := e.app.toolAccountAddonSettingsSet(e.ctx, args); err != nil {
		e.t.Fatal(err)
	}
}

func (e *addonEnv) update(idem string, quantity int64) map[string]any {
	e.t.Helper()
	out, err := e.app.toolAccountAddonUpdate(e.ctx, map[string]any{"account_id": e.acct.ID, "addon_key": "mail", "quantity": quantity, "idempotency_key": idem})
	if err != nil {
		e.t.Fatal(err)
	}
	return asMap(e.t, out)
}

func (e *addonEnv) payInvoice(id int64) {
	e.t.Helper()
	e.pf.invoices[id] = "paid"
	if err := e.app.handleInvoicePaid(e.ctx, sdk.Event{Event: "invoice.paid", ProjectID: projectID(e.ctx, nil), Data: map[string]any{"id": id}}); err != nil {
		e.t.Fatal(err)
	}
}

func TestV0180_PauseAndExhaustedEvent(t *testing.T) {
	e := setupAddons(t, nil)
	recorder := tk.NewEmitRecorder()
	e.ctx.SetEmitter(recorder)
	e.activate("buy-1", nil)
	e.pf.usdAvail = 100_000_000
	e.settings(map[string]any{"mode": "pause"})
	e.sendEmails("all", 3000)
	if a := e.authorize("one-more", 1); a["allow"] != false || a["reason"] != "addon_paused" || a["addon_key"] != "mail" {
		t.Fatalf("authorize=%v", a)
	}
	_ = e.authorize("again", 1)
	events := recorder.EventsByTopic("saas.usage.exhausted")
	if len(events) != 1 {
		t.Fatalf("exhausted events=%d", len(events))
	}
	if d := mapFromAny(events[0].Data); d["addon_key"] != "mail" || d["rule"] != "pause" || d["meter"] != "email:send" {
		t.Fatalf("payload=%v", d)
	}
	if rule := e.included()["rule"].(map[string]any); rule["mode"] != "pause" {
		t.Fatalf("rule=%v", rule)
	}
}

func TestV0180_AskThenAllow(t *testing.T) {
	e := setupAddons(t, nil)
	e.activate("buy-1", nil)
	e.pf.usdAvail = 100_000_000
	e.settings(map[string]any{"mode": "ask"})
	e.sendEmails("all", 3000)
	if a := e.authorize("r1", 1); a["allow"] != false || a["reason"] != "approval_required" {
		t.Fatalf("authorize=%v", a)
	}
	if rule := e.included()["rule"].(map[string]any); rule["allowed"] != false {
		t.Fatalf("rule=%v", rule)
	}
	out, err := e.app.toolAccountAddonAllow(e.ctx, map[string]any{"account_id": e.acct.ID, "addon_key": "mail"})
	if err != nil {
		t.Fatal(err)
	}
	if rule := asMap(t, out)["rule"].(addonRule); rule.AllowedUntil != "2027-01-01T00:00:00Z" {
		t.Fatalf("allow=%v", rule)
	}
	if a := e.authorize("r2", 1); a["allow"] != true {
		t.Fatalf("authorize after allow=%v", a)
	}
	// The approval ends with the period.
	e.set(time.Date(2027, 1, 1, 0, 0, 1, 0, time.UTC))
	if rule := parseAddonRule(e.row().Settings); rule.Mode != "ask" || rule.AllowedUntil > "2027-01-01T00:00:01Z" {
		t.Fatalf("rule=%+v", rule)
	}
}

func TestV0180_PayUpToMonthlyLimit(t *testing.T) {
	e := setupAddons(t, nil) // overage_default: pay up to $5
	e.activate("buy-1", nil)
	e.pf.usdAvail = 100_000_000
	e.sendEmails("all", 3000)
	e.sendEmails("over", 200) // $4.00 past the allowance
	if a := e.authorize("too-much", 51); a["allow"] != false || a["reason"] != "addon_limit_reached" {
		t.Fatalf("authorize=%v", a)
	}
	if a := e.authorize("fits", 50); a["allow"] != true {
		t.Fatalf("authorize=%v", a)
	}
	rule := e.included()["rule"].(map[string]any)
	if rule["spent_micros"] != int64(4_000_000) || rule["monthly_limit_micros"] != int64(5_000_000) {
		t.Fatalf("rule=%v", rule)
	}
	// No limit: anything the wallet covers.
	e.settings(map[string]any{"monthly_limit_micros": 0})
	if a := e.authorize("no-limit", 500); a["allow"] != true {
		t.Fatalf("authorize=%v", a)
	}
}

func TestV0180_WalletQuantityIncreaseAndDecrease(t *testing.T) {
	e := setupAddons(t, nil)
	recorder := tk.NewEmitRecorder()
	e.ctx.SetEmitter(recorder)
	if _, err := e.app.toolPlanActionAdd(e.ctx, map[string]any{"addon_key": "mail", "event": "addon_quantity_changed", "app_name": "mailer", "tool_name": "quantity_changed",
		"args": map[string]any{"quantity": "{{addon.quantity}}"}}); err != nil {
		t.Fatal(err)
	}
	e.activate("buy-1", nil)
	e.pf.usdAvail = 10_000_000
	res := e.update("q2", 2)
	// One more unit for 16 of 31 days: 2,580,646 micros.
	if res["updated"] != true || res["quantity"] != int64(2) || res["receipt"].(map[string]any)["amount_micros"] != int64(2_580_646) || e.pf.usdAvail != 10_000_000-2_580_646 {
		t.Fatalf("update=%v usd=%d", res, e.pf.usdAvail)
	}
	if e.included()["included"] != int64(6000) || e.pf.limits["storage_gb"] != 25 {
		t.Fatalf("included=%v storage=%d", e.included()["included"], e.pf.limits["storage_gb"])
	}
	if calls := e.actionCalls("quantity_changed"); len(calls) != 1 || int64FromAny(calls[0].Input["quantity"]) != 2 {
		t.Fatalf("actions=%v", calls)
	}
	if len(recorder.EventsByTopic("saas.addon.quantity_changed")) != 1 {
		t.Fatal("no quantity_changed event")
	}
	// Same key: nothing charged again.
	before := e.pf.usdAvail
	e.update("q2", 2)
	if e.pf.usdAvail != before {
		t.Fatal("replay charged again")
	}
	// A decrease waits for the period end, then the renewal charges 1 unit.
	res = e.update("q1", 1)
	if res["quantity"] != int64(2) || res["pending"].(map[string]any)["kind"] != "decrease" {
		t.Fatalf("decrease=%v", res)
	}
	e.pf.usdAvail = 10_000_000
	e.set(time.Date(2027, 1, 1, 0, 5, 0, 0, time.UTC))
	if err := e.app.runAddons(e.ctx); err != nil {
		t.Fatal(err)
	}
	if row := e.row(); row.Quantity != 1 || row.PeriodEnd != "2027-02-01T00:00:00Z" || e.pf.usdAvail != 5_000_000 {
		t.Fatalf("row=%+v usd=%d", row, e.pf.usdAvail)
	}
}

func TestV0180_QuantityIncreaseEmptyWallet(t *testing.T) {
	e := setupAddons(t, nil)
	e.activate("buy-1", nil)
	e.pf.usdAvail = 0
	if res := e.update("q2", 2); res["updated"] != false || res["reason"] == "" {
		t.Fatalf("update=%v", res)
	}
	if e.row().Quantity != 1 {
		t.Fatal("quantity changed without payment")
	}
	if _, err := e.app.toolAccountAddonUpdate(e.ctx, map[string]any{"account_id": e.acct.ID, "addon_key": "mail", "quantity": 4, "idempotency_key": "q4"}); err == nil {
		t.Fatal("quantity above max")
	}
}

func TestV0180_CardQuantityOnSubscription(t *testing.T) {
	e := setupAddons(t, nil)
	if _, err := e.ctx.AppDB().Exec(`UPDATE saas_accounts SET subscription_id=55 WHERE id=?`, e.acct.ID); err != nil {
		t.Fatal(err)
	}
	e.acct.SubscriptionID = ptrInt64(55)
	e.pf.subPeriod = [2]string{"2026-12-01T00:00:00Z", "2027-01-01T00:00:00Z"}
	e.activate("card-1", map[string]any{"payment": "card"}) // nothing to pay (chargeCents 0)
	if e.addonStatus() != AddonActive || e.row().CardMode != cardModeSubscription {
		t.Fatalf("status=%s mode=%s", e.addonStatus(), e.row().CardMode)
	}
	e.pf.chargeCents = 258
	res := e.update("q3", 3)
	if res["updated"] != false || res["checkout_url"] != "https://pay.example/inv" || e.row().Quantity != 1 {
		t.Fatalf("update=%v", res)
	}
	invoiceID := int64FromAny(res["pending"].(map[string]any)["invoice_id"])
	e.payInvoice(invoiceID)
	if row := e.row(); row.Quantity != 3 || row.pending().Kind != "" {
		t.Fatalf("row=%+v", row)
	}
	var mailQty int64
	for _, it := range e.pf.items {
		if strFromAny(mapFromAny(it["metadata"])["saas_addon_key"]) == "mail" {
			mailQty = int64FromAny(it["quantity"])
		}
	}
	if mailQty != 3 {
		t.Fatalf("subscription items=%v", e.pf.items)
	}
}

func TestV0180_CardWithoutSubscription(t *testing.T) {
	e := setupAddons(t, nil)
	res := e.activate("card-1", map[string]any{"payment": "card"})
	if res["activated"] != false || res["checkout_url"] != "https://pay.example/inv" || e.row().CardMode != cardModeInvoice {
		t.Fatalf("activate=%v", res)
	}
	invoiceID := int64PtrValue(e.row().InvoiceID)
	// The payment link saves the card for later periods.
	var linkInput map[string]any
	for _, c := range e.pf.calls {
		if c.Tool == "invoices_send_payment_link" {
			linkInput = c.Input
		}
		if c.Tool == "invoices_create_from_prepared_lines" {
			line := mapFromAny(sliceFromAny(c.Input["line_items"])[0])
			if int64FromAny(line["unit_price_cents"]) != 259 {
				t.Fatalf("first invoice line=%v", line)
			}
		}
	}
	if linkInput["save_payment_method"] != true {
		t.Fatalf("link=%v", linkInput)
	}
	e.payInvoice(invoiceID)
	if e.addonStatus() != AddonActive || len(e.actionCalls("activated")) != 1 {
		t.Fatalf("status=%s", e.addonStatus())
	}
	// January: the saved card pays the renewal invoice.
	e.pf.collectOK = true
	e.set(time.Date(2027, 1, 1, 0, 5, 0, 0, time.UTC))
	if err := e.app.runAddons(e.ctx); err != nil {
		t.Fatal(err)
	}
	if row := e.row(); row.Status != AddonActive || row.PeriodEnd != "2027-02-01T00:00:00Z" || row.pending().Kind != "" {
		t.Fatalf("row=%+v", row)
	}
	// February: the charge fails -> grace; paying the invoice brings it back.
	e.pf.collectOK = false
	e.set(time.Date(2027, 2, 1, 0, 5, 0, 0, time.UTC))
	if err := e.app.runAddons(e.ctx); err != nil {
		t.Fatal(err)
	}
	row := e.row()
	if row.Status != AddonGrace || row.pending().Kind != "renewal" {
		t.Fatalf("row=%+v", row)
	}
	e.payInvoice(row.pending().InvoiceID)
	if row := e.row(); row.Status != AddonActive || row.PeriodEnd != "2027-03-01T00:00:00Z" || len(e.actionCalls("activated")) != 1 {
		t.Fatalf("row=%+v", row)
	}
	// Cancelling doesn't touch any subscription.
	if _, err := e.app.toolAccountAddonCancel(e.ctx, map[string]any{"account_id": e.acct.ID, "addon_key": "mail"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range e.pf.calls {
		if c.Tool == "subscription_changes_create" {
			t.Fatalf("subscription change for an invoice-billed add-on: %v", c.Input)
		}
	}
}

func TestV0180_PlanIncludedAddon(t *testing.T) {
	e := setupAddons(t, nil)
	if _, err := e.app.toolPlanUpsert(e.ctx, map[string]any{"key": "go", "name": "Go", "metadata": map[string]any{"credits_unit": "usd", "included_addons": []any{"nope"}}}); err == nil {
		t.Fatal("unknown included add-on")
	}
	if _, err := e.app.toolPlanUpsert(e.ctx, map[string]any{"key": "go", "name": "Go", "metadata": map[string]any{"credits_unit": "usd", "cancel_grace_days": 7, "included_addons": []any{map[string]any{"key": "mail", "quantity": 2}}}}); err != nil {
		t.Fatal(err)
	}
	if !e.customDomainGranted() || e.pf.limits["storage_gb"] != 25 {
		t.Fatalf("custom_domain=%v storage=%d", e.customDomainGranted(), e.pf.limits["storage_gb"])
	}
	if entry := e.included(); entry == nil || entry["included"] != int64(6000) {
		t.Fatalf("included=%v", entry)
	}
	if _, err := e.app.toolAccountAddonActivate(e.ctx, map[string]any{"account_id": e.acct.ID, "addon_key": "mail", "idempotency_key": "x"}); err == nil {
		t.Fatal("bought an add-on the plan includes")
	}
	listed, err := e.app.toolAccountAddonsList(e.ctx, map[string]any{"account_id": e.acct.ID, "available": true})
	if err != nil {
		t.Fatal(err)
	}
	l := asMap(t, listed)
	addons := l["addons"].([]map[string]any)
	if len(addons) != 1 || addons[0]["source"] != "plan" || addons[0]["payment"] != "included" || len(l["available"].([]map[string]any)) != 0 {
		t.Fatalf("list=%v", l)
	}
	if addons[0]["catalog_price_id"] != int64(addonPriceID) {
		t.Fatalf("view=%v", addons[0])
	}
}

func TestV0180_PlanChangeCarriesOrCancels(t *testing.T) {
	e := setupAddons(t, nil)
	recorder := tk.NewEmitRecorder()
	e.ctx.SetEmitter(recorder)
	e.activate("buy-1", nil)
	pid := projectID(e.ctx, nil)
	offers := &Plan{Key: "pro", Metadata: json.RawMessage(`{"credits_unit":"usd"}`)}
	preview, err := e.app.toolPlanChangeAddons(e.ctx, map[string]any{"account_id": e.acct.ID, "plan_key": "go"})
	if err != nil || len(asMap(t, preview)["carried"].([]string)) != 1 {
		t.Fatalf("preview=%v err=%v", preview, err)
	}
	e.app.settleAddonsAfterPlanChange(e.ctx, pid, e.acct, nil, offers)
	if e.addonStatus() != AddonActive {
		t.Fatalf("carried add-on status=%s", e.addonStatus())
	}
	// A plan that doesn't offer it: cancelled at period end.
	if _, err := e.app.toolAddonUpsert(e.ctx, map[string]any{"key": "mail", "plans": []any{"go"}}); err != nil {
		t.Fatal(err)
	}
	e.app.settleAddonsAfterPlanChange(e.ctx, pid, e.acct, nil, offers)
	if row := e.row(); row.Status != AddonCancelling || row.CancelAt != "2027-01-01T00:00:00Z" || len(e.actionCalls("cancelled")) != 1 {
		t.Fatalf("row=%+v", row)
	}
	if ev := recorder.EventsByTopic("saas.addon.cancelled"); len(ev) != 1 || mapFromAny(ev[0].Data)["reason"] != "plan_change" {
		t.Fatalf("events=%v", ev)
	}
}

func TestV0180_PlanChangeIncludesPurchase(t *testing.T) {
	e := setupAddons(t, nil)
	e.activate("buy-1", nil)
	includes := &Plan{Key: "pro", Metadata: json.RawMessage(`{"credits_unit":"usd","included_addons":["mail"]}`)}
	e.app.settleAddonsAfterPlanChange(e.ctx, projectID(e.ctx, nil), e.acct, nil, includes)
	if row := e.row(); row.Status != AddonRemoved || len(e.actionCalls("grace_ended")) != 0 || len(e.actionCalls("cancelled")) != 0 {
		t.Fatalf("row=%+v", row)
	}
	// No more wallet renewals for it.
	e.pf.usdAvail = 10_000_000
	e.set(time.Date(2027, 1, 1, 0, 5, 0, 0, time.UTC))
	if err := e.app.runAddons(e.ctx); err != nil {
		t.Fatal(err)
	}
	if e.pf.usdAvail != 10_000_000 {
		t.Fatal("renewed an add-on the plan includes")
	}
}

func TestV0180_WalletTopupAndAutoTopup(t *testing.T) {
	e := setupAddons(t, nil)
	out, err := e.app.toolAccountWalletTopup(e.ctx, map[string]any{"account_id": e.acct.ID, "amount_cents": 2000, "idempotency_key": "t1"})
	if err != nil {
		t.Fatal(err)
	}
	if res := asMap(t, out); res["checkout_url"] != "https://pay.example/topup" {
		t.Fatalf("topup=%v", res)
	}
	out, err = e.app.toolAccountWalletSettingsSet(e.ctx, map[string]any{"account_id": e.acct.ID, "low_threshold_micros": 5_000_000,
		"auto_topup": map[string]any{"enabled": true, "amount_cents": 2000}})
	if err != nil {
		t.Fatal(err)
	}
	var topup, update map[string]any
	for _, c := range e.pf.calls {
		switch c.Tool {
		case "credits_topup_create":
			topup = c.Input
		case "credits_wallet_update":
			update = c.Input
		}
	}
	if int64FromAny(topup["price_cents"]) != 2000 || topup["save_payment_method"] != true || int64FromAny(topup["customer_id"]) != 77 {
		t.Fatalf("topup input=%v", topup)
	}
	reload := mapFromAny(update["auto_reload"])
	if int64FromAny(update["low_threshold"]) != 5_000_000 || reload["enabled"] != true || int64FromAny(reload["price_cents"]) != 2000 || int64FromAny(reload["amount"]) != 20_000_000 {
		t.Fatalf("wallet update=%v", update)
	}
	if _, err := e.app.toolAccountWalletSettingsSet(e.ctx, map[string]any{"account_id": e.acct.ID}); err == nil {
		t.Fatal("nothing to set")
	}
}

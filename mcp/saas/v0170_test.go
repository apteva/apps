package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// SaaS v0.17.0: add-ons bought one by one on top of a plan.

// addonStub adds what add-ons call on top of includedStub: the add-on's
// monthly Catalog price, Entitlements grants and limits, subscription items
// and changes, Billing invoices, credits_spend and credits_holds_list.
type addonStub struct {
	*includedStub
	grantsBySource map[string]map[string]any // source_id|feature -> grant
	nextGrant      int64
	limits         map[string]int64
	items          []map[string]any
	changes        map[int64]map[string]any
	nextChange     int64
	chargeCents    int64
	invoices       map[int64]string // id -> status
	holdMeta       map[int64]map[string]any
	paidInvoices   []map[string]any
	collectOK      bool // v0.18.0: invoices_collect succeeds (a saved card)
}

const (
	addonPriceID   = 31 // $5.00 a month
	addonProductID = 7
)

func newAddonStub(now func() time.Time) *addonStub {
	return &addonStub{
		includedStub:   newIncludedStub(now),
		grantsBySource: map[string]map[string]any{}, limits: map[string]int64{},
		changes: map[int64]map[string]any{}, nextChange: 40, invoices: map[int64]string{}, holdMeta: map[int64]map[string]any{},
		items: []map[string]any{{"id": 1, "status": "active", "title": "Go", "quantity": 1, "unit_amount_cents": 0, "currency": "USD",
			"catalog_product_id": 3, "catalog_price_id": 9, "metadata": map[string]any{"saas_plan_key": "go"}}},
	}
}

func (p *addonStub) record(app, tool string, input map[string]any) {
	p.platformStub.mu.Lock()
	p.platformStub.calls = append(p.platformStub.calls, callAppCall{App: app, Tool: tool, Input: input})
	p.platformStub.mu.Unlock()
}

func (p *addonStub) CallAppResult(appName, tool string, input map[string]any, out any) error {
	var body any
	switch appName + ":" + tool {
	case "catalog:catalog_prices_get":
		if int64FromAny(input["id"]) != addonPriceID {
			return p.includedStub.CallAppResult(appName, tool, input, out)
		}
		body = map[string]any{"price": map[string]any{"id": addonPriceID, "product_id": addonProductID, "unit_amount_cents": 500, "currency": "USD", "interval": "month", "interval_count": 1}}
	case "credits:credits_reserve":
		if err := p.includedStub.CallAppResult(appName, tool, input, out); err != nil {
			return err
		}
		raw, _ := json.Marshal(out)
		var r struct {
			HoldID int64 `json:"hold_id"`
		}
		_ = json.Unmarshal(raw, &r)
		if r.HoldID != 0 && strFromAny(input["unit"]) == "usd" {
			p.holdMeta[r.HoldID] = mapFromAny(input["metadata"])
		}
		return nil
	case "credits:credits_spend":
		amount := int64FromAny(input["amount"])
		if amount > p.usdAvail {
			body = map[string]any{"denied": true, "reason": "insufficient_balance"}
			break
		}
		p.usdAvail -= amount
		p.nextHold++
		p.holds[p.nextHold] = &stubHold{unit: "usd", amount: amount, status: "committed", committed: amount, allocs: map[int64]int64{}}
		p.holdMeta[p.nextHold] = mapFromAny(input["metadata"])
		body = map[string]any{"hold_id": p.nextHold, "committed": amount}
	case "credits:credits_holds_list":
		var holds []map[string]any
		for id, h := range p.holds {
			if h.unit == "usd" && h.status == "committed" {
				holds = append(holds, map[string]any{"id": id, "committed": h.committed, "metadata": p.holdMeta[id], "created_at": "2026-12-16T10:00:00Z", "settled_at": "2026-12-16T10:00:00Z"})
			}
		}
		body = map[string]any{"holds": holds}
	case "entitlements:entitlement_grants_upsert":
		key := strFromAny(input["source_id"]) + "|" + strFromAny(input["feature_key"])
		if p.grantsBySource[key] == nil {
			p.nextGrant++
			p.grantsBySource[key] = map[string]any{"id": p.nextGrant, "feature_key": input["feature_key"], "source_type": input["source_type"], "source_id": input["source_id"], "status": "active"}
		}
		p.grantsBySource[key]["status"] = "active"
		body = map[string]any{"grant": p.grantsBySource[key]}
	case "entitlements:entitlement_grants_list":
		var grants []map[string]any
		for _, g := range p.grantsBySource {
			if g["status"] == "active" {
				grants = append(grants, g)
			}
		}
		body = map[string]any{"grants": grants}
	case "entitlements:entitlement_grants_revoke":
		for _, g := range p.grantsBySource {
			if int64FromAny(g["id"]) == int64FromAny(input["id"]) {
				g["status"] = "revoked"
			}
		}
		body = map[string]any{"ok": true}
	case "entitlements:entitlement_limits_set":
		p.limits[strFromAny(input["feature_key"])] = int64FromAny(input["limit_value"])
		body = map[string]any{"ok": true}
	case "subscriptions:subscription_items_list":
		body = map[string]any{"items": p.items}
	case "subscriptions:subscription_changes_create":
		p.nextChange++
		charge := int64(0)
		if strFromAny(input["proration_policy"]) == "prorate" {
			charge = p.chargeCents
		}
		ch := map[string]any{"id": p.nextChange, "status": "pending", "items": input["items"], "effective_at": input["effective_at"],
			"proration": map[string]any{"charge_cents": charge, "currency": "USD", "line_items": []any{map[string]any{"description": "Mail (prorated)", "quantity": 1, "unit_price_cents": charge}}}}
		if input["defer_apply"] != true && strFromAny(input["effective_at"]) == "immediate" {
			p.applyChange(ch)
		}
		p.changes[p.nextChange] = ch
		body = map[string]any{"change": ch}
	case "subscriptions:subscription_changes_apply":
		ch := p.changes[int64FromAny(input["change_id"])]
		p.applyChange(ch)
		body = map[string]any{"change": ch}
	case "billing:customers_upsert_by_email":
		body = map[string]any{"customer": map[string]any{"id": 77}}
	case "billing:invoices_create_from_prepared_lines":
		id := int64(900 + len(p.invoices))
		p.invoices[id] = "open"
		body = map[string]any{"invoice": map[string]any{"id": id, "status": "open"}}
	case "billing:invoices_send_payment_link":
		body = map[string]any{"url": "https://pay.example/inv", "payment_url": "https://pay.example/inv"}
	case "billing:invoices_get":
		id := int64FromAny(input["id"])
		body = map[string]any{"invoice": map[string]any{"id": id, "status": p.invoices[id]}}
	case "billing:invoices_search":
		body = map[string]any{"invoices": p.paidInvoices}
	case "billing:invoices_collect":
		p.record(appName, tool, input)
		if !p.collectOK {
			return errors.New("customer has no reusable payment method")
		}
		p.invoices[int64FromAny(input["invoice_id"])] = "paid"
		body = map[string]any{"collection_attempt": map[string]any{"status": "succeeded"}}
		raw, _ := json.Marshal(body)
		return json.Unmarshal(raw, out)
	case "credits:credits_topup_create":
		body = map[string]any{"topup": map[string]any{"id": 5, "price_cents": input["price_cents"]}, "payment_session": map[string]any{"url": "https://pay.example/topup"}}
	case "credits:credits_wallet_update":
		body = map[string]any{"wallet": map[string]any{"low_threshold": input["low_threshold"], "auto_reload": input["auto_reload"]}}
	default:
		return p.includedStub.CallAppResult(appName, tool, input, out)
	}
	p.record(appName, tool, input)
	raw, _ := json.Marshal(body)
	return json.Unmarshal(raw, out)
}

func (p *addonStub) applyChange(ch map[string]any) {
	ch["status"] = "applied"
	items := []map[string]any{}
	for _, raw := range sliceFromAny(ch["items"]) {
		it := mapFromAny(raw)
		it["status"] = "active"
		items = append(items, it)
	}
	p.items = items
}

type addonEnv struct {
	t     *testing.T
	clock *testClock
	app   *App
	ctx   *sdk.AppCtx
	pf    *addonStub
	acct  *Account
}

func (e *addonEnv) set(now time.Time) { e.clock.t = now }

func setupAddons(t *testing.T, planMeta map[string]any) *addonEnv {
	t.Helper()
	start := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	clock := useClock(t, start)
	prevAddon, prevLife := addonNow, lifecycleNow
	addonNow, lifecycleNow = clock.now, clock.now
	t.Cleanup(func() { addonNow, lifecycleNow = prevAddon, prevLife })
	pricing = &pricingCache{}
	walletEnsured.Clear()
	pf := newAddonStub(clock.now)
	ctx, db := newTestCtx(t, pf)
	t.Cleanup(func() { db.Close() })
	app := &App{}
	meta := map[string]any{"credits_unit": "usd", "cancel_grace_days": 7}
	for k, v := range planMeta {
		meta[k] = v
	}
	if _, err := app.toolPlanUpsert(ctx, map[string]any{"key": "go", "name": "Go", "metadata": meta}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolPlanLimitSet(ctx, map[string]any{"plan_key": "go", "feature_key": "storage_gb", "limit_value": 5}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolAddonUpsert(ctx, map[string]any{
		"key": "mail", "name": "Mail", "category": "communication", "catalog_price_id": addonPriceID,
		"quantity":       map[string]any{"min": 1, "max": 3},
		"included_usage": []any{map[string]any{"source_app": "mail", "meter": "email:send", "amount": 3000, "unit": "emails"}},
		"features":       []any{"custom_domain"}, "limits": map[string]any{"storage_gb": 10},
		"overage_default": map[string]any{"mode": "pay", "monthly_limit_micros": 5_000_000},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolPlanMeterSet(ctx, map[string]any{"addon_key": "mail", "source_app": "mail", "meter": "email:send", "unit_price_id": 21}); err != nil {
		t.Fatal(err)
	}
	for _, ev := range []string{"addon_activated", "addon_cancelled", "addon_grace_ended"} {
		tool := strings.TrimPrefix(ev, "addon_")
		if _, err := app.toolPlanActionAdd(ctx, map[string]any{"addon_key": "mail", "event": ev, "app_name": "mailer", "tool_name": tool,
			"args": map[string]any{"account_id": "{{account.id}}", "addon": "{{addon.key}}", "quantity": "{{addon.quantity}}", "domain": "{{addon.args.domain}}"}}); err != nil {
			t.Fatal(err)
		}
	}
	created, err := app.toolAccountCreate(ctx, map[string]any{"owner_email": "owner@example.com", "slug": "acme", "plan_key": "go"})
	if err != nil {
		t.Fatal(err)
	}
	return &addonEnv{t: t, clock: clock, app: app, ctx: ctx, pf: pf, acct: asMap(t, created)["account"].(*Account)}
}

func (e *addonEnv) activate(idem string, extra map[string]any) map[string]any {
	e.t.Helper()
	args := map[string]any{"account_id": e.acct.ID, "addon_key": "mail", "idempotency_key": idem, "args": map[string]any{"domain": "acme.test"}}
	for k, v := range extra {
		args[k] = v
	}
	out, err := e.app.toolAccountAddonActivate(e.ctx, args)
	if err != nil {
		e.t.Fatal(err)
	}
	return asMap(e.t, out)
}

func (e *addonEnv) addonStatus() string {
	row, err := dbAccountAddonGet(e.ctx.AppDB(), projectID(e.ctx, nil), e.acct.ID, "mail")
	if err != nil {
		e.t.Fatal(err)
	}
	if row == nil {
		return ""
	}
	return row.Status
}

func (e *addonEnv) actionCalls(tool string) []callAppCall {
	var out []callAppCall
	for _, c := range e.pf.calls {
		if c.App == "mailer" && c.Tool == tool {
			out = append(out, c)
		}
	}
	return out
}

func (e *addonEnv) included() map[string]any {
	e.t.Helper()
	out, err := e.app.toolAccountIncludedUsage(e.ctx, map[string]any{"account_id": e.acct.ID})
	if err != nil {
		e.t.Fatal(err)
	}
	for _, entry := range asMap(e.t, out)["included"].([]map[string]any) {
		if entry["meter"] == "email:send" {
			return entry
		}
	}
	return nil
}

func (e *addonEnv) customDomainGranted() bool {
	for _, g := range e.pf.grantsBySource {
		if g["feature_key"] == "custom_domain" && g["status"] == "active" && g["source_type"] == "saas_addon" {
			return true
		}
	}
	return false
}

func TestV0170_BuyFromWallet(t *testing.T) {
	e := setupAddons(t, nil)
	before := e.pf.usdAvail
	res := e.activate("buy-1", nil)
	if res["activated"] != true {
		t.Fatalf("activate=%v", res)
	}
	// 16 of December's 31 days left at $5 a month: 2,580,646 micro-dollars.
	receipt := res["receipt"].(map[string]any)
	if receipt["amount_micros"] != int64(2_580_646) || before-e.pf.usdAvail != 2_580_646 {
		t.Fatalf("receipt=%v charged=%d", receipt, before-e.pf.usdAvail)
	}
	calls := e.actionCalls("activated")
	if len(calls) != 1 || calls[0].Input["addon"] != "mail" || calls[0].Input["domain"] != "acme.test" || int64FromAny(calls[0].Input["quantity"]) != 1 {
		t.Fatalf("activated actions=%v", calls)
	}
	entry := e.included()
	if entry == nil || entry["addon_key"] != "mail" || entry["included"] != int64(3000) {
		t.Fatalf("included=%v", entry)
	}
	if overage := entry["overage"].(map[string]any); overage["price_micros"] != int64(20_000) {
		t.Fatalf("overage=%v", overage)
	}
	if !e.customDomainGranted() || e.pf.limits["storage_gb"] != 15 {
		t.Fatalf("custom_domain=%v storage_gb=%d", e.customDomainGranted(), e.pf.limits["storage_gb"])
	}
	// The add-on's meter is priced from the add-on: past 3000 emails, 2 cents each.
	auth, err := e.app.toolUsageAuthorize(e.ctx, map[string]any{"request_id": "r1", "source_app": "mail", "meter": "email:send", "estimated_quantity": 3002, "token_metadata": map[string]any{"account_id": e.acct.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if a := asMap(t, auth); a["allow"] != true || a["amount"] != int64(40_000) {
		t.Fatalf("authorize=%v", a)
	}
	// Same key again: nothing new.
	again := e.activate("buy-1", nil)
	if again["activated"] != true || len(e.actionCalls("activated")) != 1 {
		t.Fatalf("replay=%v", again)
	}
	listed, err := e.app.toolAccountAddonsList(e.ctx, map[string]any{"account_id": e.acct.ID, "available": true})
	if err != nil {
		t.Fatal(err)
	}
	l := asMap(t, listed)
	addons := l["addons"].([]map[string]any)
	if len(addons) != 1 || addons[0]["status"] != AddonActive || addons[0]["payment"] != "wallet" || len(l["available"].([]map[string]any)) != 0 {
		t.Fatalf("list=%v", l)
	}
}

func TestV0170_EmptyWalletActivatesNothing(t *testing.T) {
	e := setupAddons(t, nil)
	e.pf.usdAvail = 1000
	res := e.activate("buy-1", nil)
	if res["activated"] != false || res["reason"] != "no_credit" || res["http_status"] != 402 {
		t.Fatalf("activate=%v", res)
	}
	if e.addonStatus() != "" || len(e.actionCalls("activated")) != 0 || e.customDomainGranted() {
		t.Fatalf("status=%q actions=%d", e.addonStatus(), len(e.actionCalls("activated")))
	}
	// Topped up, a new attempt works.
	e.pf.usdAvail = 5_000_000
	if res := e.activate("buy-2", nil); res["activated"] != true {
		t.Fatalf("after top-up=%v", res)
	}
}

func TestV0170_FailedActionChargesNothingAndRetries(t *testing.T) {
	e := setupAddons(t, nil)
	e.pf.failures = map[string]int{"mailer:activated": 1}
	before := e.pf.usdAvail
	res := e.activate("buy-1", nil)
	if res["activated"] != false || e.addonStatus() != AddonFailed || res["error"] == "" {
		t.Fatalf("activate=%v", res)
	}
	if e.pf.usdAvail != before || e.customDomainGranted() {
		t.Fatalf("charged=%d granted=%v", before-e.pf.usdAvail, e.customDomainGranted())
	}
	res = e.activate("buy-1", nil)
	if res["activated"] != true || before-e.pf.usdAvail != 2_580_646 {
		t.Fatalf("retry=%v charged=%d", res, before-e.pf.usdAvail)
	}
}

func TestV0170_QuantityMultipliesAllowanceAndLimits(t *testing.T) {
	e := setupAddons(t, nil)
	e.pf.usdAvail = 50_000_000
	if _, err := e.app.toolAccountAddonActivate(e.ctx, map[string]any{"account_id": e.acct.ID, "addon_key": "mail", "idempotency_key": "x", "quantity": 4}); err == nil {
		t.Fatal("quantity 4 is over max 3")
	}
	res := e.activate("buy-2", map[string]any{"quantity": 2})
	if res["activated"] != true {
		t.Fatalf("activate=%v", res)
	}
	if entry := e.included(); entry["included"] != int64(6000) {
		t.Fatalf("included=%v", entry)
	}
	if e.pf.limits["storage_gb"] != 25 {
		t.Fatalf("storage_gb=%d", e.pf.limits["storage_gb"])
	}
}

func TestV0170_CancelGraceReactivateRemove(t *testing.T) {
	e := setupAddons(t, nil)
	e.activate("buy-1", nil)
	out, err := e.app.toolAccountAddonCancel(e.ctx, map[string]any{"account_id": e.acct.ID, "addon_key": "mail"})
	if err != nil {
		t.Fatal(err)
	}
	if a := asMap(t, out)["addon"].(map[string]any); a["status"] != AddonCancelling || a["cancel_at"] != "2027-01-01T00:00:00Z" {
		t.Fatalf("cancel=%v", a)
	}
	if len(e.actionCalls("cancelled")) != 1 || !e.customDomainGranted() {
		t.Fatal("cancelled actions run now; the add-on grants until the period end")
	}
	// Period end: grace, nothing granted.
	e.set(time.Date(2027, 1, 1, 0, 5, 0, 0, time.UTC))
	if err := e.app.runAddons(e.ctx); err != nil {
		t.Fatal(err)
	}
	if e.addonStatus() != AddonGrace || e.customDomainGranted() || e.pf.limits["storage_gb"] != 5 {
		t.Fatalf("status=%s granted=%v storage=%d", e.addonStatus(), e.customDomainGranted(), e.pf.limits["storage_gb"])
	}
	// Bought again during grace: back (a new period is charged), without
	// provisioning again.
	e.pf.usdAvail = 10_000_000
	if res := e.activate("buy-2", nil); res["activated"] != true {
		t.Fatalf("reactivate=%v", res)
	}
	if len(e.actionCalls("activated")) != 1 || !e.customDomainGranted() {
		t.Fatalf("activated calls=%d", len(e.actionCalls("activated")))
	}
	// Cancel now: grace right away, then removed after 7 days.
	if _, err := e.app.toolAccountAddonCancel(e.ctx, map[string]any{"account_id": e.acct.ID, "addon_key": "mail", "at_period_end": false}); err != nil {
		t.Fatal(err)
	}
	if e.addonStatus() != AddonGrace {
		t.Fatalf("status=%s", e.addonStatus())
	}
	e.set(time.Date(2027, 1, 9, 0, 0, 0, 0, time.UTC))
	if err := e.app.runAddons(e.ctx); err != nil {
		t.Fatal(err)
	}
	if e.addonStatus() != AddonRemoved || len(e.actionCalls("grace_ended")) != 1 {
		t.Fatalf("status=%s grace_ended=%d", e.addonStatus(), len(e.actionCalls("grace_ended")))
	}
}

func TestV0170_WalletRenewal(t *testing.T) {
	e := setupAddons(t, nil)
	e.activate("buy-1", nil)
	e.pf.usdAvail = 6_000_000
	e.set(time.Date(2027, 1, 1, 0, 5, 0, 0, time.UTC))
	if err := e.app.runAddons(e.ctx); err != nil {
		t.Fatal(err)
	}
	row, _ := dbAccountAddonGet(e.ctx.AppDB(), projectID(e.ctx, nil), e.acct.ID, "mail")
	if row.Status != AddonActive || row.PeriodEnd != "2027-02-01T00:00:00Z" || e.pf.usdAvail != 1_000_000 {
		t.Fatalf("row=%+v usd=%d", row, e.pf.usdAvail)
	}
	// Next month the wallet can't pay: grace.
	e.set(time.Date(2027, 2, 1, 0, 5, 0, 0, time.UTC))
	if err := e.app.runAddons(e.ctx); err != nil {
		t.Fatal(err)
	}
	if e.addonStatus() != AddonGrace {
		t.Fatalf("status=%s", e.addonStatus())
	}
}

func TestV0170_BuyByCard(t *testing.T) {
	e := setupAddons(t, nil)
	if _, err := e.ctx.AppDB().Exec(`UPDATE saas_accounts SET subscription_id=55 WHERE id=?`, e.acct.ID); err != nil {
		t.Fatal(err)
	}
	e.acct.SubscriptionID = ptrInt64(55)
	e.pf.subPeriod = [2]string{"2026-12-01T00:00:00Z", "2027-01-01T00:00:00Z"}
	e.pf.chargeCents = 258
	res := e.activate("card-1", map[string]any{"payment": "card"})
	if res["activated"] != false || res["checkout_url"] != "https://pay.example/inv" || e.addonStatus() != AddonAwaitingPayment {
		t.Fatalf("activate=%v", res)
	}
	if len(e.actionCalls("activated")) != 0 {
		t.Fatal("nothing runs before payment")
	}
	var invoiceID int64
	for id := range e.pf.invoices {
		invoiceID = id
	}
	e.pf.invoices[invoiceID] = "paid"
	if err := e.app.handleInvoicePaid(e.ctx, sdk.Event{Event: "invoice.paid", ProjectID: projectID(e.ctx, nil), Data: map[string]any{"id": invoiceID}}); err != nil {
		t.Fatal(err)
	}
	if e.addonStatus() != AddonActive || len(e.actionCalls("activated")) != 1 {
		t.Fatalf("status=%s", e.addonStatus())
	}
	// The plan item stays; the add-on item is added.
	if len(e.pf.items) != 2 || mapFromAny(e.pf.items[1]["metadata"])["saas_addon_key"] != "mail" || mapFromAny(e.pf.items[0]["metadata"])["saas_plan_key"] != "go" {
		t.Fatalf("items=%v", e.pf.items)
	}
	// A replayed invoice.paid does nothing.
	_ = e.app.handleInvoicePaid(e.ctx, sdk.Event{Event: "invoice.paid", ProjectID: projectID(e.ctx, nil), Data: map[string]any{"id": invoiceID}})
	if len(e.actionCalls("activated")) != 1 {
		t.Fatal("replay ran actions again")
	}
	// Plan changes keep the add-on item, and refuse a plan that doesn't offer it.
	keep, err := planChangeAddonCheck(e.ctx.AppDB(), projectID(e.ctx, nil), e.acct.ID, &Plan{Key: "pro", Metadata: json.RawMessage(`{"credits_unit":"usd"}`)})
	if err != nil || len(keep) != 1 {
		t.Fatalf("keep=%v err=%v", keep, err)
	}
	items, err := e.app.addonItemsForPlanChange(e.ctx, projectID(e.ctx, nil), 55, keep)
	if err != nil || len(items) != 1 {
		t.Fatalf("items=%v err=%v", items, err)
	}
	if _, err := e.app.toolAddonUpsert(e.ctx, map[string]any{"key": "mail", "plans": []any{"go"}}); err != nil {
		t.Fatal(err)
	}
	// v0.18.0: a plan that doesn't offer it cancels it instead of refusing.
	moved, err := planChangeAddons(e.ctx.AppDB(), projectID(e.ctx, nil), e.acct.ID, &Plan{Key: "pro", Metadata: json.RawMessage(`{"credits_unit":"usd"}`)})
	if err != nil || len(moved.Keep) != 0 || len(moved.Cancel) != 1 || moved.Cancel[0].AddonKey != "mail" {
		t.Fatalf("plan change to a plan without mail: %+v err=%v", moved, err)
	}
	// Cancelling takes the item off at the next cycle.
	if _, err := e.app.toolAccountAddonCancel(e.ctx, map[string]any{"account_id": e.acct.ID, "addon_key": "mail"}); err != nil {
		t.Fatal(err)
	}
	last := e.pf.changes[e.pf.nextChange]
	if last["effective_at"] != "next_cycle" || len(sliceFromAny(last["items"])) != 1 {
		t.Fatalf("removal change=%v", last)
	}
}

func TestV0170_NotOfferedWithoutWallet(t *testing.T) {
	e := setupAddons(t, nil)
	if _, err := e.app.toolPlanUpsert(e.ctx, map[string]any{"key": "free", "name": "Free"}); err != nil {
		t.Fatal(err)
	}
	if err := addonOffered(mustAddon(t, e), mustPlan(t, e, "free")); err == nil {
		t.Fatal("a plan without a wallet can't buy add-ons")
	}
}

func TestV0170_ChargesList(t *testing.T) {
	e := setupAddons(t, nil)
	e.activate("buy-1", nil)
	// Two requests, each with one email past the 3000 included.
	e.sendEmails("r1", 3001)
	e.sendEmails("r2", 1)
	if _, err := e.ctx.AppDB().Exec(`UPDATE saas_customers SET billing_customer_id=77`); err != nil {
		t.Fatal(err)
	}
	e.pf.paidInvoices = []map[string]any{
		{"id": 1, "status": "paid", "total_cents": 1000, "currency": "USD", "paid_at": "2026-12-10T09:00:00Z", "metadata": map[string]any{"source": "credits"}, "external_url": "https://receipt/1"},
		{"id": 2, "status": "open", "total_cents": 500, "currency": "USD", "created_at": "2026-12-11T09:00:00Z"},
	}
	out, err := e.app.toolAccountChargesList(e.ctx, map[string]any{"account_id": e.acct.ID})
	if err != nil {
		t.Fatal(err)
	}
	rows := asMap(t, out)["charges"].([]chargeRow)
	kinds := map[string]int{}
	for _, r := range rows {
		kinds[r.Kind]++
	}
	if kinds["topup"] != 1 || kinds["addon"] != 1 || kinds["usage"] != 1 || len(rows) != 3 {
		t.Fatalf("rows=%+v", rows)
	}
	if rows[len(rows)-1].Kind != "topup" || rows[len(rows)-1].ReceiptURL != "https://receipt/1" || rows[len(rows)-1].AmountMicros != 10_000_000 {
		t.Fatalf("oldest=%+v", rows[len(rows)-1])
	}
	for _, r := range rows {
		if r.Kind == "usage" && (r.AddonKey != "mail" || r.Quantity != 2 || r.AmountMicros != 40_000) {
			t.Fatalf("usage=%+v", r)
		}
	}
}

func mustAddon(t *testing.T, e *addonEnv) *Addon {
	d, err := dbAddonGet(e.ctx.AppDB(), projectID(e.ctx, nil), "mail")
	if err != nil || d == nil {
		t.Fatal(err)
	}
	return d
}

func mustPlan(t *testing.T, e *addonEnv, key string) *Plan {
	p, err := dbPlanGet(e.ctx.AppDB(), projectID(e.ctx, nil), key)
	if err != nil || p == nil {
		t.Fatal(err)
	}
	return p
}

func ptrInt64(v int64) *int64 { return &v }

func (e *addonEnv) sendEmails(id string, n int64) {
	e.t.Helper()
	auth, err := e.app.toolUsageAuthorize(e.ctx, map[string]any{"request_id": id, "source_app": "mail", "meter": "email:send", "estimated_quantity": n, "token_metadata": map[string]any{"account_id": e.acct.ID}})
	if err != nil {
		e.t.Fatal(err)
	}
	a := asMap(e.t, auth)
	if a["allow"] != true {
		e.t.Fatalf("authorize %s=%v", id, a)
	}
	if _, err := e.app.toolUsageSettle(e.ctx, map[string]any{"request_id": id, "admission_ref": a["admission_ref"], "status": "completed", "source_app": "mail", "meter": "email:send", "quantity": n, "token_metadata": map[string]any{"account_id": e.acct.ID}}); err != nil {
		e.t.Fatal(err)
	}
}

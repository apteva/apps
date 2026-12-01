package main

import (
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// SaaS v0.16.0: plans with a wallet (credits_unit) charge usage past the
// included allowance, not only prepaid plans.

func emailUsage(amount int64) []any {
	return []any{map[string]any{"source_app": "mail", "meter": "email:send", "amount": amount, "unit": "emails", "period": "month"}}
}

func setupWalletPlan(t *testing.T, clock *testClock, metadata map[string]any, priced bool) (*App, *sdk.AppCtx, *includedStub, *Account) {
	t.Helper()
	pricing = &pricingCache{}
	walletEnsured.Clear()
	pf := newIncludedStub(clock.now)
	ctx, db := newTestCtx(t, pf)
	t.Cleanup(func() { db.Close() })
	app := &App{}
	if _, err := app.toolPlanUpsert(ctx, map[string]any{"key": "go", "name": "Go", "metadata": metadata}); err != nil {
		t.Fatal(err)
	}
	if priced {
		if _, err := app.toolPlanMeterSet(ctx, map[string]any{"plan_key": "go", "source_app": "mail", "meter": "email:send", "unit_price_id": 21}); err != nil {
			t.Fatal(err)
		}
	}
	created, err := app.toolAccountCreate(ctx, map[string]any{"owner_email": "go@example.com", "slug": "go-1", "plan_key": "go"})
	if err != nil {
		t.Fatal(err)
	}
	return app, ctx, pf, asMap(t, created)["account"].(*Account)
}

func authorizeEmails(t *testing.T, app *App, ctx *sdk.AppCtx, acct *Account, req string, n int64) map[string]any {
	t.Helper()
	out, err := app.toolUsageAuthorize(ctx, map[string]any{
		"request_id": req, "source_app": "mail", "meter": "email:send", "estimated_quantity": n,
		"token_metadata": map[string]any{"account_id": acct.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	return asMap(t, out)
}

func settleEmails(t *testing.T, app *App, ctx *sdk.AppCtx, acct *Account, req, ref string, n int64) map[string]any {
	t.Helper()
	out, err := app.toolUsageSettle(ctx, map[string]any{
		"request_id": req, "admission_ref": ref, "status": "completed", "source_app": "mail", "meter": "email:send", "quantity": n,
		"token_metadata": map[string]any{"account_id": acct.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	return asMap(t, out)
}

func walletPlanMeta(extra map[string]any) map[string]any {
	m := map[string]any{"credits_unit": "usd", "included_usage": emailUsage(3)}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func TestV0160_OverageChargedOnWalletOfNonPrepaidPlan(t *testing.T) {
	clock := useClock(t, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	app, ctx, pf, acct := setupWalletPlan(t, clock, walletPlanMeta(nil), true)
	if countCalls(pf.calls, "credits", "credits_wallet_ensure") < 2 { // allowance wallet + usd wallet
		t.Fatalf("activation should create the usd wallet: %d ensures", countCalls(pf.calls, "credits", "credits_wallet_ensure"))
	}
	auth := authorizeEmails(t, app, ctx, acct, "send-1", 5)
	// 3 from the allowance, 2 at 2 cents = 40,000 micro-units held.
	if auth["allow"] != true || auth["included_held"] != int64(3) || auth["amount"] != int64(40_000) {
		t.Fatalf("authorize=%v", auth)
	}
	settle := settleEmails(t, app, ctx, acct, "send-1", strFromAny(auth["admission_ref"]), 5)
	if settle["included_used"] != int64(3) || settle["amount"] != int64(40_000) || settle["overage_quantity"] != int64(2) {
		t.Fatalf("settle=%v", settle)
	}
	if pf.usdAvail != 5_000_000-40_000 {
		t.Fatalf("usd=%d", pf.usdAvail)
	}
	// A retried settle neither charges nor counts again.
	settleEmails(t, app, ctx, acct, "send-1", strFromAny(auth["admission_ref"]), 5)
	if pf.usdAvail != 5_000_000-40_000 {
		t.Fatalf("retry charged again: usd=%d", pf.usdAvail)
	}

	out, err := app.toolAccountIncludedUsage(ctx, map[string]any{"account_id": acct.ID})
	if err != nil {
		t.Fatal(err)
	}
	res := asMap(t, out)
	entry := res["included"].([]map[string]any)[0]
	overage := entry["overage"].(map[string]any)
	if overage["price_micros"] != int64(20_000) || overage["quantity"] != int64(2) || overage["unit"] != "usd" || overage["quantity_unit"] != "emails" || overage["exact"] != true {
		t.Fatalf("overage=%v", overage)
	}
	paid := res["paid"].(map[string]any)
	if paid["unit"] != "usd" || paid["available"] != int64(5_000_000-40_000) {
		t.Fatalf("paid=%v", paid)
	}
}

func TestV0160_NoPriceStillRefusedPastAllowance(t *testing.T) {
	clock := useClock(t, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	app, ctx, _, acct := setupWalletPlan(t, clock, walletPlanMeta(nil), false)
	auth := authorizeEmails(t, app, ctx, acct, "send-1", 5)
	if auth["allow"] != false || auth["reason"] != "included_exhausted" {
		t.Fatalf("authorize=%v", auth)
	}
}

func TestV0160_EmptyWalletIsNoCredit(t *testing.T) {
	clock := useClock(t, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	app, ctx, pf, acct := setupWalletPlan(t, clock, walletPlanMeta(nil), true)
	pf.usdAvail = 0
	auth := authorizeEmails(t, app, ctx, acct, "send-1", 5)
	if auth["allow"] != false || auth["reason"] != "no_credit" {
		t.Fatalf("authorize=%v", auth)
	}
	if pf.available("emails") != 3 {
		t.Fatalf("the allowance hold should be released on refusal: available=%d", pf.available("emails"))
	}
	// Inside the allowance it still works.
	if auth := authorizeEmails(t, app, ctx, acct, "send-2", 2); auth["allow"] != true {
		t.Fatalf("within allowance=%v", auth)
	}
}

// An account activated before its plan had a wallet gets one on first use.
func TestV0160_ExistingAccountGetsWalletOnFirstCharge(t *testing.T) {
	clock := useClock(t, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	app, ctx, pf, acct := setupWalletPlan(t, clock, map[string]any{"included_usage": emailUsage(3)}, false)
	before := countCalls(pf.calls, "credits", "credits_wallet_ensure")
	if _, err := app.toolPlanUpsert(ctx, map[string]any{"key": "go", "name": "Go", "metadata": walletPlanMeta(nil)}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolPlanMeterSet(ctx, map[string]any{"plan_key": "go", "source_app": "mail", "meter": "email:send", "unit_price_id": 21}); err != nil {
		t.Fatal(err)
	}
	auth := authorizeEmails(t, app, ctx, acct, "send-1", 5)
	if auth["allow"] != true || auth["amount"] != int64(40_000) {
		t.Fatalf("authorize=%v", auth)
	}
	var usdEnsure int
	for _, c := range pf.calls[before:] {
		if c.App == "credits" && c.Tool == "credits_wallet_ensure" && c.Input["unit"] == "usd" {
			usdEnsure++
		}
	}
	if usdEnsure != 1 {
		t.Fatalf("usd wallet ensured %d times, want 1", usdEnsure)
	}
}

func TestV0160_MeterPricesNeedAWallet(t *testing.T) {
	ctx, db := newTestCtx(t, &platformStub{entitled: true})
	defer db.Close()
	pricing = &pricingCache{}
	app := &App{}
	if _, err := app.toolPlanUpsert(ctx, map[string]any{"key": "free", "name": "Free"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolPlanMeterSet(ctx, map[string]any{"plan_key": "free", "source_app": "mail", "meter": "email:send", "unit_price_id": 21}); err == nil || !strings.Contains(err.Error(), "need a wallet") {
		t.Fatalf("a plan without credits_unit cannot price meters: %v", err)
	}
	if _, err := app.toolPlanUpsert(ctx, map[string]any{"key": "go", "name": "Go", "subscription_required": true, "metadata": map[string]any{"credits_unit": "usd"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolPlanMeterSet(ctx, map[string]any{"plan_key": "go", "source_app": "mail", "meter": "email:send", "unit_price_id": 21}); err != nil && strings.Contains(err.Error(), "need a wallet") {
		t.Fatalf("a subscription plan with credits_unit can price meters: %v", err)
	}
}

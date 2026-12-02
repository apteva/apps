package main

import (
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

// SaaS v0.18.1: saas_checkout_create takes metadata for the new account.

func checkoutAccountMeta(t *testing.T, ctx *sdk.AppCtx, out any) map[string]any {
	t.Helper()
	acct := out.(map[string]any)["account"].(*Account)
	fresh, err := dbAccountGet(ctx.AppDB(), "proj-test", acct.ID)
	if err != nil || fresh == nil {
		t.Fatalf("account=%v err=%v", fresh, err)
	}
	return mapFromAny(fresh.Metadata)
}

func TestV0181_FreeCheckoutMetadata(t *testing.T) {
	ctx, db := newTestCtx(t, &platformStub{})
	defer db.Close()
	app := &App{}
	if _, err := app.toolPlanUpsert(ctx, map[string]any{"key": "free", "name": "Free"}); err != nil {
		t.Fatal(err)
	}
	out, err := app.toolCheckoutCreate(ctx, map[string]any{"owner_email": "o@example.com", "slug": "ws", "plan_key": "free", "idempotency_key": "ws-1",
		"metadata": map[string]any{"initial_admin_password": "s3cret", "checkout_id": "spoofed"}})
	if err != nil {
		t.Fatal(err)
	}
	meta := checkoutAccountMeta(t, ctx, out)
	if meta["initial_admin_password"] != "s3cret" || meta["checkout_id"] == "spoofed" || meta["checkout_id"] == nil {
		t.Fatalf("metadata=%v", meta)
	}
	// Same key, different metadata: same account, unchanged.
	again, err := app.toolCheckoutCreate(ctx, map[string]any{"owner_email": "o@example.com", "slug": "ws", "plan_key": "free", "idempotency_key": "ws-1",
		"metadata": map[string]any{"initial_admin_password": "other"}})
	if err != nil {
		t.Fatal(err)
	}
	if m := checkoutAccountMeta(t, ctx, again); m["initial_admin_password"] != "s3cret" {
		t.Fatalf("retry changed metadata: %v", m)
	}
}

func TestV0181_SubscriptionCheckoutMetadata(t *testing.T) {
	for _, mode := range []string{"free", "paid"} {
		t.Run(mode, func(t *testing.T) {
			ctx, db := newTestCtx(t, paidInvoicePlatformStub())
			defer db.Close()
			app := &App{}
			if _, err := app.toolPlanUpsert(ctx, map[string]any{"key": "go", "name": "Go", "billing_mode": mode,
				"catalog_product_id": 7001, "catalog_price_id": 8001, "subscription_required": true}); err != nil {
				t.Fatal(err)
			}
			out, err := app.toolCheckoutCreate(ctx, map[string]any{"owner_email": "o@example.com", "slug": "ws-" + mode, "plan_key": "go",
				"metadata": map[string]any{"initial_admin_password": "s3cret", "subscription_id": 1}})
			if err != nil {
				t.Fatal(err)
			}
			meta := checkoutAccountMeta(t, ctx, out)
			if meta["initial_admin_password"] != "s3cret" || int64FromAny(meta["subscription_id"]) == 1 || int64FromAny(meta["subscription_id"]) == 0 {
				t.Fatalf("metadata=%v", meta)
			}
		})
	}
}

func TestV0181_CheckoutMetadataValidation(t *testing.T) {
	ctx, db := newTestCtx(t, &platformStub{})
	defer db.Close()
	app := &App{}
	if _, err := app.toolPlanUpsert(ctx, map[string]any{"key": "free", "name": "Free"}); err != nil {
		t.Fatal(err)
	}
	cases := map[string]any{
		"must be an object": "not-an-object",
		"limit is 16384":    map[string]any{"blob": strings.Repeat("x", 16<<10)},
	}
	for want, meta := range cases {
		_, err := app.toolCheckoutCreate(ctx, map[string]any{"owner_email": "o@example.com", "slug": "v", "plan_key": "free", "metadata": meta})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("metadata %T: err=%v, want %q", meta, err, want)
		}
	}
	// subscription_metadata stays refused on public checkout.
	if _, err := app.toolCheckoutCreate(ctx, map[string]any{"owner_email": "o@example.com", "slug": "v", "plan_key": "free", "subscription_metadata": map[string]any{}}); err == nil {
		t.Fatal("subscription_metadata accepted")
	}
}

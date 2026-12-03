package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

// setupProducts builds: free (seeded, no product), crm-basic and crm-pro on
// Catalog product 7001 (CRM), team on product 7002 (unknown to Catalog).
func setupProducts(t *testing.T, pf *platformStub) (*App, *sdk.AppCtx, *sql.DB) {
	t.Helper()
	ctx, db := newTestCtx(t, pf)
	t.Cleanup(func() { db.Close() })
	app := &App{}
	plans := []map[string]any{
		{"key": "crm-basic", "name": "CRM Basic", "billing_mode": "paid", "catalog_product_id": 7001, "catalog_price_id": 8001, "subscription_required": true, "metadata": map[string]any{"credits_unit": "usd"}},
		{"key": "crm-pro", "name": "CRM Pro", "billing_mode": "paid", "catalog_product_id": 7001, "metadata": map[string]any{"credits_unit": "usd"}},
		{"key": "team", "name": "Team", "billing_mode": "free", "catalog_product_id": 7002},
	}
	for _, p := range plans {
		if _, err := app.toolPlanUpsert(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	for i, row := range []struct{ plan, status string }{
		{"crm-basic", "active"}, {"crm-basic", "active"}, {"crm-basic", "past_due"},
		{"crm-pro", "cancelled"}, {"free", "active"},
	} {
		if _, err := db.Exec(`INSERT INTO saas_accounts (id, project_id, customer_id, slug, owner_email, plan_key, status) VALUES (?, 'proj-test', ?, ?, ?, ?, ?)`,
			fmt.Sprintf("acct_%d", i), 500+i, fmt.Sprintf("a%d", i), fmt.Sprintf("a%d@example.com", i), row.plan, row.status); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []map[string]any{
		{"key": "mail", "name": "Mail", "catalog_price_id": 8101, "plans": []any{"crm-basic", "crm-pro"}},
		{"key": "seats", "name": "Seats", "catalog_price_id": 8102, "plans": []any{"crm-pro"}},
	} {
		if _, err := app.toolAddonUpsert(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	return app, ctx, db
}

func TestV0200_ProductListGroupsPlans(t *testing.T) {
	app, ctx, _ := setupProducts(t, &platformStub{})
	out, err := app.toolProductList(ctx, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	res := out.(map[string]any)
	products := res["products"].([]*ProductSummary)
	if res["count"] != 3 || res["plans"] != 4 || len(products) != 3 {
		t.Fatalf("want 3 products / 4 plans, got %+v", res)
	}
	crm, unknown, none := products[0], products[1], products[2]
	if crm.ProductID != 7001 || crm.Name != "CRM" || crm.Slug != "crm" || len(crm.Plans) != 2 {
		t.Fatalf("CRM row: %+v", crm)
	}
	if crm.Addons != 2 {
		t.Fatalf("CRM add-ons = %d, want 2 (mail, seats)", crm.Addons)
	}
	if crm.Accounts.Total != 4 || crm.Accounts.ByStatus["active"] != 2 || crm.Accounts.ByStatus["past_due"] != 1 || crm.Accounts.ByStatus["cancelled"] != 1 {
		t.Fatalf("CRM accounts: %+v", crm.Accounts)
	}
	basic := crm.Plans[0]
	if basic.Key != "crm-basic" || basic.Price == nil || basic.Price.UnitAmountCents != 2900 || basic.Price.Currency != "USD" || basic.Price.Interval != "month" {
		t.Fatalf("crm-basic price: %+v / %+v", basic, basic.Price)
	}
	if !basic.SubscriptionRequired || basic.Addons != 1 || basic.Accounts.Total != 3 {
		t.Fatalf("crm-basic summary: %+v", basic)
	}
	if crm.Plans[1].Price != nil || crm.Plans[1].Addons != 2 {
		t.Fatalf("crm-pro summary: %+v", crm.Plans[1])
	}
	if unknown.ProductID != 7002 || unknown.Name != "" || unknown.Plans[0].Key != "team" || unknown.Accounts.Total != 0 {
		t.Fatalf("unknown product row: %+v", unknown)
	}
	if !none.NoProduct || none.ProductID != 0 || none.Name != "No product" || none.Plans[0].Key != "free" || none.Accounts.Total != 1 {
		t.Fatalf("no-product row: %+v", none)
	}
}

func TestV0200_PlanListShortFilterPage(t *testing.T) {
	app, ctx, _ := setupProducts(t, &platformStub{})

	out, err := app.toolPlanList(ctx, map[string]any{"catalog_product_id": 7001})
	if err != nil {
		t.Fatal(err)
	}
	res := out.(map[string]any)
	plans := res["plans"].([]*PlanSummary)
	if res["total"] != 2 || len(plans) != 2 || plans[0].Key != "crm-basic" || plans[1].Key != "crm-pro" {
		t.Fatalf("product filter: %+v", res)
	}

	out, err = app.toolPlanList(ctx, map[string]any{"catalog_product_id": 0})
	if err != nil {
		t.Fatal(err)
	}
	plans = out.(map[string]any)["plans"].([]*PlanSummary)
	if len(plans) != 1 || plans[0].Key != "free" {
		t.Fatalf("no-product filter: %+v", plans)
	}

	out, err = app.toolPlanList(ctx, map[string]any{"limit": 2, "offset": 1})
	if err != nil {
		t.Fatal(err)
	}
	res = out.(map[string]any)
	plans = res["plans"].([]*PlanSummary)
	if res["total"] != 4 || res["has_more"] != true || len(plans) != 2 || plans[0].Key != "crm-pro" || plans[1].Key != "free" {
		t.Fatalf("paging: %+v", res)
	}

	if _, err := app.toolPlanList(ctx, map[string]any{"offset": -1}); err == nil {
		t.Fatal("negative offset accepted")
	}
	if _, err := app.toolPlanList(ctx, map[string]any{"catalog_product_id": -3}); err == nil {
		t.Fatal("negative catalog_product_id accepted")
	}
}

func TestV0200_PlanListDetailAndSize(t *testing.T) {
	app, ctx, _ := setupProducts(t, &platformStub{})
	for i := 0; i < 8; i++ {
		if _, err := app.toolPlanActionAdd(ctx, map[string]any{
			"plan_key": "crm-basic", "event": "account_active", "app_name": "containers", "tool_name": "containers_create",
			"args": map[string]any{"name": "{{account.slug}}-" + strings.Repeat("x", 200), "index": i},
		}); err != nil {
			t.Fatal(err)
		}
	}
	short, err := app.toolPlanList(ctx, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	full, err := app.toolPlanList(ctx, map[string]any{"detail": true, "catalog_product_id": 7001})
	if err != nil {
		t.Fatal(err)
	}
	plans := full.(map[string]any)["plans"].([]*Plan)
	if len(plans) != 2 || plans[0].Key != "crm-basic" || len(plans[0].Actions) != 8 || plans[0].CatalogProduct == nil {
		t.Fatalf("detail plans: %+v", plans)
	}
	shortJSON, _ := json.Marshal(short)
	fullJSON, _ := json.Marshal(full)
	if strings.Contains(string(shortJSON), "containers_create") || len(shortJSON)*2 > len(fullJSON) {
		t.Fatalf("short list should leave out actions: short=%d full=%d", len(shortJSON), len(fullJSON))
	}

	out, err := app.toolPlanList(ctx, map[string]any{"detail": true, "limit": 500})
	if err != nil {
		t.Fatal(err)
	}
	if out.(map[string]any)["limit"] != 20 {
		t.Fatalf("detail limit not capped: %+v", out.(map[string]any)["limit"])
	}
}

func TestV0200_CatalogDownKeepsPriceID(t *testing.T) {
	pf := &platformStub{}
	app, ctx, _ := setupProducts(t, pf)
	pf.failures = map[string]int{"catalog:catalog_prices_list": 1, "catalog:catalog_products_list": 1}
	out, err := app.toolPlanList(ctx, map[string]any{"catalog_product_id": 7001})
	if err != nil {
		t.Fatalf("plan list should survive Catalog failures: %v", err)
	}
	plans := out.(map[string]any)["plans"].([]*PlanSummary)
	if plans[0].Price != nil || plans[0].CatalogPriceID == nil || *plans[0].CatalogPriceID != 8001 || plans[0].CatalogProduct != nil {
		t.Fatalf("expected price id only: %+v", plans[0])
	}
}

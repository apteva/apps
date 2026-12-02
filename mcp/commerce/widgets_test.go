package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

type widgetProjectsPlatform struct {
	tk.BasePlatformClient
	projects []sdk.PlatformProject
}

func (p *widgetProjectsPlatform) ListProjects() ([]sdk.PlatformProject, error) {
	return p.projects, nil
}

type widgetSaleRow struct {
	pid, payment, fulfillment, currency, profitability, procErr, invoice string
	store                                                                int64
	net, profit                                                          int64
	paid                                                                 time.Time
}

// widgetFixture: alpha (two stores) and beta are visible to the user,
// hidden is not.
func widgetFixture(t *testing.T, global bool) (*sdk.AppCtx, map[string]int64) {
	t.Helper()
	pf := &widgetProjectsPlatform{projects: []sdk.PlatformProject{
		{ID: "proj-alpha", Name: "Alpha"},
		{ID: "proj-beta", Name: "Beta"},
	}}
	opts := []tk.Option{tk.WithPlatform(pf)}
	if global {
		t.Setenv("APTEVA_PROJECT_ID", "")
	} else {
		opts = append(opts, tk.WithProjectID("proj-alpha"))
	}
	ctx := tk.NewAppCtx(t, "apteva.yaml", opts...)
	old := globalCtx
	globalCtx = ctx
	t.Cleanup(func() { globalCtx = old })

	db := ctx.AppDB()
	exec := func(q string, args ...any) int64 {
		t.Helper()
		res, err := db.Exec(q, args...)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	stores := map[string]int64{}
	for _, s := range []struct{ pid, slug, name, cur string }{
		{"proj-alpha", "main", "Alpha Main", "EUR"},
		{"proj-alpha", "outlet", "Alpha Outlet", "EUR"},
		{"proj-beta", "main", "Beta Shop", "EUR"},
		{"proj-hidden", "main", "Hidden", "EUR"},
	} {
		stores[s.pid+"/"+s.slug] = exec(`INSERT INTO commerce_stores (project_id, slug, name, default_currency) VALUES (?,?,?,?)`, s.pid, s.slug, s.name, s.cur)
	}
	now := time.Now().UTC()
	day := func(back int) time.Time { return now.Add(-time.Duration(back) * 24 * time.Hour) }
	sale := func(r widgetSaleRow) int64 {
		var paid any
		if !r.paid.IsZero() {
			paid = r.paid.Format(widgetSQLTime)
		}
		return exec(`INSERT INTO commerce_sales (project_id, store_id, invoice_number, status, payment_status, fulfillment_status,
			total_cents, net_revenue_cents, gross_profit_cents, profitability_status, currency, customer_name, processing_error, paid_at, updated_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			r.pid, r.store, r.invoice, "paid", r.payment, r.fulfillment, r.net, r.net, r.profit, firstNonEmpty(r.profitability, "complete"),
			firstNonEmpty(r.currency, "EUR"), "Ada", r.procErr, paid, firstNonEmpty(r.paid.Format(widgetSQLTime), now.Format(widgetSQLTime)))
	}
	alphaMain, alphaOutlet := stores["proj-alpha/main"], stores["proj-alpha/outlet"]
	// Current 7 days, alpha: 10000 + 6000 (outlet) + 4000 (partial profit) = 20000, 3 orders.
	s1 := sale(widgetSaleRow{pid: "proj-alpha", store: alphaMain, payment: "paid", fulfillment: "unsubmitted", net: 10000, profit: 4000, paid: day(1), invoice: "INV-1"})
	sale(widgetSaleRow{pid: "proj-alpha", store: alphaOutlet, payment: "partially_refunded", fulfillment: "delivered", net: 6000, profit: 1000, paid: day(2)})
	sale(widgetSaleRow{pid: "proj-alpha", store: alphaMain, payment: "paid", fulfillment: "unsubmitted", net: 4000, profit: 0, profitability: "partial", paid: day(3)})
	// Previous 7 days: one sale of 5000.
	sale(widgetSaleRow{pid: "proj-alpha", store: alphaMain, payment: "paid", fulfillment: "delivered", net: 5000, profit: 1000, paid: day(10)})
	// Unpaid, USD, and other projects.
	sale(widgetSaleRow{pid: "proj-alpha", store: alphaMain, payment: "unpaid", fulfillment: "unsubmitted", net: 99999})
	sale(widgetSaleRow{pid: "proj-alpha", store: alphaMain, payment: "paid", fulfillment: "unsubmitted", currency: "USD", net: 3000, paid: day(1)})
	sale(widgetSaleRow{pid: "proj-beta", store: stores["proj-beta/main"], payment: "paid", fulfillment: "unsubmitted", net: 2500, paid: day(1)})
	sale(widgetSaleRow{pid: "proj-hidden", store: stores["proj-hidden/main"], payment: "paid", fulfillment: "failed", net: 70000, paid: day(1)})
	exec(`INSERT INTO commerce_sale_items (project_id, sale_id, listing_id, title_snapshot, unit_amount_cents, currency, quantity) VALUES ('proj-alpha',?,1,'Mug',2500,'EUR',4)`, s1)

	ids := map[string]int64{"alphaMain": alphaMain, "alphaOutlet": alphaOutlet}
	// Orders to handle, alpha.
	ids["followUp"] = sale(widgetSaleRow{pid: "proj-alpha", store: alphaMain, payment: "paid", fulfillment: "unsubmitted", procErr: "stock reservation failed", net: 1200, paid: day(20)})
	ids["review"] = sale(widgetSaleRow{pid: "proj-alpha", store: alphaMain, payment: "paid", fulfillment: "review", net: 1300, paid: day(19)})
	ids["failed"] = sale(widgetSaleRow{pid: "proj-alpha", store: alphaOutlet, payment: "paid", fulfillment: "failed", net: 1400, paid: day(18)})
	exec(`INSERT INTO commerce_dispatch_jobs (project_id, store_id, sale_id, order_id, connection_id, provider_slug, status, idempotency_key, error)
		VALUES ('proj-alpha',?,?,1,1,'printful','failed','k1','address rejected')`, alphaOutlet, ids["failed"])
	ids["late"] = sale(widgetSaleRow{pid: "proj-alpha", store: alphaMain, payment: "paid", fulfillment: "submitted", net: 1500, paid: day(17)})
	sale(widgetSaleRow{pid: "proj-alpha", store: alphaMain, payment: "paid", fulfillment: "queued", net: 1600, paid: day(1)}) // not late yet
	refundSale := sale(widgetSaleRow{pid: "proj-alpha", store: alphaMain, payment: "paid", fulfillment: "delivered", net: 1700, paid: day(16)})
	ids["refund"] = refundSale
	exec(`INSERT INTO commerce_sale_refund_requests (project_id, sale_id, invoice_id, amount_cents, currency, reason, idempotency_key, billing_key, status, updated_at)
		VALUES ('proj-alpha',?,1,700,'EUR','damaged','r1','b1','unknown',?)`, refundSale, now.Add(-time.Hour).Format(widgetSQLTime))
	exec(`INSERT INTO commerce_sale_refund_requests (project_id, sale_id, invoice_id, amount_cents, currency, reason, idempotency_key, billing_key, status, updated_at)
		VALUES ('proj-alpha',?,1,100,'EUR','fresh','r2','b2','pending',?)`, refundSale, now.Format(widgetSQLTime))
	ids["beta"] = sale(widgetSaleRow{pid: "proj-beta", store: stores["proj-beta/main"], payment: "paid", fulfillment: "review", net: 900, paid: day(2)})
	return ctx, ids
}

func widgetGet(t *testing.T, handler http.HandlerFunc, url string, user bool) (int, map[string]json.RawMessage) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, url, nil)
	if user {
		req.Header.Set("X-User-ID", "1")
	}
	rec := httptest.NewRecorder()
	handler(rec, req)
	out := map[string]json.RawMessage{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func decodeInto(t *testing.T, raw json.RawMessage, v any) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
}

func TestSalesWidgetProject(t *testing.T) {
	widgetFixture(t, false)
	app := &App{}
	code, out := widgetGet(t, app.handleWidgetSales, "/widgets/sales?days=7&project_id=proj-alpha", false)
	if code != http.StatusOK {
		t.Fatalf("status=%d %s", code, out["error"])
	}
	var s salesStats
	decodeInto(t, out["stats"], &s)
	if s.Currency != "EUR" || len(s.Currencies) != 2 {
		t.Fatalf("currency=%s currencies=%v", s.Currency, s.Currencies)
	}
	// 3 sales in the window plus the not-yet-late queued sale (1600) paid yesterday.
	if s.Orders != 4 || s.NetRevenueCents != 21600 {
		t.Fatalf("orders=%d net=%d", s.Orders, s.NetRevenueCents)
	}
	if s.PreviousOrders != 1 || s.PreviousNetRevenueCents != 5000 {
		t.Fatalf("previous orders=%d net=%d", s.PreviousOrders, s.PreviousNetRevenueCents)
	}
	if s.AverageOrderCents != 5400 {
		t.Fatalf("average=%d", s.AverageOrderCents)
	}
	// Profit leaves out the partial sale: 4000+1000+0 over 10000+6000+1600.
	if s.ProfitKnownOrders != 3 || s.GrossProfitCents != 5000 || s.ProfitNetRevenueCents != 17600 || s.GrossMarginBasisPoints != 2840 {
		t.Fatalf("profit=%+v", s)
	}
	if len(s.Buckets) != 7 || s.BucketSize != "day" {
		t.Fatalf("buckets=%d size=%s", len(s.Buckets), s.BucketSize)
	}
	var sum int64
	for _, b := range s.Buckets {
		sum += b.NetRevenueCents
	}
	if sum != s.NetRevenueCents {
		t.Fatalf("bucket sum=%d net=%d", sum, s.NetRevenueCents)
	}
	if len(s.TopProducts) != 1 || s.TopProducts[0].Title != "Mug" || s.TopProducts[0].SalesCents != 10000 || s.TopProducts[0].Quantity != 4 {
		t.Fatalf("top=%+v", s.TopProducts)
	}
	var stores []widgetStore
	decodeInto(t, out["stores"], &stores)
	if len(stores) != 2 {
		t.Fatalf("stores=%+v", stores)
	}

	// USD is picked when asked for; a store narrows it.
	_, out = widgetGet(t, app.handleWidgetSales, "/widgets/sales?days=7&currency=usd&project_id=proj-alpha", false)
	decodeInto(t, out["stats"], &s)
	if s.Currency != "USD" || s.NetRevenueCents != 3000 {
		t.Fatalf("usd=%+v", s)
	}
	_, out = widgetGet(t, app.handleWidgetSales, "/widgets/sales?days=7&currency=EUR&project_id=proj-alpha&store_id="+itoa(stores[1].ID), false)
	decodeInto(t, out["stats"], &s)
	if s.NetRevenueCents != 6000 || s.Orders != 1 {
		t.Fatalf("outlet store=%+v", s)
	}

	_, out = widgetGet(t, app.handleWidgetSales, "/widgets/sales?days=90&project_id=proj-alpha", false)
	decodeInto(t, out["stats"], &s)
	if s.BucketSize != "week" || len(s.Buckets) != 13 {
		t.Fatalf("90 days size=%s buckets=%d", s.BucketSize, len(s.Buckets))
	}
	sum = 0
	for _, b := range s.Buckets {
		sum += b.NetRevenueCents
	}
	if sum != s.NetRevenueCents {
		t.Fatalf("weekly bucket sum=%d net=%d", sum, s.NetRevenueCents)
	}
}

func TestSalesWidgetGlobal(t *testing.T) {
	widgetFixture(t, true)
	app := &App{}
	code, out := widgetGet(t, app.handleWidgetSales, "/widgets/sales?scope=global&days=7&currency=EUR", true)
	if code != http.StatusOK {
		t.Fatalf("status=%d %s", code, out["error"])
	}
	var s salesStats
	decodeInto(t, out["stats"], &s)
	// alpha 21600 + beta 2500 + beta review sale 900; hidden excluded.
	if s.NetRevenueCents != 25000 || len(s.ByProject) != 2 || s.ByProject[0].ProjectName != "Alpha" || s.ByProject[1].NetRevenueCents != 3400 {
		t.Fatalf("global=%+v", s)
	}
	var projects []widgetProject
	decodeInto(t, out["projects"], &projects)
	if len(projects) != 2 {
		t.Fatalf("projects=%+v", projects)
	}
	code, out = widgetGet(t, app.handleWidgetSales, "/widgets/sales?scope=global&days=7&project_id=proj-beta", true)
	s = salesStats{}
	decodeInto(t, out["stats"], &s)
	if code != http.StatusOK || s.NetRevenueCents != 3400 || len(s.ByProject) != 0 {
		t.Fatalf("selected status=%d stats=%+v", code, s)
	}
	if code, _ := widgetGet(t, app.handleWidgetSales, "/widgets/sales?scope=global&project_id=proj-hidden", true); code != http.StatusForbidden {
		t.Fatalf("hidden status=%d", code)
	}
}

func TestWidgetsRejectBadInput(t *testing.T) {
	widgetFixture(t, true)
	app := &App{}
	for _, c := range []struct {
		h    http.HandlerFunc
		url  string
		user bool
		want int
	}{
		{app.handleWidgetSales, "/widgets/sales?days=14&project_id=proj-alpha", true, http.StatusBadRequest},
		{app.handleWidgetSales, "/widgets/sales?scope=project", true, http.StatusBadRequest},
		{app.handleWidgetOrders, "/widgets/orders?late_after_days=9&project_id=proj-alpha", true, http.StatusBadRequest},
		{app.handleWidgetOrders, "/widgets/orders?scope=global", false, http.StatusUnauthorized},
		{app.handleWidgetSales, "/widgets/sales", true, http.StatusBadRequest}, // global install, no project
	} {
		if code, _ := widgetGet(t, c.h, c.url, c.user); code != c.want {
			t.Fatalf("%s status=%d want %d", c.url, code, c.want)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/widgets/orders?scope=global", nil)
	req.Header.Set("X-User-ID", "1")
	req.Header.Set("X-Apteva-Issuer-App", "portal")
	rec := httptest.NewRecorder()
	app.handleWidgetOrders(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("delegated status=%d", rec.Code)
	}
}

func TestOrdersWidget(t *testing.T) {
	_, ids := widgetFixture(t, false)
	app := &App{}
	code, out := widgetGet(t, app.handleWidgetOrders, "/widgets/orders?late_after_days=3&project_id=proj-alpha", false)
	if code != http.StatusOK {
		t.Fatalf("status=%d %s", code, out["error"])
	}
	var o ordersToHandle
	decodeInto(t, out["orders"], &o)
	want := []struct {
		kind string
		sale int64
	}{{"follow_up_failed", ids["followUp"]}, {"supplier_review", ids["review"]}, {"supplier_failed", ids["failed"]}, {"supplier_late", ids["late"]}, {"refund_unknown", ids["refund"]}}
	if o.Total != len(want) || len(o.Items) != len(want) {
		t.Fatalf("items=%+v", o.Items)
	}
	// Oldest first: the refund changed an hour ago, so it comes last.
	for i, w := range want {
		if o.Items[i].Kind != w.kind || o.Items[i].SaleID != w.sale {
			t.Fatalf("item %d = %+v, want %s/%d", i, o.Items[i], w.kind, w.sale)
		}
	}
	if o.Items[0].Detail != "stock reservation failed" || o.Items[2].Detail != "address rejected" || o.Items[2].StoreName != "Alpha Outlet" {
		t.Fatalf("details=%+v", o.Items)
	}
	if o.Items[3].Detail != "submitted" || o.Items[4].AmountCents != 700 || o.Items[4].Detail != "unknown" {
		t.Fatalf("late/refund=%+v %+v", o.Items[3], o.Items[4])
	}
	if o.Items[0].Reference != "Sale "+itoa(ids["followUp"]) || o.Items[0].Customer != "Ada" {
		t.Fatalf("reference=%+v", o.Items[0])
	}
	if _, err := time.Parse(time.RFC3339, o.Items[0].Since); err != nil {
		t.Fatalf("since=%q", o.Items[0].Since)
	}

	// A longer grace period drops nothing here (late sale is 17 days old);
	// the store filter keeps only the outlet's failed dispatch.
	_, out = widgetGet(t, app.handleWidgetOrders, "/widgets/orders?project_id=proj-alpha&store_id="+itoa(ids["alphaOutlet"]), false)
	decodeInto(t, out["orders"], &o)
	if o.Total != 1 || o.Items[0].Kind != "supplier_failed" || o.Counts["supplier_failed"] != 1 {
		t.Fatalf("outlet=%+v", o)
	}
}

func TestOrdersWidgetGlobal(t *testing.T) {
	_, ids := widgetFixture(t, true)
	app := &App{}
	code, out := widgetGet(t, app.handleWidgetOrders, "/widgets/orders?scope=global", true)
	if code != http.StatusOK {
		t.Fatalf("status=%d %s", code, out["error"])
	}
	var o ordersToHandle
	decodeInto(t, out["orders"], &o)
	// alpha's five plus beta's review; hidden's failed sale is not visible.
	if o.Total != 6 || o.Counts["supplier_review"] != 2 {
		t.Fatalf("global=%+v", o)
	}
	found := false
	for _, item := range o.Items {
		if item.SaleID == ids["beta"] {
			found = item.ProjectName == "Beta"
		}
	}
	if !found {
		t.Fatalf("beta missing or unnamed: %+v", o.Items)
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestManifestDeclaresHomeWidgets(t *testing.T) {
	raw, err := os.ReadFile("apteva.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m, err := sdk.ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := sdk.ValidateManifest(m); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	want := map[string]string{"sales": "/ui/CommerceSalesWidget.mjs", "orders-to-handle": "/ui/CommerceOrdersWidget.mjs"}
	for _, c := range m.Provides.UIComponents {
		entry, ok := want[c.Name]
		if !ok {
			continue
		}
		if c.Entry != entry || len(c.Slots) != 1 || c.Slots[0] != "dashboard.home" || len(c.DashboardScopes) != 2 {
			t.Fatalf("%s = %+v", c.Name, c)
		}
		if _, err := os.Stat("ui/" + strings.TrimSuffix(strings.TrimPrefix(entry, "/ui/"), ".mjs") + ".tsx"); err != nil {
			t.Fatalf("%s source: %v", c.Name, err)
		}
		delete(want, c.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing widgets %v", want)
	}
}

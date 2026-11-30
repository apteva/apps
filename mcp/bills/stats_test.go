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

type statsProjectsPlatform struct {
	tk.BasePlatformClient
	projects []sdk.PlatformProject
}

func (p *statsProjectsPlatform) ListProjects() ([]sdk.PlatformProject, error) {
	return p.projects, nil
}

type statsResponse struct {
	Stats             spendingStats  `json:"stats"`
	Projects          []statsProject `json:"projects"`
	SelectedProjectID string         `json:"selected_project_id"`
	Error             string         `json:"error"`
}

func newGlobalStatsCtx(t *testing.T, opts ...tk.Option) *sdk.AppCtx {
	t.Helper()
	t.Setenv("APTEVA_PROJECT_ID", "")
	ctx := tk.NewAppCtx(t, "apteva.yaml", opts...)
	globalCtx = ctx
	return ctx
}

// statsFixture: alpha and beta are visible, hidden is not. Spending in EUR
// mostly, one USD payment, a vendor refund, and bills still to pay (one
// overdue, one with a credit, one disputed).
func statsFixture(t *testing.T, global bool) *App {
	t.Helper()
	pf := &statsProjectsPlatform{projects: []sdk.PlatformProject{
		{ID: "proj-alpha", Name: "Alpha"},
		{ID: "proj-beta", Name: "Beta"},
	}}
	var ctx *sdk.AppCtx
	if global {
		ctx = newGlobalStatsCtx(t, tk.WithPlatform(pf))
	} else {
		ctx = newTestCtx(t, tk.WithPlatform(pf))
	}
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
	now := time.Now().UTC()
	month := func(back int) string {
		return time.Date(now.Year(), now.Month(), 2, 10, 0, 0, 0, time.UTC).AddDate(0, -back, 0).Format(time.RFC3339)
	}
	vendors := map[string]int64{}
	for _, pid := range []string{"proj-alpha", "proj-beta", "proj-hidden", "test-proj"} {
		vendors[pid] = exec(`INSERT INTO vendors (project_id, name) VALUES (?, ?)`, pid, "Vendor "+pid)
	}
	pay := func(pid string, cents int64, cur, at string) {
		exec(`INSERT INTO bill_payments (project_id, vendor_id, amount_cents, currency, method, sent_at) VALUES (?, ?, ?, ?, 'wire', ?)`,
			pid, vendors[pid], cents, cur, at)
	}
	bill := func(pid, status string, total, paid int64, cur, due string) int64 {
		return exec(`INSERT INTO bills (project_id, vendor_id, status, currency, total_cents, amount_paid_cents, due_date, paid_at) VALUES (?, ?, ?, ?, ?, ?, NULLIF(?, ''), CASE WHEN ? = 'paid' THEN ? END)`,
			pid, vendors[pid], status, cur, total, paid, due, status, now.Format(time.RFC3339))
	}
	for _, pid := range []string{"proj-alpha", "test-proj"} {
		other := exec(`INSERT INTO vendors (project_id, name) VALUES (?, ?)`, pid, "Small "+pid)
		pay(pid, 10000, "EUR", month(0))
		pay(pid, 20000, "EUR", month(1))
		pay(pid, -5000, "EUR", month(1)) // vendor refund
		pay(pid, 7000, "EUR", month(8))  // previous 6-month window
		pay(pid, 999, "USD", month(0))
		exec(`INSERT INTO bill_payments (project_id, vendor_id, amount_cents, currency, method, sent_at) VALUES (?, ?, 3000, 'EUR', 'card', ?)`, pid, other, month(0))
		bill(pid, "approved", 30000, 10000, "EUR", now.AddDate(0, 0, -3).Format(time.RFC3339)) // overdue 20000
		bill(pid, "received", 5000, 0, "EUR", now.AddDate(0, 0, 10).Format(time.RFC3339))
		credited := bill(pid, "scheduled", 8000, 0, "EUR", "")
		exec(`INSERT INTO bill_adjustments (project_id, bill_id, request_key, kind, amount_minor, reason, actor) VALUES (?, ?, ?, 'credit', 8000, 'credit note', 'test')`, pid, credited, "credit-"+pid)
		bill(pid, "disputed", 70000, 0, "EUR", now.AddDate(0, 0, -30).Format(time.RFC3339))
		bill(pid, "paid", 10000, 10000, "EUR", "")
		bill(pid, "void", 90000, 0, "EUR", "")
	}
	pay("proj-beta", 4000, "EUR", month(2))
	pay("proj-hidden", 1000000, "EUR", month(0))
	bill("proj-hidden", "approved", 1000000, 0, "EUR", "")
	return &App{}
}

func getStats(t *testing.T, app *App, url string) (int, statsResponse) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("X-User-ID", "1")
	rec := httptest.NewRecorder()
	app.handleHTTPStats(rec, req)
	var out statsResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// The Spending widget must stay declared for project and All projects Home,
// and its data route must stay mounted.
func TestSpendingWidgetDeclared(t *testing.T) {
	m := (&App{}).Manifest()
	var found bool
	for _, c := range m.Provides.UIComponents {
		if c.Name != "spending" {
			continue
		}
		found = true
		if c.Entry != "/ui/BillsSpendingWidget.mjs" || len(c.Slots) != 1 || c.Slots[0] != "dashboard.home" {
			t.Fatalf("spending widget = %+v", c)
		}
	}
	if !found {
		t.Fatal("spending widget missing from manifest")
	}
	raw, err := os.ReadFile("apteva.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "dashboard_scopes: [project, global]") {
		t.Fatal("spending widget must declare dashboard_scopes: [project, global]")
	}
	if _, err := os.Stat("ui/BillsSpendingWidget.mjs"); err != nil {
		t.Fatalf("built widget bundle missing: %v", err)
	}
	var mounted bool
	for _, r := range (&App{}).HTTPRoutes() {
		mounted = mounted || r.Pattern == "/stats"
		switch r.Pattern {
		case "/health", "/manifest", "/mcp", "/events", "/ui/":
			t.Fatalf("route %s is reserved by app-sdk", r.Pattern)
		}
	}
	if !mounted {
		t.Fatal("/stats route not mounted")
	}
}

func TestStatsMonthKeys(t *testing.T) {
	keys, start, prev := statsMonthKeys(time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC), 6)
	want := []string{"2025-09", "2025-10", "2025-11", "2025-12", "2026-01", "2026-02"}
	for i := range want {
		if keys[i] != want[i] {
			t.Fatalf("keys=%v", keys)
		}
	}
	if start.Format("2006-01-02") != "2025-09-01" || prev.Format("2006-01-02") != "2025-03-01" {
		t.Fatalf("start=%s prev=%s", start, prev)
	}
}

func TestStatsProjectScope(t *testing.T) {
	app := statsFixture(t, false)
	code, out := getStats(t, app, "/stats?months=6&currency=EUR")
	if code != http.StatusOK {
		t.Fatalf("status=%d err=%s", code, out.Error)
	}
	s := out.Stats
	if s.Currency != "EUR" || len(s.Months) != 6 {
		t.Fatalf("currency=%s months=%d", s.Currency, len(s.Months))
	}
	// This month 10000 + 3000; last month 20000 - 5000 refund.
	if s.ThisMonthSpent != 13000 || s.LastMonthSpent != 15000 || s.PeriodSpent != 28000 || s.PreviousSpent != 7000 {
		t.Fatalf("this=%d last=%d period=%d prev=%d", s.ThisMonthSpent, s.LastMonthSpent, s.PeriodSpent, s.PreviousSpent)
	}
	if s.Months[4].PaymentCount != 1 || s.Months[5].PaymentCount != 2 {
		t.Fatalf("payment counts=%+v", s.Months)
	}
	// Credited, disputed, paid and void bills are not unpaid.
	if s.UnpaidCents != 25000 || s.UnpaidBills != 2 || s.OverdueCents != 20000 || s.OverdueBills != 1 {
		t.Fatalf("unpaid=%d/%d overdue=%d/%d", s.UnpaidCents, s.UnpaidBills, s.OverdueCents, s.OverdueBills)
	}
	if s.PaidBillsMonth != 1 {
		t.Fatalf("paid this month=%d", s.PaidBillsMonth)
	}
	if len(s.TopVendors) != 2 || s.TopVendors[0].VendorName != "Vendor test-proj" || s.TopVendors[0].SpentCents != 25000 || s.TopVendors[1].SpentCents != 3000 {
		t.Fatalf("top vendors=%+v", s.TopVendors)
	}
	if len(s.Currencies) != 2 || s.Currencies[0] != "EUR" || s.Currencies[1] != "USD" {
		t.Fatalf("currencies=%v", s.Currencies)
	}
	if len(s.ByProject) != 0 || len(out.Projects) != 0 {
		t.Fatalf("project scope leaked global fields: %+v %+v", s.ByProject, out.Projects)
	}

	_, usd := getStats(t, app, "/stats?currency=usd")
	if usd.Stats.Currency != "USD" || usd.Stats.ThisMonthSpent != 999 || usd.Stats.UnpaidCents != 0 {
		t.Fatalf("usd=%+v", usd.Stats)
	}
}

func TestStatsDefaultCurrencyFallsBackToBusiest(t *testing.T) {
	app := statsFixture(t, false)
	// Default config is USD, which has activity, so it wins.
	_, out := getStats(t, app, "/stats")
	if out.Stats.Currency != "USD" {
		t.Fatalf("currency=%s", out.Stats.Currency)
	}
	_, out = getStats(t, app, "/stats?currency=GBP")
	if out.Stats.Currency != "USD" {
		t.Fatalf("currency=%s", out.Stats.Currency)
	}
	stats, err := dbSpendingStats(globalCtx.AppDB(), []string{"proj-beta"}, 6, "", "USD", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Currency != "EUR" || stats.PeriodSpent != 4000 {
		t.Fatalf("busiest fallback=%+v", stats)
	}
}

func TestStatsGlobalScope(t *testing.T) {
	app := statsFixture(t, true)
	code, out := getStats(t, app, "/stats?scope=global&months=12&currency=EUR")
	if code != http.StatusOK {
		t.Fatalf("status=%d err=%s", code, out.Error)
	}
	s := out.Stats
	// alpha 28000 + 7000 (month 8 is inside 12 months) + beta 4000; hidden excluded.
	if s.PeriodSpent != 39000 || s.UnpaidCents != 25000 || len(s.Months) != 12 {
		t.Fatalf("period=%d unpaid=%d months=%d", s.PeriodSpent, s.UnpaidCents, len(s.Months))
	}
	if len(out.Projects) != 2 || out.Projects[0].Name != "Alpha" {
		t.Fatalf("projects=%+v", out.Projects)
	}
	if len(s.ByProject) != 2 || s.ByProject[0].ProjectID != "proj-alpha" || s.ByProject[0].ProjectName != "Alpha" || s.ByProject[1].SpentCents != 4000 {
		t.Fatalf("by project=%+v", s.ByProject)
	}
	for _, v := range s.TopVendors {
		if v.ProjectID == "proj-hidden" || v.ProjectID == "test-proj" {
			t.Fatalf("top vendors leaked %+v", v)
		}
	}

	code, out = getStats(t, app, "/stats?scope=global&project_id=proj-beta&currency=EUR")
	if code != http.StatusOK || out.SelectedProjectID != "proj-beta" || out.Stats.PeriodSpent != 4000 || out.Stats.UnpaidCents != 0 {
		t.Fatalf("selected status=%d out=%+v", code, out)
	}

	if code, _ := getStats(t, app, "/stats?scope=global&project_id=proj-hidden"); code != http.StatusForbidden {
		t.Fatalf("hidden project status=%d", code)
	}
}

func TestStatsRejectsBadInput(t *testing.T) {
	app := statsFixture(t, true)
	for _, url := range []string{"/stats?scope=project", "/stats?months=5"} {
		if code, _ := getStats(t, app, url); code != http.StatusBadRequest {
			t.Fatalf("%s status=%d", url, code)
		}
	}
	if code, _ := getStats(t, app, "/stats"); code != http.StatusBadRequest {
		t.Fatalf("missing project status=%d", code)
	}
	req := httptest.NewRequest(http.MethodGet, "/stats?scope=global", nil)
	rec := httptest.NewRecorder()
	app.handleHTTPStats(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status=%d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/stats?scope=global", nil)
	req.Header.Set("X-User-ID", "1")
	req.Header.Set("X-Apteva-Issuer-App", "portal")
	rec = httptest.NewRecorder()
	app.handleHTTPStats(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("delegated status=%d", rec.Code)
	}
}

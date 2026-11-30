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
	Stats             billingStats   `json:"stats"`
	Projects          []statsProject `json:"projects"`
	SelectedProjectID string         `json:"selected_project_id"`
	Error             string         `json:"error"`
}

// statsFixture: alpha and beta are visible, hidden is not. Revenue in EUR
// mostly, one USD payment, a refund, and open invoices (one overdue).
func statsFixture(t *testing.T, global bool) *App {
	t.Helper()
	pf := &statsProjectsPlatform{projects: []sdk.PlatformProject{
		{ID: "proj-alpha", Name: "Alpha"},
		{ID: "proj-beta", Name: "Beta"},
	}}
	var ctx *sdk.AppCtx
	if global {
		ctx = newGlobalTestCtx(t, tk.WithPlatform(pf))
	} else {
		ctx = newTestCtx(t, tk.WithPlatform(pf))
	}
	db := ctx.AppDB()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	now := time.Now().UTC()
	month := func(back int) string {
		return time.Date(now.Year(), now.Month(), 2, 10, 0, 0, 0, time.UTC).AddDate(0, -back, 0).Format(time.RFC3339)
	}
	for _, pid := range []string{"proj-alpha", "proj-beta", "proj-hidden", "test-proj"} {
		exec(`INSERT INTO customers (project_id, name) VALUES (?, ?)`, pid, "Customer "+pid)
	}
	cust := func(pid string) int64 {
		var id int64
		if err := db.QueryRow(`SELECT id FROM customers WHERE project_id = ?`, pid).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	pay := func(pid string, cents int64, cur, at string) {
		exec(`INSERT INTO payments (project_id, customer_id, amount_cents, currency, method, received_at) VALUES (?, ?, ?, ?, 'wire', ?)`,
			pid, cust(pid), cents, cur, at)
	}
	invoice := func(pid, status string, total, paid int64, cur, due string) {
		exec(`INSERT INTO invoices (project_id, customer_id, status, currency, total_cents, amount_paid_cents, due_date, paid_at) VALUES (?, ?, ?, ?, ?, ?, NULLIF(?, ''), CASE WHEN ? = 'paid' THEN ? END)`,
			pid, cust(pid), status, cur, total, paid, due, status, now.Format(time.RFC3339))
	}
	for _, pid := range []string{"proj-alpha", "test-proj"} {
		pay(pid, 10000, "EUR", month(0))
		pay(pid, 20000, "EUR", month(1))
		pay(pid, -5000, "EUR", month(1)) // refund
		pay(pid, 7000, "EUR", month(8))  // previous 6-month window
		pay(pid, 999, "USD", month(0))
		invoice(pid, "open", 30000, 10000, "EUR", now.AddDate(0, 0, -3).Format(time.RFC3339)) // overdue 20000
		invoice(pid, "open", 5000, 0, "EUR", now.AddDate(0, 0, 10).Format(time.RFC3339))
		invoice(pid, "paid", 10000, 10000, "EUR", "")
		invoice(pid, "draft", 90000, 0, "EUR", "")
	}
	pay("proj-beta", 4000, "EUR", month(2))
	pay("proj-hidden", 1000000, "EUR", month(0))
	invoice("proj-hidden", "open", 1000000, 0, "EUR", "")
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

// The Revenue widget must stay declared for project and All projects Home,
// and its data route must stay mounted.
func TestRevenueWidgetDeclared(t *testing.T) {
	m := (&App{}).Manifest()
	var found bool
	for _, c := range m.Provides.UIComponents {
		if c.Name != "revenue" {
			continue
		}
		found = true
		if c.Entry != "/ui/BillingRevenueWidget.mjs" || len(c.Slots) != 1 || c.Slots[0] != "dashboard.home" {
			t.Fatalf("revenue widget = %+v", c)
		}
	}
	if !found {
		t.Fatal("revenue widget missing from manifest")
	}
	raw, err := os.ReadFile("apteva.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "dashboard_scopes: [project, global]") {
		t.Fatal("revenue widget must declare dashboard_scopes: [project, global]")
	}
	if _, err := os.Stat("ui/BillingRevenueWidget.mjs"); err != nil {
		t.Fatalf("built widget bundle missing: %v", err)
	}
	var mounted bool
	for _, r := range (&App{}).HTTPRoutes() {
		mounted = mounted || r.Pattern == "/stats"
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
	if s.ThisMonthRevenue != 10000 || s.LastMonthRevenue != 15000 || s.PeriodRevenue != 25000 || s.PreviousRevenue != 7000 {
		t.Fatalf("this=%d last=%d period=%d prev=%d", s.ThisMonthRevenue, s.LastMonthRevenue, s.PeriodRevenue, s.PreviousRevenue)
	}
	if s.OutstandingCents != 25000 || s.OpenInvoices != 2 || s.OverdueCents != 20000 || s.OverdueInvoices != 1 {
		t.Fatalf("outstanding=%d/%d overdue=%d/%d", s.OutstandingCents, s.OpenInvoices, s.OverdueCents, s.OverdueInvoices)
	}
	if s.PaidInvoicesMonth != 1 {
		t.Fatalf("paid this month=%d", s.PaidInvoicesMonth)
	}
	if len(s.Currencies) != 2 || s.Currencies[0] != "EUR" || s.Currencies[1] != "USD" {
		t.Fatalf("currencies=%v", s.Currencies)
	}
	if len(s.ByProject) != 0 || len(out.Projects) != 0 {
		t.Fatalf("project scope leaked global fields: %+v %+v", s.ByProject, out.Projects)
	}

	_, usd := getStats(t, app, "/stats?currency=usd")
	if usd.Stats.Currency != "USD" || usd.Stats.ThisMonthRevenue != 999 || usd.Stats.OutstandingCents != 0 {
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
	// An unknown request falls back the same way.
	_, out = getStats(t, app, "/stats?currency=GBP")
	if out.Stats.Currency != "USD" {
		t.Fatalf("currency=%s", out.Stats.Currency)
	}
	stats, err := dbBillingStats(globalCtx.AppDB(), []string{"proj-beta"}, 6, "", "USD", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Currency != "EUR" || stats.PeriodRevenue != 4000 {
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
	// alpha 25000 + 7000 (month 8 is inside 12 months) + beta 4000; hidden excluded.
	if s.PeriodRevenue != 36000 || s.OutstandingCents != 25000 || len(s.Months) != 12 {
		t.Fatalf("period=%d outstanding=%d months=%d", s.PeriodRevenue, s.OutstandingCents, len(s.Months))
	}
	if len(out.Projects) != 2 || out.Projects[0].Name != "Alpha" {
		t.Fatalf("projects=%+v", out.Projects)
	}
	if len(s.ByProject) != 2 || s.ByProject[0].ProjectID != "proj-alpha" || s.ByProject[0].ProjectName != "Alpha" || s.ByProject[1].RevenueCents != 4000 {
		t.Fatalf("by project=%+v", s.ByProject)
	}

	code, out = getStats(t, app, "/stats?scope=global&project_id=proj-beta&currency=EUR")
	if code != http.StatusOK || out.SelectedProjectID != "proj-beta" || out.Stats.PeriodRevenue != 4000 || out.Stats.OutstandingCents != 0 {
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
	// Global install without a project and without scope=global.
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

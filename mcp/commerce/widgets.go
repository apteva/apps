package main

import (
	"database/sql"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Data for the two dashboard Home widgets, Sales and Orders to handle.
// Both answer for one project, or with scope=global for every project the
// viewer can see (the platform says which; the browser never does).

var salesWidgetDays = map[int]bool{7: true, 30: true, 90: true}

const (
	widgetSQLTime = "2006-01-02 15:04:05"
	// A refund still waiting this long for Billing's answer needs a look.
	refundUnknownAfter = 15 * time.Minute
	ordersWidgetLimit  = 50
)

// paidSale is the condition every Sales number uses: money was received,
// whether or not some of it was refunded since.
// Every query aliases commerce_sales as s.
const paidSale = "s.payment_status IN ('paid','partially_refunded','refunded') AND s.paid_at IS NOT NULL"

type widgetProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type widgetStore struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type salesBucket struct {
	Start           string `json:"start"` // YYYY-MM-DD, UTC
	NetRevenueCents int64  `json:"net_revenue_cents"`
	Orders          int64  `json:"orders"`
}

type salesTopProduct struct {
	Title      string  `json:"title"`
	Quantity   float64 `json:"quantity"`
	SalesCents int64   `json:"sales_cents"`
}

type salesProject struct {
	ProjectID       string `json:"project_id"`
	ProjectName     string `json:"project_name,omitempty"`
	NetRevenueCents int64  `json:"net_revenue_cents"`
	Orders          int64  `json:"orders"`
}

type salesStats struct {
	Currency   string   `json:"currency"`
	Currencies []string `json:"currencies"`
	Days       int      `json:"days"`
	BucketSize string   `json:"bucket_size"` // day | week

	NetRevenueCents         int64 `json:"net_revenue_cents"`
	PreviousNetRevenueCents int64 `json:"previous_net_revenue_cents"`
	Orders                  int64 `json:"orders"`
	PreviousOrders          int64 `json:"previous_orders"`
	AverageOrderCents       int64 `json:"average_order_cents"`

	// Profit only counts sales whose costs are all known.
	GrossProfitCents       int64 `json:"gross_profit_cents"`
	ProfitNetRevenueCents  int64 `json:"profit_net_revenue_cents"`
	ProfitKnownOrders      int64 `json:"profit_known_orders"`
	GrossMarginBasisPoints int64 `json:"gross_margin_bps"`

	Buckets     []salesBucket     `json:"buckets"`
	TopProducts []salesTopProduct `json:"top_products"`
	ByProject   []salesProject    `json:"by_project,omitempty"`
}

// widgetScope resolves which projects a widget request reads. It writes the
// error itself.
func widgetScope(w http.ResponseWriter, r *http.Request) (ids []string, names map[string]string, list []widgetProject, selected string, global, ok bool) {
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	if scope != "" && scope != "global" {
		httpErr(w, http.StatusBadRequest, "scope must be global when provided")
		return
	}
	if globalCtx == nil || globalCtx.AppDB() == nil {
		httpErr(w, http.StatusServiceUnavailable, "commerce is not mounted")
		return
	}
	if scope != "global" {
		_, pid, err := requestAppContext(r)
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		return []string{pid}, map[string]string{}, nil, pid, false, true
	}
	if strings.TrimSpace(r.Header.Get("X-Apteva-Issuer-App")) != "" || strings.TrimSpace(r.Header.Get("X-Apteva-Issuer-Install-ID")) != "" {
		httpErr(w, http.StatusForbidden, "All projects views are unavailable to delegated application users")
		return
	}
	user := strings.TrimSpace(firstNonEmpty(r.Header.Get("X-User-ID"), r.Header.Get("X-Apteva-User-ID")))
	if id, _ := strconv.ParseInt(user, 10, 64); id <= 0 {
		httpErr(w, http.StatusUnauthorized, "authenticated user required")
		return
	}
	ctx := globalCtx.WithUserSession(r)
	if ctx == nil || ctx.PlatformAPI() == nil {
		httpErr(w, http.StatusServiceUnavailable, "platform unavailable")
		return
	}
	projects, err := ctx.PlatformAPI().ListProjects()
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "unable to list projects")
		return
	}
	names, ids, list = map[string]string{}, []string{}, []widgetProject{}
	for _, p := range projects {
		id := strings.TrimSpace(p.ID)
		if id == "" {
			continue
		}
		if _, seen := names[id]; seen {
			continue
		}
		names[id] = p.Name
		ids = append(ids, id)
		list = append(list, widgetProject{ID: id, Name: p.Name})
	}
	selected = strings.TrimSpace(r.URL.Query().Get("project_id"))
	if selected != "" {
		if _, found := names[selected]; !found {
			httpErr(w, http.StatusForbidden, "project is not visible to this user")
			return
		}
		ids = []string{selected}
	}
	return ids, names, list, selected, true, true
}

func widgetPlaceholders(n int) string {
	if n <= 0 {
		return "NULL"
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func widgetArgs(ids []string, rest ...any) []any {
	out := make([]any, 0, len(ids)+len(rest))
	for _, id := range ids {
		out = append(out, id)
	}
	return append(out, rest...)
}

// widgetStores lists the stores of a single project for the store picker.
func widgetStores(db *sql.DB, ids []string) ([]widgetStore, error) {
	if len(ids) != 1 {
		return nil, nil
	}
	rows, err := db.Query(`SELECT id, name FROM commerce_stores WHERE project_id=? AND archived_at IS NULL ORDER BY name`, ids[0])
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []widgetStore{}
	for rows.Next() {
		var s widgetStore
		if err := rows.Scan(&s.ID, &s.Name); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (a *App) handleWidgetSales(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	q := r.URL.Query()
	days := 30
	if raw := strings.TrimSpace(q.Get("days")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || !salesWidgetDays[n] {
			httpErr(w, http.StatusBadRequest, "days must be 7, 30 or 90")
			return
		}
		days = n
	}
	storeID, _ := strconv.ParseInt(strings.TrimSpace(q.Get("store_id")), 10, 64)
	ids, names, list, selected, global, ok := widgetScope(w, r)
	if !ok {
		return
	}
	db := globalCtx.AppDB()
	if global {
		storeID = 0
	}
	stats, err := dbSalesWidget(db, ids, storeID, days, strings.ToUpper(strings.TrimSpace(q.Get("currency"))), global && selected == "", time.Now())
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range stats.ByProject {
		stats.ByProject[i].ProjectName = names[stats.ByProject[i].ProjectID]
	}
	out := map[string]any{"stats": stats}
	if global {
		out["projects"], out["selected_project_id"] = list, selected
	} else {
		stores, err := widgetStores(db, ids)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		out["stores"] = stores
	}
	httpJSON(w, out)
}

// dbSalesWidget adds up paid sales over the last days and the same length
// before it, one currency at a time: the requested one, else the one with
// the most net revenue in the period.
func dbSalesWidget(db *sql.DB, ids []string, storeID int64, days int, currency string, byProject bool, now time.Time) (*salesStats, error) {
	now = now.UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	start := today.AddDate(0, 0, -(days - 1))
	prevStart := start.AddDate(0, 0, -days)
	end := today.AddDate(0, 0, 1)

	where := "s.project_id IN (" + widgetPlaceholders(len(ids)) + ") AND " + paidSale
	base := widgetArgs(ids)
	if storeID != 0 {
		where += " AND s.store_id=?"
		base = append(base, storeID)
	}

	stats := &salesStats{Days: days, BucketSize: "day", Currencies: []string{}, Buckets: []salesBucket{}, TopProducts: []salesTopProduct{}}
	rows, err := db.Query(`SELECT currency, COALESCE(SUM(net_revenue_cents),0) FROM commerce_sales s WHERE `+where+
		` AND paid_at>=? AND paid_at<? GROUP BY currency ORDER BY 2 DESC, currency`,
		append(append([]any{}, base...), prevStart.Format(widgetSQLTime), end.Format(widgetSQLTime))...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var code string
		var amount int64
		if err := rows.Scan(&code, &amount); err != nil {
			rows.Close()
			return nil, err
		}
		stats.Currencies = append(stats.Currencies, strings.ToUpper(code))
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	stats.Currency = currency
	if stats.Currency == "" || !containsString(stats.Currencies, stats.Currency) {
		stats.Currency = ""
		if len(stats.Currencies) > 0 {
			stats.Currency = stats.Currencies[0]
		}
	}
	if stats.Currency == "" {
		stats.Currency = "USD"
		if len(ids) == 1 {
			_ = db.QueryRow(`SELECT default_currency FROM commerce_stores WHERE project_id=? AND archived_at IS NULL ORDER BY id LIMIT 1`, ids[0]).Scan(&stats.Currency)
		}
	}
	sort.Strings(stats.Currencies)
	where += " AND s.currency=?"
	base = append(base, stats.Currency)
	args := func(extra ...any) []any { return append(append([]any{}, base...), extra...) }

	period := []any{start.Format(widgetSQLTime), end.Format(widgetSQLTime)}
	if err := db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(net_revenue_cents),0),
		COALESCE(SUM(CASE WHEN profitability_status='complete' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN profitability_status='complete' THEN gross_profit_cents ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN profitability_status='complete' THEN net_revenue_cents ELSE 0 END),0)
		FROM commerce_sales s WHERE `+where+` AND paid_at>=? AND paid_at<?`, args(period...)...).
		Scan(&stats.Orders, &stats.NetRevenueCents, &stats.ProfitKnownOrders, &stats.GrossProfitCents, &stats.ProfitNetRevenueCents); err != nil {
		return nil, err
	}
	if err := db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(net_revenue_cents),0) FROM commerce_sales s WHERE `+where+` AND paid_at>=? AND paid_at<?`,
		args(prevStart.Format(widgetSQLTime), start.Format(widgetSQLTime))...).Scan(&stats.PreviousOrders, &stats.PreviousNetRevenueCents); err != nil {
		return nil, err
	}
	if stats.Orders > 0 {
		stats.AverageOrderCents = stats.NetRevenueCents / stats.Orders
	}
	if stats.ProfitNetRevenueCents > 0 {
		stats.GrossMarginBasisPoints = stats.GrossProfitCents * 10000 / stats.ProfitNetRevenueCents
	}

	// Days for 7 and 30, weeks (starting on the period's first day) for 90.
	step := 1
	if days > 30 {
		stats.BucketSize, step = "week", 7
	}
	index := map[string]int{}
	for d := start; d.Before(end); d = d.AddDate(0, 0, step) {
		index[d.Format("2006-01-02")] = len(stats.Buckets)
		stats.Buckets = append(stats.Buckets, salesBucket{Start: d.Format("2006-01-02")})
	}
	rows, err = db.Query(`SELECT substr(paid_at,1,10), COUNT(*), COALESCE(SUM(net_revenue_cents),0) FROM commerce_sales s WHERE `+where+
		` AND paid_at>=? AND paid_at<? GROUP BY 1`, args(period...)...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var day string
		var orders, amount int64
		if err := rows.Scan(&day, &orders, &amount); err != nil {
			rows.Close()
			return nil, err
		}
		paid, err := time.Parse("2006-01-02", day)
		if err != nil {
			continue
		}
		offset := int(paid.Sub(start).Hours()/24) / step
		key := start.AddDate(0, 0, offset*step).Format("2006-01-02")
		if i, found := index[key]; found {
			stats.Buckets[i].Orders += orders
			stats.Buckets[i].NetRevenueCents += amount
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	rows, err = db.Query(`SELECT i.title_snapshot, COALESCE(SUM(i.quantity),0),
		COALESCE(SUM(CAST(ROUND(i.unit_amount_cents*i.quantity) AS INTEGER)),0)
		FROM commerce_sale_items i JOIN commerce_sales s ON s.id=i.sale_id
		WHERE `+where+` AND s.paid_at>=? AND s.paid_at<? GROUP BY COALESCE(i.listing_id, i.title_snapshot), i.title_snapshot ORDER BY 3 DESC, 1 LIMIT 5`, args(period...)...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p salesTopProduct
		if err := rows.Scan(&p.Title, &p.Quantity, &p.SalesCents); err != nil {
			rows.Close()
			return nil, err
		}
		stats.TopProducts = append(stats.TopProducts, p)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	if byProject {
		rows, err = db.Query(`SELECT project_id, COUNT(*), COALESCE(SUM(net_revenue_cents),0) FROM commerce_sales s WHERE `+where+
			` AND paid_at>=? AND paid_at<? GROUP BY project_id ORDER BY 3 DESC, project_id`, args(period...)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var p salesProject
			if err := rows.Scan(&p.ProjectID, &p.Orders, &p.NetRevenueCents); err != nil {
				rows.Close()
				return nil, err
			}
			stats.ByProject = append(stats.ByProject, p)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return stats, nil
}

func containsString(list []string, value string) bool {
	for _, v := range list {
		if v == value {
			return true
		}
	}
	return false
}

// ---- Orders to handle ----

type orderToHandle struct {
	Kind        string `json:"kind"` // follow_up_failed | supplier_review | supplier_failed | supplier_late | refund_unknown
	SaleID      int64  `json:"sale_id"`
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name,omitempty"`
	StoreName   string `json:"store_name"`
	Reference   string `json:"reference"` // invoice number, else "Sale <id>"
	Customer    string `json:"customer"`
	Detail      string `json:"detail"`
	AmountCents int64  `json:"amount_cents"`
	Currency    string `json:"currency"`
	Since       string `json:"since"` // RFC 3339, UTC
}

type ordersToHandle struct {
	Items         []orderToHandle `json:"items"`
	Total         int             `json:"total"`
	Counts        map[string]int  `json:"counts"`
	LateAfterDays int             `json:"late_after_days"`
}

var ordersLateDays = map[int]bool{2: true, 3: true, 5: true}

func (a *App) handleWidgetOrders(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	q := r.URL.Query()
	lateDays := 3
	if raw := strings.TrimSpace(q.Get("late_after_days")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || !ordersLateDays[n] {
			httpErr(w, http.StatusBadRequest, "late_after_days must be 2, 3 or 5")
			return
		}
		lateDays = n
	}
	storeID, _ := strconv.ParseInt(strings.TrimSpace(q.Get("store_id")), 10, 64)
	ids, names, list, selected, global, ok := widgetScope(w, r)
	if !ok {
		return
	}
	db := globalCtx.AppDB()
	if global {
		storeID = 0
	}
	out, err := dbOrdersToHandle(db, ids, storeID, lateDays, time.Now())
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range out.Items {
		out.Items[i].ProjectName = names[out.Items[i].ProjectID]
	}
	resp := map[string]any{"orders": out}
	if global {
		resp["projects"], resp["selected_project_id"] = list, selected
	} else {
		stores, err := widgetStores(db, ids)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		resp["stores"] = stores
	}
	httpJSON(w, resp)
}

// dbOrdersToHandle lists the paid sales a person has to act on, oldest
// first. Sales without a supplier are not listed as late: Commerce cannot
// see their fulfilment.
func dbOrdersToHandle(db *sql.DB, ids []string, storeID int64, lateDays int, now time.Time) (*ordersToHandle, error) {
	now = now.UTC()
	scope := "s.project_id IN (" + widgetPlaceholders(len(ids)) + ")"
	base := widgetArgs(ids)
	if storeID != 0 {
		scope += " AND s.store_id=?"
		base = append(base, storeID)
	}
	args := func(extra ...any) []any { return append(append([]any{}, base...), extra...) }
	lateBefore := now.Add(-time.Duration(lateDays) * 24 * time.Hour).Format(widgetSQLTime)
	refundBefore := now.Add(-refundUnknownAfter).Format(widgetSQLTime)

	const saleCols = `s.id, s.project_id, COALESCE(st.name,''), s.invoice_number, s.customer_name, s.customer_email, s.total_cents, s.currency`
	const fromSales = ` FROM commerce_sales s LEFT JOIN commerce_stores st ON st.id=s.store_id WHERE `
	queries := []struct {
		kind  string
		query string
		args  []any
	}{
		{"follow_up_failed", `SELECT ` + saleCols + `, s.processing_error, COALESCE(s.paid_at, s.updated_at)` + fromSales + scope +
			` AND ` + paidSale + ` AND s.processing_error<>''`, args()},
		{"supplier_review", `SELECT ` + saleCols + `, '', COALESCE(s.paid_at, s.updated_at)` + fromSales + scope +
			` AND ` + paidSale + ` AND s.fulfillment_status='review'`, args()},
		{"supplier_failed", `SELECT ` + saleCols + `, COALESCE((SELECT j.error FROM commerce_dispatch_jobs j WHERE j.sale_id=s.id AND j.status='failed' ORDER BY j.id DESC LIMIT 1),''), s.updated_at` +
			fromSales + scope + ` AND ` + paidSale + ` AND s.fulfillment_status='failed'`, args()},
		{"supplier_late", `SELECT ` + saleCols + `, s.fulfillment_status, s.paid_at` + fromSales + scope +
			` AND ` + paidSale + ` AND s.fulfillment_status IN ('queued','submitted') AND s.paid_at<?`, args(lateBefore)},
		{"refund_unknown", `SELECT s.id, s.project_id, COALESCE(st.name,''), s.invoice_number, s.customer_name, s.customer_email, r.amount_cents, r.currency, r.status, r.updated_at
			FROM commerce_sale_refund_requests r JOIN commerce_sales s ON s.id=r.sale_id AND s.project_id=r.project_id
			LEFT JOIN commerce_stores st ON st.id=s.store_id WHERE ` + scope +
			` AND r.status IN ('pending','submitted','unknown') AND r.updated_at<?`, args(refundBefore)},
	}
	out := &ordersToHandle{Items: []orderToHandle{}, Counts: map[string]int{}, LateAfterDays: lateDays}
	for _, q := range queries {
		rows, err := db.Query(q.query, q.args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var item orderToHandle
			var invoice, name, email, since string
			if err := rows.Scan(&item.SaleID, &item.ProjectID, &item.StoreName, &invoice, &name, &email,
				&item.AmountCents, &item.Currency, &item.Detail, &since); err != nil {
				rows.Close()
				return nil, err
			}
			item.Kind = q.kind
			item.Reference = firstNonEmpty(strings.TrimSpace(invoice), "Sale "+strconv.FormatInt(item.SaleID, 10))
			item.Customer = firstNonEmpty(strings.TrimSpace(name), strings.TrimSpace(email))
			item.Currency = strings.ToUpper(item.Currency)
			item.Since = widgetRFC3339(since)
			out.Items = append(out.Items, item)
			out.Counts[q.kind]++
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	sort.SliceStable(out.Items, func(i, j int) bool { return out.Items[i].Since < out.Items[j].Since })
	out.Total = len(out.Items)
	if len(out.Items) > ordersWidgetLimit {
		out.Items = out.Items[:ordersWidgetLimit]
	}
	return out, nil
}

// widgetRFC3339 turns a SQLite timestamp into RFC 3339 UTC.
func widgetRFC3339(value string) string {
	value = strings.TrimSpace(value)
	for _, layout := range []string{widgetSQLTime, time.RFC3339Nano, "2006-01-02T15:04:05Z", "2006-01-02 15:04:05.999999999-07:00"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return value
}

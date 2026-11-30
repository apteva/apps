package main

import (
	"database/sql"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Spending summary for the dashboard widget. Spending is cash out: bill
// payments recorded, net of vendor refunds and payment reversals (both are
// stored as negative bill_payments rows), bucketed by the UTC month of
// sent_at. Unpaid and overdue come from bills still to pay (received,
// approved, scheduled), net of payments and credits. Disputed bills are
// left out until they are resolved. Money is never summed across
// currencies; one currency is reported at a time.

var statsMonthOptions = map[int]bool{6: true, 12: true, 24: true}

// Bills that still have to be paid. Disputed and void bills are not.
const statsUnpaidStatuses = `('received','approved','scheduled')`

type statsMonth struct {
	Month        string `json:"month"` // YYYY-MM
	SpentCents   int64  `json:"spent_cents"`
	PaymentCount int    `json:"payment_count"`
}

type statsProjectSpend struct {
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name,omitempty"`
	SpentCents  int64  `json:"spent_cents"`
}

type statsVendorSpend struct {
	VendorID   int64  `json:"vendor_id"`
	VendorName string `json:"vendor_name"`
	ProjectID  string `json:"project_id"`
	SpentCents int64  `json:"spent_cents"`
}

type spendingStats struct {
	Currency       string              `json:"currency"`
	Currencies     []string            `json:"currencies"`
	PeriodMonths   int                 `json:"period_months"`
	Months         []statsMonth        `json:"months"`
	PeriodSpent    int64               `json:"period_spent_cents"`
	PreviousSpent  int64               `json:"previous_period_spent_cents"`
	ThisMonthSpent int64               `json:"this_month_spent_cents"`
	LastMonthSpent int64               `json:"last_month_spent_cents"`
	UnpaidCents    int64               `json:"unpaid_cents"`
	UnpaidBills    int                 `json:"unpaid_bills"`
	OverdueCents   int64               `json:"overdue_cents"`
	OverdueBills   int                 `json:"overdue_bills"`
	PaidBillsMonth int                 `json:"paid_bills_this_month"`
	TopVendors     []statsVendorSpend  `json:"top_vendors"`
	ByProject      []statsProjectSpend `json:"by_project,omitempty"`
}

type statsProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// statsMonthKeys returns the last n months ending with now's month, oldest
// first, plus the start of the window and of the previous window (UTC).
func statsMonthKeys(now time.Time, n int) (keys []string, start, prevStart time.Time) {
	now = now.UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	start = first.AddDate(0, -(n - 1), 0)
	prevStart = start.AddDate(0, -n, 0)
	for i := 0; i < n; i++ {
		keys = append(keys, start.AddDate(0, i, 0).Format("2006-01"))
	}
	return keys, start, prevStart
}

func statsPlaceholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// unpaidBalanceSQL is the open balance of one bill row `b`: total less net
// payments less credits, never negative.
const unpaidBalanceSQL = `max(b.total_cents - b.amount_paid_cents - COALESCE((SELECT sum(a.amount_minor) FROM bill_adjustments a WHERE a.bill_id = b.id AND a.kind = 'credit'),0), 0)`

// dbSpendingStats reads the summary for the given projects. currency picks
// the reported currency; when empty or unknown, defaultCurrency is used if it
// has activity, else the currency with the most spending in the window.
func dbSpendingStats(db *sql.DB, projectIDs []string, months int, currency, defaultCurrency string, now time.Time) (*spendingStats, error) {
	keys, start, prevStart := statsMonthKeys(now, months)
	out := &spendingStats{PeriodMonths: months, Currencies: []string{}, Months: []statsMonth{}, TopVendors: []statsVendorSpend{}}
	if len(projectIDs) == 0 {
		for _, k := range keys {
			out.Months = append(out.Months, statsMonth{Month: k})
		}
		out.Currency = strings.ToUpper(defaultCurrency)
		return out, nil
	}
	in := statsPlaceholders(len(projectIDs))
	pargs := make([]any, 0, len(projectIDs))
	for _, id := range projectIDs {
		pargs = append(pargs, id)
	}
	with := func(before []any, after ...any) []any {
		return append(append(append([]any{}, before...), pargs...), after...)
	}

	// Currencies with activity: payments since the previous window, or bills
	// still to pay.
	activity := map[string]int64{}
	rows, err := db.Query(
		`SELECT upper(currency), COALESCE(sum(CASE WHEN julianday(sent_at) >= julianday(?) THEN amount_cents ELSE 0 END),0)
		 FROM bill_payments WHERE project_id IN (`+in+`) AND julianday(sent_at) >= julianday(?)
		 GROUP BY upper(currency)`,
		with([]any{start.Format(time.RFC3339)}, prevStart.Format(time.RFC3339))...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var cur string
		var cents int64
		if err := rows.Scan(&cur, &cents); err != nil {
			rows.Close()
			return nil, err
		}
		activity[cur] = cents
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = db.Query(
		`SELECT DISTINCT upper(b.currency) FROM bills b
		 WHERE b.project_id IN (`+in+`) AND b.deleted_at IS NULL AND b.status IN `+statsUnpaidStatuses+`
		   AND `+unpaidBalanceSQL+` > 0`, pargs...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var cur string
		if err := rows.Scan(&cur); err != nil {
			rows.Close()
			return nil, err
		}
		if _, ok := activity[cur]; !ok {
			activity[cur] = 0
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for cur := range activity {
		out.Currencies = append(out.Currencies, cur)
	}
	sort.Slice(out.Currencies, func(i, j int) bool {
		a, b := out.Currencies[i], out.Currencies[j]
		if activity[a] != activity[b] {
			return activity[a] > activity[b]
		}
		return a < b
	})
	currency = strings.ToUpper(strings.TrimSpace(currency))
	defaultCurrency = strings.ToUpper(strings.TrimSpace(defaultCurrency))
	if _, ok := activity[currency]; !ok {
		if _, ok := activity[defaultCurrency]; ok || len(out.Currencies) == 0 {
			currency = defaultCurrency
		} else {
			currency = out.Currencies[0]
		}
	}
	if currency == "" {
		currency = "USD"
	}
	out.Currency = currency

	// Monthly spending in the window and the previous window's total.
	for _, k := range keys {
		out.Months = append(out.Months, statsMonth{Month: k})
	}
	byMonth := map[string]*statsMonth{}
	for i := range out.Months {
		byMonth[out.Months[i].Month] = &out.Months[i]
	}
	rows, err = db.Query(
		`SELECT strftime('%Y-%m', julianday(sent_at)), COALESCE(sum(amount_cents),0), sum(amount_cents > 0)
		 FROM bill_payments
		 WHERE project_id IN (`+in+`) AND upper(currency) = ? AND julianday(sent_at) >= julianday(?)
		 GROUP BY 1`,
		with(nil, currency, prevStart.Format(time.RFC3339))...)
	if err != nil {
		return nil, err
	}
	startKey := start.Format("2006-01")
	for rows.Next() {
		var month sql.NullString
		var cents int64
		var count int
		if err := rows.Scan(&month, &cents, &count); err != nil {
			rows.Close()
			return nil, err
		}
		if !month.Valid {
			continue
		}
		if m, ok := byMonth[month.String]; ok {
			m.SpentCents = cents
			m.PaymentCount = count
			out.PeriodSpent += cents
		} else if month.String < startKey {
			out.PreviousSpent += cents
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out.ThisMonthSpent = out.Months[len(out.Months)-1].SpentCents
	if len(out.Months) > 1 {
		out.LastMonthSpent = out.Months[len(out.Months)-2].SpentCents
	}

	// Unpaid and overdue balances on bills still to pay.
	nowArg := now.UTC().Format(time.RFC3339)
	if err := db.QueryRow(
		`SELECT COALESCE(sum(bal),0), count(*),
		        COALESCE(sum(CASE WHEN overdue THEN bal ELSE 0 END),0),
		        COALESCE(sum(overdue),0)
		 FROM (
		   SELECT `+unpaidBalanceSQL+` AS bal,
		          (b.due_date IS NOT NULL AND b.due_date <> '' AND julianday(b.due_date) < julianday(?)) AS overdue
		   FROM bills b
		   WHERE b.project_id IN (`+in+`) AND b.deleted_at IS NULL AND b.status IN `+statsUnpaidStatuses+`
		     AND upper(b.currency) = ?
		 ) WHERE bal > 0`,
		with([]any{nowArg}, currency)...,
	).Scan(&out.UnpaidCents, &out.UnpaidBills, &out.OverdueCents, &out.OverdueBills); err != nil {
		return nil, err
	}
	monthStart := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	if err := db.QueryRow(
		`SELECT count(*) FROM bills
		 WHERE project_id IN (`+in+`) AND deleted_at IS NULL AND status = 'paid' AND upper(currency) = ?
		   AND paid_at IS NOT NULL AND julianday(paid_at) >= julianday(?)`,
		with(nil, currency, monthStart)...,
	).Scan(&out.PaidBillsMonth); err != nil {
		return nil, err
	}

	// Top vendors by net spending in the window.
	rows, err = db.Query(
		`SELECT p.vendor_id, COALESCE(v.name, ''), p.project_id, sum(p.amount_cents)
		 FROM bill_payments p LEFT JOIN vendors v ON v.id = p.vendor_id
		 WHERE p.project_id IN (`+in+`) AND upper(p.currency) = ? AND julianday(p.sent_at) >= julianday(?)
		 GROUP BY p.vendor_id HAVING sum(p.amount_cents) > 0
		 ORDER BY 4 DESC, p.vendor_id LIMIT 6`,
		with(nil, currency, start.Format(time.RFC3339))...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var v statsVendorSpend
		if err := rows.Scan(&v.VendorID, &v.VendorName, &v.ProjectID, &v.SpentCents); err != nil {
			rows.Close()
			return nil, err
		}
		out.TopVendors = append(out.TopVendors, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Per-project spending in the window, for the All projects view.
	if len(projectIDs) > 1 {
		rows, err = db.Query(
			`SELECT project_id, COALESCE(sum(amount_cents),0) FROM bill_payments
			 WHERE project_id IN (`+in+`) AND upper(currency) = ? AND julianday(sent_at) >= julianday(?)
			 GROUP BY project_id HAVING sum(amount_cents) <> 0 ORDER BY 2 DESC, project_id`,
			with(nil, currency, start.Format(time.RFC3339))...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var p statsProjectSpend
			if err := rows.Scan(&p.ProjectID, &p.SpentCents); err != nil {
				rows.Close()
				return nil, err
			}
			out.ByProject = append(out.ByProject, p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func statsRequestUser(r *http.Request) int64 {
	raw := strings.TrimSpace(r.Header.Get("X-User-ID"))
	if raw == "" {
		raw = strings.TrimSpace(r.Header.Get("X-Apteva-User-ID"))
	}
	id, _ := strconv.ParseInt(raw, 10, 64)
	return id
}

// Delegated application users carry issuer markers the platform signs.
func statsRequestDelegated(r *http.Request) bool {
	return strings.TrimSpace(r.Header.Get("X-Apteva-Issuer-App")) != "" ||
		strings.TrimSpace(r.Header.Get("X-Apteva-Issuer-Install-ID")) != ""
}

// statsGlobalProjects is the project set an All projects request may read:
// the projects the platform lists for this install with the viewer's
// session, narrowed to a selected project_id that must be in that list. The
// browser never supplies the set. It writes the error itself.
func statsGlobalProjects(w http.ResponseWriter, r *http.Request) (ids []string, names map[string]string, list []statsProject, selected string, ok bool) {
	if statsRequestDelegated(r) {
		httpErr(w, http.StatusForbidden, "All projects views are unavailable to delegated application users")
		return
	}
	if statsRequestUser(r) <= 0 {
		httpErr(w, http.StatusUnauthorized, "authenticated user required")
		return
	}
	var ctx *sdk.AppCtx
	if globalCtx != nil {
		ctx = globalCtx.WithUserSession(r)
	}
	if ctx == nil || ctx.PlatformAPI() == nil {
		httpErr(w, http.StatusServiceUnavailable, "platform unavailable")
		return
	}
	projects, err := ctx.PlatformAPI().ListProjects()
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "unable to list projects")
		return
	}
	names = map[string]string{}
	ids = []string{}
	list = []statsProject{}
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
		list = append(list, statsProject{ID: id, Name: p.Name})
	}
	selected = strings.TrimSpace(r.URL.Query().Get("project_id"))
	if selected != "" {
		if _, found := names[selected]; !found {
			httpErr(w, http.StatusForbidden, "project is not visible to this user")
			return
		}
		ids = []string{selected}
	}
	return ids, names, list, selected, true
}

// GET /stats?months=6|12|24[&currency=EUR][&scope=global][&project_id=]
func (a *App) handleHTTPStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	q := r.URL.Query()
	scope := strings.TrimSpace(q.Get("scope"))
	if scope != "" && scope != "global" {
		httpErr(w, http.StatusBadRequest, "scope must be global when provided")
		return
	}
	months := 6
	if raw := strings.TrimSpace(q.Get("months")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || !statsMonthOptions[n] {
			httpErr(w, http.StatusBadRequest, "months must be 6, 12 or 24")
			return
		}
		months = n
	}
	currency := strings.TrimSpace(q.Get("currency"))
	if globalCtx == nil || globalCtx.AppDB() == nil {
		httpErr(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	db := globalCtx.AppDB()
	if scope == "global" {
		ids, names, list, selected, ok := statsGlobalProjects(w, r)
		if !ok {
			return
		}
		stats, err := dbSpendingStats(db, ids, months, currency, configString(globalCtx, "default_currency", "USD"), time.Now())
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		for i := range stats.ByProject {
			stats.ByProject[i].ProjectName = names[stats.ByProject[i].ProjectID]
		}
		httpJSON(w, map[string]any{"stats": stats, "projects": list, "selected_project_id": selected})
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	stats, err := dbSpendingStats(db, []string{pid}, months, currency, configString(getAppCtx(r), "default_currency", "USD"), time.Now())
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"stats": stats})
}

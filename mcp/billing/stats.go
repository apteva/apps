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

// Revenue summary for the dashboard widget. Revenue is cash: payments
// received, net of refunds (refund rows are negative payments), bucketed by
// the UTC month of received_at. Outstanding and overdue come from open
// invoices, the same balance as the customer totals. Money is never summed
// across currencies; one currency is reported at a time.

var statsMonthOptions = map[int]bool{6: true, 12: true, 24: true}

type statsMonth struct {
	Month        string `json:"month"` // YYYY-MM
	RevenueCents int64  `json:"revenue_cents"`
	PaymentCount int    `json:"payment_count"`
}

type statsProjectRevenue struct {
	ProjectID    string `json:"project_id"`
	ProjectName  string `json:"project_name,omitempty"`
	RevenueCents int64  `json:"revenue_cents"`
}

type billingStats struct {
	Currency          string                `json:"currency"`
	Currencies        []string              `json:"currencies"`
	PeriodMonths      int                   `json:"period_months"`
	Months            []statsMonth          `json:"months"`
	PeriodRevenue     int64                 `json:"period_revenue_cents"`
	PreviousRevenue   int64                 `json:"previous_period_revenue_cents"`
	ThisMonthRevenue  int64                 `json:"this_month_revenue_cents"`
	LastMonthRevenue  int64                 `json:"last_month_revenue_cents"`
	OutstandingCents  int64                 `json:"outstanding_cents"`
	OpenInvoices      int                   `json:"open_invoices"`
	OverdueCents      int64                 `json:"overdue_cents"`
	OverdueInvoices   int                   `json:"overdue_invoices"`
	PaidInvoicesMonth int                   `json:"paid_invoices_this_month"`
	ByProject         []statsProjectRevenue `json:"by_project,omitempty"`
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

// dbBillingStats reads the summary for the given projects. currency picks the
// reported currency; when empty or unknown, defaultCurrency is used if it has
// activity, else the currency with the most revenue in the window.
func dbBillingStats(db *sql.DB, projectIDs []string, months int, currency, defaultCurrency string, now time.Time) (*billingStats, error) {
	keys, start, prevStart := statsMonthKeys(now, months)
	out := &billingStats{PeriodMonths: months, Currencies: []string{}, Months: []statsMonth{}}
	if len(projectIDs) == 0 {
		for _, k := range keys {
			out.Months = append(out.Months, statsMonth{Month: k})
		}
		out.Currency = strings.ToUpper(defaultCurrency)
		return out, nil
	}
	in := statsPlaceholders(len(projectIDs))
	pargs := make([]any, 0, len(projectIDs)+2)
	for _, id := range projectIDs {
		pargs = append(pargs, id)
	}

	// Currencies with activity: payments since the previous window, or open
	// invoices with a balance.
	activity := map[string]int64{}
	rows, err := db.Query(
		`SELECT upper(currency), COALESCE(sum(CASE WHEN julianday(received_at) >= julianday(?) THEN amount_cents ELSE 0 END),0)
		 FROM payments WHERE project_id IN (`+in+`) AND julianday(received_at) >= julianday(?)
		 GROUP BY upper(currency)`,
		append(append([]any{start.Format(time.RFC3339)}, pargs...), prevStart.Format(time.RFC3339))...)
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
		`SELECT DISTINCT upper(currency) FROM invoices
		 WHERE project_id IN (`+in+`) AND deleted_at IS NULL AND status = 'open' AND total_cents > amount_paid_cents`, pargs...)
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
	// Requested currency, else the install's default currency when it has
	// activity, else the busiest one, else the default.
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

	// Monthly revenue in the window and the previous window's total.
	byMonth := map[string]*statsMonth{}
	for _, k := range keys {
		m := statsMonth{Month: k}
		out.Months = append(out.Months, m)
	}
	for i := range out.Months {
		byMonth[out.Months[i].Month] = &out.Months[i]
	}
	rows, err = db.Query(
		`SELECT strftime('%Y-%m', julianday(received_at)), COALESCE(sum(amount_cents),0), sum(amount_cents > 0)
		 FROM payments
		 WHERE project_id IN (`+in+`) AND upper(currency) = ? AND julianday(received_at) >= julianday(?)
		 GROUP BY 1`,
		append(append(append([]any{}, pargs...), currency), prevStart.Format(time.RFC3339))...)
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
			m.RevenueCents = cents
			m.PaymentCount = count
			out.PeriodRevenue += cents
		} else if month.String < startKey {
			out.PreviousRevenue += cents
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out.ThisMonthRevenue = out.Months[len(out.Months)-1].RevenueCents
	if len(out.Months) > 1 {
		out.LastMonthRevenue = out.Months[len(out.Months)-2].RevenueCents
	}

	// A calendar due date includes that entire UTC day. A timestamp has
	// an explicit deadline and should be compared as an instant.
	nowArg := now.UTC().Format(time.RFC3339Nano)
	if err := db.QueryRow(
		`WITH balances AS (
            SELECT total_cents - amount_paid_cents AS balance,
                CASE WHEN length(due_date) = 10 THEN date(due_date) < date(?)
                     ELSE julianday(due_date) < julianday(?) END AS overdue
            FROM invoices
            WHERE project_id IN (`+in+`) AND deleted_at IS NULL AND status = 'open'
              AND upper(currency) = ? AND total_cents > amount_paid_cents
        )
        SELECT COALESCE(sum(balance),0), count(*),
               COALESCE(sum(balance) FILTER (WHERE overdue),0),
               count(*) FILTER (WHERE overdue)
        FROM balances`,
		append(append([]any{nowArg, nowArg}, pargs...), currency)...,
	).Scan(&out.OutstandingCents, &out.OpenInvoices, &out.OverdueCents, &out.OverdueInvoices); err != nil {
		return nil, err
	}
	monthStart := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	if err := db.QueryRow(
		`SELECT count(*) FROM invoices
		 WHERE project_id IN (`+in+`) AND deleted_at IS NULL AND status = 'paid' AND upper(currency) = ?
		   AND paid_at IS NOT NULL AND julianday(paid_at) >= julianday(?)`,
		append(append([]any{}, pargs...), currency, monthStart)...,
	).Scan(&out.PaidInvoicesMonth); err != nil {
		return nil, err
	}

	// Per-project revenue in the window, for the All projects view.
	if len(projectIDs) > 1 {
		rows, err = db.Query(
			`SELECT project_id, COALESCE(sum(amount_cents),0) FROM payments
			 WHERE project_id IN (`+in+`) AND upper(currency) = ? AND julianday(received_at) >= julianday(?)
			 GROUP BY project_id HAVING sum(amount_cents) <> 0 ORDER BY 2 DESC, project_id`,
			append(append(append([]any{}, pargs...), currency), start.Format(time.RFC3339))...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var p statsProjectRevenue
			if err := rows.Scan(&p.ProjectID, &p.RevenueCents); err != nil {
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
		stats, err := dbBillingStats(db, ids, months, currency, configString(globalCtx, "default_currency", "USD"), time.Now())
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
	stats, err := dbBillingStats(db, []string{pid}, months, currency, configString(getAppCtx(r), "default_currency", "USD"), time.Now())
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"stats": stats})
}

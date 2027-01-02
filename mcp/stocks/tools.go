package main

// The REST panel and MCP tools share the same quote cache, stored
// dividends and project-scoped watchlists.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Budget three requests per cold symbol and two on subsequent ticks.
const (
	warmBatchSize   = 60               // up to 180 Yahoo calls/batch — drains within the 10m tick at the rate limit
	warmGuard       = 9 * time.Minute  // keep consecutive batches from overlapping
	hotTTL          = 15 * time.Minute // recently-viewed symbols are re-warmed this often
	hotWindow       = 24 * time.Hour   // "recently viewed" = opened within this window
	minColdTTL      = 5 * time.Hour    // allow for initial history loads at the configured Yahoo budget
	cacheRetention  = 30 * 24 * time.Hour
	cacheMaxRows    = 20000
	defaultListSize = 100
	maxListSize     = 200
)

func (a *App) coldTTL() time.Duration {
	if a.ttl > minColdTTL {
		return a.ttl
	}
	return minColdTTL
}

// toolSearch matches the local universe first; if nothing matches and the
// query looks like a single ticker, it tries Yahoo and auto-adds the
// symbol on success, so the universe grows as it's used.
func (a *App) toolSearch(args map[string]any) (any, error) {
	q := strArg(args, "query")
	if q == "" {
		return nil, errors.New("query required")
	}
	limit := intArg(args, "limit", 20)
	if limit <= 0 || limit > 50 {
		limit = 50
	}

	rows, err := a.st.searchUniverse(q, limit)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 && looksLikeTicker(q) {
		if _, werr := a.refresh(q, false, false); werr == nil {
			rows, err = a.st.searchUniverse(q, limit)
			if err != nil {
				return nil, err
			}
		}
	}
	return map[string]any{"results": rows, "count": len(rows)}, nil
}

// toolList returns the filtered + sorted universe from the warmed
// snapshot. It does NOT fetch from Yahoo — the background worker keeps
// the snapshot fresh (the universe is too large to warm on every call).
func (a *App) toolList(args map[string]any) (any, error) {
	f := listFilter{
		Query:  strArg(args, "query"),
		Sector: strArg(args, "sector"),
		Sort:   orStr(strArg(args, "sort"), "name"),
		Limit:  intArg(args, "limit", defaultListSize),
		Offset: intArg(args, "offset", 0),
	}
	if f.Limit <= 0 || f.Limit > maxListSize {
		f.Limit = defaultListSize
	}
	if f.Offset < 0 {
		f.Offset = 0
	}
	if v, ok := floatArg(args, "min_yield"); ok {
		f.MinYield = &v
	}
	if v, ok := floatArg(args, "max_yield"); ok {
		f.MaxYield = &v
	}
	if v, ok := floatArg(args, "min_payout"); ok {
		f.MinPayout = &v
	}
	if v, ok := floatArg(args, "max_payout"); ok {
		f.MaxPayout = &v
	}
	if v, ok := floatArg(args, "min_pe"); ok {
		f.MinPE = &v
	}
	if v, ok := floatArg(args, "max_pe"); ok {
		f.MaxPE = &v
	}
	if v, ok := floatArg(args, "min_growth"); ok {
		f.MinGrowth = &v
	}
	if v, ok := floatArg(args, "max_growth"); ok {
		f.MaxGrowth = &v
	}
	if v, ok := floatArg(args, "min_mcap"); ok {
		f.MinMcap = &v
	}
	if v, ok := floatArg(args, "max_mcap"); ok {
		f.MaxMcap = &v
	}
	total, err := a.st.countUniverse(f)
	if err != nil {
		return nil, err
	}
	// Preserve the old search affordance in the paginated list endpoint: a
	// ticker-shaped query that is not in the seed gets one Yahoo validation
	// attempt, then participates in the same filters and pagination.
	if total == 0 && looksLikeTicker(f.Query) && !a.st.known(f.Query) {
		if _, refreshErr := a.refresh(f.Query, false, false); refreshErr == nil {
			total, err = a.st.countUniverse(f)
			if err != nil {
				return nil, err
			}
		}
	}
	rows, err := a.st.listUniverse(f)
	if err != nil {
		return nil, err
	}
	sectors, err := a.st.sectors()
	if err != nil {
		return nil, err
	}
	hasMore := f.Offset+len(rows) < total
	var nextOffset any
	if hasMore {
		nextOffset = f.Offset + len(rows)
	}
	return map[string]any{
		"stocks": rows, "count": len(rows), "total": total,
		"offset": f.Offset, "limit": f.Limit, "has_more": hasMore,
		"next_offset": nextOffset, "sectors": sectors,
	}, nil
}

// toolGet returns one stock's full snapshot. TTL-cached as get:<symbol>.
func (a *App) toolGet(args map[string]any) (any, error) {
	sym := strings.ToUpper(strArg(args, "symbol"))
	if sym == "" {
		return nil, errors.New("symbol required")
	}
	_ = a.st.touch(sym) // mark hot so the warmer keeps it fresh in the list
	force := boolArg(args, "refresh")
	if cached, ok := a.st.cacheGet("get:"+sym, a.ttl); ok && !force {
		return cached, nil
	}

	res, err := a.refresh(sym, force, false)
	if err != nil {
		return nil, err
	}
	divs := res.Dividends
	yld := trailingYield(res.Dividends, res.Meta.Price)
	growth := dividendCAGR5(res.Dividends)
	prevClose, changePct := dayChange(res)

	// Fundamentals come from the crumb-gated quoteSummary endpoint;
	// degrade gracefully (blank P/E + payout) when it's unavailable.
	var pePtr, payoutPtr, mcapPtr *float64
	if pe, payout, mcap, ferr := a.y.fundamentals(sym, false); ferr == nil {
		pePtr, payoutPtr, mcapPtr = pe, payout, mcap
		_ = a.st.updateFundamentals(sym, pe, payout, mcap)
	}

	out := map[string]any{
		"symbol":                 sym,
		"refreshed_at":           time.Now().Unix(),
		"name":                   res.Meta.Name,
		"exchange":               res.Meta.Exchange,
		"currency":               orStr(res.Meta.Currency, "USD"),
		"type":                   res.Meta.InstrumentType,
		"price":                  res.Meta.Price,
		"previous_close":         prevClose,
		"change":                 res.Meta.Price - prevClose,
		"change_pct":             changePct,
		"day_high":               res.Meta.DayHigh,
		"day_low":                res.Meta.DayLow,
		"fifty_two_week_high":    res.Meta.FiftyTwoWeekHigh,
		"fifty_two_week_low":     res.Meta.FiftyTwoWeekLow,
		"volume":                 res.Meta.Volume,
		"pe":                     pePtr,
		"payout_pct":             payoutPtr,
		"mcap":                   mcapPtr,
		"dividend_yield_pct":     yld,
		"dividend_growth_5y_pct": growth,
		"dividend_frequency":     dividendFrequency(res.Dividends),
		"last_dividend":          lastDividend(divs),
	}
	if prevClose <= 0 {
		out["previous_close"] = nil
		out["change"] = nil
		out["change_pct"] = nil
	}
	if res.Partial {
		out["partial"] = true
		for _, key := range []string{"dividend_yield_pct", "dividend_growth_5y_pct", "dividend_frequency", "last_dividend"} {
			out[key] = nil
		}
	} else {
		_ = a.st.cacheSet("get:"+sym, out)
	}
	return out, nil
}

// toolChart returns OHLCV bars for a range/interval. TTL-cached as
// chart:<symbol>:<range>:<interval>.
func (a *App) toolChart(args map[string]any) (any, error) {
	sym := strings.ToUpper(strArg(args, "symbol"))
	if sym == "" {
		return nil, errors.New("symbol required")
	}
	rng := normalizeRange(strArg(args, "range"))
	interval := normalizeInterval(strArg(args, "interval"))
	if strArg(args, "interval") == "" {
		if rng == "1d" {
			interval = "5m"
		} else if rng == "5d" {
			interval = "30m"
		}
	}
	key := "chart:" + sym + ":" + rng + ":" + interval
	force := boolArg(args, "refresh")
	if cached, ok := a.st.cacheGet(key, a.ttl); ok && !force {
		return cached, nil
	}

	res, err := a.y.fetchChart(sym, rng, interval, false, false)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"symbol":   sym,
		"range":    rng,
		"interval": interval,
		"currency": orStr(res.Meta.Currency, "USD"),
		"bars":     res.Bars,
	}
	_ = a.st.cacheSet(key, out)
	return out, nil
}

// toolDividends returns full payment history + a computed summary. The
// history is persisted; div:<symbol> is the freshness marker.
func (a *App) toolDividends(args map[string]any) (any, error) {
	sym := strings.ToUpper(strArg(args, "symbol"))
	if sym == "" {
		return nil, errors.New("symbol required")
	}
	_ = a.st.touch(sym)

	force := boolArg(args, "refresh")
	partial := false
	if _, fresh := a.st.cacheGet("div:"+sym, a.ttl); !fresh || force {
		res, err := a.refresh(sym, force, false)
		if err != nil {
			return nil, err
		}
		partial = res.Partial
	}
	history, err := a.st.loadDividends(sym)
	if err != nil {
		return nil, err
	}
	if partial && len(history) == 0 {
		return nil, errors.New("dividend history unavailable")
	}
	var price float64
	_ = a.st.db.QueryRow("SELECT last_price FROM instrument WHERE symbol=?", sym).Scan(&price)
	summary := dividendSummary(history, price)
	if partial {
		summary = map[string]any{}
	}
	return map[string]any{
		"symbol":  sym,
		"summary": summary,
		"partial": partial,
		"history": history,
	}, nil
}

// toolSyncStatus reports background-warming progress + the fundamentals
// feed health, for the panel's sync strip and agent introspection.
func (a *App) toolSyncStatus(_ map[string]any) (any, error) {
	st, err := a.st.stats(a.coldTTL())
	if err != nil {
		return nil, err
	}
	fState, retryAt := a.y.fundamentalsState()
	a.warmMu.Lock()
	last := a.lastWarm
	running := a.warmRunning
	total := a.warmTotal
	completed := a.warmCompleted
	a.warmMu.Unlock()

	out := map[string]any{
		"universe":                 st.Universe,
		"warmed":                   st.Warmed,
		"with_price":               st.WithPrice,
		"with_yield":               st.WithYield,
		"with_fundamentals":        st.WithFundamentals,
		"fresh":                    st.Fresh,
		"oldest_refresh":           st.OldestRefresh,
		"newest_refresh":           st.NewestRefresh,
		"fundamentals_state":       fState,
		"fundamentals_retry_at":    retryAt,
		"batch_size":               warmBatchSize,
		"batch_running":            running,
		"batch_total":              total,
		"batch_completed":          completed,
		"interval_seconds":         600,
		"target_freshness_seconds": int64(a.coldTTL().Seconds()),
	}
	if !last.IsZero() {
		u := last.Unix()
		out["last_batch"] = u
	}
	return out, nil
}

// ─── Watchlists ────────────────────────────────────────────────────

var errProjectRequired = errors.New("project_id required (pass _project_id on global installs)")

// watchlistRules is the saved filter blob (JSON) behind a dynamic
// watchlist. No constraints = a pure-manual list.
type watchlistRules struct {
	Query     string   `json:"query,omitempty"`
	Sector    string   `json:"sector,omitempty"`
	MinYield  *float64 `json:"min_yield,omitempty"`
	MaxYield  *float64 `json:"max_yield,omitempty"`
	MinPayout *float64 `json:"min_payout,omitempty"`
	MaxPayout *float64 `json:"max_payout,omitempty"`
	MinPE     *float64 `json:"min_pe,omitempty"`
	MaxPE     *float64 `json:"max_pe,omitempty"`
	MinGrowth *float64 `json:"min_growth,omitempty"`
	MaxGrowth *float64 `json:"max_growth,omitempty"`
	MinMcap   *float64 `json:"min_mcap,omitempty"`
	MaxMcap   *float64 `json:"max_mcap,omitempty"`
	Sort      string   `json:"sort,omitempty"`
}

func parseRules(raw string) watchlistRules {
	var r watchlistRules
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &r)
	}
	return r
}

func (r watchlistRules) hasConstraints() bool {
	return r.Query != "" || r.Sector != "" || r.MinYield != nil || r.MaxYield != nil ||
		r.MinPayout != nil || r.MaxPayout != nil || r.MinPE != nil || r.MaxPE != nil ||
		r.MinGrowth != nil || r.MaxGrowth != nil || r.MinMcap != nil || r.MaxMcap != nil
}

func (r watchlistRules) toFilter() listFilter {
	return listFilter{
		Query:    r.Query,
		Sector:   r.Sector,
		MinYield: r.MinYield, MaxYield: r.MaxYield,
		MinPayout: r.MinPayout, MaxPayout: r.MaxPayout,
		MinPE: r.MinPE, MaxPE: r.MaxPE,
		MinGrowth: r.MinGrowth, MaxGrowth: r.MaxGrowth,
		MinMcap: r.MinMcap, MaxMcap: r.MaxMcap,
	}
}

// resolveProject picks the project for a watchlist op: the dispatch's
// project (env on project-scoped installs, _project_id on global) first,
// then an explicit project_id arg.
func resolveProject(ctx *sdk.AppCtx, args map[string]any) string {
	if ctx != nil {
		if p := ctx.CurrentProject(); p != "" {
			return p
		}
	}
	if v := strArg(args, "_project_id"); v != "" {
		return v
	}
	return strArg(args, "project_id")
}

// Use identical membership predicates for badge counts and pages.
// The caller resolves the watchlist within its project before querying pins.
func membership(w *watchlistRow) (string, []any) {
	where, args := listWhere(parseRules(w.Rules).toFilter())
	match := "0"
	if len(where) > 0 {
		match = strings.Join(where, " AND ")
	}
	clause := " FROM instrument WHERE ((" + match + ") OR symbol IN (SELECT symbol FROM watchlist_pin WHERE watchlist_id=? AND mode='include')) AND symbol NOT IN (SELECT symbol FROM watchlist_pin WHERE watchlist_id=? AND mode='exclude')"
	return clause, append(args, w.ID, w.ID)
}

func (a *App) watchCount(w *watchlistRow) (int, error) {
	clause, args := membership(w)
	var count int
	err := a.st.db.QueryRow("SELECT COUNT(*)"+clause, args...).Scan(&count)
	return count, err
}

func (a *App) watchPage(w *watchlistRow, sort string, limit, offset int) ([]instrumentRow, []string, error) {
	clause, args := membership(w)
	if sort == "" {
		sort = parseRules(w.Rules).Sort
	}
	rows, err := a.st.scanInstruments("SELECT "+instrumentCols+clause+orderClause(sort)+" LIMIT ? OFFSET ?", append(args, limit, offset)...)
	if err != nil {
		return nil, nil, err
	}
	inc, exc, err := a.st.loadPins(w.ID)
	pins := map[string]bool{}
	for _, sym := range inc {
		pins[sym] = true
	}
	for i := range rows {
		rows[i].Pinned = pins[rows[i].Symbol]
	}
	return rows, exc, err
}

func (a *App) toolWatchlistsList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid := resolveProject(ctx, args)
	if pid == "" {
		return nil, errProjectRequired
	}
	lists, err := a.st.watchlistList(pid)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(lists))
	for _, w := range lists {
		count, err := a.watchCount(&w)
		if err != nil {
			return nil, err
		}
		kind := "manual"
		if parseRules(w.Rules).hasConstraints() {
			kind = "dynamic"
		}
		out = append(out, map[string]any{
			"id": w.ID, "name": w.Name, "kind": kind, "count": count,
			"rules": json.RawMessage(orStr(w.Rules, "{}")),
		})
	}
	return map[string]any{"watchlists": out}, nil
}

func (a *App) toolWatchlistSave(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid := resolveProject(ctx, args)
	if pid == "" {
		return nil, errProjectRequired
	}
	name := strArg(args, "name")
	if name == "" {
		return nil, errors.New("name required")
	}
	rules := "{}"
	rulesProvided := false
	if r, ok := args["rules"]; ok && r != nil {
		b, err := json.Marshal(r)
		if err != nil {
			return nil, err
		}
		var parsed watchlistRules
		if err = json.Unmarshal(b, &parsed); err != nil {
			return nil, errors.New("invalid watchlist rules")
		}
		rules = string(b)
		rulesProvided = true
	}
	if id := intArg(args, "id", 0); id > 0 {
		w, err := a.st.watchlistByID(pid, int64(id))
		if err != nil {
			return nil, err
		}
		if w == nil {
			return nil, errors.New("watchlist not found")
		}
		if !rulesProvided {
			rules = w.Rules
		}
		if err := a.st.watchlistUpdate(pid, int64(id), name, rules); err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "ok": true}, nil
	}
	id, err := a.st.watchlistCreate(pid, name, rules)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "ok": true}, nil
}

func (a *App) toolWatchlistDelete(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid := resolveProject(ctx, args)
	if pid == "" {
		return nil, errProjectRequired
	}
	id := intArg(args, "id", 0)
	if id <= 0 {
		return nil, errors.New("id required")
	}
	if err := a.st.watchlistDelete(pid, int64(id)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("watchlist not found")
		}
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

// toolWatchlistMember sets a symbol's membership in a list. state:
// "include" (force in), "exclude" (force out), "auto" (clear pin → back to
// rule-driven).
func (a *App) toolWatchlistMember(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid := resolveProject(ctx, args)
	if pid == "" {
		return nil, errProjectRequired
	}
	id := intArg(args, "id", 0)
	sym := strings.ToUpper(strArg(args, "symbol"))
	state := strArg(args, "state")
	if id <= 0 || sym == "" {
		return nil, errors.New("id and symbol required")
	}
	w, err := a.st.watchlistByID(pid, int64(id))
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, errors.New("watchlist not found")
	}
	if state == "include" || state == "exclude" {
		rows, searchErr := a.st.searchUniverse(sym, 1)
		exact := searchErr == nil && len(rows) > 0 && rows[0].Symbol == sym
		if searchErr != nil {
			return nil, searchErr
		}
		if !exact {
			if _, refreshErr := a.refresh(sym, false, false); refreshErr != nil {
				return nil, refreshErr
			}
		}
	}
	switch state {
	case "include", "exclude":
		err = a.st.setPin(int64(id), sym, state)
	case "auto", "":
		err = a.st.removePin(int64(id), sym)
	default:
		return nil, errors.New("state must be include, exclude, or auto")
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) toolWatchlistGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid := resolveProject(ctx, args)
	if pid == "" {
		return nil, errProjectRequired
	}
	id := intArg(args, "id", 0)
	if id <= 0 {
		return nil, errors.New("id required")
	}
	w, err := a.st.watchlistByID(pid, int64(id))
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, errors.New("watchlist not found")
	}
	total, err := a.watchCount(w)
	if err != nil {
		return nil, err
	}
	limit := intArg(args, "limit", defaultListSize)
	if limit <= 0 || limit > maxListSize {
		limit = defaultListSize
	}
	offset := intArg(args, "offset", 0)
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	page, excluded, err := a.watchPage(w, strArg(args, "sort"), limit, offset)
	if err != nil {
		return nil, err
	}
	end := offset + len(page)
	sectors, err := a.st.sectors()
	if err != nil {
		return nil, err
	}
	return map[string]any{"excluded": excluded, "sectors": sectors,
		"watchlist": map[string]any{"id": w.ID, "name": w.Name, "rules": json.RawMessage(orStr(w.Rules, "{}"))},
		"stocks":    page,
		"count":     len(page),
		"total":     total,
		"offset":    offset,
		"limit":     limit,
		"has_more":  end < total,
	}, nil
}

// ─── Warming / refresh ─────────────────────────────────────────────

// Share concurrent detail and dividend reads. Manual refresh bypasses
// both the snapshot and deep-history caches for this request only.
func (a *App) refresh(symbol string, force, bg bool) (*chartResult, error) {
	return a.refreshContext(context.Background(), symbol, force, bg)
}

func (a *App) refreshContext(ctx context.Context, symbol string, force, bg bool) (*chartResult, error) {
	sym := strings.ToUpper(symbol)
	key := sym + ":snapshot"
	if force {
		key += ":forced"
	}
	if bg {
		key += ":background"
	}
	v, err, _ := a.refreshGroup.Do(key, func() (any, error) {
		return a.refreshDirect(ctx, sym, force, bg)
	})
	if err != nil {
		return nil, err
	}
	return v.(*chartResult), nil
}

func (a *App) refreshDirect(ctx context.Context, sym string, force, bg bool) (*chartResult, error) {
	// Daily closes power both the day change and sparkline. Fetch deep
	// monthly history separately, sharing it across successive quote updates.
	res, err := a.y.fetchChartContext(ctx, sym, "1mo", "1d", true, bg)
	if err != nil {
		return nil, err
	}
	if !plausiblePrice(res) {
		return nil, errors.New("inconsistent quote, retry later")
	}
	if err = a.st.ensureInstrument(sym, res.Meta.Name, res.Meta.Exchange, res.Meta.Currency); err != nil {
		return nil, err
	}
	age := a.ttl
	if bg {
		age = 7 * 24 * time.Hour
	}
	_, fresh := a.st.cacheGet("div:"+sym, age)
	fetchHistory := force || !fresh
	if fetchHistory {
		history, e := a.y.fetchChartContext(ctx, sym, "max", "1mo", true, bg)
		if e != nil || len(history.Bars) == 0 && len(history.Dividends) == 0 {
			res.Partial = true
		} else if err = a.st.saveDividends(sym, history.Dividends); err != nil {
			return nil, err
		}
	}
	if err = a.st.saveDividends(sym, res.Dividends); err != nil {
		return nil, err
	}
	res.Dividends, err = a.st.loadDividends(sym)
	if err != nil {
		return nil, err
	}
	var yield, growth *float64
	if !res.Partial {
		yield = trailingYield(res.Dividends, res.Meta.Price)
		growth = dividendCAGR5(res.Dividends)
	}
	prev, change := dayChange(res)
	var pct *float64
	if prev > 0 {
		pct = &change
	}
	closes := make([]float64, 0, len(res.Bars))
	for _, bar := range res.Bars {
		closes = append(closes, bar.C)
	}
	spark, _ := json.Marshal(closes)
	if err = a.st.writeQuote(sym, res.Meta.Price, pct, yield, growth, string(spark)); err != nil {
		return nil, err
	}
	if fetchHistory && !res.Partial {
		if err = a.st.cacheSet("div:"+sym, true); err != nil {
			return nil, err
		}
	}
	if res.Partial {
		_, _ = a.st.db.Exec("DELETE FROM cache WHERE key=?", "div:"+sym)
	}
	if bg || force {
		_, _ = a.st.db.Exec("DELETE FROM cache WHERE key=?", "get:"+sym)
	}
	return res, nil
}

// warmOne refreshes a single symbol's price/yield/growth snapshot and its
// P/E + payout fundamentals. Best-effort — partial failures are fine.
func (a *App) warmOne(ctx context.Context, sym string) {
	if _, err := a.refreshContext(ctx, sym, false, true); err != nil {
		if ctx.Err() == nil {
			a.st.deferRetry(sym)
		}
		return
	}
	if pe, payout, mcap, err := a.y.fundamentalsContext(ctx, sym, true); err == nil {
		_ = a.st.updateFundamentals(sym, pe, payout, mcap)
	}
}

// warmBatch refreshes one paced batch of the stalest symbols, sem-capped.
// Guarded by lastWarm so concurrent dispatches (a global install's
// per-project worker ticks, or boot + first tick overlapping) don't
// multiply Yahoo traffic.
func (a *App) warmBatch(ctx context.Context) {
	a.warmMu.Lock()
	if a.warmRunning || time.Since(a.lastWarm) < warmGuard {
		a.warmMu.Unlock()
		return
	}
	a.lastWarm = time.Now()
	a.warmRunning = false
	a.warmTotal = 0
	a.warmCompleted = 0
	a.warmMu.Unlock()

	syms, err := a.st.warmCandidates(warmBatchSize, a.coldTTL(), hotTTL, hotWindow)
	if err != nil || len(syms) == 0 {
		return
	}
	a.warmMu.Lock()
	a.warmRunning = true
	a.warmTotal = len(syms)
	a.warmMu.Unlock()
	defer func() {
		a.warmMu.Lock()
		a.warmRunning = false
		a.warmMu.Unlock()
	}()

	var wg sync.WaitGroup
	for _, sym := range syms {
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		default:
		}
		wg.Add(1)
		go func(s string) {
			defer wg.Done()
			select {
			case a.y.sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-a.y.sem }()
			a.warmOne(ctx, s)
			a.warmMu.Lock()
			a.warmCompleted++
			a.warmMu.Unlock()
		}(sym)
	}
	wg.Wait()
	_ = a.st.cachePrune(cacheRetention, cacheMaxRows)
}

// ─── Pure computation ──────────────────────────────────────────────

func pctChange(price, prev float64) float64 {
	if prev == 0 {
		return 0
	}
	return (price - prev) / prev * 100
}

// trailingYield is the sum of dividends with an ex-date in the last 365
// days, as a percentage of current price. Returns nil when there are no
// recent dividends or no price (yield genuinely unknown).
func trailingYield(divs []Dividend, price float64) *float64 {
	if price <= 0 {
		return nil
	}
	now := time.Now()
	cutoff := now.AddDate(-1, 0, 0).Unix()
	var ttm float64
	for _, d := range divs {
		if d.ExDate >= cutoff && d.ExDate < now.Unix() {
			ttm += d.Amount
		}
	}
	if ttm == 0 {
		zero := 0.0
		return &zero
	}
	y := ttm / price * 100
	// No real equity/ETF yield approaches this; a value above the guard
	// means the price input was a transient bad read — report unknown
	// rather than poisoning the snapshot with nonsense.
	if y > 60 {
		return nil
	}
	return &y
}

// dayChange returns the prior-day close and the day-over-day % change.
// Yahoo only populates meta.previousClose on intraday ranges, so on the
// daily series it's 0 — fall back to the second-to-last daily bar, which
// is the genuine prior close (NOT chartPreviousClose, which is ≈1y ago
// and would turn this into a 1-year return).
func dayChange(res *chartResult) (prevClose float64, changePct float64) {
	prev := res.Meta.PreviousClose
	if prev <= 0 && len(res.Bars) >= 2 {
		prev = res.Bars[len(res.Bars)-2].C
	}
	if prev <= 0 {
		return 0, 0
	}
	return prev, pctChange(res.Meta.Price, prev)
}

// plausiblePrice rejects the transient near-zero / wildly-off quote Yahoo
// occasionally returns under a concurrent burst, so a bad read can't
// poison the universe snapshot. A real quote sits within a sane band of
// the latest bar close.
func plausiblePrice(res *chartResult) bool {
	p := res.Meta.Price
	if p <= 0 {
		return false
	}
	n := len(res.Bars)
	if n == 0 {
		return false
	}
	last := res.Bars[n-1].C
	if last <= 0 {
		return true
	}
	r := p / last
	return r > 0.5 && r < 2.0
}

// dividendCAGR5 is the 5-year compound annual growth rate of the
// trailing-12mo dividend per share, computed from the payment history.
// nil when there isn't enough history (no payments ~5 years ago) — so it
// sorts/filters as "unknown" rather than a misleading 0.
func dividendCAGR5(divs []Dividend) *float64 {
	windowSum := func(yearsAgo int) float64 {
		hi := time.Now().AddDate(-yearsAgo, 0, 0).Unix()
		lo := time.Now().AddDate(-yearsAgo-1, 0, 0).Unix()
		var s float64
		for _, d := range divs {
			if d.ExDate < hi && d.ExDate >= lo {
				s += d.Amount
			}
		}
		return s
	}
	ttm, base := windowSum(0), windowSum(5)
	if ttm <= 0 || base <= 0 {
		return nil
	}
	g := (math.Pow(ttm/base, 1.0/5) - 1) * 100
	return &g
}

// dividendFrequency infers a cadence label from the count of payments in
// the trailing 12 months.
func dividendFrequency(divs []Dividend) string {
	now := time.Now()
	cutoff := now.AddDate(-1, 0, 0).Unix()
	n := 0
	for _, d := range divs {
		if d.ExDate >= cutoff && d.ExDate < now.Unix() {
			n++
		}
	}
	switch {
	case n == 0:
		return "none"
	case n >= 11:
		return "monthly"
	case n >= 3:
		return "quarterly"
	case n == 2:
		return "semi-annual"
	default:
		return "annual"
	}
}

func lastDividend(historyNewestFirst []Dividend) any {
	if len(historyNewestFirst) == 0 {
		return nil
	}
	d := historyNewestFirst[0]
	return map[string]any{"ex_date": d.ExDate, "amount": d.Amount}
}

// dividendSummary rolls up the payment history for the dividends tool.
// Growth is computed from the per-share total in a trailing-12mo window
// ending N years ago: growth_pct is year-over-year, cagr_5y_pct is the
// 5-year compound annual growth rate.
func dividendSummary(historyNewestFirst []Dividend, price float64) map[string]any {
	// windowSum totals the dividends paid in the 12-month window ending
	// yearsAgo years before now (yearsAgo=0 → trailing 12 months).
	windowSum := func(yearsAgo int) float64 {
		hi := time.Now().AddDate(-yearsAgo, 0, 0).Unix()
		lo := time.Now().AddDate(-yearsAgo-1, 0, 0).Unix()
		var s float64
		for _, d := range historyNewestFirst {
			if d.ExDate < hi && d.ExDate >= lo {
				s += d.Amount
			}
		}
		return s
	}
	ttm := windowSum(0)
	prevTTM := windowSum(1)

	out := map[string]any{
		"trailing_12mo": ttm,
		"frequency":     dividendFrequency(historyNewestFirst),
		"payments":      len(historyNewestFirst),
	}
	if y := trailingYield(historyNewestFirst, price); y != nil {
		out["yield_pct"] = *y
	}
	if prevTTM > 0 {
		out["growth_pct"] = (ttm - prevTTM) / prevTTM * 100
	}
	if g := dividendCAGR5(historyNewestFirst); g != nil {
		out["cagr_5y_pct"] = *g
	}
	if len(historyNewestFirst) > 0 {
		out["latest"] = map[string]any{
			"ex_date": historyNewestFirst[0].ExDate,
			"amount":  historyNewestFirst[0].Amount,
		}
	}
	return out
}

// ─── Input normalization ───────────────────────────────────────────

func normalizeRange(r string) string {
	switch strings.ToLower(strings.TrimSpace(r)) {
	case "1d", "5d", "1mo", "3mo", "6mo", "ytd", "1y", "5y", "10y", "max":
		return strings.ToLower(strings.TrimSpace(r))
	default:
		return "1y"
	}
}

func normalizeInterval(i string) string {
	switch strings.ToLower(strings.TrimSpace(i)) {
	case "5m", "30m", "1d", "1wk", "1mo":
		return strings.ToLower(strings.TrimSpace(i))
	default:
		return "1d"
	}
}

// looksLikeTicker is a cheap guard so search only spends a Yahoo call on
// inputs that could plausibly be a symbol (e.g. "NVDA", "BRK-B").
func looksLikeTicker(q string) bool {
	q = strings.TrimSpace(q)
	if q == "" || len(q) > 6 {
		return false
	}
	for _, r := range q {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

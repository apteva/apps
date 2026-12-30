package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const vwBook = "US VWAP Reclaim 30m — Paper"

const vwStagedBook = "US VWAP Staged 30–40m — Paper"

type vwQuote struct {
	step int
	Time string  `json:"t"`
	Bid  float64 `json:"bp"`
	Ask  float64 `json:"ap"`
	BS   float64 `json:"bs"`
	AS   float64 `json:"as"`
}
type vwRun struct {
	Calm                                                      bool
	SPYVol20                                                  float64
	SPYAsOf                                                   string
	Staged, Extended                                          bool
	buys                                                      []vwQuote
	Date, Status, Reason, Symbol                              string
	Universe, Printed, Liquid, Gaps, Known, Cached, Qualified int
	FloatShares, SpreadBP                                     float64
	Entry, Exit                                               time.Time
	OrderIDs                                                  []string
	buy                                                       vwQuote
	sells                                                     []vwQuote
	maxQty, reference                                         float64
}

func vwObserve(t time.Time, rows []vwQuote, steps int) []vwQuote {
	var out []vwQuote
	i := 0
	var stamp, last time.Time
	var current vwQuote
	for n := 0; n <= steps; n++ {
		at := t.Add(250*time.Millisecond + time.Duration(n)*time.Second)
		for i < len(rows) {
			tt, err := time.Parse(time.RFC3339Nano, rows[i].Time)
			if err != nil || tt.Before(stamp) {
				return nil
			}
			if tt.After(at) {
				break
			}
			stamp, current = tt, rows[i]
			i++
		}
		if at.Sub(stamp) > 5*time.Second || !stamp.After(last) || current.Bid <= 0 || current.Ask < current.Bid || min(current.BS, current.AS) <= 0 {
			continue
		}
		current.step = n
		out = append(out, current)
		last = stamp
		if len(out) == 1 && n > 12 {
			steps = min(steps, n+12)
		}
	}
	return out
}
func (s *vwSource) quotes(symbol string, t time.Time, exit bool) ([]vwQuote, error) {
	var rows []vwQuote
	for n := 0; n < 6; n++ {
		lo, hi := -5, 13
		if n > 0 {
			lo = 13 + (n-1)*60
			hi = lo + 60
		}
		args := map[string]any{"symbols": symbol, "feed": "sip", "asof": t.Format(time.DateOnly), "start": t.Add(time.Duration(lo) * time.Second).UTC().Format(time.RFC3339), "end": t.Add(time.Duration(hi) * time.Second).UTC().Format(time.RFC3339), "limit": 10000}
		for page := 0; ; page++ {
			var z struct {
				Quotes map[string][]vwQuote
				Next   string `json:"next_page_token"`
			}
			if err := s.query("stock_quotes", args, &z); err != nil {
				return nil, err
			}
			rows = append(rows, z.Quotes[symbol]...)
			if z.Next == "" {
				break
			}
			if page > 12 || z.Next == args["page_token"] {
				return nil, errors.New("incomplete SIP quotes")
			}
			args["page_token"] = z.Next
		}
		prices := vwObserve(t, rows, hi-1)
		if len(prices) > 0 || !exit {
			return prices, nil
		}
	}
	return nil, errors.New("no usable SIP exit")
}
func (s *vwSource) price(run *vwRun, p vwPick, open time.Time) error {
	run.Symbol, run.FloatShares = p.sym, p.shares
	run.Entry = open.Add(time.Duration(p.minute+2) * time.Minute)
	run.Exit = run.Entry.Add(30 * time.Minute)
	s.progress("checking SIP quote sizes")
	if p.volume <= 0 {
		run.Reason = "missing entry bar"
		return nil
	}
	rows, err := s.quotes(p.sym, run.Entry, false)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		run.Reason = "missing recent entry quote"
		return nil
	}
	buy := rows[0]
	run.SpreadBP = 20000 * (buy.Ask - buy.Bid) / (buy.Ask + buy.Bid)
	if run.SpreadBP > 30 {
		run.Reason = "entry spread above 30 bp"
		return nil
	}
	if math.Abs((buy.Ask+buy.Bid)/2/p.entryClose-1) > .05 {
		run.Reason = "entry price mismatch"
		return nil
	}
	run.buy = buy
	run.maxQty = math.Floor(min(p.volume*.01, buy.AS))
	run.reference = max(buy.Ask, p.px)
	if run.Staged {
		run.maxQty = math.Floor(p.volume * .01)
		run.buys = rows
		// The bar ending at the scheduled 30-minute exit is observable then.
		m := p.minute + 1 + 30
		bars, err := s.bars([]string{p.sym}, open, m, m+1, "1Min")
		if err != nil {
			return err
		}
		if bars[p.sym][m].c > p.entryClose {
			run.Extended = true
			run.Exit = run.Exit.Add(10 * time.Minute)
		}
	}
	if run.maxQty < 1 {
		run.Reason = "below one share"
		return nil
	}
	run.sells, err = s.quotes(p.sym, run.Exit, true)
	if err == nil {
		run.Reason = "qualified"
	}
	return err
}

type vwLeg struct {
	side                    string
	px, fee, impact, spread float64
	at                      time.Time
}

func (r vwRun) legs(cash float64) (float64, []vwLeg) {
	if r.Reason != "qualified" || len(r.sells) == 0 || r.reference <= 0 {
		return 0, nil
	}
	capQty := math.Floor(min(cash*.95/r.reference, r.maxQty))
	q := min(capQty, r.buy.AS)
	cost := q * r.buy.Ask
	entrySpread := q * (r.buy.Ask - r.buy.Bid) / 2
	if r.Staged && len(r.buys) > 1 {
		// At each price subtract previously consumed size, even if the quote changed.
		taken := map[float64]float64{r.buy.Ask: q}
		for _, v := range r.buys[1:] {
			if q >= capQty || v.step > r.buy.step+5 {
				break
			}
			if v.Ask > r.buy.Ask || 20000*(v.Ask-v.Bid)/(v.Ask+v.Bid) > 30 {
				continue
			}
			add := math.Floor(min(capQty-q, v.AS-taken[v.Ask], (.95*cash-cost)/v.Ask))
			if add <= 0 {
				continue
			}
			taken[v.Ask] += add
			cost += add * v.Ask
			q += add
			entrySpread += add * (v.Ask - v.Bid) / 2
		}
	}
	if q < 1 {
		return 0, nil
	}
	proceeds, spread, left := 0., 0., q
	for _, quote := range r.sells {
		qty := min(left, quote.BS)
		proceeds += qty * quote.Bid
		spread += qty * (quote.Ask - quote.Bid) / 2
		left -= qty
		if left == 0 {
			break
		}
	}
	last := r.sells[len(r.sells)-1]
	proceeds += left * last.Bid
	spread += left * (last.Ask - last.Bid) / 2
	impact := proceeds*.0001 + left*last.Bid*.0025
	return q, []vwLeg{{"buy", cost / q * 1.0001, cost * .0002, cost * .0001, entrySpread, r.Entry}, {"sell", (proceeds - impact) / q, proceeds * .0002, impact, spread, r.Exit}}
}
func vwAllowed(p *Portfolio, staged, calm bool) bool {
	name := vwBook
	if staged {
		name = vwStagedBook
	}
	if calm {
		if !staged {
			return false
		}
		name = vwCalmBook
	}
	return p != nil && p.Name == name && p.Status == "active" && p.Mode == "paper" && p.ExecutionEnvironment == "simulation" && !p.LiveArmed && p.BrokerSlug == "" && p.AgentID == "" && len(p.AllowedClasses) == 1 && p.AllowedClasses[0] == "equity"
}

// A delayed round trip must be atomic. Never enqueue a working order for
// today's live order engine. Record both original clocks in the journal.
func vwSettle(db *sql.DB, pid string, book, strategy, install int64, run *vwRun) error {
	pf, err := dbGetPortfolio(db, pid, book)
	if err != nil {
		return err
	}
	if !vwAllowed(pf, run.Staged, run.Calm) || strategy <= 0 || install <= 0 || run.Status != "ready" {
		return errors.New("dedicated VWAP simulation account required")
	}
	if run.Calm && (run.SPYAsOf == "" || run.SPYAsOf >= run.Date || run.SPYVol20 < 0 || math.IsNaN(run.SPYVol20) || math.IsInf(run.SPYVol20, 0) || (run.SPYVol20 >= .20 && run.Reason == "qualified")) {
		return errors.New("invalid SPY volatility gate")
	}
	ref := fmt.Sprintf("vwap-%d-%s", book, run.Date)
	ids := []string{ref + "-buy", ref + "-sell"}
	var existing int
	if err = db.QueryRow("SELECT COUNT(*) FROM orders WHERE portfolio_id=? AND project_id=? AND id IN (?,?) AND status='filled'", book, pid, ids[0], ids[1]).Scan(&existing); err != nil {
		return err
	}
	if existing == 2 {
		run.OrderIDs = ids
		return nil
	}
	qty, legs := run.legs(pf.Cash)
	if qty == 0 {
		if run.Reason == "qualified" {
			run.Reason = "insufficient size"
		}
		return nil
	}
	if violation, err := portfolioUniverseViolation(db, pf, run.Symbol); err != nil {
		return err
	} else if violation != nil {
		return errors.New("VWAP universe blocked")
	}
	if breach, err := preTradeRiskCheck(db, pf, run.Symbol, "buy", qty, legs[0].px); err != nil {
		return err
	} else if breach != nil {
		return errors.New("VWAP risk gate blocked")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := scanPortfolio(tx.QueryRow(`SELECT id,project_id,name,COALESCE(agent_id,''),mandate,allowed_classes,starting_cash,cash,available_cash,status,mode,COALESCE(broker_slug,''),execution_environment,live_armed,created_at,updated_at FROM portfolios WHERE id=? AND project_id=?`, book, pid))
	if err != nil || !vwAllowed(current, run.Staged, run.Calm) || current.Cash != pf.Cash || current.Cash < qty*legs[0].px+legs[0].fee {
		return errors.New("VWAP paper account changed")
	}
	var occupied int
	if err = tx.QueryRow("SELECT (SELECT count(*) FROM positions WHERE portfolio_id=?) + (SELECT count(*) FROM orders WHERE portfolio_id=? AND status='working')", book, book).Scan(&occupied); err != nil {
		return err
	}
	if occupied != 0 {
		return errors.New("VWAP paper account must be flat")
	}
	for i, v := range legs {
		memo := fmt.Sprintf("Delayed SIP paper replay %s %s %.0f %s @ %.5f, entry spread %.2f bp", v.at.UTC().Format(time.RFC3339), v.side, qty, run.Symbol, v.px, run.SpreadBP)
		o := &Order{ID: ids[i], PortfolioID: book, Symbol: run.Symbol, AssetClass: "equity", Side: v.side, Type: "market", Qty: qty, TIF: "day", Status: "working", Source: "strategy", Rationale: memo, LiquidityRole: "taker"}
		if err = dbInsertOrder(tx, o, pid); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE orders SET origin_app='strategies',origin_install_id=?,decision_ref=?,external_strategy_id=?,external_strategy_version=1 WHERE id=?", install, ref, strategy, o.ID); err != nil {
			return err
		}
		ok, err := dbMarkOrderFilled(tx, o, v.px)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("VWAP order not claimed")
		}
		meta := map[string]any{"order_id": o.ID, "symbol": o.Symbol, "side": v.side, "market_at": v.at.UTC().Format(time.RFC3339), "source": "delayed_sip", "staged": run.Staged, "spy_filter": run.Calm, "spy_vol20": run.SPYVol20, "spy_as_of": run.SPYAsOf, "extended": run.Extended, "fee": v.fee, "spread_cost": v.spread, "slippage_cost": v.impact}
		if err = dbInsertFillDetailed(tx, pid, o.ID, book, qty, v.px, v.fee, FillCostDetails{VenueSlug: "simulation", FeeCurrency: "USD", LiquidityRole: "taker", FeeBps: 2, SpreadCost: v.spread, SlippageCost: v.impact, Metadata: meta}); err != nil {
			return err
		}
		if err = dbApplyFill(tx, book, pid, o, qty, v.px); err != nil {
			return err
		}
		if err = dbAccruePositionAccountingTx(tx, book, o.Symbol, "", 0, v.fee); err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE portfolios SET cash=cash-? WHERE id=?", v.fee, book); err != nil {
			return err
		}
		if err = dbInsertJournalTx(tx, pid, book, "fill", memo, meta); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	run.OrderIDs = ids
	emit("order.filled", map[string]any{"portfolio_id": book, "symbol": run.Symbol, "source": "delayed_sip", "order_ids": ids})
	return nil
}

type vwJob struct {
	run   vwRun
	retry time.Time
}

var vwJobs = struct {
	sync.Mutex
	byProject map[string]*vwJob
}{byProject: map[string]*vwJob{}}

func vwDay(now time.Time, staged bool) usEquitySession {
	offset := 115 * time.Minute
	if staged {
		offset += 10 * time.Minute
	}
	loc, _ := time.LoadLocation("America/New_York")
	for i := 0; i < 12; i++ {
		d := usEquitySessionAt(now.In(loc).AddDate(0, 0, -i))
		if d.OpenDay && !now.Before(d.Open.Add(offset)) {
			return d
		}
	}
	return usEquitySession{}
}
func vwLookup(ctx *sdk.AppCtx, pid string, d usEquitySession, staged, gateOnly bool) vwRun {
	key := pid + "@" + d.Open.Format(time.DateOnly)
	if staged {
		key += ":staged"
	}
	if gateOnly {
		key += ":spy"
	}
	vwJobs.Lock()
	defer vwJobs.Unlock()
	if j := vwJobs.byProject[key]; j != nil && (j.retry.IsZero() || time.Now().Before(j.retry)) {
		return j.run
	}
	job := &vwJob{run: vwRun{Staged: staged, Calm: gateOnly, Date: d.Open.Format(time.DateOnly), Status: "scanning", Reason: "connecting to SIP"}}
	for k, j := range vwJobs.byProject {
		if len(vwJobs.byProject) > 12 && j.run.Status != "scanning" {
			delete(vwJobs.byProject, k)
		}
	}
	vwJobs.byProject[key] = job
	go func() {
		var result *vwRun
		var issue error
		defer func() {
			if recover() != nil {
				issue = errors.New("VWAP scan interrupted")
			}
			vwJobs.Lock()
			defer vwJobs.Unlock()
			if issue != nil {
				job.run.Status = "waiting_for_data"
				job.run.Reason = issue.Error()
				job.retry = time.Now().Add(5 * time.Minute)
				return
			}
			job.run = *result
		}()
		api := ctx.PlatformAPI()
		id, ok := newAlpacaMarketData(api, ctx.Logger(), "sip").resolveConnection()
		if !ok {
			issue = errors.New("Alpaca market data not connected")
			return
		}
		c, cancel := context.WithTimeout(context.Background(), 22*time.Minute)
		defer cancel()
		src := vwSource{staged, c, api, id, func(label string) { vwJobs.Lock(); job.run.Reason = label; vwJobs.Unlock() }}
		if gateOnly {
			result, issue = src.vwGate(d)
			return
		}
		result, issue = src.scan(d)
	}()
	return job.run
}
func vwTool(call context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	caller, pid, err := appReadCaller(call, args)
	if err != nil {
		return nil, err
	}
	if caller.AppName != "strategies" {
		return nil, errors.New("Strategies caller required")
	}
	now := time.Now()
	variant := strArg(args, "variant")
	if variant != "" && variant != "staged" && variant != "calm" {
		return nil, errors.New("invalid VWAP variant")
	}
	staged := variant == "staged" || variant == "calm"
	day := vwDay(now, staged)
	if !day.OpenDay {
		return nil, errors.New("session unavailable")
	}
	book := int64Arg(args, "portfolio_id", 0)
	if book > 0 && (!now.Before(day.Close) || strArg(args, "session") != day.Open.Format(time.DateOnly)) {
		return nil, errors.New("outside VWAP paper replay window")
	}
	var r vwRun
	if variant == "calm" {
		gate := vwLookup(ctx, pid, day, true, true)
		if gate.Status != "ready" || gate.SPYVol20 >= .20 {
			r = gate
		} else {
			// Attach the filter to a copy. Both staged accounts use the exact same
			// unmodified quotes, but calculate quantities against their own cash.
			r = vwLookup(ctx, pid, day, true, false)
			r.Calm = true
			r.SPYAsOf = gate.SPYAsOf
			r.SPYVol20 = gate.SPYVol20
		}
	} else {
		r = vwLookup(ctx, pid, day, staged, false)
	}
	if book > 0 && r.Status == "ready" {
		if err = vwSettle(ctx.AppDB(), pid, book, int64Arg(args, "strategy_id", 0), caller.AppInstallID, &r); err != nil {
			return nil, err
		}
	}
	return r, nil
}

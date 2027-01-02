package main

import (
	"database/sql"
	"errors"
	"math"
	"sort"
	"strings"
	"time"

	arb "github.com/apteva/apps/mcp/strategies/internal/venuearb"
)

func (a autoAccount) paired() bool { return a == standardGap || a == conservativeGap }
func (a autoAccount) model() string {
	if a == conservativeGap {
		return "conservative"
	}
	return "standard"
}

type comparisonState struct {
	Funds    map[string]float64 `json:"funds_usd"`
	Last     time.Time          `json:"last_scan"`
	Sweeps   int                `json:"sweeps"`
	Checked  int                `json:"checked"`
	Priced   int                `json:"priced"`
	Enough   int                `json:"enough_depth"`
	Positive int                `json:"positive"`
	Missing  int                `json:"missing_terms"`
}

func (st *wideState) pairFees(p arb.WidePair, base map[string]float64) map[string]float64 {
	if p.Type != "gap" {
		return base
	}
	rates := map[string]float64{}
	for _, key := range []string{p.A, p.B} {
		m := st.Checks[key].Market
		k := m.Venue + ":" + m.Kind
		if n, ok := base[k]; ok {
			rates[k] = n
		}
		if n := st.Terms[key].Taker; n > 0 {
			rates[k] = n
		}
	}
	return rates
}
func (st *wideState) discountFees(p arb.WidePair) map[string]float64 {
	rates := depthFees()
	for _, key := range []string{p.A, p.B} {
		if n := st.Terms[key].Taker; n > 0 {
			rates[st.Checks[key].Market.Venue+":spot"] = n * .8 * 1.002
		}
	}
	return rates
}
func (s *autoState) trialRates(st *wideState, p arb.WidePair) map[string]float64 {
	fees := st.pairFees(p, defaultVenueFees)
	if s.account == conservativeGap {
		for k := range fees {
			fees[k] += 25
		}
	}
	return fees
}
func compareReport(db *sql.DB, pid string, now time.Time) (any, error) {
	out := map[string]any{}
	for _, a := range []autoAccount{standardGap, conservativeGap} {
		report, err := reportAutoAccount(db, pid, now, a)
		if err != nil {
			return nil, err
		}
		out[a.model()] = report
	}
	return out, nil
}

// Start, stop and resume the two trials together, preserving their periods.
func switchComparison(db *sql.DB, pid string, on bool, now time.Time) (any, error) {
	autoLock.Lock()
	defer autoLock.Unlock()
	x, _, err := readAutoAccount(db, pid, standardGap)
	if err != nil {
		return nil, err
	}
	y, _, err := readAutoAccount(db, pid, conservativeGap)
	if err != nil {
		return nil, err
	}
	if (x == nil) != (y == nil) {
		return nil, errors.New("incomplete paper comparison")
	}
	if x == nil {
		if !on {
			return nil, errors.New("comparison has not started")
		}
		st, err := readWideState(db, pid)
		if err != nil {
			return nil, err
		}
		if now.Sub(st.Sweep).Abs() > wideFresh || !hasTerms(st.Terms) {
			return nil, errors.New("waiting for current spot terms")
		}
		makeAccount := func(a autoAccount) (*autoState, error) {
			ledger, err := newEuroLedger(st.Rates["EUR"], now)
			if err != nil {
				return nil, err
			}
			funds := map[string]float64{}
			for _, v := range []string{"kucoin", "bitget", "gate", "htx"} {
				funds[v] = euroCapital * ledger.USD * .998 / 4
			}
			return &autoState{account: a, Since: now, At: now, Rest: map[string]time.Time{}, Config: euroConfig(ledger.USD), Euro: ledger, Comparison: &comparisonState{Funds: funds}}, nil
		}
		x, err = makeAccount(standardGap)
		if err != nil {
			return nil, err
		}
		y, err = makeAccount(conservativeGap)
		if err != nil {
			return nil, err
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	for _, s := range []*autoState{x, y} {
		if err = saveAuto(tx, pid, on, s); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return compareReport(db, pid, now)
}

func (s *autoState) comparisonReport(now time.Time) map[string]any {
	v := s.euroReport(now)
	adjust := func(p euroPeriodResult, first bool) euroPeriodResult {
		cost := .002 * p.Net
		if first {
			cost += euroCapital * .002 * 1.998
		}
		p.Net -= cost
		p.Costs += cost
		return p
	}
	p := adjust(v["current"].(euroPeriodResult), v["period"].(int) == 1)
	if prev, ok := v["previous"].(euroPeriodResult); ok {
		v["previous"] = adjust(prev, v["period"].(int) == 2)
	}
	v["current"] = p
	v["remaining_eur"] = math.Max(0, euroTarget-p.Net)
	v["stress_25_eur"] = p.Net - .25*p.Costs
	v["realized_eur"] = s.Banked*.998/s.Euro.USD - euroCapital*.002*1.998
	v["open_eur"] = (s.profit() - s.Banked) * .998 / s.Euro.USD
	v["equity_eur"] = euroCapital*.998*.998 + s.profit()*.998/s.Euro.USD
	return v
}
func scaled(check arb.WideCheck, share float64) arb.WideCheck {
	snap := *check.Snap
	scale := func(in []arb.VenueLevel) []arb.VenueLevel {
		out := append([]arb.VenueLevel(nil), in...)
		for i := range out {
			out[i][1] *= share
		}
		return out
	}
	snap.Bids = scale(snap.Bids)
	snap.Asks = scale(snap.Asks)
	check.Snap = &snap
	return check
}
func (s *autoState) trialSignals(st *wideState, now time.Time) []arb.WideOpportunity {
	v := s.Comparison
	if !st.Sweep.After(v.Last) || st.Sweep.Before(s.Since) {
		return nil
	}
	v.Last = st.Sweep
	v.Sweeps++
	ops := []arb.WideOpportunity{}
	for _, e := range st.Entries {
		p := e.Pair
		if p.Type != "gap" || !e.At.Equal(st.ScanAt) {
			continue
		}
		x, y := st.Checks[p.A], st.Checks[p.B]
		if x.Market.Kind != "spot" || y.Market.Kind != "spot" || x.Market.Quote != "USDT" || y.Market.Quote != "USDT" || x.Market.Coin != y.Market.Coin || x.Market.Venue == y.Market.Venue {
			continue
		}
		src, dst := x.Market.Venue, y.Market.Venue
		cash, ok := v.Funds[src]
		if !ok {
			continue
		}
		if _, ok = v.Funds[dst]; !ok {
			continue
		}
		v.Checked++
		if st.Terms[p.A].Taker <= 0 || st.Terms[p.B].Taker <= 0 {
			v.Missing++
			continue
		}
		v.Priced++
		if x.Error != "" || y.Error != "" || x.Snap == nil || y.Snap == nil || now.Sub(x.Snap.At).Abs() > 90*time.Second || now.Sub(y.Snap.At).Abs() > 90*time.Second || x.Snap.At.Sub(y.Snap.At).Abs() > 15*time.Second {
			continue
		}
		// A common open network and the same token contract are required even
		// on venues where the withdrawal fee must be estimated.
		state, network, _ := arb.Moving(x.Coin, y.Coin)
		ax, ay := x.Coin[network].Address, y.Coin[network].Address
		if state != "open" || network == "*" || ax == "" || !(ax == ay || strings.HasPrefix(ax, "0x") && strings.EqualFold(ax, ay)) {
			continue
		}
		for _, tr := range s.Trades {
			if strings.HasPrefix(tr.A, src+":") {
				cash -= tr.Reserved
			}
		}
		if s.account == conservativeGap {
			x = scaled(x, .5)
			y = scaled(y, .5)
		}
		fees := s.trialRates(st, p)
		fx := st.Rates["USDT"].USD
		if fx <= 0 || x.Snap.Mid() <= 0 || y.Snap.Mid() <= 0 {
			continue
		}
		limit := min(s.Config.Notional, cash/autoSpare)
		if limit < 50 {
			continue
		}
		best := arb.WideOpportunity{}
		enough := false
		for _, n := range []float64{limit, limit * .5, limit * .25, 50} {
			if n < 50 {
				continue
			}
			qty := n / (x.Snap.Mid() * fx)
			if !fitsDepth(x.Snap.Asks, qty, x.Snap.Mid(), true) || !fitsDepth(y.Snap.Bids, qty, y.Snap.Mid(), false) {
				continue
			}
			enough = true
			o := arb.Judge(p, x, y, st.Rates, fees, n, s.Config.Horizon, now)
			if o.Grade == "good" && o.Identity == "same" && o.Size >= 50 && o.NetUSD > best.NetUSD {
				best = o
			}
		}
		if enough {
			v.Enough++
		}
		if best.NetUSD <= 0 || e.Since.IsZero() {
			continue
		}
		v.Positive++
		best.Since = e.Since
		if best.Since.Before(s.Since) {
			best.Since = s.Since
		}
		ops = append(ops, best)
	}
	sort.Slice(ops, func(i, j int) bool {
		return ops[i].NetUSD > ops[j].NetUSD || ops[i].NetUSD == ops[j].NetUSD && ops[i].Key() < ops[j].Key()
	})
	return ops
}

func hasTerms(terms map[string]arb.SpotTerms) bool {
	for _, t := range terms {
		if t.Taker > 0 && t.Step > 0 {
			return true
		}
	}
	return false
}

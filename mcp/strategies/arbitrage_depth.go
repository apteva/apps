package main

import (
	"errors"
	"math"
	"sort"
	"strings"
	"time"

	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
	arb "github.com/apteva/apps/mcp/strategies/internal/venuearb"
)

type tokenMarks struct {
	KCS float64 `json:"kcs"`
	BGB float64 `json:"bgb"`
}

func (m tokenMarks) valid() bool { return m.KCS > 0 && m.BGB > 0 && finite(m.KCS) && finite(m.BGB) }

type depthState struct {
	Start     tokenMarks           `json:"start_marks"`
	Last      tokenMarks           `json:"marks"`
	Funds     map[string]float64   `json:"funds_usd"`
	PeriodEnd map[int]float64      `json:"period_marks"`
	Since     map[string]time.Time `json:"watching"`
	Seen      map[string]time.Time `json:"seen"`
	LastScan  time.Time            `json:"last_scan"`
	Universe  int                  `json:"universe"`
	Inspected int                  `json:"inspected"`
	Distinct  int                  `json:"distinct"`
	Complete  int                  `json:"complete"`
	Matches   int                  `json:"matches"`
	Liquid    int                  `json:"liquid"`
	Shortlist []string             `json:"shortlist"`
	Positive  []string             `json:"positive"`
}

func newDepth(m tokenMarks, usd float64) *depthState {
	cash := euroCapital*usd*.998/2 - 10.02
	return &depthState{Start: m, Last: m, Funds: map[string]float64{"kucoin": cash, "bitget": cash}, Seen: map[string]time.Time{}, Since: map[string]time.Time{}, PeriodEnd: map[int]float64{}}
}

// Mark $10 each of KCS and BGB and include 20 bp per token conversion.
// A continuous paper account pays for the initial EUR round trip only once.
func (d *depthState) tokens() float64 {
	return 10*.998*(d.Last.KCS/d.Start.KCS+d.Last.BGB/d.Start.BGB) - 20.04
}
func (d *depthState) adjust(p, usd float64) float64 {
	return d.tokens() - .002*(euroCapital*usd*1.998+p+d.tokens())
}
func (s *autoState) depthReport(now time.Time) map[string]any {
	out := s.euroReport(now)
	d, e := s.Depth, s.Euro
	id := out["period"].(int) - 1
	period := func(n int) euroPeriodResult {
		p := e.Periods[n]
		// Use changes in the liquidation value of the fee reserve since the
		// previous boundary. Carry the last mark through inactive periods.
		last := func(n int) float64 {
			if n < 0 {
				return 0
			}
			if n == id {
				return d.tokens()
			}
			for ; n >= 0; n-- {
				if v, ok := d.PeriodEnd[n]; ok {
					return v
				}
			}
			return d.tokens()
		}
		delta := (last(n) - last(n-1)) / e.USD
		fx := .002 * (p.Net + delta)
		if n == 0 {
			fx += .002 * 1.998 * euroCapital
		}
		p.Net += delta - fx
		p.Costs += fx
		return p
	}
	p := period(id)
	out["current"] = p
	if id > 0 {
		out["previous"] = period(id - 1)
	}
	out["remaining_eur"] = max(0, euroTarget-p.Net)
	out["stress_25_eur"] = p.Net - .25*p.Costs
	out["equity_eur"] = euroCapital + (s.profit()+d.adjust(s.profit(), e.USD))/e.USD
	out["open_eur"] = (s.profit() - s.Banked) * .998 / e.USD
	out["fee_reserve_pnl_eur"] = d.tokens() / e.USD
	return out
}
func (s *autoState) depthCash(venue string, n float64) bool {
	free := s.Depth.Funds[venue]
	for _, t := range s.Trades {
		if strings.HasPrefix(t.A, venue+":") {
			free -= t.Reserved
		}
	}
	return n*autoSpare <= free+1e-8
}

// Use the higher KuCoin spot class for unfamiliar tokens, too. Charge
// replenishment of each virtual fee balance at 20 bp of the fee.
func depthFees() map[string]float64 {
	return map[string]float64{"kucoin:spot": 30 * .8 * 1.002, "bitget:spot": 10 * .8 * 1.002}
}

func depthMarkets(in []arb.WideMarket) ([]arb.WideMarket, tokenMarks) {
	var out []arb.WideMarket
	var m tokenMarks
	for _, x := range in {
		if x.Kind != "spot" || x.Quote != "USDT" || x.Bid <= 0 || x.Ask < x.Bid || x.Rough || x.Unit > 1 {
			continue
		}
		if x.Venue != "kucoin" && x.Venue != "bitget" {
			continue
		}
		if x.Coin == "KCS" && x.Venue == "kucoin" {
			m.KCS = (x.Ask + x.Bid) / 2
		}
		if x.Coin == "BGB" && x.Venue == "bitget" {
			m.BGB = (x.Ask + x.Bid) / 2
		}
		out = append(out, x)
	}
	return out, m
}

type depthPair struct {
	a, b  arb.WideMarket
	edge  float64
	watch bool
}

// Reprice persistent opportunities, revisit unusually wide quotes and
// rotate through the rest of the universe. No fixed coin allowlist.
func (d *depthState) selectPairs(markets []arb.WideMarket, now time.Time) []depthPair {
	kc, bg := map[string]arb.WideMarket{}, map[string]arb.WideMarket{}
	for _, m := range markets {
		if m.Venue == "kucoin" {
			kc[m.Coin] = m
		} else {
			bg[m.Coin] = m
		}
	}
	list := []depthPair{}
	for c, a := range kc {
		b, ok := bg[c]
		if !ok {
			continue
		}
		edge := math.Max(b.Bid/a.Ask, a.Bid/b.Ask) - 1
		if edge > .1 {
			continue
		}
		_, watch := d.Since[c+"|kucoin"]
		_, reverse := d.Since[c+"|bitget"]
		list = append(list, depthPair{a, b, edge, watch || reverse})
	}
	d.Universe = len(list)
	for c, t := range d.Seen {
		if now.Sub(t) > 24*time.Hour {
			delete(d.Seen, c)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.watch != b.watch {
			return a.watch
		}
		// A rejected route has to wait before it takes priority again.
		rank := func(p depthPair) float64 {
			if p.watch || now.Sub(d.Seen[p.a.Coin]) >= 5*time.Minute && p.edge > .0032 {
				return p.edge
			}
			return -1
		}
		if rank(a) != rank(b) {
			return rank(a) > rank(b)
		}
		x, y := d.Seen[a.a.Coin], d.Seen[b.a.Coin]
		if !x.Equal(y) {
			return x.Before(y)
		}
		return a.a.Coin < b.a.Coin
	})
	if len(list) > 8 {
		// Use two of the eight slots for discovery unless all are tracking gaps.
		for i := 6; i < 8; i++ {
			if list[i].watch {
				continue
			}
			oldest := i
			for j := i + 1; j < len(list); j++ {
				if d.Seen[list[j].a.Coin].Before(d.Seen[list[oldest].a.Coin]) {
					oldest = j
				}
			}
			list[i], list[oldest] = list[oldest], list[i]
		}
		list = list[:8]
	}
	return list
}
func fitsDepth(levels []arb.VenueLevel, qty, mid float64, buy bool) bool {
	if qty <= 0 || mid <= 0 {
		return false
	}
	value, left := 0., qty
	for _, l := range levels {
		if l[0] <= 0 || l[1] <= 0 {
			return false
		}
		n := min(l[1], left)
		value += n * l[0]
		left -= n
		if left <= 0 {
			ratio := value / (qty * mid)
			if buy {
				return ratio <= 1.006
			}
			return ratio >= .994
		}
	}
	return false
}
func depthRoute(a, b arb.WideCheck) bool {
	state, n, fee := arb.Moving(a.Coin, b.Coin)
	x, y := a.Coin[n].Address, b.Coin[n].Address
	return state == "open" && fee > 0 && n != "*" && x != "" && (x == y || strings.HasPrefix(x, "0x") && strings.EqualFold(x, y))
}

func (s *autoState) depthScan(st *wideState, rpc paperRPC, now time.Time) ([]arb.WideOpportunity, error) {
	d := s.Depth
	if !st.Sweep.After(d.LastScan) {
		return nil, nil
	}
	if !st.Marks.valid() {
		return nil, errors.New("missing KCS or BGB paper marks")
	}
	d.Last = st.Marks
	d.PeriodEnd[int(now.Sub(s.Since)/euroPeriod)] = d.tokens()
	pairs := d.selectPairs(st.DepthMarkets, now)
	if len(pairs) == 0 {
		return nil, errors.New("no shared KuCoin and Bitget spot listings")
	}
	keys := []string{}
	for _, p := range pairs {
		keys = append(keys, p.a.Key(), p.b.Key())
	}
	var wire struct {
		Terms    map[string]arb.SpotTerms `json:"terms"`
		Data     []byte                   `json:"data"`
		Turnover map[string]float64       `json:"turnover"`
	}
	if err := rpc(map[string]any{"action": "wide_check", "spot_terms": true, "hour_turnover": true, "keys": keys}, &wire); err != nil {
		return nil, err
	}
	var checks map[string]arb.WideCheck
	if err := rules.OpenPacket(wire.Data, &checks, 64<<20); err != nil {
		return nil, err
	}
	st.Terms = wire.Terms
	st.Checks = checks // this tick's private copy, never written to the shared scan
	d.Shortlist = nil
	d.Positive = nil
	d.Complete = 0
	d.Matches = 0
	d.Liquid = 0
	next := map[string]time.Time{}
	ops := []arb.WideOpportunity{}

	fx := st.Rates["USDT"].USD
	if fx <= 0 || !finite(fx) {
		return nil, errors.New("missing USDT conversion")
	}
	for _, p := range pairs {
		c := p.a.Coin
		d.Inspected++
		d.Seen[c] = st.Sweep
		a, b := checks[p.a.Key()], checks[p.b.Key()]
		if a.Market.Key() != p.a.Key() || b.Market.Key() != p.b.Key() || a.Snap == nil || b.Snap == nil || a.Error != "" || b.Error != "" {
			continue
		}
		if now.Sub(a.Snap.At).Abs() > 90*time.Second || now.Sub(b.Snap.At).Abs() > 90*time.Second || a.Snap.At.Sub(b.Snap.At).Abs() > 15*time.Second {
			continue
		}
		volume := min(wire.Turnover[p.a.Key()], wire.Turnover[p.b.Key()]) * fx
		if volume <= 0 || !finite(volume) {
			continue
		}
		d.Complete++
		if !depthRoute(a, b) && !depthRoute(b, a) {
			continue
		}
		d.Matches++
		liquid := false
		for _, dir := range [][2]arb.WideCheck{{a, b}, {b, a}} {
			x, y := dir[0], dir[1]
			if !depthRoute(x, y) {
				continue
			}
			pair := arb.WidePair{Type: "gap", Coin: c, A: x.Market.Key(), B: y.Market.Key()}
			if _, err := arb.GapReturn(x, y, fx); err != nil {
				continue
			}
			fees := st.discountFees(pair)
			best := arb.WideOpportunity{}
			for _, fraction := range []float64{1, .5, .25, .1} {
				n := s.Config.Notional * .998 * fraction
				if n < 50 || n > .2*volume {
					continue
				}
				qty := n / (x.Snap.Mid() * fx)
				if !fitsDepth(x.Snap.Asks, qty, x.Snap.Mid(), true) || !fitsDepth(y.Snap.Bids, qty, y.Snap.Mid(), false) {
					continue
				}
				liquid = true
				o := arb.Judge(pair, x, y, st.Rates, fees, n, s.Config.Horizon, now)
				if o.Grade == "good" && o.Identity == "same" && o.NetUSD > best.NetUSD {
					best = o
				}
			}
			if best.NetUSD <= 0 {
				continue
			}
			key := c + "|" + x.Market.Venue
			since := d.Since[key]
			if since.IsZero() || st.Sweep.Sub(d.LastScan) > 150*time.Second {
				since = st.Sweep
				if since.Before(s.Since) {
					since = s.Since
				}
			}
			best.Since = since
			next[key] = since
			d.Positive = append(d.Positive, key)
			ops = append(ops, best)
		}
		if liquid {
			d.Liquid++
			d.Shortlist = append(d.Shortlist, c)
		}
	}
	d.Distinct = len(d.Seen)
	d.Since = next
	d.LastScan = st.Sweep
	sort.Slice(ops, func(i, j int) bool { return ops[i].NetUSD > ops[j].NetUSD })
	if wire.Turnover == nil {
		return nil, errors.New("hourly volume unavailable")
	}
	return ops, nil
}

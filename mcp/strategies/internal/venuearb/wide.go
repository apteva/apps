package venuearb

// Ranking of price and funding differences across every market of every venue.
//
// Trading supplies a coarse sweep and, for the pairs chosen here, real order
// books, a week of funding and each venue's wallet state. This file decides
// which pairs deserve that check and what is left after every known cost.

import (
	"errors"
	"math"
	"sort"
	"strings"
	"time"
)

// WidePair is one possible trade: buy or go long on A, sell or go short on B.
type WidePair struct {
	Type string `json:"type"` // gap, funding or carry
	Coin string `json:"coin"`
	A    string `json:"a"`
	B    string `json:"b"`
}

func (p WidePair) Key() string { return p.Type + "|" + p.A + "|" + p.B }

// WideOpportunity is a pair after checking. Grades:
//
//	good    profitable, and everything that can be checked was checked
//	check   profitable, but something is not published and needs a human look
//	blocked looks profitable, but a check failed
//	none    does not cover its costs
type WideOpportunity struct {
	WidePair
	Grade     string    `json:"grade"`
	Reasons   []string  `json:"reasons,omitempty"`
	Gross     float64   `json:"gross_bps"`
	Fees      float64   `json:"fee_bps"`
	Spread    float64   `json:"spread_bps"` // price moved by the trade itself
	Moving    float64   `json:"moving_bps"` // withdrawal, conversion and network
	Net       float64   `json:"net_bps"`
	NetUSD    float64   `json:"net_usd"`
	Size      float64   `json:"size_usd"`           // what fits in the visible order books, at most the size asked for
	Room      float64   `json:"room_usd,omitempty"` // largest size that still gains, from visible depth
	RateNow   float64   `json:"rate_now_bps,omitempty"`
	RateWeek  *float64  `json:"rate_week_bps,omitempty"`
	PriceA    float64   `json:"price_a"`
	PriceB    float64   `json:"price_b"`
	Transfer  string    `json:"transfer,omitempty"` // open, closed or unknown
	Network   string    `json:"network,omitempty"`
	Identity  string    `json:"identity"`        // same, likely, doubtful or different
	Local     []string  `json:"local,omitempty"` // countries whose residents only may open an account
	CheckedAt time.Time `json:"checked_at"`
	Since     time.Time `json:"since,omitzero"` // first time it was profitable without a break
	Paper     []string  `json:"paper,omitempty"`
}

// WideLocal lists venues that normally require residence or a local bank account.
var WideLocal = map[string]string{"upbit": "Korea", "coinone": "Korea", "bitflyer": "Japan", "bitbank": "Japan", "btcturk": "Turkey", "bitso": "Mexico", "binanceus": "United States"}

const (
	doubtGap = 0.05 // same name, no shared contract: beyond this it is probably another coin
	rateOld  = 2 * time.Hour
	hugeGap  = 1000.0 // bps
	wildWeek = 0.05   // funding on one side over seven days
	smallest = 50.0   // dollars; less is not a trade
)

func wideFee(fees map[string]float64, m WideMarket) float64 {
	if m.Kind == "swap" {
		return 0 // the quote already includes the pool fee
	}
	if f, ok := fees[m.Venue+":"+m.Kind]; ok {
		return f
	}
	return 20
}

type wideSide struct {
	m    WideMarket
	key  string
	cost float64 // dollars paid or received per coin after the fee
	rate float64 // funding per hour
}

// Candidates picks the pairs worth a real check, best first and mixed by type.
// Skip holds pairs that failed recently, so the search moves on to others.
func Candidates(s *WideSweep, fees map[string]float64, hours float64, skip func(WidePair) bool, limit int) []WidePair {
	type ranked struct {
		p   WidePair
		net float64
	}
	coins := map[string][]WideMarket{}
	for _, m := range s.Markets {
		if s.Rates[m.Quote].USD > 0 {
			coins[m.Coin] = append(coins[m.Coin], m)
		}
	}
	found := map[string][]ranked{}
	for coin, ms := range coins {
		var buys, sells, longs, shorts []wideSide
		for _, m := range ms {
			fx, fee := s.Rates[m.Quote].USD, wideFee(fees, m)/1e4
			k := m.Key()
			if m.Kind == "perp" {
				r := m.Rate / m.Hours
				longs = append(longs, wideSide{m, k, m.Ask * fx, r - fee*2/hours})
				shorts = append(shorts, wideSide{m, k, m.Bid * fx, r - fee*2/hours})
				longs[len(longs)-1].rate = r + fee*2/hours
				continue
			}
			buys = append(buys, wideSide{m, k, m.Ask * fx * (1 + fee), 2 * fee / hours})
			sells = append(sells, wideSide{m, k, m.Bid * fx * (1 - fee), 0})
		}
		by := func(l []wideSide, value func(wideSide) float64) []wideSide {
			sort.Slice(l, func(i, j int) bool {
				a, b := value(l[i]), value(l[j])
				return a < b || a == b && l[i].key < l[j].key
			})
			return l
		}
		// Enough of each side that one bad listing cannot hide the good ones.
		const depth = 6
		top := func(l []wideSide) []wideSide { return l[:min(depth, len(l))] }
		add := func(kind string, a, b wideSide, net float64) {
			p := WidePair{kind, coin, a.key, b.key}
			if net > 0 && !skip(p) {
				found[kind] = append(found[kind], ranked{p, net})
			}
		}
		cheap := top(by(buys, func(x wideSide) float64 { return x.cost }))
		dear := top(by(sells, func(x wideSide) float64 { return -x.cost }))
		for _, a := range cheap {
			for _, b := range dear {
				// Half the price or less is another coin with the same name.
				if a.m.Venue != b.m.Venue && b.cost < 2*a.cost {
					add("gap", a, b, b.cost/a.cost-1)
				}
			}
		}
		low := top(by(longs, func(x wideSide) float64 { return x.rate }))
		high := top(by(shorts, func(x wideSide) float64 { return -x.rate }))
		near := func(a, b wideSide) bool { return math.Abs(a.cost/b.cost-1) < 0.2 }
		for _, b := range high {
			for _, a := range low {
				if a.m.Venue != b.m.Venue && near(a, b) {
					add("funding", a, b, (b.rate-a.rate)*hours)
				}
			}
			for _, a := range cheap {
				if near(a, b) {
					add("carry", a, b, (b.rate-a.rate)*hours)
				}
			}
		}
	}
	out := []WidePair{}
	// Gaps above 10% are mostly dead listings. They get their own share, so
	// they cannot crowd out ordinary ones.
	for _, r := range found["gap"] {
		k := "small gap"
		if r.net > hugeGap/1e4 {
			k = "huge gap"
		}
		found[k] = append(found[k], r)
	}
	share := map[string]int{"small gap": limit * 3 / 8, "huge gap": limit / 8, "funding": limit / 4, "carry": limit / 4}
	for _, kind := range []string{"small gap", "huge gap", "funding", "carry"} {
		l := found[kind]
		sort.Slice(l, func(i, j int) bool { return l[i].net > l[j].net || l[i].net == l[j].net && l[i].p.Key() < l[j].p.Key() })
		perCoin := map[string]int{}
		n := 0
		for _, r := range l {
			if perCoin[r.p.Coin] < 4 && n < share[kind] {
				perCoin[r.p.Coin]++
				n++
				out = append(out, r.p)
			}
		}
	}
	return out
}

// take fills qty coins from one side and returns the average price.
func take(l []VenueLevel, qty float64) (float64, bool) {
	left, paid := qty, 0.0
	for _, x := range l {
		q := math.Min(left, x[1])
		paid += q * x[0]
		if left -= q; left <= qty*1e-9 {
			return paid / qty, true
		}
	}
	return 0, false
}

func total(l []VenueLevel) float64 {
	n := 0.0
	for _, x := range l {
		n += x[1]
	}
	return n
}

// room walks both books while one more coin still gains and returns that size
// in dollars.
func room(asks, bids []VenueLevel, fxA, fxB, feeA, feeB float64) float64 {
	i, j, usd := 0, 0, 0.0
	var usedA, usedB float64
	for i < len(asks) && j < len(bids) {
		buy, sell := asks[i][0]*fxA*(1+feeA), bids[j][0]*fxB*(1-feeB)
		if sell <= buy {
			break
		}
		q := math.Min(asks[i][1]-usedA, bids[j][1]-usedB)
		usd += q * buy
		usedA, usedB = usedA+q, usedB+q
		if usedA >= asks[i][1]*(1-1e-12) {
			i, usedA = i+1, 0
		}
		if usedB >= bids[j][1]*(1-1e-12) {
			j, usedB = j+1, 0
		}
	}
	return usd
}

// Moving finds how a coin gets from a to b: the best shared network, its
// withdrawal fee in coins, and whether both ends say it is open.
func Moving(a, b WideCoin) (state, network string, fee float64) {
	rank := map[string]int{"open": 3, "unknown": 2, "closed": 1}
	names := func(c WideCoin) []string {
		out := []string{}
		for n := range c {
			if n != "?" {
				out = append(out, n)
			}
		}
		sort.Strings(out)
		return out
	}
	try := func(n string, out, in int, f float64) {
		s := "unknown"
		if out < 0 || in < 0 {
			s = "closed"
		} else if out > 0 && in > 0 {
			s = "open"
		}
		if rank[s] > rank[state] || s == state && f < fee {
			state, network, fee = s, n, f
		}
	}
	na, nb := names(a), names(b)
	switch {
	case len(na) == 0 && len(nb) == 0:
		return "unknown", "", 0
	case len(nb) == 0:
		for _, n := range na {
			try(n, a[n].Out, 0, a[n].Fee)
		}
	case len(na) == 0:
		for _, n := range nb {
			try(n, 0, b[n].In, 0)
		}
	default:
		for _, x := range na {
			for _, y := range nb {
				if x == y || x == "*" || y == "*" {
					n := x
					if x == "*" {
						n = y
					}
					try(n, a[x].Out, b[y].In, a[x].Fee)
				}
			}
		}
	}
	if state == "" { // no network in common, or names we cannot match
		state = "unknown"
	}
	return
}

// identity compares contract addresses. A ticker proves nothing: unrelated
// tokens share names, and that is the usual source of a "300% gap".
func identity(a, b WideCoin, gap float64) string {
	compared := false
	for x, p := range a {
		for y, q := range b {
			if p.Address == "" || q.Address == "" || x != y && x != "?" && y != "?" {
				continue
			}
			if strings.EqualFold(p.Address, q.Address) {
				return "same"
			}
			compared = compared || x == y && x != "?"
		}
	}
	switch {
	case compared:
		return "different"
	case math.Abs(gap) > doubtGap:
		return "doubtful"
	}
	return "likely"
}

// BookKey names a market the way paper books do, without the venue's symbol.
// It is empty when books cannot name it.
func BookKey(m WideMarket) string {
	k := m.Venue + ":" + m.Kind + ":" + m.Coin + "-" + m.Quote
	if _, err := ParseVenueMarket(k); err != nil {
		return ""
	}
	return k
}

// Minutes is how long a transfer usually takes once a withdrawal is asked for:
// the exchange's own checks, then the confirmations the other side waits for.
func Minutes(network string) float64 {
	if m, ok := map[string]float64{"solana": 5, "bsc": 8, "avalanche": 8, "base": 10, "arbitrum": 10, "optimism": 10, "tron": 10, "polygon": 15, "ethereum": 20, "bitcoin": 45}[network]; ok {
		return m
	}
	return 30
}

// Withdrawal is the fee to take coins off a venue, in dollars. Some venues do
// not publish it. Counting that as free would invent profit, so a typical fee
// stands in. Leaving a wallet costs only gas, which is counted elsewhere.
func Withdrawal(m WideMarket, network string, coins, price float64) float64 {
	switch {
	case m.Kind == "swap":
		return 0
	case coins > 0:
		return coins * price
	case network == "ethereum":
		return 5
	}
	return 1.5
}

func paperKey(m WideMarket) string {
	if m.Kind == "swap" {
		return "" // a token name alone does not say which token
	}
	return BookKey(m)
}

// GapReturn verifies the reverse direction independently. A midpoint FX
// mark cannot convert proceeds back into the original settlement asset.
func GapReturn(a, b WideCheck, usd float64) (VenueLane, error) {
	x, y := a.Market, b.Market
	if x.Quote == "" || x.Quote != y.Quote || !(usd > 0) {
		return VenueLane{}, errors.New("No executable conversion back to the original quote currency")
	}
	var best VenueLane
	name := ""
	for n, src := range b.QuoteCoin {
		dst := a.QuoteCoin[n]
		if n == "" || n == "?" || n == "*" || src.Out != 1 || dst.In != 1 {
			continue
		}
		if src.Address != "" && dst.Address != "" && src.Address != dst.Address &&
			!(strings.HasPrefix(src.Address, "0x") && strings.EqualFold(src.Address, dst.Address)) {
			continue
		}
		fee := src.Fee
		if y.Kind == "swap" && b.Snap != nil {
			// Budget an additional on-chain send, using the swap's gas as a proxy.
			fee = math.Max(Withdrawal(WideMarket{}, n, 0, 1), b.Snap.Gas) / usd
		}
		if !(fee > 0) || math.IsInf(fee, 0) {
			continue
		}
		if name == "" || fee < best.FeeFlat || fee == best.FeeFlat && n < name {
			name = n
			best = VenueLane{From: y.Venue, To: x.Venue, Currency: y.Quote, ToCurrency: x.Quote, FeeFlat: fee, Minutes: Minutes(n)}
		}
	}
	if name == "" {
		return VenueLane{}, errors.New("No open return network with a priced withdrawal for " + x.Quote)
	}
	return best, nil
}

// Judge prices one checked pair at a trade size and holding time.
func Judge(p WidePair, a, b WideCheck, rates map[string]VenueRate, fees map[string]float64, notional, hours float64, at time.Time) WideOpportunity {
	o := WideOpportunity{WidePair: p, CheckedAt: at, Identity: "likely"}
	for _, c := range []WideCheck{a, b} { // as old as the older order book
		if c.Snap != nil && !c.Snap.At.IsZero() && c.Snap.At.Before(o.CheckedAt) {
			o.CheckedAt = c.Snap.At
		}
	}
	fail := func(why string) WideOpportunity {
		o.Grade, o.Reasons = "blocked", append(o.Reasons, why)
		return o
	}
	if a.Snap == nil || b.Snap == nil {
		return fail("The order book could not be read")
	}
	ma, mb := a.Market, b.Market
	fxA, fxB := rates[ma.Quote], rates[mb.Quote]
	if fxA.USD <= 0 || fxB.USD <= 0 {
		return fail("No exchange rate")
	}
	for _, m := range []WideMarket{ma, mb} {
		if c := WideLocal[m.Venue]; c != "" && (len(o.Local) == 0 || o.Local[0] != c) {
			o.Local = append(o.Local, c)
		}
	}
	midA, midB := a.Snap.Mid()*fxA.USD, b.Snap.Mid()*fxB.USD
	o.PriceA, o.PriceB = midA, midB
	feeA, feeB := wideFee(fees, ma), wideFee(fees, mb)
	unknown := []string{}
	blocked := []string{}
	// Trade what the order books can really take, then judge that size.
	fits := math.Min(total(a.Snap.Asks), total(b.Snap.Bids))
	if p.Type == "gap" {
		if o.Room = room(a.Snap.Asks, b.Snap.Bids, fxA.USD, fxB.USD, feeA/1e4, feeB/1e4); o.Room > 0 {
			fits = math.Min(fits, o.Room/midA)
		}
	} else {
		fits = math.Min(fits, math.Min(total(a.Snap.Bids), total(b.Snap.Asks)))
	}
	qty := math.Min(notional/midA, fits*(1-1e-9))
	notional = qty * midA
	o.Size = notional
	if notional < smallest {
		blocked = append(blocked, "Too few orders: less than $50 can be traded")
	}
	buy, _ := take(a.Snap.Asks, qty)
	sell, _ := take(b.Snap.Bids, qty)
	if p.Type == "gap" {
		o.Gross = (midB/midA - 1) * 1e4
		o.Fees = feeA + feeB*midB/midA
		o.Spread = o.Gross - (sell*fxB.USD-buy*fxA.USD)/midA*1e4
		var coins float64
		o.Transfer, o.Network, coins = Moving(a.Coin, b.Coin)
		o.Moving = Withdrawal(ma, o.Network, coins, midA)/notional*1e4 + (a.Snap.Gas+b.Snap.Gas)/notional*1e4
		back, err := GapReturn(a, b, fxB.USD)
		if err != nil {
			return fail(err.Error())
		}
		o.Moving += back.FeeFlat * fxB.USD / notional * 1e4
		o.Identity = identity(a.Coin, b.Coin, midB/midA-1)
		switch o.Transfer {
		case "closed":
			blocked = append(blocked, "Deposits or withdrawals are closed, so the coin cannot be moved")
		case "unknown":
			unknown = append(unknown, "At least one exchange does not publish whether the coin can be moved")
		}
		for q, r := range map[string]VenueRate{ma.Quote: fxA, mb.Quote: fxB} {
			if q != "USD" && at.Sub(r.At) > rateOld {
				blocked = append(blocked, "The "+q+" exchange rate is old because that market is closed")
			}
		}
		o.Net = o.Gross - o.Fees - o.Spread - o.Moving
	} else {
		o.Identity = identity(nil, nil, midB/midA-1)
		now := mb.Rate / mb.Hours
		week, known := 0.0, b.History != nil && b.History.Hours >= 48
		if known {
			week = b.History.Hourly
		}
		if p.Type == "funding" {
			now -= ma.Rate / ma.Hours
			if known = known && a.History != nil && a.History.Hours >= 48; known {
				week -= a.History.Hourly
			}
		}
		o.RateNow = now * hours * 1e4
		o.Gross = o.RateNow
		if known {
			w := week * hours * 1e4
			o.RateWeek = &w
			// Count on the lower of today and last week. A spike is not income.
			o.Gross = math.Min(o.Gross, w)
		} else {
			unknown = append(unknown, "No funding history, so today's rate may be a spike")
		}
		for _, c := range []WideCheck{a, b} {
			if c.Market.Kind != "perp" {
				continue
			}
			worst := math.Abs(c.Market.Rate / c.Market.Hours)
			if c.History != nil {
				worst = math.Max(worst, math.Abs(c.History.Hourly))
			}
			if worst*168 > wildWeek {
				unknown = append(unknown, "Funding is extreme, a sign of a violent market. Either side can be force-closed, which costs far more than the funding pays")
				break
			}
		}
		o.Fees = 2 * (feeA + feeB)
		backA, _ := take(a.Snap.Bids, qty)
		backB, _ := take(b.Snap.Asks, qty)
		o.Spread = ((buy-backA)*fxA.USD + (backB-sell)*fxB.USD) / midA * 1e4
		// Prices normally meet again. Paying more for the long side is a cost;
		// paying less is not counted as a gain.
		o.Spread += math.Max(0, (midA/midB-1)*1e4)
		o.Moving = 2 * (a.Snap.Gas + b.Snap.Gas) / notional * 1e4
		o.Net = o.Gross - o.Fees - o.Spread - o.Moving
	}
	o.NetUSD = o.Net / 1e4 * notional
	switch o.Identity {
	case "different":
		blocked = append(blocked, "Different coins that share a name")
	case "doubtful":
		blocked = append(blocked, "Probably different coins: the price gap is large and no contract confirms a match")
	case "same":
		if o.Gross > hugeGap {
			unknown = append(unknown, "A gap above 10% that anyone could take is rarely real. Look for an abandoned order book or a paused token")
		}
	case "likely":
		if p.Type == "gap" && math.Abs(o.Gross) > 100 {
			unknown = append(unknown, "Matched by name and price only, not by contract")
		}
	}
	switch {
	case o.Net <= 0:
		o.Grade, o.Reasons = "none", blocked
	case len(blocked) > 0:
		o.Grade, o.Reasons = "blocked", blocked
	case len(unknown) > 0:
		o.Grade, o.Reasons = "check", unknown
	default:
		o.Grade = "good"
	}
	if x, y := paperKey(ma), paperKey(mb); x != "" && y != "" {
		o.Paper = []string{x, y}
	}
	return o
}

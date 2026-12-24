// Package venuearb decides when a multi-venue paper book trades. The book
// itself (balances, fills, funding, margin) is Trading's kernel, copied here
// unchanged so a forecast and the committed result can be compared exactly.
package venuearb

import (
	"context"
	"math"
	"sort"
	"time"
)

type Plan struct {
	Through    int64           `json:"through"`
	Decisions  []VenueDecision `json:"decisions"`
	Checkpoint string          `json:"checkpoint"`
}

// Run advances the book through recorded observations. Each decision sees only
// its own observation and earlier ones, and can fill no sooner than the next.
func Run(ctx context.Context, b *VenueBook, frames []VenueFrame) (Plan, error) {
	p := Plan{Decisions: []VenueDecision{}}
	for _, f := range frames {
		if err := ctx.Err(); err != nil {
			return p, err
		}
		events, err := b.Advance(f)
		if err != nil {
			return p, err
		}
		if b.Capital > 0 {
			for _, d := range decide(b, f) {
				// The kernel is the authority on what is allowed. A refused
				// idea is dropped here and never sent.
				if e, err := b.Accept(f, []VenueDecision{d}); err == nil {
					events = append(events, e...)
					p.Decisions = append(p.Decisions, d)
				}
			}
		}
		b.Seal(f, events)
		p.Through = f.Seq
	}
	p.Checkpoint = VenueDigest(b)
	return p, nil
}

type idea struct {
	VenueDecision
	edge float64
}

func decide(b *VenueBook, f VenueFrame) []VenueDecision {
	out := []VenueDecision{}
	stopping := b.Status != "active" || b.Halt != ""
	if b.Spec.Policy == "move" {
		return decideMove(b, f, stopping)
	}
	for _, r := range b.Spec.Routes {
		h, held := b.Holds[r.Name]
		if !held || b.Busy(r.Name) {
			continue
		}
		age := f.At.Sub(h.Opened).Hours()
		carry := float64(h.Dir) * (b.Smooth[r.B] - b.Smooth[r.A]) * b.Spec.HorizonHours * 1e4
		if stopping || b.Spec.MaxHoldHours > 0 && age >= b.Spec.MaxHoldHours || age >= b.Spec.MinHoldHours && carry < b.Spec.ExitBps {
			out = append(out, VenueDecision{Seq: f.Seq, Action: "close", Route: r.Name})
		}
	}
	if stopping {
		return out
	}
	ideas := []idea{}
	for _, r := range b.Spec.Routes {
		if _, held := b.Holds[r.Name]; held || b.Busy(r.Name) || b.Resume[r.Name].After(f.At) {
			continue
		}
		var o Opportunity
		var ok bool
		if b.Spec.Policy != "gap" {
			// One reading is not a trend. Wait for a quarter of a half-life,
			// unless the book started from measured averages.
			if len(b.Spec.StartRates) == 0 && f.At.Sub(b.Start).Hours() < b.Spec.HalfLife/4 {
				continue
			}
			o, ok = FundingEdge(b, f, r, b.Smooth[r.A], b.Smooth[r.B])
			if now := f.Snaps[r.B].hourly() - f.Snaps[r.A].hourly(); now*float64(o.Dir) <= 0 {
				continue
			}
		} else {
			o, ok = GapEdge(b, f, r, true)
		}
		if ok && o.Net > b.Spec.EntryBps {
			ideas = append(ideas, idea{VenueDecision{Seq: f.Seq, Action: "open", Route: r.Name, Dir: o.Dir, Qty: o.Qty}, o.Net})
		}
	}
	sort.SliceStable(ideas, func(i, j int) bool { return ideas[i].edge > ideas[j].edge })
	for _, i := range ideas {
		out = append(out, i.VenueDecision)
	}
	return append(out, rebalance(b, f)...)
}

func (s VenueSnap) hourly() float64 {
	if s.Hours <= 0 {
		return 0
	}
	return s.Rate / s.Hours
}

// Opportunity is one direction of one route after every modelled cost.
// Dir 1 buys A and sells B. All figures are basis points of notional.
type Opportunity struct {
	Route    string  `json:"route"`
	A        string  `json:"a"`
	B        string  `json:"b"`
	Policy   string  `json:"policy"`
	Dir      int     `json:"dir"`
	Gross    float64 `json:"gross_bps"`
	Fees     float64 `json:"fee_bps"`
	Impact   float64 `json:"spread_and_depth_bps"`
	Gas      float64 `json:"network_bps"`
	Transfer float64 `json:"transfer_bps"`
	Net      float64 `json:"net_bps"`
	Qty      float64 `json:"qty"`
	USD      float64 `json:"notional_usd"`
}

type leg struct {
	m     VenueMarket
	s     VenueSnap
	usd   float64
	fee   float64
	value float64 // USD for the filled quantity
	mid   float64 // USD per unit
}

func (b *VenueBook) legs(f VenueFrame, r VenueRoute) (x, y leg, ok bool) {
	for i, key := range []string{r.A, r.B} {
		s, fresh := b.Quote(f, key)
		m, err := ParseVenueMarket(key)
		if !fresh || err != nil {
			return x, y, false
		}
		usd, known := b.USD(m.Quote)
		if !known {
			return x, y, false
		}
		l := leg{m: m, s: s, usd: usd, fee: b.fee(m), mid: s.Mid() * usd}
		if i == 0 {
			x = l
		} else {
			y = l
		}
	}
	return x, y, true
}

// size fills both legs from visible depth and returns the matched quantity.
func (b *VenueBook) size(x, y *leg, dir int, want float64) float64 {
	qty := b.floor(want)
	for range 3 {
		if qty <= 0 {
			return 0
		}
		a, va := WalkVenue(x.s.side(dir), dir, qty, 0, 0)
		c, vc := WalkVenue(y.s.side(-dir), -dir, qty, 0, 0)
		got := b.floor(math.Min(a, c))
		if got == qty {
			x.value, y.value = va*x.usd, vc*y.usd
			if math.Max(x.value, y.value) > b.Spec.Notional*1.01 {
				qty = b.floor(qty * b.Spec.Notional / math.Max(x.value, y.value))
				continue
			}
			return qty
		}
		qty = got
	}
	return 0
}

// FundingEdge is the expected funding over the horizon less the full cost of
// opening and closing both legs. The price difference between the venues is
// neither income nor cost here: it is unknown until the position closes. A
// carry route (coin on A, perpetual on B) only ever buys the coin, and paying
// more for it than the perpetual's price does count as a cost.
func FundingEdge(b *VenueBook, f VenueFrame, r VenueRoute, rateA, rateB float64) (Opportunity, bool) {
	x, y, ok := b.legs(f, r)
	if !ok {
		return Opportunity{}, false
	}
	carry, dir := x.m.Kind != "perp", 1
	if carry && rateB <= rateA {
		return Opportunity{}, false // the short would pay
	}
	if rateB < rateA {
		dir = -1
	}
	want, room := b.Spec.Notional/math.Max(x.mid, y.mid), 1.0
	if carry {
		room = (1 + b.Spec.SlipBps/1e4) * 1.002 // coins are paid in full, so leave room for the price moving
	}
	if carry && x.m.Venue == y.m.Venue && x.m.Quote == y.m.Quote {
		// One account pays for the coins and holds the margin.
		cash := b.Affordable(x.m, 1, 1, 0, false)
		want = math.Min(want, cash/(x.s.Mid()*room*(1+x.fee)+y.s.Mid()*room*(b.Spec.Initial+y.fee)))
	} else {
		want = math.Min(want, math.Min(b.Affordable(x.m, dir, x.s.Mid()*room, x.fee, false), b.Affordable(y.m, -dir, y.s.Mid(), y.fee, false)))
	}
	qty := b.size(&x, &y, dir, want)
	if qty <= 0 {
		return Opportunity{}, false
	}
	base := qty * (x.mid + y.mid) / 2
	impact := (math.Abs(x.value-qty*x.mid) + math.Abs(y.value-qty*y.mid)) / base * 1e4
	o := Opportunity{Route: r.Name, A: r.A, B: r.B, Policy: "funding", Dir: dir, Qty: qty, USD: base,
		Gross: math.Abs(rateB-rateA) * b.Spec.HorizonHours * 1e4, Fees: 2 * (x.fee + y.fee) * 1e4, Impact: 2 * impact}
	if carry {
		o.Policy = "carry"
		o.Impact += math.Max(0, x.mid/y.mid-1) * 1e4
		o.Gas = 2 * (x.s.Gas + y.s.Gas) / base * 1e4
	}
	o.Net = o.Gross - o.Fees - o.Impact - o.Gas
	return o, true
}

// GapEdge buys on one venue and sells inventory already held on the other.
// With owned set the size is limited to what the accounts can do.
func GapEdge(b *VenueBook, f VenueFrame, r VenueRoute, owned bool) (Opportunity, bool) {
	best, found := Opportunity{}, false
	for _, dir := range []int{1, -1} {
		for _, share := range []float64{1, 0.5, 0.25, 0.1} {
			x, y, ok := b.legs(f, r)
			if !ok {
				return best, false
			}
			want := share * b.Spec.Notional / math.Max(x.mid, y.mid)
			if owned {
				// Leave room for the price moving before the order arrives.
				room := 1 + b.Spec.SlipBps/1e4
				want = math.Min(want, math.Min(b.Affordable(x.m, dir, x.s.Mid()*room*1.002, x.fee, false), b.Affordable(y.m, -dir, y.s.Mid()*room*1.002, y.fee, false)))
			}
			qty := b.size(&x, &y, dir, want)
			if qty <= 0 {
				continue
			}
			buy, sell := x, y
			if dir < 0 {
				buy, sell = y, x
			}
			base := buy.value
			o := Opportunity{Route: r.Name, A: r.A, B: r.B, Policy: "gap", Dir: dir, Qty: qty, USD: base,
				Gross:    (sell.mid/buy.mid - 1) * 1e4,
				Fees:     (buy.value*buy.fee + sell.value*sell.fee) / base * 1e4,
				Gas:      (buy.s.Gas + sell.s.Gas) / base * 1e4,
				Transfer: b.laneCost(buy.m, sell.m, base)}
			executable := (sell.value - buy.value) / base * 1e4
			o.Impact = o.Gross - executable
			o.Net = executable - o.Fees - o.Gas - o.Transfer
			if !found || o.Net*o.USD > best.Net*best.USD && o.Net > 0 || best.Net <= 0 && o.Net > best.Net {
				best, found = o, true
			}
		}
	}
	return best, found
}

// laneCost spreads the price of moving inventory back over one trade. Buying
// on one venue and selling on the other piles up coins there and cash here.
func (b *VenueBook) laneCost(buy, sell VenueMarket, usd float64) float64 {
	total := 0.0
	for _, l := range b.Spec.Lanes {
		coins := l.From == buy.Venue && l.To == sell.Venue && l.Currency == buy.Base
		cash := l.From == sell.Venue && l.To == buy.Venue && l.Currency == sell.Quote && l.ToCurrency == buy.Quote
		if !coins && !cash {
			continue
		}
		px, ok := b.USD(l.Currency)
		if !ok {
			continue
		}
		// Transfers are batched: a flat fee is shared by about half of the
		// starting balance on the receiving side.
		batch := usd
		for _, a := range b.Spec.Accounts {
			if a.Venue == l.To && a.Currency == l.ToCurrency {
				if v, ok := b.USD(a.Currency); ok {
					batch = math.Max(batch, a.Amount*v/2)
				}
			}
		}
		if l.Max > 0 {
			batch = math.Min(batch, l.Max*px)
		}
		total += l.FeeBps + l.FeeFlat*px/batch*1e4
	}
	return total
}

// rebalance moves surplus over a permitted lane once the receiving account
// falls under a third of its starting balance.
func rebalance(b *VenueBook, f VenueFrame) []VenueDecision {
	out := []VenueDecision{}
	start := map[string]float64{}
	for _, a := range b.Spec.Accounts {
		start[a.Venue+"/"+a.Currency] = a.Amount
	}
	taken := map[string]bool{}
	for i, l := range b.Spec.Lanes {
		target := start[l.To+"/"+l.ToCurrency]
		have, _ := b.Collateral(l.To, l.ToCurrency)
		id := l.To + "/" + l.ToCurrency
		if target <= 0 || have >= target/3 || taken[id] || taken[l.From+"/"+l.Currency] {
			continue
		}
		pending := false
		for _, t := range b.Transit {
			pending = pending || t.To == l.To && t.ToCurrency == l.ToCurrency
		}
		if pending {
			continue
		}
		equity, notional := b.Collateral(l.From, l.Currency)
		spare := math.Min(equity-start[l.From+"/"+l.Currency], b.Balances[l.From][l.Currency])
		spare = math.Min(spare, equity-1.5*notional*b.Spec.Initial)
		from, ok := b.USD(l.Currency)
		to, ok2 := b.USD(l.ToCurrency)
		if !ok || !ok2 {
			continue
		}
		amount := math.Min(spare, (target-have)*to/from)
		if l.Max > 0 {
			amount = math.Min(amount, l.Max)
		}
		if amount <= 0 || amount < l.Min || amount <= l.FeeFlat*10 {
			continue
		}
		taken[id], taken[l.From+"/"+l.Currency] = true, true
		out = append(out, VenueDecision{Seq: f.Seq, Action: "transfer", Lane: i, Amount: amount})
	}
	return out
}

// Scan ranks every pair in one observation at a fixed size, ignoring balances.
// It reports what the market offers, not what a particular book could take.
func Scan(f VenueFrame, fees map[string]float64, notional, horizon float64) ([]Opportunity, error) {
	keys := venueSorted(f.Snaps)
	routes := map[string][]VenueRoute{}
	venues := map[string]bool{}
	for i, a := range keys {
		x, err := ParseVenueMarket(a)
		if err != nil {
			return nil, err
		}
		for _, c := range keys[i+1:] {
			y, err := ParseVenueMarket(c)
			if err != nil {
				return nil, err
			}
			if x.Base != y.Base {
				continue
			}
			policy, r := "gap", VenueRoute{x.Base + "-" + x.Venue + "-" + y.Venue, a, c}
			switch {
			case x.Kind == "perp" && y.Kind == "perp":
				policy = "funding"
			case x.Kind == "perp":
				policy, r = "carry", VenueRoute{x.Base + "-" + y.Venue + "-" + x.Venue, c, a}
			case y.Kind == "perp":
				policy = "carry"
			}
			routes[policy] = append(routes[policy], r)
			venues[x.Venue], venues[y.Venue] = true, true
		}
	}
	out := []Opportunity{}
	for _, policy := range []string{"funding", "carry", "gap"} {
		b := NewVenueBook("scan", "replay", VenueSpec{Policy: policy, Notional: notional, HorizonHours: horizon, Step: 1e-6, MaxAgeMS: 60000, RateAgeMin: 30, SlipBps: 20, Initial: 0.2, Fees: fees}, time.Time{})
		b.Rates = f.Rates
		for v := range venues {
			for _, c := range []string{"USD", "USDT", "USDC", "EUR", "JPY", "KRW"} {
				b.credit(v, c, 1e15)
			}
		}
		for k, s := range f.Snaps {
			b.Prices[k] = s.mark()
		}
		for _, r := range routes[policy] {
			var o Opportunity
			var ok bool
			if policy != "gap" {
				o, ok = FundingEdge(b, f, r, f.Snaps[r.A].hourly(), f.Snaps[r.B].hourly())
			} else {
				o, ok = GapEdge(b, f, r, false)
			}
			if ok {
				out = append(out, o)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Net > out[j].Net })
	return out, nil
}

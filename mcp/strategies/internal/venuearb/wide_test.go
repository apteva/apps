package venuearb

import (
	"math"
	"testing"
	"time"
)

var wideNow = time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)

func wideRates() map[string]VenueRate {
	return map[string]VenueRate{"USD": {1, wideNow}, "USDT": {1, wideNow}, "KRW": {0.001, wideNow.Add(-5 * time.Hour)}}
}
func wideSpot(venue, quote string, bid, ask, size float64, coin WideCoin) WideCheck {
	return WideCheck{Market: WideMarket{Venue: venue, Kind: "spot", Coin: "ABC", Quote: quote, Symbol: "ABC", Bid: bid, Ask: ask},
		Snap: &VenueSnap{Bids: []VenueLevel{{bid, size}}, Asks: []VenueLevel{{ask, size}}, At: wideNow}, Coin: coin, QuoteCoin: net("", 1, 1, 1)}
}
func widePerp(venue string, px, rate, week float64) WideCheck {
	c := wideSpot(venue, "USDT", px, px*1.0001, 1e6, nil)
	c.Market.Kind, c.Market.Rate, c.Market.Hours = "perp", rate, 8
	if week != -1 {
		c.History = &WideHistory{Hourly: week / 8, Hours: 168}
	}
	return c
}
func net(addr string, in, out int, fee float64) WideCoin {
	return WideCoin{"ethereum": {Address: addr, In: in, Out: out, Fee: fee}}
}

func TestJudgeGap(t *testing.T) {
	const x, y = "0x1111111111111111111111111111111111111111", "0x2222222222222222222222222222222222222222"
	fees := map[string]float64{"a:spot": 10, "b:spot": 10}
	gap := WidePair{"gap", "ABC", "a", "b"}
	good := func() (WideCheck, WideCheck) {
		return wideSpot("a", "USDT", 0.999, 1, 1e5, net(x, 1, 1, 2)), wideSpot("b", "USDT", 1.02, 1.021, 1e5, net(x, 1, 1, 2))
	}
	judge := func(a, b WideCheck) WideOpportunity {
		return Judge(gap, a, b, wideRates(), fees, 1000, 168, wideNow)
	}
	a, b := good()
	o := judge(a, b)
	// Buy 1000.5 coins at 1, sell at 1.02, two 0.1% fees, two coins to withdraw and $1 to send proceeds back.
	if o.Grade != "good" || o.Identity != "same" || o.Transfer != "open" || math.Abs(o.NetUSD-(1000.5*0.02-2.02-2-1)) > 0.05 {
		t.Fatalf("%+v", o)
	}
	c, d := good()
	d.Snap.Bids[0][0] = 1.5
	d.Snap.Asks[0][0] = 1.51
	if o = judge(c, d); o.Grade != "check" {
		t.Errorf("a 50%% gap needs a human look: %+v", o)
	}
	b.Coin = net(x, -1, 1, 2)
	if o = judge(a, b); o.Grade != "blocked" || o.Transfer != "closed" {
		t.Errorf("closed deposits: %+v", o)
	}
	b.Coin = net(y, 1, 1, 2)
	if o = judge(a, b); o.Grade != "blocked" || o.Identity != "different" {
		t.Errorf("another token with the same name: %+v", o)
	}
	b.Coin = nil
	if o = judge(a, b); o.Grade != "check" || o.Transfer != "unknown" {
		t.Errorf("unpublished wallet state: %+v", o)
	}
	a, b = good()
	b.Snap.Bids[0][1] = 100
	if o = judge(a, b); o.Grade != "none" || math.Abs(o.Size-100) > 0.3 { // two coins of fee outweigh the gain on $100
		t.Errorf("thin book: %+v", o)
	}
	b.Snap.Bids[0][1] = 10
	if o = judge(a, b); o.Size > 11 || len(o.Reasons) == 0 {
		t.Errorf("a $10 book is not a trade: %+v", o)
	}
	a, _ = good()
	if o = judge(a, wideSpot("b", "USDT", 3, 3.01, 1e5, nil)); o.Grade != "blocked" || o.Identity != "doubtful" {
		t.Errorf("a 200%% gap without a contract match: %+v", o)
	}
	if o = judge(a, wideSpot("b", "KRW", 1020, 1021, 1e5, net(x, 1, 1, 0))); o.Grade != "blocked" {
		t.Errorf("stale currency: %+v", o)
	}
	if o = judge(a, WideCheck{}); o.Grade != "blocked" {
		t.Errorf("missing book: %+v", o)
	}
}

func TestJudgeFundingUsesTheLowerRate(t *testing.T) {
	fees := map[string]float64{"a:perp": 5, "b:perp": 5}
	pair := WidePair{"funding", "ABC", "a", "b"}
	judge := func(a, b WideCheck) WideOpportunity {
		return Judge(pair, a, b, wideRates(), fees, 1000, 168, wideNow)
	}
	// 0.1% per 8 h today over 21 payments is 210 bps; last week was a tenth.
	o := judge(widePerp("a", 1, 0, 0), widePerp("b", 1, 0.001, 0.0001))
	if math.Abs(o.RateNow-210) > 1e-6 || math.Abs(o.Gross-21) > 1e-6 || o.Grade != "none" {
		t.Errorf("a spike must not count: %+v", o)
	}
	if o = judge(widePerp("a", 1, 0, 0), widePerp("b", 1, 0.001, 0.001)); o.Grade != "good" || math.Abs(o.Net-(210-20-2)) > 0.1 {
		t.Errorf("%+v", o)
	}
	if o = judge(widePerp("a", 1, 0, 0), widePerp("b", 1, 0.001, -1)); o.Grade != "check" {
		t.Errorf("no history: %+v", o)
	}
	if o = judge(widePerp("a", 1, -0.004, -0.004), widePerp("b", 1, 0, 0)); o.Grade != "check" {
		t.Errorf("extreme funding is a warning: %+v", o)
	}
	// Paying 1% more for the long side costs 1%.
	if o = judge(widePerp("a", 1.01, 0, 0), widePerp("b", 1, 0.001, 0.001)); math.Abs(o.Net-(210-20-2-100)) > 1.5 {
		t.Errorf("%+v", o)
	}
	carry := Judge(WidePair{"carry", "ABC", "a", "b"}, wideSpot("a", "USDT", 1, 1.0001, 1e6, nil), widePerp("b", 1, 0.001, 0.001), wideRates(), map[string]float64{"a:spot": 10, "b:perp": 5}, 1000, 168, wideNow)
	if carry.Grade != "good" || math.Abs(carry.Net-(210-30-2)) > 0.1 {
		t.Errorf("%+v", carry)
	}
	if o := Judge(WidePair{"carry", "ABC", "a", "b"}, wideSpot("mexc", "USDT", 1, 1.0001, 1e6, nil), widePerp("mexc", 1, 0.001, 0.001), wideRates(), map[string]float64{"mexc:spot": 5, "mexc:perp": 4}, 1000, 168, wideNow); len(o.Paper) != 2 || o.Paper[0] != "mexc:spot:ABC-USDT" {
		t.Errorf("one exchange can do both sides: %+v", o)
	}
}

func TestMovingPicksTheCheapestOpenNetwork(t *testing.T) {
	a := WideCoin{"ethereum": {Out: 1, Fee: 5}, "solana": {Out: 1, Fee: 0.1}, "base": {Out: -1, Fee: 0}}
	b := WideCoin{"ethereum": {In: 1}, "solana": {In: 1}, "base": {In: 1}}
	if s, n, f := Moving(a, b); s != "open" || n != "solana" || f != 0.1 {
		t.Error(s, n, f)
	}
	if s, _, _ := Moving(WideCoin{"*": {Out: -1}}, nil); s != "closed" {
		t.Error("one closed end is enough", s)
	}
	if s, _, f := Moving(WideCoin{"*": {Out: 1, Fee: 3}}, b); s != "open" || f != 3 {
		t.Error(s, f)
	}
	if s, _, _ := Moving(WideCoin{"tron": {Out: 1}}, b); s != "unknown" {
		t.Error("no shared network", s)
	}
}

func TestCandidates(t *testing.T) {
	m := func(v, k string, bid, ask, rate float64) WideMarket {
		return WideMarket{Venue: v, Kind: k, Coin: "ABC", Quote: "USDT", Symbol: "ABC", Bid: bid, Ask: ask, Rate: rate, Hours: 8}
	}
	s := &WideSweep{Rates: wideRates(), Markets: []WideMarket{m("a", "spot", 1, 1.001, 0), m("b", "spot", 1.05, 1.051, 0), m("junk", "spot", 40, 41, 0),
		m("a", "perp", 1, 1.001, -0.001), m("b", "perp", 1, 1.001, 0.001)}}
	none := func(WidePair) bool { return false }
	got := map[string]bool{}
	pairs := Candidates(s, nil, 168, none, 40)
	for _, p := range pairs {
		got[p.Type+p.A[:1]+p.B[:1]] = true
	}
	if !got["gapab"] || !got["fundingab"] || !got["carryab"] || got["gapaj"] || got["gapba"] {
		t.Fatalf("%+v", pairs)
	}
	for _, p := range Candidates(s, nil, 168, func(p WidePair) bool { return p.Type == "gap" }, 40) {
		if p.Type == "gap" {
			t.Fatal("skipped pair came back")
		}
	}
}

func TestReturnRoute(t *testing.T) {
	a := wideSpot("gate", "USDT", 1, 1, 1e5, net("abc", 1, 1, 1))
	b := wideSpot("kucoin", "USDT", 1.04, 1.04, 1e5, net("abc", 1, 1, 1))
	a.QuoteCoin = net("q", 1, -1, 100)
	b.QuoteCoin = net("q", -1, 1, 2)
	if l, e := GapReturn(a, b, 1); e != nil || l.FeeFlat != 2 || l.Minutes != 20 || l.From != "kucoin" || l.To != "gate" {
		t.Fatalf("%+v %v", l, e)
	}
	blocked := func() {
		t.Helper()
		o := Judge(WidePair{"gap", "ABC", "a", "b"}, a, b, wideRates(), nil, 1000, 168, wideNow)
		if o.Grade != "blocked" || o.NetUSD != 0 || len(o.Reasons) == 0 {
			t.Fatalf("%+v", o)
		}
	}
	b.Market.Quote = "USD"
	blocked()
	b.Market.Quote = "USDT"
	for _, book := range []WideCoin{nil, net("q", 1, 0, 1), net("q", 1, -1, 1), net("q", 1, 1, 0), net("other", 1, 1, 1), {"*": {Out: 1, Fee: 1}}} {
		b.QuoteCoin = book
		blocked()
	}
}

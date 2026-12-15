package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func demoHedge() hedgeSpec {
	return hedgeSpec{Capital: 10000, Gross: 1, Policy: "funding", Days: 1, Groups: []hedgeGroup{{"base", .000001, true, []hedgeLeg{{"BTCUSDT", "spot", 1, 1}, {"BTCUSDT", "perp", -1, 1}}}}}
}
func sampleHedge(at time.Time, price float64) hedgeFrame {
	return hedgeFrame{nil, at, map[string]float64{"spot:BTCUSDT": price, "perp:BTCUSDT": price}, map[string][]hedgeRate{"perp:BTCUSDT": {{at, .001, price, false}}}}
}
func TestHedgeMatchedFundingAndMargin(t *testing.T) {
	s := demoHedge()
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b := newHedge("paper", s, start)
	for i, price := range []float64{50000, 50000, 60000} {
		f := sampleHedge(start.Add(time.Duration(i)*hedgeInterval), price)
		e, err := b.step(f, hedgeScores(s, []hedgeFrame{f}), false)
		if err != nil || i == 0 && len(e.Fills) != 0 || i == 1 && len(e.Fills) != 2 {
			t.Fatal(i, e, err)
		}
	}
	if math.Abs(b.PricePnL) > 1e-8 || b.Equity != 10006 || b.Payments != 1 || math.Abs(b.Margin-1200) > 1e-8 || math.Abs(b.Free-2806) > 1e-8 || b.Delta["base"] != 0 {
		t.Fatal(b)
	}
	if _, err := b.step(sampleHedge(b.Last, 60000), nil, false); err == nil {
		t.Fatal("duplicate observation")
	}
	bad := sampleHedge(b.Last.Add(hedgeInterval), 60000)
	delete(bad.Marks, "perp:BTCUSDT")
	if _, err := b.step(bad, nil, false); err == nil || b.Equity != 10006 {
		t.Fatal("partial mark")
	}
	b.Pending = map[string]float64{"spot:BTCUSDT": .1}
	if e, err := b.step(sampleHedge(b.Last.Add(hedgeInterval), 60000), nil, false); err != nil || b.Rejections != 1 || len(e.Fills) > 0 {
		t.Fatal(e, err)
	}
	if e, err := b.step(sampleHedge(b.Last.Add(hedgeInterval), 100000), nil, false); err != nil || b.Status != "liquidated" || len(e.Fills) != 2 || len(b.Qty) > 0 {
		t.Fatal(e, err)
	}
}
func TestHedgeAtomicRevisionAndScope(t *testing.T) {
	db := newTestCtx(t).AppDB()
	s := demoHedge()
	s.Fee = 6
	s.Slip = 4
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b := newHedge("x", s, t0)
	b.Mode = "forward"
	if e := saveHedge(db, "a", b, nil); e != nil {
		t.Fatal(e)
	}
	stale := *b
	if _, e := readHedge(db, "b", "x"); e == nil {
		t.Fatal("leaked project")
	}
	if _, e := hedgeAction(db, "a", map[string]any{"action": "publish", "book": "x"}, false); e == nil {
		t.Fatal("fake report")
	}
	var fs []hedgeFrame
	for i := -5; i < 2; i++ {
		fs = append(fs, sampleHedge(t0.Add(time.Duration(i)*hedgeInterval), 50000))
	}
	ev, err := b.advance(fs, t0)
	if err != nil || b.Equity != 9990 {
		t.Fatal(b, err)
	}
	if err = saveHedge(db, "a", b, ev); err != nil {
		t.Fatal(err)
	}
	if saveHedge(db, "a", &stale, nil) == nil {
		t.Fatal("stale book committed")
	}
	q, err := hedgeAction(db, "a", map[string]any{"action": "pause", "book": "x"}, false)
	if err != nil {
		t.Fatal(err)
	}
	b = q.(*hedgeBook)
	b.CloseAfter = b.Last.Add(time.Minute) // simulated pause just after observation
	if b.Status != "closing" {
		t.Fatal(b)
	}
	fs = append(fs, sampleHedge(t0.Add(2*hedgeInterval), 50000))
	ev, err = b.advance(fs[2:], t0.Add(2*hedgeInterval))
	if err != nil || b.Status != "paused" || len(b.Qty) > 0 || b.Equity != 9985 {
		t.Fatal(b, err)
	}
	if err = saveHedge(db, "a", b, ev); err != nil {
		t.Fatal(err)
	}
	if err = saveHedge(db, "a", b, ev); err == nil {
		t.Fatal("duplicate settlement")
	}
}
func TestPublicHedgeFeed(t *testing.T) {
	t0 := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	duplicate := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fundingRate" {
			records := []publicRate{{"BTCUSDT", t0.UnixMilli() + 2, "0.0001", ""}}
			if duplicate {
				records = append(records, records[0])
			}
			json.NewEncoder(w).Encode(records)
		} else {
			fmt.Fprintf(w, `[[%d,"1","2","1","1.1","12",%d]]`, t0.Add(-hedgeInterval).UnixMilli(), t0.UnixMilli()-1)
		}
	}))
	defer srv.Close()
	h := hedgeFeed{srv.URL, srv.URL, srv.Client()}
	f, err := h.load(context.Background(), demoHedge(), t0, t0)
	if err != nil || f[0].Funding["perp:BTCUSDT"][0].Mark != 1.1 {
		t.Fatal(f, err)
	}
	duplicate = true
	if _, err = h.load(context.Background(), demoHedge(), t0, t0); err == nil {
		t.Fatal("duplicate funding accepted")
	}
}
func TestHistoricalPublicHedge(t *testing.T) {
	if os.Getenv("TEST_HEDGE_MARKET") != "1" {
		t.Skip("requires Binance public market history")
	}
	s := demoHedge()
	s.Days = 14
	s.Band = 500
	s.Fee = 6
	s.Slip = 4
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	first := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	b := newHedge("history", s, first)
	b.Mode = "history"
	b.End = end
	frames, e := publicHedgeFeed().load(context.Background(), s, first.Add(-14*24*time.Hour+hedgeInterval), end)
	if e != nil {
		t.Fatal(e)
	}
	events, e := b.advance(frames, first)
	if e != nil || b.Status != "completed" || b.Payments == 0 || math.Abs(b.Equity-s.Capital-b.PricePnL-b.Funding+b.Fees+b.Slippage) > 1e-6 {
		t.Fatal(e, b)
	}
	t.Log(len(events), b.Equity, b.DD, b.Funding, b.PricePnL, b.Fees+b.Slippage, b.Payments, b.Rebalances, b.Proxy)
}

func TestHedgeGenericRatiosAndFundingReversal(t *testing.T) {
	s := demoHedge()
	s.Groups[0].Legs[1].Multiplier = .01
	s.Groups = append(s.Groups, hedgeGroup{"ETH", .0001, true, []hedgeLeg{{"ETHUSDT", "spot", 1, 1}, {"ETHUSDT", "perp", -1, 1}}})
	s.Top = 1
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	b := newHedge("rotate", s, time.Now())
	b.Marks = map[string]float64{"spot:BTCUSDT": 50000, "perp:BTCUSDT": 50000, "spot:ETHUSDT": 2500, "perp:ETHUSDT": 2500}
	e := hedgeEvent{}
	b.execute(b.plan(map[string]float64{"base": 10, "ETH": 1}), &e, false)
	if len(e.Fills) != 2 || math.Abs(b.Qty["perp:BTCUSDT"]+10) > 1e-8 {
		t.Fatal(b.Qty)
	}
	b.execute(b.plan(map[string]float64{"base": -1, "ETH": 10}), &e, false)
	if len(e.Fills) != 4 || b.Qty["spot:BTCUSDT"] != 0 || b.Qty["perp:ETHUSDT"] != -2 {
		t.Fatal(e.Fills)
	}
	b.execute(b.plan(map[string]float64{"base": -1, "ETH": -10}), &e, false)
	if len(e.Fills) != 2 || len(b.Qty) != 0 {
		t.Fatal(e)
	}
	s.Groups[1].Legs[1].Ratio = -2
	if s.validate() == nil {
		t.Fatal("unbalanced neutral setup accepted")
	}
}

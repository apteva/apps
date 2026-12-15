package ruleengine

import (
	"math"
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
		e, err := b.step(f, false)
		b.Pending, err = b.plan(hedgeScores(s, []hedgeFrame{f}))
		if err != nil || i == 0 && len(e.Fills) != 0 || i == 1 && len(e.Fills) != 2 {
			t.Fatal(i, e, err)
		}
	}
	if math.Abs(b.PricePnL) > 1e-8 || b.Equity != 10006 || b.Payments != 1 || math.Abs(b.Margin-1200) > 1e-8 || math.Abs(b.Free-2806) > 1e-8 || b.Delta["base"] != 0 {
		t.Fatal(b)
	}
	if _, err := b.step(sampleHedge(b.Last, 60000), false); err == nil {
		t.Fatal("duplicate observation")
	}
	bad := sampleHedge(b.Last.Add(hedgeInterval), 60000)
	delete(bad.Marks, "perp:BTCUSDT")
	if _, err := b.step(bad, false); err == nil || b.Equity != 10006 {
		t.Fatal("partial mark")
	}
	b.Pending = map[string]float64{"spot:BTCUSDT": .1}
	if e, err := b.step(sampleHedge(b.Last.Add(hedgeInterval), 60000), false); err != nil || b.Rejections != 1 || len(e.Fills) > 0 {
		t.Fatal(e, err)
	}
	if e, err := b.step(sampleHedge(b.Last.Add(hedgeInterval), 100000), false); err != nil || b.Status != "liquidated" || len(e.Fills) != 2 || len(b.Qty) > 0 {
		t.Fatal(e, err)
	}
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
	b.execute(mustTargets(t, b, map[string]float64{"base": 10, "ETH": 1}), &e, false)
	if len(e.Fills) != 2 || math.Abs(b.Qty["perp:BTCUSDT"]+10) > 1e-8 {
		t.Fatal(b.Qty)
	}
	b.execute(mustTargets(t, b, map[string]float64{"base": -1, "ETH": 10}), &e, false)
	if len(e.Fills) != 4 || b.Qty["spot:BTCUSDT"] != 0 || b.Qty["perp:ETHUSDT"] != -2 {
		t.Fatal(e.Fills)
	}
	b.execute(mustTargets(t, b, map[string]float64{"base": -1, "ETH": -10}), &e, false)
	if len(e.Fills) != 2 || len(b.Qty) != 0 {
		t.Fatal(e)
	}
	s.Groups[1].Legs[1].Ratio = -2
	if s.validate() == nil {
		t.Fatal("unbalanced neutral setup accepted")
	}
}

func mustTargets(t *testing.T, b *hedgeBook, scores map[string]float64) map[string]float64 {
	t.Helper()
	q, e := b.plan(scores)
	if e != nil {
		t.Fatal(e)
	}
	return q
}

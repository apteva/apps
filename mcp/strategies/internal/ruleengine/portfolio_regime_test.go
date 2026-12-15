package ruleengine

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func regimeLimit(x float64) *float64 { return &x }

func TestRegimeChecks(t *testing.T) {
	for _, bad := range []regimeConfig{
		{Days: 1, MaxBreadth: regimeLimit(20)},
		{Days: 2, MaxReturn: regimeLimit(0), Benchmark: "UNKNOWNUSDT"},
		{Days: 2, MinBreadth: regimeLimit(20), MaxBreadth: regimeLimit(10)},
		{Days: 2, MinBreadth: regimeLimit(20), MinMarkets: 3},
		{Days: 2, MaxBreadth: regimeLimit(50), Off: 1},
		{Days: 2},
	} {
		s := rankSpec(2)
		s.Regime = &bad
		if s.validate() == nil {
			t.Fatal(bad)
		}
	}
}

func TestRegimeMeasurements(t *testing.T) {
	s := rankSpec(2)
	s.Regime = &regimeConfig{Days: 2, Benchmark: "asset0usdt", MaxVol: regimeLimit(5), MinBreadth: regimeLimit(50), Off: .25, MinMarkets: 2}
	if e := s.validate(); e != nil {
		t.Fatal(e)
	}
	b := newHedge("regime", s, time.Now())
	a, c := s.Groups[0].Legs[0].key(), s.Groups[1].Legs[0].key()
	fs := make([]hedgeFrame, 13)
	for i := range fs {
		fs[i].Marks = map[string]float64{a: 100, c: 100}
	}
	fs[6].Marks[a] = 110
	fs[12].Marks[a] = 110
	xs := []crossAsset{{key: a}, {key: c}}
	ev := hedgeEvent{}
	if !b.observeRegime(fs, &ev, xs) || b.scale() != .25 || math.Abs(*ev.Regime.Vol-math.Sqrt(50)) > 1e-8 || *ev.Regime.Breadth != 50 || ev.Regime.Markets != 2 {
		t.Fatal(ev.Regime)
	}
	if b.observeRegime(fs, &ev, xs) {
		t.Fatal("spurious transition")
	}
	if !b.observeRegime(fs, &ev, xs[:1]) || b.scale() != 0 {
		t.Fatal("insufficient coverage must stay flat")
	}
	delete(fs[5].Marks, a)
	b.observeRegime(fs, &ev, xs)
	if b.scale() != 0 || ev.Regime.Return != nil {
		t.Fatal("missing benchmark")
	}
}
func TestRegimeOffCycleAndResume(t *testing.T) {
	s := rankSpec(2)
	s.Cross.Every = 7
	s.Regime = &regimeConfig{Days: 2, Benchmark: "ASSET0USDT", MinReturn: regimeLimit(0)}
	if e := s.validate(); e != nil {
		t.Fatal(e)
	}
	a, c := s.Groups[0].Legs[0].key(), s.Groups[1].Legs[0].key()
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	var fs []hedgeFrame
	for i := 1 - s.window(); i <= 13; i++ {
		px := 100.
		if i >= 6 && i < 12 {
			px = 90
		}
		fs = append(fs, hedgeFrame{At: start.Add(time.Duration(i) * hedgeInterval), Marks: map[string]float64{a: px, c: 100}, Quote: map[string]float64{a: 2e6, c: 2e6}})
	}
	b := newHedge("rank", s, start)
	b.Mode = "forward"
	ev, err := b.advance(fs[:s.window()+6], start)
	if err != nil || len(ev[0].Fills) != 0 || len(ev[1].Fills) != 2 || ev[6].Regime.Scale != 0 || len(ev[6].Fills) != 0 || len(b.Qty) != 2 {
		t.Fatal(err, b)
	}
	data, _ := json.Marshal(b)
	var saved hedgeBook
	if err = json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	ev, err = saved.advance(fs[7:], start.Add(7*hedgeInterval))
	if err != nil || len(ev[0].Fills) != 2 || len(ev[5].Fills) != 0 || len(ev[6].Fills) != 2 || saved.Trades != 2 || saved.scale() != 1 {
		t.Fatal(err, saved)
	}
}
func TestRegimePairedBook(t *testing.T) {
	s := demoHedge()
	s.Regime = &regimeConfig{Days: 3, Benchmark: "BTCUSDT", MaxReturn: regimeLimit(0), Off: .5}
	if e := s.validate(); e != nil {
		t.Fatal(e)
	}
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	b := newHedge("matched", s, start)
	var fs []hedgeFrame
	for i := 1 - s.window(); i <= 1; i++ {
		px := 100.
		if i < 0 {
			px = 90
		}
		fs = append(fs, sampleHedge(start.Add(time.Duration(i)*hedgeInterval), px))
	}
	ev, err := b.advance(fs, start)
	if err != nil || len(ev) != 2 || b.Exposure != 5000 || math.Abs(b.Scores["base"]-60) > 1e-9 || b.Delta["base"] != 0 {
		t.Fatal(err, b)
	}
}

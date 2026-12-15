package ruleengine

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func demoMix() hedgeSpec {
	s := rankSpec(2)
	s.Cross.Funding = 0
	s.Fee = 10
	s.Allocation = &allocationConfig{Method: "inverse_vol", Window: 5, Cap: .75, Sleeves: []sleeveSpec{
		{Name: "up", Budget: 1, Momentum: 1, Days: 2, Direction: "trend"},
		{Name: "down", Budget: 1, Momentum: -1, Days: 2, Direction: "reversal"},
	}}
	return s
}

func TestAllocationValidation(t *testing.T) {
	for _, change := range []func(*hedgeSpec){
		func(s *hedgeSpec) { s.Allocation.Cap = .4 },
		func(s *hedgeSpec) { s.Allocation.Sleeves[1].Name = "up" },
		func(s *hedgeSpec) { s.Allocation.Window = 1 },
		func(s *hedgeSpec) { s.Allocation.Sleeves[1].Budget = -1 },
		func(s *hedgeSpec) { s.Allocation.Sleeves[0].Days = 0 },
		func(s *hedgeSpec) { s.Allocation.Sleeves[0].Direction = "reverse" },
		func(s *hedgeSpec) { s.Allocation.Target = math.NaN() },
		func(s *hedgeSpec) { s.Cross.Momentum = 1 },
		func(s *hedgeSpec) { s.Band = 100 },
		func(s *hedgeSpec) { s.Policy = "static" },
	} {
		s := demoMix()
		change(&s)
		if s.validate() == nil {
			t.Fatal("unsafe or ambiguous allocation accepted")
		}
	}
}
func TestAllocationRisk(t *testing.T) {
	a := demoMix().Allocation
	t0 := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	x := []sleeveTrack{{Returns: []float64{.01, -.01, .01, -.01, 0}}, {Returns: []float64{.04, -.04, .04, -.04, 0}}}
	d := a.decide(t0, x)
	if d.Shares[0].Weight != .75 || d.Shares[1].Weight != .25 || d.Scale != 1 {
		t.Fatal(d)
	}
	a.Target = 10
	d = a.decide(t0, x)
	if math.Abs(d.Vol*d.Scale-10) > 1e-10 || d.Scale >= 1 {
		t.Fatal(d)
	}
	x[1].Returns = []float64{-.01, .01, -.01, .01, 0}
	d = a.decide(t0, x)
	if d.Vol > 1e-9 || d.Scale != 1 {
		t.Fatal("correlation lost", d)
	}
	a.Floor = regimeLimit(0)
	d = a.decide(t0, x)
	if d.Shares[0].Weight != 0 || d.Shares[1].Weight != 0 {
		t.Fatal("excluded strategies retained")
	}
	x[0].Returns[4] = .1
	d = a.decide(t0, x)
	if d.Shares[0].Weight != .75 || d.Shares[1].Weight != 0 {
		t.Fatal("unallocated budget was redistributed above cap")
	}
	x[0].Returns = x[0].Returns[:4]
	x[1].Returns = x[1].Returns[:4]
	d = a.decide(t0, x)
	if d.Shares[0].Weight != .5 || d.Scale != 1 {
		t.Fatal("risk window used prematurely")
	}
}
func mixHistory(s hedgeSpec, t0 time.Time, n int) []hedgeFrame {
	var fs []hedgeFrame
	for i := 1 - s.window(); i < n; i++ {
		f := hedgeFrame{At: t0.Add(time.Duration(i) * hedgeInterval), Marks: map[string]float64{}, Quote: map[string]float64{}}
		for j, g := range s.Groups {
			k := g.Legs[0].key()
			f.Marks[k] = 200 + float64(i)*float64(1-2*j)
			f.Quote[k] = 4e6
		}
		fs = append(fs, f)
	}
	return fs
}
func TestAllocationNettingAndRestart(t *testing.T) {
	s := demoMix()
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	fs := mixHistory(s, start, 50)
	run := func(s hedgeSpec) *hedgeBook { b := newHedge("paper", s, start); b.Mode = "forward"; return b }
	b := run(s)
	ev, err := b.advance(fs[:s.window()+1], start)
	if err != nil || len(ev) != 2 || b.Fills != 0 || b.Fees != 0 || b.Tracks[0].Equity >= 10000 || len(b.Tracks[1].Qty) != 2 {
		t.Fatal(err, b)
	}
	// Identical opposing targets cancel without charging the combined account.
	s.Allocation.Sleeves[0].Budget = 3
	b = run(s)
	ev, err = b.advance(fs[:s.window()], start)
	if err != nil || b.Fills != 0 || ev[0].Decision.NetGross != .5 || ev[0].Decision.Observations != 0 {
		t.Fatal(err, b)
	}
	blob, _ := json.Marshal(b)
	var resumed hedgeBook
	if err = json.Unmarshal(blob, &resumed); err != nil {
		t.Fatal(err)
	}
	ev, err = resumed.advance(fs[1:], start.Add(hedgeInterval))
	if err != nil || len(ev[0].Fills) != 2 || math.Abs(ev[0].Equity-9995) > .001 || resumed.Decision.Observations != 5 {
		t.Fatal(err, &resumed)
	}
	single := run(s)
	_, err = single.advance(fs, start)
	if err != nil || single.Hash != resumed.Hash || single.Equity != resumed.Equity {
		t.Fatal("restart changed history", err)
	}
}

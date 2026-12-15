package ruleengine

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func rotationFixture(t *testing.T) (hedgeSpec, []hedgeFrame, time.Time) {
	t.Helper()
	s := rankSpec(3)
	s.Cross.Funding = 0
	s.Cross.Rotation = &rotationConfig{VolumeWeight: 1, Fast: 1, Slow: 3, Average: 2, Switch: 1, Benchmark: s.Groups[1].Name, Above: 80, Below: 30, Bars: 3, Jump: 20}
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	var frames []hedgeFrame
	for i := 1 - s.window(); i <= 8; i++ {
		f := hedgeFrame{At: start.Add(time.Duration(i) * hedgeInterval), Marks: map[string]float64{}, Quote: map[string]float64{}}
		for j, g := range s.Groups {
			k := g.Legs[0].key()
			f.Marks[k] = 10
			f.Quote[k] = 3e6
			if i > -12 {
				f.Quote[k] += float64(1-j) * 1e6
			}
			if j == 1 && i >= 0 {
				f.Marks[k] = 11
			}
			if j == 2 && i >= 2 {
				f.Marks[k] = 13
			}
		}
		frames = append(frames, f)
	}
	return s, frames, start
}

func TestRotationWarmupAndProtection(t *testing.T) {
	s, fs, start := rotationFixture(t)
	end := s.window()
	a, z := s.Groups[0].Legs[0].key(), s.Groups[2].Legs[0].key()
	for _, mode := range []string{"history", "forward"} {
		b := newHedge("paper", s, start)
		b.Mode = mode
		ev, err := b.advance(fs[:end+2], start)
		if err != nil {
			t.Fatal(err)
		}
		if len(ev[0].Fills) != 0 || len(ev[1].Fills) != 2 || len(ev[2].Fills) != 0 || !ev[2].Guards[z] {
			t.Fatalf("guard or fills: %+v", ev)
		}
		if math.Abs(b.Qty[a]-550) > 1e-5 || math.Abs(b.Qty[z]+450) > 1e-5 || b.Rotation.Eligible != 3 {
			t.Fatalf("incorrect averaged targets: %v", b.Qty)
		}
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		var restored hedgeBook
		if err = json.Unmarshal(raw, &restored); err != nil {
			t.Fatal(err)
		}
		ev, err = restored.advance(fs[3:end+3], start.Add(3*hedgeInterval))
		if err != nil || len(ev[0].Fills) != 1 || restored.Qty[z] != 0 || restored.Qty[a] != b.Qty[a] || restored.Trades != 1 {
			t.Fatalf("restart guard: %+v %v", ev, err)
		}
	}
}
func TestRotationConstraints(t *testing.T) {
	s, fs, start := rotationFixture(t)
	r := s.Cross.Rotation
	r.Limit = 2
	r.Risk = 3
	r.Target = 5
	r.Average = 1
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	b := newHedge("test", s, start)
	f := fs[6 : s.window()+6]
	ev, err := b.advance(f, start)
	if err != nil || len(b.Ranks) != 2 || b.Rotation.Reduced != 1 || b.Rotation.Short >= .2 || b.Rotation.Short <= 0 {
		t.Fatal(err, ev, b.Rotation)
	}
	if _, ok := b.Ranks[s.Groups[2].Name]; ok {
		t.Fatal("illiquid asset in ranks")
	}
	delete(f[len(f)-1].Marks, "perp:"+r.Benchmark)
	b = newHedge("missing", s, start)
	if _, err = b.advance(f, start); err != nil || len(b.Weights) != 0 {
		t.Fatal("missing benchmark must go flat", err)
	}
}
func TestRotationInvalid(t *testing.T) {
	for _, fn := range []func(*rotationConfig){
		func(r *rotationConfig) { r.Switch = -1 }, func(r *rotationConfig) { r.Slow = r.Fast }, func(r *rotationConfig) { r.Benchmark = "XUSDT" },
		func(r *rotationConfig) { r.Above = 101 }, func(r *rotationConfig) { r.Risk = 1 }, func(r *rotationConfig) { r.Bars = 0 },
		func(r *rotationConfig) { r.Limit = 1 }, func(r *rotationConfig) { r.Average = 31 }, func(r *rotationConfig) { r.Liquidity = -2 },
	} {
		s, _, _ := rotationFixture(t)
		fn(s.Cross.Rotation)
		if s.validate() == nil {
			t.Fatalf("accepted %+v", s.Cross.Rotation)
		}
	}
}

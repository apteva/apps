package main

import (
	"errors"
	"math"
	"strings"
	"time"
)

// All thresholds are percentages. Nil disables a bound and zero is a valid bound.
type regimeConfig struct {
	Days       int      `json:"days"`
	Benchmark  string   `json:"benchmark,omitempty"`
	MinReturn  *float64 `json:"min_return_pct,omitempty"`
	MaxReturn  *float64 `json:"max_return_pct,omitempty"`
	MaxVol     *float64 `json:"max_daily_vol_pct,omitempty"`
	MinBreadth *float64 `json:"min_breadth_pct,omitempty"`
	MaxBreadth *float64 `json:"max_breadth_pct,omitempty"`
	MinMarkets int      `json:"min_markets,omitempty"`
	Off        float64  `json:"off_scale"`
}
type regimeState struct {
	Changed bool      `json:"changed,omitempty"`
	At      time.Time `json:"at"`
	Scale   float64   `json:"scale"`
	Reason  string    `json:"reason"`
	Return  *float64  `json:"return_pct,omitempty"`
	Vol     *float64  `json:"daily_vol_pct,omitempty"`
	Breadth *float64  `json:"breadth_pct,omitempty"`
	Markets int       `json:"markets,omitempty"`
}

func (r regimeConfig) usesBreadth() bool { return r.MinBreadth != nil || r.MaxBreadth != nil }
func (r regimeConfig) usesBenchmark() bool {
	return r.MinReturn != nil || r.MaxReturn != nil || r.MaxVol != nil
}
func (s hedgeSpec) checkRegime() error {
	r := s.Regime
	if r == nil {
		return nil
	}
	if r.Days < 2 || r.Days > 120 || !finite(r.Off) || r.Off < 0 || r.Off >= 1 || !r.usesBenchmark() && !r.usesBreadth() {
		return errors.New("regime needs 2–120 days, a threshold and off_scale in [0,1)")
	}
	valid := func(lo, hi *float64, min, max float64) bool {
		for _, v := range []*float64{lo, hi} {
			if v != nil && (!finite(*v) || *v < min || *v > max) {
				return false
			}
		}
		return lo == nil || hi == nil || *lo <= *hi
	}
	if !valid(r.MinReturn, r.MaxReturn, -100, 1e6) || !valid(r.MinBreadth, r.MaxBreadth, 0, 100) || !valid(nil, r.MaxVol, 0, 1e6) {
		return errors.New("invalid or reversed regime bounds")
	}
	r.Benchmark = strings.ToUpper(strings.TrimSpace(r.Benchmark))
	perps := map[string]bool{}
	for _, g := range s.Groups {
		for _, l := range g.Legs {
			if l.Kind == "perp" {
				perps[l.Symbol] = true
			}
		}
	}
	if (r.usesBenchmark() || r.Benchmark != "") && !perps[r.Benchmark] {
		return errors.New("choose a benchmark perpetual from this book")
	}
	if r.usesBreadth() && r.MinMarkets == 0 {
		r.MinMarkets = 1
	}
	if r.MinMarkets < 0 || r.MinMarkets > len(perps) || !r.usesBreadth() && r.MinMarkets != 0 {
		return errors.New("invalid minimum breadth market count")
	}
	return nil
}
func (s hedgeSpec) window() int {
	w := s.signalWindow()
	if s.Cross != nil && s.Cross.Rotation != nil {
		r := s.Cross.Rotation
		w = max(max(w, 1+6*r.Switch)+6*(max(1, r.Average)-1), r.Bars+1)
	}
	if s.Regime != nil {
		w = max(w, s.Regime.Days*6+1)
	}
	return w
}
func (b *hedgeBook) scale() float64 {
	if b.Regime == nil {
		return 1
	}
	return b.Regime.Scale
}
func (b *hedgeBook) observeRegime(fs []hedgeFrame, e *hedgeEvent, eligible []crossAsset) bool {
	r := b.Spec.Regime
	if r == nil {
		return false
	}
	prior := b.scale()
	state := &regimeState{At: b.Last, Scale: 1, Reason: "within limits"}
	b.Regime = state
	e.Regime = state
	fs = fs[len(fs)-r.Days*6-1:]
	last := len(fs) - 1
	fail := func(reason string) {
		if state.Scale == 1 {
			state.Scale = r.Off
			state.Reason = reason
		}
	}
	outside := func(x float64, lo, hi *float64) bool { return lo != nil && x < *lo || hi != nil && x > *hi }
	complete := func(k string) bool {
		for _, f := range fs {
			if p := f.Marks[k]; p <= 0 || !finite(p) {
				return false
			}
		}
		return true
	}
	change := func(k string) float64 { return 100 * (fs[last].Marks[k]/fs[0].Marks[k] - 1) }
	if r.usesBenchmark() {
		k := "perp:" + r.Benchmark
		if !complete(k) {
			state.Scale = 0
			state.Reason = "benchmark unavailable"
		} else {
			ret := change(k)
			state.Return = &ret
			var sum, sq float64
			for i := 6; i <= last; i += 6 {
				v := 100 * (fs[i].Marks[k]/fs[i-6].Marks[k] - 1)
				sum += v
				sq += v * v
			}
			n := float64(r.Days)
			vol := math.Sqrt(max(0, (sq-sum*sum/n)/(n-1)))
			state.Vol = &vol
			if outside(ret, r.MinReturn, r.MaxReturn) {
				fail("benchmark return outside limits")
			}
			if outside(vol, nil, r.MaxVol) {
				fail("daily volatility above limit")
			}
		}
	}
	if r.usesBreadth() {
		up := 0
		count := func(k string) {
			if complete(k) {
				state.Markets++
				if change(k) > 0 {
					up++
				}
			}
		}
		if b.Spec.Cross != nil {
			for _, x := range eligible {
				count(x.key)
			}
		} else {
			for _, g := range b.Spec.Groups {
				for _, l := range g.Legs {
					if l.Kind == "perp" {
						count(l.key())
					}
				}
			}
		}
		if state.Markets < r.MinMarkets {
			state.Scale = 0
			state.Reason = "insufficient breadth coverage"
		} else {
			pct := 100 * float64(up) / float64(state.Markets)
			state.Breadth = &pct
			if outside(pct, r.MinBreadth, r.MaxBreadth) {
				fail("market breadth outside limits")
			}
		}
	}
	state.Changed = prior != state.Scale
	return state.Changed
}

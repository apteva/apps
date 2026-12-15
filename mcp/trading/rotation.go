package main

import (
	"errors"
	"math"
	"sort"
	"strings"
	"time"
)

// Optional extensions to a ranked book. All windows use completed observations.
type rotationConfig struct {
	VolumeWeight float64 `json:"volume_weight"`
	Fast         int     `json:"volume_days"`
	Slow         int     `json:"base_days"`
	Liquidity    int     `json:"liquidity_days"`
	Limit        int     `json:"max_markets"`
	Average      int     `json:"average_days"`
	Benchmark    string  `json:"benchmark,omitempty"`
	Switch       int     `json:"switch_days"`
	Threshold    float64 `json:"switch_pct"`
	Above        float64 `json:"above_long_pct"`
	Below        float64 `json:"below_long_pct"`
	Risk         int     `json:"risk_days"`
	Target       float64 `json:"target_vol_pct"`
	Bars         int     `json:"squeeze_bars"`
	Jump         float64 `json:"squeeze_pct"`
}

type rotationDecision struct {
	At       time.Time `json:"at"`
	Eligible int       `json:"eligible"`
	Return   *float64  `json:"benchmark_pct,omitempty"`
	Long     float64   `json:"target_long"`
	Short    float64   `json:"target_short"`
	Reduced  int       `json:"vol_reductions"`
}

func (s hedgeSpec) checkRotation() error {
	c := s.Cross
	r := c.Rotation
	if r == nil {
		return nil
	}
	if s.Allocation != nil {
		return errors.New("rotation settings require a single ranked strategy")
	}
	if r.Average == 0 {
		r.Average = 1
	}
	if r.Liquidity == 0 {
		r.Liquidity = 7
	}
	if r.Average < 1 || r.Average > 30 || r.Liquidity < 1 || r.Liquidity > 90 || r.Limit < 0 || r.Limit > len(s.Groups) || r.Limit != 0 && r.Limit < c.Long+c.Short {
		return errors.New("use 1–30 averaging days, 1–90 liquidity days and enough markets for both sides")
	}
	if !finite(r.VolumeWeight) || math.Abs(r.VolumeWeight)+math.Abs(c.Funding)+math.Abs(c.Momentum) > 100 || (r.Fast != 0 || r.Slow != 0 || r.VolumeWeight != 0) && (r.Fast < 1 || r.Slow <= r.Fast || r.Slow > 120) {
		return errors.New("relative volume needs 1–120 days with a longer base window and combined absolute weights at most 100")
	}
	r.Benchmark = strings.ToUpper(strings.TrimSpace(r.Benchmark))
	if r.Benchmark != "" || r.Switch != 0 || r.Above != 0 || r.Below != 0 || r.Threshold != 0 {
		found := false
		for _, g := range s.Groups {
			if g.Legs[0].Symbol == r.Benchmark {
				found = true
			}
		}
		if !found || r.Switch < 1 || r.Switch > 120 || !finite(r.Threshold) || r.Threshold < -100 || r.Threshold > 1e6 || !finite(r.Above) || !finite(r.Below) || r.Above < 0 || r.Above > 100 || r.Below < 0 || r.Below > 100 || c.Long == 0 || c.Short == 0 {
			return errors.New("choose a book benchmark, 1–120 switch days, two sides and 0–100% long budgets")
		}
	}
	if (r.Risk != 0 || r.Target != 0) && (r.Risk < 2 || r.Risk > 90 || !finite(r.Target) || r.Target <= 0 || r.Target > 1000) {
		return errors.New("use 2–90 risk days and a positive annual volatility limit up to 1000%")
	}
	if (r.Bars != 0 || r.Jump != 0) && (r.Bars < 1 || r.Bars > 180 || !finite(r.Jump) || r.Jump <= 0 || r.Jump > 1e5 || c.Short == 0) {
		return errors.New("short protection needs shorts, 1–180 four-hour bars and a positive rise threshold")
	}
	return nil
}

// Reconstruct each daily basket from its own trailing window. This also seeds
// the first decision of a forward book and survives worker restarts.
func (b *hedgeBook) rotate(fs []hedgeFrame, xs []crossAsset, e *hedgeEvent) {
	c := b.Spec.Cross
	r := c.Rotation
	b.Ranks = nil
	d := &rotationDecision{At: b.Last, Eligible: len(xs)}
	weights := map[string]float64{}
	for age := 0; age < r.Average; age++ {
		sub := fs[:len(fs)-6*age]
		a := xs
		if age > 0 {
			a = b.Spec.features(sub)
		}
		side := float64(c.Long) / float64(c.Long+c.Short)
		if r.Switch > 0 {
			k := "perp:" + r.Benchmark
			last := len(sub) - 1
			ok := true
			for _, f := range sub[last-r.Switch*6:] {
				if f.Marks[k] <= 0 {
					ok = false
					break
				}
			}
			if !ok {
				if age == 0 {
					break
				}
				continue
			}
			change := 100 * (sub[last].Marks[k]/sub[last-r.Switch*6].Marks[k] - 1)
			if age == 0 {
				d.Return = &change
			}
			side = r.Below / 100
			if change > r.Threshold {
				side = r.Above / 100
			}
		}
		tmp := hedgeBook{Spec: b.Spec}
		tmp.rankSides(a, &hedgeEvent{}, side)
		if age == 0 {
			b.Ranks = tmp.Ranks
			e.Ranks = b.Ranks
		}
		for k, w := range tmp.Weights {
			weights[k] += w / float64(r.Average)
		}
	}
	// Apply optional hard universe and volatility constraints after averaging.
	allowed := map[string]float64{}
	for _, x := range xs {
		allowed[x.key] = x.vol
	}
	for _, g := range b.Spec.Groups {
		k := g.Legs[0].key()
		w := weights[k] * b.scale()
		vol, eligible := allowed[k]
		if (!eligible && (r.Target > 0 || r.Limit > 0)) || math.Abs(w) < 1e-14 || w < 0 && b.Guards[k] {
			delete(weights, k)
			continue
		}
		if r.Target > 0 && vol > r.Target {
			w *= r.Target / vol
			d.Reduced++
		}
		weights[k] = w
		if w > 0 {
			d.Long += w
		} else {
			d.Short -= w
		}
	}
	b.Rotation = d
	e.Rotation = d
	b.Weights = weights
	b.Due = b.Last.Add(time.Duration(c.Delay) * hedgeInterval)
}

// Signal on a completed close only. Cancel queued shorts and flatten open
// shorts one observation later. No stop-price or intrabar fill is assumed.
func (b *hedgeBook) guardShorts(fs []hedgeFrame, e *hedgeEvent) {
	r := b.Spec.Cross.Rotation
	if r == nil || r.Bars == 0 {
		return
	}
	b.Guards = nil
	last := len(fs) - 1
	for _, g := range b.Spec.Groups {
		k := g.Legs[0].key()
		px := fs[last].Marks[k]
		if px <= 0 {
			continue
		}
		for _, f := range fs[last-r.Bars : last] {
			if p := f.Marks[k]; p > 0 && px >= p*(1+r.Jump/100) {
				if b.Guards == nil {
					b.Guards = map[string]bool{}
				}
				b.Guards[k] = true
				if b.Weights[k] < 0 {
					delete(b.Weights, k)
				}
				break
			}
		}
	}
	e.Guards = b.Guards
}

func liquidMarkets(xs []crossAsset, limit int) []crossAsset {
	if limit > 0 && limit < len(xs) {
		sort.SliceStable(xs, func(i, j int) bool { return xs[i].liquidity > xs[j].liquidity })
		return xs[:limit]
	}
	return xs
}

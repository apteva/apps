package main

import (
	"errors"
	"math"
	"sort"
	"time"
)

// Independent linear perpetuals. Higher scores are long candidates.
// The weights mix centered cross-sectional percentiles, not raw returns.
type crossConfig struct {
	Rotation   *rotationConfig `json:"rotation,omitempty"`
	Reversal   bool            `json:"reversal_filter,omitempty"`
	Long       int             `json:"long_count"`
	Short      int             `json:"short_count"`
	Funding    float64         `json:"funding_weight"`
	Momentum   float64         `json:"momentum_weight"`
	SignalDays int             `json:"momentum_days"`
	History    int             `json:"history_days"`
	Volume     float64         `json:"min_daily_quote"`
	Every      int             `json:"rebalance_days"`
	VolDays    int             `json:"volatility_days"`
	Trend      bool            `json:"trend_filter"`
	Threshold  float64         `json:"short_min_bps,omitempty"`
	Exit       bool            `json:"exit_on_reversal"`
	Delay      int             `json:"delay_bars"`
}

func (s hedgeSpec) signalWindow() int {
	if s.Cross == nil {
		return s.Days * 6
	}
	c := s.Cross
	w := max(7*6, c.History*6, s.Days*6, 1+6*max(c.SignalDays, c.VolDays))
	if r := c.Rotation; r != nil {
		w = max(6*max(s.Days, r.Slow, r.Liquidity), 1+6*max(c.History, c.SignalDays, c.VolDays, r.Risk))
	}
	return w
}
func (s hedgeSpec) checkCross() error {
	c := s.Cross
	if s.Policy != "rank" {
		if c != nil {
			return errors.New("ranking settings require rank policy")
		}
		return nil
	}
	if c == nil {
		return errors.New("rank policy requires ranking settings")
	}
	if c.SignalDays == 0 {
		c.SignalDays = 14
	}
	if c.Every == 0 {
		c.Every = 1
	}
	if c.History == 0 {
		c.History = 28
	}
	if c.Delay == 0 {
		c.Delay = 1
	}
	n := len(s.Groups)
	if n > 100 || c.Long < 0 || c.Short < 0 || c.Long > n || c.Short > n || c.Long+c.Short < 1 || c.Long+c.Short > n || c.History < 1 || c.History > 120 || c.SignalDays < 1 || c.SignalDays > 90 || c.VolDays < 0 || c.VolDays == 1 || c.VolDays > 90 || c.Every < 1 || c.Every > 90 || c.Volume < 0 || c.Volume > 1e14 || c.Delay < 1 || c.Delay > 5 || math.Abs(c.Threshold) > 10000 || math.Abs(c.Funding)+math.Abs(c.Momentum) > 100 || c.Trend && c.Reversal || s.Allocation == nil && c.Funding == 0 && c.Momentum == 0 && (c.Rotation == nil || c.Rotation.VolumeWeight == 0) || s.Top != n || s.MinBps != 0 {
		return errors.New("invalid rank settings: use 1–100 distinct markets, valid slot counts, signal weights and windows, and 1–5 bars of delay")
	}
	for _, g := range s.Groups {
		if len(g.Legs) != 1 || g.Neutral || g.Legs[0].Kind != "perp" || g.Legs[0].Ratio != 1 {
			return errors.New("rank groups require one unit perpetual each")
		}
	}
	return s.checkRotation()
}

type crossAsset struct {
	name, key                      string
	carry, momentum, weight, score float64
	liquidity, relative, vol       float64
}

func (s hedgeSpec) features(fs []hedgeFrame) []crossAsset {
	c := s.Cross
	fs = fs[len(fs)-s.signalWindow():]
	last := len(fs) - 1
	days := 7
	r := c.Rotation
	if r != nil {
		days = r.Liquidity
	}
	var out []crossAsset
markets:
	for _, g := range s.Groups {
		k := g.Legs[0].key()
		x := crossAsset{name: g.Name, key: k, weight: 1}
		var fast, slow float64
		for i, f := range fs {
			if f.Marks[k] <= 0 || f.Quote[k] <= 0 {
				continue markets
			}
			if i > last-6*days {
				x.liquidity += f.Quote[k]
			}
			if r != nil {
				if i > last-6*r.Fast {
					fast += f.Quote[k]
				}
				if i > last-6*r.Slow {
					slow += f.Quote[k]
				}
			}
			if i > last-s.Days*6 {
				for _, r := range f.Funding[k] {
					x.carry += r.Rate
				}
			}
		}
		if x.liquidity < float64(days)*c.Volume {
			continue
		}
		if slow > 0 {
			x.relative = fast / slow
		}
		if r != nil && r.Risk > 0 {
			var sum, sq float64
			for i := last; i > last-6*r.Risk; i -= 6 {
				v := fs[i].Marks[k]/fs[i-6].Marks[k] - 1
				sum += v
				sq += v * v
			}
			n := float64(r.Risk)
			x.vol = 100 * math.Sqrt(365.25*max(0, (sq-sum*sum/n)/(n-1)))
		}
		x.momentum = fs[last].Marks[k]/fs[last-6*c.SignalDays].Marks[k] - 1
		if c.VolDays > 0 {
			var sum, sq float64
			for i := last; i > last-6*c.VolDays; i -= 6 {
				r := fs[i].Marks[k]/fs[i-6].Marks[k] - 1
				sum += r
				sq += r * r
			}
			n := float64(c.VolDays)
			x.weight = 1 / math.Sqrt(max(.0001, (sq-sum*sum/n)/(n-1)))
		}
		out = append(out, x)
	}
	if r != nil {
		return liquidMarkets(out, r.Limit)
	}
	return out
}
func percentiles(xs []crossAsset, weight float64, value func(crossAsset) float64) {
	if weight == 0 || len(xs) < 2 {
		return
	}
	ix := make([]int, len(xs))
	for i := range ix {
		ix[i] = i
	}
	sort.Slice(ix, func(i, j int) bool { return value(xs[ix[i]]) < value(xs[ix[j]]) })
	for lo := 0; lo < len(ix); {
		hi := lo + 1
		for hi < len(ix) && value(xs[ix[hi]]) == value(xs[ix[lo]]) {
			hi++
		}
		for _, i := range ix[lo:hi] {
			xs[i].score += weight * float64(lo+hi-len(ix)) / float64(len(ix)-1)
		}
		lo = hi
	}
}

// Reserve a slot's cash when its trend or funding condition fails.
// Use opposite ends of one stable ordering so tied ranks cannot overlap.
func (b *hedgeBook) rank(xs []crossAsset, e *hedgeEvent) {
	c := b.Spec.Cross
	b.rankSides(xs, e, float64(c.Long)/float64(c.Long+c.Short))
}
func (b *hedgeBook) rankSides(xs []crossAsset, e *hedgeEvent, long float64) {
	c := b.Spec.Cross
	if r := c.Rotation; r != nil {
		percentiles(xs, r.VolumeWeight, func(x crossAsset) float64 { return x.relative })
	}
	percentiles(xs, c.Funding, func(x crossAsset) float64 { return math.Round(x.carry * 1e10) })
	percentiles(xs, c.Momentum, func(x crossAsset) float64 { return x.momentum })
	sort.SliceStable(xs, func(i, j int) bool { return xs[i].score > xs[j].score })
	scores := map[string]float64{}
	for _, x := range xs {
		scores[x.name] = x.score
	}
	b.Ranks = scores
	e.Ranks = scores
	t := map[string]float64{}
	if len(xs) >= c.Long+c.Short {
		side := func(a []crossAsset, dir, budget float64) {
			var sum float64
			for _, x := range a {
				sum += x.weight
			}
			for _, x := range a {
				if c.Trend && dir*x.momentum <= 0 || c.Reversal && dir*x.momentum >= 0 || dir < 0 && c.Threshold != 0 && x.carry*10000 < c.Threshold {
					continue
				}
				if c.Rotation == nil {
					t[x.key] = dir * b.Spec.Gross * b.scale() * float64(len(a)) / float64(c.Long+c.Short) * x.weight / sum
				} else {
					t[x.key] = dir * b.Spec.Gross * b.scale() * budget * x.weight / sum
				}
			}
		}
		side(xs[:c.Long], 1, long)
		side(xs[len(xs)-c.Short:], -1, 1-long)
	}
	b.Weights = t
	b.Due = b.Last.Add(time.Duration(c.Delay) * hedgeInterval)
}
func (b *hedgeBook) rankDue(at time.Time) bool {
	anchor := b.Start.Truncate(24 * time.Hour)
	if anchor.Before(b.Start) {
		anchor = anchor.Add(24 * time.Hour)
	}
	return int(at.Sub(anchor)/(24*time.Hour))%b.Spec.Cross.Every == 0
}
func (b *hedgeBook) crossStep(window []hedgeFrame, end bool, features func() []crossAsset) (hedgeEvent, error) {
	if b.Spec.Allocation != nil {
		return b.mixStep(window, end, features)
	}
	f := window[len(window)-1]
	e, err := b.step(f, nil, end)
	if err != nil || b.Status != "active" {
		return e, err
	}
	b.guardShorts(window, &e)
	if f.At.Hour() != 0 {
		return e, nil
	}
	c := b.Spec.Cross
	due := b.rankDue(f.At)
	if !due && !c.Exit && b.Spec.Regime == nil {
		return e, nil
	}
	xs := features()
	changed := b.observeRegime(window, &e, xs)
	if due || changed {
		if c.Rotation != nil {
			b.rotate(window, xs, &e)
		} else {
			b.rank(xs, &e)
		}
	} else if c.Exit {
		// Off-cycle exits only reduce exposure. No additions until the next rebalance.
		t := map[string]float64{}
		for _, x := range xs {
			if q := b.Qty[x.key]; q*x.momentum > 0 {
				t[x.key] = q
			}
		}
		if len(t) < len(b.Qty) {
			b.Pending = t
			b.Due = f.At.Add(time.Duration(c.Delay) * hedgeInterval)
		}
	}
	return e, nil
}

// The signal fixes weights. Convert to contracts only at the delayed fill.
func (b *hedgeBook) contracts() map[string]float64 {
	t := map[string]float64{}
	for _, g := range b.Spec.Groups {
		l := g.Legs[0]
		k := l.key()
		w := b.Weights[k]
		if w == 0 || b.Marks[k] <= 0 {
			continue
		}
		q := math.Copysign(math.Floor(math.Abs(w)*b.Equity/b.Marks[k]/g.Step)*g.Step/l.Multiplier, w)
		if (b.Regime == nil || !b.Regime.Changed) && q*b.Qty[k] > 0 && math.Abs(q-b.Qty[k]) <= math.Abs(q)*b.Spec.Band/10000 {
			q = b.Qty[k]
		}
		if q != 0 {
			t[k] = q
		}
	}
	return t
}

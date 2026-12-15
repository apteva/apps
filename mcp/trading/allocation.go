package main

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// A strategy is an independent ranking of the common eligible markets.
// Budgets determine fixed proportions or relative inverse-volatility weights.
type sleeveSpec struct {
	Name      string  `json:"name"`
	Budget    float64 `json:"budget"`
	Funding   float64 `json:"funding_weight"`
	Momentum  float64 `json:"momentum_weight"`
	Days      int     `json:"momentum_days"`
	Direction string  `json:"direction,omitempty"`
}
type allocationConfig struct {
	Floor   *float64     `json:"min_strategy_return_pct,omitempty"`
	Method  string       `json:"method"`
	Window  int          `json:"risk_days"`
	Cap     float64      `json:"max_weight"`
	Target  float64      `json:"target_vol_pct,omitempty"`
	Sleeves []sleeveSpec `json:"sleeves"`
}
type sleeveShare struct {
	Return   float64 `json:"return_pct"`
	Excluded bool    `json:"excluded,omitempty"`
	Name     string  `json:"name"`
	Weight   float64 `json:"weight"`
	Vol      float64 `json:"annual_vol_pct"`
}
type allocationDecision struct {
	At           time.Time     `json:"at"`
	Observations int           `json:"observations"`
	Vol          float64       `json:"annual_vol_pct"`
	Scale        float64       `json:"risk_scale"`
	NetGross     float64       `json:"target_gross"`
	Shares       []sleeveShare `json:"shares"`
}

// Only the minimum accounting state is persisted for each standalone paper
// simulation. The public marks, settlement clock and lot settings are shared.
type sleeveTrack struct {
	Equity   float64            `json:"equity"`
	Midnight float64            `json:"midnight"`
	Returns  []float64          `json:"daily_returns"`
	Qty      map[string]float64 `json:"positions"`
	Weights  map[string]float64 `json:"pending_weights"`
	Due      time.Time          `json:"due"`
}

func (s hedgeSpec) checkAllocation() error {
	a := s.Allocation
	if a == nil {
		return nil
	}
	c := s.Cross
	if s.Policy != "rank" || c == nil || c.Funding != 0 || c.Momentum != 0 || c.Exit || c.Trend || c.Threshold != 0 || c.Reversal || s.Band != 0 {
		return errors.New("allocation requires rank policy, shared sizing and zero band, with signals defined only in sleeves")
	}
	if a.Floor != nil && (!finite(*a.Floor) || *a.Floor < -100 || *a.Floor > 1e6) {
		return errors.New("invalid trailing strategy return threshold")
	}
	n := len(a.Sleeves)
	if a.Cap == 0 {
		a.Cap = 1
	}
	if a.Window == 0 {
		a.Window = 30
	}
	if n < 2 || n > 8 || a.Method != "fixed" && a.Method != "inverse_vol" || a.Window < 5 || a.Window > 180 || !finite(a.Cap) || a.Cap > 1 || a.Cap < 1/float64(n) || !finite(a.Target) || a.Target < 0 || a.Target > 500 {
		return errors.New("use 2–8 sleeves, fixed or inverse_vol, risk_days 5–180, feasible max_weight and 0–500% volatility target")
	}
	seen := map[string]bool{}
	longest := 0
	for _, v := range a.Sleeves {
		strength := math.Abs(v.Funding) + math.Abs(v.Momentum)
		if !hedgeName.MatchString(v.Name) || seen[v.Name] || !finite(v.Budget) || v.Budget < 1e-6 || v.Budget > 1e6 || !finite(strength) || strength == 0 || strength > 100 || v.Days < 1 || v.Days > 90 || v.Direction != "" && v.Direction != "any" && v.Direction != "trend" && v.Direction != "reversal" {
			return fmt.Errorf("invalid sleeve %q: require unique name, positive budget, signal, 1–90 days and valid direction", v.Name)
		}
		seen[v.Name] = true
		longest = max(longest, v.Days)
	}
	c.SignalDays = longest
	return nil
}

// Iteratively redistribute the amount above a cap among the remaining sleeves.
func cappedShares(raw []float64, cap float64) []float64 {
	out := make([]float64, len(raw))
	left := 1.
	for pass := 0; pass < len(raw); pass++ {
		sum := 0.
		for i, v := range raw {
			if out[i] == 0 {
				sum += v
			}
		}
		if sum == 0 {
			break
		}
		over := -1
		for i, v := range raw {
			if out[i] == 0 && left*v/sum > cap {
				over = i
				break
			}
		}
		if over < 0 {
			for i, v := range raw {
				if out[i] == 0 {
					out[i] = left * v / sum
				}
			}
			break
		}
		out[over] = cap
		left -= cap
	}
	return out
}
func annualRisk(x []float64) float64 {
	if len(x) < 2 {
		return 0
	}
	var mean, sq float64
	for _, r := range x {
		mean += r
	}
	mean /= float64(len(x))
	for _, r := range x {
		sq += (r - mean) * (r - mean)
	}
	return 100 * math.Sqrt(365.25*sq/float64(len(x)-1))
}
func (a allocationConfig) decide(at time.Time, tracks []sleeveTrack) *allocationDecision {
	n := len(tracks[0].Returns)
	d := &allocationDecision{At: at, Observations: n, Scale: 1}
	raw := make([]float64, len(tracks))
	for i, x := range tracks {
		risk := annualRisk(x.Returns)
		wealth := 1.
		for _, r := range x.Returns {
			wealth *= 1 + r
		}
		change := 100 * (wealth - 1)
		excluded := n == a.Window && a.Floor != nil && change < *a.Floor
		d.Shares = append(d.Shares, sleeveShare{Name: a.Sleeves[i].Name, Vol: risk, Return: change, Excluded: excluded})
		if excluded {
			continue
		}
		raw[i] = a.Sleeves[i].Budget
		if n == a.Window && a.Method == "inverse_vol" {
			raw[i] /= max(5., risk)
		}
	}
	w := cappedShares(raw, a.Cap)
	// Weight synchronous observations before measuring dispersion, retaining
	// co-movement across sleeves. Scale down only, never lever up to the target.
	mix := make([]float64, n)
	for i, x := range tracks {
		d.Shares[i].Weight = w[i]
		for j, r := range x.Returns {
			mix[j] += w[i] * r
		}
	}
	d.Vol = annualRisk(mix)
	if n == a.Window && a.Target > 0 && d.Vol > a.Target {
		d.Scale = a.Target / d.Vol
	}
	return d
}

func (b *hedgeBook) mixStep(fs []hedgeFrame, end bool, features func() []crossAsset) (hedgeEvent, error) {
	f := fs[len(fs)-1]
	prior, marks := b.Last, b.Marks
	e, err := b.step(f, nil, end)
	if err != nil || b.Status != "active" {
		return e, err
	}
	a := b.Spec.Allocation
	if b.Tracks == nil {
		b.Tracks = make([]sleeveTrack, len(a.Sleeves))
		for i := range b.Tracks {
			b.Tracks[i].Equity = b.Spec.Capital
		}
	}
	if len(b.Tracks) != len(a.Sleeves) {
		return e, errors.New("incomplete allocation state")
	}
	midnight := f.At.Hour() == 0
	var xs []crossAsset
	rebalance := false
	if midnight {
		xs = features()
		changed := b.observeRegime(fs, &e, xs)
		rebalance = changed || b.rankDue(f.At)
	}
	var signals []map[string]float64
	for i, v := range a.Sleeves {
		t := &b.Tracks[i]
		c := *b.Spec.Cross
		c.Funding = v.Funding
		c.Momentum = v.Momentum
		c.SignalDays = v.Days
		c.Trend = v.Direction == "trend"
		c.Reversal = v.Direction == "reversal"
		s := b.Spec
		s.Cross = &c
		s.Allocation = nil
		s.Regime = nil
		s.Gross = 1
		shadow := hedgeBook{Spec: s, Status: "active", Mode: b.Mode, Last: prior, Marks: marks, Qty: t.Qty, Weights: t.Weights, Due: t.Due, Equity: t.Equity}
		if _, err := shadow.step(f, nil, false); err != nil {
			return e, fmt.Errorf("sleeve %s: %w", v.Name, err)
		}
		if shadow.Status != "active" || shadow.Equity <= 0 || shadow.Rejections != 0 {
			return e, fmt.Errorf("risk check failed in reference sleeve %s", v.Name)
		}
		if midnight {
			if t.Midnight > 0 {
				t.Returns = append(t.Returns, shadow.Equity/t.Midnight-1)
				if len(t.Returns) > a.Window {
					t.Returns = t.Returns[1:]
				}
			}
			t.Midnight = shadow.Equity
		}
		if rebalance {
			assets := slices.Clone(xs)
			old := fs[len(fs)-1-v.Days*6]
			for j, x := range assets {
				assets[j].momentum = f.Marks[x.key]/old.Marks[x.key] - 1
			}
			shadow.rank(assets, &hedgeEvent{})
			signals = append(signals, shadow.Weights)
		}
		t.Equity = shadow.Equity
		t.Qty = shadow.Qty
		t.Weights = shadow.Weights
		t.Due = shadow.Due
	}
	if rebalance {
		d := a.decide(f.At, b.Tracks)
		weights := map[string]float64{}
		for _, g := range b.Spec.Groups {
			k := g.Legs[0].key()
			w := 0.
			for i, x := range signals {
				w += d.Shares[i].Weight * x[k]
			}
			w *= b.Spec.Gross * d.Scale * b.scale()
			if math.Abs(w) > 1e-14 {
				weights[k] = w
				d.NetGross += math.Abs(w)
			}
		}
		if d.NetGross > b.Spec.Gross+1e-9 {
			return e, errors.New("allocation exceeds gross limit")
		}
		b.Weights = weights
		b.Due = f.At.Add(time.Duration(b.Spec.Cross.Delay) * hedgeInterval)
		b.Decision = d
		e.Decision = d
	}
	return e, nil
}

package ruleengine

import (
	"errors"
	"maps"
	"math"
	"sort"
	"time"
)

func (s *hedgeSpec) validate() error {
	if err := s.validateExecution(); err != nil {
		return err
	}
	if s.Python != nil {
		return nil
	}
	if err := s.checkRegime(); err != nil {
		return err
	}
	if err := s.checkAllocation(); err != nil {
		return err
	}
	if err := s.checkCross(); err != nil {
		return err
	}
	return nil
}
func (b *hedgeBook) plan(scores map[string]float64) (map[string]float64, error) {
	s := b.Spec
	var symbols []string
	features := map[string]map[string]float64{}
	for _, g := range s.Groups {
		symbols = append(symbols, g.Name)
		features[g.Name+"/portfolio"] = map[string]float64{"carry_bps": scores[g.Name]}
	}
	targets, err := evaluatePortfolio(s, b.Last, symbols, features)
	if err != nil {
		return nil, err
	}
	var choices []hedgeGroup
	for _, g := range s.Groups {
		if targets[g.Name] != 0 {
			choices = append(choices, g)
		}
	}
	if s.Policy == "funding" {
		sort.SliceStable(choices, func(i, j int) bool { return scores[choices[i].Name] > scores[choices[j].Name] })
	}
	t := map[string]float64{}
	for _, g := range choices[:min(len(choices), s.Top)] {
		unit := 0.
		for _, l := range g.Legs {
			unit += math.Abs(l.Ratio) * b.Marks[l.key()]
		}
		lots := math.Floor(b.Equity*s.Gross*b.scale()/float64(s.Top)/unit/g.Step) * g.Step
		keep := lots > 0 && (b.Regime == nil || !b.Regime.Changed)
		for _, l := range g.Legs {
			want := lots * l.Ratio / l.Multiplier
			if math.Abs(b.Qty[l.key()]-want) > math.Abs(want)*s.Band/10000 || b.Qty[l.key()] == 0 {
				keep = false
			}
		}
		for _, l := range g.Legs {
			if keep {
				t[l.key()] = b.Qty[l.key()]
			} else if lots > 0 {
				t[l.key()] = lots * l.Ratio / l.Multiplier
			}
		}
	}
	return t, nil
}

func hedgeScores(s hedgeSpec, frames []hedgeFrame) map[string]float64 {
	scores := map[string]float64{}
	for _, g := range s.Groups {
		var gross, earned float64
		for _, l := range g.Legs {
			if l.Kind != "perp" {
				continue
			}
			gross += math.Abs(l.Ratio)
			for _, f := range frames {
				for _, r := range f.Funding[l.key()] {
					earned -= r.Rate * l.Ratio
				}
			}
		}
		scores[g.Name] = 10000 * earned / gross
	}
	return scores
}

func (b *hedgeBook) advance(frames []hedgeFrame, first time.Time) ([]hedgeEvent, error) {
	return b.evaluate(frames, first, nil)
}
func (b *hedgeBook) evaluate(frames []hedgeFrame, first time.Time, plan *paperPlan) ([]hedgeEvent, error) {
	return b.evaluateWith(frames, first, plan, nil)
}
func (b *hedgeBook) evaluateWith(frames []hedgeFrame, first time.Time, plan *paperPlan, py *pythonProcess) ([]hedgeEvent, error) {
	if (b.Spec.Python != nil) != (py != nil) {
		return nil, errors.New("Python version required")
	}
	window := b.Spec.window()
	if len(frames) < window || !frames[window-1].At.Equal(first) {
		return nil, errors.New("incomplete signal warmup")
	}
	if b.Hash == "" {
		b.Hash = hedgeDigest([]any{b.Model, b.Spec, frames[:window-1]})
	}
	var events []hedgeEvent
	for i := window - 1; i < len(frames); i++ {
		f := frames[i]
		var e hedgeEvent
		var err error
		history := frames[i-window+1 : i+1]
		pause := b.Status == "closing"
		end := b.Mode == "history" && f.At.Equal(b.End)
		if py != nil {
			e, err = py.step(b, history, end)
		} else if b.Spec.Cross != nil {
			e, err = b.crossStep(history, end, func() []crossAsset { return b.Spec.features(history) })
		} else {
			review := f.At.Hour() == 0 || b.Last.IsZero()
			e, err = b.step(f, end)
			if err == nil && b.Status == "active" {
				if r := b.Spec.Review; r != nil {
					// Anchor to the first forward bar even after an early review or restart.
					scheduled := f.At.Sub(b.Start)%(time.Duration(r.Days)*24*time.Hour) == 0
					review = b.Pending == nil && (scheduled || b.Exposure > r.GrossTrigger*b.Equity)
				}
				if review {
					scores := hedgeScores(b.Spec, history[len(history)-6*b.Spec.Days:])
					b.observeRegime(history, &e, nil)
					b.Scores = scores
					e.Scores = scores
					b.Pending, err = b.plan(scores)
					if b.Spec.Review != nil {
						b.Due = f.At.Add(hedgeInterval)
					}
				}
			}
		}
		if err != nil {
			return nil, err
		}
		b.Hash = hedgeDigest([]any{b.Hash, e})
		if plan == nil {
			events = append(events, e)
		} else {
			plan.Targets = append(plan.Targets, paperTarget{Weights: maps.Clone(b.Weights), Pending: maps.Clone(b.Pending), Due: b.Due, Guards: e.Guards, Rotation: e.Rotation, Decision: e.Decision, Regime: e.Regime, Ranks: e.Ranks, Scores: e.Scores})
		}
		if pause && b.Status == "completed" {
			b.Status = "paused"
		}
		if b.Status != "active" && b.Status != "closing" {
			break
		}
	}
	return events, nil
}

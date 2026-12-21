package main

import (
	"errors"
	"maps"
	"math"
	"time"
)

// Replay against Trading's own captured observations. The simulator in
// Strategies predicts this ledger, but cannot supply or overwrite it.
func (b *hedgeBook) executeTape(frames []hedgeFrame, window int, targets []paperTarget, tracks []sleeveTrack) ([]hedgeEvent, error) {
	if window < 1 || window > len(frames) || len(targets) == 0 || len(targets) > len(frames)-window+1 {
		return nil, errors.New("invalid paper tape length")
	}
	if b.Hash == "" {
		b.Hash = hedgeDigest([]any{b.Model, b.Spec, frames[:window-1]})
	}
	known := map[string]bool{}
	for _, g := range b.Spec.Groups {
		for _, l := range g.Legs {
			known[l.key()] = true
		}
	}
	events := make([]hedgeEvent, 0, len(targets))
	for i, t := range targets {
		f := frames[window-1+i]
		pause := b.Status == "closing"
		e, err := b.step(f, b.Mode == "history" && f.At.Equal(b.End))
		if err != nil {
			return nil, err
		}
		if b.Status == "active" {
			if py := b.Spec.Python; py != nil {
				if t.Pending != nil || t.Rotation != nil || t.Decision != nil || t.Regime != nil || t.Scores != nil || t.Ranks != nil {
					return nil, errors.New("invalid Python target")
				}
				// A carried order can only keep its earlier deadline when it
				// is unchanged apart from explicitly blocked short legs.
				if t.Weights != nil && !t.Due.Equal(f.At.Add(time.Duration(py.Delay)*hedgeInterval)) {
					prior := maps.Clone(b.Weights)
					for k, blocked := range t.Guards {
						if blocked && prior[k] < 0 {
							delete(prior, k)
						}
					}
					if prior == nil || !t.Due.Equal(b.Due) || !maps.Equal(prior, t.Weights) {
						return nil, errors.New("changed Python weights require a fresh fill delay")
					}
				}
				for k := range t.Guards {
					if !known[k] {
						return nil, errors.New("unknown Python short guard")
					}
				}
			}
			gross := 0.
			for k, w := range t.Weights {
				if !known[k] || !finite(w) {
					return nil, errors.New("unknown market or invalid target")
				}
				gross += math.Abs(w)
			}
			if t.Weights != nil && (b.Spec.Cross == nil || gross > b.Spec.Gross+1e-8 || !t.Due.After(f.At) || t.Due.After(f.At.Add(5*hedgeInterval)) || t.Due.Sub(f.At)%hedgeInterval != 0 || t.Pending != nil) {
				return nil, errors.New("invalid exposure or paper fill delay")
			}
			for k, q := range t.Pending {
				if !known[k] || !finite(q) || b.Spec.Cross != nil && q != b.Qty[k] {
					return nil, errors.New("invalid pending contracts")
				}
			}
			if t.Pending != nil && b.Spec.Cross == nil {
				value := 0.
				for _, g := range b.Spec.Groups {
					for _, l := range g.Legs {
						q := t.Pending[l.key()]
						if l.Kind == "spot" && q < 0 {
							return nil, errors.New("short spot not permitted")
						}
						if q != b.Qty[l.key()] {
							value += math.Abs(q * l.Multiplier * b.Marks[l.key()])
						}
					}
				}
				if value > b.Equity*b.Spec.Gross+1e-6 {
					return nil, errors.New("excessive new paper allocation")
				}
			}
			b.Weights, b.Pending, b.Due = t.Weights, t.Pending, t.Due
			b.Guards, e.Guards = t.Guards, t.Guards
			if t.Rotation != nil {
				b.Rotation, e.Rotation = t.Rotation, t.Rotation
			}
			if t.Decision != nil {
				b.Decision, e.Decision = t.Decision, t.Decision
			}
			if t.Regime != nil {
				b.Regime, e.Regime = t.Regime, t.Regime
			}
			if t.Ranks != nil || t.Rotation != nil {
				b.Ranks, e.Ranks = t.Ranks, t.Ranks
			}
			if t.Scores != nil {
				b.Scores, e.Scores = t.Scores, t.Scores
			}
		}
		b.Hash = hedgeDigest([]any{b.Hash, e})
		events = append(events, e)
		if pause && b.Status == "completed" {
			b.Status = "paused"
		}
	}
	if len(targets) != len(frames)-window+1 && b.Status != "liquidated" && b.Status != "paused" {
		return nil, errors.New("incomplete paper targets")
	}
	b.Tracks = tracks
	return events, nil
}

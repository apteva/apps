package main

import (
	"context"
	"errors"
	"fmt"
	sim "github.com/apteva/apps/mcp/strategies/internal/backtest"
	"maps"
	"math/rand"
	"strings"
)

// Only market observations move. Keep evaluation events, session clocks and IDs
// on the destination calendar. A shared donor day preserves co-movement.
type replayDay struct {
	events []int
	anchor map[string]float64
	shape  string
}
type pathReplay struct {
	src      *pathSource
	days     []replayDay
	pools    map[string][]int
	rejected int
}

func (s *pathSource) prepareReplay() (*pathReplay, error) {
	if len(s.rec.Spec.WarmupInputs) > 0 {
		return nil, errors.New("use a stand-alone backtest without warmup for randomized replay")
	}
	p := &pathReplay{src: s, pools: map[string][]int{}}
	var prev string
	prices := map[string]float64{}
	var shape strings.Builder
	flush := func() {
		if len(p.days) == 0 {
			return
		}
		i := len(p.days) - 1
		key := sim.Hash(shape.String())
		shape.Reset()
		p.days[i].shape = key
		p.pools[key] = append(p.pools[key], i)
	}
	for i, v := range s.rec.Inputs {
		d := s.day(v.AvailableAt)
		if d != prev {
			flush()
			p.days = append(p.days, replayDay{anchor: maps.Clone(prices)})
			prev = d
		}
		switch v.Type {
		case "rules.evaluate", "clock":
			continue
		case "market.quote", "market.bar.close":
		default:
			return nil, fmt.Errorf("cannot randomize %s independently of price", v.Type)
		}
		if v.Data["price"] <= 0 {
			return nil, errors.New("positive quote and candle prices required")
		}
		day := &p.days[len(p.days)-1]
		if day.anchor[v.Symbol] == 0 {
			day.anchor[v.Symbol] = v.Data["price"]
		}
		day.events = append(day.events, i)
		fmt.Fprintf(&shape, "%q/%s/%s/%s;", v.Symbol, v.Type, v.AvailableAt.In(s.loc).Format("15:04:05.999999999"), v.AvailableAt.Sub(v.EventTime))
		prices[v.Symbol] = v.Data["price"]
	}
	flush()
	for _, pool := range p.pools {
		if len(pool) > 1 {
			return p, nil
		}
	}
	return nil, errors.New("need repeated sessions with matching observation times")
}
func (p *pathReplay) sample(ctx context.Context, c pathConfig, rng *rand.Rand) ([]float64, error) {
	s := p.src
	inputs := append([]sim.Input(nil), s.rec.Inputs...)
	prices := map[string]float64{}
	donor := 0
	for i, d := range p.days {
		pool := p.pools[d.shape]
		if i%c.Block == 0 || donor+1 >= len(p.days) || p.days[donor+1].shape != d.shape {
			donor = pool[rng.Intn(len(pool))]
		} else {
			donor++
		}
		src := p.days[donor]
		base := maps.Clone(prices)
		for j, idx := range d.events {
			dst := &inputs[idx]
			v := s.rec.Inputs[src.events[j]]
			sym := v.Symbol
			if base[sym] == 0 {
				base[sym] = d.anchor[sym]
			}
			factor := base[sym] / src.anchor[sym]
			data := maps.Clone(v.Data)
			for _, key := range []string{"price", "bid", "ask", "open", "high", "low", "close"} {
				if x, ok := data[key]; ok {
					data[key] = x * factor
				}
			}
			if step, ok := dst.Data["step"]; ok {
				data["step"] = step
			} else {
				delete(data, "step")
			}
			dst.Data = data
			dst.Source = "sampled session " + v.Source
			prices[sym] = data["price"]
		}
	}
	rec := &simulationRecord{Spec: s.rec.Spec, Inputs: inputs}
	// Treat a below-minimum evaluation as a rejected batch, never round risk
	// upward. The rule engine discards the failed evaluation checkpoint, so
	// later inputs may retry. Any other error invalidates the entire suite.
	evaluate := simulationStrategy(rec.Spec)
	e, err := newSimulationEngine(rec, func(state *sim.State, in sim.Input) ([]sim.Command, error) {
		cmds, e := evaluate(state, in)
		if e != nil && strings.HasSuffix(e.Error(), ": sizing is below executable minimum") {
			p.rejected++
			return nil, nil
		}
		return cmds, e
	})
	if err != nil {
		return nil, err
	}
	y := []float64{100}
	var day string
	for !e.State.Finished {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if _, err = e.Advance(); err != nil {
			return nil, err
		}
		d := s.day(e.State.Now)
		if day != d {
			day = d
			y = append(y, 0)
		}
		y[len(y)-1] = 100 * sim.Equity(e.Config, e.State) / e.Config.StartingCash
	}
	return y, nil
}

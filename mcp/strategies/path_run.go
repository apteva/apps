package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	sim "github.com/apteva/apps/mcp/strategies/internal/backtest"
	"math/rand"
	"time"
)

type pathReport struct {
	Schema       string         `json:"schema"`
	ID           string         `json:"id"`
	Created      string         `json:"created"`
	Name         string         `json:"name"`
	Portfolio    int64          `json:"portfolio_id"`
	Strategy     int64          `json:"strategy_id"`
	Version      int            `json:"strategy_version"`
	Run          int64          `json:"source_backtest_id"`
	Hash         string         `json:"source_sha256"`
	Engine       string         `json:"engine_sha256"`
	Config       pathConfig     `json:"config"`
	Start        string         `json:"start"`
	End          string         `json:"end"`
	Capital      float64        `json:"capital"`
	Observations int            `json:"observations"`
	Unit         string         `json:"unit"`
	Warnings     []string       `json:"warnings"`
	Results      map[string]any `json:"results"`
	Baseline     map[string]any `json:"baseline,omitempty"`
	Assessment   string         `json:"assessment"`
}

func (s *pathSource) simulate(ctx context.Context, db *sql.DB, pid string, c pathConfig) (*pathReport, error) {
	x := s.returns
	var ref []float64
	var base *pathSource
	var replay *pathReplay
	var rows [][]float64
	var weights []float64
	var err error
	var warnings = []string{}
	unit := "sessions"
	switch c.Method {
	case "shuffle", "trades":
		unit = "trades"
		x, err = s.trades(db)
		warnings = append(warnings, "Flat-to-flat net P&L. Drawdowns use closed trades only.")
		if c.Method == "shuffle" {
			warnings = append(warnings, "Reordering fixed dollar trades changes streaks and drawdown. Final profit is unchanged unless capital is exhausted.")
		}
	case "block":
		if c.Baseline != 0 {
			if c.Baseline == s.run.ID {
				return nil, errors.New("choose a different baseline")
			}
			base, err = pathLoad(db, pid, c.Baseline)
			if err != nil {
				return nil, err
			}
			if base.run.PortfolioID != s.run.PortfolioID {
				return nil, errors.New("baseline must use this paper portfolio")
			}
			x, ref = alignSessions(s, base)
			if len(x) != len(base.days) || len(x) != len(s.days) {
				warnings = append(warnings, fmt.Sprintf("Only %d common session dates used. Each return starts at its own previous mark.", len(x)))
			}
		}
	case "portfolio":
		rows, weights, err = s.basket(&c)
		if err == nil {
			x = basketReturns(rows, weights)
		}
		warnings = append(warnings, "Constant weights reset daily using close returns. Excludes trading costs, financing and strategy signals.")
		if c.Independent {
			warnings = append(warnings, "Independence stress test removes historical cross-asset correlations.")
		}
	case "replay":
		replay, err = s.prepareReplay()
		if err == nil {
			x = make([]float64, len(replay.days))
		}
		warnings = append(warnings, "Rule replay on rebased market sessions with matching clocks. Unique session shapes repeat unchanged. The first donor day has no prior close.")
	default:
		return nil, errors.New("choose shuffle, trades, block, portfolio or replay")
	}
	if err != nil {
		return nil, err
	}
	if err = c.defaults(len(x)); err != nil {
		return nil, err
	}
	if replay != nil && len(s.rec.Inputs)*c.Paths > 1200000 {
		return nil, errors.New("reduce replay paths to stay under 1.2M input events")
	}
	if c.Independent && len(weights)*c.Paths*c.Horizon > 60000000 {
		return nil, errors.New("reduce paths or horizon for independent simulations")
	}
	if len(x) < 100 || len(x)/c.Block < 30 {
		warnings = append(warnings, "Limited independent history. More paths cannot recover missing market conditions.")
	}
	if c.Paths < 1000 {
		warnings = append(warnings, "Few simulated paths. Tail estimates are imprecise.")
	}
	if c.Scale != 1 {
		warnings = append(warnings, "Exposure scales net outcomes linearly. No new sizing, rounding or margin checks.")
	}
	if unit == "sessions" {
		warnings = append(warnings, "Risk is measured at session ends. Intraday breaches can be missed.")
	}
	rng := rand.New(rand.NewSource(c.Seed))
	var stats, benchmark pathStats
	var excess []float64
	wins := 0
	for i := 0; i < c.Paths; i++ {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		var y []float64
		if replay != nil {
			y, err = replay.sample(ctx, c, rng)
			if err != nil {
				return nil, err
			}
		} else if c.Independent {
			y = independentPath(c, rows, weights, rng)
		} else {
			idx := pathIndices(c, len(x), rng)
			y = compoundPath(idx, x, c.Scale, unit == "trades")
			if ref != nil {
				z := compoundPath(idx, ref, 1, false)
				if err = benchmark.add(c, z); err != nil {
					return nil, err
				}
				d := y[c.Horizon] - z[c.Horizon]
				excess = append(excess, d)
				if d > 1e-10 {
					wins++
				}
			}
		}
		if err = stats.add(c, y); err != nil {
			return nil, err
		}
	}
	if replay != nil && replay.rejected > 0 {
		warnings = append(warnings, fmt.Sprintf("%d evaluations across all paths were below minimum size and skipped. Later signals can retry.", replay.rejected))
	}
	run := s.run
	report := &pathReport{Schema: "paper-paths/1", Name: run.Name, Created: time.Now().UTC().Format(time.RFC3339Nano), Portfolio: run.PortfolioID, Strategy: run.StrategyID, Version: run.StrategyVersion, Run: run.ID, Hash: s.rec.InputHash, Engine: simulationSourceHash(), Config: c, Start: run.StartAt, End: run.EndAt, Capital: s.rec.Spec.Config.StartingCash, Observations: len(x), Unit: unit, Warnings: warnings, Results: stats.report(), Assessment: "Review simulated losses before paper testing"}
	if len(x) < 100 || len(x)/c.Block < 30 || c.Paths < 1000 {
		report.Assessment = "Insufficient evidence for a reliable tail estimate"
	}
	if stats.breach > 0 || len(stats.ruinAt) > 0 {
		report.Assessment += " · risk thresholds crossed"
	}
	if base != nil {
		report.Baseline = map[string]any{"name": base.run.Name, "source_sha256": base.rec.InputHash, "results": benchmark.report(), "outperformance": float64(wins) / float64(c.Paths), "excess_pct": pathDist(excess)}
	}
	// Reports are immutable. Re-running the same request replaces its timestamp only.
	report.ID = sim.Hash([]any{report.Schema, run.ID, report.Hash, report.Engine, c, report.Results, report.Baseline})
	return report, nil
}

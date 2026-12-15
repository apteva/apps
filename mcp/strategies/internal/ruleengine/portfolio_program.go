package ruleengine

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"time"

	sim "github.com/apteva/apps/mcp/strategies/internal/backtest"
)

// Compile a portable target rule. Portfolio construction consumes the same
// per-symbol expressions as ordinary rule targets, before venue sizing.
func portfolioProgram(s hedgeSpec, symbols []string) (*Program, error) {
	feature := func(k string) Expr { return Expr{Metric: "feature", Feature: "portfolio", Field: k} }
	score := Number(1)
	if c := s.Cross; c != nil {
		score = Number(0)
		add := func(field string, weight float64) {
			if weight == 0 {
				return
			}
			points := Operation("cs_points", feature(field))
			term := Operation("/", Operation("*", Number(weight), points), Number(float64(max(1, len(symbols)-1))))
			score = Operation("+", score, term)
		}
		if r := c.Rotation; r != nil {
			add("relative_volume", r.VolumeWeight)
		}
		add("funding", c.Funding)
		add("momentum", c.Momentum)
		if len(c.Score) > 0 {
			if s.Allocation != nil || c.Momentum != 0 || c.Funding != 0 || c.Rotation != nil && c.Rotation.VolumeWeight != 0 {
				return nil, errors.New("custom ranks replace all scoring weights in a single ranked portfolio")
			}
			var custom Expr
			d := json.NewDecoder(bytes.NewReader(c.Score))
			d.DisallowUnknownFields()
			if err := d.Decode(&custom); err != nil {
				return nil, err
			}
			if !portfolioFeatures(custom, 0) {
				return nil, errors.New("use arithmetic and portfolio features in score_expr")
			}
			score = custom
		}
	} else if s.Policy == "funding" {
		score = Operation(">", feature("carry_bps"), Number(s.MinBps))
	}
	return &Program{Version: Version, Timeframe: "4h", Timezone: "UTC", Symbols: symbols,
		Rules: []Rule{{ID: "portfolio", On: "clock", Repeat: "always", Actions: []Action{{Kind: "target", Weight: &score}}}}}, nil
}

func evaluatePortfolio(s hedgeSpec, at time.Time, symbols []string, features map[string]map[string]float64) (map[string]float64, error) {
	if len(symbols) == 0 {
		return map[string]float64{}, nil
	}
	p, err := portfolioProgram(s, symbols)
	if err != nil {
		return nil, err
	}
	if err := Validate(p); err != nil {
		return nil, err
	}
	state := &sim.State{Now: at, Features: features}
	c := context{program: p, runtime: newRuntime(p), state: state, memo: map[*Expr]map[string]float64{}, points: map[*Expr]map[string]float64{}, targetValues: map[string]float64{}}
	_, err = c.runRules(sim.Input{Type: "clock", AvailableAt: at, EventTime: at}, nil, symbols)
	if err != nil {
		return nil, err
	}
	if len(c.targetValues) != len(symbols) {
		return nil, errors.New("incomplete portfolio signals")
	}
	return c.targetValues, nil
}

func (b *hedgeBook) scoreAssets(xs []crossAsset) error {
	features := map[string]map[string]float64{}
	var symbols []string
	for _, x := range xs {
		symbols = append(symbols, x.key)
		features[x.key+"/portfolio"] = map[string]float64{"funding": math.Round(x.carry * 1e10), "funding_rate": x.carry, "quote_total": x.liquidity, "annual_vol_pct": x.vol, "momentum": x.momentum, "relative_volume": x.relative}
	}
	scores, err := evaluatePortfolio(b.Spec, b.Last, symbols, features)
	if err != nil {
		return err
	}
	for i, x := range xs {
		xs[i].score = scores[x.key]
	}
	return nil
}

// No bars, account state or arbitrary code are exposed by the feature adapter.
func portfolioFeatures(e Expr, depth int) bool {
	if depth > 16 || e.Input != nil || e.Name != "" || e.Symbol != "" || e.Offset != 0 || e.Period != 0 || e.Timeframe != "" || e.Window != "" || e.Op == "crosses_above" || e.Op == "crosses_below" {
		return false
	}
	if e.Metric != "" {
		if e.Metric != "feature" || e.Feature != "portfolio" {
			return false
		}
		switch e.Field {
		case "funding_rate", "momentum", "relative_volume", "quote_total", "annual_vol_pct":
		default:
			return false
		}
	}
	for _, a := range e.Args {
		if !portfolioFeatures(a, depth+1) {
			return false
		}
	}
	return true
}

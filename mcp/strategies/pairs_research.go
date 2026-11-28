package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"

	"github.com/apteva/apps/mcp/strategies/internal/pairs"
)

// toolStrategyPairsBuild selects distance-method pairs from captured daily
// history and compiles them into a trading-rules/1 program (Gatev, Goetzmann &
// Rouwenhorst 2006). Selection only reads formation windows that end before
// each portfolio trades; the program embeds those choices as constants.
func (a *App) toolStrategyPairsBuild(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	var symbols []string
	if raw, ok := args["symbols"].([]any); ok {
		seen := map[string]bool{}
		for _, v := range raw {
			s := strings.ToUpper(strings.TrimSpace(fmt.Sprint(v)))
			if s != "" && !seen[s] {
				seen[s] = true
				symbols = append(symbols, s)
			}
		}
	}
	if len(symbols) < 2 || len(symbols) > 500 {
		return nil, errors.New("symbols: 2-500 equities required")
	}
	parse := func(key string, def time.Time) (time.Time, error) {
		v := strings.TrimSpace(strArg(args, key))
		if v == "" {
			if def.IsZero() {
				return def, fmt.Errorf("%s required (YYYY-MM-DD)", key)
			}
			return def, nil
		}
		t, err := time.Parse("2006-01-02", v)
		if err != nil {
			return t, fmt.Errorf("%s must be YYYY-MM-DD", key)
		}
		return t, nil
	}
	start, err := parse("start_at", time.Time{})
	if err != nil {
		return nil, err
	}
	end, err := parse("end_at", time.Now().UTC().Truncate(24*time.Hour))
	if err != nil {
		return nil, err
	}
	cfg := pairs.Config{
		Start: start, End: end,
		FormationMonths: intArg(args, "formation_months", 12),
		TradingMonths:   intArg(args, "trading_months", 6),
		Pairs:           intArg(args, "pairs", 20),
		EntrySD:         floatArg(args, "entry_sd", 2),
		Gross:           floatArg(args, "gross", 1.5),
		MinTradePct:     floatArg(args, "min_trade_pct", 0.1),
		Timezone:        "America/New_York",
	}
	loc, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		return nil, err
	}
	parent, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	bars, _, source, err := captureBacktestMarketBarsAdjusted(parent, symbols, "1d", pairs.FormationStart(cfg), end.Add(24*time.Hour), "provider_adjusted")
	if err != nil {
		return nil, fmt.Errorf("capture daily history: %w", err)
	}
	closes := map[string][]pairs.Close{}
	for _, b := range bars {
		t := time.Unix(b.T, 0).In(loc)
		closes[b.Symbol] = append(closes[b.Symbol], pairs.Close{Date: t.Year()*10000 + int(t.Month())*100 + t.Day(), Close: b.C})
	}
	var missing []string
	for _, s := range symbols {
		if len(closes[s]) == 0 {
			missing = append(missing, s)
		}
	}
	portfolios, err := pairs.Select(cfg, closes)
	if err != nil {
		return nil, err
	}
	program, err := pairs.Program(cfg, portfolios)
	if err != nil {
		return nil, err
	}
	definition := map[string]any{"program": program}
	raw, err := json.Marshal(definition)
	if err != nil {
		return nil, err
	}
	var def map[string]any
	if err := json.Unmarshal(raw, &def); err != nil {
		return nil, err
	}
	if _, _, err := validateStrategyDefinition(def); err != nil {
		return nil, fmt.Errorf("generated program does not validate: %w", err)
	}
	slots := 0
	for _, p := range portfolios {
		slots += len(p.Pairs)
	}
	out := map[string]any{
		"method":        "Gatev, Goetzmann & Rouwenhorst (2006) distance method: minimum-SSD pairs over the formation window, open past entry_sd formation standard deviations, close when prices cross or the trading window ends; one portfolio starts each month.",
		"source":        source,
		"price_basis":   "provider_adjusted daily closes; the paper uses total returns, so dividends are excluded unless the source includes them",
		"portfolios":    len(portfolios),
		"pair_slots":    slots,
		"symbols_used":  program.Symbols,
		"missing":       missing,
		"leg_weight":    cfg.Gross / float64(2*cfg.TradingMonths*cfg.Pairs),
		"first":         portfolios[0],
		"last":          portfolios[len(portfolios)-1],
		"backtest_hint": fmt.Sprintf("strategy_backtest_create with start_at %s, end_at %s, simulation.shorts enabled", dateString(portfolios[0].TradeStart), end.Format("2006-01-02")),
		"program_bytes": len(raw),
		"survivor_note": "Selection draws only from the symbols you pass. A universe chosen today excludes delisted names, which biases results upward.",
	}
	if name := strings.TrimSpace(strArg(args, "name")); name != "" {
		create := map[string]any{"name": name, "description": strArg(args, "description"), "definition": def}
		for k, v := range args {
			if strings.HasPrefix(k, "_") {
				create[k] = v
			}
		}
		saved, err := a.toolStrategyCreate(ctx, create)
		if err != nil {
			return nil, err
		}
		out["strategy"] = saved.(map[string]any)["strategy"]
	} else {
		out["definition"] = def
	}
	return out, nil
}

func dateString(ymd int) string {
	return fmt.Sprintf("%04d-%02d-%02d", ymd/10000, ymd/100%100, ymd%100)
}

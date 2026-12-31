package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	sdk "github.com/apteva/app-sdk"
	sim "github.com/apteva/apps/mcp/strategies/internal/backtest"
	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
	"net/http"
	"strings"
	"time"
)

// The template uses one underlying unit on either side. Generic ratio baskets
// can instead be supplied explicitly. Trading validates and owns the book.
func hedgeTemplate(args map[string]any) (map[string]any, error) {
	raw, err := json.Marshal(args["spec"])
	if err != nil {
		return nil, err
	}
	var spec map[string]any
	if err = json.Unmarshal(raw, &spec); err != nil || spec == nil {
		return nil, errors.New("supply a paper spec")
	}
	if _, custom := spec["groups"]; custom {
		if args["symbols"] != nil {
			return nil, errors.New("use symbols or explicit groups")
		}
		return spec, nil
	}
	ranked := spec["policy"] == "rank"
	limit := 16
	if ranked {
		limit = 100
	}
	var symbols []string
	raw, err = json.Marshal(args["symbols"])
	if err != nil || json.Unmarshal(raw, &symbols) != nil || len(symbols) < 1 || len(symbols) > limit {
		return nil, errors.New("choose 1–16 matched symbols or up to 100 for rank")
	}
	groups := []any{}
	for _, sym := range symbols {
		sym = strings.ToUpper(strings.TrimSpace(sym))
		if ranked {
			groups = append(groups, map[string]any{"name": sym, "step": 1e-6, "legs": []any{map[string]any{"kind": "perp", "symbol": sym, "ratio": 1}}})
			continue
		}
		groups = append(groups, map[string]any{"name": sym, "neutral": true, "step": 0.000001, "legs": []any{
			map[string]any{"kind": "spot", "symbol": sym, "ratio": 1}, map[string]any{"kind": "perp", "symbol": sym, "ratio": -1},
		}})
	}
	spec["groups"] = groups
	if _, ok := spec["policy"]; !ok {
		spec["policy"] = "funding"
	}
	return spec, nil
}

type hedgeSeries struct {
	State struct {
		Name   string    `json:"book"`
		Model  string    `json:"model"`
		Hash   string    `json:"sha256"`
		Status string    `json:"status"`
		Mode   string    `json:"mode"`
		Start  time.Time `json:"start"`
		Last   time.Time `json:"last"`
		Spec   struct {
			Capital float64 `json:"capital"`
		} `json:"spec"`
	} `json:"state"`
	Equity []float64 `json:"equity"`
}

func (data *hedgeSeries) paths(call context.Context, c pathConfig) (*pathReport, error) {
	if c.Method == "" {
		c.Method = "block"
	}
	if c.Method != "block" || c.Baseline != 0 {
		return nil, errors.New("hedges sample linked daily net returns in blocks")
	}
	s := data.State
	if s.Model != "paper-basket/1" || s.Mode != "history" || s.Status != "completed" || s.Hash == "" || len(data.Equity) < 3 || data.Equity[0] != s.Spec.Capital || s.Spec.Capital <= 0 || s.Last.Sub(s.Start) != time.Duration(len(data.Equity)-1)*24*time.Hour {
		return nil, errors.New("need complete non-liquidated history and at least two daily returns")
	}
	series := &pathSource{run: &BacktestRun{Name: s.Name, StrategyVersion: 1, StartAt: s.Start.Format(time.RFC3339), EndAt: s.Last.Format(time.RFC3339)}, rec: &simulationRecord{InputHash: s.Hash}}
	series.rec.Spec.Config.StartingCash = s.Spec.Capital
	for j, v := range data.Equity[1:] {
		if !finite(v) || v <= 0 {
			return nil, errors.New("invalid or exhausted hedge equity")
		}
		series.returns = append(series.returns, v/data.Equity[j]-1)
	}
	r, err := series.simulate(call, nil, "", c)
	if err != nil {
		return nil, err
	}
	r.Unit = "days"
	r.Warnings = append(r.Warnings, "Linked daily positions, funding and trading costs in USDT. Resampling does not rerun fills or maintenance checks.")
	r.Engine = sim.Hash([]string{r.Engine, s.Model})
	r.ID = sim.Hash([]any{r.Schema, r.Hash, r.Engine, r.Config, r.Results})
	return r, nil
}
func hedgeAction(call context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	if sdk.CurrentEnvironmentID() != "" {
		return nil, errors.New("paper hedges unavailable in replay environments")
	}
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	action := strArg(args, "action")
	id := strArg(args, "book")
	req := map[string]any{"action": action, "book": id, "_project_id": pid}
	switch action {
	case "python_study", "python_studies":
		return pythonStudyAction(app, pid, args)
	case "python_library":
		return pythonLibrary(app.AppDB(), pid)
	case "python_save":
		return savePython(call, app.AppDB(), pid, args)
	case "backtest", "start", "market":
		spec, err := hedgeTemplate(args)
		if err != nil {
			return nil, err
		}
		spec, window, err := rules.CompilePortfolio(spec)
		if err != nil {
			return nil, err
		}
		if err := checkPythonSpec(app, pid, spec); err != nil {
			return nil, err
		}
		if action == "backtest" {
			req["replay_book"] = strArg(args, "replay_book")
		}
		req["window"] = window
		req["spec"] = spec
		req["start"] = strArg(args, "start")
		req["end"] = strArg(args, "end")
	case "health":
		req["action"] = "get"
		var checkpoint struct {
			State rules.PaperBook `json:"state"`
		}
		if err := callTrading(app, "hedge_sync", req, &checkpoint); err != nil {
			return nil, err
		}
		if py := checkpoint.State.Spec.Python; py != nil {
			if _, err := pythonSource(app.AppDB(), pid, py.Version); err != nil {
				return nil, err
			}
		}
		return portfolioHealth(checkpoint.State, time.Now().UTC())
	case "events":
		req["after"] = int64Arg(args, "after", 0)
	case "list", "get", "pause", "resume", "retry", "series":
	case "simulate":
		select {
		case pathSlot <- struct{}{}:
			defer func() { <-pathSlot }()
		default:
			return nil, errors.New("another simulation is running")
		}
		req["action"] = "series"
		var data hedgeSeries
		if e := callTrading(app, "hedge_sync", req, &data); e != nil {
			return nil, e
		}
		raw, e := json.Marshal(args["config"])
		if e != nil {
			return nil, e
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		var c pathConfig
		if e = dec.Decode(&c); e != nil {
			return nil, e
		}
		r, e := data.paths(call, c)
		if e != nil {
			return nil, e
		}
		req["action"] = "publish"
		req["sha256"] = data.State.Hash
		req["report"] = r
		var ack struct{ Stored bool }
		if e = callTrading(app, "hedge_sync", req, &ack); e != nil {
			return nil, e
		}
		if !ack.Stored {
			return nil, errors.New("paper report was not saved")
		}
		return r, nil
	default:
		return nil, errors.New("invalid paper hedge action")
	}
	var result map[string]any
	if e := callTrading(app, "hedge_sync", req, &result); e != nil {
		return nil, e
	}
	return result, nil
}
func hedgeTool() sdk.Tool {
	props := map[string]any{}
	for _, key := range []string{"action", "book", "start", "end", "name", "source", "replay_book"} {
		props[key] = map[string]any{"type": "string"}
	}
	for _, k := range []string{"window", "delay_bars"} {
		props[k] = map[string]any{"type": "integer"}
	}
	props["params"] = map[string]any{"type": "object"}
	props["spec"] = map[string]any{"type": "object"}
	props["config"] = map[string]any{"type": "object"}
	props["after"] = map[string]any{"type": "integer"}
	props["symbols"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	return sdk.Tool{Name: "strategy_hedge", Description: "Paper only. python_study takes completed Python book and config {grid: {parameter: [values]}, train_days, test_days, folds}. python_studies lists results. python_library lists templates and saved versions. python_save takes name, source with on_bar(ctx), window, delay_bars and numeric params. For backtest or start use policy rank, empty ranking, python {version, window, delay_bars, params}. Optional replay_book reuses a completed history. Single rank books can set ranking.score_expr to a trading-rules/1 feature expression instead of scoring weights, with feature portfolio and field momentum, funding_rate, relative_volume, quote_total or annual_vol_pct. Single rank books accept ranking.rotation {volume_weight, volume_days, base_days, liquidity_days, max_markets, average_days, benchmark, switch_days, switch_pct, above_long_pct, below_long_pct, risk_days, target_vol_pct, squeeze_bars, squeeze_pct}. Rank portfolios accept spec.allocation {method: fixed or inverse_vol, risk_days, max_weight, target_vol_pct, min_strategy_return_pct, sleeves: [{name, budget, funding_weight, momentum_weight, momentum_days, direction: any, trend or reversal}]}. Put shared sizing and timing in ranking and signals only in sleeves. Optional spec.regime {days, benchmark, min_return_pct, max_return_pct, max_daily_vol_pct, min_breadth_pct, max_breadth_pct, min_markets, off_scale} filters any paper basket. Backtest (UTC start and exclusive end) or start an isolated book. Supply symbols like BTCUSDT or explicit spec.groups. Spec requires capital and gross (0–1). Policy rank uses up to 100 perpetual symbols with spec.ranking {long_count, short_count, funding_weight, momentum_weight, momentum_days, history_days, min_daily_quote, rebalance_days, volatility_days, trend_filter, exit_on_reversal, short_min_bps, delay_bars}. Negative funding weight favors low funding for longs. For matched pairs use policy funding or static, top, lookback_days, min_bps, band_bps, fee_bps, slippage_bps. Static matched pairs can use spec.static_review {days, gross_trigger} for scheduled and early size reviews. The trigger is combined gross divided by equity at each 4h close. Optional spot_fee_bps overrides fee_bps on spot. Actions health (read-only forward checkpoint validation including staged transfers and delayed bars), market (at most seven days), list, get, events, series, simulate (block config), retry, pause, resume.", InputSchema: schemaObject(props, []string{"action"}), HandlerCtx: hedgeAction}
}
func hedgeHTTP(w http.ResponseWriter, r *http.Request) {
	pid, e := resolveProjectFromRequest(r)
	if e != nil {
		httpErr(w, 400, e.Error())
		return
	}
	args := map[string]any{"action": "list"}
	if id := r.URL.Query().Get("book"); id != "" {
		args["action"] = "get"
		args["book"] = id
	}
	if r.Method == "POST" {
		args = map[string]any{}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&args) != nil || args == nil {
			httpErr(w, 400, "invalid hedge request")
			return
		}
	} else if r.Method != "GET" {
		httpErr(w, 405, "GET or POST required")
		return
	}
	args["_project_id"] = pid
	result, e := hedgeAction(r.Context(), globalCtx, args)
	if e != nil {
		httpErr(w, 400, e.Error())
		return
	}
	httpJSON(w, 200, result)
}

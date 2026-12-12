package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	sdk "github.com/apteva/app-sdk"
	sim "github.com/apteva/apps/mcp/strategies/internal/backtest"
	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
)

type paperSnapshot struct {
	Book       string          `json:"book"`
	Strategy   int64           `json:"strategy_id"`
	Version    int             `json:"version"`
	Revision   int64           `json:"revision"`
	Status     string          `json:"status"`
	Cash       float64         `json:"cash"`
	Equity     float64         `json:"equity"`
	LastBar    time.Time       `json:"last_bar"`
	Decision   time.Time       `json:"decision_at"`
	Entries    int             `json:"entries"`
	Checkpoint json.RawMessage `json:"checkpoint"`
	Spec       struct {
		Symbol     string  `json:"symbol"`
		Multiplier float64 `json:"multiplier"`
		Rate       float64 `json:"currency_rate"`
		Margin     float64 `json:"margin_fraction"`
		Timeframe  string  `json:"timeframe"`
		Zone       string  `json:"timezone"`
		Source     string  `json:"source"`
	} `json:"spec"`
	Lots []struct {
		Qty   float64 `json:"qty"`
		Price float64 `json:"price"`
	} `json:"lots"`
	Bars []struct {
		At                                       time.Time `json:"at"`
		Source                                   string    `json:"source"`
		Open, High, Low, Close, Volume, Bid, Ask float64
		Features                                 map[string]map[string]float64 `json:"features"`
	} `json:"bars"`
}

func checkPaperProgram(p *rules.Program) error {
	if p.Timeframe == "1d" || len(p.Symbols) != 1 || len(p.Schedules) != 0 || rules.RequiredBaseBars(p) > 1500 {
		return errors.New("contract paper requires one intraday symbol, no clock schedules and at most 1500 bars")
	}
	for _, r := range p.Rules {
		if r.On != "bar.close" {
			return errors.New("contract paper evaluates completed bars only")
		}
		for _, a := range r.Actions {
			if a.Kind != "enter" && a.Kind != "flatten" && a.Kind != "set" || a.OrderType != "" && a.OrderType != "market" || a.Group != "" {
				return errors.New("paper contracts support market entry, protection, set and flatten")
			}
		}
	}
	return nil
}

// Rebuild candle history from Trading's bounded observation and evaluate
// only the new close. Never route a contract order to the spot/broker path.
func paperDecision(b *paperSnapshot, p *rules.Program) (map[string]any, error) {
	if err := checkPaperProgram(p); err != nil {
		return nil, err
	}
	if len(b.Bars) == 0 || p.Timeframe != b.Spec.Timeframe || p.Timezone != b.Spec.Zone || !b.LastBar.After(b.Decision) {
		return nil, errors.New("missing or incompatible completed bar")
	}
	symbol := p.Symbols[0] // logical name remains stable across explicit rolls
	cfg := sim.Config{StartingCash: b.Cash, Contracts: map[string]sim.Contract{symbol: {Multiplier: b.Spec.Multiplier, CurrencyRate: b.Spec.Rate, MarginFraction: b.Spec.Margin}}, Costs: sim.Costs{QtyStep: 1}}
	fn, err := rules.Strategy(p, cfg)
	if err != nil {
		return nil, err
	}
	dur, err := time.ParseDuration(p.Timeframe)
	if err != nil {
		return nil, err
	}
	tape := make([]sim.Input, 0, len(b.Bars))
	for _, f := range b.Bars {
		tape = append(tape, sim.Input{ID: f.At.String(), Type: "market.bar.close", Source: f.Source, Symbol: symbol, EventTime: f.At.Add(-dur), AvailableAt: f.At, Metadata: map[string]string{"timeframe": p.Timeframe}, Data: map[string]float64{"open": f.Open, "high": f.High, "low": f.Low, "price": f.Close, "volume": f.Volume}})
	}
	tape = rules.EvaluationInputs(p, tape)
	sim.SortInputs(tape)
	f := b.Bars[len(b.Bars)-1]
	if !f.At.Equal(b.LastBar) {
		return nil, errors.New("stale bar")
	}
	s := &sim.State{Now: f.At, Cash: b.Cash, Quotes: map[string]sim.Quote{symbol: {Price: f.Close, Bid: f.Bid, Ask: f.Ask, At: f.At}}, Positions: map[string]sim.Position{}, Features: map[string]map[string]float64{}, Tape: tape, Cursor: len(tape), StrategyState: b.Checkpoint}
	for name, fields := range f.Features {
		s.Features[symbol+"/"+name] = fields
	}
	var pos sim.Position
	for _, l := range b.Lots {
		pos.AvgCost += l.Price * l.Qty
		pos.Qty += l.Qty
	}
	if pos.Qty != 0 {
		pos.AvgCost /= pos.Qty
		s.Positions[symbol] = pos
	}
	for j := 0; j < b.Entries; j++ {
		s.Orders = append(s.Orders, &sim.Order{Symbol: symbol, FirstFillAt: f.At, Status: "filled"})
	}
	commands, err := fn(s, tape[len(tape)-1])
	if err != nil {
		return nil, err
	}
	args := map[string]any{"action": "decision", "book": b.Book, "revision": b.Revision, "checkpoint": json.RawMessage(s.StrategyState)}
	for _, cmd := range commands {
		if cmd.Report != nil {
			args["note"] = fmt.Sprint(cmd.Report)
		}
		o := cmd.Order
		if o == nil {
			continue
		}
		if args["intent"] != nil {
			return nil, errors.New("only one intent per contract close")
		}
		if o.ReduceOnly {
			args["intent"] = map[string]any{"side": "flatten"}
			continue
		}
		i := map[string]any{"side": o.Side, "qty": o.Qty}
		if x := o.Protection; x != nil {
			i["stop"] = x.StopPrice
			i["target"] = x.TargetPrice
			i["stop_pct"] = x.StopPct
			i["target_pct"] = x.TargetPct
			i["trail"] = x.TrailDistancePct
			i["activation"] = x.TrailActivationPct
			i["reward_risk"] = x.RewardRisk
		}
		args["intent"] = i
	}
	return args, nil
}

func contractAssign(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	if sdk.CurrentEnvironmentID() != "" {
		return nil, errors.New("contract paper disabled in replay")
	}
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	book := strArg(args, "book")
	st, err := dbGetStrategy(ctx.AppDB(), pid, int64Arg(args, "strategy_id", 0))
	if err != nil {
		return nil, err
	}
	if st == nil || st.Status == "archived" {
		return nil, errors.New("strategy unavailable")
	}
	def, err := parseStrategyDefinition(st.Definition)
	if err != nil {
		return nil, err
	}
	if err = checkPaperProgram(def.Program); err != nil {
		return nil, err
	}
	spec, ok := args["spec"].(map[string]any)
	if !ok || spec["symbol"] != def.Universe[0] || spec["timeframe"] != def.Cadence || spec["timezone"] != def.Program.Timezone {
		return nil, errors.New("spec must match strategy symbol, timeframe and timezone")
	}
	var b paperSnapshot
	err = callTrading(ctx, "contract_sync", map[string]any{"action": "create", "_project_id": pid, "book": book, "strategy_id": st.ID, "version": st.Version, "spec": spec}, &b)
	if err != nil {
		return nil, err
	}
	if b.Book != book || b.Strategy != st.ID || b.Version != st.Version {
		return nil, errors.New("contract binding mismatch")
	}
	_, err = ctx.AppDB().Exec("INSERT INTO contract_subscriptions(project,book,strategy_id,version) VALUES(?,?,?,?) ON CONFLICT(project,book) DO UPDATE SET strategy_id=excluded.strategy_id, version=excluded.version", pid, book, st.ID, st.Version)
	return b, err
}
func contractList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	var res map[string]any
	err = callTrading(ctx, "contract_sync", map[string]any{"action": "list", "_project_id": pid}, &res)
	if err != nil {
		return nil, err
	}
	rows, err := ctx.AppDB().Query("SELECT book,last_error FROM contract_subscriptions WHERE project=? AND last_error<>''", pid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	issues := map[string]string{}
	for rows.Next() {
		var name, msg string
		if err = rows.Scan(&name, &msg); err != nil {
			return nil, err
		}
		issues[name] = msg
	}
	res["issues"] = issues
	return res, rows.Err()
}
func contractStep(ctx *sdk.AppCtx, pid string, head paperSnapshot) error {
	st, err := dbGetStrategyVersion(ctx.AppDB(), pid, head.Strategy, head.Version)
	if err != nil {
		return err
	}
	if st == nil || st.Status == "archived" {
		return errors.New("paper assignment strategy unavailable")
	}
	def, err := parseStrategyDefinition(st.Definition)
	if err != nil {
		return err
	}
	var b paperSnapshot
	if err = callTrading(ctx, "contract_sync", map[string]any{"action": "read", "_project_id": pid, "book": head.Book}, &b); err != nil {
		return err
	}
	if b.Strategy != head.Strategy || b.Version != head.Version || b.Book != head.Book {
		return errors.New("paper binding changed")
	}
	decision, err := paperDecision(&b, def.Program)
	if err != nil {
		return err
	}
	decision["_project_id"] = pid
	var result map[string]any
	return callTrading(ctx, "contract_sync", decision, &result)
}
func contractsTick(call context.Context, ctx *sdk.AppCtx) error {
	if sdk.CurrentEnvironmentID() != "" {
		return nil
	}
	pid, err := resolveProjectFromArgs(nil)
	if err != nil {
		return nil
	}
	var count int
	if err = ctx.AppDB().QueryRow("SELECT COUNT(*) FROM contract_subscriptions WHERE project=?", pid).Scan(&count); err != nil || count == 0 {
		return err
	}
	var res struct {
		Books []paperSnapshot `json:"books"`
	}
	if err = callTrading(ctx, "contract_sync", map[string]any{"action": "list", "_project_id": pid}, &res); err != nil {
		return err
	}
	for _, h := range res.Books {
		if h.Status != "active" || !h.LastBar.After(h.Decision) {
			continue
		}
		var n int
		if err = ctx.AppDB().QueryRow("SELECT COUNT(*) FROM contract_subscriptions WHERE project=? AND book=? AND strategy_id=? AND version=?", pid, h.Book, h.Strategy, h.Version).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		msg := ""
		if e := contractStep(ctx, pid, h); e != nil {
			msg = e.Error()
		}
		if _, err = ctx.AppDB().Exec("UPDATE contract_subscriptions SET last_error=? WHERE project=? AND book=? AND last_error<>?", msg, pid, h.Book, msg); err != nil {
			return err
		}
	}
	return nil
}
func contractRoutes(w http.ResponseWriter, r *http.Request) {
	pid, e := resolveProjectFromRequest(r)
	if e != nil {
		httpErr(w, 400, e.Error())
		return
	}
	args := map[string]any{}
	var result any
	switch r.Method {
	case "GET":
		result, e = contractList(globalCtx, map[string]any{"_project_id": pid})
	case "POST":
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&args) != nil || args == nil {
			httpErr(w, 400, "invalid assignment")
			return
		}
		args["_project_id"] = pid
		result, e = contractAssign(globalCtx, args)
	default:
		httpErr(w, 405, "GET or POST required")
		return
	}
	if e != nil {
		httpErr(w, 400, e.Error())
		return
	}
	httpJSON(w, 200, result)
}

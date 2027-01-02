package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
	arb "github.com/apteva/apps/mcp/strategies/internal/venuearb"
)

// Entry-level taker fees in basis points. Venues change these and they depend
// on volume and region, so every spec can override them.
var defaultVenueFees = map[string]float64{
	"binance:spot": 10, "binance:perp": 5, "bybit:spot": 10, "bybit:perp": 5.5, "okx:spot": 10, "okx:perp": 5,
	"hyperliquid:perp": 4.5, "kraken:spot": 40, "coinbase:spot": 60, "bitflyer:spot": 15, "upbit:spot": 5,
	"binanceus:spot": 10, "aster:perp": 4, "kucoin:spot": 10, "kucoin:perp": 6, "gate:spot": 20, "gate:perp": 5,
	"mexc:spot": 8, "mexc:perp": 4, "bitget:spot": 10, "bitget:perp": 6, "htx:spot": 20, "htx:perp": 6,
	"kraken:perp": 5, "bitstamp:spot": 40, "bitfinex:spot": 20, "cryptocom:spot": 50, "coinone:spot": 20,
	"bitbank:spot": 12, "bitvavo:spot": 25, "whitebit:spot": 10, "whitebit:perp": 5.5, "poloniex:spot": 20,
	"xt:spot": 20, "bingx:spot": 10, "bingx:perp": 5, "btcturk:spot": 20, "bitso:spot": 65, "luno:spot": 60,
	"phemex:perp": 6, "dydx:perp": 5, "lighter:perp": 0, "lighter:spot": 0, "hyperliquid:spot": 7,
	// A swap quote already includes the pool fee.
	"uniswap-base:swap": 0,
}

func venueFees(extra map[string]float64) map[string]float64 {
	out := map[string]float64{}
	for k, v := range defaultVenueFees {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// bookFees keeps only the fees a book can use, so the record stays readable.
func bookFees(spec arb.VenueSpec, extra map[string]float64) map[string]float64 {
	all, used := venueFees(extra), map[string]float64{}
	for _, k := range spec.Markets() {
		m, _ := arb.ParseVenueMarket(k)
		if f, ok := all[m.Venue+":"+m.Kind]; ok || m.Kind == "swap" { // a swap quote includes the pool fee
			used[m.Venue+":"+m.Kind] = f
		}
	}
	return used
}

var arbitrageSlot = make(chan struct{}, 1)

func arbitrageTick(ctx context.Context, app *sdk.AppCtx) error {
	if sdk.CurrentEnvironmentID() != "" {
		return nil
	}
	pid, err := resolveProjectFromArgs(nil)
	if err != nil {
		return nil
	}
	select {
	case arbitrageSlot <- struct{}{}:
		defer func() { <-arbitrageSlot }()
	default:
		return nil
	}
	return processArbitrage(ctx, func(args map[string]any, out any) error {
		args["_project_id"] = pid
		return callTrading(app, "venue_sync", args, out)
	})
}

// processArbitrage evaluates books until nothing is due or the tick is spent.
func processArbitrage(ctx context.Context, rpc paperRPC) error {
	stop := time.Now().Add(8 * time.Second)
	// One broken book must not keep the others from running.
	skip, problems := []string{}, []error{}
	for time.Now().Before(stop) {
		var next struct {
			State *arb.VenueBook `json:"state"`
		}
		if err := rpc(map[string]any{"action": "next", "skip": skip}, &next); err != nil {
			return errors.Join(append(problems, err)...)
		}
		if next.State == nil {
			break
		}
		if err := advanceArbitrage(ctx, next.State, rpc); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			problems = append(problems, fmt.Errorf("%s: %w", next.State.Book, err))
			skip = append(skip, next.State.Book)
		}
	}
	return errors.Join(problems...)
}

func advanceArbitrage(ctx context.Context, b *arb.VenueBook, rpc paperRPC) error {
	revision := b.Revision
	call := func(action string, args map[string]any, out any) error {
		args["action"], args["book"], args["revision"] = action, b.Book, revision
		return rpc(args, out)
	}
	fail := func(err error) error {
		var ack map[string]any
		return errors.Join(err, call("fail", map[string]any{"message": err.Error()}, &ack))
	}
	if b.Model != arb.VenueModel {
		return fail(fmt.Errorf("Trading uses %s and Strategies uses %s; update both apps", b.Model, arb.VenueModel))
	}
	var tape struct {
		Data []byte `json:"data"`
	}
	if err := call("tape", map[string]any{}, &tape); err != nil {
		return err
	}
	var frames []arb.VenueFrame
	if err := rules.OpenPacket(tape.Data, &frames, 64<<20); err != nil {
		return fail(err)
	}
	if len(frames) == 0 {
		return nil
	}
	plan, err := arb.Run(ctx, b, frames)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err() // a shutdown is not a fault of the book
		}
		return fail(err)
	}
	blob, err := rules.SealPacket(plan)
	if err != nil {
		return fail(err)
	}
	var ack struct{ Committed bool }
	if err := call("commit", map[string]any{"data": base64.StdEncoding.EncodeToString(blob)}, &ack); err != nil {
		if strings.Contains(err.Error(), "stale revision") {
			return nil // paused or changed meanwhile; the next tick rereads it
		}
		return fail(err)
	}
	if !ack.Committed {
		return errors.New("Trading did not confirm the paper commit")
	}
	return nil
}

func decodeStrict(v any, out any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(out)
}

func arbitrageAction(app *sdk.AppCtx, args map[string]any) (any, error) {
	if sdk.CurrentEnvironmentID() != "" {
		return nil, errors.New("arbitrage books are unavailable in replay environments")
	}
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	action := strArg(args, "action")
	req := map[string]any{"action": action, "book": strArg(args, "book"), "_project_id": pid}
	if (action == "start" || action == "backtest" || action == "replay" || action == "resume") && strings.HasPrefix(strings.ToLower(strArg(args, "book")), autoPrefix) {
		return nil, errors.New("names starting with auto- belong to the automatic trader")
	}
	switch action {
	case "gap_comparison":
		return compareReport(app.AppDB(), pid, time.Now().UTC())
	case "gap_comparison_start", "gap_comparison_stop":
		if args["config"] != nil {
			return nil, errors.New("comparison uses fixed paper settings")
		}
		return switchComparison(app.AppDB(), pid, action == "gap_comparison_start", time.Now().UTC())
	case "depth_gap_auto":
		return reportAutoAccount(app.AppDB(), pid, time.Now().UTC(), depthGap)
	case "depth_gap_auto_start", "depth_gap_auto_stop":
		return switchAutoAccount(app.AppDB(), pid, action == "depth_gap_auto_start", args["config"], time.Now().UTC(), depthGap)
	case "eur_gap_auto":
		return reportAutoAccount(app.AppDB(), pid, time.Now().UTC(), euroGap)
	case "eur_gap_auto_start", "eur_gap_auto_stop":
		return switchAutoAccount(app.AppDB(), pid, action == "eur_gap_auto_start", args["config"], time.Now().UTC(), euroGap)
	case "gap_auto":
		return reportAutoAccount(app.AppDB(), pid, time.Now().UTC(), usdGap)
	case "gap_auto_start", "gap_auto_stop":
		return switchAutoAccount(app.AppDB(), pid, action == "gap_auto_start", args["config"], time.Now().UTC(), usdGap)
	case "auto":
		return autoReport(app.AppDB(), pid, time.Now().UTC())
	case "auto_start", "auto_stop":
		return autoSwitch(app.AppDB(), pid, action == "auto_start", args["config"], time.Now().UTC())
	case "scan":
		c, err := readScanConfig(args["config"], 72)
		if err != nil {
			return nil, err
		}
		var latest struct{ Frame *arb.VenueFrame }
		req["action"] = "latest"
		if err := callTrading(app, "venue_sync", req, &latest); err != nil {
			return nil, err
		}
		if latest.Frame == nil {
			return map[string]any{"opportunities": []any{}, "note": "nothing recorded yet; turn on recording first"}, nil
		}
		fees := venueFees(c.Fees)
		found, err := arb.Scan(*latest.Frame, fees, c.Notional, c.Horizon)
		if err != nil {
			return nil, err
		}
		return map[string]any{"at": latest.Frame.At, "age_seconds": int(time.Since(latest.Frame.At).Seconds()), "opportunities": found, "notional_usd": c.Notional, "horizon_hours": c.Horizon, "fee_bps": fees,
			"note": "Net is after fees, spread, visible depth and network cost. It excludes transfers, delays and failed legs, which only a book models."}, nil
	case "opportunities":
		c, err := readScanConfig(args["config"], wideHours)
		if err != nil {
			return nil, err
		}
		out, err := wideReport(app.AppDB(), pid, c.Fees, c.Notional, c.Horizon)
		if err != nil {
			return nil, err
		}
		var cover map[string]any
		req["action"] = "coverage"
		if err := callTrading(app, "venue_sync", req, &cover); err != nil {
			return nil, err
		}
		out["coverage"] = cover
		return out, nil
	case "start", "backtest", "replay":
		var spec arb.VenueSpec
		if err := decodeStrict(args["spec"], &spec); err != nil {
			return nil, err
		}
		spec.Fees = bookFees(spec, spec.Fees)
		if err := spec.Normalize(); err != nil {
			return nil, err
		}
		if action == "start" && spec.Policy == "move" {
			for _, route := range spec.Routes {
				a, _ := arb.ParseVenueMarket(route.A)
				b, _ := arb.ParseVenueMarket(route.B)
				if a.Quote != b.Quote {
					return nil, errors.New("cross-currency moves require an executable conversion book")
				}
			}
		}
		req["action"], req["spec"] = "create", spec
		req["mode"] = map[string]string{"start": "forward", "backtest": "history", "replay": "replay"}[action]
		req["start"], req["end"] = strArg(args, "start"), strArg(args, "end")
	case "record", "wide_start":
		if args["config"] != nil {
			req["config"] = args["config"]
		}
	case "events":
		req["after"] = int64Arg(args, "after", 0)
	case "catalog", "coverage", "wide_stop", "stop_recording", "status", "latest", "list", "get", "equity", "pause", "resume":
	default:
		return nil, errors.New("invalid arbitrage action")
	}
	var out map[string]any
	if err := callTrading(app, "venue_sync", req, &out); err != nil {
		return nil, err
	}
	if action == "catalog" {
		out["fee_bps"] = defaultVenueFees
	}
	return out, nil
}

func arbitrageTool() sdk.Tool {
	props := map[string]any{"after": map[string]any{"type": "integer"}, "spec": map[string]any{"type": "object"}, "config": map[string]any{"type": "object"}}
	for _, k := range []string{"action", "book", "start", "end"} {
		props[k] = map[string]any{"type": "string"}
	}
	return sdk.Tool{Name: "strategy_arbitrage", Description: `Paper only; no order can reach a real venue. Find and test price or funding differences between crypto venues. Market keys look like binance:perp:BTC-USDT, bitflyer:spot:BTC-JPY or uniswap-base:swap:ETH-USDC.
Actions: wide_start (config {interval_seconds}) follows every coin on every exchange and the main chains, found automatically, and wide_stop ends it; opportunities (config {notional_usd, horizon_hours, fee_bps}) lists what that found with checked order books, one week of funding, wallet state and contract match, graded good, check or blocked with reasons; coverage lists exchanges and errors; catalog (venues, default fees); record (config {markets, interval_seconds, retain_days}, omit for defaults) and stop_recording; status; scan (config {notional_usd, horizon_hours, fee_bps}) ranks current differences after costs; backtest (funding and carry policies, start and exclusive end as YYYY-MM-DD, up to 90 days, hourly prices with settled funding); replay (any policy, RFC 3339 start and end inside recorded data); start (live paper); list, get, events, equity, pause (closes first), resume.
gap_comparison_start, gap_comparison and gap_comparison_stop manage matched standard and conservative EUR 1000 paper accounts. No config.
depth_gap_auto_start, depth_gap_auto and depth_gap_auto_stop control the independent EUR 1000 liquidity-filtered KuCoin and Bitget paper account with modeled token fee discounts. No config.
eur_gap_auto_start starts a separate fixed EUR 1000 equivalent gap paper test without config. eur_gap_auto reports net closed results by 30-day period. eur_gap_auto_stop stops only that test.
gap_auto_start starts the independent price-gap paper account (same options as auto_start, max_open must be zero). gap_auto reports only this account. gap_auto_stop closes only this account.
auto_start (config {notional_usd, max_open, max_gaps, horizon_hours, min_net_bps, min_minutes}) runs the automatic paper trader: it keeps opening the best funding and carry results graded good, one per coin, and closes each when its funding turns. In up to max_gaps separate slots it also takes good price gaps: buy, send the coins, sell at the price on arrival. auto reports its trades, profit and return per day; auto_stop closes everything. It needs wide_start.
spec: policy funding (long one perpetual, short another), carry (buy the coin on a, short a perpetual on b; one venue may do both) gap (buy on one venue, sell inventory held on the other) or move (buy on a, send the coins over lanes[0], sell on b; optional lanes[1] returns the proceeds); accounts [{venue, currency, amount}] with separate balances per venue; routes [{name, a, b}]; notional_usd; entry_bps, exit_bps; horizon_hours, smoothing_hours, min_hold_hours, max_hold_hours, cooldown_minutes; max_open; lanes [{from, to, currency, to_currency, fee_flat, fee_bps, minutes, min, max}] for transfers; fee_bps {"venue:kind": taker}; latency_ms, leg_delay_ms, max_quote_age_ms, max_slippage_bps, max_attempts; leg_failure_pct and seed to inject failed legs; initial_margin, maintenance_margin, max_loss_pct.
Profit is measured against holding the starting accounts.`, InputSchema: schemaObject(props, []string{"action"}), HandlerCtx: func(_ context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
		return arbitrageAction(app, args)
	}}
}

func arbitrageHTTP(w http.ResponseWriter, r *http.Request) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	args := map[string]any{}
	switch r.Method {
	case http.MethodGet:
		args["action"] = "list"
		for _, k := range []string{"action", "book"} {
			if v := r.URL.Query().Get(k); v != "" {
				args[k] = v
			}
		}
		config := map[string]any{}
		for _, k := range []string{"notional_usd", "horizon_hours"} {
			if v, err := strconv.ParseFloat(r.URL.Query().Get(k), 64); err == nil {
				config[k] = v
			}
		}
		if len(config) > 0 {
			args["config"] = config
		}
		switch strArg(args, "action") {
		case "auto", "gap_auto", "eur_gap_auto", "depth_gap_auto", "gap_comparison", "catalog", "coverage", "opportunities", "status", "latest", "scan", "list", "get", "events", "equity":
		default:
			httpErr(w, 405, "POST required")
			return
		}
	case http.MethodPost:
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&args) != nil || args == nil {
			httpErr(w, 400, "invalid arbitrage request")
			return
		}
	default:
		httpErr(w, 405, "GET or POST required")
		return
	}
	args["_project_id"] = pid
	out, err := arbitrageAction(globalCtx, args)
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	httpJSON(w, 200, out)
}

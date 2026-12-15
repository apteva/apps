package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	sdk "github.com/apteva/app-sdk"
	"net/http"
	"strconv"
	"time"
)

var pathSlot = make(chan struct{}, 1)

func pathList(db *sql.DB, pid string, run, portfolio, strategy int64) ([]json.RawMessage, error) {
	rows, err := db.Query("SELECT report FROM path_reports WHERE project=? AND (?=0 OR run_id=?) AND (?=0 OR portfolio_id=?) AND (?=0 OR strategy_id=?) ORDER BY rowid DESC LIMIT 20", pid, run, run, portfolio, portfolio, strategy, strategy)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []json.RawMessage{}
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		list = append(list, json.RawMessage(raw))
	}
	return list, rows.Err()
}
func pathAction(call context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "source_backtest_id", 0)
	if id <= 0 {
		return nil, errors.New("source_backtest_id required")
	}
	db := ctx.AppDB()
	if strArg(args, "action") == "list" {
		list, e := pathList(db, pid, id, 0, 0)
		return map[string]any{"reports": list}, e
	}
	if strArg(args, "action") != "run" || sdk.CurrentEnvironmentID() != "" {
		return nil, errors.New("choose run or list outside replay environments")
	}
	select {
	case pathSlot <- struct{}{}:
		defer func() { <-pathSlot }()
	default:
		return nil, errors.New("simulation already running, retry when complete")
	}
	raw, err := json.Marshal(args["config"])
	if err != nil {
		return nil, err
	}
	var c pathConfig
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&c); err != nil {
		return nil, err
	}
	src, err := pathLoad(db, pid, id)
	if err != nil {
		return nil, err
	}
	pf, err := tradingPortfolio(ctx, pid, src.run.PortfolioID)
	if err != nil {
		return nil, err
	}
	if pf == nil || pf.Mode != "paper" || pf.LiveArmed || pf.BrokerSlug != "" || pf.ExecutionEnvironment != "simulation" {
		return nil, errors.New("choose a simulation-only paper portfolio")
	}
	deadline, cancel := context.WithTimeout(call, 45*time.Second)
	defer cancel()
	report, err := src.simulate(deadline, db, pid, c)
	if err != nil {
		return nil, err
	}
	raw, err = json.Marshal(report)
	if err != nil {
		return nil, err
	}
	_, err = db.Exec("INSERT OR REPLACE INTO path_reports(project,run_id,portfolio_id,strategy_id,id,report) VALUES(?,?,?,?,?,?)", pid, id, pf.ID, report.Strategy, report.ID, string(raw))
	if err != nil {
		return nil, err
	}
	result := map[string]any{"report": report, "published": false}
	var ack struct {
		ID string `json:"id"`
	}
	err = callTrading(ctx, "paper_risk_publish", map[string]any{"_project_id": pid, "portfolio_id": pf.ID, "report": json.RawMessage(raw)}, &ack)
	if err != nil || ack.ID != report.ID {
		result["warning"] = "Stored in Strategies only. Check the Trading binding and rerun to publish."
	} else {
		result["published"] = true
	}
	return result, nil
}
func pathHTTP(w http.ResponseWriter, r *http.Request) {
	pid, e := resolveProjectFromRequest(r)
	if e != nil {
		httpErr(w, 400, e.Error())
		return
	}
	args := map[string]any{}
	switch r.Method {
	case "GET":
		id, _ := strconv.ParseInt(r.URL.Query().Get("source_backtest_id"), 10, 64)
		args["source_backtest_id"] = id
		args["action"] = "list"
	case "POST":
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&args) != nil || args == nil {
			httpErr(w, 400, "expected JSON request")
			return
		}
		args["action"] = "run"
	default:
		httpErr(w, 405, "GET or POST required")
		return
	}
	args["_project_id"] = pid
	out, e := pathAction(r.Context(), globalCtx, args)
	if e != nil {
		httpErr(w, 400, e.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}
func pathTool() sdk.Tool {
	return sdk.Tool{Name: "strategy_simulations", Description: "Paper only. Run or list risk reports from a completed rule backtest. Methods shuffle (fixed P&L permutation), trades (bootstrap), block (session returns, optional matched baseline_id), portfolio (weights by symbol, optional independent), replay (randomized sessions through rules). Replay uses source horizon and scale 1. Floor is percent of initial capital. Results are conditional, never authorize live trading.", InputSchema: schemaObject(map[string]any{
		"action":             map[string]any{"type": "string", "enum": []string{"run", "list"}},
		"source_backtest_id": map[string]any{"type": "integer"},
		"config": map[string]any{"type": "object", "properties": map[string]any{
			"method": map[string]any{"type": "string", "enum": []string{"shuffle", "trades", "block", "portfolio", "replay"}},
			"paths":  map[string]any{"type": "integer"}, "horizon": map[string]any{"type": "integer"}, "seed": map[string]any{"type": "integer"}, "block": map[string]any{"type": "integer"}, "scale": map[string]any{"type": "number"}, "floor_pct": map[string]any{"type": "number"}, "drawdown_pct": map[string]any{"type": "number"}, "baseline_id": map[string]any{"type": "integer"}, "independent": map[string]any{"type": "boolean"}, "weights": map[string]any{"type": "object"}}},
	}, []string{"action", "source_backtest_id"}), HandlerCtx: pathAction}
}

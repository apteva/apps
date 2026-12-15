package main

import (
	"context"
	"encoding/json"
	"errors"
	sdk "github.com/apteva/app-sdk"
	"net/http"
	"strconv"
)

// Trading stores view-only copies. No report can create an order, change a
// policy, or affect the account's performance ledger.
func reportPortfolio(ctx *sdk.AppCtx, pid string, id int64) error {
	p, e := dbGetPortfolio(ctx.AppDB(), pid, id)
	if e != nil || p == nil || p.Mode != "paper" || p.LiveArmed || p.BrokerSlug != "" || p.ExecutionEnvironment != "simulation" {
		return errors.New("simulation portfolio required")
	}
	return nil
}
func publishPaperRisk(call context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	caller, pid, err := appReadCaller(call, args)
	if err != nil {
		return nil, err
	}
	if err = requireStrategiesCaller(call); err != nil {
		return nil, err
	}
	if sdk.CurrentEnvironmentID() != "" {
		return nil, errors.New("publishing disabled in replay")
	}
	portfolio := int64Arg(args, "portfolio_id", 0)
	if err = reportPortfolio(ctx, pid, portfolio); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(args["report"])
	var r struct {
		ID, Schema string
		Portfolio  int64 `json:"portfolio_id"`
		Run        int64 `json:"source_backtest_id"`
		Config     struct {
			Paths  int
			Method string
		}
		Results struct {
			Fan        [][4]float64
			Loss, Ruin float64
		}
	}
	if err != nil || len(raw) > 96<<10 || json.Unmarshal(raw, &r) != nil || r.Portfolio != portfolio || r.Run <= 0 || r.Schema != "paper-paths/1" || len(r.ID) != 64 || r.Config.Paths < 2 || r.Config.Method == "" || len(r.Results.Fan) < 2 || r.Results.Loss < 0 || r.Results.Loss > 1 || r.Results.Ruin < 0 || r.Results.Ruin > 1 {
		return nil, errors.New("invalid or oversized paper report")
	}
	_, err = ctx.AppDB().Exec("INSERT OR REPLACE INTO paper_risk_reports(project,portfolio_id,owner,id,report) VALUES(?,?,?,?,?)", pid, portfolio, caller.AppInstallID, r.ID, string(raw))
	return map[string]any{"id": r.ID}, err
}
func paperRisk(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, e := resolveProjectFromArgs(args)
	if e != nil {
		return nil, e
	}
	id := int64Arg(args, "portfolio_id", 0)
	if e = reportPortfolio(ctx, pid, id); e != nil {
		return nil, e
	}
	rows, e := ctx.AppDB().Query("SELECT report FROM paper_risk_reports WHERE project=? AND portfolio_id=? ORDER BY rowid DESC LIMIT 20", pid, id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	list := []json.RawMessage{}
	for rows.Next() {
		var raw string
		if e = rows.Scan(&raw); e != nil {
			return nil, e
		}
		list = append(list, json.RawMessage(raw))
	}
	return map[string]any{"reports": list}, rows.Err()
}
func paperRiskHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		httpErr(w, 405, "read only")
		return
	}
	pid, e := resolveProjectFromRequest(r)
	if e != nil {
		httpErr(w, 400, e.Error())
		return
	}
	id, _ := strconv.ParseInt(r.URL.Query().Get("portfolio_id"), 10, 64)
	out, e := paperRisk(globalCtx, map[string]any{"portfolio_id": id, "_project_id": pid})
	if e != nil {
		httpErr(w, 400, e.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}
func paperRiskTools() []sdk.Tool {
	return []sdk.Tool{
		{Name: "paper_risk_publish", Exposure: sdk.ToolExposureAppOnly, Description: "Accept a portfolio-scoped simulation report from Strategies.", InputSchema: schemaObject(map[string]any{"portfolio_id": map[string]any{"type": "integer"}, "report": map[string]any{"type": "object"}}, []string{"portfolio_id", "report"}), HandlerCtx: publishPaperRisk},
		{Name: "paper_risk_reports", Description: "Read latest 20 simulated distributions for a paper portfolio.", InputSchema: schemaObject(map[string]any{"portfolio_id": map[string]any{"type": "integer"}}, []string{"portfolio_id"}), Handler: paperRisk},
	}
}

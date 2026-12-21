package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	sdk "github.com/apteva/app-sdk"
	"net/http"
	"time"
)

func hedgeAction(db *sql.DB, pid string, args map[string]any, internal bool) (any, error) {
	id, action := strArg(args, "book"), strArg(args, "action")
	switch action {
	case "paper_next", "paper_read", "paper_targets", "paper_error":
		if !internal {
			return nil, errors.New("authenticated Strategies app required")
		}
		return paperExchange(db, pid, args)
	}
	if action == "list" {
		rows, e := db.Query("SELECT book,status, json_extract(state,'$.mode'),json_extract(state,'$.equity') FROM hedge_books WHERE project=? ORDER BY rowid DESC LIMIT 200", pid)
		if e != nil {
			return nil, e
		}
		defer rows.Close()
		list := []map[string]any{}
		for rows.Next() {
			var name, status, mode string
			var equity float64
			if e = rows.Scan(&name, &status, &mode, &equity); e != nil {
				return nil, e
			}
			list = append(list, map[string]any{"book": name, "status": status, "mode": mode, "equity": equity})
		}
		return map[string]any{"books": list}, rows.Err()
	}
	if !hedgeName.MatchString(id) {
		return nil, errors.New("use a unique book name of 1–60 letters, digits, dot, underscore or dash")
	}
	if action == "backtest" || action == "start" {
		var s hedgeSpec
		if err := decodeContract(args["spec"], &s); err != nil {
			return nil, err
		}
		if err := s.validateExecution(); err != nil {
			return nil, err
		}
		now := time.Now().UTC()
		b := newHedge(id, s, now.Truncate(hedgeInterval).Add(hedgeInterval))
		b.Mode = "forward"
		if s.Python != nil && !internal {
			return nil, errors.New("create Python books in Strategies")
		}
		if action == "backtest" {
			start, e := time.Parse(time.DateOnly, strArg(args, "start"))
			end, e2 := time.Parse(time.DateOnly, strArg(args, "end"))
			if e != nil || e2 != nil || start.Year() < 2019 || end.Sub(start) < 48*time.Hour || end.After(now.Add(-5*time.Minute)) || end.Sub(start) > 2200*24*time.Hour {
				return nil, errors.New("use UTC dates with 2–2200 complete days, end exclusive")
			}
			if err := paperCapacity(s, start, end, max(1, int(int64Arg(args, "window", 1)))); err != nil {
				return nil, err
			}
			b.Start = start
			b.End = end
			b.Mode = "history"
			b.Status = "queued"
			if from := strArg(args, "replay_book"); from != "" {
				src, err := readHedge(db, pid, from)
				if err != nil || !compatibleReplay(src, b) {
					return nil, errors.New("replay needs a completed history with matching dates and markets")
				}
				b.Replay, b.ReplayHash = from, src.Hash
			}
		}
		return b, saveHedge(db, pid, b, nil)
	}
	b, e := readHedge(db, pid, id)
	if e != nil {
		return nil, e
	}
	switch action {
	case "paper_frames":
		if !internal || b.Mode != "history" || b.Status != "completed" || strArg(args, "sha256") != b.Hash {
			return nil, errors.New("matching completed history required")
		}
		return capturedPage(db, pid, b, int64Arg(args, "after", 0))
	case "events":
		return hedgeEvents(db, pid, id, int64Arg(args, "after", 0))
	case "series":
		return hedgeSeries(db, pid, b)
	case "get":
		var report string
		if e = db.QueryRow("SELECT coalesce(report,'null') FROM hedge_books WHERE project=? AND book=?", pid, id).Scan(&report); e != nil {
			return nil, e
		}
		return map[string]any{"state": b, "report": json.RawMessage(report)}, nil
	case "publish":
		if !internal || b.Status != "completed" || b.Mode != "history" || b.Hash == "" || strArg(args, "sha256") != b.Hash {
			return nil, errors.New("Strategies and matching completed book hash required")
		}
		report, ok := args["report"].(map[string]any)
		if !ok || strArg(report, "source_sha256") != b.Hash || strArg(report, "schema") != "paper-paths/1" {
			return nil, errors.New("mismatched paper report")
		}
		raw, err := json.Marshal(report)
		if err != nil || len(raw) > 512<<10 {
			return nil, errors.New("invalid report")
		}
		_, err = db.Exec("UPDATE hedge_books SET report=? WHERE project=? AND book=?", string(raw), pid, id)
		return map[string]any{"stored": true}, err
	case "retry":
		if b.Status != "failed" {
			return nil, errors.New("only failed history can retry")
		}
		b.Status = "queued"
		b.Error = ""
	case "pause":
		if b.Mode != "forward" || b.Status != "active" {
			return nil, errors.New("select active forward paper book")
		}
		b.Pending = nil
		b.Weights = nil
		b.Due = time.Time{}
		b.Status = "closing"
		b.CloseAfter = time.Now().UTC()
		if b.Exposure == 0 {
			b.Status = "paused"
		}
	case "resume":
		if b.Mode != "forward" || b.Status != "paused" || b.Exposure != 0 {
			return nil, errors.New("select flat paused book")
		}
		b.Start = time.Now().UTC().Truncate(hedgeInterval).Add(hedgeInterval)
		b.Last = time.Time{}
		b.Memory = ""
		b.Tracks = nil
		b.Decision = nil
		b.Regime = nil
		b.Status = "active"
		b.CloseAfter = time.Time{}
		b.Retry = time.Time{}
		b.Error = ""
	default:
		return nil, errors.New("unknown paper hedge action")
	}
	return b, saveHedge(db, pid, b, nil)
}
func hedgeTool(internal bool) sdk.Tool {
	name := "hedge_paper"
	props := map[string]any{}
	for _, k := range []string{"action", "book", "start", "end", "sha256", "replay_book"} {
		props[k] = map[string]any{"type": "string"}
	}
	props["after"] = map[string]any{"type": "integer"}
	props["spec"] = map[string]any{"type": "object"}
	props["report"] = map[string]any{"type": "object"}
	if internal {
		name = "hedge_sync"
		for _, k := range []string{"revision", "window"} {
			props[k] = map[string]any{"type": "integer"}
		}
		for _, k := range []string{"data", "message"} {
			props[k] = map[string]any{"type": "string"}
		}
		props["final"] = map[string]any{"type": "boolean"}
	}
	tool := sdk.Tool{Name: name, Description: "Paper market data, execution and accounting only. Strategies must be installed and running to evaluate paper portfolios. Use strategy_hedge to validate strategy settings. market (spec, UTC start/end up to seven days), list, get, events (after Unix seconds), series, backtest (start, end exclusive), start, pause, resume, retry. Spec includes capital, gross, policy static, funding or rank (ranking settings and up to 100 one-unit perpetual groups), groups with named legs, margin, costs and signal settings.", InputSchema: schemaObject(props, []string{"action"}), HandlerCtx: func(call context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
		if internal {
			if e := requireStrategiesCaller(call); e != nil {
				return nil, e
			}
		}
		if sdk.CurrentEnvironmentID() != "" {
			return nil, errors.New("hedges unavailable in replay environments")
		}
		if caller := sdk.CallerFrom(call); caller != nil && caller.ProjectID != "" {
			args["_project_id"] = caller.ProjectID
		}
		pid, e := resolveProjectFromArgs(args)
		if e != nil {
			return nil, e
		}
		if strArg(args, "action") == "market" {
			return hedgeMarketWindow(call, args)
		}
		return hedgeAction(app.AppDB(), pid, args, internal)
	}}
	if internal {
		tool.Exposure = sdk.ToolExposureAppOnly
	}
	return tool
}
func hedgeHTTP(w http.ResponseWriter, r *http.Request) {
	pid, e := resolveProjectFromRequest(r)
	if e != nil || sdk.CurrentEnvironmentID() != "" {
		httpErr(w, 400, "project outside replay required")
		return
	}
	args := map[string]any{"action": "list"}
	if id := r.URL.Query().Get("book"); id != "" {
		args["book"] = id
		args["action"] = "get"
	}
	if r.Method == "POST" {
		args = map[string]any{}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&args) != nil {
			httpErr(w, 400, "invalid request")
			return
		}
	} else if r.Method != "GET" {
		httpErr(w, 405, "GET or POST required")
		return
	}
	v, e := hedgeAction(globalCtx.AppDB(), pid, args, false)
	if e != nil {
		httpErr(w, 400, e.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

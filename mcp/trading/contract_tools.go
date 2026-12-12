package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func decodeContract(x any, v any) error {
	raw, err := json.Marshal(x)
	if err != nil {
		return err
	}
	if len(raw) > 4<<20 {
		return errors.New("contract payload exceeds 4 MiB")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}
func loadContract(db *sql.DB, pid, id string, owner int64) (*contractBook, error) {
	var raw string
	err := db.QueryRow("SELECT data FROM contract_paper WHERE project=? AND book=? AND (?=0 OR owner=?)", pid, id, owner, owner).Scan(&raw)
	if err != nil {
		return nil, err
	}
	var b contractBook
	err = json.Unmarshal([]byte(raw), &b)
	return &b, err
}
func saveContract(db *sql.DB, pid string, owner int64, b *contractBook, event any) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	prev := b.Revision
	b.Revision++
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if len(raw) > 8<<20 {
		return errors.New("paper history exceeds limit")
	}
	if prev == 0 {
		_, err = tx.Exec("INSERT INTO contract_paper(project,owner,book,revision,status,data) VALUES(?,?,?,?,?,?)", pid, owner, b.ID, b.Revision, b.Status, string(raw))
	} else {
		var res sql.Result
		res, err = tx.Exec("UPDATE contract_paper SET data=?,revision=?,status=? WHERE project=? AND book=? AND revision=?", string(raw), b.Revision, b.Status, pid, b.ID, prev)
		if err == nil {
			if n, _ := res.RowsAffected(); n != 1 {
				return errors.New("stale contract book revision")
			}
		}
	}
	if err != nil {
		return err
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO contract_events(project,book,revision,at,payload) VALUES(?,?,?,?,?)", pid, b.ID, b.Revision, time.Now().UTC().Format(time.RFC3339Nano), string(payload))
	if err != nil {
		return err
	}
	return tx.Commit()
}
func contractList(db *sql.DB, pid string, owner int64) ([]contractBook, error) {
	rows, err := db.Query("SELECT json_remove(data,'$.bars','$.checkpoint','$.recent_fills') FROM contract_paper WHERE project=? AND (?=0 OR owner=?) ORDER BY book", pid, owner, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []contractBook{}
	for rows.Next() {
		var raw string
		var b contractBook
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &b); err != nil {
			return nil, err
		}
		list = append(list, b)
	}
	return list, rows.Err()
}
func contractSync(call context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	caller, pid, err := appReadCaller(call, args)
	if err != nil {
		return nil, err
	}
	if err = requireStrategiesCaller(call); err != nil {
		return nil, err
	}
	db := ctx.AppDB()
	owner := int64(caller.AppInstallID)
	id := strArg(args, "book")
	op := strArg(args, "action")
	if op == "list" {
		list, e := contractList(db, pid, owner)
		return map[string]any{"books": list}, e
	}
	b, err := loadContract(db, pid, id, owner)
	if op == "create" {
		var spec contractSpec
		if e := decodeContract(args["spec"], &spec); e != nil {
			return nil, e
		}
		if e := spec.validate(); e != nil {
			return nil, e
		}
		strategy := int64Arg(args, "strategy_id", 0)
		version := intArg(args, "version", 0)
		if id == "" || len(id) > 100 || strategy <= 0 || version <= 0 {
			return nil, errors.New("book and pinned strategy required")
		}
		if err == nil {
			a, _ := json.Marshal(b.Spec)
			v, _ := json.Marshal(spec)
			if strategy != b.Strategy || version != b.Version || !bytes.Equal(a, v) {
				return nil, errors.New("book already bound")
			}
			return b, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		now := time.Now().UTC()
		if spec.Expiry != nil && !spec.Expiry.After(now) {
			return nil, errors.New("expired contract")
		}
		b = &contractBook{ID: id, Spec: spec, Strategy: strategy, Version: version, Cash: spec.Cash, Equity: spec.Cash, Last: now, Status: "active"}
		err = saveContract(db, pid, owner, b, args)
		return b, err
	}
	if err != nil {
		return nil, err
	}
	if op == "read" {
		return b, nil
	}
	if op != "decision" || b.Status != "active" || b.Revision != int64Arg(args, "revision", 0) || !b.LastBar.After(b.Decision) {
		return nil, errors.New("stale or ineligible contract decision")
	}
	var i *contractIntent
	if err = decodeContract(args["intent"], &i); err != nil {
		return nil, err
	}
	if i != nil && i.Side != "flatten" {
		ttl := 90 * time.Second
		if b.Spec.Source == "yahoo_delayed" {
			ttl = 25 * time.Minute
		}
		_, eligible := b.Spec.session(b.Last)
		if time.Since(b.LastBar) > ttl || !eligible {
			return nil, errors.New("stale or off-session paper entry")
		}
	}
	if err = b.intent(i); err != nil {
		if i == nil || i.Side == "flatten" || i.Qty <= b.Spec.Limit {
			return nil, err
		}
		args["note"] = "entry rejected: contract cap exceeded"
	}
	if err = decodeContract(args["checkpoint"], &b.Checkpoint); err != nil {
		return nil, err
	}
	b.Decision = b.LastBar
	b.Note = strArg(args, "note")
	err = saveContract(db, pid, owner, b, args)
	return map[string]any{"revision": b.Revision}, err
}
func contractTool(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	db := ctx.AppDB()
	op := strArg(args, "action")
	if op == "history" {
		var spec contractSpec
		var frames []contractFrame
		if err = decodeContract(args["spec"], &spec); err != nil {
			return nil, err
		}
		if err = spec.validate(); err != nil {
			return nil, err
		}
		if err = decodeContract(args["frames"], &frames); err != nil {
			return nil, err
		}
		if len(frames) == 0 || len(frames) > 5000 {
			return nil, errors.New("require 1–5000 frames")
		}
		b := contractBook{Spec: spec, Status: "paused"}
		dur, _ := time.ParseDuration(spec.Timeframe)
		var tape []map[string]any
		names := map[string]bool{"flow": true}
		for j, f := range frames {
			if _, err = b.observe(f, time.Now()); err != nil {
				return nil, fmt.Errorf("frame %d: %w", j, err)
			}
			add := func(kind string, at time.Time, data map[string]float64) {
				tape = append(tape, map[string]any{"id": fmt.Sprint("frame/", j, "/", kind), "symbol": spec.Symbol, "type": kind, "event_time": at, "available_at": f.At, "data": data, "source": f.Source, "metadata": map[string]string{"timeframe": spec.Timeframe}})
			}
			if f.Close > 0 {
				features := b.Bars[len(b.Bars)-1].Features
				for name := range features {
					names[name] = true
				}
				keys := make([]string, 0, len(names))
				for name := range names {
					keys = append(keys, name)
				}
				sort.Strings(keys)
				for _, name := range keys {
					data := features[name]
					if data == nil {
						data = map[string]float64{}
					}
					add("feature."+name, f.At, data)
				}
				add("market.bar.close", f.At.Add(-dur), map[string]float64{"open": f.Open, "high": f.High, "low": f.Low, "price": f.Close, "volume": f.Volume})
			}
			add("market.quote", f.At, map[string]float64{"price": (f.Bid + f.Ask) / 2, "bid": f.Bid, "ask": f.Ask, "volume": float64(f.Size)})
		}
		return map[string]any{"inputs": tape}, nil
	}
	if op == "list" {
		list, e := contractList(db, pid, 0)
		return map[string]any{"books": list}, e
	}
	b, err := loadContract(db, pid, strArg(args, "book"), 0)
	if err != nil {
		return nil, err
	}
	switch op {
	case "get":
		b.Bars = nil
		b.Checkpoint = nil
		return b, nil
	case "events":
		rows, e := db.Query("SELECT revision,at,payload FROM contract_events WHERE project=? AND book=? AND revision>? ORDER BY revision LIMIT 100", pid, b.ID, int64Arg(args, "after", 0))
		if e != nil {
			return nil, e
		}
		defer rows.Close()
		var events []map[string]any
		for rows.Next() {
			var rev int64
			var at, payload string
			if e = rows.Scan(&rev, &at, &payload); e != nil {
				return nil, e
			}
			events = append(events, map[string]any{"revision": rev, "at": at, "payload": json.RawMessage(payload)})
		}
		return map[string]any{"events": events}, rows.Err()
	case "publish":
		if b.Spec.Source != "stream" || strArg(args, "symbol") != b.Spec.Symbol {
			return nil, errors.New("stream symbol mismatch")
		}
		var f contractFrame
		if err = decodeContract(args["frame"], &f); err != nil {
			return nil, err
		}
		if time.Since(f.At) > 90*time.Second {
			return nil, errors.New("stale frame; use history for past observations")
		}
		fills, e := b.observe(f, time.Now())
		if e != nil {
			return nil, e
		}
		args["fills"] = fills
	case "pause":
		b.Status = "paused"
		b.Pending = nil
		b.Closing = b.pos() != 0
	case "resume":
		if b.pos() != 0 || b.Spec.Expiry != nil && !b.Spec.Expiry.After(time.Now()) {
			return nil, errors.New("flatten or roll before resuming")
		}
		b.Status = "active"
		b.Last = time.Now().UTC()
		b.Decision = b.LastBar
	case "roll":
		var spec contractSpec
		if err = decodeContract(args["spec"], &spec); err != nil {
			return nil, err
		}
		if err = b.roll(spec); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("unknown paper action")
	}
	err = saveContract(db, pid, 0, b, args)
	b.Bars = nil
	b.Checkpoint = nil
	return b, err
}
func contractTools() []sdk.Tool {
	props := map[string]any{}
	for _, k := range []string{"action", "book", "symbol", "note"} {
		props[k] = map[string]any{"type": "string"}
	}
	for _, k := range []string{"spec", "frame", "checkpoint", "intent"} {
		props[k] = map[string]any{"type": "object"}
	}
	for _, k := range []string{"revision", "after", "strategy_id", "version"} {
		props[k] = map[string]any{"type": "integer"}
	}
	props["frames"] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
	schema := schemaObject(props, []string{"action"})
	return []sdk.Tool{
		{Name: "contract_paper", Description: "Paper futures only. Actions list, get or events (book, after), publish (book, symbol, frame), history (spec, frames), pause, resume or roll (book, spec).", InputSchema: schema, Handler: contractTool},
		{Name: "contract_sync", Description: "Bind a dedicated simulation account or atomically commit a Strategies checkpoint and paper intent.", Exposure: sdk.ToolExposureAppOnly, InputSchema: schema, HandlerCtx: contractSync},
	}
}
func contractHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "POST" {
		httpErr(w, 405, "GET or POST required")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	args := map[string]any{"action": "list", "_project_id": pid}
	if id := r.URL.Query().Get("book"); id != "" {
		args["book"] = id
		args["action"] = "get"
	}
	if r.Method == "POST" {
		var body struct {
			Action string `json:"action"`
			Book   string `json:"book"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil || (body.Action != "pause" && body.Action != "resume") {
			httpErr(w, 400, "pause or resume required")
			return
		}
		args["action"] = body.Action
		args["book"] = body.Book
	}
	v, err := contractTool(globalCtx, args)
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func pollContractBooks(call context.Context, ctx *sdk.AppCtx) error {
	if sdk.CurrentEnvironmentID() != "" {
		return nil
	}
	db := ctx.AppDB()
	rows, err := db.Query("SELECT project,book FROM contract_paper WHERE json_extract(data,'$.spec.source')='yahoo_delayed' AND (status='active' OR json_array_length(data,'$.lots')>0)")
	if err != nil {
		return err
	}
	var ids [][2]string
	for rows.Next() {
		var id [2]string
		if err = rows.Scan(&id[0], &id[1]); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	feeds := map[string][]Bar{}
	for _, id := range ids {
		b, e := loadContract(db, id[0], id[1], 0)
		if e != nil {
			return e
		}
		s := b.Spec.Symbol
		bars, ok := feeds[s]
		if !ok {
			var meta *yahooMeta
			bars, meta, e = newYahooPublic().fetchChartQueryContext(call, s, url.Values{"range": {"1d"}, "interval": {"5m"}, "includePrePost": {"true"}})
			if e != nil || meta == nil || meta.Symbol != s || !strings.EqualFold(meta.QuoteType, "FUTURE") {
				ctx.Logger().Warn("contract data unavailable", "symbol", s, "err", e)
				continue
			}
			feeds[s] = bars
		}
		now := time.Now().UTC()
		for _, bar := range bars {
			at := time.Unix(bar.T, 0).UTC().Add(5 * time.Minute)
			if at.After(now.Add(-15*time.Minute)) || !at.After(b.Last) || bar.T%300 != 0 || bar.V <= 0 {
				continue
			}
			f := contractFrame{At: at, Open: bar.O, High: bar.H, Low: bar.L, Close: bar.C, Volume: bar.V, Bid: bar.C, Ask: bar.C, Source: "yahoo_delayed_ohlc_proxy"}
			fills, e := b.observe(f, now)
			if e != nil {
				ctx.Logger().Warn("invalid contract observation", "book", b.ID, "err", e)
				break
			}
			if now.Sub(at) > 25*time.Minute {
				b.Decision = at
			}
			if e = saveContract(db, id[0], 0, b, map[string]any{"frame": f, "fills": fills}); e != nil {
				break
			}
		}
	}
	return nil
}

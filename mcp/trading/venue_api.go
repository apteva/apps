package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const venueBatch = 240

// venuePlan is Strategies' answer to one batch: decisions keyed by observation
// and the checkpoint it expects after replaying them.
type venuePlan struct {
	Through    int64           `json:"through"`
	Decisions  []VenueDecision `json:"decisions"`
	Checkpoint string          `json:"checkpoint"`
}

func venueAction(db *sql.DB, pid string, args map[string]any, internal bool) (any, error) {
	action, name := strArg(args, "action"), strArg(args, "book")
	switch action {
	case "create", "next", "tape", "commit", "fail", "wide", "wide_check":
		if !internal {
			return nil, errors.New("arbitrage books are created and evaluated by Strategies")
		}
	}
	switch action {
	case "catalog":
		return map[string]any{"venues": venueCatalog, "default_markets": defaultVenueMarkets}, nil
	case "record":
		c := venueRecorder{Markets: defaultVenueMarkets}
		if args["config"] != nil {
			c.Markets = nil
			if err := decodeContract(args["config"], &c); err != nil {
				return nil, err
			}
		}
		// A caller that only edits the market list keeps the pinned contracts.
		old, _, _, _, err := readVenueRecorder(db, pid)
		if err != nil {
			return nil, err
		}
		for k, t := range old.Tokens {
			if c.Tokens[k] == "" {
				if c.Tokens == nil {
					c.Tokens = map[string]string{}
				}
				c.Tokens[k] = t
			}
		}
		if err := c.normalize(); err != nil {
			return nil, err
		}
		if err := venueCoverage(db, pid, c.Markets, true); err != nil {
			return nil, err
		}
		raw, _ := json.Marshal(c)
		_, err = db.Exec("INSERT INTO venue_recorders(project,enabled,config) VALUES(?,1,?) ON CONFLICT(project) DO UPDATE SET enabled=1,config=excluded.config", pid, string(raw))
		return map[string]any{"recording": true, "config": c}, err
	case "stop_recording":
		if err := venueCoverage(db, pid, nil, true); err != nil {
			return nil, err
		}
		_, err := db.Exec("UPDATE venue_recorders SET enabled=0 WHERE project=?", pid)
		return map[string]any{"recording": false}, err
	case "status":
		c, enabled, last, status, err := readVenueRecorder(db, pid)
		if err != nil {
			return nil, err
		}
		var n int
		var from, to sql.NullInt64
		if err := db.QueryRow("SELECT count(*),min(at),max(at) FROM venue_frames WHERE project=? AND dataset='live'", pid).Scan(&n, &from, &to); err != nil {
			return nil, err
		}
		return map[string]any{"recording": enabled, "config": c, "last_at": last, "last": json.RawMessage(status), "observations": n, "from": from.Int64, "to": to.Int64}, nil
	case "coverage", "wide_start", "wide_stop", "wide", "wide_check":
		return wideAction(db, pid, action, args)
	case "latest":
		f, err := latestVenueFrame(db, pid)
		return map[string]any{"frame": f}, err
	case "list":
		return listVenueBooks(db, pid)
	case "next":
		return nextVenueBook(db, pid, args["skip"])
	case "create":
		return createVenueBook(db, pid, args, time.Now().UTC())
	}
	b, err := readVenueBook(db, pid, name)
	if err != nil {
		return nil, err
	}
	switch action {
	case "get":
		return map[string]any{"state": b}, nil
	case "events":
		return venueEvents(db, pid, name, int64Arg(args, "after", 0))
	case "equity":
		return venueEquity(db, pid, b)
	case "pause":
		if b.Mode != "forward" || b.Status != "active" {
			return nil, errors.New("only an active forward book can pause")
		}
		b.Status = "closing"
	case "resume":
		if b.Mode != "forward" || b.Status != "paused" {
			return nil, errors.New("only a paused forward book can resume")
		}
		if b.Halt != "" {
			return nil, errors.New("this book was halted (" + b.Halt + "); start a new one")
		}
		if err := venueCoverage(db, pid, b.Spec.Markets(), false); err != nil {
			return nil, err
		}
		if err := db.QueryRow("SELECT coalesce(max(seq),0) FROM venue_frames WHERE project=? AND dataset='live'", pid).Scan(&b.LastSeq); err != nil {
			return nil, err
		}
		b.Status = "active"
	case "tape":
		frames, more, err := venueTape(db, pid, b)
		if err != nil {
			return nil, err
		}
		if int64Arg(args, "revision", 0) != b.Revision {
			return nil, errors.New("stale revision")
		}
		blob, err := sealPaper(frames)
		return map[string]any{"data": blob, "count": len(frames), "more": more}, err
	case "commit":
		return commitVenueBatch(db, pid, b, args)
	case "fail":
		if int64Arg(args, "revision", 0) != b.Revision {
			return nil, errors.New("stale revision")
		}
		msg := strArg(args, "message")
		if len(msg) > 400 {
			msg = msg[:400]
		}
		if b.Error == msg && b.Mode == "forward" {
			return map[string]bool{"stored": true}, nil
		}
		b.Error = msg
		if b.Mode != "forward" {
			b.Status = "failed"
		}
	default:
		return nil, errors.New("unknown arbitrage paper action")
	}
	return map[string]any{"state": b}, saveVenueBook(db, pid, b, nil, nil)
}

// venueCoverage keeps the recorder and running forward books consistent.
// With replacing set it checks a new recorder list against running books,
// otherwise it checks a book's markets against the current recorder.
func venueCoverage(db *sql.DB, pid string, markets []string, replacing bool) error {
	have := map[string]bool{}
	if !replacing {
		c, enabled, _, _, err := readVenueRecorder(db, pid)
		if err != nil {
			return err
		}
		if !enabled {
			return errors.New("turn on recording first")
		}
		for _, k := range c.Markets {
			have[k] = true
		}
		for _, k := range markets {
			if !have[k] {
				return errors.New("add " + k + " to the recorder first")
			}
		}
		return nil
	}
	for _, k := range markets {
		have[k] = true
	}
	rows, err := db.Query("SELECT state FROM venue_books WHERE project=? AND status IN ('active','closing') AND json_extract(state,'$.mode')='forward'", pid)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		var b VenueBook
		if err := json.Unmarshal([]byte(raw), &b); err != nil {
			return err
		}
		for _, k := range b.Spec.Markets() {
			if !have[k] {
				return errors.New("running book " + b.Book + " needs " + k + "; pause it first")
			}
		}
	}
	return rows.Err()
}

func createVenueBook(db *sql.DB, pid string, args map[string]any, now time.Time) (any, error) {
	name, mode := strArg(args, "book"), strArg(args, "mode")
	if !venueNamePattern.MatchString(name) {
		return nil, errors.New("use a unique book name of 1–60 letters, digits, dot, underscore or dash")
	}
	var s VenueSpec
	if err := decodeContract(args["spec"], &s); err != nil {
		return nil, err
	}
	if err := s.Normalize(); err != nil {
		return nil, err
	}
	for _, k := range s.Markets() {
		if _, err := validVenueMarket(k); err != nil {
			return nil, err
		}
	}
	b := NewVenueBook(name, mode, s, now)
	switch mode {
	case "forward":
		if err := venueCoverage(db, pid, s.Markets(), false); err != nil {
			return nil, err
		}
		b.Dataset = "live"
		if err := db.QueryRow("SELECT coalesce(max(seq),0) FROM venue_frames WHERE project=? AND dataset='live'", pid).Scan(&b.LastSeq); err != nil {
			return nil, err
		}
	case "replay":
		start, e1 := time.Parse(time.RFC3339, strArg(args, "start"))
		end, e2 := time.Parse(time.RFC3339, strArg(args, "end"))
		if e1 != nil || e2 != nil || !end.After(start) || end.After(now) {
			return nil, errors.New("replay needs RFC 3339 start and end times in the past")
		}
		var n int
		if err := db.QueryRow("SELECT count(*) FROM venue_frames WHERE project=? AND dataset='live' AND at>=? AND at<=?", pid, start.Unix(), end.Unix()).Scan(&n); err != nil {
			return nil, err
		}
		if n < 3 {
			return nil, errors.New("fewer than three recorded observations in that range")
		}
		b.Dataset, b.Start, b.End = "live", start.UTC().Add(-time.Second), end.UTC()
	case "history":
		start, e1 := time.Parse(time.DateOnly, strArg(args, "start"))
		end, e2 := time.Parse(time.DateOnly, strArg(args, "end"))
		if e1 != nil || e2 != nil || end.Sub(start) < 24*time.Hour || end.Sub(start) > 90*24*time.Hour || end.After(now.Add(-time.Hour)) {
			return nil, errors.New("history needs UTC dates covering 1 to 90 past days, end exclusive")
		}
		if s.Policy == "gap" || s.Policy == "move" {
			return nil, errors.New("price gaps cannot be tested on hourly closes; record books, then replay them")
		}
		b.Start, b.End, b.Status = start, end, "queued"
		b.Spec.MaxAgeMS = 1000
		b.Spec.RateAgeMin = max(b.Spec.RateAgeMin, 180)
	default:
		return nil, errors.New("mode must be forward, replay or history")
	}
	return map[string]any{"state": b}, saveVenueBook(db, pid, b, nil, nil)
}

// listVenueBooks leaves out the automatic trader's books. There can be many,
// and Strategies reports them together.
func listVenueBooks(db *sql.DB, pid string) (any, error) {
	rows, err := db.Query("SELECT state FROM venue_books WHERE project=? AND book NOT LIKE 'auto-%' ORDER BY rowid DESC LIMIT 100", pid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var b VenueBook
		if err := json.Unmarshal([]byte(raw), &b); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"book": b.Book, "mode": b.Mode, "status": b.Status, "policy": b.Spec.Policy, "capital": b.Capital, "equity": b.Equity, "profit": b.Profit, "trades": b.Stats.Trades, "open": len(b.Holds), "last": b.Last, "error": b.Error, "halt": b.Halt})
	}
	return map[string]any{"books": out}, rows.Err()
}

func venueTape(db *sql.DB, pid string, b *VenueBook) ([]VenueFrame, bool, error) {
	if b.Status != "active" && b.Status != "closing" {
		return nil, false, errors.New("book is not running")
	}
	frames, err := readVenueFrames(db, pid, b.Dataset, b.LastSeq, b.Start, b.End, venueBatch+1)
	if err != nil {
		return nil, false, err
	}
	if len(frames) > venueBatch {
		return frames[:venueBatch], true, nil
	}
	return frames, false, nil
}

func nextVenueBook(db *sql.DB, pid string, skipped any) (any, error) {
	skip := map[string]bool{}
	if raw, err := json.Marshal(skipped); err == nil {
		var names []string
		json.Unmarshal(raw, &names)
		for _, n := range names {
			skip[n] = true
		}
	}
	rows, err := db.Query("SELECT book FROM venue_books WHERE project=? AND status IN ('active','closing') ORDER BY CASE json_extract(state,'$.mode') WHEN 'forward' THEN 0 ELSE 1 END, json_extract(state,'$.last')", pid)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		names = append(names, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, n := range names {
		if skip[n] {
			continue
		}
		b, err := readVenueBook(db, pid, n)
		if err != nil {
			return nil, err
		}
		stop := int64(1 << 60)
		if !b.End.IsZero() {
			stop = b.End.Unix()
		}
		var one int
		err = db.QueryRow("SELECT 1 FROM venue_frames WHERE project=? AND dataset=? AND seq>? AND at>=? AND at<=? LIMIT 1", pid, b.Dataset, b.LastSeq, b.Start.Unix(), stop).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			if b.Mode != "forward" {
				b.Status, b.Error = "failed", "no observations left for this book"
				if err := saveVenueBook(db, pid, b, nil, nil); err != nil {
					return nil, err
				}
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"state": b}, nil
	}
	return map[string]any{}, nil
}

// commitVenueBatch replays the decisions on Trading's own observations. A
// single differing number rejects the whole batch and saves nothing.
func commitVenueBatch(db *sql.DB, pid string, b *VenueBook, args map[string]any) (any, error) {
	if int64Arg(args, "revision", 0) != b.Revision {
		return nil, errors.New("stale revision")
	}
	raw, err := base64.StdEncoding.DecodeString(strArg(args, "data"))
	if err != nil || len(raw) > 4<<20 {
		return nil, errors.New("invalid plan")
	}
	var plan venuePlan
	if err := openPaper(raw, &plan, 16<<20); err != nil {
		return nil, err
	}
	frames, more, err := venueTape(db, pid, b)
	if err != nil {
		return nil, err
	}
	next := 0
	events := []VenueEvent{}
	points := map[int64]float64{}
	done := false
	for _, f := range frames {
		if f.Seq > plan.Through {
			more = true
			break
		}
		from := next
		for next < len(plan.Decisions) && plan.Decisions[next].Seq == f.Seq {
			next++
		}
		e, err := b.Step(f, plan.Decisions[from:next])
		if err != nil {
			return nil, err
		}
		events = append(events, e...)
		if b.Capital > 0 {
			points[f.At.Truncate(time.Hour).Unix()] = b.Capital + b.Profit
		}
		done = f.Seq == plan.Through
	}
	if !done || next != len(plan.Decisions) {
		return nil, errors.New("plan does not match the recorded observations")
	}
	if got := VenueDigest(b); got != plan.Checkpoint {
		return nil, errors.New("paper execution mismatch, no balances saved")
	}
	if b.Mode != "forward" && !more {
		b.Status = "completed"
	}
	if b.Mode == "forward" && b.Halt != "" && b.Status == "active" {
		b.Status = "closing"
	}
	if b.Status == "closing" && b.Flat() {
		b.Status = "paused"
	}
	b.Error = ""
	if err := saveVenueBook(db, pid, b, events, points); err != nil {
		return nil, err
	}
	return map[string]any{"committed": true, "status": b.Status, "more": more}, nil
}

func venueEvents(db *sql.DB, pid, name string, before int64) (any, error) {
	if before <= 0 {
		before = 1 << 60
	}
	rows, err := db.Query("SELECT id,event FROM venue_events WHERE project=? AND book=? AND id<? ORDER BY id DESC LIMIT 100", pid, name, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&before, &raw); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(raw))
	}
	return map[string]any{"events": out, "after": before}, rows.Err()
}

func venueEquity(db *sql.DB, pid string, b *VenueBook) (any, error) {
	rows, err := db.Query("SELECT at,equity FROM venue_equity WHERE project=? AND book=? ORDER BY at DESC LIMIT 2400", pid, b.Book)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := [][2]float64{}
	for rows.Next() {
		var p [2]float64
		if err := rows.Scan(&p[0], &p[1]); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return map[string]any{"points": out, "capital": b.Capital}, rows.Err()
}

func venueTool(internal bool) sdk.Tool {
	name := "venue_paper"
	props := map[string]any{"config": map[string]any{"type": "object", "description": "record: {markets, interval_seconds, retain_days}"}, "after": map[string]any{"type": "integer"}}
	for _, k := range []string{"action", "book"} {
		props[k] = map[string]any{"type": "string"}
	}
	if internal {
		name = "venue_sync"
		for _, k := range []string{"mode", "start", "end", "data", "message"} {
			props[k] = map[string]any{"type": "string"}
		}
		props["spot_terms"] = map[string]any{"type": "boolean"}
		props["hour_turnover"] = map[string]any{"type": "boolean"}
		props["keys"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
		props["skip"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
		props["revision"] = map[string]any{"type": "integer"}
		props["spec"] = map[string]any{"type": "object"}
	}
	tool := sdk.Tool{Name: name, Description: "Paper only, no broker route. Record synchronized public order books, funding and exchange rates from several venues, and inspect multi-venue paper books. Actions: catalog, record (config, or omit for the default list), stop_recording, status, latest, list, get, coverage, wide_start (config {interval_seconds}: follow every market of every exchange, found automatically), wide_stop, events (after pages back by ID), equity, pause (closes positions first), resume. Create books with strategy_arbitrage in Strategies.", InputSchema: schemaObject(props, []string{"action"}), HandlerCtx: func(call context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
		if internal {
			if err := requireStrategiesCaller(call); err != nil {
				return nil, err
			}
		}
		if sdk.CurrentEnvironmentID() != "" {
			return nil, errors.New("venue books are unavailable in replay environments")
		}
		if c := sdk.CallerFrom(call); c != nil && c.ProjectID != "" {
			args["_project_id"] = c.ProjectID
		}
		pid, err := resolveProjectFromArgs(args)
		if err != nil {
			return nil, err
		}
		return venueAction(app.AppDB(), pid, args, internal)
	}}
	if internal {
		tool.Exposure = sdk.ToolExposureAppOnly
	}
	return tool
}

func venueHTTP(w http.ResponseWriter, r *http.Request) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil || sdk.CurrentEnvironmentID() != "" {
		httpErr(w, 400, "project outside replay required")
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
		switch strArg(args, "action") {
		case "catalog", "coverage", "status", "latest", "list", "get", "events", "equity":
		default:
			httpErr(w, 405, "POST required")
			return
		}
	case http.MethodPost:
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&args) != nil || args == nil {
			httpErr(w, 400, "invalid request")
			return
		}
	default:
		httpErr(w, 405, "GET or POST required")
		return
	}
	v, err := venueAction(globalCtx.AppDB(), pid, args, false)
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

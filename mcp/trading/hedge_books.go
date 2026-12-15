package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	sdk "github.com/apteva/app-sdk"
	"time"
)

func saveHedge(db *sql.DB, pid string, b *hedgeBook, events []hedgeEvent) error {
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
	if prev == 0 {
		_, err = tx.Exec("INSERT INTO hedge_books(project,book,revision,status,state) VALUES(?,?,?,?,?)", pid, b.Book, b.Revision, b.Status, string(raw))
	} else {
		var r sql.Result
		r, err = tx.Exec("UPDATE hedge_books SET revision=?,status=?,state=? WHERE project=? AND book=? AND revision=?", b.Revision, b.Status, string(raw), pid, b.Book, prev)
		if err == nil {
			if n, _ := r.RowsAffected(); n != 1 {
				return errors.New("hedge changed, reload before retrying")
			}
		}
	}
	if err != nil {
		return err
	}
	if len(events) > 0 {
		stmt, e := tx.Prepare("INSERT INTO hedge_events(project,book,at,event) VALUES(?,?,?,?)")
		if e != nil {
			return e
		}
		defer stmt.Close()
		for _, event := range events {
			data, e := json.Marshal(event)
			if e != nil {
				return e
			}
			if _, e = stmt.Exec(pid, b.Book, event.Frame.At.Unix(), string(data)); e != nil {
				return e
			}
		}
	}
	return tx.Commit()
}
func readHedge(db *sql.DB, pid, id string) (*hedgeBook, error) {
	var raw string
	if err := db.QueryRow("SELECT state FROM hedge_books WHERE project=? AND book=?", pid, id).Scan(&raw); err != nil {
		return nil, err
	}
	var b hedgeBook
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return nil, err
	}
	return &b, nil
}
func hedgeDigest(v any) string {
	data, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
func (b *hedgeBook) advance(frames []hedgeFrame, first time.Time) ([]hedgeEvent, error) {
	window := b.Spec.window()
	if len(frames) < window || !frames[window-1].At.Equal(first) {
		return nil, errors.New("incomplete signal warmup")
	}
	if b.Hash == "" {
		b.Hash = hedgeDigest([]any{b.Model, b.Spec, frames[:window-1]})
	}
	var events []hedgeEvent
	for i := window - 1; i < len(frames); i++ {
		f := frames[i]
		var e hedgeEvent
		var err error
		history := frames[i-window+1 : i+1]
		pause := b.Status == "closing"
		end := b.Mode == "history" && f.At.Equal(b.End)
		if b.Spec.Cross != nil {
			e, err = b.crossStep(history, end, func() []crossAsset { return b.Spec.features(history) })
		} else {
			var scores map[string]float64
			if f.At.Hour() == 0 || b.Last.IsZero() {
				scores = hedgeScores(b.Spec, history[len(history)-6*b.Spec.Days:])
			}
			e, err = b.step(f, nil, end)
			if err == nil && scores != nil && b.Status == "active" {
				b.observeRegime(history, &e, nil)
				b.Scores = scores
				e.Scores = scores
				b.Pending = b.plan(scores)
			}
		}
		if err != nil {
			return nil, err
		}
		b.Hash = hedgeDigest([]any{b.Hash, e})
		events = append(events, e)
		if pause && b.Status == "completed" {
			b.Status = "paused"
		}
		if b.Status != "active" && b.Status != "closing" {
			break
		}
	}
	return events, nil
}
func hedgeRefresh(ctx context.Context, db *sql.DB, pid string, b *hedgeBook, h hedgeFeed, now time.Time) error {
	first, end := b.Start, b.End
	if b.Mode == "forward" {
		if !b.Last.IsZero() {
			first = b.Last.Add(hedgeInterval)
		}
		end = now.UTC().Add(-5 * time.Minute).Truncate(hedgeInterval)
		if end.Before(first) {
			return nil
		}
		if end.After(first.Add(7 * 24 * time.Hour)) {
			end = first.Add(7 * 24 * time.Hour)
		}
	}
	window := time.Duration(b.Spec.window()-1) * hedgeInterval
	frames, err := h.load(ctx, b.Spec, first.Add(-window), end)
	if err != nil {
		b.Error = err.Error()
		if b.Mode == "history" {
			b.Status = "failed"
		} else {
			b.Retry = now.Add(5 * time.Minute)
		}
		return saveHedge(db, pid, b, nil)
	}
	if b.Status == "queued" {
		b.Status = "active"
	}
	b.Error = ""
	b.Retry = time.Time{}
	events, err := b.advance(frames, first)
	if err != nil {
		// Never save a partial advance. Surface feed problems in the dashboard.
		prior, readErr := readHedge(db, pid, b.Book)
		if readErr != nil || prior.Revision != b.Revision {
			return err
		}
		prior.Error = err.Error()
		if prior.Mode == "history" {
			prior.Status = "failed"
		} else {
			prior.Retry = now.Add(5 * time.Minute)
		}
		return saveHedge(db, pid, prior, nil)
	}
	return saveHedge(db, pid, b, events)
}

var hedgeSlot = make(chan struct{}, 1)

func pollHedges(ctx context.Context, app *sdk.AppCtx) error {
	if sdk.CurrentEnvironmentID() != "" {
		return nil
	}
	select {
	case hedgeSlot <- struct{}{}:
		defer func() { <-hedgeSlot }()
	default:
		return nil
	}
	db := app.AppDB()
	rows, err := db.Query("SELECT project,book FROM hedge_books WHERE status IN ('queued','active','closing') ORDER BY rowid")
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
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		b, e := readHedge(db, id[0], id[1])
		if e != nil {
			return e
		}
		if b.Status != "active" && b.Status != "queued" && b.Status != "closing" || b.Retry.After(time.Now()) {
			continue
		}
		deadline, cancel := context.WithTimeout(ctx, 4*time.Minute)
		e = hedgeRefresh(deadline, db, id[0], b, publicHedgeFeed(), time.Now().UTC())
		cancel()
		if e != nil {
			app.Logger().Warn("paper hedge refresh", "book", b.Book, "error", e)
		}
	}
	return nil
}
func hedgeEvents(db *sql.DB, pid, id string, after int64) (any, error) {
	rows, err := db.Query("SELECT at,event FROM hedge_events WHERE project=? AND book=? AND at>? ORDER BY at LIMIT 50", pid, id, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []json.RawMessage{}
	for rows.Next() {
		var raw string
		if err = rows.Scan(&after, &raw); err != nil {
			return nil, err
		}
		list = append(list, json.RawMessage(raw))
	}
	return map[string]any{"events": list, "after": after}, rows.Err()
}
func hedgeSeries(db *sql.DB, pid string, b *hedgeBook) (any, error) {
	if b.Mode != "history" || b.Status != "completed" && b.Status != "liquidated" {
		return nil, errors.New("select a finished historical hedge")
	}
	rows, err := db.Query("SELECT at,json_extract(event,'$.equity') FROM hedge_events WHERE project=? AND book=? AND (at%86400=0 OR at=?) ORDER BY at", pid, b.Book, b.Last.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	equity := []float64{}
	for rows.Next() {
		var at int64
		var value float64
		if err = rows.Scan(&at, &value); err != nil {
			return nil, err
		}
		equity = append(equity, value)
	}
	return map[string]any{"state": b, "equity": equity}, rows.Err()
}

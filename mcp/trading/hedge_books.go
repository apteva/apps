package main

import (
	"database/sql"
	"encoding/json"
	"errors"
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

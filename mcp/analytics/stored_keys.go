package main

import (
	"database/sql"
	"errors"
)

// keyStoredEventsTx gives events stored before a topic had an upsert spec the
// key that spec computes, so the same event arriving again (live, or loaded
// from its app's history) replaces the stored row instead of adding a second
// one. Rows that already share a key keep the newest, as ingest would have.
// A row the policy cannot key (a dimension missing) is left as it is.
func keyStoredEventsTx(tx *sql.Tx, spec EventSpec) (int, error) {
	if spec.IngestMode != "upsert" || spec.UpsertPolicy == nil {
		return 0, nil
	}
	rows, err := tx.Query(`SELECT id, ts, COALESCE(install_id,0), COALESCE(source,''), COALESCE(props,'{}') FROM events
		WHERE project_id=? AND app=? AND topic=? AND upsert_key IS NULL ORDER BY ts DESC, id DESC`, spec.ProjectID, spec.App, spec.Topic)
	if err != nil {
		return 0, err
	}
	type stored struct {
		id int64
		ev EventInsert
	}
	var list []stored
	for rows.Next() {
		s := stored{ev: EventInsert{App: spec.App, Topic: spec.Topic, ProjectID: spec.ProjectID}}
		if err := rows.Scan(&s.id, &s.ev.TS, &s.ev.InstallID, &s.ev.Source, &s.ev.Props); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, s)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	keyed := 0
	for _, s := range list {
		policy := *spec.UpsertPolicy
		next, err := eventFromPolicy(tx, s.ev, spec.Topic, &policy, false)
		if err != nil {
			continue
		}
		var other int64
		err = tx.QueryRow(`SELECT id FROM events WHERE project_id=? AND app=? AND topic=? AND upsert_key=?`, spec.ProjectID, spec.App, spec.Topic, next.UpsertKey).Scan(&other)
		switch {
		case err == nil:
			// An older copy of an event already stored under its key.
			if _, err := tx.Exec(`DELETE FROM events WHERE id=?`, s.id); err != nil {
				return keyed, err
			}
		case errors.Is(err, sql.ErrNoRows):
			if _, err := tx.Exec(`UPDATE events SET upsert_key=?, ts=?, props=? WHERE id=?`, next.UpsertKey, next.TS, next.Props, s.id); err != nil {
				return keyed, err
			}
		default:
			return keyed, err
		}
		keyed++
	}
	return keyed, nil
}

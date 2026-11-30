package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Event history (sdk.EventHistory) for the two money topics marked
// `history: true`. A reader such as Analytics pages through it once to fill
// in what happened before it subscribed.
//
//	bill.payment_recorded  positive bill_payments rows   bill-payment:<id>     sent_at
//	bill.adjusted          bill_adjustments rows         bill-adjustment:<id>  created_at
//
// Refunds and reversals are negative bill_payments rows but belong to
// bill.adjusted, so they never appear as payments. bill.paid has no history:
// which past payment settled a bill is guesswork.
//
// Times are stored in several shapes (RFC3339 with or without milliseconds,
// plain dates from bills created already paid, SQLite's "YYYY-MM-DD
// HH:MM:SS"), so ordering and bounds use julianday(), which reads them all.
// A value julianday() can't read falls back to the row's created_at.
//
// When an outbox row exists its stored payload is returned as sent, minus the
// deprecated republish marker; older rows are built with the live builders.

// historyTopic describes one topic's rows.
type historyTopic struct {
	idPrefix string
	// from yields id, bill_id, t (julianday) for the project's rows.
	from  string
	build func(q rowQuerier, billID, id int64) (string, map[string]any, error)
}

var historyTopics = map[string]historyTopic{
	"bill.payment_recorded": {
		idPrefix: "bill-payment:",
		from: `SELECT id, bill_id, COALESCE(julianday(sent_at), julianday(created_at)) AS t
		       FROM bill_payments WHERE project_id = ? AND bill_id IS NOT NULL AND amount_cents > 0`,
		build: paymentRecordedPayload,
	},
	"bill.adjusted": {
		idPrefix: "bill-adjustment:",
		from: `SELECT id, bill_id, julianday(created_at) AS t
		       FROM bill_adjustments WHERE project_id = ?`,
		build: adjustedPayload,
	},
}

// historyCursor is the last row of a page: its julianday and id. The
// julianday is carried as SQLite returned it, so the next page compares
// exactly.
func encodeHistoryCursor(t float64, id int64) string {
	return strconv.FormatFloat(t, 'g', -1, 64) + "_" + strconv.FormatInt(id, 10)
}

func decodeHistoryCursor(s string) (float64, int64, error) {
	tPart, idPart, ok := strings.Cut(s, "_")
	if !ok {
		return 0, 0, errors.New("invalid history cursor")
	}
	t, err := strconv.ParseFloat(tPart, 64)
	if err != nil || math.IsNaN(t) || math.IsInf(t, 0) {
		return 0, 0, errors.New("invalid history cursor")
	}
	id, err := strconv.ParseInt(idPart, 10, 64)
	if err != nil || id <= 0 {
		return 0, 0, errors.New("invalid history cursor")
	}
	return t, id, nil
}

// julianToTime converts a SQLite julianday to UTC, to the millisecond.
func julianToTime(jd float64) time.Time {
	ms := math.Round((jd - 2440587.5) * 86400000)
	return time.UnixMilli(int64(ms)).UTC()
}

func (a *App) EventHistory(ctx *sdk.AppCtx, req sdk.EventHistoryRequest) (sdk.EventHistoryPage, error) {
	topic, ok := historyTopics[req.Topic]
	if !ok {
		return sdk.EventHistoryPage{}, sdk.ErrEventHistoryUnsupported
	}
	if strings.TrimSpace(req.ProjectID) == "" {
		return sdk.EventHistoryPage{}, errors.New("project_id required")
	}
	if ctx == nil || ctx.AppDB() == nil {
		return sdk.EventHistoryPage{}, errors.New("database unavailable")
	}
	db := ctx.AppDB()
	limit := req.Limit
	if limit <= 0 || limit > sdk.EventHistoryMaxLimit {
		limit = sdk.EventHistoryMaxLimit
	}

	where := []string{"r.t IS NOT NULL"}
	args := []any{req.ProjectID}
	if !req.Since.IsZero() {
		where = append(where, "r.t >= julianday(?)")
		args = append(args, req.Since.UTC().Format(time.RFC3339Nano))
	}
	if !req.Until.IsZero() {
		where = append(where, "r.t < julianday(?)")
		args = append(args, req.Until.UTC().Format(time.RFC3339Nano))
	}
	if req.Cursor != "" {
		ct, cid, err := decodeHistoryCursor(req.Cursor)
		if err != nil {
			return sdk.EventHistoryPage{}, err
		}
		where = append(where, "(r.t > ? OR (r.t = ? AND r.id > ?))")
		args = append(args, ct, ct, cid)
	}
	args = append(args, limit+1)
	q := fmt.Sprintf(`SELECT r.id, r.bill_id, r.t, o.payload
		FROM (%s) r
		LEFT JOIN bills_outbox o ON o.id = ? || r.id AND o.project_id = ?
		WHERE %s
		ORDER BY r.t, r.id
		LIMIT ?`, topic.from, strings.Join(where, " AND "))
	// The join's two parameters follow the subquery's project_id.
	args = append([]any{args[0], topic.idPrefix, req.ProjectID}, args[1:]...)

	rows, err := db.Query(q, args...)
	if err != nil {
		return sdk.EventHistoryPage{}, err
	}
	type hrow struct {
		id, bill int64
		t        float64
		stored   sql.NullString
	}
	var found []hrow
	for rows.Next() {
		var r hrow
		if err := rows.Scan(&r.id, &r.bill, &r.t, &r.stored); err != nil {
			rows.Close()
			return sdk.EventHistoryPage{}, err
		}
		found = append(found, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return sdk.EventHistoryPage{}, err
	}

	page := sdk.EventHistoryPage{Events: []sdk.HistoricalEvent{}}
	more := len(found) > limit
	if more {
		found = found[:limit]
	}
	for _, r := range found {
		eventID := topic.idPrefix + strconv.FormatInt(r.id, 10)
		var data []byte
		if r.stored.Valid {
			data, err = storedHistoryPayload(r.stored.String)
		} else {
			var payload map[string]any
			_, payload, err = topic.build(db, r.bill, r.id)
			if err == nil {
				data, err = json.Marshal(payload)
			}
		}
		if err != nil {
			return sdk.EventHistoryPage{}, fmt.Errorf("%s: %w", eventID, err)
		}
		page.Events = append(page.Events, sdk.HistoricalEvent{
			EventID:    eventID,
			Topic:      req.Topic,
			RecordedAt: julianToTime(r.t),
			Data:       data,
		})
	}
	if more {
		last := found[len(found)-1]
		page.NextCursor = encodeHistoryCursor(last.t, last.id)
	}
	return page, nil
}

// storedHistoryPayload returns an outbox payload as it was sent live. The
// deprecated republish route added a `republished` marker; history drops it
// so a reader sees the same payload as live delivery.
func storedHistoryPayload(raw string) ([]byte, error) {
	if !strings.Contains(raw, `"republished"`) {
		return []byte(raw), nil
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, err
	}
	delete(payload, "republished")
	return json.Marshal(payload)
}

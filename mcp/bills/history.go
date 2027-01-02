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
// Payloads are built with the live builders: payment and adjustment fields
// as recorded, the bill snapshot as the bill is now. Readers deduplicate on
// the event id, so an event they already have live counts once.

// historyTopic describes one topic's rows.
type historyTopic struct {
	idPrefix    string
	from, extra string
}

var historyTopics = map[string]historyTopic{
	"bill.payment_recorded": {
		idPrefix: "bill-payment:",
		from:     `SELECT id,bill_id,COALESCE(julianday(sent_at),julianday(created_at)) AS t, id AS payment_id FROM bill_payments WHERE project_id=? AND bill_id IS NOT NULL AND amount_cents>0`,
		extra:    "'',0,''",
	},
	"bill.adjusted": {
		idPrefix: "bill-adjustment:",
		from:     `SELECT id,bill_id,julianday(created_at) AS t,payment_id,kind,amount_minor,reason FROM bill_adjustments WHERE project_id=?`,
		extra:    "r.kind,r.amount_minor,r.reason",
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
		where = append(where, "(r.t,r.id) > (?,?)")
		args = append(args, ct, cid)
	}

	// Join each page in index order. No per-event lookups or separate snapshots.
	q := topic.query(strings.Join(where, " AND "))
	args = append(args, req.ProjectID, limit+1)
	rows, err := db.Query(q, args...)
	if err != nil {
		return sdk.EventHistoryPage{}, err
	}
	defer rows.Close()
	page := sdk.EventHistoryPage{Events: []sdk.HistoricalEvent{}}
	var lastTime float64
	var lastID int64
	for rows.Next() {
		if len(page.Events) == limit {
			page.NextCursor = encodeHistoryCursor(lastTime, lastID)
			break
		}
		var id, bill, adjustmentAmount int64
		var t float64
		var kind, reason string
		var payment, amount sql.NullInt64
		var method, sent, currency sql.NullString
		_, payload, err := scanEventBill(rows, &bill, []any{&id, &bill, &t, &kind, &adjustmentAmount, &reason, &payment, &amount, &method, &sent, &currency})
		if err != nil {
			return sdk.EventHistoryPage{}, err
		}
		eventID := topic.idPrefix + strconv.FormatInt(id, 10)
		if kind != "" {
			mergePayload(payload, adjustmentFields(id, kind, adjustmentAmount, reason), eventID)
		}
		if payment.Valid && kind != "credit" {
			if !amount.Valid {
				return sdk.EventHistoryPage{}, fmt.Errorf("%s: payment unavailable", eventID)
			}
			mergePayload(payload, cashFields(payment.Int64, amount.Int64, method.String, sent.String, currency.String), eventID)
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return sdk.EventHistoryPage{}, err
		}
		page.Events = append(page.Events, sdk.HistoricalEvent{EventID: eventID, Topic: req.Topic, RecordedAt: julianToTime(t), Data: data})
		lastTime, lastID = t, id
	}
	return page, rows.Err()
}

func (topic historyTopic) query(where string) string {
	return fmt.Sprintf(`SELECT r.id,r.bill_id,r.t,%s,r.payment_id,p.amount_cents,p.method,CAST(p.sent_at AS TEXT),p.currency,%s
 FROM (%s) r CROSS JOIN bills b ON b.id=r.bill_id
 LEFT JOIN bill_payments p ON p.id=r.payment_id AND p.bill_id=b.id AND p.project_id=b.project_id
 WHERE %s AND b.project_id=? ORDER BY r.t,r.id LIMIT ?`, topic.extra, billEventColumns, topic.from, where)
}

package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Event history for payment.recorded and invoice.refunded (both marked
// `history: true` in apteva.yaml). A reader such as Analytics pages through
// past payments once, with the same event ids and payloads as live delivery:
//
//	payment.recorded  payments with amount_cents >= 0  payment:<id>
//	invoice.refunded  payments with amount_cents <  0  payment:<id>
//
// RecordedAt is the payment's received_at. A payment with an outbox row
// returns that row's stored payload unchanged; an older one, recorded before
// the outbox existed, gets the payload the live path would have built.
// invoice.paid is not offered: which past payment settled an invoice cannot
// be worked out reliably, and money totals do not need it.

var paymentHistoryTopics = map[string]string{
	"payment.recorded": "p.amount_cents >= 0",
	"invoice.refunded": "p.amount_cents < 0",
}

// historyTimeLayout is fixed-width UTC with milliseconds, which SQLite's
// julianday() reads.
const historyTimeLayout = "2006-01-02T15:04:05.000Z"

func (a *App) EventHistory(ctx *sdk.AppCtx, req sdk.EventHistoryRequest) (sdk.EventHistoryPage, error) {
	cond, ok := paymentHistoryTopics[req.Topic]
	if !ok {
		return sdk.EventHistoryPage{}, sdk.ErrEventHistoryUnsupported
	}
	if strings.TrimSpace(req.ProjectID) == "" {
		return sdk.EventHistoryPage{}, errors.New("project_id is required")
	}
	return paymentHistoryPage(ctx.AppReadDB(), req, cond)
}

func paymentHistoryPage(db *sql.DB, req sdk.EventHistoryRequest, cond string) (sdk.EventHistoryPage, error) {
	limit := req.Limit
	if limit <= 0 || limit > sdk.EventHistoryMaxLimit {
		limit = sdk.EventHistoryMaxLimit
	}
	// Payments without an invoice cannot carry the invoice payload. Every
	// live write sets invoice_id; such rows would only be very old ones.
	where := []string{"p.project_id = ?", "p.invoice_id IS NOT NULL", cond}
	args := []any{req.Topic, req.ProjectID}
	if !req.Since.IsZero() {
		where = append(where, "julianday(p.received_at) >= julianday(?)")
		args = append(args, req.Since.UTC().Format(historyTimeLayout))
	}
	if !req.Until.IsZero() {
		where = append(where, "julianday(p.received_at) < julianday(?)")
		args = append(args, req.Until.UTC().Format(historyTimeLayout))
	}
	if req.Cursor != "" {
		at, id, err := parseHistoryCursor(req.Cursor)
		if err != nil {
			return sdk.EventHistoryPage{}, err
		}
		where = append(where, "(julianday(p.received_at) > julianday(?) OR (julianday(p.received_at) = julianday(?) AND p.id > ?))")
		args = append(args, at, at, id)
	}
	args = append(args, limit+1)
	rows, err := db.Query(`SELECT p.id, p.invoice_id, p.received_at, o.payload
		 FROM payments p
		 LEFT JOIN billing_outbox o ON o.id = 'payment:' || p.id AND o.topic = ?
		 WHERE `+strings.Join(where, " AND ")+`
		 ORDER BY julianday(p.received_at), p.id
		 LIMIT ?`, args...)
	if err != nil {
		return sdk.EventHistoryPage{}, err
	}
	type found struct {
		id, invoiceID int64
		receivedAt    string
		stored        sql.NullString
	}
	var list []found
	for rows.Next() {
		var f found
		if err := rows.Scan(&f.id, &f.invoiceID, &f.receivedAt, &f.stored); err != nil {
			rows.Close()
			return sdk.EventHistoryPage{}, err
		}
		list = append(list, f)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return sdk.EventHistoryPage{}, err
	}

	page := sdk.EventHistoryPage{Events: []sdk.HistoricalEvent{}}
	if len(list) > limit {
		list = list[:limit]
		last := list[len(list)-1]
		page.NextCursor = formatHistoryCursor(last.receivedAt, last.id)
	}
	for _, f := range list {
		eventID := fmt.Sprintf("payment:%d", f.id)
		recordedAt, err := parseBillingTime(f.receivedAt)
		if err != nil {
			recordedAt, err = parseLegacyReceivedAt(f.receivedAt)
			if err != nil {
				return sdk.EventHistoryPage{}, fmt.Errorf("payment %d: received_at %q: %w", f.id, f.receivedAt, err)
			}
		}
		data := json.RawMessage(f.stored.String)
		if !f.stored.Valid {
			_, payload, err := invoiceEventPayload(db, f.invoiceID, eventID, f.id)
			if err != nil {
				return sdk.EventHistoryPage{}, fmt.Errorf("payment %d: %w", f.id, err)
			}
			if data, err = json.Marshal(payload); err != nil {
				return sdk.EventHistoryPage{}, err
			}
		}
		page.Events = append(page.Events, sdk.HistoricalEvent{EventID: eventID, Topic: req.Topic, RecordedAt: recordedAt, Data: data})
	}
	return page, nil
}

// The cursor keeps the last row's stored received_at verbatim, so the
// julianday comparison on the next page matches that row exactly.
func formatHistoryCursor(receivedAt string, id int64) string {
	return strconv.FormatInt(id, 10) + "|" + receivedAt
}

func parseHistoryCursor(cursor string) (string, int64, error) {
	idPart, at, ok := strings.Cut(cursor, "|")
	id, err := strconv.ParseInt(idPart, 10, 64)
	if !ok || err != nil || at == "" {
		return "", 0, errors.New("invalid history cursor")
	}
	return at, id, nil
}

// parseLegacyReceivedAt reads the forms older versions stored before
// migration 012 rewrote them: "2025-12-12 07:15:44.703+00" and a space
// separated timestamp without an offset (taken as UTC).
func parseLegacyReceivedAt(s string) (time.Time, error) {
	for _, layout := range []string{"2006-01-02 15:04:05.999999999-07", "2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05.999999999"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, errors.New("unrecognised timestamp")
}

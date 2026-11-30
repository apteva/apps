package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Money events go through bills_outbox: they are written in the transaction
// that records the money and delivered afterwards with acknowledgment, so a
// crash or a gateway error between the write and the emit cannot lose one.
// Lifecycle events (bill.added, bill.approved, ...) still use emitBill.
//
// Event IDs are stable and double as the outbox primary key:
//
//	bill.payment_recorded  bill-payment:<payment_id>
//	bill.paid              bill-payment:<payment_id>:paid
//	bill.adjusted          bill-adjustment:<adjustment_id>
//
// Consumers deduplicate on event_id; event history and the deprecated
// republish route reuse the same IDs.

const (
	outboxBatch     = 100
	outboxMaxRounds = 20
)

// outboxTimeout bounds one publish; a var so tests can shorten it.
var outboxTimeout = 5 * time.Second

var outboxMu sync.Mutex

// rowQuerier is satisfied by *sql.Tx and *sql.DB, so the live path (inside
// the writing transaction) and event history (a plain read) build payloads
// with the same code.
type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

// billEventFields is the bill snapshot every money event carries: the same
// fields emitBill sends.
func billEventFields(q rowQuerier, billID int64) (string, map[string]any, error) {
	var (
		pid, invoiceNumber, status, currency, category, due, paidAt, sourceKey string
		vendorID, total, paid, credit                                          int64
	)
	err := q.QueryRow(
		`SELECT b.project_id, b.vendor_id, COALESCE(b.vendor_invoice_number,''), b.status,
		        b.total_cents, b.amount_paid_cents, b.currency, COALESCE(b.category,''),
		        COALESCE(CAST(b.due_date AS TEXT),''), COALESCE(CAST(b.paid_at AS TEXT),''),
		        COALESCE((SELECT sum(a.amount_minor) FROM bill_adjustments a WHERE a.bill_id = b.id AND a.kind = 'credit'),0),
		        COALESCE((SELECT s.source_key FROM bill_sources s WHERE s.bill_id = b.id),'')
		 FROM bills b WHERE b.id = ?`, billID,
	).Scan(&pid, &vendorID, &invoiceNumber, &status, &total, &paid, &currency, &category, &due, &paidAt, &credit, &sourceKey)
	if err != nil {
		return "", nil, err
	}
	return pid, map[string]any{
		"id":                    billID,
		"vendor_id":             vendorID,
		"vendor_invoice_number": invoiceNumber,
		"status":                status,
		"total_cents":           total,
		"amount_paid_cents":     paid,
		"credit_minor":          credit,
		"currency":              currency,
		"category":              category,
		"due_date":              due,
		"paid_at":               paidAt,
		"source_key":            sourceKey,
	}, nil
}

// paymentEventFields names the payment the way Billing's payment.recorded
// does (payment_id, payment_amount_cents, payment_method), with sent_at as the
// date the money left. Refunds and reversals are negative amounts.
func paymentEventFields(q rowQuerier, paymentID int64) (map[string]any, error) {
	var amount int64
	var method, sentAt, currency string
	if err := q.QueryRow(
		`SELECT amount_cents, method, CAST(sent_at AS TEXT), currency FROM bill_payments WHERE id = ?`, paymentID,
	).Scan(&amount, &method, &sentAt, &currency); err != nil {
		return nil, err
	}
	return map[string]any{
		"payment_id":           paymentID,
		"payment_amount_cents": amount,
		"payment_method":       method,
		"payment_currency":     strings.ToUpper(currency),
		"sent_at":              sentAt,
	}, nil
}

// adjustmentEventFields describes an adjustment. Refunds and reversals carry
// their negative payment's cash fields; credits carry none, since no money
// moved.
func adjustmentEventFields(q rowQuerier, adjustmentID int64) (map[string]any, error) {
	var kind, reason string
	var amount int64
	var paymentID sql.NullInt64
	if err := q.QueryRow(
		`SELECT kind, amount_minor, reason, payment_id FROM bill_adjustments WHERE id = ?`, adjustmentID,
	).Scan(&kind, &amount, &reason, &paymentID); err != nil {
		return nil, err
	}
	fields := map[string]any{
		"adjustment_id":           adjustmentID,
		"adjustment_kind":         kind,
		"adjustment_amount_minor": amount,
		"adjustment_reason":       reason,
	}
	if kind != "credit" && paymentID.Valid {
		cash, err := paymentEventFields(q, paymentID.Int64)
		if err != nil {
			return nil, err
		}
		for k, v := range cash {
			fields[k] = v
		}
	}
	return fields, nil
}

func paymentEventID(paymentID int64) string { return fmt.Sprintf("bill-payment:%d", paymentID) }

func adjustmentEventID(adjustmentID int64) string {
	return fmt.Sprintf("bill-adjustment:%d", adjustmentID)
}

func mergePayload(base, extra map[string]any, eventID string) map[string]any {
	for k, v := range extra {
		base[k] = v
	}
	base["event_id"] = eventID
	return base
}

// paymentRecordedPayload is the bill.payment_recorded payload. The live path
// and event history both use it.
func paymentRecordedPayload(q rowQuerier, billID, paymentID int64) (string, map[string]any, error) {
	pid, bill, err := billEventFields(q, billID)
	if err != nil {
		return "", nil, err
	}
	cash, err := paymentEventFields(q, paymentID)
	if err != nil {
		return "", nil, err
	}
	return pid, mergePayload(bill, cash, paymentEventID(paymentID)), nil
}

// adjustedPayload is the bill.adjusted payload. The live path and event
// history both use it.
func adjustedPayload(q rowQuerier, billID, adjustmentID int64) (string, map[string]any, error) {
	pid, bill, err := billEventFields(q, billID)
	if err != nil {
		return "", nil, err
	}
	adj, err := adjustmentEventFields(q, adjustmentID)
	if err != nil {
		return "", nil, err
	}
	return pid, mergePayload(bill, adj, adjustmentEventID(adjustmentID)), nil
}

// writeOutboxTx writes one event; its event_id is the row id. With requeue, an
// existing row is reset to undelivered with a fresh payload (the republish
// path); otherwise an existing ID is left alone, so a retried write never
// queues a duplicate.
func writeOutboxTx(tx *sql.Tx, pid, topic string, payload map[string]any, requeue bool) error {
	eventID, _ := payload["event_id"].(string)
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	q := `INSERT OR IGNORE INTO bills_outbox(id, project_id, topic, payload) VALUES(?,?,?,?)`
	if requeue {
		q = `INSERT INTO bills_outbox(id, project_id, topic, payload) VALUES(?,?,?,?)
		     ON CONFLICT(id) DO UPDATE SET payload = excluded.payload, topic = excluded.topic,
		       delivered_at = NULL, attempts = 0, last_error = NULL`
	}
	_, err = tx.Exec(q, eventID, pid, topic, string(raw))
	return err
}

// queuePaymentEventsTx queues bill.payment_recorded for a new payment, and
// bill.paid when this payment is the one that settled the bill.
func queuePaymentEventsTx(tx *sql.Tx, billID, paymentID int64, settled bool) error {
	pid, payload, err := paymentRecordedPayload(tx, billID, paymentID)
	if err != nil {
		return err
	}
	if err := writeOutboxTx(tx, pid, "bill.payment_recorded", payload, false); err != nil {
		return err
	}
	if !settled {
		return nil
	}
	paid := map[string]any{}
	for k, v := range payload {
		paid[k] = v
	}
	paid["event_id"] = paymentEventID(paymentID) + ":paid"
	return writeOutboxTx(tx, pid, "bill.paid", paid, false)
}

func queueAdjustmentEventTx(tx *sql.Tx, billID, adjustmentID int64, requeue bool, extra map[string]any) error {
	pid, payload, err := adjustedPayload(tx, billID, adjustmentID)
	if err != nil {
		return err
	}
	for k, v := range extra {
		payload[k] = v
	}
	return writeOutboxTx(tx, pid, "bill.adjusted", payload, requeue)
}

// outboxSync makes kickOutbox deliver before returning. Tests set it; the
// app delivers in the background so a slow gateway never holds up a request.
var outboxSync bool

// kickOutbox starts delivery right after a write. Anything it can't deliver
// stays pending for the bills-outbox worker.
func kickOutbox(ctx *sdk.AppCtx) {
	if outboxSync {
		_ = flushOutbox(ctx)
		return
	}
	go func() { _ = flushOutbox(ctx) }()
}

// publishOutboxEvent sends one event with its outbox id as the platform event
// id (PublishAppEvent), which event history requires. A platform client
// without the event bus falls back to the acknowledged emit. Either way the
// wait is bounded by outboxTimeout; a late success is harmless because the
// event id lets the platform and consumers drop the retry.
func publishOutboxEvent(ctx *sdk.AppCtx, id, pid, topic string, payload map[string]any) error {
	bus := ctx.EventBusAPI()
	if bus == nil {
		c, cancel := context.WithTimeout(context.Background(), outboxTimeout)
		defer cancel()
		return ctx.EmitWithProjectAck(c, topic, pid, payload)
	}
	done := make(chan error, 1)
	go func() { done <- bus.PublishAppEvent(pid, id, topic, payload) }()
	select {
	case err := <-done:
		return err
	case <-time.After(outboxTimeout):
		return errors.New("event publish timed out")
	}
}

// flushOutbox delivers pending events oldest first and stops at the first
// failure, so order is kept and the worker retries on its next run.
func flushOutbox(ctx *sdk.AppCtx) error {
	if ctx == nil || ctx.AppDB() == nil {
		return nil
	}
	outboxMu.Lock()
	defer outboxMu.Unlock()
	db := ctx.AppDB()
	for round := 0; round < outboxMaxRounds; round++ {
		rows, err := db.Query(`SELECT id, project_id, topic, payload FROM bills_outbox WHERE delivered_at IS NULL ORDER BY rowid LIMIT ?`, outboxBatch)
		if err != nil {
			return err
		}
		type event struct{ id, pid, topic, raw string }
		var events []event
		for rows.Next() {
			var ev event
			if err := rows.Scan(&ev.id, &ev.pid, &ev.topic, &ev.raw); err != nil {
				rows.Close()
				return err
			}
			events = append(events, ev)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, ev := range events {
			var payload map[string]any
			if err := json.Unmarshal([]byte(ev.raw), &payload); err != nil {
				return err
			}
			if err := publishOutboxEvent(ctx, ev.id, ev.pid, ev.topic, payload); err != nil {
				_, _ = db.Exec(`UPDATE bills_outbox SET attempts = attempts + 1, last_error = ? WHERE id = ?`, err.Error(), ev.id)
				return err
			}
			if _, err := db.Exec(`UPDATE bills_outbox SET delivered_at = ?, last_error = NULL WHERE id = ?`, nowRFC3339(), ev.id); err != nil {
				return err
			}
		}
		if len(events) < outboxBatch {
			return nil
		}
	}
	return nil
}

func billsWorkers() []sdk.Worker {
	return []sdk.Worker{{Name: "bills-outbox", Schedule: "@every 30s", Run: func(_ context.Context, ctx *sdk.AppCtx) error {
		if err := flushOutbox(ctx); err != nil && ctx.Logger() != nil {
			ctx.Logger().Warn("bills outbox delivery", "error", err.Error())
		}
		return nil
	}}}
}

// republishPayments requeues bill.payment_recorded for every positive
// payment and bill.adjusted for every refund, reversal and credit in the
// project, with their original event IDs, so a consumer can backfill
// history. Bill fields reflect the bill as it is now; payment fields are the
// recorded ones. since (optional, RFC3339 or date) limits by sent_at or the
// adjustment's created_at.
func republishPayments(db *sql.DB, pid, since string) (payments, adjustments int, err error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	type row struct{ id, bill int64 }
	collect := func(q string, args ...any) ([]row, error) {
		rows, err := tx.Query(q, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.bill); err != nil {
				return nil, err
			}
			out = append(out, r)
		}
		return out, rows.Err()
	}
	sinceArgs := []any{pid}
	sinceSQL := func(col string) string { return "" }
	if since != "" {
		sinceSQL = func(col string) string { return " AND julianday(" + col + ") >= julianday(?)" }
		sinceArgs = append(sinceArgs, since)
	}
	// Positive payments; negative rows belong to adjustments.
	pays, err := collect(`SELECT p.id, p.bill_id FROM bill_payments p
		WHERE p.project_id = ? AND p.bill_id IS NOT NULL AND p.amount_cents > 0`+sinceSQL("p.sent_at")+` ORDER BY p.id`, sinceArgs...)
	if err != nil {
		return 0, 0, err
	}
	adjs, err := collect(`SELECT a.id, a.bill_id FROM bill_adjustments a
		WHERE a.project_id = ?`+sinceSQL("a.created_at")+` ORDER BY a.id`, sinceArgs...)
	if err != nil {
		return 0, 0, err
	}
	mark := map[string]any{"republished": true}
	for _, p := range pays {
		pid, payload, err := paymentRecordedPayload(tx, p.bill, p.id)
		if err != nil {
			return 0, 0, err
		}
		payload["republished"] = true
		if err := writeOutboxTx(tx, pid, "bill.payment_recorded", payload, true); err != nil {
			return 0, 0, err
		}
	}
	for _, a := range adjs {
		if err := queueAdjustmentEventTx(tx, a.bill, a.id, true, mark); err != nil {
			return 0, 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return len(pays), len(adjs), nil
}

// POST /payments/republish[?project_id=][&since=]
//
// Deprecated in 0.5.0: readers fetch past events through event history
// instead (see history.go). Kept for one more release. Operator action, not
// an MCP tool, so agents cannot run it. Delegated application users are
// refused. Delivery happens through the outbox.
func (a *App) handleHTTPRepublishPayments(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	if statsRequestDelegated(r) {
		httpErr(w, http.StatusForbidden, "republish is unavailable to delegated application users")
		return
	}
	if statsRequestUser(r) <= 0 {
		httpErr(w, http.StatusUnauthorized, "authenticated user required")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	since := strings.TrimSpace(r.URL.Query().Get("since"))
	if since != "" {
		if _, e1 := time.Parse(time.RFC3339, since); e1 != nil {
			if _, e2 := time.Parse("2006-01-02", since); e2 != nil {
				httpErr(w, http.StatusBadRequest, "since must be RFC3339 or YYYY-MM-DD")
				return
			}
		}
	}
	ctx := getAppCtx(r)
	if ctx == nil || ctx.AppDB() == nil {
		httpErr(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	payments, adjustments, err := republishPayments(ctx.AppDB(), pid, since)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	kickOutbox(ctx)
	w.Header().Set("Deprecation", "true")
	httpJSON(w, map[string]any{"queued_payments": payments, "queued_adjustments": adjustments, "project_id": pid,
		"deprecated": "use event history (bill.payment_recorded, bill.adjusted) instead; removed in a later release"})
}

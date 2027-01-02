package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Money events go through the SDK outbox: they are added in the transaction
// that records the money and the SDK delivers them afterwards, retrying until
// the platform takes them, so a crash or a gateway error between the write
// and the delivery cannot lose one. Lifecycle events (bill.added,
// bill.approved, ...) still use emitBill.
//
// Event IDs are stable:
//
//	bill.payment_recorded  bill-payment:<payment_id>
//	bill.paid              bill-payment:<payment_id>:paid
//	bill.adjusted          bill-adjustment:<adjustment_id>
//
// Consumers deduplicate on event_id; event history reuses the same IDs.

// rowQuerier is satisfied by *sql.Tx and *sql.DB, so the live path (inside
// the writing transaction) and event history (a plain read) build payloads
// with the same code.
type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

const billEventColumns = `b.project_id, b.vendor_id, COALESCE(b.vendor_invoice_number,''), b.status,
		        b.total_cents, b.amount_paid_cents, b.currency, COALESCE(b.category,''),
		        COALESCE(CAST(b.due_date AS TEXT),''), COALESCE(CAST(b.paid_at AS TEXT),''),
		        COALESCE((SELECT sum(a.amount_minor) FROM bill_adjustments a WHERE a.bill_id = b.id AND a.kind = 'credit'),0),
		        COALESCE((SELECT s.source_key FROM bill_sources s WHERE s.bill_id = b.id),'')`

func billEventFields(q rowQuerier, billID int64) (string, map[string]any, error) {
	return scanEventBill(q.QueryRow("SELECT "+billEventColumns+" FROM bills b WHERE b.id=?", billID), &billID, nil)
}

// History prepends event columns to the same snapshot used for live delivery.
func scanEventBill(row rowScanner, id *int64, prefix []any) (string, map[string]any, error) {
	var (
		pid, invoiceNumber, status, currency, category, due, paidAt, sourceKey string
		vendorID, total, paid, credit                                          int64
	)
	err := row.Scan(append(prefix, &pid, &vendorID, &invoiceNumber, &status, &total, &paid, &currency, &category, &due, &paidAt, &credit, &sourceKey)...)
	billID := *id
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
	return cashFields(paymentID, amount, method, sentAt, currency), nil
}
func cashFields(paymentID, amount int64, method, sentAt, currency string) map[string]any {
	return map[string]any{
		"payment_id":           paymentID,
		"payment_amount_cents": amount,
		"payment_method":       method,
		"payment_currency":     strings.ToUpper(currency),
		"sent_at":              sentAt,
	}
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
	fields := adjustmentFields(adjustmentID, kind, amount, reason)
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

// addEventTx adds one event to the SDK outbox in the writing transaction.
// Events about one bill share an order key, so a bill's payment arrives
// before the bill.paid it caused.
func addEventTx(tx *sql.Tx, pid, topic string, billID int64, payload map[string]any) error {
	eventID, _ := payload["event_id"].(string)
	var outbox *sdk.EventOutbox
	if globalCtx != nil {
		outbox = globalCtx.EventOutbox()
	}
	return outbox.Add(tx, sdk.OutboxEvent{
		ProjectID: pid,
		EventID:   eventID,
		Topic:     topic,
		Data:      payload,
		OrderKey:  fmt.Sprintf("bill:%d", billID),
	})
}

// queuePaymentEventsTx queues bill.payment_recorded for a new payment, and
// bill.paid when this payment is the one that settled the bill.
func queuePaymentEventsTx(tx *sql.Tx, billID, paymentID int64, settled bool) error {
	pid, payload, err := paymentRecordedPayload(tx, billID, paymentID)
	if err != nil {
		return err
	}
	if err := addEventTx(tx, pid, "bill.payment_recorded", billID, payload); err != nil {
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
	return addEventTx(tx, pid, "bill.paid", billID, paid)
}

func queueAdjustmentEventTx(tx *sql.Tx, billID, adjustmentID int64) error {
	pid, payload, err := adjustedPayload(tx, billID, adjustmentID)
	if err != nil {
		return err
	}
	return addEventTx(tx, pid, "bill.adjusted", billID, payload)
}

// outboxSync makes kickOutbox deliver before returning. Tests set it; in the
// app the SDK's worker picks the events up on its own.
var outboxSync bool

func kickOutbox(ctx *sdk.AppCtx) {
	if outboxSync {
		_ = flushOutbox(ctx)
	}
}

// flushOutbox delivers what is waiting now instead of on the SDK worker's
// next look.
func flushOutbox(ctx *sdk.AppCtx) error {
	_, err := ctx.EventOutbox().DeliverPending(context.Background())
	return err
}

// importLegacyOutbox moves rows from bills_outbox, the outbox Bills kept
// before the SDK had one, into the SDK outbox with their ids and delivery
// state, then empties it. The table stays so an older version still finds it.
func importLegacyOutbox(ctx *sdk.AppCtx) (int, error) {
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT id, project_id, topic, payload, delivered_at IS NOT NULL, created_at FROM bills_outbox ORDER BY rowid`)
	if err != nil {
		return 0, err
	}
	var events []sdk.OutboxImport
	for rows.Next() {
		var ev sdk.OutboxImport
		var payload, created string
		if err := rows.Scan(&ev.EventID, &ev.ProjectID, &ev.Topic, &payload, &ev.Delivered, &created); err != nil {
			rows.Close()
			return 0, err
		}
		ev.Payload = json.RawMessage(payload)
		if t, err := time.Parse("2006-01-02 15:04:05", created); err == nil {
			ev.RecordedAt = t
		}
		events = append(events, ev)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(events) == 0 {
		return 0, err
	}
	copied, err := sdk.ImportOutbox(ctx, tx, events)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM bills_outbox`); err != nil {
		return 0, err
	}
	return copied, tx.Commit()
}

func adjustmentFields(adjustmentID int64, kind string, amount int64, reason string) map[string]any {
	return map[string]any{
		"adjustment_id":           adjustmentID,
		"adjustment_kind":         kind,
		"adjustment_amount_minor": amount,
		"adjustment_reason":       reason,
	}
}

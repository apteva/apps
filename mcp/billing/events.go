package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// rowQuerier is satisfied by *sql.Tx and *sql.DB, so the live path (inside
// the writing transaction) and event history (on the read pool) build the
// same payload.
type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

// invoiceEventPayload builds the payload of an invoice or payment event: the
// invoice fields, plus the payment's own fields when paymentID is set.
func invoiceEventPayload(q rowQuerier, id int64, key string, paymentID int64) (string, map[string]any, error) {
	var inv Invoice
	var meta string
	var accounting, due, paid, finalized, number sql.NullString
	err := q.QueryRow(`SELECT project_id,customer_id,status,currency,total_cents,amount_paid_cents,metadata,accounting_date,due_date,paid_at,finalized_at,number,created_at,provider FROM invoices WHERE id=?`, id).Scan(&inv.ProjectID, &inv.CustomerID, &inv.Status, &inv.Currency, &inv.TotalCents, &inv.AmountPaidCents, &meta, &accounting, &due, &paid, &finalized, &number, &inv.CreatedAt, &inv.Provider)
	if err != nil {
		return "", nil, err
	}
	payload := map[string]any{"event_id": key, "id": id, "customer_id": inv.CustomerID, "status": inv.Status, "currency": inv.Currency, "total_cents": inv.TotalCents, "amount_paid_cents": inv.AmountPaidCents, "metadata": json.RawMessage(meta), "accounting_date": accounting.String, "due_date": due.String, "paid_at": paid.String, "finalized_at": finalized.String, "number": number.String, "created_at": inv.CreatedAt, "provider": inv.Provider}
	if paymentID != 0 {
		var p Payment
		if err := q.QueryRow("SELECT id,amount_cents,method,received_at FROM payments WHERE id=?", paymentID).Scan(&p.ID, &p.AmountCents, &p.Method, &p.ReceivedAt); err != nil {
			return "", nil, err
		}
		payload["payment_id"] = p.ID
		payload["payment_amount_cents"] = p.AmountCents
		payload["payment_method"] = p.Method
		payload["received_at"] = p.ReceivedAt
	}
	return inv.ProjectID, payload, nil
}

func queueInvoiceEventTx(tx *sql.Tx, id int64, topic, key string, paymentID int64) error {
	pid, payload, err := invoiceEventPayload(tx, id, key, paymentID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT OR IGNORE INTO billing_outbox(id,project_id,topic,payload) VALUES(?,?,?,?)", key, pid, topic, string(raw))
	return err
}

func flushOutbox(ctx *sdk.AppCtx) error {
	unlock := operationLock(fmt.Sprintf("outbox:%p", ctx.AppDB()))
	defer unlock()
	rows, err := ctx.AppDB().Query("SELECT id,project_id,topic,payload FROM billing_outbox WHERE delivered_at IS NULL ORDER BY rowid LIMIT 100")
	if err != nil {
		return err
	}
	type event struct{ id, pid, topic, raw string }
	var events []event
	for rows.Next() {
		var ev event
		if err = rows.Scan(&ev.id, &ev.pid, &ev.topic, &ev.raw); err != nil {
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
		if err = json.Unmarshal([]byte(ev.raw), &payload); err != nil {
			return err
		}
		if err = publishOutboxEvent(ctx, ev.pid, ev.id, ev.topic, payload); err != nil {
			return err
		}
		if _, err = ctx.AppDB().Exec("UPDATE billing_outbox SET delivered_at=? WHERE id=?", nowRFC3339(), ev.id); err != nil {
			return err
		}
	}
	return nil
}

// publishOutboxEvent sends one outbox row with its row id as the event id, so
// a live delivery and the same event read back from history share one id.
// Platforms without the event bus fall back to the acknowledged emit.
func publishOutboxEvent(ctx *sdk.AppCtx, pid, eventID, topic string, payload map[string]any) error {
	if bus := ctx.EventBusAPI(); bus != nil {
		return bus.PublishAppEvent(pid, eventID, topic, payload)
	}
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return ctx.EmitWithProjectAck(c, topic, pid, payload)
}

func billingWorkers(a *App) []sdk.Worker {
	return []sdk.Worker{{Name: "billing-reconcile", Schedule: "@every 30s", Run: func(c context.Context, ctx *sdk.AppCtx) error {
		if err := a.recoverUnsentClaims(c, ctx); err != nil {
			ctx.Logger().Warn("unsent billing recovery", "error", err.Error())
		}
		if err := a.recoverLegacyPayments(ctx); err != nil {
			ctx.Logger().Warn("legacy billing recovery", "error", err.Error())
		}
		if err := a.recoverProviderOperations(c, ctx); err != nil {
			ctx.Logger().Warn("billing recovery", "error", err.Error())
		}
		if err := a.drainWebhookInbox(ctx); err != nil {
			ctx.Logger().Warn("billing webhook retry", "error", err.Error())
		}
		return flushOutbox(ctx)
	}}}
}

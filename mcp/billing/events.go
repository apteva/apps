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

// queueInvoiceEventTx adds an invoice or payment event to the SDK outbox in
// the transaction that wrote it. The SDK delivers it once the transaction
// commits and retries until the platform takes it. Events about one invoice
// share an order key, so they arrive in the order they happened.
func queueInvoiceEventTx(tx *sql.Tx, id int64, topic, key string, paymentID int64) error {
	pid, payload, err := invoiceEventPayload(tx, id, key, paymentID)
	if err != nil {
		return err
	}
	return appOutbox().Add(tx, sdk.OutboxEvent{
		ProjectID: pid,
		EventID:   key,
		Topic:     topic,
		Data:      payload,
		OrderKey:  fmt.Sprintf("invoice:%d", id),
	})
}

// appOutbox is the SDK outbox of the mounted app. Store functions run with a
// transaction only, so they reach it through globalCtx.
func appOutbox() *sdk.EventOutbox {
	if globalCtx == nil {
		return nil
	}
	return globalCtx.EventOutbox()
}

// flushOutbox delivers what is waiting now instead of on the SDK worker's
// next look. Callers use it after a provider webhook so the event goes out
// before the response; tests use it to deliver synchronously.
func flushOutbox(ctx *sdk.AppCtx) error {
	_, err := ctx.EventOutbox().DeliverPending(context.Background())
	return err
}

// importLegacyOutbox moves rows from billing_outbox, the outbox Billing kept
// before the SDK had one, into the SDK outbox with their ids and delivery
// state, then empties it. The table stays so an older version still finds it.
func importLegacyOutbox(ctx *sdk.AppCtx) (int, error) {
	db := ctx.AppDB()
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT id, project_id, topic, payload, delivered_at IS NOT NULL, created_at FROM billing_outbox ORDER BY rowid`)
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
	if _, err := tx.Exec(`DELETE FROM billing_outbox`); err != nil {
		return 0, err
	}
	return copied, tx.Commit()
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
		return nil
	}}}
}

package main

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestManualPaymentAndRefundRetries(t *testing.T) {
	ctx := newTestCtx(t)
	a := &App{}
	c := mustCustomer(t, ctx, "ledger@example.com", "Ledger")
	inv := mustFinalize(t, ctx, mustDraft(t, ctx, c.ID, []any{line("X", 1, 10000, 0)}).ID)
	post := func(amount, key string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/payments", strings.NewReader(fmt.Sprintf(`{"invoice_id":%d,"amount_cents":%s,"method":"wire","external_id":"%s"}`, inv.ID, amount, key)))
		w := httptest.NewRecorder()
		a.handleHTTPPaymentRecord(w, r)
		if w.Code != want {
			t.Fatalf("got %d for %s: %s", w.Code, amount, w.Body.String())
		}
	}
	post("120.9", "invalid", 400)
	post("-1.5", "invalid", 400)
	post("3000", "manual-a", 200)
	post("3000", "manual-a", 200)
	post("3001", "manual-a", 400)
	post("-500", "manual-b", 200)
	post("-500", "manual-b", 200)
	post("3000", "manual-c", 200)
	got, err := dbInvoiceGetByID(ctx.AppDB(), "test-proj", inv.ID)
	if err != nil || got.AmountPaidCents != 5500 {
		t.Fatalf("balance after retries: %+v %v", got, err)
	}
	if _, err := a.toolPaymentsRecord(ctx, map[string]any{"invoice_id": inv.ID, "amount_cents": 12.5, "method": "cash"}); err == nil || !strings.Contains(err.Error(), "whole number") {
		t.Fatalf("fractional payment: %v", err)
	}
}

func TestCustomerInvoiceSearchAndDueBoundaries(t *testing.T) {
	ctx := newTestCtx(t)
	db := ctx.AppDB()
	c := mustCustomer(t, ctx, "customer@example.com", "Winter Workshop")
	inv := mustFinalize(t, ctx, mustDraft(t, ctx, c.ID, []any{line("X", 1, 10000, 0)}).ID)
	rows, err := dbInvoiceSearch(db, "test-proj", invoiceFilters{q: "winter work", limit: 50, sort: "due_date"})
	if err != nil || len(rows) != 1 || rows[0].ID != inv.ID {
		t.Fatalf("customer search: %+v %v", rows, err)
	}
	for _, tc := range []struct {
		due  string
		want int
	}{
		{"2026-01-02", 0}, {"2026-01-01", 1}, {"2026-01-02T11:59:59Z", 1}, {"2026-01-02T12:00:00Z", 0}, {"", 0},
	} {
		if _, err := db.Exec("UPDATE invoices SET due_date=? WHERE id=?", tc.due, inv.ID); err != nil {
			t.Fatal(err)
		}
		s, err := dbBillingStats(db, []string{"test-proj"}, 6, "USD", "USD", time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		if s.OverdueInvoices != tc.want || s.OverdueCents != int64(tc.want*10000) {
			t.Fatalf("due %s got %+v", tc.due, s)
		}
	}
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// failingEmitter refuses every acknowledged emit, like a gateway outage.
type failingEmitter struct{}

func (failingEmitter) EmitWithProject(string, string, any) {}
func (failingEmitter) EmitWithProjectAck(context.Context, string, string, any) error {
	return errors.New("gateway down")
}

func newEventsCtx(t *testing.T) (*sdk.AppCtx, *tk.EmitRecorder) {
	t.Helper()
	rec := tk.NewEmitRecorder()
	return newTestCtx(t, tk.WithEmitter(rec)), rec
}

func eventData(t *testing.T, ev tk.EmittedEvent) map[string]any {
	t.Helper()
	raw, err := json.Marshal(ev.Data)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func pendingOutbox(t *testing.T, ctx *sdk.AppCtx) int {
	t.Helper()
	var n int
	if err := ctx.AppDB().QueryRow(`SELECT count(*) FROM bills_outbox WHERE delivered_at IS NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func approvedBill(t *testing.T, ctx *sdk.AppCtx, inv string, cents int64) *Bill {
	t.Helper()
	v := mustVendor(t, ctx, inv+"@vendor.test", "Vendor "+inv)
	b := mustBill(t, ctx, v.ID, inv, []any{line("Service", 1, cents, 0)})
	return mustApprove(t, ctx, b.ID)
}

func TestPaymentRecordedCarriesPaymentAndSettles(t *testing.T) {
	ctx, rec := newEventsCtx(t)
	app := &App{}
	b := approvedBill(t, ctx, "INV-P1", 10000)
	if _, err := app.toolBillPaymentsRecord(ctx, map[string]any{"bill_id": b.ID, "amount_cents": int64(4000), "method": "wire", "sent_at": "2026-11-02T10:00:00Z", "request_key": "p1"}); err != nil {
		t.Fatal(err)
	}
	got := rec.EventsByTopic("bill.payment_recorded")
	if len(got) != 1 || len(rec.EventsByTopic("bill.paid")) != 0 {
		t.Fatalf("after partial payment: recorded=%d paid=%d", len(got), len(rec.EventsByTopic("bill.paid")))
	}
	d := eventData(t, got[0])
	payID := int64(d["payment_id"].(float64))
	if d["event_id"] != paymentEventID(payID) || d["payment_amount_cents"].(float64) != 4000 || d["payment_method"] != "wire" ||
		d["sent_at"] != "2026-11-02T10:00:00Z" || d["amount_paid_cents"].(float64) != 4000 || d["total_cents"].(float64) != 10000 {
		t.Fatalf("payload=%v", d)
	}

	// A retry with the same request_key sends nothing new.
	if _, err := app.toolBillPaymentsRecord(ctx, map[string]any{"bill_id": b.ID, "amount_cents": int64(4000), "method": "wire", "sent_at": "2026-11-02T10:00:00Z", "request_key": "p1"}); err != nil {
		t.Fatal(err)
	}
	if n := len(rec.EventsByTopic("bill.payment_recorded")); n != 1 {
		t.Fatalf("replay re-sent: %d events", n)
	}

	if _, err := app.toolBillPaymentsRecord(ctx, map[string]any{"bill_id": b.ID, "amount_cents": int64(6000), "method": "ach", "request_key": "p2"}); err != nil {
		t.Fatal(err)
	}
	paid := rec.EventsByTopic("bill.paid")
	if len(rec.EventsByTopic("bill.payment_recorded")) != 2 || len(paid) != 1 {
		t.Fatalf("after settling: recorded=%d paid=%d", len(rec.EventsByTopic("bill.payment_recorded")), len(paid))
	}
	if pd := eventData(t, paid[0]); pd["status"] != "paid" || !strings.HasSuffix(pd["event_id"].(string), ":paid") || pd["payment_amount_cents"].(float64) != 6000 {
		t.Fatalf("paid payload=%v", pd)
	}
	if pendingOutbox(t, ctx) != 0 {
		t.Fatal("outbox not drained")
	}
}

func TestBillsCreatedPaidSendPaymentEvents(t *testing.T) {
	ctx, rec := newEventsCtx(t)
	app := &App{}
	v := mustVendor(t, ctx, "card@vendor.test", "Card Vendor")
	// Tool path, fully paid.
	if _, err := app.toolBillsCreate(ctx, map[string]any{
		"vendor_id": v.ID, "vendor_invoice_number": "C-1", "line_items": []any{line("Seat", 1, 5000, 0)},
		"paid": map[string]any{"method": "card", "paid_at": "2026-10-15T00:00:00Z"},
	}); err != nil {
		t.Fatal(err)
	}
	// Tool path, partial: recorded but not paid.
	if _, err := app.toolBillsCreate(ctx, map[string]any{
		"vendor_id": v.ID, "vendor_invoice_number": "C-2", "line_items": []any{line("Seat", 1, 5000, 0)},
		"paid": map[string]any{"method": "card", "amount_cents": 2000},
	}); err != nil {
		t.Fatal(err)
	}
	// HTTP path, fully paid.
	body := `{"vendor_id":` + itoa(v.ID) + `,"vendor_invoice_number":"C-3","currency":"USD","line_items":[{"description":"Seat","quantity":1,"unit_price_cents":3000}],"paid":{"method":"wire"}}`
	req := httptest.NewRequest(http.MethodPost, "/bills", strings.NewReader(body))
	w := httptest.NewRecorder()
	app.handleHTTPBillCreate(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("http create: %d %s", w.Code, w.Body.String())
	}

	recorded := rec.EventsByTopic("bill.payment_recorded")
	paid := rec.EventsByTopic("bill.paid")
	added := rec.EventsByTopic("bill.added")
	if len(recorded) != 3 || len(paid) != 2 || len(added) != 3 {
		t.Fatalf("recorded=%d paid=%d added=%d", len(recorded), len(paid), len(added))
	}
	amounts := map[float64]bool{}
	for _, ev := range recorded {
		amounts[eventData(t, ev)["payment_amount_cents"].(float64)] = true
	}
	if !amounts[5000] || !amounts[2000] || !amounts[3000] {
		t.Fatalf("amounts=%v", amounts)
	}
	if d := eventData(t, recorded[0]); d["sent_at"] != "2026-10-15T00:00:00Z" {
		t.Fatalf("paid_at not used as sent_at: %v", d)
	}
}

// A failed paid-on-create leaves neither a bill nor an event behind.
func TestBillCreatedPaidIsAtomic(t *testing.T) {
	ctx, rec := newEventsCtx(t)
	app := &App{}
	v := mustVendor(t, ctx, "neg@vendor.test", "Neg Vendor")
	_, err := app.toolBillsCreate(ctx, map[string]any{
		"vendor_id": v.ID, "vendor_invoice_number": "N-1", "line_items": []any{line("Seat", 1, 5000, 0)},
		"paid": map[string]any{"method": "card", "amount_cents": -5},
	})
	if err == nil {
		t.Fatal("negative paid amount accepted")
	}
	var n int
	_ = ctx.AppDB().QueryRow(`SELECT count(*) FROM bills WHERE vendor_invoice_number='N-1'`).Scan(&n)
	var billEvents int
	for _, ev := range rec.Events() {
		if strings.HasPrefix(ev.Topic, "bill.") {
			billEvents++
		}
	}
	if n != 0 || billEvents != 0 || pendingOutbox(t, ctx) != 0 {
		t.Fatalf("bills=%d bill events=%d pending=%d", n, billEvents, pendingOutbox(t, ctx))
	}
}

func TestAdjustmentEvents(t *testing.T) {
	ctx, rec := newEventsCtx(t)
	app := &App{}
	b := approvedBill(t, ctx, "INV-A1", 10000)
	if _, err := app.toolBillPaymentsRecord(ctx, map[string]any{"bill_id": b.ID, "amount_cents": int64(10000), "method": "wire", "request_key": "a1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolBillsAdjust(ctx, map[string]any{"bill_id": b.ID, "amount_minor": int64(1500), "kind": "refund", "reason": "Overcharge", "request_key": "r1"}); err != nil {
		t.Fatal(err)
	}
	b2 := approvedBill(t, ctx, "INV-A2", 8000)
	if _, err := app.toolBillsAdjust(ctx, map[string]any{"bill_id": b2.ID, "amount_minor": int64(500), "kind": "credit", "reason": "Discount", "request_key": "c1"}); err != nil {
		t.Fatal(err)
	}
	// Replaying an adjustment sends nothing new.
	if _, err := app.toolBillsAdjust(ctx, map[string]any{"bill_id": b2.ID, "amount_minor": int64(500), "kind": "credit", "reason": "Discount", "request_key": "c1"}); err != nil {
		t.Fatal(err)
	}
	adj := rec.EventsByTopic("bill.adjusted")
	if len(adj) != 2 {
		t.Fatalf("adjusted events=%d", len(adj))
	}
	refund, credit := eventData(t, adj[0]), eventData(t, adj[1])
	if refund["adjustment_kind"] != "refund" || refund["payment_amount_cents"].(float64) != -1500 || refund["payment_method"] != "refund" ||
		refund["sent_at"] == "" || !strings.HasPrefix(refund["event_id"].(string), "bill-adjustment:") || refund["status"] != "approved" {
		t.Fatalf("refund payload=%v", refund)
	}
	if credit["adjustment_kind"] != "credit" || credit["adjustment_amount_minor"].(float64) != 500 || credit["credit_minor"].(float64) != 500 {
		t.Fatalf("credit payload=%v", credit)
	}
	for _, k := range []string{"payment_id", "payment_amount_cents", "sent_at"} {
		if _, ok := credit[k]; ok {
			t.Fatalf("credit carries cash field %s: %v", k, credit)
		}
	}
}

// Events written while the gateway is down are delivered once it is back.
func TestOutboxSurvivesDeliveryFailure(t *testing.T) {
	ctx := newTestCtx(t)
	ctx.SetEmitter(failingEmitter{})
	app := &App{}
	b := approvedBill(t, ctx, "INV-F1", 2000)
	if _, err := app.toolBillPaymentsRecord(ctx, map[string]any{"bill_id": b.ID, "amount_cents": int64(2000), "method": "wire"}); err != nil {
		t.Fatal(err)
	}
	if n := pendingOutbox(t, ctx); n != 2 {
		t.Fatalf("pending=%d want 2", n)
	}
	var attempts int
	var lastErr string
	_ = ctx.AppDB().QueryRow(`SELECT attempts, last_error FROM bills_outbox ORDER BY rowid LIMIT 1`).Scan(&attempts, &lastErr)
	if attempts != 1 || lastErr != "gateway down" {
		t.Fatalf("attempts=%d err=%q", attempts, lastErr)
	}
	rec := tk.NewEmitRecorder()
	ctx.SetEmitter(rec)
	for _, w := range (&App{}).Workers() {
		if w.Name == "bills-outbox" {
			if err := w.Run(context.Background(), ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	if pendingOutbox(t, ctx) != 0 || len(rec.EventsByTopic("bill.payment_recorded")) != 1 || len(rec.EventsByTopic("bill.paid")) != 1 {
		t.Fatalf("after recovery: pending=%d events=%d", pendingOutbox(t, ctx), len(rec.Events()))
	}
}

func TestRepublishPayments(t *testing.T) {
	ctx, rec := newEventsCtx(t)
	app := &App{}
	b := approvedBill(t, ctx, "INV-R1", 9000)
	if _, err := app.toolBillPaymentsRecord(ctx, map[string]any{"bill_id": b.ID, "amount_cents": int64(9000), "method": "wire", "request_key": "r1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolBillsAdjust(ctx, map[string]any{"bill_id": b.ID, "amount_minor": int64(1000), "kind": "reversal", "reason": "Wrong amount", "request_key": "rv1"}); err != nil {
		t.Fatal(err)
	}
	// A payment recorded before 0.4.0 has no outbox row.
	if _, err := ctx.AppDB().Exec(`INSERT INTO bill_payments(project_id,bill_id,vendor_id,amount_cents,currency,method,sent_at) VALUES('test-proj',?,?,1234,'USD','check','2025-01-05T00:00:00Z')`, b.ID, b.VendorID); err != nil {
		t.Fatal(err)
	}
	original := eventData(t, rec.EventsByTopic("bill.payment_recorded")[0])["event_id"]
	rec.Reset()

	post := func(url string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, url, nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		app.handleHTTPRepublishPayments(w, req)
		return w
	}
	if w := post("/payments/republish", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous=%d", w.Code)
	}
	if w := post("/payments/republish", map[string]string{"X-User-ID": "1", "X-Apteva-Issuer-App": "portal"}); w.Code != http.StatusForbidden {
		t.Fatalf("delegated=%d", w.Code)
	}
	if w := post("/payments/republish?since=yesterday", map[string]string{"X-User-ID": "1"}); w.Code != http.StatusBadRequest {
		t.Fatalf("bad since=%d", w.Code)
	}
	w := post("/payments/republish", map[string]string{"X-User-ID": "1"})
	if w.Code != http.StatusOK {
		t.Fatalf("republish=%d %s", w.Code, w.Body.String())
	}
	var out struct {
		Payments    int `json:"queued_payments"`
		Adjustments int `json:"queued_adjustments"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if out.Payments != 2 || out.Adjustments != 1 {
		t.Fatalf("queued=%+v", out)
	}
	if err := flushOutbox(ctx); err != nil {
		t.Fatal(err)
	}
	recorded := rec.EventsByTopic("bill.payment_recorded")
	if len(recorded) != 2 || len(rec.EventsByTopic("bill.adjusted")) != 1 || len(rec.EventsByTopic("bill.paid")) != 0 {
		t.Fatalf("republished recorded=%d adjusted=%d paid=%d", len(recorded), len(rec.EventsByTopic("bill.adjusted")), len(rec.EventsByTopic("bill.paid")))
	}
	first := eventData(t, recorded[0])
	if first["event_id"] != original || first["republished"] != true {
		t.Fatalf("republished payload=%v", first)
	}
	// since narrows the history.
	if w := post("/payments/republish?since=2026-01-01", map[string]string{"X-User-ID": "1"}); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"queued_payments":1`) {
		t.Fatalf("since=%d %s", w.Code, w.Body.String())
	}
}

// Republish is an operator route, never an MCP tool agents could call, and
// every topic Bills sends is declared.
func TestEventsManifest(t *testing.T) {
	for _, tool := range (&App{}).MCPTools() {
		if strings.Contains(tool.Name, "republish") {
			t.Fatalf("republish exposed as tool %s", tool.Name)
		}
	}
	declared := map[string]bool{}
	for _, p := range (&App{}).Manifest().Provides.Publishes {
		declared[p.Name] = true
	}
	for _, topic := range []string{"bill.added", "bill.updated", "bill.approved", "bill.disputed", "bill.scheduled", "bill.voided", "bill.payment_recorded", "bill.paid", "bill.adjusted"} {
		if !declared[topic] {
			t.Errorf("%s not declared in provides.publishes", topic)
		}
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

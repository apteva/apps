package main

import (
	"fmt"
	tk "github.com/apteva/app-sdk/testkit"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPaidCreationGuardsAndRollback(t *testing.T) {
	for _, tc := range []struct {
		name    string
		amount  any
		w9      string
		message string
	}{
		{"overpayment", 12000, "false", "exceeds"}, {"fraction", 10.9, "false", "integer"}, {"zero", 0, "false", "positive"}, {"missing W9", 10000, "true", "W-9"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := newTestCtx(t, tk.WithConfig(map[string]string{"require_w9_before_payment": tc.w9}))
			v := mustVendor(t, ctx, "test@example.com", "Supplier")
			_, err := (&App{}).toolBillsCreate(ctx, map[string]any{"vendor_id": v.ID, "line_items": []any{line("Fee", 1, 10000, 0)}, "paid": map[string]any{"method": "card", "amount_cents": tc.amount}})
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("got %v", err)
			}
			for _, table := range []string{"bills", "bill_payments", "bill_line_items"} {
				var n int
				if err := ctx.AppDB().QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != 0 {
					t.Fatal(table, n, err)
				}
			}
		})
	}
}

func TestOverviewFiltersAndCredits(t *testing.T) {
	ctx := newTestCtx(t)
	db := ctx.AppDB()
	app := &App{}
	v := mustVendor(t, ctx, "test@example.com", "Umbrella")
	b := mustBill(t, ctx, v.ID, "Invoice A", []any{line("Fee", 1, 10000, 0)})
	mustApprove(t, ctx, b.ID)
	today, _ := weekBounds(time.Now())
	if _, err := db.Exec("UPDATE bills SET due_date=? WHERE id=?", today, b.ID); err != nil {
		t.Fatal(err)
	}
	credit := func(key string, n int) {
		t.Helper()
		_, err := app.toolBillsAdjust(ctx, map[string]any{"bill_id": b.ID, "amount_minor": n, "kind": "credit", "reason": "Return", "request_key": key})
		if err != nil {
			t.Fatal(err)
		}
	}
	credit("a", 2000)
	for _, sort := range []string{"", "invoice", "due", "balance", "vendor", "status"} {
		f := billFilters{sort: sort, quick: "week", q: "Umbrella"}
		bills, err := dbBillSearch(db, "test-proj", f)
		if err != nil || len(bills) != 1 || bills[0].OutstandingMinor != 8000 || bills[0].CreditMinor != 2000 {
			t.Fatal(sort, bills, err)
		}
		if n, err := dbBillCount(db, "test-proj", f); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
	lookup, e := app.toolBillsGet(ctx, map[string]any{"vendor_id": v.ID, "vendor_invoice_number": "Invoice A"})
	if e != nil || lookup.(map[string]any)["bill"].(*Bill).OutstandingMinor != 8000 {
		t.Fatal(lookup, e)
	}
	data, err := dbOverview(db, "test-proj", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	o := data[b.Currency]
	if o == nil || o.Outstanding != 8000 || o.Week != 8000 || o.Overdue != 0 || len(o.Upcoming) != 1 {
		t.Fatalf("%+v", o)
	}
	credit("b", 8000)
	if _, err := dbBillSchedulePayment(db, "test-proj", b.ID, today, "wire", "user"); err == nil {
		t.Fatal("scheduled fully credited bill")
	}
	if n, err := dbBillCount(db, "test-proj", billFilters{quick: "open"}); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	got, err := dbBillGetByID(db, "test-proj", b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := loadBillChildren(db, "test-proj", got); err != nil || len(got.Adjustments) != 2 || got.OutstandingMinor != 0 {
		t.Fatal(got, err)
	}
}

func TestSeparateCurrenciesAndDashboard(t *testing.T) {
	ctx := newTestCtx(t)
	db := ctx.AppDB()
	app := &App{}
	v := mustVendor(t, ctx, "test@example.com", "Umbrella")
	now := time.Date(2026, 3, 31, 12, 0, 0, 0, time.UTC)
	for _, cur := range []string{"USD", "JPY"} {
		_, err := app.toolBillsCreate(ctx, map[string]any{"vendor_id": v.ID, "currency": cur, "category": "Legal", "line_items": []any{line("Fee", 1, 10000, 0)}, "paid": map[string]any{"method": "card", "paid_at": "2026-03-10"}})
		if err != nil {
			t.Fatal(err)
		}
	}
	totals, err := dbVendorTotals(db, "test-proj", v.ID)
	if err != nil || totals["paid_cents"] != nil || len(totals["by_currency"].([]map[string]any)) != 2 {
		t.Fatal(totals, err)
	}
	data, err := dbOverview(db, "test-proj", now)
	if err != nil || len(data) != 2 {
		t.Fatal(data, err)
	}
	for _, o := range data {
		if o.Paid != 10000 || o.Vendors["Umbrella"] != 10000 || o.Categories["Legal"] != 10000 {
			t.Fatal(o)
		}
	}
	if d, e := dbOverview(db, "other", now); e != nil || len(d) > 0 {
		t.Fatal(d, e)
	}
	if _, end := weekBounds(now); end != "2026-04-06" {
		t.Fatal(end)
	}
}

func TestBeforeSavingDuplicateUpload(t *testing.T) {
	ctx := newTestCtx(t, tk.WithPlatform(&uploadOCRPlatform{}), withOCRConfig("test-ocr"))
	v := mustVendor(t, ctx, "ap@acme.example", "Acme")
	mustBill(t, ctx, v.ID, "inv-upload", []any{line("Fee", 1, 12500, 0)})
	r := httptest.NewRequest("POST", "/bills/from-file?project_id=test-proj", strings.NewReader(fmt.Sprintf(`{"file_id":88,"bill":{"vendor_id":%d,"paid":{"method":"wire"}}}`, v.ID)))
	w := httptest.NewRecorder()
	(&App{}).handleHTTPBillsCreateFromFile(w, r)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "Duplicate invoice") {
		t.Fatal(w.Code, w.Body.String())
	}
	var count int
	if err := ctx.AppDB().QueryRow("SELECT COUNT(*) FROM bill_payments").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestIndexedPages(t *testing.T) {
	ctx := newTestCtx(t)
	check := func(sql string, args ...any) {
		t.Helper()
		rows, err := ctx.AppDB().Query("EXPLAIN QUERY PLAN "+sql, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var a, b, c int
			var detail string
			if err := rows.Scan(&a, &b, &c, &detail); err != nil {
				t.Fatal(err)
			}
			t.Log(detail)
			if strings.Contains(detail, "TEMP B-TREE") {
				t.Error(detail)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	check(billSelect+" WHERE bills.project_id=? AND bills.deleted_at IS NULL ORDER BY "+billOrder("", false)+" LIMIT 50", "test-proj")
	for _, topic := range historyTopics {
		check(topic.query("r.t IS NOT NULL AND (r.t,r.id) > (?,?)"), "test-proj", 2400000, 1, "test-proj", 101)
	}
}

func TestPartiallyPaidEditsAndFractionalPayment(t *testing.T) {
	c := newTestCtx(t)
	a := &App{}
	v := mustVendor(t, c, "v@example.test", "Vendor")
	out, err := a.toolBillsCreate(c, map[string]any{"vendor_id": v.ID, "line_items": []any{line("Fee", 1, 10000, 0)}, "paid": map[string]any{"method": "card", "amount_cents": 4000}})
	if err != nil {
		t.Fatal(err)
	}
	b := out.(map[string]any)["bill"].(*Bill)
	_, err = a.toolBillsUpdate(c, map[string]any{"id": b.ID, "patch": map[string]any{"line_items": []any{line("Fee", 1, 3000, 0)}}})
	if err == nil {
		t.Fatal("edit would create an overpayment")
	}
	if got := mustApprove(t, c, b.ID); got.OutstandingMinor != 6000 || got.LineItems[0].AmountCents != 10000 {
		t.Fatal(got)
	}
	if _, err = a.toolBillPaymentsRecord(c, map[string]any{"bill_id": b.ID, "amount_cents": 6000.1, "method": "card"}); err == nil {
		t.Fatal("truncated payment")
	}
}
func TestW9GateOnHTTPAndUpload(t *testing.T) {
	c := newTestCtx(t, tk.WithPlatform(&uploadOCRPlatform{}), tk.WithConfig(map[string]string{"require_w9_before_payment": "true", "ocr_provider": "off"}))
	a := &App{}
	v := mustVendor(t, c, "v@example.test", "Vendor")
	data := fmt.Sprintf(`{"vendor_id":%d,"total_cents":500,"paid":{"method":"cash"}}`, v.ID)
	for path, body := range map[string]string{"/bills": data, "/bills/from-file": `{"file_id":88,"bill":` + data + "}"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", path+"?project_id=test-proj", strings.NewReader(body))
		if path == "/bills" {
			a.handleHTTPBillCreate(w, r)
		} else {
			a.handleHTTPBillsCreateFromFile(w, r)
		}
		if w.Code != 400 || !strings.Contains(w.Body.String(), "W-9") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if _, err := c.AppDB().Exec("UPDATE vendors SET w9_received_at=CURRENT_TIMESTAMP WHERE id=?", v.ID); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	a.handleHTTPBillCreate(w, httptest.NewRequest("POST", "/bills?project_id=test-proj", strings.NewReader(data)))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}

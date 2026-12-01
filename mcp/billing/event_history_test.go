package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// busPlatform records PublishAppEvent calls; embedding BasePlatformClient
// covers the rest of PlatformClient.
type busPlatform struct {
	tk.BasePlatformClient
	published []publishedEvent
}

type publishedEvent struct {
	projectID, eventID, topic string
	data                      map[string]any
}

func (p *busPlatform) PutAppEventSubscription(sdk.AppEventSubscription) error { return nil }
func (p *busPlatform) DeleteAppEventSubscription(string, string) error        { return nil }
func (p *busPlatform) ListAppEventSources(string) ([]sdk.AppEventSource, error) {
	return nil, nil
}
func (p *busPlatform) PublishAppEvent(projectID, eventID, topic string, data any) error {
	// The SDK outbox hands over the stored JSON.
	var m map[string]any
	raw, _ := json.Marshal(data)
	_ = json.Unmarshal(raw, &m)
	p.published = append(p.published, publishedEvent{projectID, eventID, topic, m})
	return nil
}

type historyFixture struct {
	app  *App
	ctx  *sdk.AppCtx
	bus  *busPlatform
	base time.Time
}

func newHistoryFixture(t *testing.T) *historyFixture {
	t.Helper()
	bus := &busPlatform{}
	ctx := newTestCtx(t, tk.WithPlatform(bus))
	return &historyFixture{app: &App{}, ctx: ctx, bus: bus, base: time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)}
}

func (f *historyFixture) exec(t *testing.T, q string, args ...any) int64 {
	t.Helper()
	res, err := f.ctx.AppDB().Exec(q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	id, _ := res.LastInsertId()
	return id
}

// invoice creates an open invoice in a project, with its own customer.
func (f *historyFixture) invoice(t *testing.T, pid string, total int64) int64 {
	t.Helper()
	cust := f.exec(t, `INSERT INTO customers (project_id, name) VALUES (?, ?)`, pid, "Customer "+pid)
	return f.exec(t, `INSERT INTO invoices (project_id, customer_id, status, currency, total_cents, amount_paid_cents) VALUES (?, ?, 'open', 'EUR', ?, 0)`, pid, cust, total)
}

// livePayment records through the live path, which queues an outbox row.
func (f *historyFixture) livePayment(t *testing.T, pid string, inv, cents int64, at time.Time) int64 {
	t.Helper()
	p, _, err := dbPaymentRecord(f.ctx.AppDB(), pid, inv, cents, "wire", "", at.Format(time.RFC3339), "", "test")
	if err != nil {
		t.Fatalf("record payment: %v", err)
	}
	return p.ID
}

// oldPayment inserts a payment the way versions before the outbox left it:
// no outbox row.
func (f *historyFixture) oldPayment(t *testing.T, pid string, inv, cents int64, receivedAt string) int64 {
	t.Helper()
	var cust int64
	if err := f.ctx.AppDB().QueryRow(`SELECT customer_id FROM invoices WHERE id = ?`, inv).Scan(&cust); err != nil {
		t.Fatal(err)
	}
	return f.exec(t, `INSERT INTO payments (project_id, invoice_id, customer_id, amount_cents, currency, method, received_at) VALUES (?, ?, ?, ?, 'EUR', 'wire', ?)`, pid, inv, cust, cents, receivedAt)
}

func (f *historyFixture) history(t *testing.T, req sdk.EventHistoryRequest) sdk.EventHistoryPage {
	t.Helper()
	page, err := f.app.EventHistory(f.ctx, req)
	if err != nil {
		t.Fatalf("EventHistory(%+v): %v", req, err)
	}
	return page
}

func eventIDs(page sdk.EventHistoryPage) []string {
	out := make([]string, 0, len(page.Events))
	for _, e := range page.Events {
		out = append(out, e.EventID)
	}
	return out
}

func TestEventHistoryPagesInOrder(t *testing.T) {
	f := newHistoryFixture(t)
	inv := f.invoice(t, "test-proj", 1_000_000)
	var want []string
	// Recorded out of time order, so the id order differs from the time order.
	for _, day := range []int{4, 1, 3, 0, 2} {
		id := f.livePayment(t, "test-proj", inv, 1000, f.base.AddDate(0, 0, day))
		_ = id
	}
	rows, err := f.ctx.AppDB().Query(`SELECT id FROM payments ORDER BY julianday(received_at), id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		want = append(want, fmt.Sprintf("payment:%d", id))
	}
	rows.Close()

	var got []string
	var last time.Time
	req := sdk.EventHistoryRequest{Topic: "payment.recorded", ProjectID: "test-proj", Limit: 2}
	pages := 0
	for {
		page := f.history(t, req)
		pages++
		for _, e := range page.Events {
			if e.RecordedAt.Before(last) {
				t.Fatalf("events out of order: %v before %v", e.RecordedAt, last)
			}
			last = e.RecordedAt
		}
		got = append(got, eventIDs(page)...)
		if page.NextCursor == "" {
			break
		}
		req.Cursor = page.NextCursor
		if pages > 10 {
			t.Fatal("cursor never ended")
		}
	}
	if pages != 3 {
		t.Fatalf("pages = %d, want 3 (2+2+1)", pages)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
}

func TestEventHistoryOnlyRequestedProject(t *testing.T) {
	f := newHistoryFixture(t)
	mine := f.invoice(t, "test-proj", 100_000)
	other := f.invoice(t, "other-proj", 100_000)
	keep := f.livePayment(t, "test-proj", mine, 500, f.base)
	f.livePayment(t, "other-proj", other, 700, f.base)
	f.oldPayment(t, "other-proj", other, 300, f.base.Format(time.RFC3339))

	page := f.history(t, sdk.EventHistoryRequest{Topic: "payment.recorded", ProjectID: "test-proj"})
	if got, want := fmt.Sprint(eventIDs(page)), fmt.Sprint([]string{fmt.Sprintf("payment:%d", keep)}); got != want {
		t.Fatalf("ids = %s, want %s", got, want)
	}
}

func TestEventHistoryMatchesLiveEvent(t *testing.T) {
	f := newHistoryFixture(t)
	inv := f.invoice(t, "test-proj", 100_000)
	id := f.livePayment(t, "test-proj", inv, 2500, f.base)
	if err := flushOutbox(f.ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.bus.published) != 1 {
		t.Fatalf("published %d events, want 1", len(f.bus.published))
	}
	live := f.bus.published[0]

	page := f.history(t, sdk.EventHistoryRequest{Topic: "payment.recorded", ProjectID: "test-proj"})
	if len(page.Events) != 1 {
		t.Fatalf("events = %d, want 1", len(page.Events))
	}
	e := page.Events[0]
	if e.EventID != fmt.Sprintf("payment:%d", id) || e.EventID != live.eventID || e.Topic != "payment.recorded" {
		t.Fatalf("event = %s %s, live %s", e.EventID, e.Topic, live.eventID)
	}
	var data map[string]any
	if err := json.Unmarshal(e.Data, &data); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"event_id", "payment_id", "payment_amount_cents", "received_at", "currency", "customer_id"} {
		if fmt.Sprint(data[k]) != fmt.Sprint(live.data[k]) {
			t.Fatalf("%s = %v, live sent %v", k, data[k], live.data[k])
		}
	}
	if !e.RecordedAt.Equal(f.base) {
		t.Fatalf("recorded_at = %v, want %v", e.RecordedAt, f.base)
	}
}

func TestEventHistoryRebuildsPaymentsWithoutOutboxRow(t *testing.T) {
	f := newHistoryFixture(t)
	inv := f.invoice(t, "test-proj", 100_000)
	id := f.oldPayment(t, "test-proj", inv, 4200, "2025-12-12T07:15:44.703Z")
	refund := f.oldPayment(t, "test-proj", inv, -1200, "2025-12-13T08:00:00Z")

	page := f.history(t, sdk.EventHistoryRequest{Topic: "payment.recorded", ProjectID: "test-proj"})
	if len(page.Events) != 1 {
		t.Fatalf("payment events = %d, want 1", len(page.Events))
	}
	e := page.Events[0]
	if e.EventID != fmt.Sprintf("payment:%d", id) {
		t.Fatalf("event id = %s", e.EventID)
	}
	// The rebuilt payload is what the live path would have queued.
	_, want, err := invoiceEventPayload(f.ctx.AppDB(), inv, e.EventID, id)
	if err != nil {
		t.Fatal(err)
	}
	wantRaw, _ := json.Marshal(want)
	if string(e.Data) != string(wantRaw) {
		t.Fatalf("data = %s\nwant %s", e.Data, wantRaw)
	}
	var data map[string]any
	json.Unmarshal(e.Data, &data)
	if data["event_id"] != e.EventID || data["payment_amount_cents"] != float64(4200) {
		t.Fatalf("payload = %v", data)
	}

	refunds := f.history(t, sdk.EventHistoryRequest{Topic: "invoice.refunded", ProjectID: "test-proj"})
	if got := fmt.Sprint(eventIDs(refunds)); got != fmt.Sprintf("[payment:%d]", refund) {
		t.Fatalf("refund ids = %s", got)
	}
}

func TestEventHistorySinceUntil(t *testing.T) {
	f := newHistoryFixture(t)
	inv := f.invoice(t, "test-proj", 1_000_000)
	ids := map[int]int64{}
	for day := 0; day < 4; day++ {
		ids[day] = f.livePayment(t, "test-proj", inv, 1000, f.base.AddDate(0, 0, day))
	}
	page := f.history(t, sdk.EventHistoryRequest{
		Topic: "payment.recorded", ProjectID: "test-proj",
		Since: f.base.AddDate(0, 0, 1), // inclusive
		Until: f.base.AddDate(0, 0, 3), // exclusive
	})
	want := fmt.Sprint([]string{fmt.Sprintf("payment:%d", ids[1]), fmt.Sprintf("payment:%d", ids[2])})
	if got := fmt.Sprint(eventIDs(page)); got != want {
		t.Fatalf("ids = %s, want %s", got, want)
	}
}

func TestEventHistoryUnsupportedTopic(t *testing.T) {
	f := newHistoryFixture(t)
	for _, topic := range []string{"invoice.paid", "invoice.finalized", "customer.added", ""} {
		_, err := f.app.EventHistory(f.ctx, sdk.EventHistoryRequest{Topic: topic, ProjectID: "test-proj"})
		if !errors.Is(err, sdk.ErrEventHistoryUnsupported) {
			t.Fatalf("topic %q: err = %v, want ErrEventHistoryUnsupported", topic, err)
		}
	}
}

func TestHistoryTopicsDeclaredInManifest(t *testing.T) {
	m := (&App{}).Manifest()
	for topic := range paymentHistoryTopics {
		if !m.SupportsHistory(topic) {
			t.Fatalf("%s is served by EventHistory but not marked history: true", topic)
		}
	}
	if m.SupportsHistory("invoice.paid") {
		t.Fatal("invoice.paid must not offer history")
	}
}

func TestOutboxPublishesWithOutboxID(t *testing.T) {
	f := newHistoryFixture(t)
	inv := f.invoice(t, "test-proj", 100_000)
	id := f.livePayment(t, "test-proj", inv, 100_000, f.base) // settles the invoice
	if err := flushOutbox(f.ctx); err != nil {
		t.Fatalf("flush: %v", err)
	}
	got := map[string]string{}
	for _, ev := range f.bus.published {
		if ev.projectID != "test-proj" {
			t.Fatalf("published to project %q", ev.projectID)
		}
		if ev.data["event_id"] != ev.eventID {
			t.Fatalf("payload event_id %v != event id %s", ev.data["event_id"], ev.eventID)
		}
		got[ev.eventID] = ev.topic
	}
	want := map[string]string{
		fmt.Sprintf("payment:%d", id):      "payment.recorded",
		fmt.Sprintf("payment:%d:paid", id): "invoice.paid",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("published = %v, want %v", got, want)
	}
	stats, err := f.ctx.EventOutbox().Stats(context.Background())
	if err != nil || stats.Pending != 0 {
		t.Fatalf("outbox stats = %+v err=%v, want nothing pending", stats, err)
	}
}

func TestReceivedAtMigrationRewritesLegacyFormats(t *testing.T) {
	f := newHistoryFixture(t)
	inv := f.invoice(t, "test-proj", 1_000_000)
	plus00 := f.oldPayment(t, "test-proj", inv, 100, "2025-12-12 07:15:44.703+00")
	noOffset := f.oldPayment(t, "test-proj", inv, 200, "2025-12-13 08:30:00")
	offset := f.oldPayment(t, "test-proj", inv, 300, "2025-12-14T10:00:00+02:00")
	canonical := f.oldPayment(t, "test-proj", inv, 400, "2025-12-15T09:00:00.5Z")
	// An outbox copy of the +00 payment, as an old version would have queued.
	f.exec(t, `INSERT INTO billing_outbox (id, project_id, topic, payload, delivered_at) VALUES (?, 'test-proj', 'payment.recorded', ?, '2025-12-12T08:00:00Z')`,
		fmt.Sprintf("payment:%d", plus00), fmt.Sprintf(`{"event_id":"payment:%d","payment_id":%d,"payment_amount_cents":100,"received_at":"2025-12-12 07:15:44.703+00"}`, plus00, plus00))

	sqlText, err := os.ReadFile("migrations/012_received_at_rfc3339.sql")
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, string(sqlText))

	want := map[int64]string{
		plus00:    "2025-12-12T07:15:44.703Z",
		noOffset:  "2025-12-13T08:30:00Z",
		offset:    "2025-12-14T08:00:00Z",
		canonical: "2025-12-15T09:00:00.5Z", // already RFC3339 UTC: untouched
	}
	for id, w := range want {
		var got string
		f.ctx.AppDB().QueryRow(`SELECT received_at FROM payments WHERE id = ?`, id).Scan(&got)
		if got != w {
			t.Errorf("payment %d received_at = %q, want %q", id, got, w)
		}
		if _, err := time.Parse(time.RFC3339, got); err != nil {
			t.Errorf("payment %d: %q is not RFC3339", id, got)
		}
	}
	var payload string
	f.ctx.AppDB().QueryRow(`SELECT payload FROM billing_outbox WHERE id = ?`, fmt.Sprintf("payment:%d", plus00)).Scan(&payload)
	var p map[string]any
	json.Unmarshal([]byte(payload), &p)
	if p["received_at"] != "2025-12-12T07:15:44.703Z" || p["event_id"] != fmt.Sprintf("payment:%d", plus00) {
		t.Fatalf("outbox payload = %s", payload)
	}

	// Every payment now shows up in month totals.
	var counted int
	f.ctx.AppDB().QueryRow(`SELECT count(*) FROM payments WHERE julianday(received_at) IS NOT NULL`).Scan(&counted)
	if counted != 4 {
		t.Fatalf("payments readable by julianday = %d, want 4", counted)
	}
}

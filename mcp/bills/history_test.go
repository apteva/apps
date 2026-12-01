package main

import (
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// busPlatform records PublishAppEvent calls, standing in for the platform's
// event bus. err makes every publish fail; block makes it hang.
type busPlatform struct {
	tk.BasePlatformClient
	mu    sync.Mutex
	ids   []string
	err   error
	block chan struct{}
}

func (p *busPlatform) PutAppEventSubscription(sdk.AppEventSubscription) error { return nil }
func (p *busPlatform) DeleteAppEventSubscription(string, string) error        { return nil }
func (p *busPlatform) ListAppEventSources(string) ([]sdk.AppEventSource, error) {
	return nil, nil
}
func (p *busPlatform) PublishAppEvent(projectID, eventID, topic string, data any) error {
	if p.block != nil {
		<-p.block
	}
	if p.err != nil {
		return p.err
	}
	p.mu.Lock()
	p.ids = append(p.ids, eventID)
	p.mu.Unlock()
	return nil
}
func (p *busPlatform) published() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.ids...)
}

func recordPayment(t *testing.T, ctx *sdk.AppCtx, billID, cents int64) int64 {
	t.Helper()
	out, err := (&App{}).toolBillPaymentsRecord(ctx, map[string]any{"bill_id": billID, "amount_cents": cents, "method": "wire"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	var got struct {
		Payment struct {
			ID int64 `json:"id"`
		} `json:"payment"`
	}
	if err := json.Unmarshal(raw, &got); err != nil || got.Payment.ID == 0 {
		t.Fatalf("payment id from %s: %v", raw, err)
	}
	return got.Payment.ID
}

func setSentAt(t *testing.T, ctx *sdk.AppCtx, payID int64, sentAt string) {
	t.Helper()
	if _, err := ctx.AppDB().Exec(`UPDATE bill_payments SET sent_at = ? WHERE id = ?`, sentAt, payID); err != nil {
		t.Fatal(err)
	}
}

func history(t *testing.T, ctx *sdk.AppCtx, req sdk.EventHistoryRequest) sdk.EventHistoryPage {
	t.Helper()
	if req.ProjectID == "" {
		req.ProjectID = "test-proj"
	}
	page, err := (&App{}).EventHistory(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func eventIDs(page sdk.EventHistoryPage) []string {
	ids := make([]string, len(page.Events))
	for i, ev := range page.Events {
		ids[i] = ev.EventID
	}
	return ids
}

// Three payments stored in three date shapes come back in time order across
// two pages, with RecordedAt from sent_at.
func TestPaymentHistoryPagesInOrder(t *testing.T) {
	ctx, _ := newEventsCtx(t)
	b := approvedBill(t, ctx, "INV-H1", 9000)
	p1 := recordPayment(t, ctx, b.ID, 1000)
	p2 := recordPayment(t, ctx, b.ID, 2000)
	p3 := recordPayment(t, ctx, b.ID, 3000)
	setSentAt(t, ctx, p1, "2026-03-05T10:00:00.250Z") // RFC3339 with millis
	setSentAt(t, ctx, p2, "2026-03-01")               // plain date
	setSentAt(t, ctx, p3, "2026-03-02T08:30:00Z")     // RFC3339

	first := history(t, ctx, sdk.EventHistoryRequest{Topic: "bill.payment_recorded", Limit: 2})
	want := []string{"bill-payment:" + itoa(p2), "bill-payment:" + itoa(p3)}
	if !reflect.DeepEqual(eventIDs(first), want) || first.NextCursor == "" {
		t.Fatalf("first page=%v cursor=%q", eventIDs(first), first.NextCursor)
	}
	if got := first.Events[0].RecordedAt; !got.Equal(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("recorded_at=%v", got)
	}
	second := history(t, ctx, sdk.EventHistoryRequest{Topic: "bill.payment_recorded", Limit: 2, Cursor: first.NextCursor})
	if !reflect.DeepEqual(eventIDs(second), []string{"bill-payment:" + itoa(p1)}) || second.NextCursor != "" {
		t.Fatalf("second page=%v cursor=%q", eventIDs(second), second.NextCursor)
	}
	if got := second.Events[0].RecordedAt; !got.Equal(time.Date(2026, 3, 5, 10, 0, 0, 250e6, time.UTC)) {
		t.Fatalf("recorded_at=%v", got)
	}
	for _, ev := range append(first.Events, second.Events...) {
		if ev.Topic != "bill.payment_recorded" {
			t.Fatalf("topic=%s", ev.Topic)
		}
	}
}

// Rows with the same time page by id without skipping or repeating.
func TestHistoryCursorTiesOnTime(t *testing.T) {
	ctx, _ := newEventsCtx(t)
	b := approvedBill(t, ctx, "INV-H2", 9000)
	var want []string
	for i := 0; i < 5; i++ {
		id := recordPayment(t, ctx, b.ID, 100)
		setSentAt(t, ctx, id, "2026-04-01T00:00:00Z")
		want = append(want, "bill-payment:"+itoa(id))
	}
	var got []string
	cursor := ""
	for {
		page := history(t, ctx, sdk.EventHistoryRequest{Topic: "bill.payment_recorded", Limit: 2, Cursor: cursor})
		got = append(got, eventIDs(page)...)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

// History returns the live event's id and payload for a payment whose bill
// has not changed since.
func TestHistoryPayloadsMatchLive(t *testing.T) {
	ctx, rec := newEventsCtx(t)
	b := approvedBill(t, ctx, "INV-H3", 5000)
	p1 := recordPayment(t, ctx, b.ID, 1000)
	live, err := json.Marshal(rec.EventsByTopic("bill.payment_recorded")[0].Data)
	if err != nil {
		t.Fatal(err)
	}

	page := history(t, ctx, sdk.EventHistoryRequest{Topic: "bill.payment_recorded"})
	if len(page.Events) != 1 || page.Events[0].EventID != "bill-payment:"+itoa(p1) {
		t.Fatalf("events=%v", eventIDs(page))
	}
	assertSameJSON(t, page.Events[0].Data, string(live))
}

func assertSameJSON(t *testing.T, got json.RawMessage, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("got %s: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("payload\n got %s\nwant %s", got, want)
	}
}

// Refunds are negative payment rows: they belong to bill.adjusted, never to
// bill.payment_recorded.
func TestAdjustmentHistory(t *testing.T) {
	ctx, _ := newEventsCtx(t)
	app := &App{}
	b := approvedBill(t, ctx, "INV-H4", 10000)
	p := recordPayment(t, ctx, b.ID, 10000)
	if _, err := app.toolBillsAdjust(ctx, map[string]any{"bill_id": b.ID, "amount_minor": int64(1500), "kind": "refund", "reason": "Overcharge", "request_key": "h-r1"}); err != nil {
		t.Fatal(err)
	}
	b2 := approvedBill(t, ctx, "INV-H5", 8000)
	if _, err := app.toolBillsAdjust(ctx, map[string]any{"bill_id": b2.ID, "amount_minor": int64(500), "kind": "credit", "reason": "Discount", "request_key": "h-c1"}); err != nil {
		t.Fatal(err)
	}

	pays := history(t, ctx, sdk.EventHistoryRequest{Topic: "bill.payment_recorded"})
	if !reflect.DeepEqual(eventIDs(pays), []string{"bill-payment:" + itoa(p)}) {
		t.Fatalf("payments=%v", eventIDs(pays))
	}

	var adjIDs []int64
	rows, err := ctx.AppDB().Query(`SELECT id FROM bill_adjustments ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		_ = rows.Scan(&id)
		adjIDs = append(adjIDs, id)
	}
	rows.Close()
	// Make the credit older than the refund; created_at is SQLite's format.
	if _, err := ctx.AppDB().Exec(`UPDATE bill_adjustments SET created_at = '2026-01-02 03:04:05' WHERE id = ?`, adjIDs[1]); err != nil {
		t.Fatal(err)
	}
	adj := history(t, ctx, sdk.EventHistoryRequest{Topic: "bill.adjusted"})
	want := []string{"bill-adjustment:" + itoa(adjIDs[1]), "bill-adjustment:" + itoa(adjIDs[0])}
	if !reflect.DeepEqual(eventIDs(adj), want) {
		t.Fatalf("adjusted=%v want %v", eventIDs(adj), want)
	}
	if got := adj.Events[0].RecordedAt; !got.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Fatalf("recorded_at=%v", got)
	}
	var refund map[string]any
	_ = json.Unmarshal(adj.Events[1].Data, &refund)
	if refund["adjustment_kind"] != "refund" || refund["payment_amount_cents"].(float64) != -1500 || refund["event_id"] != want[1] {
		t.Fatalf("refund=%v", refund)
	}
}

func TestHistoryBounds(t *testing.T) {
	ctx, _ := newEventsCtx(t)
	b := approvedBill(t, ctx, "INV-H6", 9000)
	p1 := recordPayment(t, ctx, b.ID, 100)
	p2 := recordPayment(t, ctx, b.ID, 100)
	p3 := recordPayment(t, ctx, b.ID, 100)
	setSentAt(t, ctx, p1, "2026-05-01T00:00:00Z")
	setSentAt(t, ctx, p2, "2026-05-02T00:00:00Z")
	setSentAt(t, ctx, p3, "2026-05-03T00:00:00Z")
	page := history(t, ctx, sdk.EventHistoryRequest{
		Topic: "bill.payment_recorded",
		Since: time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC), // inclusive
		Until: time.Date(2026, 5, 3, 0, 0, 0, 0, time.UTC), // exclusive
	})
	if !reflect.DeepEqual(eventIDs(page), []string{"bill-payment:" + itoa(p2)}) {
		t.Fatalf("bounded=%v", eventIDs(page))
	}
}

func TestHistoryProjectIsolation(t *testing.T) {
	ctx, _ := newEventsCtx(t)
	b := approvedBill(t, ctx, "INV-H7", 9000)
	mine := recordPayment(t, ctx, b.ID, 100)
	theirs := recordPayment(t, ctx, b.ID, 200)
	if _, err := ctx.AppDB().Exec(`UPDATE bill_payments SET project_id = 'other-proj' WHERE id = ?`, theirs); err != nil {
		t.Fatal(err)
	}
	page := history(t, ctx, sdk.EventHistoryRequest{Topic: "bill.payment_recorded"})
	if !reflect.DeepEqual(eventIDs(page), []string{"bill-payment:" + itoa(mine)}) {
		t.Fatalf("test-proj sees %v", eventIDs(page))
	}
	other := history(t, ctx, sdk.EventHistoryRequest{Topic: "bill.payment_recorded", ProjectID: "nobody"})
	if len(other.Events) != 0 {
		t.Fatalf("empty project sees %v", eventIDs(other))
	}
}

func TestHistoryUnsupportedAndBadInput(t *testing.T) {
	ctx, _ := newEventsCtx(t)
	app := &App{}
	for _, topic := range []string{"bill.paid", "bill.added", "vendor.added", ""} {
		if _, err := app.EventHistory(ctx, sdk.EventHistoryRequest{Topic: topic, ProjectID: "test-proj"}); !errors.Is(err, sdk.ErrEventHistoryUnsupported) {
			t.Fatalf("%q: err=%v", topic, err)
		}
	}
	if _, err := app.EventHistory(ctx, sdk.EventHistoryRequest{Topic: "bill.adjusted"}); err == nil {
		t.Fatal("missing project accepted")
	}
	if _, err := app.EventHistory(ctx, sdk.EventHistoryRequest{Topic: "bill.adjusted", ProjectID: "test-proj", Cursor: "nope"}); err == nil {
		t.Fatal("bad cursor accepted")
	}
	var _ sdk.EventHistory = app
}

func TestHistoryManifest(t *testing.T) {
	want := map[string]bool{"bill.payment_recorded": true, "bill.adjusted": true}
	for _, ev := range (&App{}).Manifest().Provides.Publishes {
		if ev.History != want[ev.Name] {
			t.Fatalf("%s history=%v", ev.Name, ev.History)
		}
		if ev.History {
			if _, ok := historyTopics[ev.Name]; !ok {
				t.Fatalf("%s declared history with no source", ev.Name)
			}
		}
	}
}

// With an event bus, events go out through PublishAppEvent with their IDs.
func TestOutboxPublishesThroughEventBus(t *testing.T) {
	bus := &busPlatform{}
	ctx := newTestCtx(t, tk.WithPlatform(bus))
	b := approvedBill(t, ctx, "INV-H8", 2000)
	p := recordPayment(t, ctx, b.ID, 2000)
	want := []string{"bill-payment:" + itoa(p), "bill-payment:" + itoa(p) + ":paid"}
	if got := bus.published(); !reflect.DeepEqual(got, want) || pendingOutbox(t, ctx) != 0 {
		t.Fatalf("published=%v pending=%d", got, pendingOutbox(t, ctx))
	}
}

// A failing bus leaves events pending for the SDK worker to retry.
func TestOutboxBusFailureLeavesPending(t *testing.T) {
	bus := &busPlatform{err: errors.New("bus down")}
	ctx := newTestCtx(t, tk.WithPlatform(bus))
	b := approvedBill(t, ctx, "INV-H9", 2000)
	recordPayment(t, ctx, b.ID, 2000)
	if n := pendingOutbox(t, ctx); n != 2 {
		t.Fatalf("pending after failure=%d", n)
	}
	if len(bus.published()) != 0 {
		t.Fatalf("published=%v", bus.published())
	}
}

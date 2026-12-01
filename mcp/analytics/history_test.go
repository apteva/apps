package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// fakeHistory serves pages of one topic, keyed by cursor.
type fakeHistory struct {
	pages   map[string]sdk.EventHistoryPage
	err     error
	queries []sdk.EventHistoryQuery
}

func (f *fakeHistory) AppEventHistory(_ context.Context, q sdk.EventHistoryQuery) (sdk.EventHistoryPage, error) {
	f.queries = append(f.queries, q)
	if f.err != nil {
		return sdk.EventHistoryPage{}, f.err
	}
	return f.pages[q.Cursor], nil
}

func saleEvent(id, paidOn string, cents int) sdk.HistoricalEvent {
	data, _ := json.Marshal(map[string]any{"entry_id": id, "amount_cents": cents, "currency": "EUR", "paid_on": paidOn})
	return sdk.HistoricalEvent{EventID: "sale:" + id, Topic: "sale.settled", RecordedAt: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), Data: data}
}

func TestHistoryFillsInPastEventsOnce(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	db := ctx.AppDB()
	withCaptureConfig(t, captureConfig{}, map[string]captureConfig{})
	if _, err := applyFlowTemplate(db, "p1", shopVendorTemplate()); err != nil {
		t.Fatal(err)
	}
	// e1 already arrived live, after capture was switched on.
	if _, err := insertEvent(db, EventInsert{TS: time.Now().UnixMilli(), App: "shop", Topic: "sale.settled", ProjectID: "p1", InstallID: 7, Source: "bus",
		Props: `{"entry_id":"e1","amount_cents":1000,"currency":"EUR","paid_on":"2026-05-02"}`}); err != nil {
		t.Fatal(err)
	}
	fake := &fakeHistory{pages: map[string]sdk.EventHistoryPage{
		"":   {Events: []sdk.HistoricalEvent{saleEvent("e1", "2026-05-02", 1000), saleEvent("e2", "2026-05-20 11:15:01.703+00", 2500)}, NextCursor: "p2"},
		"p2": {Events: []sdk.HistoricalEvent{saleEvent("e3", "2026-07-07 14:20:43", 400)}},
	}}

	load, err := startHistoryLoad(db, "p1", "shop", "sale.settled", 0)
	if err != nil {
		t.Fatal(err)
	}
	if load.SourceInstallID != 7 || load.Status != "running" {
		t.Fatalf("load=%+v", load)
	}
	// Another project with its own shop install resolves to that one.
	if _, err := insertEvent(db, EventInsert{TS: 1, App: "shop", Topic: "sale.refunded", ProjectID: "p2", InstallID: 42, Source: "bus", Props: `{}`}); err != nil {
		t.Fatal(err)
	}
	if other, err := startHistoryLoad(db, "p2", "shop", "sale.settled", 0); err != nil || other.SourceInstallID != 42 {
		t.Fatalf("p2 load=%+v err=%v, want install 42", other, err)
	}
	if _, err := db.Exec(`DELETE FROM history_loads WHERE project_id='p2'`); err != nil {
		t.Fatal(err)
	}
	for run := 0; run < 2; run++ {
		if run == 1 {
			if _, err := startHistoryLoad(db, "p1", "shop", "sale.settled", 0); err != nil {
				t.Fatal(err)
			}
		}
		if err := runHistoryLoads(context.Background(), db, fake); err != nil {
			t.Fatal(err)
		}
		if n := scalarInt(t, db, `SELECT COUNT(*) FROM events WHERE app='shop' AND topic='sale.settled'`); n != 3 {
			t.Fatalf("run %d: %d events, want 3 (e1 counted once)", run, n)
		}
	}
	loads, err := listHistoryLoads(db, "p1")
	if err != nil || len(loads) != 1 || loads[0].Status != "done" || loads[0].Loaded+loads[0].Skipped != 3 {
		t.Fatalf("loads=%+v err=%v", loads, err)
	}
	q := fake.queries[0]
	if q.SourceInstallID != 7 || q.ProjectID != "p1" || q.Topic != "sale.settled" || q.Until.IsZero() {
		t.Fatalf("query=%+v", q)
	}
	// e2's "+00" date is read as written; e3 has no zone, so the spec's
	// timezone (UTC here) applies.
	var e2, e3 int64
	_ = db.QueryRow(`SELECT ts FROM events WHERE json_extract(props,'$.entry_id')='e2'`).Scan(&e2)
	_ = db.QueryRow(`SELECT ts FROM events WHERE json_extract(props,'$.entry_id')='e3'`).Scan(&e3)
	if e2 != time.Date(2026, 5, 20, 11, 15, 1, 703e6, time.UTC).UnixMilli() || e3 != time.Date(2026, 7, 7, 14, 20, 43, 0, time.UTC).UnixMilli() {
		t.Fatalf("e2=%s e3=%s", time.UnixMilli(e2).UTC(), time.UnixMilli(e3).UTC())
	}
}

func TestHistoryStopsWhenTheAppOffersNone(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	db := ctx.AppDB()
	if _, err := startHistoryLoad(db, "p1", "shop", "sale.settled", 0); err == nil {
		t.Fatal("an app never seen needs source_install_id")
	}
	if _, err := startHistoryLoad(db, "p1", "shop", "sale.*", 9); err == nil {
		t.Fatal("a topic pattern has no history")
	}
	if _, err := startHistoryLoad(db, "p1", "shop", "sale.settled", 9); err != nil {
		t.Fatal(err)
	}
	if err := runHistoryLoads(context.Background(), db, &fakeHistory{err: sdk.ErrEventHistoryUnsupported}); err != nil {
		t.Fatal(err)
	}
	if _, err := startHistoryLoad(db, "p1", "shop", "sale.refunded", 9); err != nil {
		t.Fatal(err)
	}
	if err := runHistoryLoads(context.Background(), db, nil); err != nil {
		t.Fatal(err)
	}
	loads, _ := listHistoryLoads(db, "p1")
	got := map[string]string{}
	for _, l := range loads {
		got[l.Topic] = l.Status
	}
	if got["sale.settled"] != "unsupported" || got["sale.refunded"] != "failed" {
		t.Fatalf("statuses=%v", got)
	}
}

func TestTemplateStartsHistoryLoads(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	db := ctx.AppDB()
	withCaptureConfig(t, captureConfig{}, map[string]captureConfig{})
	if _, err := insertEvent(db, EventInsert{TS: 1, App: "shop", Topic: "sale.settled", ProjectID: "p1", InstallID: 7, Source: "bus", Props: `{}`}); err != nil {
		t.Fatal(err)
	}
	tpl := shopVendorTemplate()
	tpl.LoadHistory = true
	plan, err := applyFlowTemplate(db, "p1", tpl)
	if err != nil {
		t.Fatal(err)
	}
	loads := plan["history"].([]map[string]any)
	if len(loads) != 3 {
		t.Fatalf("history=%v", loads)
	}
	byTopic := map[string]map[string]any{}
	for _, l := range loads {
		byTopic[l["app"].(string)+"/"+l["topic"].(string)] = l
	}
	// shop is known (install 7); vendor was never seen, so it reports why.
	if byTopic["shop/sale.settled"]["status"] != "running" || byTopic["shop/sale.refunded"]["status"] != "running" || byTopic["vendor/invoice.paid"]["error"] == nil {
		t.Fatalf("history=%v", loads)
	}
}

func TestParseEventTimeReadsCommonShapes(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	cases := map[string]time.Time{
		"2026-05-20T11:15:01Z":          time.Date(2026, 5, 20, 11, 15, 1, 0, time.UTC),
		"2026-05-20T13:15:01+02:00":     time.Date(2026, 5, 20, 11, 15, 1, 0, time.UTC),
		"2026-05-20 11:15:01.703+00":    time.Date(2026, 5, 20, 11, 15, 1, 703e6, time.UTC),
		"2026-05-20 11:15:01+00:00":     time.Date(2026, 5, 20, 11, 15, 1, 0, time.UTC),
		"2026-05-20 11:15:01 +0000 UTC": time.Date(2026, 5, 20, 11, 15, 1, 0, time.UTC),
		"2026-05-20 11:15:01":           time.Date(2026, 5, 20, 11, 15, 1, 0, paris),
		"2026-05-20T11:15:01.5":         time.Date(2026, 5, 20, 11, 15, 1, 5e8, paris),
		"2026-05-20":                    time.Date(2026, 5, 20, 0, 0, 0, 0, paris),
	}
	for raw, want := range cases {
		got, ok := parseEventTime(raw, paris)
		if !ok || !got.Equal(want) {
			t.Errorf("%q → %s ok=%v, want %s", raw, got, ok, want)
		}
	}
	if _, ok := parseEventTime("20/05/2026", paris); ok {
		t.Error("ambiguous day/month should not parse")
	}
}

// Events captured before a topic had its spec get the spec's key when the
// spec is saved, so loading history afterwards counts each event once.
func TestEventsStoredBeforeTheSpecCountOnce(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	db := ctx.AppDB()
	withCaptureConfig(t, captureConfig{}, map[string]captureConfig{})
	live := func(props string) {
		t.Helper()
		if _, err := insertEvent(db, EventInsert{TS: time.Now().UnixMilli(), App: "shop", Topic: "sale.settled", ProjectID: "p1", InstallID: 7, Source: "bus", Props: props}); err != nil {
			t.Fatal(err)
		}
	}
	// e1 arrived twice before the spec (a redelivery); e9 has no entry_id.
	live(`{"entry_id":"e1","amount_cents":1000,"currency":"EUR","paid_on":"2026-05-02"}`)
	live(`{"entry_id":"e1","amount_cents":1000,"currency":"EUR","paid_on":"2026-05-02"}`)
	live(`{"amount_cents":5,"currency":"EUR","paid_on":"2026-05-03"}`)
	if _, err := applyFlowTemplate(db, "p1", shopVendorTemplate()); err != nil {
		t.Fatal(err)
	}
	if n := scalarInt(t, db, `SELECT COUNT(*) FROM events WHERE topic='sale.settled'`); n != 2 {
		t.Fatalf("after the spec: %d rows, want 2 (e1 once, e9 kept)", n)
	}
	fake := &fakeHistory{pages: map[string]sdk.EventHistoryPage{"": {Events: []sdk.HistoricalEvent{saleEvent("e1", "2026-05-02", 1000), saleEvent("e2", "2026-05-04", 300)}}}}
	if _, err := startHistoryLoad(db, "p1", "shop", "sale.settled", 0); err != nil {
		t.Fatal(err)
	}
	if err := runHistoryLoads(context.Background(), db, fake); err != nil {
		t.Fatal(err)
	}
	if n := scalarInt(t, db, `SELECT COUNT(*) FROM events WHERE topic='sale.settled'`); n != 3 {
		t.Fatalf("after history: %d rows, want 3 (e1, e2, e9)", n)
	}
	if n := scalarInt(t, db, `SELECT COUNT(*) FROM events WHERE topic='sale.settled' AND upsert_key IS NULL`); n != 1 {
		t.Fatalf("unkeyed rows = %d, want only e9", n)
	}
}

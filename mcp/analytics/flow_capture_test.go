package main

import (
	"testing"

	tk "github.com/apteva/app-sdk/testkit"
)

// Any captured topic with an upsert spec on its own id field keeps one row
// per item, filed under the payload date, even when the producer replays it
// later as a new delivery with a new publish time.
func TestCapturedTopicUpsertsOnItsOwnIDAndPayloadDate(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	db := ctx.AppDB()
	withCaptureConfig(t, captureConfig{}, map[string]captureConfig{"p1": {Enabled: true, Mode: "allowlist", Topics: []string{"ledger.entry_settled"}, SampleRate: 1}})
	if _, err := upsertEventSpec(db, EventSpec{
		ProjectID: "p1", App: "ledger", Topic: "ledger.entry_settled", Status: "active", IngestMode: "upsert",
		UpsertPolicy: &EventIngestPolicy{Bucket: "none", Operation: "replace", Dimensions: []string{"props.entry_id"}, TimestampProperty: "props.settled_at"},
	}, true); err != nil {
		t.Fatal(err)
	}
	entry := `"data":{"entry_id":"e-1","amount_cents":1250,"currency":"EUR","settled_at":"2026-03-14"}`
	server := firehose(t,
		`{"seq":1,"id":"a","app":"ledger","project_id":"p1","topic":"ledger.entry_settled","time":"2026-03-15T09:00:00Z",`+entry+`}`,
		`{"seq":2,"id":"b","app":"ledger","project_id":"p1","topic":"ledger.entry_settled","time":"2026-11-30T09:00:00Z",`+entry+`}`,
		`{"seq":3,"id":"c","app":"ledger","project_id":"p1","topic":"ledger.entry_settled","time":"2026-11-30T09:00:01Z","data":{"entry_id":"e-2","amount_cents":-300,"currency":"USD","settled_at":"2026-04-02"}}`,
	)
	var cursor uint64
	_ = streamFirehose(ctx, server.URL, "test", &cursor)
	if n := scalarInt(t, db, `SELECT COUNT(*) FROM events WHERE topic='ledger.entry_settled'`); n != 2 {
		t.Fatalf("rows=%d, want one per entry_id", n)
	}
	if ts := scalarInt(t, db, `SELECT ts FROM events WHERE json_extract(props,'$.entry_id')='e-1'`); ts != 1773446400000 {
		t.Fatalf("ts=%d, want 2026-03-14 from settled_at", ts)
	}
	if v := scalarInt(t, db, `SELECT json_extract(props,'$.amount_cents') FROM events WHERE json_extract(props,'$.entry_id')='e-1'`); v != 1250 {
		t.Fatalf("amount kept=%d", v)
	}
}

package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWidgetInteractionsForEveryPlatform(t *testing.T) {
	ctx := newSocialCtx(t, newRecordingPlatform())
	today := time.Now().UTC().Truncate(24 * time.Hour)
	at := func(day int) string { return today.AddDate(0, 0, -day).Format("2006-01-02") + "T08:00:00Z" }
	account := func(day int, metrics map[string]int64) int64 {
		t.Helper()
		id := widgetAccountFixture(t, ctx, "test-proj", 0)
		for metric, value := range metrics {
			if err := insertSocialMetricPoint(ctx, "test-proj", 0, id, 0, 0, "facebook", "account", metric, "day", at(day), value, "series", "ok", ""); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	// Facebook reports one total, Instagram reports the parts and a total
	// that also counts saves, and the last reports only some of the parts.
	total := account(1, map[string]int64{"page_post_engagements": 40})
	parts := account(1, map[string]int64{"likes": 5, "comments": 2, "shares": 1, "saves": 4, "engagements": 12})
	partial := account(1, map[string]int64{"likes": 5, "comments": 2})
	zero := account(1, map[string]int64{"engagements": 0})
	// A day with only a total must not join an account that has the parts.
	if err := insertSocialMetricPoint(ctx, "test-proj", 0, parts, 0, 0, "instagram", "account", "engagements", "day", at(2), 99, "series", "ok", ""); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	(&App{}).handlePerformanceWidget(w, httptest.NewRequest("GET", "/widgets/performance?days=7", nil))
	var out struct {
		Accounts []widgetAccount
		Metrics  map[string]widgetMetric
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%v: %s", err, w.Body)
	}
	want := map[int64]int64{total: 40, parts: 8, zero: 0}
	for _, acct := range out.Accounts {
		got := acct.Metrics["interactions"].Value
		if acct.ID == partial {
			if got != nil {
				t.Errorf("partial parts became %d", *got)
			}
			continue
		}
		if got == nil || *got != want[acct.ID] {
			t.Errorf("account %d interactions = %v, want %d", acct.ID, got, want[acct.ID])
		}
	}
	if got := out.Metrics["interactions"].Value; len(out.Accounts) != 4 || got == nil || *got != 48 {
		t.Fatalf("total: %s", w.Body)
	}
}

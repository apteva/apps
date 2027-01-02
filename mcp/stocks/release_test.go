package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestQuoteAndHistoryQuality(t *testing.T) {
	var bad, offline atomic.Bool
	var deep, short atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch q.Get("range") + ":" + q.Get("interval") {
		case ":1mo":
			if q.Get("period1") != "-2208988800" || q.Get("period2") == "" {
				t.Error("missing history bounds")
			}
			deep.Add(1)
			if offline.Load() {
				w.WriteHeader(503)
				return
			}
		case "1mo:1d":
			short.Add(1)
		default:
			t.Errorf("unexpected query %v", q)
		}
		price := 100
		if bad.Load() {
			price = 1
		}
		fmt.Fprintf(w, `{"chart":{"result":[{"meta":{"regularMarketPrice":%d},"timestamp":[100,200],"indicators":{"quote":[{"close":[99,100]}]},"events":{"dividends":{"past":{"date":%d,"amount":1},"future":{"date":%d,"amount":1}}}}]}}`, price, daysAgo(5), daysAgo(-5))
	}))
	defer server.Close()
	a := &App{st: newTestStore(t), y: newYahoo(), ttl: time.Hour}
	defer a.y.close()
	a.y.base = server.URL
	a.y.client = server.Client()
	a.y.crumbRetryAt = time.Now().Add(time.Hour)
	args := map[string]any{"symbol": "AAPL"}
	bad.Store(true)
	if _, err := a.toolGet(args); err == nil {
		t.Fatal("accepted outlier")
	}
	if _, ok := a.st.cacheGet("get:AAPL", time.Hour); ok {
		t.Fatal("cached outlier")
	}
	bad.Store(false)
	offline.Store(true)
	result, err := a.toolDividends(args)
	if err != nil || result.(map[string]any)["partial"] != true {
		t.Fatalf("missing warning %v %v", result, err)
	}
	if _, ok := a.st.cacheGet("div:AAPL", time.Hour); ok {
		t.Fatal("cached incomplete history")
	}
	offline.Store(false)
	result, err = a.toolDividends(args)
	if err != nil {
		t.Fatal(err)
	}
	summary := result.(map[string]any)["summary"].(map[string]any)
	if summary["yield_pct"] != 1.0 || summary["payments"] != 1 || summary["frequency"] != "annual" {
		t.Fatalf("summary %v", summary)
	}
	if _, err = a.toolGet(args); err != nil {
		t.Fatal(err)
	}
	if deep.Load() != 2 || short.Load() != 4 {
		t.Fatalf("unexpected fetch counts %d %d", deep.Load(), short.Load())
	}
	args["refresh"] = true
	if _, err = a.toolDividends(args); err != nil || deep.Load() != 3 {
		t.Fatal("forced history refresh", err)
	}
	rows, err := a.st.searchUniverse("AAPL", 1)
	if err != nil || len(rows) != 1 || string(rows[0].Spark) != "[99,100]" || *rows[0].YieldPct != 1 {
		t.Fatalf("snapshot %v %v", rows, err)
	}
}

func TestWatchPaginationAndMarketCaps(t *testing.T) {
	a := &App{st: newTestStore(t)}
	st := a.st
	var n int
	if err := st.db.QueryRow("SELECT COUNT(*) FROM instrument WHERE last_mcap IS NOT NULL").Scan(&n); err != nil || n != 0 {
		t.Fatal("unexpected estimates", n, err)
	}
	for i, sym := range []string{"KO", "PEP", "AAPL"} {
		if err := st.updateFundamentals(sym, nil, nil, floatPtr(float64(i+1))); err != nil {
			t.Fatal(err)
		}
	}
	id, err := st.watchlistCreate("example", "Large", `{"min_mcap":1}`)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.setPin(id, "PEP", "exclude"); err != nil {
		t.Fatal(err)
	}
	if err = st.setPin(id, "MSFT", "include"); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"AAPL", "KO", "MSFT"} {
		result, err := a.toolWatchlistGet(nil, map[string]any{"project_id": "example", "id": int(id), "limit": 1, "offset": i, "sort": "mcap_desc"})
		if err != nil {
			t.Fatal(err)
		}
		page := result.(map[string]any)
		rows := page["stocks"].([]instrumentRow)
		if len(rows) != 1 || rows[0].Symbol != want || page["total"] != 3 || page["has_more"] != (i < 2) || page["excluded"].([]string)[0] != "PEP" {
			t.Fatalf("wrong page %+v", page)
		}
	}
	rows, err := st.listUniverse(listFilter{Sort: "mcap_asc", Limit: 1})
	if err != nil || rows[0].Symbol != "KO" {
		t.Fatal(rows, err)
	}
}
func TestRetryDefersHotSymbols(t *testing.T) {
	st := newTestStore(t)
	if err := st.touch("AAPL"); err != nil {
		t.Fatal(err)
	}
	next := func() string {
		rows, e := st.warmCandidates(1, time.Hour, time.Minute, time.Hour)
		if e != nil || len(rows) == 0 {
			t.Fatal(e)
		}
		return rows[0]
	}
	if next() != "AAPL" {
		t.Fatal("hot symbol missing")
	}
	st.deferRetry("AAPL")
	if next() == "AAPL" {
		t.Fatal("ignored backoff")
	}
}

func TestLiveQuoteAndHistory(t *testing.T) {
	if os.Getenv("STOCKS_LIVE") != "1" {
		t.Skip("set STOCKS_LIVE=1 for Yahoo")
	}
	a := &App{st: newTestStore(t), y: newYahoo(), ttl: time.Hour}
	defer a.y.close()
	res, err := a.refreshContext(context.Background(), "JNJ", false, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("daily bars=%d payments=%d", len(res.Bars), len(res.Dividends))
	for i := 1; i < len(res.Dividends); i++ {
		if res.Dividends[i-1].ExDate-res.Dividends[i].ExDate > 366*86400 {
			t.Fatal("gap in JNJ payment history")
		}
	}
	if res.Partial || len(res.Bars) < 2 || len(res.Dividends) < 20 || dividendCAGR5(res.Dividends) == nil {
		t.Fatalf("partial=%v bars=%d payments=%d", res.Partial, len(res.Bars), len(res.Dividends))
	}
}

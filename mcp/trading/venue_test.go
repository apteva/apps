package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestVenueKernelCopyIsCurrent(t *testing.T) {
	src, err := os.ReadFile("venue_core.go")
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../strategies/internal/venuearb/generated_core.go")
	if os.IsNotExist(err) {
		t.Skip("standalone checkout")
	}
	want := "// Code generated from Trading by sync-paper.sh. DO NOT EDIT.\n" + strings.Replace(string(src), "package main", "package venuearb", 1)
	if err != nil || string(got) != want {
		t.Fatal("run sync-paper.sh")
	}
}

func venueTestSpec() map[string]any {
	return map[string]any{"policy": "gap", "notional_usd": 1000, "entry_bps": 5,
		"accounts": []any{map[string]any{"venue": "kraken", "currency": "USD", "amount": 5000}, map[string]any{"venue": "binance", "currency": "BTC", "amount": 5}, map[string]any{"venue": "binance", "currency": "USDT", "amount": 5000}},
		"routes":   []any{map[string]any{"name": "btc", "a": "kraken:spot:BTC-USD", "b": "binance:spot:BTC-USDT"}},
		"fee_bps":  map[string]any{"kraken:spot": 10, "binance:spot": 10}}
}

func TestVenueBookCommitIsVerified(t *testing.T) {
	db := newTestCtx(t).AppDB()
	do := func(internal bool, args map[string]any) (map[string]any, error) {
		v, err := venueAction(db, "p", args, internal)
		if err != nil {
			return nil, err
		}
		raw, _ := json.Marshal(v)
		var out map[string]any
		json.Unmarshal(raw, &out)
		return out, nil
	}
	if _, err := do(true, map[string]any{"action": "create", "book": "x", "mode": "forward", "spec": venueTestSpec()}); err == nil {
		t.Fatal("a forward book needs a running recorder")
	}
	if _, err := do(false, map[string]any{"action": "record", "config": map[string]any{"markets": []any{"kraken:spot:BTC-USD", "binance:spot:BTC-USDT"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := do(false, map[string]any{"action": "create", "book": "x", "mode": "forward", "spec": venueTestSpec()}); err == nil {
		t.Fatal("only Strategies creates books")
	}
	if _, err := do(true, map[string]any{"action": "create", "book": "x", "mode": "forward", "spec": venueTestSpec()}); err != nil {
		t.Fatal(err)
	}
	if _, err := do(false, map[string]any{"action": "stop_recording"}); err == nil {
		t.Fatal("recording must not stop under a running book")
	}
	start := time.Now().UTC().Add(time.Second)
	tx, _ := db.Begin()
	for i := 0; i < 4; i++ {
		at := start.Add(time.Duration(i) * time.Minute)
		snap := func(p float64) VenueSnap {
			return VenueSnap{Bids: []VenueLevel{{p - 0.1, 50}}, Asks: []VenueLevel{{p + 0.1, 50}}, At: at}
		}
		if err := insertVenueFrame(tx, "p", "live", VenueFrame{At: at, Rates: map[string]VenueRate{"USDT": {1, at}}, Snaps: map[string]VenueSnap{"kraken:spot:BTC-USD": snap(1000), "binance:spot:BTC-USDT": snap(1010)}}); err != nil {
			t.Fatal(err)
		}
	}
	tx.Commit()
	b, err := readVenueBook(db, "p", "x")
	if err != nil {
		t.Fatal(err)
	}
	frames, more, err := venueTape(db, "p", b)
	if err != nil || more || len(frames) != 4 {
		t.Fatal(len(frames), more, err)
	}
	plan := venuePlan{Through: frames[3].Seq, Decisions: []VenueDecision{{Seq: frames[0].Seq, Action: "open", Route: "btc", Dir: 1, Qty: 0.9}}}
	for i, f := range frames {
		d := plan.Decisions
		if i > 0 {
			d = nil
		}
		if _, err := b.Step(f, d); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(p venuePlan) error {
		blob, _ := sealPaper(p)
		_, err := do(true, map[string]any{"action": "commit", "book": "x", "revision": b.Revision, "data": base64.StdEncoding.EncodeToString(blob)})
		return err
	}
	plan.Checkpoint = "wrong"
	if err := commit(plan); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatal("a different result must be rejected:", err)
	}
	if saved, _ := readVenueBook(db, "p", "x"); saved.Frames != 0 {
		t.Fatal("a rejected plan changed the book")
	}
	plan.Checkpoint = VenueDigest(b)
	if err := commit(plan); err != nil {
		t.Fatal(err)
	}
	if err := commit(plan); err == nil {
		t.Fatal("the same batch was committed twice")
	}
	saved, _ := readVenueBook(db, "p", "x")
	if saved.Stats.Trades != 1 || math.Abs(saved.Profit-(0.9*(1009.9-1000.1)-saved.Stats.Fees)) > 1e-6 {
		t.Fatalf("%+v profit %v", saved.Stats, saved.Profit)
	}
	if v, err := do(false, map[string]any{"action": "events", "book": "x"}); err != nil || len(v["events"].([]any)) < 4 {
		t.Fatal(v, err)
	}
	if _, err := do(false, map[string]any{"action": "pause", "book": "x"}); err != nil {
		t.Fatal(err)
	}
}

func TestVenueRecorderKeepsPartialObservations(t *testing.T) {
	db := newTestCtx(t).AppDB()
	settle := time.Now().UTC().Truncate(time.Hour)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/depth") && r.Host != "":
			fmt.Fprint(w, `{"bids":[["100","2"],["99","1"]],"asks":[["101","2"]]}`)
		case strings.HasSuffix(r.URL.Path, "/premiumIndex"):
			fmt.Fprintf(w, `{"markPrice":"100.5","lastFundingRate":"0.0001","nextFundingTime":%d}`, settle.Add(8*time.Hour).UnixMilli())
		case strings.HasSuffix(r.URL.Path, "/fundingInfo"):
			fmt.Fprint(w, `[]`)
		case strings.HasSuffix(r.URL.Path, "/fundingRate"):
			fmt.Fprintf(w, `[{"fundingTime":%d,"fundingRate":"0.0002","markPrice":"100"}]`, settle.UnixMilli()+4)
		case strings.Contains(r.URL.Path, "/Depth"):
			fmt.Fprint(w, `{"error":[],"result":{"X":{"bids":[["0.999","9","1"]],"asks":[["1.001","9","1"]]}}}`)
		default:
			http.Error(w, "down", 400)
		}
	}))
	defer srv.Close()
	feeds := newVenueFeeds()
	for k := range feeds.base {
		feeds.base[k] = srv.URL
	}
	cfg := `{"markets":["binance:perp:BTC-USDT","upbit:spot:BTC-KRW"],"interval_seconds":10,"retain_days":1}`
	if _, err := db.Exec("INSERT INTO venue_recorders(project,enabled,config) VALUES('p',1,?)", cfg); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := recordVenues(context.Background(), db, "p", feeds, now); err != nil {
		t.Fatal(err)
	}
	f, err := latestVenueFrame(db, "p")
	if err != nil || f == nil {
		t.Fatal(f, err)
	}
	s := f.Snaps["binance:perp:BTC-USDT"]
	if len(f.Snaps) != 1 || s.Hours != 8 || s.Mark != 100.5 || math.Abs(f.Rates["USDT"].USD-1) > 1e-9 {
		t.Fatalf("%+v", f)
	}
	if len(f.Funding) != 0 {
		t.Fatal("payments from before recording must not be charged")
	}
	// A settlement already stored is never delivered twice; a new one is.
	if _, err := db.Exec("UPDATE venue_settlements SET at=at-28800"); err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{1, 0} {
		if err := recordVenues(context.Background(), db, "p", feeds, now.Add(time.Duration(i+1)*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if f, _ = latestVenueFrame(db, "p"); now.Minute() < 23 && len(f.Funding) != want {
			t.Fatalf("pass %d delivered %d payments", i, len(f.Funding))
		}
	}
	_, _, _, status, _ := readVenueRecorder(db, "p")
	if !strings.Contains(status, "upbit") {
		t.Fatal("the failing venue is not reported:", status)
	}
}

func TestVenueBooksRejectBadData(t *testing.T) {
	n := func(v ...float64) []flexNumber { return []flexNumber{flexNumber(v[0]), flexNumber(v[1])} }
	at := time.Now()
	if _, err := venueSnapshot([][]flexNumber{n(101, 1)}, [][]flexNumber{n(100, 1)}, 1, at); err == nil {
		t.Error("crossed book accepted")
	}
	if _, err := venueSnapshot([][]flexNumber{n(99, 1), n(100, 1)}, [][]flexNumber{n(101, 1)}, 1, at); err == nil {
		t.Error("unsorted book accepted")
	}
	if _, err := venueSnapshot(nil, [][]flexNumber{n(101, 1)}, 1, at); err == nil {
		t.Error("one-sided book accepted")
	}
	for _, k := range []string{"binance:perp:BTC-USDC", "hyperliquid:spot:BTC-USDC", "uniswap-base:swap:BTC-USDC", "nope:spot:BTC-USD", "x"} {
		if _, err := validVenueMarket(k); err == nil {
			t.Error(k, "accepted")
		}
	}
}

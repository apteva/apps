package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPythonPaperReplay(t *testing.T) {
	db := newTestCtx(t).AppDB()
	at := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	s := hedgeSpec{Capital: 10000, Gross: 1, Policy: "rank", Cross: &crossConfig{}, Python: &pythonSpec{Version: strings.Repeat("a", 64), Window: 1, Delay: 1}, Groups: []hedgeGroup{{"BTC", .000001, false, []hedgeLeg{{"BTCUSDT", "perp", 1, 1}}}}}
	if err := s.validateExecution(); err != nil {
		t.Fatal(err)
	}
	if _, err := hedgeAction(db, "a", map[string]any{"action": "start", "book": "direct", "spec": s}, false); err == nil {
		t.Fatal("direct start")
	}
	b := newHedge("baseline", s, at)
	b.Mode = "history"
	b.End = at.Add(2 * hedgeInterval)
	frames := []hedgeFrame{sampleHedge(at, 100), sampleHedge(at.Add(hedgeInterval), 101), sampleHedge(b.End, 105)}
	for _, bad := range []paperTarget{{Weights: map[string]float64{"perp:BTCUSDT": 1.1}, Due: at.Add(hedgeInterval)}, {Weights: map[string]float64{}, Due: at.Add(2 * hedgeInterval)}, {Pending: map[string]float64{}}, {Guards: map[string]bool{"unknown": true}}} {
		clone := *b
		if _, err := clone.executeTape(frames[:1], 1, []paperTarget{bad}, nil); err == nil {
			t.Fatal(bad)
		}
	}
	events, err := b.executeTape(frames, 1, []paperTarget{{Weights: map[string]float64{"perp:BTCUSDT": .5}, Due: at.Add(hedgeInterval)}, {}, {}}, nil)
	if err != nil || b.Status != "completed" || b.Fills != 2 {
		t.Fatal(err, b)
	}
	if err := saveHedge(db, "a", b, events); err != nil {
		t.Fatal(err)
	}
	j := marketBatch{pid: "a", window: 1, first: at, end: b.End, book: *b}
	j.book.Book = "replay"
	j.book.Replay = b.Book
	j.book.ReplayHash = b.Hash
	got, err := j.loadFrames(context.Background(), db, hedgeFeed{})
	if err != nil || hedgeDigest(got) != hedgeDigest(frames) {
		t.Fatal(err)
	}
	j.pid = "b"
	if _, err = j.loadFrames(context.Background(), db, hedgeFeed{}); err == nil {
		t.Fatal("cross-project replay")
	}
	j.pid = "a"
	j.book.ReplayHash = "changed"
	if _, err = j.loadFrames(context.Background(), db, hedgeFeed{}); err == nil {
		t.Fatal("mismatch")
	}
	if validMemory("[]") || !validMemory("{}") {
		t.Fatal("invalid memory validation")
	}
}

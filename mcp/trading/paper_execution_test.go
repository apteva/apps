package main

import (
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"
)

func TestPaperExchangeScopeRevisionAndReplay(t *testing.T) {
	db := newTestCtx(t).AppDB()
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	s := demoHedge()
	if err := s.validateExecution(); err != nil {
		t.Fatal(err)
	}
	b := newHedge("migration", s, start)
	b.Mode = "forward"
	if err := saveHedge(db, "a", b, nil); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"action": "paper_read", "window": 6, "book": b.Book, "revision": b.Revision}
	if _, err := hedgeAction(db, "a", args, false); err == nil {
		t.Fatal("exposed to public callers")
	}
	if _, err := hedgeAction(db, "b", args, true); err == nil {
		t.Fatal("cross-project read")
	}
	if _, err := hedgeAction(db, "a", args, true); err != nil {
		t.Fatal(err)
	}
	defer func() { snapshots.job = nil }()
	var fs []hedgeFrame
	for i := -5; i < 2; i++ {
		fs = append(fs, sampleHedge(start.Add(time.Duration(i)*hedgeInterval), 100))
	}
	snapshots.job.frames = fs
	page, err := hedgeAction(db, "a", args, true)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []hedgeFrame
	if err = openPaper(page.(map[string]any)["data"].([]byte), &decoded, 1<<20); err != nil || len(decoded) != len(fs) {
		t.Fatal(err)
	}
	target := paperTarget{Pending: map[string]float64{"spot:BTCUSDT": 1, "perp:BTCUSDT": -1}}
	plan := paperPlan{Targets: []paperTarget{target, {}}}
	prepared := *b
	if _, err = prepared.executeTape(fs, 6, plan.Targets, nil); err != nil {
		t.Fatal(err)
	}
	plan.Hash = prepared.Hash
	args["action"] = "paper_targets"
	args["final"] = true
	send := func() error {
		raw, _ := sealPaper(plan)
		args["data"] = base64.StdEncoding.EncodeToString(raw)
		_, err := hedgeAction(db, "a", args, true)
		return err
	}
	if send() == nil {
		t.Fatal("accepted a missing checkpoint hash")
	}
	got, _ := readHedge(db, "a", b.Book)
	if !got.Last.IsZero() || got.Revision != 1 {
		t.Fatal("partial execution")
	}
	plan.Checkpoint = hedgeDigest(&prepared)
	if err = send(); err != nil {
		t.Fatal(err)
	}
	if send() == nil {
		t.Fatal("duplicate commit")
	}
	got, _ = readHedge(db, "a", b.Book)
	if got.Fills != 2 || got.Hash != plan.Hash || got.Revision != 2 {
		t.Fatal(got)
	}
}

func TestPaperRejectsUntrustedTargets(t *testing.T) {
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, bad := range []paperTarget{
		{Pending: map[string]float64{"unknown": 1}},
		{Pending: map[string]float64{"spot:BTCUSDT": -1}},
		{Pending: map[string]float64{"perp:BTCUSDT": -9999}},
		{Weights: map[string]float64{"perp:BTCUSDT": 2}, Due: start.Add(hedgeInterval)},
	} {
		b := newHedge("test", demoHedge(), start)
		if _, err := b.executeTape([]hedgeFrame{sampleHedge(start, 100)}, 1, []paperTarget{bad}, nil); err == nil {
			t.Fatal(bad)
		}
	}
	var plan paperPlan
	if err := json.Unmarshal([]byte(`{"targets":[]}`), &plan); err != nil {
		t.Fatal(err)
	}
	blob, _ := sealPaper(map[string]any{"targets": []paperTarget{}, "equity": 999999})
	if openPaper(blob, &plan, 512) == nil {
		t.Fatal("caller supplied a balance")
	}
}

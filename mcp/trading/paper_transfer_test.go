package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestPaperTransferRoundTrip(t *testing.T) {
	db := newTestCtx(t).AppDB()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := demoHedge()
	if err := s.validateExecution(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b", "other"} {
		b := newHedge(id, s, start)
		b.Mode = "forward"
		target := paperTarget{Pending: map[string]float64{"spot:BTCUSDT": .1, "perp:BTCUSDT": -.1}}
		ev, err := b.executeTape([]hedgeFrame{sampleHedge(start, 100), sampleHedge(start.Add(hedgeInterval), 110)}, 1, []paperTarget{target, target}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err = saveHedge(db, "source", b, ev); err != nil {
			t.Fatal(err)
		}
	}
	get := func(pid, id string) *hedgeBook {
		b, e := readHedge(db, pid, id)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	before := get("source", "a")
	stale := *before
	var buf bytes.Buffer
	flush := func() error { return nil }
	if exportPaper(db, "source", "a@1,b@2", true, &buf, flush) == nil || get("source", "a").Status != "active" {
		t.Fatal("stale revision or partial commit")
	}
	if exportPaper(db, "source", "a@1", true, &buf, func() error { return errors.New("disk full") }) == nil || get("source", "a").Status != "active" {
		t.Fatal("froze without durable bundle")
	}
	buf.Reset()
	if e := exportPaper(db, "source", "a@1,b@1", true, &buf, flush); e != nil {
		t.Fatal(e)
	}
	if saveHedge(db, "source", &stale, nil) == nil {
		t.Fatal("stale executor won")
	}
	if get("source", "a").Status != "frozen" || get("source", "other").Status != "active" {
		t.Fatal("wrong scope")
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))
	apply := func(pid, op string) error { return applyPaper(db, pid, op, bytes.NewReader(buf.Bytes()), sum) }
	if err := applyPaper(db, "dest", "stage", bytes.NewReader(buf.Bytes()), strings.Repeat("0", 64)); err == nil {
		t.Fatal("checksum ignored")
	}
	if err := apply("dest", "stage"); err != nil {
		t.Fatal(err)
	}
	if apply("dest", "stage") == nil || apply("dest", "thaw") == nil || apply("source", "activate") == nil {
		t.Fatal("wrong state transition")
	}
	if _, err := hedgeAction(db, "dest", map[string]any{"action": "resume", "book": "a"}, false); err == nil {
		t.Fatal("resume bypass")
	}
	if next, err := nextPaper(db, "dest", time.Now().UTC()); err != nil || len(next.(map[string]any)) != 0 {
		t.Fatal("staged book scheduled")
	}
	if err := apply("dest", "verify"); err != nil {
		t.Fatal(err)
	}
	if err := apply("dest", "activate"); err != nil {
		t.Fatal(err)
	}
	if apply("dest", "activate") == nil {
		t.Fatal("duplicate activation")
	}
	after := get("dest", "a")
	before.Revision += 2
	if hedgeDigest(before) != hedgeDigest(after) || len(after.Qty) != 2 || len(after.Pending) != 2 {
		t.Fatal("checkpoint changed")
	}
	// Fail back without changing any past events or reopening a trade.
	old := append([]byte(nil), buf.Bytes()...)
	buf.Reset()
	if err := exportPaper(db, "dest", "a@3,b@3", true, &buf, flush); err != nil {
		t.Fatal(err)
	}
	sum = fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))
	if err := apply("source", "restage"); err != nil {
		t.Fatal(err)
	}
	if err := apply("source", "activate"); err != nil {
		t.Fatal(err)
	}
	if get("source", "a").Revision != 5 || get("dest", "a").Status != "frozen" {
		t.Fatal("failed handback")
	}
	buf.Reset()
	buf.Write(old)
	sum = fmt.Sprintf("%x", sha256.Sum256(old))
	if err := apply("scratch", "stage"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE hedge_events SET event='{}' WHERE project='scratch' AND book='b'"); err != nil {
		t.Fatal(err)
	}
	if apply("scratch", "activate") == nil || get("scratch", "a").Status != "staged" {
		t.Fatal("activated despite event corruption")
	}
}

func TestPaperTransferCancel(t *testing.T) {
	db := newTestCtx(t).AppDB()
	s := demoHedge()
	if err := s.validateExecution(); err != nil {
		t.Fatal(err)
	}
	b := newHedge("paper", s, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	b.Mode = "forward"
	if err := saveHedge(db, "source", b, nil); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := exportPaper(db, "source", "paper@1", true, &buf, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))
	if err := applyPaper(db, "source", "thaw", &buf, sum); err != nil {
		t.Fatal(err)
	}
	restored, err := readHedge(db, "source", b.Book)
	if err != nil || restored.Status != "active" || restored.Revision != 3 || !restored.Start.Equal(b.Start) {
		t.Fatal(restored, err)
	}
}

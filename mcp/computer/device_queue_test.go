package main

import (
	"context"
	"errors"
	"testing"
	"time"

	tk "github.com/apteva/app-sdk/testkit"
	"github.com/apteva/apps/mcp/computer/internal/browser/mobile"
)

func TestDeviceQueueServesOldestFirstAcrossProjects(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	clock := time.Unix(1_800_000_000, 0)
	now := func() time.Time { return clock }
	a := &deviceQueue{db: ctx.AppDB(), projectID: "p1", now: now}
	b := &deviceQueue{db: ctx.AppDB(), projectID: "p2", now: now}
	bg := context.Background()

	first, err := a.Join(bg, "iphone")
	if err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Millisecond)
	second, err := b.Join(bg, "iphone")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := b.Join(bg, "pixel")
	if pos, _ := a.Position(bg, "iphone", first); pos != 0 {
		t.Fatalf("first waiter position %d", pos)
	}
	if pos, _ := b.Position(bg, "iphone", second); pos != 1 {
		t.Fatalf("second waiter position %d", pos)
	}
	if pos, _ := b.Position(bg, "pixel", other); pos != 0 {
		t.Fatalf("another phone's line mixed in: %d", pos)
	}
	if n, _ := a.Waiting(bg, "iphone"); n != 2 {
		t.Fatalf("waiting=%d", n)
	}
	a.Leave(bg, "iphone", first)
	a.Leave(bg, "iphone", first)
	if pos, _ := b.Position(bg, "iphone", second); pos != 0 {
		t.Fatalf("line did not move on: %d", pos)
	}
}

func TestDeviceQueueDropsWaitersThatStopCheckingIn(t *testing.T) {
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"))
	clock := time.Unix(1_800_000_000, 0)
	q := &deviceQueue{db: ctx.AppDB(), projectID: "p1", now: func() time.Time { return clock }}
	bg := context.Background()
	gone, _ := q.Join(bg, "iphone")
	clock = clock.Add(time.Second)
	live, _ := q.Join(bg, "iphone")
	clock = clock.Add(deviceWaiterTTL - 500*time.Millisecond)
	if pos, _ := q.Position(bg, "iphone", live); pos != 0 {
		t.Fatalf("stale waiter still ahead: %d", pos)
	}
	if n, _ := q.Waiting(bg, "iphone"); n != 1 {
		t.Fatalf("waiting=%d", n)
	}
	if _, err := q.Position(bg, "iphone", gone); !errors.Is(err, mobile.ErrTicketLapsed) {
		t.Fatal("a lapsed ticket reclaimed its place")
	}
}

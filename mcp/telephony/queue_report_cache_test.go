package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestQueueReportCacheIsolationAndFailure(t *testing.T) {
	var cache queueReportCache
	var reads atomic.Int32
	load := func() (map[string]any, error) { return map[string]any{"read": reads.Add(1)}, nil }
	var group sync.WaitGroup
	ctx := context.Background()
	for range 24 {
		group.Add(1)
		go func() {
			defer group.Done()
			result, err := cache.read(ctx, "one", load)
			if err != nil || result["read"] != int32(1) {
				t.Errorf("unexpected shared report %v %v", result, err)
			}
		}()
	}
	group.Wait()
	if r, _ := cache.read(ctx, "two", load); r["read"] != int32(2) {
		t.Fatal("cross-project reuse")
	}
	cache.entries["one"].expires = time.Now().Add(-time.Second)
	failed := errors.New("read failed")
	if _, err := cache.read(ctx, "one", func() (map[string]any, error) { return nil, failed }); !errors.Is(err, failed) {
		t.Fatal("expired entry reused")
	}
	if r, _ := cache.read(ctx, "one", load); r["read"] != int32(3) {
		t.Fatal("error cached")
	}
}

func TestQueueReportCanceledWaiter(t *testing.T) {
	var cache queueReportCache
	started, finish, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		cache.read(context.Background(), "one", func() (map[string]any, error) { close(started); <-finish; return nil, nil })
	}()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := cache.read(ctx, "one", nil)
	close(finish)
	<-done
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

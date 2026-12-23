package main

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// slowDialPlatform holds the first dial until released, and answers a request
// whose context ends as the real client does.
type slowDialPlatform struct {
	ringTestPlatform
	first    atomic.Bool
	release  chan struct{}
	deadline chan time.Duration
}

func (p *slowDialPlatform) ExecuteIntegrationToolContext(ctx context.Context, id int64, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
	if tool == "make_call" && p.first.CompareAndSwap(false, true) {
		if at, ok := ctx.Deadline(); ok {
			p.deadline <- time.Until(at)
		} else {
			p.deadline <- 0
		}
		select {
		case <-p.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return p.ExecuteIntegrationTool(id, tool, input)
}

func slowDialFixture(t *testing.T, calls int) (*App, *sdk.AppCtx, *slowDialPlatform) {
	t.Helper()
	app, db, plan := ringFixture(t, "sequential")
	platform := &slowDialPlatform{release: make(chan struct{}), deadline: make(chan time.Duration, 1)}
	mounted := sdk.NewAppCtxForTest(&sdk.Manifest{}, db.db, sdk.Config{}, platform, nil)
	ctx := mounted.WithProject("p1")
	previous := globalCtx
	globalCtx = mounted
	t.Cleanup(func() { globalCtx = previous })
	for i := range 3 {
		dest := plan.GroupDestinations[fmt.Sprint("d", i)]
		dest.Kind, dest.ConfigJSON = "pstn", `{"phone_number":"+12025550101"}`
		plan.GroupDestinations[dest.ID] = dest
	}
	for i := range calls {
		insertRingCall(t, db, plan, fmt.Sprint("caller-", i))
	}
	return app, ctx, platform
}

func (p *slowDialPlatform) dials() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dialCount
}

// One caller's carrier request takes long. The other callers' phones ring
// meanwhile, and the slow call is neither dialed twice nor forgotten.
func TestSlowCarrierRequestDoesNotHoldOtherCallers(t *testing.T) {
	app, ctx, platform := slowDialFixture(t, 5)
	app.startRoutingDispatcher(ctx)
	defer app.stopRoutingDispatcher()
	app.wakeRouting("p1")
	select {
	case limit := <-platform.deadline:
		if limit <= 0 || limit > carrierCallTimeout {
			t.Fatalf("carrier request time limit: %v", limit)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("carrier request without a time limit")
	}
	forwardWait(t, "the other callers' phones to ring", 5*time.Second, func() bool { return platform.dials() == 4 })
	close(platform.release)
	forwardWait(t, "the slow caller's phone to ring", 5*time.Second, func() bool { return platform.dials() == 5 })
	app.wakeRouting("p1")
	time.Sleep(200 * time.Millisecond)
	if n := platform.dials(); n != 5 {
		t.Fatalf("dials: %d", n)
	}
}

func TestStoppingWaitsForTransferWork(t *testing.T) {
	app := &App{}
	started, release := make(chan struct{}), make(chan struct{})
	app.goCallWork(func() { close(started); <-release })
	<-started
	stopped := make(chan struct{})
	go func() { app.stopRoutingDispatcher(); close(stopped) }()
	select {
	case <-stopped:
		t.Fatal("stopped while a transfer's hold music was starting")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	<-stopped
	ran := false
	app.goCallWork(func() { ran = true })
	if !ran {
		t.Fatal("work after the stop was dropped or left running")
	}
}

func TestForEachCallIsBoundedAndSerialPerCall(t *testing.T) {
	app := &App{}
	const calls = 40
	var running, most atomic.Int32
	var perCall [calls]atomic.Int32
	ids := make([]string, calls)
	index := map[string]int{}
	for i := range ids {
		ids[i] = fmt.Sprint("bounded-", i)
		index[ids[i]] = i
	}
	work := func(id string) {
		if perCall[index[id]].Add(1) != 1 {
			t.Error("two passes worked on one call at once")
		}
		n := running.Add(1)
		for {
			m := most.Load()
			if n <= m || most.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(time.Millisecond)
		running.Add(-1)
		perCall[index[id]].Add(-1)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := app.forEachCall(context.Background(), "p1", ids, work); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := most.Load(); n > callWorkLimit || n < 2 {
		t.Fatalf("parallel calls: %d", n)
	}
	for _, id := range ids {
		if _, busy := app.callWork.Load(id); busy {
			t.Fatalf("%s left marked busy", id)
		}
	}
	// Stopping waits for work that outlived its pass.
	var finished atomic.Bool
	if err := app.forEachCall(detachedCallWork(context.Background()), "p1", []string{"slow"}, func(string) {
		time.Sleep(4 * callWorkGrace)
		finished.Store(true)
	}); err != nil || finished.Load() {
		t.Fatalf("the pass waited for a slow call: %v", err)
	}
	app.stopRoutingDispatcher()
	if !finished.Load() {
		t.Fatal("stopped with a carrier request in flight")
	}
}

package main

import (
	"context"
	"time"
)

// Carrier requests can take seconds. Work on different calls therefore runs
// side by side, bounded for the whole process, while everything done for one
// call stays strictly one at a time and in order.
const (
	callWorkLimit = 8
	callWorkGrace = 50 * time.Millisecond
)

var callWorkSlots = make(chan struct{}, callWorkLimit)

type callWorkDetachedKey struct{}

// detachedCallWork marks a dispatcher pass: it moves on when a call's work
// takes longer than callWorkGrace, and the end of that work wakes it again.
func detachedCallWork(ctx context.Context) context.Context {
	return context.WithValue(ctx, callWorkDetachedKey{}, true)
}

// forEachCall runs run once per distinct call, starting in the given order,
// and skips calls that are still being worked on. It waits for the work it
// started, unless ctx comes from detachedCallWork.
func (a *App) forEachCall(ctx context.Context, project string, calls []string, run func(callID string)) error {
	detached := ctx.Value(callWorkDetachedKey{}) != nil
	limit := context.Background()
	if detached {
		var cancel context.CancelFunc
		limit, cancel = context.WithTimeout(limit, callWorkGrace)
		defer cancel()
	}
	var running []chan struct{}
	skipped := false
	seen := map[string]bool{}
	for _, id := range calls {
		if seen[id] {
			continue
		}
		seen[id] = true
		if err := ctx.Err(); err != nil {
			break
		}
		if _, busy := a.callWork.LoadOrStore(id, true); busy {
			skipped = true
			continue
		}
		select {
		case callWorkSlots <- struct{}{}:
		case <-limit.Done():
			a.callWork.Delete(id)
			return ctx.Err() // every slot is taken: the next pass goes on
		}
		end := func() {}
		if detached {
			var admitted bool
			if end, admitted = a.beginDetachedWork(); !admitted {
				<-callWorkSlots
				a.callWork.Delete(id)
				return ctx.Err()
			}
		}
		done := make(chan struct{})
		running = append(running, done)
		go func(id string) {
			defer end()
			defer func() {
				<-callWorkSlots
				a.callWork.Delete(id)
				close(done)
				if detached && limit.Err() != nil {
					a.wakeRoutingDelivery(project)
				}
			}()
			run(id)
		}(id)
	}
	for _, done := range running {
		select {
		case <-done:
		case <-limit.Done():
			return ctx.Err()
		}
	}
	if skipped && detached {
		<-limit.Done() // do not spin while a slow request finishes
	}
	return ctx.Err()
}

// goCallWork runs the rest of a request after its answer. Shutdown and a
// runtime drain wait for it; once they no longer admit work it runs in the
// request itself, which they wait for as well.
func (a *App) goCallWork(work func()) {
	end, admitted := a.beginDetachedWork()
	if !admitted {
		work()
		return
	}
	go func() {
		defer end()
		work()
	}()
}

// beginDetachedWork registers work that may outlive the pass or request that started it,
// so shutdown and a runtime drain wait for it.
func (a *App) beginDetachedWork() (func(), bool) {
	a.dispatchMu.Lock()
	defer a.dispatchMu.Unlock()
	if a.decisionStopping {
		return nil, false
	}
	done, err := a.runtimeBegin(false)
	if err != nil {
		return nil, false
	}
	a.decisionWG.Add(1)
	return func() { done(); a.decisionWG.Done() }, true
}

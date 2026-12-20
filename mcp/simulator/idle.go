package main

import (
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type idlePolicy struct {
	Enabled    bool `json:"auto_shutdown_enabled"`
	Minutes    int  `json:"idle_timeout_minutes"`
	CleanupIDB bool `json:"cleanup_idb_on_shutdown"`
}

func configuredIdlePolicy(ctx *sdk.AppCtx) idlePolicy {
	enabled := func(key string) bool {
		v, err := strconv.ParseBool(strings.TrimSpace(configOrDefault(ctx, key)))
		return err != nil || v
	}
	minutes, _ := strconv.Atoi(configOrDefault(ctx, "idle_timeout_minutes"))
	if minutes < 1 || minutes > 1440 {
		minutes = 10
	}
	return idlePolicy{enabled("auto_shutdown_enabled"), minutes, enabled("cleanup_idb_on_shutdown")}
}

// Only the process running the device tracks inactivity. Polling, video
// frames and reconnects are passive. Operations hold a reference until
// completion, then get a full timeout even after a long build.
type deviceActivity struct {
	last     time.Time
	busy     int
	stopping bool
}

type idleTracker struct {
	mu      sync.Mutex
	policy  idlePolicy
	devices map[string]*deviceActivity
	stop    chan struct{}
	done    chan struct{}
}

func (t *idleTracker) settings() idlePolicy {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.policy
}

func (t *idleTracker) booted(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.devices == nil {
		t.devices = make(map[string]*deviceActivity)
	}
	if t.devices[id] == nil {
		t.devices[id] = &deviceActivity{}
	}
	t.devices[id].last = time.Now()
}

func (t *idleTracker) canStream(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	d := t.devices[id]
	return t.devices == nil || d != nil && !d.stopping
}

func (t *idleTracker) begin(id string) (func(), error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.devices == nil {
		return func() {}, nil
	}
	d := t.devices[id]
	if d == nil || d.stopping {
		return nil, errNotBooted
	}
	d.busy++
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		d.busy--
		d.last = time.Now()
	}, nil
}

// Claim shutdown in the same critical section used by begin. Manual
// shutdown may also target a previously stopped device (idempotent).
func (t *idleTracker) claim(id string, now time.Time, manual bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	d := t.devices[id]
	if d == nil {
		return manual
	}
	if d.stopping || (!manual && (!t.policy.Enabled || d.busy > 0 || now.Sub(d.last) < time.Duration(t.policy.Minutes)*time.Minute)) {
		return false
	}
	d.stopping = true
	return true
}

func (t *idleTracker) finish(id string, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err == nil {
		delete(t.devices, id)
	} else if d := t.devices[id]; d != nil {
		d.stopping = false
	}
}

func (a *App) startIdle(policy idlePolicy, shutdown func(string) error) {
	t := &a.idle
	t.policy = policy
	if t.devices == nil {
		t.devices = make(map[string]*deviceActivity)
	}
	t.stop, t.done = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(t.done)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case now := <-ticker.C:
				a.expireIdle(now, shutdown)
			case <-t.stop:
				return
			}
		}
	}()
}

func (t *idleTracker) close() {
	if t.stop != nil {
		close(t.stop)
		<-t.done
		t.stop = nil
	}
}

func (a *App) expireIdle(now time.Time, shutdown func(string) error) {
	// Serialize shutdown with boot/reuse. A boot in progress can delay a
	// sweep but must never cause us to shut down a freshly reused device.
	if !a.bootMu.TryLock() {
		return
	}
	defer a.bootMu.Unlock()
	t := &a.idle
	t.mu.Lock()
	ids := make([]string, 0, len(t.devices))
	if t.policy.Enabled {
		for id := range t.devices {
			ids = append(ids, id)
		}
	}
	t.mu.Unlock()
	for _, id := range ids {
		if !t.claim(id, now, false) {
			continue
		}
		err := shutdown(id)
		t.finish(id, err)
		if err != nil {
			log.Printf("idle shutdown %s failed: %v", id, err)
		} else {
			log.Printf("idle shutdown %s complete", id)
		}
	}
}

func (a *App) shutdownIdleLocal(id string) error {
	sim, err := dbGetSim(a.appCtx.AppDB(), id)
	if err != nil || sim == nil || sim.IsRemote() || sim.Status != "booted" {
		return err
	}
	return a.shutdownDevice(a.appCtx.WithProject(sim.ProjectID), sim)
}

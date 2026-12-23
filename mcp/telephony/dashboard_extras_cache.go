package main

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

type dashboardExtraEntry struct {
	value   any
	expires time.Time
	ready   chan struct{}
	err     error
}
type dashboardExtrasCache struct {
	mu      sync.Mutex
	entries map[string]*dashboardExtraEntry
}

// dashboardExtrasTTL is how late totals, filters and charts may be. Reports are
// saved every second while calls are live, so a cache that followed each save
// would never be used; a call that changes state still refreshes them at once.
const dashboardExtrasTTL = 5 * time.Second

// Cache only aggregate/filter computations. The listed calls, their state and
// access checks are always fresh. Screens ask for a window ending "now", so
// windows within one TTL of each other share an entry.
func (c *callsDB) dashboardExtra(ctx context.Context, project string, f audioDashboardFilter, now time.Time, kind string, cache *dashboardExtrasCache, load func() (any, error)) (any, error) {
	if cache == nil {
		return load()
	}
	var reads int64
	err := c.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT revision FROM telephony_read_versions WHERE project_id=?),0)`, project).Scan(&reads)
	if err != nil {
		return nil, err
	}
	f.Cursor = ""
	f.Limit = 0
	f.OmitTotals = false
	f.OmitFacets = false
	f.IncludeCharts = false
	f.From -= f.From % dashboardExtrasTTL.Milliseconds()
	f.Until -= f.Until % dashboardExtrasTTL.Milliseconds()
	raw, _ := json.Marshal(struct {
		Project, Kind string
		Filter        audioDashboardFilter
		Reads         int64
	}{project, kind, f, reads})
	key := string(raw)
	cache.mu.Lock()
	if e := cache.entries[key]; e != nil && now.Before(e.expires) {
		ready := e.ready
		cache.mu.Unlock()
		if ready != nil {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-ready:
			}
		}
		if e.err != nil && ctx.Err() == nil {
			// That screen may only have closed; this one still wants an answer.
			return load()
		}
		return e.value, e.err
	}
	if cache.entries == nil || len(cache.entries) >= 128 {
		cache.entries = make(map[string]*dashboardExtraEntry)
	}
	e := &dashboardExtraEntry{expires: now.Add(dashboardExtrasTTL), ready: make(chan struct{})}
	cache.entries[key] = e
	cache.mu.Unlock()
	value, err := load()
	cache.mu.Lock()
	e.value, e.err = value, err
	close(e.ready)
	e.ready = nil
	if err != nil && cache.entries[key] == e {
		delete(cache.entries, key)
	}
	cache.mu.Unlock()
	return value, err
}

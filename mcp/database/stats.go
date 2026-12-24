package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/apteva/apps/mcp/database/enginehost/engine"
)

// collection_stats reports, for one database, its size on disk and for each
// collection the exact record count, the number of fields and indexes, and an
// estimate of the data size taken from a sample of records. Counts are bounded
// so one huge collection cannot hold the call; a count that runs out of time
// is reported as missing rather than failing the whole call.

const (
	statsSample        = 50
	statsTotalTimeout  = 25 * time.Second
	statsCacheLifetime = 30 * time.Second
)

// statsCountTimeout is a variable so tests can force a count past it.
var statsCountTimeout = 4 * time.Second

type collectionStats struct {
	Name           string  `json:"name"`
	Records        *string `json:"records"`
	CountError     string  `json:"countError,omitempty"`
	Fields         int     `json:"fields"`
	Indexes        int     `json:"indexes"`
	Computed       bool    `json:"computed,omitempty"`
	AvgRecordBytes *int64  `json:"avgRecordBytes,omitempty"`
	EstimatedBytes *int64  `json:"estimatedBytes,omitempty"`
}

type databaseStats struct {
	Database    string            `json:"database"`
	Adapter     string            `json:"adapter"`
	Engine      string            `json:"engine,omitempty"`
	Bytes       *int64            `json:"bytes"`
	Collections []collectionStats `json:"collections"`
	MeasuredAt  time.Time         `json:"measuredAt"`
	TookMS      int64             `json:"tookMs"`
}

type statsCache struct {
	mu   sync.Mutex
	byDB map[string]databaseStats
	// generation changes with every forget, so a measurement that started
	// before a change is not kept after it.
	generation int64
}

func statsKey(scope, database string) string {
	if database == "" {
		database = "default"
	}
	return scope + "\x00" + database
}

func (c *statsCache) forget(scope, database string) {
	c.mu.Lock()
	delete(c.byDB, statsKey(scope, database))
	c.generation++
	c.mu.Unlock()
}

// changesStats reports schema changes, which make a kept measurement wrong
// rather than only a little old.
func changesStats(op string) bool {
	switch op {
	case "database_create", "database_drop", "collection_create", "collection_drop", "index_create", "index_drop":
		return true
	}
	return false
}

// execute runs an operation where its database lives, without the slow log.
func (a *App) execute(ctx context.Context, scope, op string, r engine.Request) (any, error) {
	out, handled, e := a.route(ctx, scope, op, r)
	if handled {
		return out, e
	}
	return a.manager.Execute(ctx, scope, op, r)
}

func (a *App) collectionStats(ctx context.Context, scope string, r engine.Request) (any, error) {
	name := r.Database
	if name == "" {
		name = "default"
	}
	key := statsKey(scope, name)
	a.stats.mu.Lock()
	if a.stats.byDB == nil {
		a.stats.byDB = map[string]databaseStats{}
	}
	if cached, ok := a.stats.byDB[key]; ok && !r.Refresh && time.Since(cached.MeasuredAt) < statsCacheLifetime {
		a.stats.mu.Unlock()
		return cached, nil
	}
	generation := a.stats.generation
	a.stats.mu.Unlock()

	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, statsTotalTimeout)
	defer cancel()
	info, found, e := a.manager.Placement(ctx, scope, name)
	if e != nil {
		return nil, e
	}
	if !found {
		return nil, &engine.Error{Code: "not_found", Message: "database " + name + " does not exist"}
	}
	raw, e := a.execute(ctx, scope, "collections_list", engine.Request{Database: name})
	if e != nil {
		return nil, e
	}
	var cols []engine.Collection
	if e = remarshal(raw, &cols); e != nil {
		return nil, e
	}
	out := databaseStats{Database: name, Adapter: info.Adapter, Engine: info.Engine, Collections: make([]collectionStats, len(cols))}
	out.Bytes = a.databaseBytes(ctx, info)

	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, c := range cols {
		out.Collections[i] = collectionStats{Name: c.Name, Fields: len(c.Fields), Indexes: len(c.Indexes), Computed: c.ComputedCollection != nil}
		wg.Add(1)
		go func(s *collectionStats, c engine.Collection) {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				s.CountError = "not counted: time budget used"
				return
			}
			defer func() { <-slots }()
			a.measureCollection(ctx, scope, name, c, s)
		}(&out.Collections[i], c)
	}
	wg.Wait()
	out.MeasuredAt = time.Now().UTC()
	out.TookMS = time.Since(start).Milliseconds()
	// Keep only complete measurements: a count that ran out of time under
	// load should be tried again on the next call, not repeated for 30 s.
	complete := true
	for _, c := range out.Collections {
		if c.CountError != "" {
			complete = false
		}
	}
	if complete {
		a.stats.mu.Lock()
		if a.stats.generation == generation {
			a.stats.byDB[key] = out
		}
		a.stats.mu.Unlock()
	}
	return out, nil
}

func (a *App) measureCollection(ctx context.Context, scope, database string, c engine.Collection, s *collectionStats) {
	countCtx, cancel := context.WithTimeout(ctx, statsCountTimeout)
	defer cancel()
	raw, e := a.execute(countCtx, scope, "count", engine.Request{Database: database, Collection: c.Name, TimeoutMS: int(statsCountTimeout / time.Millisecond)})
	if e != nil {
		s.CountError = "count failed"
		if errors.Is(e, context.DeadlineExceeded) || errors.Is(countCtx.Err(), context.DeadlineExceeded) {
			s.CountError = "count took longer than 4 s"
		} else {
			var known *engine.Error
			if errors.As(e, &known) && known.Code == "resource_limit" {
				s.CountError = "not counted: " + known.Message
			}
		}
	} else {
		n := countText(raw)
		s.Records = &n
	}
	sample, e := a.execute(ctx, scope, "find", engine.Request{Database: database, Collection: c.Name, Query: engine.Query{Limit: statsSample}})
	if e != nil {
		return
	}
	var page struct {
		Records []json.RawMessage `json:"records"`
	}
	if remarshal(sample, &page) != nil || len(page.Records) == 0 {
		return
	}
	var total int64
	for _, rec := range page.Records {
		total += int64(len(rec))
	}
	avg := total / int64(len(page.Records))
	s.AvgRecordBytes = &avg
	if s.Records != nil {
		var n json.Number = json.Number(*s.Records)
		if count, e := n.Int64(); e == nil {
			est := count * avg
			s.EstimatedBytes = &est
		}
	}
}

// databaseBytes is the database's size on disk where it lives.
func (a *App) databaseBytes(ctx context.Context, info engine.DatabaseInfo) *int64 {
	if info.Engine == "" {
		n, e := engine.DirBytes(filepath.Join(a.manager.Root(), "databases", info.ID))
		if e != nil {
			return nil
		}
		return &n
	}
	if a.placement == nil {
		return nil
	}
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stats, e := a.placement.remote.Stats(callCtx, info.Engine)
	if e != nil {
		return nil
	}
	for _, d := range stats.Databases {
		if d.ID == info.ID {
			b := d.Bytes
			return &b
		}
	}
	return nil
}

func countText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case map[string]any:
		for _, k := range []string{"count", "total"} {
			if s, ok := x[k]; ok {
				return countText(s)
			}
		}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func remarshal(in, out any) error {
	b, e := json.Marshal(in)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, out)
}

func jsonRoundTrip(in any) (map[string]any, error) {
	var out map[string]any
	return out, remarshal(in, &out)
}

// settingsDescribe reports how this Database is configured, for the panel's
// Settings tab. It holds no secrets.
func (a *App) settingsDescribe() any {
	o := a.options
	out := map[string]any{
		"durabilityProfile": o.SQLiteDurability,
		"aggregateReuse":    o.AggregateReuseMode,
		"slowQueryMs":       slowOperation.Milliseconds(),
		"slowQueriesKept":   slowLogSize,
		"backup": map[string]any{
			"dir": a.backupSettings.dir, "keep": a.backupSettings.keep, "schedule": a.backupSettings.schedule,
			"maxBytesPerSecond": a.backupSettings.rate,
		},
	}
	if a.slow != nil {
		out["slowQueryMs"] = a.slow.threshold.Milliseconds()
	}
	if o.Apteva != nil {
		out["aptevadb"] = map[string]any{
			"syncMode": o.Apteva.SyncMode, "cacheBytes": o.Apteva.CacheBytes, "mappedCacheBytes": o.Apteva.MappedCacheBytes,
			"managedMemoryBytes": o.Apteva.ManagedMemoryBytes, "aggregateDiskBytes": o.Apteva.AggregateDiskBytes,
			"aggregateMaxGroups": o.Apteva.AggregateMaxGroups, "memtableBytes": o.Apteva.MemtableBytes,
			"aggregateWorkers": o.Apteva.AggregateWorkers, "queryWorkBytes": o.Apteva.QueryWorkBytes,
			"totalCacheBytes": o.AptevaCacheBudgetBytes, "maxConcurrentQueries": o.MaxConcurrentAptevaQueries,
		}
	}
	engines := []string{}
	if a.placement != nil {
		engines = append(engines, a.placement.engines...)
	}
	out["engines"] = engines
	return out
}

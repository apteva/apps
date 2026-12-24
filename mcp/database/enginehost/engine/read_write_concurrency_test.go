package engine

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var adapters = []string{"sqlite", "pebble", "aptevadb"}

// A write that arrives during a long read must neither wait for that read nor
// make later reads wait for it.
func TestWritesDoNotWaitForReads(t *testing.T) {
	for _, adapter := range adapters {
		t.Run(adapter, func(t *testing.T) {
			m := manager(t)
			fixture(t, m, adapter)
			d, e := m.resolve(context.Background(), "p", "shop", "", false)
			checkErr(t, e)
			reading, finish, read := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			go func() {
				d.mu.RLock()
				defer d.mu.RUnlock()
				read <- d.backend.transaction(context.Background(), false, func(tx transaction) error {
					count := func() any {
						v, e := execute(tx, "count", Request{Collection: "orders"}, d.key)
						if e != nil {
							return e
						}
						return v.(map[string]any)["count"]
					}
					before := count()
					close(reading)
					<-finish
					if after := count(); before != "4" || after != before {
						return fmt.Errorf("long read changed from %v to %v", before, after)
					}
					return nil
				})
			}()
			<-reading
			ctx := context.Background()
			within(t, 5*time.Second, "write during a read", func() error {
				_, e := m.Execute(ctx, "p", "insert", Request{Database: "shop", Collection: "orders", Records: []Record{{"id": "new", "active": true}}})
				return e
			})
			within(t, 5*time.Second, "read after that write", func() error {
				v, e := m.Execute(ctx, "p", "count", Request{Database: "shop", Collection: "orders"})
				if e == nil && v.(map[string]any)["count"] != "5" {
					e = fmt.Errorf("missed an acknowledged write: %v", v)
				}
				return e
			})
			close(finish)
			checkErr(t, <-read)
		})
	}
}

// Every read sees whole batches, while writers racing on one version, one
// unique value and one counter still behave as if they ran one by one.
func TestConcurrentReadsAndWritesStayAtomic(t *testing.T) {
	for _, adapter := range adapters {
		t.Run(adapter, func(t *testing.T) {
			m := manager(t)
			call(t, m, "p", "database_create", Request{Database: "d", Adapter: adapter})
			call(t, m, "p", "collection_create", Request{Database: "d", Collection: "c", Fields: []Field{{"id", "text", false}, {"n", "integer", false}, {"tag", "text", true}}})
			call(t, m, "p", "index_create", Request{Database: "d", Collection: "c", Index: &Index{Name: "by_tag", Unique: true, Fields: []Order{{Field: "tag"}}}})
			call(t, m, "p", "insert", Request{Database: "d", Collection: "c", Records: []Record{{"id": "a", "n": "500"}, {"id": "b", "n": "500"}, {"id": "v", "n": "0"}}})
			ctx := context.Background()
			var stop atomic.Bool
			var readers, writers sync.WaitGroup
			for range 3 {
				readers.Add(1)
				go func() {
					defer readers.Done()
					for !stop.Load() {
						v, e := m.Execute(ctx, "p", "aggregate", Request{Database: "d", Collection: "c", Query: Query{Where: &Filter{Field: "id", Op: "in", Value: []any{"a", "b"}}}, Metrics: []Metric{{Name: "n", Op: "sum", Field: "n"}}})
						if e != nil {
							t.Error(e)
							return
						}
						if got := v.(map[string]any)["rows"].([]Record)[0]["n"]; got != "1000" {
							t.Errorf("read half a batch: %v", got)
							return
						}
					}
				}()
			}
			var versions, tags atomic.Int32
			for w := range 4 {
				writers.Add(1)
				go func() {
					defer writers.Done()
					for i := range 25 {
						move := func(id, n string) Operation {
							return Operation{"update", Request{Collection: "c", Key: Record{"id": id}, Increment: Record{"n": n}}}
						}
						if _, e := m.Execute(ctx, "p", "batch", Request{Database: "d", Operations: []Operation{move("a", "-1"), move("b", "1")}}); e != nil {
							t.Error(e)
						}
						if _, e := m.Execute(ctx, "p", "update", Request{Database: "d", Collection: "c", Key: Record{"id": "v"}, IfVersion: int64(i + 1), Set: Record{"n": "1"}}); e == nil {
							versions.Add(1)
						}
						if _, e := m.Execute(ctx, "p", "insert", Request{Database: "d", Collection: "c", Records: []Record{{"id": fmt.Sprintf("%d-%d", w, i), "n": "0", "tag": fmt.Sprint(i)}}}); e == nil {
							tags.Add(1)
						}
					}
				}()
			}
			writers.Wait()
			stop.Store(true)
			readers.Wait()
			v := call(t, m, "p", "get", Request{Database: "d", Collection: "c", Key: Record{"id": "v"}}).(map[string]any)["record"].(Record)
			if v["_version"] != fmt.Sprint(versions.Load()+1) || versions.Load() > 25 {
				t.Errorf("version %v after %d updates", v["_version"], versions.Load())
			}
			if tags.Load() != 25 {
				t.Errorf("%d inserts took 25 unique tags", tags.Load())
			}
			if v := call(t, m, "p", "get", Request{Database: "d", Collection: "c", Key: Record{"id": "a"}}).(map[string]any)["record"].(Record); v["n"] != "400" {
				t.Errorf("lost an increment: %v", v)
			}
		})
	}
}

// Point reads look up the layout before the row, so the first write's
// migration to the v2 layout must not run between the two.
func TestSQLiteV1MigrationExcludesReads(t *testing.T) {
	for range 10 {
		m := manager(t)
		legacyV1(t, m)
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 50 {
					v, e := m.Execute(context.Background(), "p", "get", Request{Database: "legacy", Collection: "items", Key: Record{"id": "a"}})
					if e != nil || v.(map[string]any)["found"] != true {
						t.Errorf("get during migration: %v %v", v, e)
						return
					}
				}
			}()
		}
		call(t, m, "p", "update", Request{Database: "legacy", Collection: "items", Key: Record{"id": "a"}, Set: Record{"name": "new"}})
		wg.Wait()
		d, e := m.resolve(context.Background(), "p", "legacy", "", false)
		checkErr(t, e)
		call(t, m, "p", "update", Request{Database: "legacy", Collection: "items", Key: Record{"id": "a"}, Set: Record{"name": "newer"}})
		if d.backend.(*sqliteBackend).needsExclusive() {
			t.Fatal("writes still exclude reads after the migration")
		}
	}
}

// Reads that always overlap must not let SQLite's WAL grow without limit.
func TestSQLiteWALStaysBoundedUnderReads(t *testing.T) {
	limit := sqliteWALLimit
	sqliteWALLimit = 1 << 20
	defer func() { sqliteWALLimit = limit }()
	m := manager(t)
	fixture(t, m, "sqlite")
	createEvents(t, m, "shop")
	d, e := m.resolve(context.Background(), "p", "shop", "", false)
	checkErr(t, e)
	b := d.backend.(*sqliteBackend)
	var stop atomic.Bool
	var wg sync.WaitGroup
	defer func() { stop.Store(true); wg.Wait() }()
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				if _, e := m.Execute(context.Background(), "p", "count", Request{Database: "shop", Collection: "events", Query: Query{Where: &Filter{Field: "body", Op: "contains_ascii", Value: "none"}}}); e != nil {
					t.Error(e)
					return
				}
			}
		}()
	}
	largest := int64(0)
	for i := range 40 {
		call(t, m, "p", "insert", Request{Database: "shop", Collection: "events", Records: eventRecords(fmt.Sprintf("e%d", i), 100, 1800)})
		if info, e := os.Stat(b.wal); e == nil {
			largest = max(largest, info.Size())
		}
	}
	if largest > 3<<20 {
		t.Fatalf("WAL reached %d bytes", largest)
	}

	// A reader outside the database lock, such as a backup, postpones it.
	tx, e := b.readDB.Begin()
	checkErr(t, e)
	var n int
	checkErr(t, tx.QueryRow(`SELECT count(*) FROM c_events`).Scan(&n))
	// Waiting for that reader would cost one write SQLite's whole 5 s busy
	// timeout. The total depends on how busy the machine is.
	slowest := time.Duration(0)
	for i := range 20 {
		started := time.Now()
		call(t, m, "p", "insert", Request{Database: "shop", Collection: "events", Records: eventRecords(fmt.Sprintf("f%d", i), 100, 1800)})
		slowest = max(slowest, time.Since(started))
	}
	if slowest > 4*time.Second {
		t.Fatalf("a write waited for a reader that held the WAL: %v", slowest)
	}
	checkErr(t, tx.Rollback())
	if v := call(t, m, "p", "count", Request{Database: "shop", Collection: "events", Query: Query{Where: &Filter{Field: "id", Op: "starts_with", Value: "f"}}}).(map[string]any); v["count"] != "2000" {
		t.Fatal(v)
	}
}

package engine

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// heldNativeWrite stops the first AptevaDB record write after it has staged
// its rows and before it commits, until release is called.
type heldNativeWrite struct {
	staged  chan struct{}
	release func()
}

func holdNativeWrites(t *testing.T) *heldNativeWrite {
	t.Helper()
	h := &heldNativeWrite{staged: make(chan struct{})}
	gate := make(chan struct{})
	var once, released sync.Once
	nativeWriteStaged = func() {
		first := false
		once.Do(func() { first = true })
		if first {
			close(h.staged)
			<-gate
		}
	}
	h.release = func() { released.Do(func() { close(gate) }) }
	t.Cleanup(func() { h.release(); nativeWriteStaged = nil })
	return h
}

func (h *heldNativeWrite) wait(t *testing.T) {
	t.Helper()
	select {
	case <-h.staged:
	case <-time.After(10 * time.Second):
		t.Fatal("write never reached its commit")
	}
}

// within runs op and fails if it does not finish in time.
func within(t *testing.T, limit time.Duration, name string, op func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- op() }()
	select {
	case e := <-done:
		if e != nil {
			t.Fatalf("%s: %v", name, e)
		}
	case <-time.After(limit):
		t.Fatalf("%s waited more than %v for a write in progress", name, limit)
	}
}

func eventRecords(prefix string, n, size int) []Record {
	out := make([]Record, n)
	body := strings.Repeat("x", size)
	for i := range out {
		out[i] = Record{"id": fmt.Sprintf("%s-%05d", prefix, i), "kind": "sync", "body": body}
	}
	return out
}

func createEvents(t *testing.T, m *Manager, database string) {
	t.Helper()
	call(t, m, "p", "collection_create", Request{Database: database, Collection: "events", Fields: []Field{{"id", "text", false}, {"kind", "text", true}, {"body", "text", true}}})
}

// Reads on a database must be served from the last committed state while a
// record write on that database is staging or committing.
func TestNativeReadsDoNotWaitForWrites(t *testing.T) {
	m := manager(t)
	fixture(t, m, "aptevadb")
	createEvents(t, m, "shop")
	held := holdNativeWrites(t)
	wrote := make(chan error, 1)
	go func() {
		_, e := m.Execute(context.Background(), "p", "upsert", Request{Database: "shop", Collection: "events", Records: eventRecords("ev", 100, 1800)})
		wrote <- e
	}()
	held.wait(t)

	ctx := context.Background()
	reads := []struct {
		name string
		op   string
		r    Request
	}{
		{"get", "get", Request{Database: "shop", Collection: "orders", Key: Record{"id": "a"}}},
		{"find", "find", Request{Database: "shop", Collection: "orders", Query: Query{Where: &Filter{Field: "country", Op: "eq", Value: "es"}}}},
		{"count", "count", Request{Database: "shop", Collection: "orders"}},
		{"aggregate", "aggregate", Request{Database: "shop", Collection: "orders", GroupBy: []string{"country"}, Metrics: []Metric{{"n", "count", "", nil}}}},
		{"count events", "count", Request{Database: "shop", Collection: "events"}},
		{"describe", "collection_describe", Request{Database: "shop", Collection: "events"}},
	}
	for _, read := range reads {
		within(t, 2*time.Second, read.name, func() error {
			v, e := m.Execute(ctx, "p", read.op, read.r)
			if e == nil && read.name == "count events" && v.(map[string]any)["count"] != "0" {
				e = fmt.Errorf("saw uncommitted rows: %v", v)
			}
			return e
		})
	}
	held.release()
	if e := <-wrote; e != nil {
		t.Fatal(e)
	}
	if v := call(t, m, "p", "count", Request{Database: "shop", Collection: "events"}).(map[string]any)["count"]; v != "100" {
		t.Fatalf("count after commit = %v", v)
	}
}

// A write held on one database must not delay any read on another, including
// reads that queue for the install-wide native query slots.
func TestNativeWriteDoesNotDelayOtherDatabase(t *testing.T) {
	m := manager(t)
	fixture(t, m, "aptevadb")
	call(t, m, "p", "database_create", Request{Database: "staging", Adapter: "aptevadb"})
	createEvents(t, m, "staging")
	held := holdNativeWrites(t)
	wrote := make(chan error, 1)
	go func() {
		_, e := m.Execute(context.Background(), "p", "upsert", Request{Database: "staging", Collection: "events", Records: eventRecords("ev", 100, 1800)})
		wrote <- e
	}()
	held.wait(t)
	// Reads on the written database fill the shared slots first.
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := m.Execute(context.Background(), "p", "find", Request{Database: "staging", Collection: "events", Query: Query{Where: &Filter{Field: "kind", Op: "eq", Value: "sync"}}})
			errs <- e
		}()
	}
	time.Sleep(50 * time.Millisecond)
	within(t, 2*time.Second, "find on another database", func() error {
		_, e := m.Execute(context.Background(), "p", "find", Request{Database: "shop", Collection: "orders", Query: Query{Where: &Filter{Field: "country", Op: "eq", Value: "es"}}})
		return e
	})
	held.release()
	if e := <-wrote; e != nil {
		t.Fatal(e)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
}

// Writers still run one at a time: a second writer must not stage against the
// state from before the first one commits.
func TestNativeWritersStaySerialized(t *testing.T) {
	m := manager(t)
	fixture(t, m, "aptevadb")
	call(t, m, "p", "index_create", Request{Database: "shop", Collection: "orders", Index: &Index{Name: "by_email", Fields: []Order{{"email", "asc"}}, Unique: true}})
	held := holdNativeWrites(t)
	insert := func(id string) error {
		_, e := m.Execute(context.Background(), "p", "insert", Request{Database: "shop", Collection: "orders", Records: []Record{{"id": id, "email": "same@example.com", "active": true}}})
		return e
	}
	first := make(chan error, 1)
	go func() { first <- insert("first") }()
	held.wait(t)
	second := make(chan error, 1)
	var secondTiming Timing
	go func() {
		var e error
		_, secondTiming, e = m.ExecuteTimed(context.Background(), "p", "insert", Request{Database: "shop", Collection: "orders", Records: []Record{{"id": "second", "email": "same@example.com", "active": true}}})
		second <- e
	}()
	select {
	case e := <-second:
		t.Fatalf("second writer finished while the first was uncommitted: %v", e)
	case <-time.After(200 * time.Millisecond):
	}
	held.release()
	if e := <-first; e != nil {
		t.Fatal(e)
	}
	expectCode(t, <-second, "unique_conflict")
	// The time spent behind the first writer is reported as waiting.
	if secondTiming.Wait < 150*time.Millisecond || secondTiming.Wait > secondTiming.Total {
		t.Fatalf("second writer timing = %+v", secondTiming)
	}
}

// Schema changes still wait for a record write in progress.
func TestNativeSchemaChangeWaitsForWrite(t *testing.T) {
	m := manager(t)
	fixture(t, m, "aptevadb")
	createEvents(t, m, "shop")
	held := holdNativeWrites(t)
	wrote := make(chan error, 1)
	go func() {
		_, e := m.Execute(context.Background(), "p", "upsert", Request{Database: "shop", Collection: "events", Records: eventRecords("ev", 10, 100)})
		wrote <- e
	}()
	held.wait(t)
	ddl := make(chan error, 1)
	go func() {
		_, e := m.Execute(context.Background(), "p", "index_create", Request{Database: "shop", Collection: "events", Index: &Index{Name: "by_kind", Fields: []Order{{"kind", "asc"}}}})
		ddl <- e
	}()
	select {
	case e := <-ddl:
		t.Fatalf("schema change ran during a write: %v", e)
	case <-time.After(200 * time.Millisecond):
	}
	held.release()
	if e := <-wrote; e != nil {
		t.Fatal(e)
	}
	if e := <-ddl; e != nil {
		t.Fatal(e)
	}
}

// TestNativeReadLatencyDuringBatch is the report's reproduction: steady point
// reads while 100-row upserts of ~1.8 KB rows run on another collection.
// DATABASE_WRITE_REPRO=<preloaded rows> enables it; the latencies are logged.
func TestNativeReadLatencyDuringBatch(t *testing.T) {
	preload := 0
	if v := os.Getenv("DATABASE_WRITE_REPRO"); v == "" {
		t.Skip("set DATABASE_WRITE_REPRO=<rows> to run")
	} else if _, e := fmt.Sscan(v, &preload); e != nil {
		t.Fatal(e)
	}
	m := manager(t)
	fixture(t, m, "aptevadb")
	createEvents(t, m, "shop")
	for i := 0; i < preload; i += 500 {
		call(t, m, "p", "upsert", Request{Database: "shop", Collection: "events", Records: eventRecords(fmt.Sprintf("pre%07d", i), min(500, preload-i), 1800)})
	}
	stop := make(chan struct{})
	var mu sync.Mutex
	var during []time.Duration
	writing, writes0 := false, 0 // writes0 counts writes started
	var readers sync.WaitGroup
	for range 4 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				mu.Lock()
				overlap, gen := writing, writes0
				mu.Unlock()
				start := time.Now()
				if _, e := m.Execute(context.Background(), "p", "get", Request{Database: "shop", Collection: "orders", Key: Record{"id": "a"}}); e != nil {
					t.Error(e)
					return
				}
				d := time.Since(start)
				mu.Lock()
				// The read overlapped a write if one was running when it
				// started or ended, or one started in between.
				if overlap || writing || writes0 != gen {
					during = append(during, d)
				}
				mu.Unlock()
			}
		}()
	}
	var writes []time.Duration
	for round := range 10 {
		mu.Lock()
		writing = true
		writes0++
		mu.Unlock()
		start := time.Now()
		// Half the rows replace existing ones, as a sync does.
		rows := append(eventRecords(fmt.Sprintf("pre%07d", 0), min(50, preload), 1800), eventRecords(fmt.Sprintf("new%02d", round), 100-min(50, preload), 1800)...)
		call(t, m, "p", "upsert", Request{Database: "shop", Collection: "events", Records: rows})
		writes = append(writes, time.Since(start))
		mu.Lock()
		writing = false
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
	}
	close(stop)
	readers.Wait()
	sort.Slice(during, func(i, j int) bool { return during[i] < during[j] })
	sort.Slice(writes, func(i, j int) bool { return writes[i] < writes[j] })
	if len(during) == 0 {
		t.Fatal("no reads overlapped a write")
	}
	t.Logf("preloaded %d rows; 100-row upsert p50 %v max %v", preload, writes[len(writes)/2], writes[len(writes)-1])
	t.Logf("gets during writes: n=%d p50 %v p99 %v max %v", len(during), during[len(during)/2], during[len(during)*99/100], during[len(during)-1])
}

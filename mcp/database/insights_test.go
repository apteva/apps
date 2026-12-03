package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/apteva/apps/mcp/database/enginehost/engine"
)

func TestCollectionStatsEveryAdapter(t *testing.T) {
	f := newBackupFixture(t, 2, 0)
	for _, adapter := range []string{"sqlite", "pebble", "aptevadb"} {
		t.Run(adapter, func(t *testing.T) {
			name := "stats_" + adapter
			f.seed(t, "p1", name, adapter, 120)
			f.call(t, "p1", "collection_create", map[string]any{"database": name, "collection": "empty", "fields": []any{map[string]any{"name": "x", "type": "text"}}})
			f.call(t, "p1", "index_create", map[string]any{"database": name, "collection": "items", "index": map[string]any{"name": "by_label", "fields": []any{map[string]any{"field": "label"}}}})
			out := f.call(t, "p1", "collection_stats", map[string]any{"database": name}).(databaseStats)
			if out.Adapter != adapter || out.Bytes == nil || *out.Bytes <= 0 {
				t.Fatalf("database size missing: %+v", out)
			}
			got := map[string]collectionStats{}
			for _, c := range out.Collections {
				got[c.Name] = c
			}
			items := got["items"]
			if items.Records == nil || *items.Records != "120" {
				t.Fatalf("items count = %v (%s)", items.Records, items.CountError)
			}
			if items.Indexes != 1 || items.Fields < 2 {
				t.Fatalf("items shape = %+v", items)
			}
			if items.AvgRecordBytes == nil || *items.AvgRecordBytes <= 0 || items.EstimatedBytes == nil || *items.EstimatedBytes != 120**items.AvgRecordBytes {
				t.Fatalf("items size estimate = %+v", items)
			}
			empty := got["empty"]
			if empty.Records == nil || *empty.Records != "0" || empty.EstimatedBytes != nil {
				t.Fatalf("empty collection = %+v", empty)
			}
		})
	}
	// Another project cannot measure p1's database.
	if _, err := f.try("p2", "collection_stats", map[string]any{"database": "stats_sqlite"}); err == nil {
		t.Fatal("expected not_found for another project's database")
	}
}

func TestCollectionStatsAreCachedBriefly(t *testing.T) {
	f := newBackupFixture(t, 2, 0)
	f.seed(t, "p1", "cached", "sqlite", 10)
	first := f.call(t, "p1", "collection_stats", map[string]any{"database": "cached"}).(databaseStats)
	f.call(t, "p1", "insert", map[string]any{"database": "cached", "collection": "items", "records": []any{map[string]any{"n": "999999", "label": "late"}}})
	second := f.call(t, "p1", "collection_stats", map[string]any{"database": "cached"}).(databaseStats)
	if !second.MeasuredAt.Equal(first.MeasuredAt) {
		t.Fatal("a second call within 30 s should reuse the measurement")
	}
}

func TestSlowQueryLogShapeScopeAndPlan(t *testing.T) {
	f := newBackupFixture(t, 2, 0)
	f.a.slow = newSlowLog(time.Nanosecond, func(c context.Context, scope string, r engine.Request) (any, error) {
		return f.a.manager.Execute(c, scope, "explain", r)
	})
	f.seed(t, "p1", "slowdb", "sqlite", 50)
	f.call(t, "p1", "index_create", map[string]any{"database": "slowdb", "collection": "items", "index": map[string]any{"name": "by_label", "fields": []any{map[string]any{"field": "label"}}}})
	f.call(t, "p1", "find", map[string]any{"database": "slowdb", "collection": "items", "where": map[string]any{"field": "label", "op": "eq", "value": "secret-value-42"}, "orderBy": []any{map[string]any{"field": "label", "direction": "desc"}}, "limit": 5})
	f.call(t, "p2", "databases_list", map[string]any{})

	var entry slowEntry
	deadline := time.Now().Add(5 * time.Second)
	for {
		list := f.call(t, "p1", "slow_queries_list", map[string]any{"database": "slowdb", "collection": "items"}).(map[string]any)
		entries := list["entries"].([]slowEntry)
		for _, e := range entries {
			if e.Op == "find" {
				entry = e
			}
		}
		if entry.Plan != nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if entry.Op != "find" || entry.Caller != "dashboard" || entry.Limit != 5 || entry.Rows == nil {
		t.Fatalf("entry = %+v", entry)
	}
	if strings.Join(entry.Where, ",") != "label eq" || strings.Join(entry.OrderBy, ",") != "label desc" {
		t.Fatalf("shape = %v %v", entry.Where, entry.OrderBy)
	}
	raw, _ := json.Marshal(entry)
	if strings.Contains(string(raw), "secret-value-42") {
		t.Fatal("the log must never hold filter values")
	}
	if entry.Plan == nil || !entry.Plan.Indexed {
		t.Fatalf("plan = %+v", entry.Plan)
	}
	// Schema operations are not logged, and other projects see nothing.
	all := f.call(t, "p1", "slow_queries_list", map[string]any{}).(map[string]any)
	for _, e := range all["entries"].([]slowEntry) {
		if e.Op == "index_create" || e.Op == "collection_create" {
			t.Fatalf("schema op logged: %+v", e)
		}
	}
	other := f.call(t, "p2", "slow_queries_list", map[string]any{}).(map[string]any)
	if other["total"].(int) != 0 {
		t.Fatalf("p2 sees %v entries", other["total"])
	}
	f.call(t, "p1", "slow_queries_clear", map[string]any{})
	if n := f.call(t, "p1", "slow_queries_list", map[string]any{}).(map[string]any)["total"].(int); n != 0 {
		t.Fatalf("after clear %d entries", n)
	}
}

func TestSlowQueryThresholdSetting(t *testing.T) {
	if d, err := slowThresholdFrom(map[string]string{}); err != nil || d != slowOperation {
		t.Fatalf("default = %v %v", d, err)
	}
	if d, err := slowThresholdFrom(map[string]string{"slow_query_ms": "250"}); err != nil || d != 250*time.Millisecond {
		t.Fatalf("250 = %v %v", d, err)
	}
	for _, bad := range []string{"10", "abc", "70000"} {
		if _, err := slowThresholdFrom(map[string]string{"slow_query_ms": bad}); err == nil {
			t.Fatalf("%s accepted", bad)
		}
	}
	l := newSlowLog(time.Hour, nil)
	l.record(nil, "s", "find", engine.Request{}, time.Millisecond, 0, false, nil, nil)
	if l.list("s", "", "", "", 0)["total"].(int) != 0 {
		t.Fatal("a fast call was logged")
	}
}

func TestFilterShapeKeepsFieldsAndOperatorsOnly(t *testing.T) {
	f := &engine.Filter{And: []engine.Filter{{Field: "a", Op: "gt", Value: 3}, {Or: []engine.Filter{{Field: "b", Value: "x"}, {Fields: []string{"c", "d"}, Op: "like_contains_ascii", Value: "y"}}}, {Exists: &engine.ExistsClause{Collection: "orders"}}}}
	got := strings.Join(filterShape(f), " | ")
	want := "a gt | (b eq or c|d like_contains_ascii) | exists orders"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

// A scan through the primary key in its order names an index but reads every
// record; only indexedLookup says the filter was served by an index.
func TestNormalizePlanScanThroughPrimary(t *testing.T) {
	scan := normalizePlan(map[string]any{"adapter": "aptevadb", "plan": map[string]any{"index": "primary", "indexedLookup": false, "sort": false}})
	if scan == nil || scan.Indexed || scan.Index != "primary" {
		t.Fatalf("scan = %+v", scan)
	}
	seek := normalizePlan(map[string]any{"adapter": "pebble", "plan": map[string]any{"index": "by_label", "indexedLookup": true, "sort": true}})
	if seek == nil || !seek.Indexed || !seek.Sort {
		t.Fatalf("seek = %+v", seek)
	}
}

// A measurement with a count that ran out of time is not kept: the next call
// counts again instead of repeating the gap for 30 s.
func TestCollectionStatsSkipCacheWhenACountTimesOut(t *testing.T) {
	f := newBackupFixture(t, 2, 0)
	f.seed(t, "p1", "partial", "sqlite", 10)
	saved := statsCountTimeout
	statsCountTimeout = time.Nanosecond
	first := f.call(t, "p1", "collection_stats", map[string]any{"database": "partial"}).(databaseStats)
	statsCountTimeout = saved
	missing := false
	for _, c := range first.Collections {
		if c.Records == nil {
			missing = true
		}
	}
	if !missing {
		t.Skip("the count finished inside 1 ns; nothing to check")
	}
	second := f.call(t, "p1", "collection_stats", map[string]any{"database": "partial"}).(databaseStats)
	for _, c := range second.Collections {
		if c.Records == nil {
			t.Fatalf("%s still uncounted: a partial measurement was cached", c.Name)
		}
	}
}

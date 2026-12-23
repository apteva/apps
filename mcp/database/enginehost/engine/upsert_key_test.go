package engine

import (
	"context"
	"encoding/json"
	"testing"
)

// An upsert finds its record by the normalized key, so a second upsert with
// the same key in another spelling must update it.
func TestUpsertAcceptsUnnormalizedKey(t *testing.T) {
	keys := []struct {
		kind         string
		value, other any
	}{
		{"datetime", "2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z"},
		{"datetime", "2026-01-01T02:00:00+02:00", "2026-01-02T00:00:00Z"},
		{"integer", "007", "8"},
		{"number", json.Number("1.0"), json.Number("2")},
	}
	for _, adapter := range []string{"sqlite", "pebble", "aptevadb"} {
		t.Run(adapter, func(t *testing.T) {
			m := manager(t)
			call(t, m, "p", "database_create", Request{Database: "d", Adapter: adapter})
			for i, key := range keys {
				name := "c" + string(rune('0'+i))
				call(t, m, "p", "collection_create", Request{Database: "d", Collection: name, PrimaryKey: []string{"k"}, Fields: []Field{{"k", key.kind, false}, {"tag", "text", true}, {"v", "text", true}}})
				call(t, m, "p", "index_create", Request{Database: "d", Collection: name, Index: &Index{Name: "by_tag", Unique: true, Fields: []Order{{Field: "tag"}}}})
				for _, v := range []string{"1", "2"} {
					call(t, m, "p", "upsert", Request{Database: "d", Collection: name, Records: []Record{{"k": key.value, "tag": "t", "v": v}}})
				}
				got := rows(t, call(t, m, "p", "find", Request{Database: "d", Collection: name}))
				if len(got) != 1 || got[0]["v"] != "2" || got[0]["_version"] != "2" {
					t.Fatalf("%s: %v", key.kind, got)
				}
				_, e := m.Execute(context.Background(), "p", "upsert", Request{Database: "d", Collection: name, ConflictIndex: "by_tag", Records: []Record{{"k": key.other, "tag": "t"}}})
				expectCode(t, e, "invalid_argument")
			}
		})
	}
}

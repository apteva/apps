package engine

import (
	"context"
	"testing"
)

// requireIndex is about the collection being read: an indexed lookup into a
// related collection does not make a full scan selective.
func TestRequireIndexIgnoresRelatedLookups(t *testing.T) {
	eq := func(field, value string) Filter { return Filter{Field: field, Op: "eq", Value: value} }
	exists := func() *ExistsClause {
		return &ExistsClause{Collection: "c", On: []ExistsOn{{LocalField: "v", ForeignField: "id"}}}
	}
	cases := []struct {
		name  string
		where *Filter
		ok    bool
	}{
		{"exists", &Filter{Exists: exists()}, false},
		{"not exists", &Filter{NotExists: exists()}, false},
		{"unindexed and exists", &Filter{And: []Filter{eq("w", "1"), {Exists: exists()}}}, false},
		{"indexed and exists", &Filter{And: []Filter{eq("v", "1"), {Exists: exists()}}}, true},
		{"indexed and not exists", &Filter{And: []Filter{eq("v", "1"), {NotExists: exists()}}}, true},
		{"indexed list", &Filter{Field: "v", Op: "in", Value: []any{"1", "2"}}, true},
		{"primary key", &Filter{Field: "id", Op: "eq", Value: "1"}, true},
	}
	for _, adapter := range []string{"sqlite", "pebble", "aptevadb"} {
		m := manager(t)
		call(t, m, "p", "database_create", Request{Database: "d", Adapter: adapter})
		call(t, m, "p", "collection_create", Request{Database: "d", Collection: "c", Fields: []Field{{"id", "text", false}, {"v", "text", true}, {"w", "text", true}}})
		call(t, m, "p", "index_create", Request{Database: "d", Collection: "c", Index: &Index{Name: "by_v", Fields: []Order{{Field: "v"}}}})
		call(t, m, "p", "insert", Request{Database: "d", Collection: "c", Records: []Record{{"id": "1", "v": "1", "w": "1"}}})
		for _, x := range cases {
			for _, op := range []string{"find", "count"} {
				_, e := m.Execute(context.Background(), "p", op, Request{Database: "d", Collection: "c", Query: Query{Where: x.where, RequireIndex: true}})
				if x.ok && e != nil {
					t.Errorf("%s %s %s: %v", adapter, op, x.name, e)
				} else if !x.ok {
					expectCode(t, e, "query_too_expensive")
				}
			}
		}
	}
}

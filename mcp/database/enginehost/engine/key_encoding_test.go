package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/cockroachdb/pebble/v2"
)

// Keys that json.Marshal escapes although insert stores them verbatim, with
// two that both paths escape.
var escapedKeys = []string{"a&b", "p<q", "r>s", "u\u2028v", `quote"&`, `back\<`}

func escapedKeyFixture(t *testing.T, adapter string) *Manager {
	t.Helper()
	m := manager(t)
	call(t, m, "p", "database_create", Request{Database: "d", Adapter: adapter})
	call(t, m, "p", "collection_create", Request{Database: "d", Collection: "c", Fields: []Field{{"id", "text", false}, {"tag", "text", true}, {"ref", "text", true}}})
	for _, id := range escapedKeys {
		call(t, m, "p", "insert", Request{Database: "d", Collection: "c", Records: []Record{{"id": id, "tag": "t" + id, "ref": id}}})
	}
	return m
}

// useEscapedKeys updates, joins, upserts, guards and deletes every key.
func useEscapedKeys(t *testing.T, m *Manager) {
	t.Helper()
	ctx := context.Background()
	for _, id := range escapedKeys {
		key := Record{"id": id}
		byTag := Request{Database: "d", Collection: "c", Query: Query{Where: &Filter{Field: "tag", Op: "eq", Value: "t" + id}}, Lookups: []Lookup{{As: "self", Collection: "c", LocalField: "ref"}}}
		got := rows(t, call(t, m, "p", "find", byTag))
		if len(got) != 1 || got[0]["id"] != id || got[0]["self"] == nil {
			t.Fatalf("%q: find by tag %v", id, got)
		}
		call(t, m, "p", "update", Request{Database: "d", Collection: "c", Key: key, Set: Record{"ref": nil}, IfVersion: 1})
		call(t, m, "p", "upsert", Request{Database: "d", Collection: "c", Records: []Record{{"id": id, "tag": "t" + id}}})
		_, e := m.Execute(ctx, "p", "insert", Request{Database: "d", Collection: "c", Records: []Record{key}})
		expectCode(t, e, "unique_conflict")
		_, e = m.Execute(ctx, "p", "insert", Request{Database: "d", Collection: "c", Records: []Record{{"id": "other", "tag": "t" + id}}})
		expectCode(t, e, "unique_conflict")
		if v := call(t, m, "p", "get", Request{Database: "d", Collection: "c", Key: key}).(map[string]any)["record"].(Record); v["_version"] != "3" || v["ref"] != nil {
			t.Fatalf("%q: %v", id, v)
		}
		byTag.Lookups = nil
		if got := rows(t, call(t, m, "p", "find", byTag)); len(got) != 1 {
			t.Fatalf("%q: after update %v", id, got)
		}
		call(t, m, "p", "delete", Request{Database: "d", Collection: "c", Key: key})
		if v := call(t, m, "p", "get", Request{Database: "d", Collection: "c", Key: key}).(map[string]any); v["found"] != false {
			t.Fatalf("%q survived its delete", id)
		}
	}
	if v := call(t, m, "p", "count", Request{Database: "d", Collection: "c"}).(map[string]any); v["count"] != "0" {
		t.Fatal(v)
	}
}

var byTagIndex = &Index{Name: "by_tag", Unique: true, Fields: []Order{{Field: "tag", Direction: "asc"}}}

func TestEscapedKeyCharacters(t *testing.T) {
	for _, adapter := range []string{"sqlite", "pebble", "aptevadb"} {
		t.Run(adapter, func(t *testing.T) {
			m := escapedKeyFixture(t, adapter)
			call(t, m, "p", "index_create", Request{Database: "d", Collection: "c", Index: byTagIndex})
			useEscapedKeys(t, m)
		})
	}
}

// Index builds up to 0.24.0 referenced records by the escaped text, and
// releases before 0.5.0 also stored the records under it. Both stay usable
// without a rebuild, and nothing is left behind once the records are deleted.
func TestPebbleReadsEarlierKeyEncodings(t *testing.T) {
	for _, records := range []bool{false, true} {
		m := escapedKeyFixture(t, "pebble")
		call(t, m, "p", "index_create", Request{Database: "d", Collection: "c", Index: byTagIndex})
		d, e := m.resolve(context.Background(), "p", "d", "", false)
		checkErr(t, e)
		b := d.backend.(*pebbleBackend)
		prefixes := []string{"i/c/by_tag/", "u/c/by_tag/"}
		if records {
			prefixes = []string{"i/c/", "u/c/", "r/c/"}
		}
		rewritten := 0
		checkErr(t, b.transaction(context.Background(), true, func(tx transaction) error {
			p := tx.(*pebbleTx)
			for _, prefix := range prefixes {
				it, e := p.iter([]byte(prefix))
				if e != nil {
					return e
				}
				for it.First(); it.Valid(); it.Next() {
					key, value := string(it.Key()), string(it.Value())
					if prefix == "r/c/" {
						if other, ok := alternateKey(strings.TrimPrefix(key, prefix)); ok {
							rewritten++
							checkErr(t, p.batch.Delete([]byte(key), nil))
							checkErr(t, p.batch.Set([]byte(prefix+other), []byte(value), nil))
						}
					} else if other, ok := alternateKey(value); ok {
						rewritten++
						checkErr(t, p.batch.Set([]byte(key), []byte(other), nil))
					}
				}
				if e := it.Close(); e != nil {
					return e
				}
			}
			return nil
		}))
		if want := map[bool]int{false: 8, true: 20}[records]; rewritten != want {
			t.Fatalf("rewrote %d keys, want %d", rewritten, want)
		}
		useEscapedKeys(t, m)
		it, e := b.db.NewIter(&pebble.IterOptions{})
		checkErr(t, e)
		for it.First(); it.Valid(); it.Next() {
			if !strings.HasPrefix(string(it.Key()), "s/") {
				t.Errorf("left behind %q", it.Key())
			}
		}
		checkErr(t, it.Close())
	}
}

// Version 1 SQLite tables hold only the marshaled text.
func TestV1KeyText(t *testing.T) {
	c := Collection{Name: "c", Fields: []Field{{"id", "text", false}}, PrimaryKey: []string{"id"}}
	for _, id := range append([]string{"plain", "é"}, escapedKeys...) {
		pk, e := primary(c, Record{"id": id})
		checkErr(t, e)
		if want := string(marshal([]string{id})); v1Key(pk) != want {
			t.Errorf("%q: %s, want %s", id, v1Key(pk), want)
		}
	}
}

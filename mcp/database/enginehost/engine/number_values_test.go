package engine

import (
	"context"
	"fmt"
	"testing"
)

func TestComputedCollectionWholeNumberKeys(t *testing.T) {
	rt := relOpen(t, "aptevadb")
	relCall(rt, "collection_create", `{"collection":"sales","primaryKey":["id"],"fields":[{"name":"id","type":"text"},{"name":"rate","type":"number"},{"name":"amount","type":"integer"}]}`)
	relInsert(rt, "sales", map[string]any{"id": "1", "rate": 5, "amount": "1"}, map[string]any{"id": "2", "rate": 20, "amount": "2"}, map[string]any{"id": "3", "rate": 5.5, "amount": "3"}, map[string]any{"id": "4", "rate": 20, "amount": "4"})
	relCall(rt, "collection_create", `{"collection":"totals","computedCollection":{"source":"sales","groupBy":["rate"],"metrics":[{"name":"n","op":"count"}]}}`)
	want := `[{"n":"1","rate":5},{"n":"1","rate":5.5},{"n":"2","rate":20}]`
	out := relCall(rt, "find", `{"collection":"totals","select":["rate","n"],"orderBy":[{"field":"rate"}]}`)
	relEqual(t, "find", string(marshal(out["records"])), want)
	out = relCall(rt, "find", `{"collection":"totals","select":["rate","n"],"where":{"field":"rate","op":"eq","value":20}}`)
	relEqual(t, "find eq", string(marshal(out["records"])), `[{"n":"2","rate":20}]`)
	out = relCall(rt, "get", `{"collection":"totals","key":{"rate":20}}`)
	relEqual(t, "get", fmt.Sprint(out["record"].(map[string]any)["rate"]), "20")
	out = relCall(rt, "aggregate", `{"collection":"totals","groupBy":["rate"],"orderBy":[{"field":"rate"}],"metrics":[{"name":"n","op":"count"}]}`)
	relEqual(t, "aggregate order", string(marshal(out["rows"])), `[{"n":"1","rate":5},{"n":"1","rate":5.5},{"n":"1","rate":20}]`)
}

// Decimals mean the same in where, find, joined reads and pipelines, however a
// record was read.
func TestDecimalsAgreeEverywhere(t *testing.T) {
	relEach(t, func(t *testing.T, rt relT) {
		relCollection(rt, "items", "id", "id text,n number")
		relInsert(rt, "items", map[string]any{"id": "a", "n": 0.1}, map[string]any{"id": "b", "n": 0.3}, map[string]any{"id": "c", "n": 0.5}, map[string]any{"id": "d", "n": 1.005}, map[string]any{"id": "e", "n": 1e21})
		exprs := func(field string) string {
			f := `{"field":"` + field + `"}`
			return `[{"name":"gte","type":"boolean","expr":{"op":"gte","args":[` + f + `,{"const":0.3}]}},
				{"name":"ten","type":"boolean","expr":{"op":"eq","args":[{"op":"multiply","args":[` + f + `,{"const":10}]},{"const":1}]}},
				{"name":"cents","type":"number","expr":{"op":"round","round":2,"args":[` + f + `]}}]`
		}
		want := `[{"cents":0.1,"gte":false,"ten":true},{"cents":0.3,"gte":true,"ten":false},{"cents":0.5,"gte":true,"ten":false},{"cents":1.01,"gte":true,"ten":false},{"cents":1e+21,"gte":true,"ten":false}]`
		joined := relCall(rt, "joined_page", `{"collection":"items","computed":`+exprs("root.n")+`,"orderBy":[{"field":"root.id"}],"select":["gte","ten","cents"]}`)
		relEqual(t, "joined page", string(marshal(joined["records"])), want)
		piped := relCall(rt, "find", `{"pipeline":{"version":1,"nodes":[{"name":"s","op":"scan","collection":"items"},{"name":"c","op":"compute","from":"s","computed":`+exprs("n")+`}],"from":"c"},"orderBy":[{"field":"id"}],"select":["gte","ten","cents"]}`)
		relEqual(t, "pipeline", string(marshal(piped["records"])), want)
		agg := relCall(rt, "joined_aggregate", `{"collection":"items","computed":`+exprs("root.n")+`,"filter":{"field":"gte","op":"eq","value":true},"metrics":[{"name":"n","op":"count"},{"name":"tens","op":"count","where":{"field":"ten","op":"eq","value":true}}]}`)
		relEqual(t, "joined aggregate", string(marshal(agg["rows"])), `[{"n":"4","tens":"0"}]`)
		where := relCall(rt, "count", `{"collection":"items","where":{"field":"n","op":"gte","value":0.3}}`)
		relEqual(t, "where", where["count"], "4")
		// The page's second pass reads by key, the first by scan.
		page := relCall(rt, "joined_page", `{"collection":"items","computed":`+exprs("root.n")+`,"filter":{"field":"ten","op":"eq","value":true},"orderBy":[{"field":"root.id"}],"select":["root.id","root.n"]}`)
		relEqual(t, "filtered page", string(marshal(page["records"])), `[{"root.id":"a","root.n":0.1}]`)
		got := relCall(rt, "get", `{"collection":"items","key":{"id":"e"}}`)
		relEqual(t, "get output", string(marshal(got["record"].(map[string]any)["n"])), "1e+21")
	})
}

func TestPebbleGetNumbersMatchScans(t *testing.T) {
	rt := relOpen(t, "pebble")
	relCollection(rt, "items", "id", "id text,n number")
	relInsert(rt, "items", map[string]any{"id": "a", "n": 0.1}, map[string]any{"id": "b", "n": nil})
	d, release, e := rt.m.acquireDatabase(context.Background(), "p", "d", "", false)
	checkErr(t, e)
	defer release()
	v, e := d.pointRead(context.Background(), d.backend.(pointReader), Request{Collection: "items", Key: Record{"id": "a"}})
	checkErr(t, e)
	relEqual(t, "point read", v.(map[string]any)["record"].(Record)["n"], any(0.1))
	checkErr(t, d.backend.transaction(context.Background(), false, func(tx transaction) error {
		c, e := tx.collection("items")
		checkErr(t, e)
		for id, want := range map[string]any{"a": 0.1, "b": nil} {
			pk, e := primary(c, Record{"id": id})
			checkErr(t, e)
			r, e := tx.get(c, pk)
			checkErr(t, e)
			relEqual(t, "get", r["n"], want)
		}
		return nil
	}))
}

func TestRelJSONRejectsTrailingText(t *testing.T) {
	for text, want := range map[string]any{`{"a":"x"}`: "x", ` {"a":"x"} `: "x", `{"a":"x"} junk`: nil, `{"a":"x"}{"a":"y"}`: nil, `{"a"`: nil} {
		relEqual(t, text, relJSON(text, "a"), want)
	}
}

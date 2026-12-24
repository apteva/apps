package engine

import (
	"context"
	"fmt"
	"math/rand"
	"testing"
)

// A stored null and a reference to nothing are one null group.
func TestLookupNullGroupIsOne(t *testing.T) {
	relEach(t, func(t *testing.T, rt relT) {
		relCollection(rt, "customers", "id", "id text,email text,city text")
		relCollection(rt, "orders", "id", "id text,customer text,buyer text,amount integer")
		relInsert(rt, "customers", map[string]any{"id": "a", "email": "a@x", "city": "p"}, map[string]any{"id": "b", "email": nil, "city": "p"}, map[string]any{"id": "c", "email": nil, "city": nil})
		rows := []map[string]any{}
		for i, customer := range []any{"a", "b", "c", "gone", nil, "b"} {
			rows = append(rows, map[string]any{"id": fmt.Sprint(i), "customer": customer, "buyer": fmt.Sprint("p", i%2), "amount": fmt.Sprint(i + 1)})
		}
		relInsert(rt, "orders", rows...)
		const lookup = `{"collection":"orders","lookups":[{"as":"c","collection":"customers","localField":"customer"}],`
		out := relCall(rt, "aggregate", lookup+`"groupBy":["c.email"],"orderBy":[{"field":"c.email"}],"metrics":[{"name":"n","op":"count"},{"name":"buyers","op":"count_distinct","field":"buyer"},{"name":"mean","op":"avg","field":"amount"},{"name":"total","op":"sum","field":"amount"}]}`)
		relEqual(t, "metrics", string(marshal(out["rows"])), `[{"buyers":"2","c.email":null,"mean":4,"n":"5","total":"20"},{"buyers":"1","c.email":"a@x","mean":1,"n":"1","total":"1"}]`)
		// A count ordered natively must not page over a split group.
		out = relCall(rt, "aggregate", lookup+`"groupBy":["c.email"],"orderBy":[{"field":"n","direction":"desc"}],"limit":1,"metrics":[{"name":"n","op":"count"}]}`)
		relEqual(t, "top group", string(marshal(out["rows"])), `[{"c.email":null,"n":"5"}]`)
		relEqual(t, "more groups", out["truncated"], true)
		out = relCall(rt, "aggregate", lookup+`"groupBy":["c.city","c.email"],"orderBy":[{"field":"c.city"},{"field":"c.email"}],"metrics":[{"name":"n","op":"count"}]}`)
		relEqual(t, "two fields", string(marshal(out["rows"])), `[{"c.city":null,"c.email":null,"n":"3"},{"c.city":"p","c.email":null,"n":"2"},{"c.city":"p","c.email":"a@x","n":"1"}]`)
	})
}

func TestLookupNullGroupStream(t *testing.T) {
	rt := relOpen(t, "aptevadb")
	relCollection(rt, "customers", "id", "id text,email text")
	relCollection(rt, "orders", "id", "id text,customer text,ref text")
	relInsert(rt, "customers", map[string]any{"id": "a", "email": nil})
	rows := []map[string]any{}
	for i := 0; i < 400; i++ {
		rows = append(rows, map[string]any{"id": fmt.Sprintf("%03d", i), "customer": pick[any](rand.New(rand.NewSource(int64(i))), "a", nil), "ref": fmt.Sprintf("r%03d", i/2)})
	}
	relInsert(rt, "orders", rows...)
	d, release, e := rt.m.acquireDatabase(context.Background(), "p", "d", "", false)
	checkErr(t, e)
	defer release()
	checkErr(t, d.backend.transaction(context.Background(), false, func(tx transaction) error {
		c, e := tx.collection("orders")
		checkErr(t, e)
		r := Request{Collection: "orders", Lookups: []Lookup{{As: "c", Collection: "customers", LocalField: "customer"}}, GroupBy: []string{"ref", "c.email"}, Metrics: []Metric{{"n", "count", "", nil}}, Query: Query{Limit: 1000}}
		checkErr(t, prepareAnalytics(tx, c, &r))
		out, e := validateAggregate(r.analytics.view, &r)
		checkErr(t, e)
		r.analytics.finish(c, r)
		got, e := tx.(*aptevaTx).aggregateStream(c, r, out, nativeAggregatePlan(c, r))
		checkErr(t, e)
		relEqual(t, "streamed groups", len(got), 200)
		return nil
	}))
}

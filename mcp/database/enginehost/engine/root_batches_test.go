package engine

import (
	"context"
	"fmt"
	"sort"
	"testing"
)

// Without an index on the order, paging through a large result must not read the
// collection once per thousand rows, and pages stay exact.
func TestRelatedFindUnindexedOrder(t *testing.T) {
	const parents = 6500
	rows, links := []map[string]any{}, []map[string]any{}
	type parent struct {
		id      string
		n, rank int
	}
	all := []parent{}
	for i := 0; i < parents; i++ {
		p := parent{fmt.Sprintf("%05d", i), i, i * 7919 % 50}
		all = append(all, p)
		rows = append(rows, map[string]any{"id": p.id, "rank": fmt.Sprint(p.rank)})
		if i%3 == 0 {
			links = append(links, map[string]any{"id": p.id, "parent": p.id, "label": fmt.Sprint("l", i%2)})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].rank < all[j].rank })
	order := func(keep func(int) bool) []string {
		ids := []string{}
		for _, p := range all {
			if keep(p.n) {
				ids = append(ids, p.id)
			}
		}
		return ids
	}
	relEach(t, func(t *testing.T, rt relT) {
		relCollection(rt, "parents", "id", "id text,rank integer")
		relCollection(rt, "links", "id", "id text,parent text,label text", "parent")
		for i := 0; i < len(rows); i += 1000 {
			relInsert(rt, "parents", rows[i:min(i+1000, len(rows))]...)
		}
		for i := 0; i < len(links); i += 1000 {
			relInsert(rt, "links", links[i:min(i+1000, len(links))]...)
		}
		for _, tc := range []struct {
			name, match string
			keep        func(int) bool
			finds       int
		}{
			{"all", ``, func(int) bool { return true }, 2},
			{"match", `,"match":{"field":"l.label","op":"eq","value":"l1"}`, func(n int) bool { return n%3 == 0 && n%2 == 1 }, 4},
		} {
			want := order(tc.keep)
			got := []string{}
			cursor := ""
			for page := 0; page < 3; page++ {
				out, audit := audited(rt, "find", `{"collection":"parents","as":"p","select":["id"],"orderBy":[{"field":"rank"}],"limit":600,"count":true`+cursor+`,"relation":{"as":"links","limit":5,"sources":[{"name":"l","joins":[{"as":"l","collection":"links","on":[{"local":"p.id","foreign":"parent"}]}],"select":["l.label"]}]}`+tc.match+`}`)
				relEqual(t, tc.name+" total", out["total"], fmt.Sprint(len(want)))
				if audit.finds > tc.finds {
					t.Errorf("%s: %d root batches", tc.name, audit.finds)
				}
				got = append(got, relStrings(relList(out["records"]), "id")...)
				if out["hasMore"] != true {
					break
				}
				cursor = `,"cursor":"` + out["nextCursor"].(string) + `"`
			}
			relEqual(t, tc.name+" pages", got, want[:min(1800, len(want))])
		}
	})
}

func TestEachRootKeepsBatchWithinMemory(t *testing.T) {
	rt := relOpen(t, "sqlite")
	relCollection(rt, "rows", "id", "id text,rank integer,pad text")
	for i := 0; i < 5000; i += 1000 {
		rows := []map[string]any{}
		for j := i; j < i+1000; j++ {
			rows = append(rows, map[string]any{"id": fmt.Sprintf("%04d", j), "rank": fmt.Sprint(j % 7), "pad": "x"})
		}
		relInsert(rt, "rows", rows...)
	}
	d, release, e := rt.m.acquireDatabase(context.Background(), "p", "d", "", false)
	checkErr(t, e)
	defer release()
	checkErr(t, d.backend.transaction(context.Background(), false, func(tx transaction) error {
		c, e := tx.collection("rows")
		checkErr(t, e)
		// An adapter that cannot hold a larger batch is read a thousand at a time.
		small := &smallTx{transaction: tx}
		n := 0
		e = eachRoot(small, c, nil, nil, []Order{{"rank", "asc"}, {"id", "asc"}}, []string{"id"}, &relBudget{ctx: context.Background()}, func(Record) (bool, error) { n++; return true, nil })
		relEqual(t, "rows", n, 5000)
		relEqual(t, "refused batches", small.refused, 1)
		return e
	}))
}

type smallTx struct {
	transaction
	refused int
}

func (t *smallTx) find(c Collection, q Query, limit int) ([]Record, error) {
	if limit > relBatch {
		t.refused++
		return nil, fail("resource_limit", "too large")
	}
	return t.transaction.find(c, q, limit)
}

// An indexed filter must not make an aggregate read its rows again per batch.
func TestJoinedAggregateReadsRootsOnce(t *testing.T) {
	rt := relOpen(t, "aptevadb")
	relCollection(rt, "calls", "id", "id text,kind text,n integer", "kind")
	for i := 0; i < 5000; i += 1000 {
		rows := []map[string]any{}
		for j := i; j < i+1000; j++ {
			rows = append(rows, map[string]any{"id": fmt.Sprintf("%04d", j), "kind": fmt.Sprint("k", j%2), "n": "1"})
		}
		relInsert(rt, "calls", rows...)
	}
	const where = `"collection":"calls","where":{"field":"kind","op":"eq","value":"k1"}`
	for name, args := range map[string]string{
		"chain":    `{` + where + `,"metrics":[{"name":"n","op":"sum","field":"root.n"}]}`,
		"branches": `{"branches":[{` + where + `,"select":["root.n"]}],"metrics":[{"name":"n","op":"sum","field":"root.n"}]}`,
	} {
		out, audit := audited(rt, "joined_aggregate", args)
		relEqual(t, name, relList(out["rows"])[0]["n"], "2500")
		relEqual(t, name+" batches", audit.finds, 0)
	}
}

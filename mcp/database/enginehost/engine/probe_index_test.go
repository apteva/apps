package engine

import (
	"context"
	"fmt"
	"math/rand"
	"reflect"
	"testing"
)

// auditTx counts batches and the documents scans read.
type auditTx struct {
	transaction
	finds     int
	documents int64
}

func (t *auditTx) find(c Collection, q Query, limit int) ([]Record, error) {
	t.finds++
	return t.transaction.find(c, q, limit)
}
func (t *auditTx) unorderedRoots() bool {
	r, ok := t.transaction.(unorderedRootReader)
	return ok && r.unorderedRoots()
}
func (t *auditTx) scanRecords(c Collection, q Query, fields []string, visit func(Record) bool) error {
	q.examined = &t.documents
	return t.transaction.(recordScanner).scanRecords(c, q, fields, visit)
}

// audited runs one read through an auditTx and returns its decoded result.
func audited(rt relT, op, args string) (map[string]any, *auditTx) {
	rt.t.Helper()
	d, release, e := rt.m.acquireDatabase(context.Background(), "p", "d", "", false)
	checkErr(rt.t, e)
	defer release()
	var r Request
	checkErr(rt.t, decode([]byte(args), &r))
	var out map[string]any
	var audit *auditTx
	checkErr(rt.t, d.backend.transaction(context.Background(), false, func(tx transaction) error {
		audit = &auditTx{transaction: tx}
		v, e := execute(audit, op, r, d.key)
		if e != nil {
			return e
		}
		return decode(marshal(v), &out)
	}))
	return out, audit
}

func TestProbeIndexOptions(t *testing.T) {
	fields := func(names ...string) []Order {
		out := []Order{}
		for _, n := range names {
			out = append(out, Order{n, "asc"})
		}
		return out
	}
	c := Collection{PrimaryKey: []string{"id"}, Indexes: []Index{
		{Name: "centre", Fields: fields("centre")}, {Name: "phone", Fields: fields("phone")},
		{Name: "both", Fields: fields("centre", "phone")}, {Name: "state_phone", Fields: fields("state", "phone")},
		{Name: "code", Fields: fields("centre", "code"), Unique: true}, {Name: "day", Fields: fields("day", "other")},
	}}
	state := &Filter{Field: "state", Op: "eq", Value: "x"}
	for _, tc := range []struct {
		name  string
		on    []string
		where *Filter
		want  []string
	}{
		{"single", []string{"phone"}, nil, []string{"phone"}},
		{"compound covers both", []string{"phone", "centre"}, nil, []string{"both"}},
		{"unique", []string{"phone", "code", "centre"}, nil, []string{"code"}},
		{"primary", []string{"centre", "id"}, nil, []string{"primary"}},
		{"constant extends", []string{"phone"}, state, []string{"state_phone"}},
		{"range does not bind", []string{"phone"}, &Filter{Field: "state", Op: "gt", Value: "x"}, []string{"phone"}},
		{"alternatives of or do not bind", []string{"phone"}, &Filter{Or: []Filter{*state, *state}}, []string{"phone"}},
		{"unrelated ones are measured", []string{"day", "phone"}, nil, []string{"phone", "day"}},
		{"partial", []string{"day"}, nil, []string{"day"}},
		{"none leads", []string{"other"}, nil, nil},
		{"a constant alone does not lead", []string{"state_x"}, state, nil},
	} {
		p := newProbeIndex(c, tc.on, tc.where)
		var got []string
		if p != nil {
			for _, o := range p.options {
				got = append(got, o.name)
			}
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A probe on centre and phone must not read a whole centre because its index is older.
func TestProbesUseSelectiveIndex(t *testing.T) {
	for _, compound := range []bool{true, false} {
		t.Run(fmt.Sprint("compound=", compound), func(t *testing.T) {
			relEach(t, func(t *testing.T, rt relT) {
				relCollection(rt, "roots", "id", "id text,centre text,phone text")
				relCollection(rt, "calls", "id", "id text,centre text,phone text,state text", "centre")
				if compound {
					relCall(rt, "index_create", `{"collection":"calls","index":{"name":"both","fields":[{"field":"centre"},{"field":"phone"}]}}`)
				} else {
					relCall(rt, "index_create", `{"collection":"calls","index":{"name":"by_phone","fields":[{"field":"phone"}]}}`)
				}
				rows := []map[string]any{}
				for i := 0; i < 4000; i++ {
					rows = append(rows, map[string]any{"id": fmt.Sprintf("%04d", i), "centre": fmt.Sprint("c", i%2), "phone": fmt.Sprint("p", i/4), "state": pick(rand.New(rand.NewSource(int64(i))), "x", "y", "z")})
				}
				for i := 0; i < len(rows); i += 1000 {
					relInsert(rt, "calls", rows[i:i+1000]...)
				}
				roots := []map[string]any{}
				for i := 0; i < 100; i++ {
					roots = append(roots, map[string]any{"id": fmt.Sprint(i), "centre": fmt.Sprint("c", i%2), "phone": fmt.Sprint("p", i*3)})
				}
				relInsert(rt, "roots", roots...)
				const state = `{"or":[{"field":"state","op":"eq","value":"x"},{"field":"state","op":"eq","value":"y"}]}`
				want := 0
				for _, r := range roots {
					for _, c := range rows {
						if r["centre"] == c["centre"] && r["phone"] == c["phone"] && c["state"] != "z" {
							want++
						}
					}
				}
				out, audit := audited(rt, "joined_aggregate", `{"collection":"roots","joins":[{"as":"c","collection":"calls","on":[{"local":"root.centre","foreign":"centre"},{"local":"root.phone","foreign":"phone"}],"where":`+state+`}],"metrics":[{"name":"n","op":"count"}]}`)
				relEqual(t, "joined rows", relList(out["rows"])[0]["n"], fmt.Sprint(want))
				if audit.unorderedRoots() && audit.documents > 1000 {
					t.Errorf("read %d documents", audit.documents)
				}
			})
		})
	}
}

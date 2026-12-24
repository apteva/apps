package engine

import (
	"fmt"
	"math/rand"
	"sort"
	"testing"
)

func pick[T any](rng *rand.Rand, values ...T) T { return values[rng.Intn(len(values))] }

func relID(rows []map[string]any, name string) []string {
	out := relStrings(rows, name)
	sort.Strings(out)
	return out
}

// SQLite can turn EXISTS into a join that loses matches when alternatives are
// combined with a != in where.
func TestExistsAlternativesWithNotEqual(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	customers, orders, notes := []map[string]any{}, []map[string]any{}, []map[string]any{}
	for i := 0; i < 80; i++ {
		customers = append(customers, map[string]any{"id": fmt.Sprintf("c%03d", i), "email": pick[any](rng, nil, fmt.Sprintf("e%d", rng.Intn(20))), "tier": pick(rng, "a", "b")})
	}
	for i := 0; i < 220; i++ {
		orders = append(orders, map[string]any{"id": fmt.Sprintf("o%03d", i), "customer": pick[any](rng, nil, fmt.Sprintf("c%03d", rng.Intn(100))), "email": pick[any](rng, nil, fmt.Sprintf("e%d", rng.Intn(20))), "status": pick[any](rng, nil, "paid", "refunded", "refunded", "refunded")})
	}
	for i := 0; i < 90; i++ {
		notes = append(notes, map[string]any{"id": fmt.Sprintf("n%03d", i), "ord": fmt.Sprintf("o%03d", rng.Intn(260)), "status": pick[any](rng, "x", "y", nil), "email": fmt.Sprintf("e%d", rng.Intn(60))})
	}
	keep := func(r map[string]any) bool { return r["status"] != nil && r["status"] != "refunded" }
	link := func(c, o map[string]any) bool {
		return o["customer"] == c["id"] || c["email"] != nil && o["email"] == c["email"]
	}
	noted := func(o map[string]any) bool {
		for _, n := range notes {
			if n["status"] != nil && n["status"] != "x" && (n["ord"] == o["id"] || o["email"] != nil && n["email"] == o["email"]) {
				return true
			}
		}
		return false
	}
	paid := func(c map[string]any, test func(map[string]any) bool) bool {
		for _, o := range orders {
			if link(c, o) && test(o) {
				return true
			}
		}
		return false
	}
	const status = `{"field":"status","op":"ne","value":"refunded"}`
	order := func(kind, where string) string {
		return `{"` + kind + `":{"collection":"orders","anyOf":[{"on":[{"localField":"id","foreignField":"customer"}]},{"on":[{"localField":"email","foreignField":"email"}]}],"where":` + where + `}}`
	}
	note := func(kind string) string {
		return `{"` + kind + `":{"collection":"notes","anyOf":[{"on":[{"localField":"id","foreignField":"ord"}]},{"on":[{"localField":"email","foreignField":"email"}]}],"where":{"field":"status","op":"ne","value":"x"}}}`
	}
	cases := []struct {
		name, where string
		want        func(map[string]any) bool
	}{
		{"exists", order("exists", status), func(c map[string]any) bool { return paid(c, keep) }},
		{"not exists", order("not_exists", status), func(c map[string]any) bool { return !paid(c, keep) }},
		{"in or", `{"or":[{"field":"tier","op":"eq","value":"a"},` + order("exists", status) + `]}`, func(c map[string]any) bool { return c["tier"] == "a" || paid(c, keep) }},
		{"in and", `{"and":[{"field":"tier","op":"ne","value":"a"},` + order("exists", status) + `]}`, func(c map[string]any) bool { return c["tier"] != "a" && paid(c, keep) }},
		{"nested", order("exists", `{"and":[`+status+`,`+note("exists")+`]}`), func(c map[string]any) bool {
			return paid(c, func(o map[string]any) bool { return keep(o) && noted(o) })
		}},
		{"nested not", order("exists", `{"and":[`+status+`,`+note("not_exists")+`]}`), func(c map[string]any) bool {
			return paid(c, func(o map[string]any) bool { return keep(o) && !noted(o) })
		}},
		{"not nested", order("not_exists", `{"or":[`+note("exists")+`,`+status+`]}`), func(c map[string]any) bool {
			return !paid(c, func(o map[string]any) bool { return keep(o) || noted(o) })
		}},
	}
	relEach(t, func(t *testing.T, rt relT) {
		relCollection(rt, "customers", "id", "id text,email text,tier text")
		relCollection(rt, "orders", "id", "id text,customer text,email text,status text", "customer", "email")
		relCollection(rt, "notes", "id", "id text,ord text,status text,email text", "ord", "email")
		relInsert(rt, "customers", customers...)
		relInsert(rt, "orders", orders...)
		relInsert(rt, "notes", notes...)
		for _, tc := range cases {
			want := []string{}
			for _, c := range customers {
				if tc.want(c) {
					want = append(want, c["id"].(string))
				}
			}
			if len(want) == 0 || len(want) == len(customers) {
				t.Fatal(tc.name, "decides nothing")
			}
			got := relCall(rt, "find", `{"collection":"customers","where":`+tc.where+`,"select":["id"],"limit":1000}`)
			relEqual(t, tc.name, relID(relList(got["records"]), "id"), want)
			n := relCall(rt, "count", `{"collection":"customers","where":`+tc.where+`}`)
			relEqual(t, tc.name+" count", n["count"], fmt.Sprint(len(want)))
		}
	})
}

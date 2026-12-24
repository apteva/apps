package engine

import (
	"fmt"
	"math/rand"
	"testing"
)

// Random reads must agree on every adapter. The seed is fixed.
func TestAdaptersAgreeOnRandomReads(t *testing.T) {
	rng := rand.New(rand.NewSource(24))
	customers, orders := []map[string]any{}, []map[string]any{}
	for i := 0; i < 40; i++ {
		customers = append(customers, map[string]any{"id": fmt.Sprintf("c%02d", i), "email": pick[any](rng, nil, fmt.Sprintf("e%d", rng.Intn(12))), "city": pick[any](rng, nil, "p", "q", "Q"), "score": pick[any](rng, nil, 0.1, 0.3, 2, 2.5, -1)})
	}
	for i := 0; i < 300; i++ {
		orders = append(orders, map[string]any{"id": fmt.Sprintf("o%03d", i), "customer": pick[any](rng, nil, "gone", fmt.Sprintf("c%02d", rng.Intn(40)), fmt.Sprintf("c%02d", rng.Intn(40))), "email": pick[any](rng, nil, fmt.Sprintf("e%d", rng.Intn(16))), "status": pick[any](rng, nil, "paid", "refunded", "open"), "amount": fmt.Sprint(rng.Intn(50) - 10), "at": fmt.Sprintf("2026-%02d-%02dT%02d:30:00Z", 1+rng.Intn(12), 1+rng.Intn(28), rng.Intn(24))})
	}
	var rts []relT
	for _, adapter := range []string{"sqlite", "pebble", "aptevadb"} {
		rt := relOpen(t, adapter)
		relCollection(rt, "customers", "id", "id text,email text,city text,score number", "email")
		relCollection(rt, "orders", "id", "id text,customer text,email text,status text,amount integer,at datetime", "customer", "status", "email")
		relCall(rt, "index_create", `{"collection":"orders","index":{"name":"status_customer","fields":[{"field":"status"},{"field":"customer"}]}}`)
		relInsert(rt, "customers", customers...)
		relInsert(rt, "orders", orders...)
		rts = append(rts, rt)
	}
	term := func() string {
		return pick(rng,
			`{"field":"status","op":"`+pick(rng, "eq", "ne")+`","value":"`+pick(rng, "paid", "refunded", "open")+`"}`,
			`{"field":"status","op":"is_null"}`,
			`{"field":"status","op":"in","value":["paid","open"]}`,
			fmt.Sprintf(`{"field":"amount","op":%q,"value":"%d"}`, pick(rng, "gt", "gte", "lt", "lte", "ne"), rng.Intn(50)-10),
			fmt.Sprintf(`{"field":"email","op":"contains_ascii","value":"E%d"}`, rng.Intn(10)))
	}
	filter := func() string {
		if rng.Intn(3) == 0 {
			return term()
		}
		return `{"` + pick(rng, "and", "or") + `":[` + term() + `,` + term() + `]}`
	}
	exists := func() string {
		return `{"` + pick(rng, "exists", "not_exists") + `":{"collection":"orders",` + pick(rng,
			`"on":[{"localField":"id","foreignField":"customer"}]`,
			`"on":[{"localField":"id","foreignField":"customer"},{"localField":"email","foreignField":"email"}]`,
			`"anyOf":[{"on":[{"localField":"id","foreignField":"customer"}]},{"on":[{"localField":"email","foreignField":"email"}]}]`) + `,"where":` + filter() + `}}`
	}
	metrics := `"metrics":[{"name":"n","op":"count"},{"name":"total","op":"sum","field":"%[1]samount"},{"name":"mails","op":"count_distinct","field":"%[1]semail"},{"name":"open","op":"count","where":{"field":"%[1]sstatus","op":"eq","value":"open"}}]`
	join := func() string {
		return `"joins":[{"as":"o","collection":"orders","kind":"` + pick(rng, "inner", "left") + `",` + pick(rng,
			`"on":[{"local":"root.id","foreign":"customer"}]`,
			`"on":[{"local":"root.email","foreign":"email"},{"local":"root.id","foreign":"customer"}]`,
			`"anyOf":[{"on":[{"local":"root.id","foreign":"customer"}]},{"on":[{"local":"root.email","foreign":"email"}]}]`) + `,"where":` + filter() + `}]`
	}
	for i := 0; i < 250; i++ {
		var op, args string
		switch i % 5 {
		case 0:
			op, args = "find", `{"collection":"customers","where":`+exists()+`,"select":["id"],"orderBy":[{"field":"score","direction":"`+pick(rng, "asc", "desc")+`"}],"limit":15,"count":true}`
		case 1:
			group := pick(rng, `["c.city"]`, `["c.city","c.email"]`, `["c.score"]`, `["month","c.city"]`)
			op, args = "aggregate", `{"collection":"orders","where":`+filter()+`,"lookups":[{"as":"c","collection":"customers","localField":"customer"}],"buckets":[{"name":"month","field":"at","unit":"month","timezone":"Europe/Paris"}],"groupBy":`+group+`,"orderBy":[{"field":"n","direction":"desc"}],"limit":`+pick(rng, "2", "100")+`,`+fmt.Sprintf(metrics, "")+`}`
		case 2:
			op, args = "joined_aggregate", `{"collection":"customers",`+join()+`,"groupBy":["root.city"],"orderBy":[{"field":"root.city"}],`+fmt.Sprintf(metrics, "o.")+`}`
		case 3:
			op, args = "joined_page", `{"collection":"customers",`+join()+`,"computed":[{"name":"c","type":"number","expr":{"op":"multiply","args":[{"field":"root.score"},{"const":3}]}}],"orderBy":[{"field":"c"}],"select":["root.id","o.id","c"],"limit":25,"count":true}`
		case 4:
			match := pick(rng, ``, `,"match":{"field":"o.status","op":"ne","value":"refunded"}`)
			op, args = "find", `{"collection":"customers","as":"p","select":["id"],"where":`+pick(rng, exists(), `{"field":"id","op":"gt","value":"c03"}`)+`,"orderBy":[{"field":"city"}],"offset":`+pick(rng, "0", "3")+`,"limit":7,"count":true,"relation":{"as":"r","limit":3,"sources":[{"name":"o","joins":[{"as":"o","collection":"orders","on":[{"local":"p.id","foreign":"customer"}]}],"orderBy":[{"field":"o.amount"}],"select":["o.id","o.status"]}]}`+match+`}`
		}
		var first string
		for k, rt := range rts {
			out := relCall(rt, op, args)
			delete(out, "nextCursor")
			text := string(marshal(out))
			if k == 0 {
				first = text
			} else if text != first {
				t.Fatalf("read %d %s %s\nsqlite   %s\n%s %s", i, op, args, first, []string{"", "pebble  ", "aptevadb"}[k], text)
			}
		}
	}
}

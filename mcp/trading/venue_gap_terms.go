package main

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"
)

// Capture rates by symbol, since the same venue may list multiple fee classes.
// Do not turn missing metadata into zero-cost execution.
func spotTerms(v string, row any) (string, SpotTerms) {
	key := text(row, "symbol")
	var t SpotTerms
	precision := func(k string) float64 {
		n := amount(row, k)
		if text(row, k) == "" || n < 0 || n > 9 || math.Trunc(n) != n {
			return 0
		}
		return math.Pow10(-int(n))
	}
	switch v {
	case "kucoin":
		class := amount(row, "feeCategory")
		if class < 1 || class > 3 || math.Trunc(class) != class {
			return "", t
		}
		t = SpotTerms{10 * class * max(1, amount(row, "takerFeeCoefficient")), amount(row, "baseIncrement")}
	case "bitget":
		t = SpotTerms{1e4 * amount(row, "takerFeeRate"), precision("quantityPrecision")}
	case "gate":
		key = text(row, "id")
		t = SpotTerms{100 * amount(row, "fee"), precision("amount_precision")}
	case "htx":
		t = SpotTerms{20, precision("amount-precision")}
	}
	if key == "" || !finite(t.Taker) || !finite(t.Step) || t.Taker <= 0 || t.Taker > 200 || t.Step < 1e-9 || t.Step > 1e6 {
		return "", SpotTerms{}
	}
	return strings.ToUpper(key), t
}

type termsTable struct {
	At   time.Time
	Rows map[string]SpotTerms
}

func (f *wideFeeds) gapTerms(keys []string) map[string]SpotTerms {
	paths := map[string]string{"kucoin": "/api/v2/symbols", "bitget": "/api/v2/spot/public/symbols", "gate": "/api/v4/spot/currency_pairs", "htx": "/v1/common/symbols"}
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	tables := map[string]termsTable{}
	out := map[string]SpotTerms{}
	for _, k := range keys {
		m, ok := f.find(k)
		v := m.Venue
		if !ok || m.Kind != "spot" || paths[v] == "" {
			continue
		}
		if _, ok := tables[v]; !ok {
			tables[v], _ = memo(f, "paper-gap-terms-"+v, 15*time.Minute, func() (termsTable, error) {
				data, err := f.pull(ctx, v, paths[v], nil)
				if err != nil {
					return termsTable{}, err
				}
				rows := list(data, "data")
				if v == "gate" {
					rows = list(data)
				}
				table := termsTable{time.Now(), map[string]SpotTerms{}}
				for _, row := range rows {
					if symbol, t := spotTerms(v, row); symbol != "" {
						table.Rows[symbol] = t
					}
				}
				if len(table.Rows) == 0 {
					return termsTable{}, errors.New("no spot rates")
				}
				return table, nil
			})
		}
		if t, ok := tables[v].Rows[strings.ToUpper(m.Symbol)]; ok && time.Since(tables[v].At) < time.Hour {
			out[k] = t
		}
	}
	return out
}

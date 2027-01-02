package main

import (
	"encoding/json"
	"math"
	"testing"
)

func TestSymbolExecutionFees(t *testing.T) {
	for _, x := range []struct {
		v, raw     string
		rate, step float64
	}{
		{"kucoin", `{"symbol":"A-USDT","feeCategory":3,"baseIncrement":"0.1"}`, 30, .1},
		{"bitget", `{"symbol":"AUSDT","takerFeeRate":"0.002","quantityPrecision":"3"}`, 20, .001},
		{"gate", `{"id":"A_USDT","fee":"0.2","amount_precision":1}`, 20, .1},
		{"htx", `{"symbol":"ausdt","amount-precision":4}`, 20, .0001},
	} {
		var row any
		if err := json.Unmarshal([]byte(x.raw), &row); err != nil {
			t.Fatal(err)
		}
		k, v := spotTerms(x.v, row)
		if k == "" || math.Abs(v.Taker-x.rate) > 1e-9 || v.Step != x.step {
			t.Fatal(x.v, k, v)
		}
	}
	if k, _ := spotTerms("kucoin", map[string]any{"symbol": "A"}); k != "" {
		t.Fatal("missing fees")
	}
}
func TestDepthConsumptionSurvivesSerialization(t *testing.T) {
	for _, model := range []string{"standard", "conservative"} {
		b := VenueBook{Spec: VenueSpec{Execution: model}}
		raw := []VenueLevel{{.0041, 2445}, {.00409, 162.1}, {.00233, 14764}}
		q := 2607.1
		if model == "conservative" {
			q *= .5
		}
		b.consume("kat/-1", b.available("kat", -1, raw), q)
		data, _ := json.Marshal(b)
		var restored VenueBook
		if err := json.Unmarshal(data, &restored); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 7; i++ {
			levels := restored.available("kat", -1, raw)
			if len(levels) != 1 || levels[0][0] != .00233 {
				t.Fatal(model, levels)
			}
		}
		raw[0][1] += 100
		levels := restored.available("kat", -1, raw)
		want := 100.
		if model == "conservative" {
			want = 50
		}
		if levels[0][1] != want {
			t.Fatal(levels)
		}
		if len(restored.available("other", -1, raw)) != 3 || len(restored.available("kat", 1, raw)) != 3 {
			t.Fatal("cross-market leakage")
		}
	}
}

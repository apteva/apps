package main

import (
	"os"
	"testing"
	"time"
)

func TestWeeklyScore(t *testing.T) {
	var c blendChart
	p, vol := make([]float64, 131), make([]float64, 131)
	for i := range p {
		c.Timestamp = append(c.Timestamp, int64(i)*86400)
		p[i] = 100
		vol[i] = 2e5
	}
	days := append([]int64{}, c.Timestamp...)
	c.Indicators.Quote = append(c.Indicators.Quote, struct{ Close, Volume []float64 }{p, vol})
	c.Indicators.Adjclose = append(c.Indicators.Adjclose, struct{ Adjclose []float64 }{p})
	check := func(want bool) {
		t.Helper()
		_, ok, e := breakoutScore(c, days)
		if e != nil || ok != want {
			t.Fatalf("expected %v got %v %v", want, ok, e)
		}
	}
	check(false)
	p[126] = 101
	check(true)
	p[125] = 101
	check(false)
	p[130] = 102
	check(true)
	p[58] = 200
	check(false)
	p[58] = 100
	for i := 115; i < 131; i++ {
		vol[i] = 1
	}
	check(false)
}
func TestWeeklyHoldings(t *testing.T) {
	path := os.Getenv("IWV_FIXTURE")
	if path == "" {
		t.Skip()
	}
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	list, asof, e := iwvMembers(f, time.Date(2026, 12, 28, 21, 0, 0, 0, time.UTC))
	if e != nil || len(list) != 2569 || asof != "2026-12-28" {
		t.Fatal(len(list), asof, e)
	}
}

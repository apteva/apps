package main

import (
	"os"
	"testing"
	"time"
)

func TestBlendPublic(t *testing.T) {
	if os.Getenv("TEST_BLEND_PUBLIC") != "yes" {
		t.Skip()
	}
	v, e := blendScan(blendClose(time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)))
	t.Log(v, e)
	if e != nil || v.Leader != "OKTA" || v.Eligible != 274 {
		t.Fail()
	}
}
func TestBlendDataFilters(t *testing.T) {
	var c blendChart
	c.Timestamp = make([]int64, 253)
	p := make([]float64, 253)
	vol := make([]float64, 253)
	for i := range p {
		c.Timestamp[i] = int64(i) * 86400
		p[i] = 100 + float64(i)
		vol[i] = 1e6
	}
	c.Indicators.Quote = append(c.Indicators.Quote, struct{ Close, Volume []float64 }{p, vol})
	c.Indicators.Adjclose = append(c.Indicators.Adjclose, struct{ Adjclose []float64 }{p})
	if v, ok, err := blendScore(c, c.Timestamp); err != nil || !ok || v < 1 {
		t.Fatal(v, ok, err)
	}
	for i := range vol {
		vol[i] = 1
	}
	if _, ok, _ := blendScore(c, c.Timestamp); ok {
		t.Fatal("illiquid stock")
	}
	if _, _, err := blendScore(c, c.Timestamp[:252]); err == nil {
		t.Fatal("bad calendar")
	}
}

func TestBlendQuoteWindow(t *testing.T) {
	now := time.Date(2027, 1, 4, 20, 45, 0, 0, time.UTC)
	if !blendQuoteWindow(now, blendClose(now)) {
		t.Fatal("missing pre-rotation quote")
	}
	for _, other := range []time.Time{now.Add(-time.Hour), now.Add(time.Hour), now.AddDate(0, 0, 1), now.AddDate(0, 0, -1)} {
		if blendQuoteWindow(other, blendClose(other)) {
			t.Fatal("unexpected quote", other)
		}
	}
}

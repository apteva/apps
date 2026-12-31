package ruleengine

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func TestStaticReviewAndSpotFees(t *testing.T) {
	s := demoHedge()
	fee := 10.
	s.Policy = "static"
	s.Gross = .6
	s.Band = 1000
	s.SpotFee = &fee
	s.Fee = 6
	s.Slip = 4
	s.Review = &staticReview{84, .8}
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 1, 1, 16, 0, 0, 0, time.UTC)
	b := newHedge("paper", s, start)
	b.Mode = "forward"
	var fs []hedgeFrame
	for i := 1 - s.window(); i <= 505; i++ {
		price := 50000.
		if i >= 9 {
			price = 70000
		}
		if i >= 30 {
			price = 60000
		}
		f := sampleHedge(start.Add(time.Duration(i)*hedgeInterval), price)
		f.Funding = nil
		fs = append(fs, f)
		if i < 0 {
			continue
		}
		events, err := b.advance(fs[len(fs)-s.window():], f.At)
		if err != nil || len(events) != 1 {
			t.Fatal(i, err)
		}
		if (b.Pending != nil) != (i == 0 || i == 9 || i == 504) {
			t.Fatal("unexpected decision", i)
		}
		if (len(events[0].Fills) == 2) != (i == 1 || i == 10 || i == 505) {
			t.Fatal("unexpected fills", i)
		}
		if i == 1 && (math.Abs(b.Fees-4.8) > 1e-8 || math.Abs(b.Slippage-2.4) > 1e-8) {
			t.Fatal(b.Fees, b.Slippage)
		}
		if i == 9 {
			data, err := json.Marshal(b)
			if err != nil {
				t.Fatal(err)
			}
			b = &hedgeBook{}
			if err = json.Unmarshal(data, b); err != nil {
				t.Fatal(err)
			}
		}
	}
	if b.Rejections != 0 || b.Fills != 6 {
		t.Fatal(b.Rejections, b.Fills)
	}
}
func TestInvalidStaticReview(t *testing.T) {
	for _, r := range []staticReview{{0, .8}, {366, .8}, {84, .6}, {84, 2.1}} {
		s := demoHedge()
		s.Policy = "static"
		s.Gross = .6
		s.Review = &r
		if s.validate() == nil {
			t.Fatal(r)
		}
	}
	s := demoHedge()
	s.Review = &staticReview{84, 1.1}
	if s.validate() == nil {
		t.Fatal("funding policy accepted a fixed review")
	}
	s.Review = nil
	fee := -1.
	s.SpotFee = &fee
	if s.validate() == nil {
		t.Fatal("negative spot fee")
	}
}

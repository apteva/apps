package main

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

func rankSpec(n int) hedgeSpec {
	s := hedgeSpec{Capital: 10000, Gross: 1, Policy: "rank", Days: 14, Cross: &crossConfig{Long: 1, Short: 1, Funding: -1, Volume: 1e7}}
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("ASSET%dUSDT", i)
		s.Groups = append(s.Groups, hedgeGroup{name, 1e-6, false, []hedgeLeg{{name, "perp", 1, 1}}})
	}
	return s
}
func TestRankPublic(t *testing.T) {
	if os.Getenv("TEST_RANK_PUBLIC") != "1" {
		t.Skip("requires public Binance data")
	}
	s := rankSpec(3)
	for i, name := range []string{"BTCUSDT", "ETHUSDT", "SXPUSDT"} {
		s.Groups[i].Legs[0].Symbol = name
	}
	if err := s.validateExecution(); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	fs, e := publicHedgeFeed().load(context.Background(), s, start.Add(hedgeInterval), start.Add(30*24*time.Hour))
	if e != nil {
		t.Fatal(e)
	}
	if len(fs) != 180 || len(fs[0].Marks) != 3 || fs[0].Quote["perp:SXPUSDT"] <= 0 {
		t.Fatal(fs[0])
	}
}

func TestRankListingCoverage(t *testing.T) {
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	fs := make([]hedgeFrame, 8)
	for i := range fs {
		fs[i].At = start.Add(time.Duration(i+1) * hedgeInterval)
	}
	l := hedgeLeg{"AAAUSDT", "perp", 1, 1}
	for _, tc := range []struct{ hour, want int }{{12, 3}, {4, 1}, {-3, 0}} {
		row := publicRate{l.Symbol, start.Add(time.Duration(tc.hour) * time.Hour).UnixMilli(), ".0001", "1"}
		i, e := firstCoveredBar(l, fs, []publicRate{row})
		if e != nil || i != tc.want {
			t.Fatal(tc, i, e)
		}
	}
}

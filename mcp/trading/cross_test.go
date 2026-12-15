package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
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
func TestRankCapacity(t *testing.T) {
	for _, n := range []int{1, 2, 93, 100, 101} {
		s := rankSpec(n)
		if (s.validate() == nil) != (n >= 2 && n <= 100) {
			t.Fatal(n)
		}
	}
	s := rankSpec(2)
	s.Groups[1].Legs[0].Symbol = s.Groups[0].Name
	if s.validate() == nil {
		t.Fatal("duplicate market")
	}
	s = rankSpec(2)
	s.Cross.Delay = -1
	if s.validate() == nil {
		t.Fatal("noncausal fill")
	}
	s = rankSpec(2)
	s.Cross.Momentum = 0
	s.Cross.Funding = 0
	if s.validate() == nil {
		t.Fatal("empty scoring rule")
	}
}
func TestRankDailyAndStale(t *testing.T) {
	s := rankSpec(4)
	s.Cross.Delay = 2
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	var frames []hedgeFrame
	key := func(i int) string { return s.Groups[i].Legs[0].key() }
	for i := 1 - s.window(); i <= 4; i++ {
		at := start.Add(time.Duration(i) * hedgeInterval)
		f := hedgeFrame{At: at, Quote: map[string]float64{}, Marks: map[string]float64{}, Funding: map[string][]hedgeRate{}}
		for j := 0; j < 4; j++ {
			k := key(j)
			f.Marks[k] = 10
			f.Quote[k] = 2e6
			if j == 3 {
				f.Quote[k] = 1
			}
			if i%2 == 0 {
				f.Funding[k] = []hedgeRate{{at, float64(j-1) * .001, 10, false}}
			}
		}
		if i == 2 {
			f.Marks[key(0)] = 20
		}
		if i == 3 {
			delete(f.Marks, key(2))
		}
		frames = append(frames, f)
	}
	b := newHedge("rank", s, start)
	b.Mode = "history"
	b.End = frames[len(frames)-1].At
	events, err := b.advance(frames[:s.window()+2], start)
	if err != nil || len(events[0].Fills) != 0 || len(events[1].Fills) != 0 || b.Qty[key(0)] != 250 || b.Qty[key(2)] != -500 || len(b.Qty) != 2 || b.Funding != 0 {
		t.Fatal(err, b)
	}
	raw, _ := json.Marshal(b)
	var forward hedgeBook
	if err = json.Unmarshal(raw, &forward); err != nil {
		t.Fatal(err)
	}
	forward.Mode = "forward"
	if _, err = forward.advance(frames[3:], start.Add(3*hedgeInterval)); err == nil || forward.Equity != 10000 {
		t.Fatal("missing forward price")
	}
	if _, err = b.advance(frames[3:], start.Add(3*hedgeInterval)); err != nil || b.Forced != 1 || b.Penalty != 500 || b.Trades != 2 || b.Funding != 2.5 || b.Status != "completed" {
		t.Fatal(err, b)
	}
}
func TestRankTieTrendVol(t *testing.T) {
	s := rankSpec(4)
	s.Cross.Long = 2
	s.Cross.Short = 2
	s.Cross.Trend = true
	s.Cross.Threshold = 5
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	b := newHedge("test", s, time.Now())
	xs := []crossAsset{{key: "a", weight: 1, momentum: 1}, {key: "b", weight: 3, momentum: -1}, {key: "c", weight: 1, momentum: -1}, {key: "d", weight: 1, carry: .001, momentum: -1}}
	b.rank(xs, &hedgeEvent{})
	if len(b.Weights) != 2 || math.Abs(b.Weights["a"]-.125) > 1e-9 || b.Weights["d"] != -.25 {
		t.Fatal(b.Weights)
	}
}
func TestRankPublic(t *testing.T) {
	if os.Getenv("TEST_RANK_PUBLIC") != "1" {
		t.Skip("requires public Binance data")
	}
	s := rankSpec(3)
	for i, name := range []string{"BTCUSDT", "ETHUSDT", "SXPUSDT"} {
		s.Groups[i].Legs[0].Symbol = name
	}
	if err := s.validate(); err != nil {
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

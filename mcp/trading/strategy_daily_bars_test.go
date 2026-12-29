package main

import (
	"encoding/json"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func TestAlpacaDailyStrategyWindow(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	// Friday is New Year's Day. On Monday a partial candle may already exist.
	now := time.Date(2027, 1, 4, 10, 5, 0, 0, loc)
	for _, tc := range []struct {
		limit int
		stale bool
	}{{67, false}, {256, false}, {67, true}} {
		p := newLiveProvider()
		p.now = func() time.Time { return now }
		client := &hardeningPlatform{connections: []sdk.PlatformConnection{{ID: 7, Status: "active"}}}
		client.execute = func(_ int64, tool string, args map[string]any) (*sdk.ExecuteResult, error) {
			if tool != "stock_bars" || args["sort"] != "asc" || args["adjustment"] != "all" {
				t.Fatalf("expected ascending adjusted daily bars")
			}
			start, err := time.Parse(time.RFC3339, args["start"].(string))
			if err != nil {
				t.Fatal(err)
			}
			bars := []map[string]any{}
			for d := start.In(loc); !d.After(now) && len(bars) < args["limit"].(int); d = d.AddDate(0, 0, 1) {
				if !usEquitySessionAt(d).OpenDay || tc.stale && d.Format("2006-01-02") == "2026-12-31" {
					continue
				}
				at := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc)
				if at.Before(start) {
					continue
				}
				bars = append(bars, map[string]any{"t": at.UTC().Format(time.RFC3339), "o": 1, "h": 2, "l": 1, "c": 2, "v": 100})
			}
			raw, _ := json.Marshal(map[string]any{"bars": map[string]any{"NVDA": bars}})
			return &sdk.ExecuteResult{Success: true, Status: 200, Data: raw}, nil
		}
		p.equity = newAlpacaMarketData(client, nil, "auto")
		bars, err := p.StrategyBars("NVDA", "1d", tc.limit)
		if tc.stale {
			if err == nil {
				t.Error("accepted a stale previous session")
			}
			continue
		}
		if err != nil || len(bars) != tc.limit {
			t.Fatalf("returned %d bars, err %v", len(bars), err)
		}
		if got := time.Unix(bars[len(bars)-1].T, 0).In(loc).Format("2006-01-02"); got != "2026-12-31" {
			t.Errorf("limit %d got %s, expected Dec 31", tc.limit, got)
		}
	}
}

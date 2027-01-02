package main

import (
	"context"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// Optional public data for the depth-limited paper scanner. Only request
// symbols resolved from Trading's own directory, never a caller-provided URL.
func (f *wideFeeds) hourTurnover(keys []string, now time.Time) map[string]float64 {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	end := now.UTC().Truncate(5 * time.Minute).Unix()
	out := map[string]float64{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, key := range keys {
		m, ok := f.find(key)
		if !ok || m.Kind != "spot" || m.Quote != "USDT" || (m.Venue != "kucoin" && m.Venue != "bitget") {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			q := url.Values{"symbol": {m.Symbol}}
			path := "/api/v1/market/candles"
			if m.Venue == "kucoin" {
				q.Set("type", "5min")
				q.Set("startAt", strconv.FormatInt(end-3600, 10))
				q.Set("endAt", strconv.FormatInt(end-1, 10))
			} else {
				path = "/api/v2/spot/market/history-candles"
				q.Set("granularity", "5min")
				q.Set("limit", "14")
				q.Set("endTime", strconv.FormatInt(end*1000, 10))
			}
			data, err := f.pull(ctx, m.Venue, path, q)
			if err != nil {
				return
			}
			if total := completedTurnover(list(data, "data"), end); total > 0 {
				mu.Lock()
				out[key] = total
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return out
}
func completedTurnover(rows []any, end int64) float64 {
	total := 0.
	seen := map[int64]bool{}
	for _, r := range rows {
		ts := int64(amount(r, 0))
		if ts > 1e12 {
			ts /= 1000
		}
		if ts < end-3600 || ts >= end || ts%300 != 0 || seen[ts] {
			continue
		}
		seen[ts] = true
		// Both APIs put quote-currency turnover at position six.
		if n := amount(r, 6); n > 0 {
			total += n
		}
	}
	if !finite(total) {
		return 0
	}
	return total
}

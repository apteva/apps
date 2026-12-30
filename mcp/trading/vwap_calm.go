package main

import (
	"errors"
	"math"
	"time"
)

const vwCalmBook = "US VWAP Staged SPY Vol <20% — Paper"

// Use exactly 21 prior adjusted closes. A stale or incomplete feed is retried,
// not treated as either a qualifying signal or a completed no-trade day.
func vwSPYVol(open time.Time, bars []alpacaWireBar) (float64, string, error) {
	dates := make([]string, 0, 21)
	for i := 1; i <= 45 && len(dates) < 21; i++ {
		session := usEquitySessionAt(open.AddDate(0, 0, -i))
		// NYSE special closure for the national day of mourning.
		if session.OpenDay && session.Open.Format(time.DateOnly) != "2025-01-09" {
			dates = append(dates, session.Open.Format(time.DateOnly))
		}
	}
	if len(dates) != 21 {
		return 0, "", errors.New("missing SPY calendar")
	}
	closes := make(map[string]float64)
	for _, bar := range bars {
		at, err := time.Parse(time.RFC3339Nano, bar.Time)
		if err != nil {
			return 0, "", errors.New("invalid SPY date")
		}
		date := at.In(open.Location()).Format(time.DateOnly)
		if date >= open.Format(time.DateOnly) || date < dates[20] {
			continue
		}
		if _, ok := closes[date]; ok || bar.Close <= 0 || math.IsNaN(bar.Close) || math.IsInf(bar.Close, 0) {
			return 0, "", errors.New("invalid SPY close")
		}
		closes[date] = bar.Close
	}
	mean, m2 := 0., 0.
	for i := 20; i > 0; i-- {
		if closes[dates[i]] <= 0 || closes[dates[i-1]] <= 0 {
			return 0, "", errors.New("missing prior SPY close")
		}
		r := closes[dates[i-1]]/closes[dates[i]] - 1
		delta := r - mean
		mean += delta / float64(21-i)
		m2 += delta * (r - mean)
	}
	return math.Sqrt(252 * m2 / 19), dates[0], nil
}
func (s *vwSource) vwGate(d usEquitySession) (*vwRun, error) {
	s.progress("checking prior SPY volatility")
	midnight := time.Date(d.Open.Year(), d.Open.Month(), d.Open.Day(), 0, 0, 0, 0, d.Open.Location())
	args := map[string]any{"symbols": "SPY", "timeframe": "1Day", "feed": "sip", "limit": 100, "sort": "asc", "adjustment": "all", "start": midnight.AddDate(0, 0, -45).UTC().Format(time.RFC3339), "end": midnight.Add(-time.Second).UTC().Format(time.RFC3339)}
	var z alpacaBarsEnvelope
	if err := s.query("stock_bars", args, &z); err != nil {
		return nil, err
	}
	if z.NextPageToken != "" {
		return nil, errors.New("incomplete SPY page")
	}
	vol, asof, err := vwSPYVol(d.Open, z.Bars["SPY"])
	if err != nil {
		return nil, err
	}
	r := &vwRun{Date: d.Open.Format(time.DateOnly), Status: "ready", Staged: true, Calm: true, SPYVol20: vol, SPYAsOf: asof}
	if vol >= .20 {
		r.Reason = "prior SPY volatility at or above 20%"
	}
	return r, nil
}

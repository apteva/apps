package main

import (
	"errors"
	"time"

	arb "github.com/apteva/apps/mcp/strategies/internal/venuearb"
)

type autoAccount uint8

const (
	mixedAuto autoAccount = iota
	usdGap
	euroGap
	depthGap
	standardGap
	conservativeGap
)

func (a autoAccount) prefix() string {
	switch a {
	case standardGap:
		return "auto-std1k-"
	case conservativeGap:
		return "auto-con1k-"
	case depthGap:
		return "auto-deep1k-"
	case euroGap:
		return "auto-eur1k-"
	case usdGap:
		return gapBookPrefix
	default:
		return autoPrefix
	}
}

// Keep the original absolute USD floor even though the euro test sizes down.
func (s *autoState) gapFloor(bp float64) float64 {
	size := s.Config.Notional
	if s.account == euroGap {
		size = 1000
	}
	return bp / 1e4 * size
}

const (
	euroCapital = 1000.0
	euroTarget  = 200.0
	euroPeriod  = 30 * 24 * time.Hour
)

func euroConfig(usd float64) autoConfig {
	return autoConfig{Notional: euroCapital * usd / (3 * autoSpare), MaxGaps: 3, Horizon: wideHours, MinNet: 20, Minutes: 10}
}

// USD is the execution currency. Freeze the conversion at inception so the
// benchmark measures strategy P&L without any currency gains or losses.
type euroLedger struct {
	USD     float64                  `json:"usd_per_eur"`
	QuoteAt time.Time                `json:"quote_at"`
	Periods map[int]euroPeriodResult `json:"periods"`
}
type euroPeriodResult struct {
	Closed int     `json:"closed"`
	Wins   int     `json:"wins"`
	Net    float64 `json:"net_eur"`
	Costs  float64 `json:"costs_eur"`
}

func validEuroRate(usd float64) bool { return finite(usd) && usd >= 0.5 && usd <= 2 }
func newEuroLedger(r arb.VenueRate, now time.Time) (*euroLedger, error) {
	if !validEuroRate(r.USD) || r.At.After(now) || now.Sub(r.At) > wideFresh {
		return nil, errors.New("fresh EUR/USD quote required for the EUR 1000 paper test")
	}
	return &euroLedger{USD: r.USD, QuoteAt: r.At, Periods: make(map[int]euroPeriodResult)}, nil
}

// Book each result exactly once at closure. The trade history is truncated,
// so monthly totals must be preserved independently of that history.
func (e *euroLedger) post(since time.Time, t autoTrade) {
	id := int(t.Ended.Sub(since) / euroPeriod)
	p := e.Periods[id]
	p.Closed++
	if t.Profit > 0 {
		p.Wins++
	}
	p.Net += t.Profit / e.USD // profit already reflects execution and both transfers
	p.Costs += t.Costs / e.USD
	e.Periods[id] = p
}
func (s *autoState) euroReport(now time.Time) map[string]any {
	e := s.Euro
	id := max(0, int(now.Sub(s.Since)/euroPeriod))
	start := s.Since.Add(time.Duration(id) * euroPeriod)
	p := e.Periods[id]
	out := map[string]any{
		"capital_eur": euroCapital, "target_eur": euroTarget, "usd_per_eur": e.USD, "quote_at": e.QuoteAt,
		"equity_eur": euroCapital + s.profit()/e.USD, "realized_eur": s.Banked / e.USD,
		"open_eur": (s.profit() - s.Banked) / e.USD,
		"period":   id + 1, "start": start, "end": start.Add(euroPeriod), "current": p,
		"remaining_eur": max(0, euroTarget-p.Net), "stress_25_eur": p.Net - .25*p.Costs,
	}
	if id > 0 {
		out["previous"] = e.Periods[id-1]
	}
	return out
}

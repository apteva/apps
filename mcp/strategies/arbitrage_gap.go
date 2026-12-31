package main

import (
	arb "github.com/apteva/apps/mcp/strategies/internal/venuearb"
	"time"
)

const gapBookPrefix = "auto-gap-only-"

// Count comparable route observations once per fresh scan, including when
// the account is full. Repeated observations of a route are not new trades.
type gapDiagnostics struct {
	Last       time.Time `json:"last"`
	Sweeps     int       `json:"sweeps"`
	Checked    int       `json:"checked"`
	Qualified  int       `json:"qualified"`
	Earlier    int       `json:"earlier"`
	LowerFloor int       `json:"lower_floor"`
	Occupied   int       `json:"occupied"`
	Resting    int       `json:"resting"`
	Full       int       `json:"full"`
	Attempts   int       `json:"attempts"`
	Unfilled   int       `json:"unfilled"`
}

func (s *autoState) gapStats() *gapDiagnostics {
	if s.Diagnostics == nil {
		s.Diagnostics = &gapDiagnostics{}
	}
	return s.Diagnostics
}
func (s *autoState) measureGaps(st *wideState, ops []arb.WideOpportunity, now time.Time, coins map[string]bool) {
	d := s.gapStats()
	if !st.Sweep.After(d.Last) {
		return
	}
	d.Last = st.Sweep
	d.Sweeps++
	c := s.Config
	for _, o := range ops {
		if o.Type != "gap" || o.Grade != "good" || len(o.Local) > 0 || o.Since.IsZero() {
			continue
		}
		a, b := arb.BookKey(st.Checks[o.A].Market), arb.BookKey(st.Checks[o.B].Market)
		if a == "" || b == "" {
			continue
		}
		if _, err := gapSpec(o, a, b, st, c); err != nil {
			continue
		}
		d.Checked++
		age := now.Sub(o.Since).Minutes()
		meets := func(bp float64) bool { return o.Net >= bp && o.NetUSD >= bp/1e4*c.Notional }
		if age < c.Minutes {
			if age >= c.Minutes/2 && meets(c.MinNet) {
				d.Earlier++
			}
			continue
		}
		if !meets(c.MinNet) {
			if meets(c.MinNet / 2) {
				d.LowerFloor++
			}
			continue
		}
		d.Qualified++
		switch {
		case coins[o.Coin]:
			d.Occupied++
		case s.Rest[a+"|"+b].After(now):
			d.Resting++
		case len(s.Trades) >= c.MaxGaps:
			d.Full++
		}
	}
}

// No automatic cash top-up after losses. Reserve the actual simulated
// principal for open moves and never lend unrealized gains to another slot.
func (s *autoState) canFundGap(notional float64) bool {
	free := s.Config.capital() + s.Banked
	for _, t := range s.Trades {
		free -= t.Reserved
	}
	return notional*autoSpare <= free+1e-8
}

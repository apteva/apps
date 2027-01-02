package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
	arb "github.com/apteva/apps/mcp/strategies/internal/venuearb"

	sdk "github.com/apteva/app-sdk"
)

// The worker judges at these terms. Readers may ask for others: the stored
// order books are priced again on every read.
const (
	wideNotional = 1000.0
	wideHours    = 7 * 24.0
	widePairs    = 240 // new pairs per pass, at most two markets each
	wideMarkets  = 360
	wideSwaps    = 16 // on-chain quotes take four slow requests each
	wideKeep     = 30 * time.Minute
	wideRest     = 15 * time.Minute // before a failed pair is tried again
	wideFresh    = 5 * time.Minute  // older order books cannot pass
	wideTogether = 2 * time.Minute  // both sides must be read this close
)

type wideEntry struct {
	Pair  arb.WidePair `json:"pair"`
	At    time.Time    `json:"at"`
	Since time.Time    `json:"since,omitzero"`
	Read  time.Time    `json:"read,omitzero"` // when both order books last answered
	Good  bool         `json:"good"`          // profitable and not blocked at the default terms
}
type wideState struct {
	ScanAt       time.Time                `json:"scan_at"` // local scan start, distinct from upstream sweep timestamp
	Terms        map[string]arb.SpotTerms `json:"terms,omitempty"`
	DepthMarkets []arb.WideMarket         `json:"depth_markets,omitempty"`
	Marks        tokenMarks               `json:"marks"`
	Sweep        time.Time                `json:"sweep"` // last sweep handled
	Entries      map[string]wideEntry     `json:"entries"`
	Checks       map[string]arb.WideCheck `json:"checks"`
	Rates        map[string]arb.VenueRate `json:"rates"`
	Tried        int                      `json:"tried"`
}

func readWideState(db *sql.DB, pid string) (*wideState, error) {
	s := &wideState{Entries: map[string]wideEntry{}, Checks: map[string]arb.WideCheck{}}
	var blob []byte
	err := db.QueryRow("SELECT data FROM arbitrage_wide WHERE project=?", pid).Scan(&blob)
	if errors.Is(err, sql.ErrNoRows) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	return s, rules.OpenPacket(blob, s, 64<<20)
}

var wideRunning sync.Mutex

func arbitrageWideTick(ctx context.Context, app *sdk.AppCtx) error {
	if sdk.CurrentEnvironmentID() != "" {
		return nil
	}
	pid, err := resolveProjectFromArgs(nil)
	if err != nil {
		return nil
	}
	if !wideRunning.TryLock() { // a check can outlast the schedule
		return nil
	}
	defer wideRunning.Unlock()
	return scanWide(ctx, app.AppDB(), pid, func(args map[string]any, out any) error {
		args["_project_id"] = pid
		return callTrading(app, "venue_sync", args, out)
	}, time.Now().UTC())
}

func scanWide(_ context.Context, db *sql.DB, pid string, rpc paperRPC, now time.Time) error {
	var head struct {
		Enabled bool      `json:"enabled"`
		At      time.Time `json:"at"`
	}
	if err := rpc(map[string]any{"action": "coverage"}, &head); err != nil {
		return err
	}
	st, err := readWideState(db, pid)
	if err != nil {
		return err
	}
	if !head.Enabled || head.At.IsZero() || !head.At.After(st.Sweep) {
		return nil
	}
	var wire struct {
		Terms map[string]arb.SpotTerms `json:"terms"`
		Data  []byte                   `json:"data"`
	}
	if err := rpc(map[string]any{"action": "wide"}, &wire); err != nil {
		return err
	}
	var sweep arb.WideSweep
	if err := rules.OpenPacket(wire.Data, &sweep, 64<<20); err != nil {
		return err
	}
	st.DepthMarkets, st.Marks = depthMarkets(sweep.Markets)
	fees := venueFees(nil)
	for k, e := range st.Entries {
		if now.Sub(e.At) > wideKeep {
			delete(st.Entries, k)
		}
	}
	// First everything that was profitable last time, then new pairs.
	keys, pairs, swaps := map[string]bool{}, []arb.WidePair{}, 0
	want := func(p arb.WidePair) {
		n, s := 0, 0
		for _, k := range []string{p.A, p.B} {
			if !keys[k] {
				n++
				if strings.HasPrefix(k, "dex-") {
					s++
				}
			}
		}
		if len(keys)+n <= wideMarkets && (s == 0 || swaps+s <= wideSwaps) {
			swaps += s
			keys[p.A], keys[p.B] = true, true
			pairs = append(pairs, p)
		}
	}
	old := []wideEntry{}
	for _, e := range st.Entries {
		if e.Good {
			old = append(old, e)
		}
	}
	sort.Slice(old, func(i, j int) bool {
		return old[i].At.Before(old[j].At) || old[i].At.Equal(old[j].At) && old[i].Pair.Key() < old[j].Pair.Key()
	})
	for i, e := range old {
		if i < widePairs { // leave space for new pairs
			want(e.Pair)
		}
	}
	for _, p := range arb.Candidates(&sweep, fees, wideHours, func(p arb.WidePair) bool {
		e, ok := st.Entries[p.Key()]
		return ok && (e.Good || now.Sub(e.At) < wideRest)
	}, widePairs) {
		want(p)
	}
	if len(pairs) > 0 {
		list := make([]string, 0, len(keys))
		for k := range keys {
			list = append(list, k)
		}
		sort.Strings(list)
		wire.Data = nil
		if err := rpc(map[string]any{"action": "wide_check", "spot_terms": true, "keys": list}, &wire); err != nil {
			return err
		}
		var checks map[string]arb.WideCheck
		if err := rules.OpenPacket(wire.Data, &checks, 64<<20); err != nil {
			return err
		}
		if st.Terms == nil {
			st.Terms = map[string]arb.SpotTerms{}
		}
		for k, c := range checks {
			st.Terms[k] = wire.Terms[k]
			st.Checks[k] = c
		}
	}
	st.ScanAt = now
	st.Sweep, st.Rates, st.Tried = sweep.At, sweep.Rates, len(pairs)
	for _, p := range pairs {
		o := arb.Judge(p, st.Checks[p.A], st.Checks[p.B], st.Rates, st.pairFees(p, fees), wideNotional, wideHours, now)
		was := st.Entries[p.Key()]
		e := wideEntry{Pair: p, At: now, Since: was.Since, Read: now, Good: o.Grade == "good" || o.Grade == "check"}
		if o.Size == 0 { // no answer says nothing about the price: ask again soon
			e.Read, e.Good = was.Read, was.Good && now.Sub(was.Read) < wideFresh
		}
		if !e.Good {
			e.Since = time.Time{}
		} else if e.Since.IsZero() {
			e.Since = now
		}
		st.Entries[p.Key()] = e
	}
	used := map[string]bool{}
	for _, e := range st.Entries {
		used[e.Pair.A], used[e.Pair.B] = true, true
	}
	for k := range st.Checks {
		if !used[k] {
			delete(st.Checks, k)
			delete(st.Terms, k)
		}
	}
	blob, err := rules.SealPacket(st)
	if err != nil {
		return err
	}
	_, err = db.Exec("INSERT INTO arbitrage_wide(project,at,data) VALUES(?,?,?) ON CONFLICT(project) DO UPDATE SET at=excluded.at,data=excluded.data", pid, now.Unix(), blob)
	return err
}

// wideReport prices the stored checks at the caller's own size and time.
func wideReport(db *sql.DB, pid string, extra map[string]float64, notional, hours float64) (map[string]any, error) {
	st, err := readWideState(db, pid)
	if err != nil {
		return nil, err
	}
	return priceWide(st, extra, notional, hours), nil
}
func priceWide(st *wideState, extra map[string]float64, notional, hours float64) map[string]any {
	fees := venueFees(extra)
	out, counts := []arb.WideOpportunity{}, map[string]int{}
	for _, e := range st.Entries {
		a, b := st.Checks[e.Pair.A], st.Checks[e.Pair.B]
		rates := st.pairFees(e.Pair, fees)
		for k, v := range extra {
			rates[k] = v
		}
		o := arb.Judge(e.Pair, a, b, st.Rates, rates, notional, hours, e.At)
		if o.Size == 0 || a.Snap.At.Sub(b.Snap.At).Abs() > wideTogether || o.Grade != "blocked" && st.Sweep.Sub(o.CheckedAt) > wideFresh {
			counts["unread"]++ // no order book, or too old to trust
			continue
		}
		if o.Net > 0 && (o.Identity == "doubtful" || o.Identity == "different") {
			counts["mismatched"]++ // another coin with the same name is not an opportunity
			continue
		}
		counts[o.Grade]++
		if o.Since = e.Since; o.Grade != "none" && finite(o.Net) {
			out = append(out, o)
		}
	}
	rank := map[string]int{"good": 0, "check": 1, "blocked": 2}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if rank[a.Grade] != rank[b.Grade] {
			return rank[a.Grade] < rank[b.Grade]
		}
		return a.Net > b.Net || a.Net == b.Net && a.Key() < b.Key()
	})
	return map[string]any{"at": st.Sweep, "opportunities": out[:min(len(out), 400)], "counts": counts, "notional_usd": notional, "horizon_hours": hours, "fee_bps": fees,
		"note": "Paper only. Net is after fees, visible depth, withdrawal and conversion. Funding counts the lower of today's rate and last week's average."}
}

type scanConfig struct {
	Notional float64            `json:"notional_usd"`
	Horizon  float64            `json:"horizon_hours"`
	Fees     map[string]float64 `json:"fee_bps"`
}

func readScanConfig(v any, horizon float64) (scanConfig, error) {
	c := scanConfig{}
	if v != nil {
		if err := decodeStrict(v, &c); err != nil {
			return c, err
		}
	}
	if c.Notional == 0 {
		c.Notional = 1000
	}
	if c.Horizon == 0 {
		c.Horizon = horizon
	}
	if !finite(c.Notional) || !finite(c.Horizon) || c.Notional < 10 || c.Notional > 1e7 || c.Horizon <= 0 || c.Horizon > 2160 {
		return c, errors.New("notional_usd must be 10 to 10000000 and horizon_hours up to 2160")
	}
	for k, x := range c.Fees {
		if math.IsNaN(x) || x < 0 || x > 500 {
			return c, fmt.Errorf("invalid fee for %s", k)
		}
	}
	return c, nil
}

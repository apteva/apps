package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	arb "github.com/apteva/apps/mcp/strategies/internal/venuearb"

	sdk "github.com/apteva/app-sdk"
)

// The automatic trader takes the best checked results and gives each its own
// paper book. Funding trades close once the funding turns. Price gaps are
// bought, sent across and sold at whatever the price is by then. It decides what to trade; every price, fill and payment still comes from Trading.

const (
	autoPrefix = "auto-"
	autoSpare  = 1.1 // per side: enough for fees and a price that moves before the fill
	autoWait   = 30 * time.Minute
	autoRest   = 6 * time.Hour // before the same pair is tried again
	gapWait    = 5 * time.Minute
	gapRest    = time.Hour
	autoKeep   = 200
	autoDays   = 400
)

type autoConfig struct {
	Notional float64 `json:"notional_usd"`
	MaxOpen  int     `json:"max_open"`
	MaxGaps  int     `json:"max_gaps"` // price gaps at once, in slots of their own
	Horizon  float64 `json:"horizon_hours"`
	MinNet   float64 `json:"min_net_bps"`
	Minutes  float64 `json:"min_minutes"`
}

// capital covers both sides of a funding trade in full, without borrowed
// money. A price gap needs only the money to buy.
func (c autoConfig) capital() float64 {
	return c.Notional * autoSpare * float64(2*c.MaxOpen+c.MaxGaps)
}

func readAutoConfig(v any) (autoConfig, error) {
	c := autoConfig{Notional: 1000, MaxOpen: 5, MaxGaps: 3, Horizon: wideHours, MinNet: 20, Minutes: 10}
	if v != nil {
		if err := decodeStrict(v, &c); err != nil {
			return c, err
		}
	}
	if !finite(c.Notional) || !finite(c.Horizon) || !finite(c.MinNet) || !finite(c.Minutes) || c.Notional < 50 || c.Notional > 1e6 || c.MaxOpen < 0 || c.MaxOpen > 10 || c.MaxGaps < 0 || c.MaxGaps > 5 || c.MaxOpen+c.MaxGaps < 1 || c.Horizon < 24 || c.Horizon > 2160 || c.MinNet < 0 || c.MinNet > 1000 || c.Minutes < 0 || c.Minutes > 1440 {
		return c, errors.New("notional_usd must be 50 to 1000000, max_open 0 to 10, max_gaps 0 to 5 (at least one of the two), horizon_hours 24 to 2160, min_net_bps 0 to 1000 and min_minutes 0 to 1440")
	}
	return c, nil
}

type autoTrade struct {
	Reserved       float64   `json:"reserved_usd,omitempty"`
	VerifiedReturn bool      `json:"verified_return,omitempty"`
	Book           string    `json:"book"`
	Type           string    `json:"type"`
	Coin           string    `json:"coin"`
	A              string    `json:"a"`
	B              string    `json:"b"`
	Expected       float64   `json:"expected_usd"` // what the search promised for the whole horizon
	Started        time.Time `json:"started"`
	Opened         time.Time `json:"opened,omitzero"`
	Ended          time.Time `json:"ended,omitzero"`
	Profit         float64   `json:"profit"`
	Funding        float64   `json:"funding"`
	Costs          float64   `json:"costs"`
	Closing        bool      `json:"closing,omitempty"`
	Note           string    `json:"note,omitempty"`
	Stage          string    `json:"stage,omitempty"` // where a price gap is: moving or selling
}

type autoDay struct {
	Date   string  `json:"date"`
	Profit float64 `json:"profit"` // total so far, at the last look that day
}

type autoTally struct {
	Closed int     `json:"closed"`
	Wins   int     `json:"wins"`
	Profit float64 `json:"profit"`
}

type autoState struct {
	Comparison  *comparisonState     `json:"comparison,omitempty"`
	Depth       *depthState          `json:"depth,omitempty"`
	account     autoAccount          // Chosen by the account store, never decoded from request JSON.
	Euro        *euroLedger          `json:"euro,omitempty"`
	Diagnostics *gapDiagnostics      `json:"diagnostics,omitempty"`
	Excluded    []autoTrade          `json:"excluded,omitempty"`
	Config      autoConfig           `json:"config"`
	Since       time.Time            `json:"since"`
	At          time.Time            `json:"at,omitzero"`
	Trades      []autoTrade          `json:"trades"`
	Done        []autoTrade          `json:"done"` // newest first
	Closed      int                  `json:"closed"`
	Wins        int                  `json:"wins"`
	Banked      float64              `json:"banked"` // profit of every closed trade
	Gaps        autoTally            `json:"gaps"`   // the price gaps among the closed trades
	Rest        map[string]time.Time `json:"rest"`
	Added       []string             `json:"added"` // markets this trader put on the recorder
	Days        []autoDay            `json:"days"`
	Problem     string               `json:"problem,omitempty"`
}

func (s *autoState) profit() float64 {
	n := s.Banked
	for _, t := range s.Trades {
		if !t.unverified() {
			n += t.Profit
		}
	}
	return n
}

var autoLock sync.Mutex

func readAuto(db *sql.DB, pid string) (*autoState, bool, error) {
	return readAutoAccount(db, pid, mixedAuto)
}

func readAutoAccount(db *sql.DB, pid string, account autoAccount) (*autoState, bool, error) {
	var raw string
	var on bool
	query := "SELECT enabled,state FROM arbitrage_auto WHERE project=?"
	if account == standardGap {
		query = "SELECT enabled,state FROM arbitrage_gap_standard WHERE project=?"
	} else if account == conservativeGap {
		query = "SELECT enabled,state FROM arbitrage_gap_conservative WHERE project=?"
	} else if account == depthGap {
		query = "SELECT enabled,state FROM arbitrage_depth_gap_auto WHERE project=?"
	} else if account == euroGap {
		query = "SELECT enabled,state FROM arbitrage_eur_gap_auto WHERE project=?"
	} else if account == usdGap {
		query = "SELECT enabled,state FROM arbitrage_gap_auto WHERE project=?"
	}
	err := db.QueryRow(query, pid).Scan(&on, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	s := &autoState{account: account}
	if err := json.Unmarshal([]byte(raw), s); err != nil {
		return nil, false, err
	}
	if account == depthGap && (s.Depth == nil || !s.Depth.Start.valid() || s.Depth.Funds == nil || s.Depth.PeriodEnd == nil || s.Depth.Since == nil || s.Depth.Seen == nil || !s.Depth.Last.valid()) {
		return nil, false, errors.New("invalid depth account")
	}
	if account.paired() && (s.Comparison == nil || len(s.Comparison.Funds) != 4) {
		return nil, false, errors.New("invalid execution comparison")
	}
	if (account == euroGap || account == depthGap || account.paired()) && (s.Euro == nil || s.Euro.Periods == nil || !validEuroRate(s.Euro.USD) || s.Config != euroConfig(s.Euro.USD)) {
		return nil, false, errors.New("invalid euro paper ledger")
	}
	if account != mixedAuto {
		if s.Config.MaxOpen != 0 || s.Config.MaxGaps < 1 {
			return nil, false, errors.New("invalid gap account limits")
		}
		for _, t := range s.Trades {
			if t.Type != "gap" || !strings.HasPrefix(t.Book, account.prefix()) {
				return nil, false, errors.New("invalid gap account book")
			}
		}
	}
	s.reconcile()
	return s, on, nil
}

func (t autoTrade) unverified() bool { return t.Type == "gap" && !t.VerifiedReturn }

// Move pre-verification gap trades out of the scored ledger exactly once.
// Raw book fills and marks remain available for audit.
func (s *autoState) reconcile() {
	kept := s.Done[:0]
	for _, t := range s.Done {
		if !t.unverified() {
			kept = append(kept, t)
			continue
		}
		s.Excluded = append(s.Excluded, t)
		s.Closed--
		s.Gaps.Closed--
		s.Banked -= t.Profit
		s.Gaps.Profit -= t.Profit
		if t.Profit > 0 {
			s.Wins--
			s.Gaps.Wins--
		}
		for i, d := range s.Days {
			if d.Date >= t.Ended.UTC().Format(time.DateOnly) {
				s.Days[i].Profit -= t.Profit
			}
		}
		s.omitMarks(t)
	}
	s.Done = kept
	for _, t := range s.Trades {
		if t.unverified() {
			s.omitMarks(t)
		}
	}
}

// A partial day's historical mark cannot be recovered from a final fill.
func (s *autoState) omitMarks(t autoTrade) {
	s.Days = slices.DeleteFunc(s.Days, func(d autoDay) bool {
		return d.Date >= t.Started.UTC().Format(time.DateOnly) && (t.Ended.IsZero() || d.Date < t.Ended.UTC().Format(time.DateOnly))
	})
}

func saveAuto(db interface {
	Exec(string, ...any) (sql.Result, error)
}, pid string, on bool, s *autoState) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	query := "INSERT INTO arbitrage_auto(project,enabled,state) VALUES(?,?,?) ON CONFLICT(project) DO UPDATE SET enabled=excluded.enabled,state=excluded.state"
	if s.account == standardGap {
		query = "INSERT INTO arbitrage_gap_standard(project,enabled,state) VALUES(?,?,?) ON CONFLICT(project) DO UPDATE SET enabled=excluded.enabled,state=excluded.state"
	} else if s.account == conservativeGap {
		query = "INSERT INTO arbitrage_gap_conservative(project,enabled,state) VALUES(?,?,?) ON CONFLICT(project) DO UPDATE SET enabled=excluded.enabled,state=excluded.state"
	} else if s.account == depthGap {
		query = "INSERT INTO arbitrage_depth_gap_auto(project,enabled,state) VALUES(?,?,?) ON CONFLICT(project) DO UPDATE SET enabled=excluded.enabled,state=excluded.state"
	} else if s.account == euroGap {
		query = "INSERT INTO arbitrage_eur_gap_auto(project,enabled,state) VALUES(?,?,?) ON CONFLICT(project) DO UPDATE SET enabled=excluded.enabled,state=excluded.state"
	} else if s.account == usdGap {
		query = "INSERT INTO arbitrage_gap_auto(project,enabled,state) VALUES(?,?,?) ON CONFLICT(project) DO UPDATE SET enabled=excluded.enabled,state=excluded.state"
	}
	_, err = db.Exec(query, pid, on, string(raw))
	return err
}

func autoSwitch(db *sql.DB, pid string, on bool, config any, now time.Time) (any, error) {
	return switchAutoAccount(db, pid, on, config, now, mixedAuto)
}
func switchAutoAccount(db *sql.DB, pid string, on bool, config any, now time.Time, account autoAccount) (any, error) {
	autoLock.Lock()
	defer autoLock.Unlock()
	s, _, err := readAutoAccount(db, pid, account)
	if err != nil {
		return nil, err
	}
	if s == nil {
		if !on {
			return nil, errors.New("the automatic trader is not running")
		}
		s = &autoState{account: account, Since: now, Trades: []autoTrade{}, Done: []autoTrade{}, Rest: map[string]time.Time{}, Added: []string{}, Days: []autoDay{}}
	}
	if on {
		if account == euroGap || account == depthGap {
			if config != nil {
				return nil, errors.New("the EUR 1000 paper test uses fixed settings")
			}
			if s.Euro == nil {
				st, err := readWideState(db, pid)
				if err != nil {
					return nil, err
				}
				ledger, err := newEuroLedger(st.Rates["EUR"], now)
				if err != nil {
					return nil, err
				}
				s.Euro = ledger
				if account == depthGap {
					if !st.Marks.valid() || now.Sub(st.Sweep) > wideFresh {
						return nil, errors.New("waiting for current KCS and BGB spot quotes")
					}
					s.Depth = newDepth(st.Marks, ledger.USD)
				}
			}
			config = euroConfig(s.Euro.USD)
		}
		if account != mixedAuto && config == nil {
			if s.Config.MaxGaps > 0 {
				config = s.Config
			} else {
				config = map[string]any{"max_open": 0}
			}
		}
		c, err := readAutoConfig(config)
		if err != nil {
			return nil, err
		}
		if account != mixedAuto && (c.MaxOpen != 0 || c.MaxGaps < 1) {
			return nil, errors.New("price-gap account accepts gap slots only")
		}
		if s.Closed+len(s.Trades) > 0 && (c.Notional != s.Config.Notional || c.MaxOpen != s.Config.MaxOpen || c.MaxGaps != s.Config.MaxGaps && s.Config.MaxGaps > 0) {
			// The daily return is measured against one amount of money.
			return nil, errors.New("trade size and number of trades cannot change once trading has begun")
		}
		s.Config = c
	}
	if err := saveAuto(db, pid, on, s); err != nil {
		return nil, err
	}
	return reportAutoAccount(db, pid, now, account)
}

func autoReport(db *sql.DB, pid string, now time.Time) (any, error) {
	return reportAutoAccount(db, pid, now, mixedAuto)
}
func reportAutoAccount(db *sql.DB, pid string, now time.Time, account autoAccount) (any, error) {
	s, on, err := readAutoAccount(db, pid, account)
	if err != nil {
		return nil, err
	}
	if s == nil {
		if account.paired() {
			return map[string]any{"enabled": false, "account": account.model(), "capital_eur": 1000, "target_eur": 200}, nil
		}
		if account == depthGap {
			return map[string]any{"enabled": false, "account": "depth-gap-eur-1000", "capital_eur": 1000, "target_eur": 200, "config": autoConfig{MaxGaps: 3, Minutes: 10, MinNet: 20, Horizon: wideHours}}, nil
		}
		if account == euroGap {
			return map[string]any{"enabled": false, "account": "price-gap-eur-1000", "capital_eur": 1000, "target_eur": 200, "config": autoConfig{MaxGaps: 3, Minutes: 10, MinNet: 20, Horizon: wideHours}}, nil
		}
		c, _ := readAutoConfig(nil)
		if account != mixedAuto {
			c.MaxOpen = 0
		}
		return map[string]any{"enabled": false, "config": c, "capital": c.capital()}, nil
	}
	out := map[string]any{"enabled": on, "config": s.Config, "capital": s.Config.capital(), "since": s.Since, "at": s.At, "profit": s.profit(), "open": s.Trades, "excluded": s.Excluded, "done": s.Done[:min(len(s.Done), 50)],
		"closed": s.Closed, "wins": s.Wins, "gaps": s.Gaps, "days": s.Days, "problem": s.Problem}
	if account != mixedAuto {
		out["account"] = "price-gap-paper"
		out["equity"] = s.Config.capital() + s.profit()
		out["diagnostics"] = s.Diagnostics
		if account.paired() {
			out["account"] = account.model()
			out["comparison"] = s.Comparison
			euro := s.comparisonReport(now)
			out["euro"] = euro
			out["trading_profit"] = s.profit()
			out["equity"] = euro["equity_eur"].(float64) * s.Euro.USD
			out["profit"] = out["equity"].(float64) - s.Config.capital()
		}
		if account == depthGap {
			out["account"] = "depth-gap-eur-1000"
			view := *s.Depth
			view.Seen = nil
			view.PeriodEnd = nil
			out["depth"] = view
			out["euro"] = s.depthReport(now)
			out["trading_profit"] = s.profit()
			out["profit"] = s.profit() + s.Depth.adjust(s.profit(), s.Euro.USD)
			out["equity"] = s.Config.capital() + out["profit"].(float64)
		}
		if account == euroGap {
			out["account"] = "price-gap-eur-1000"
			out["euro"] = s.euroReport(now)
		}
	}
	// Opening costs are paid at once and funding arrives slowly, so a rate for
	// the first day would only mislead.
	if d := s.At.Sub(s.Since).Hours() / 24; d >= 1 && !account.paired() && account != depthGap {
		out["profit_per_day"] = s.profit() / d
		out["percent_per_day"] = s.profit() / d / s.Config.capital() * 100
	}
	return out, nil
}

func arbitrageAutoTick(_ context.Context, app *sdk.AppCtx) error {
	if sdk.CurrentEnvironmentID() != "" {
		return nil
	}
	pid, err := resolveProjectFromArgs(nil)
	if err != nil {
		return nil
	}
	if !autoLock.TryLock() {
		return nil
	}
	defer autoLock.Unlock()
	rpc := func(args map[string]any, out any) error {
		args["_project_id"] = pid
		return callTrading(app, "venue_sync", args, out)
	}
	now := time.Now().UTC()
	regular := runAuto(app.AppDB(), pid, rpc, now)
	gap := runAutoAccount(app.AppDB(), pid, rpc, now, usdGap)
	euro := runAutoAccount(app.AppDB(), pid, rpc, now, euroGap)
	deep := runAutoAccount(app.AppDB(), pid, rpc, now, depthGap)
	trial := runComparison(app.AppDB(), pid, rpc, now)
	return errors.Join(regular, gap, euro, deep, trial)
}

func runAuto(db *sql.DB, pid string, rpc paperRPC, now time.Time) error {
	return runAutoAccount(db, pid, rpc, now, mixedAuto)
}
func runAutoAccount(db *sql.DB, pid string, rpc paperRPC, now time.Time, account autoAccount) error {
	return runOnSweep(db, pid, rpc, now, account, nil)
}
func runComparison(db *sql.DB, pid string, rpc paperRPC, now time.Time) error {
	shared, err := readWideState(db, pid)
	if err != nil {
		return err
	}
	return errors.Join(runOnSweep(db, pid, rpc, now, standardGap, shared), runOnSweep(db, pid, rpc, now, conservativeGap, shared))
}
func runOnSweep(db *sql.DB, pid string, rpc paperRPC, now time.Time, account autoAccount, shared *wideState) error {
	s, on, err := readAutoAccount(db, pid, account)
	if err != nil || s == nil || !on && len(s.Trades) == 0 && len(s.Added) == 0 {
		return err
	}
	problems := []error{}
	kept := []autoTrade{}
	for _, t := range s.Trades {
		done, err := s.follow(&t, on, rpc, now)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", t.Book, err))
		}
		if !done {
			kept = append(kept, t)
			continue
		}
		rest := autoRest
		if t.Type == "gap" {
			rest = gapRest
		}
		s.Rest[t.A+"|"+t.B] = now.Add(rest)
		if t.Opened.IsZero() {
			if s.account != mixedAuto {
				s.gapStats().Unfilled++
			}
			continue // it never traded, so there is no result to count
		}
		if t.unverified() {
			s.Excluded = append(s.Excluded, t)
			continue
		}
		if account == depthGap {
			v, _, _ := strings.Cut(t.A, ":")
			s.Depth.Funds[v] += t.Profit
		}
		if account.paired() {
			v, _, _ := strings.Cut(t.A, ":")
			s.Comparison.Funds[v] += t.Profit
		}
		if account == euroGap || account == depthGap || account.paired() {
			s.Euro.post(s.Since, t)
		}
		s.Banked += t.Profit
		s.Closed++
		if t.Profit > 0 {
			s.Wins++
		}
		if t.Type == "gap" {
			s.Gaps.Closed++
			s.Gaps.Profit += t.Profit
			if t.Profit > 0 {
				s.Gaps.Wins++
			}
		}
		s.Done = append([]autoTrade{t}, s.Done[:min(len(s.Done), autoKeep-1)]...)
	}
	s.Trades = kept
	for k, at := range s.Rest {
		if !at.After(now) {
			delete(s.Rest, k)
		}
	}
	s.At = now
	day := autoDay{now.Format(time.DateOnly), s.profit()}
	if n := len(s.Days); n > 0 && s.Days[n-1].Date == day.Date {
		s.Days[n-1] = day
	} else {
		s.Days = append(s.Days[max(0, n-autoDays+1):], day)
	}
	if err := s.trimRecorder(db, pid, rpc); err != nil {
		problems = append(problems, err)
	}
	if on && (account != mixedAuto || len(s.Trades) < s.Config.MaxOpen+s.Config.MaxGaps) {
		if err := s.pick(db, pid, rpc, now, shared); err != nil {
			problems = append(problems, err)
		}
	}
	s.Problem = ""
	if err := errors.Join(problems...); err != nil {
		s.Problem = err.Error()
	}
	return errors.Join(append(problems, saveAuto(db, pid, on, s))...)
}

// follow refreshes one trade and reports whether it is finished.
func (s *autoState) follow(t *autoTrade, on bool, rpc paperRPC, now time.Time) (bool, error) {
	var got struct {
		State *arb.VenueBook `json:"state"`
	}
	if err := rpc(map[string]any{"action": "get", "book": t.Book}, &got); err != nil {
		// Trades are saved before their book is made. No book: it never began.
		return strings.Contains(err.Error(), "no arbitrage book named"), err
	}
	b := got.State
	if b == nil {
		return false, errors.New("Trading returned no book")
	}
	t.Profit, t.Funding, t.Costs = b.Profit, b.Stats.Funding, b.Stats.Fees+b.Stats.Slippage+b.Stats.Gas+b.Stats.Penalties+b.Stats.TransferFees
	if t.Opened.IsZero() && b.Stats.Fills > 0 {
		t.Opened = now
		for _, h := range b.Holds {
			t.Opened = h.Opened
		}
	}
	if b.Halt != "" {
		t.Note = b.Halt
	} else if b.Stats.Liquidations > 0 {
		t.Note = "one side was force-closed"
	}
	t.Stage = ""
	if t.Type == "gap" && len(b.Holds) > 0 {
		if t.Stage = "selling"; b.Stats.Transfers == 0 || len(b.Transit) > 0 {
			t.Stage = "moving"
		}
	}
	if b.Status == "paused" {
		t.Ended, t.Closing = now, false
		return true, nil
	}
	wait := autoWait
	if t.Type == "gap" {
		wait = gapWait
	}
	idle := len(b.Holds) == 0 && len(b.Orders) == 0 && b.Flat()
	switch {
	case b.Status != "active":
		return false, nil
	case !on:
	case idle && b.Stats.Fills > 0: // closed by its own rule
	case idle && now.Sub(t.Started) > wait: // the chance was gone before it could open
	default:
		return false, nil
	}
	t.Closing = true
	var ack map[string]any
	return false, rpc(map[string]any{"action": "pause", "book": t.Book}, &ack)
}

type recorderState struct {
	Recording bool `json:"recording"`
	Config    struct {
		Markets  []string          `json:"markets"`
		Interval int               `json:"interval_seconds,omitempty"`
		Days     int               `json:"retain_days,omitempty"`
		Tokens   map[string]string `json:"tokens,omitempty"`
	} `json:"config"`
}

// trimRecorder stops following the markets of finished trades.
func (s *autoState) trimRecorder(db *sql.DB, pid string, rpc paperRPC) error {
	if len(s.Added) == 0 {
		return nil
	}
	// A market stays on the shared recorder until every paper account releases it.
	used := map[string]bool{}
	for _, id := range []autoAccount{mixedAuto, usdGap, euroGap, depthGap, standardGap, conservativeGap} {
		other := s
		if id != s.account {
			var err error
			other, _, err = readAutoAccount(db, pid, id)
			if err != nil {
				return err
			}
			if other == nil {
				continue
			}
		}
		for _, t := range other.Trades {
			used[t.A], used[t.B] = true, true
		}
	}
	drop := map[string]bool{}
	keep := []string{}
	for _, k := range s.Added {
		if used[k] {
			keep = append(keep, k)
		} else {
			drop[k] = true
		}
	}
	if len(drop) == 0 {
		return nil
	}
	var r recorderState
	if err := rpc(map[string]any{"action": "status"}, &r); err != nil {
		return err
	}
	r.Config.Markets = slices.DeleteFunc(r.Config.Markets, func(k string) bool { return drop[k] })
	if r.Recording && len(r.Config.Markets) > 0 {
		var ack map[string]any
		if err := rpc(map[string]any{"action": "record", "config": r.Config}, &ack); err != nil && !strings.Contains(err.Error(), "pause it first") {
			return err
		}
	}
	s.Added = keep // a market another book now needs is no longer ours to remove
	return nil
}

// pick fills free slots with the best results that passed every check.
func (s *autoState) pick(db *sql.DB, pid string, rpc paperRPC, now time.Time, st *wideState) error {
	c := s.Config
	var err error
	if st == nil {
		st, err = readWideState(db, pid)
		if err != nil {
			return err
		}
	}
	if now.Sub(st.Sweep) > wideFresh {
		return errors.New("the market search is off or behind, so no new trades are opened")
	}
	coins, gaps := map[string]bool{}, 0
	for _, t := range s.Trades {
		coins[t.Coin] = true // one coin, one trade: a crash should not hit two slots
		if t.Type == "gap" {
			gaps++
		}
	}
	var opportunities []arb.WideOpportunity
	if s.account.paired() {
		opportunities = s.trialSignals(st, now)
	} else if s.account == depthGap {
		opportunities, err = s.depthScan(st, rpc, now)
		if err != nil {
			return err
		}
	} else {
		report := priceWide(st, nil, c.Notional, c.Horizon)
		opportunities = report["opportunities"].([]arb.WideOpportunity)
	}
	if s.account != mixedAuto {
		s.measureGaps(st, opportunities, now, coins)
		if gaps >= c.MaxGaps {
			return nil
		}
	}
	for _, o := range opportunities {
		if s.account != mixedAuto && o.Type != "gap" {
			continue
		}
		a, b := arb.BookKey(st.Checks[o.A].Market), arb.BookKey(st.Checks[o.B].Market)
		if o.Grade != "good" || a == "" || b == "" || len(o.Local) > 0 || o.Net < c.MinNet || o.Since.IsZero() || now.Sub(o.Since).Minutes() < c.Minutes || coins[o.Coin] || s.Rest[a+"|"+b].After(now) {
			continue
		}
		var spec arb.VenueSpec
		var err error
		if o.Type == "gap" {
			// Few gaps fit a full trade. A smaller one must still earn what the
			// minimum asks of a full one, or fixed costs would eat it.
			if gaps >= c.MaxGaps || o.NetUSD < s.gapFloor(c.MinNet) {
				continue
			}
			spec, err = gapSpec(o, a, b, st, c)
			if err == nil {
				spec.Execution = s.account.model()
				spec.MinEdgeUSD = s.gapFloor(c.MinNet)
				if s.account.paired() {
					spec.Fees = s.trialRates(st, o.WidePair)
					venue := st.Checks[o.A].Market.Venue
					free := s.Comparison.Funds[venue]
					for _, t := range s.Trades {
						if strings.HasPrefix(t.A, venue+":") {
							free -= t.Reserved
						}
					}
					if free+1e-8 < spec.Notional*autoSpare {
						continue
					}
				}
			}
			if s.account == depthGap && err == nil {
				if now.Sub(o.Since) < 11*time.Minute || !s.depthCash(st.Checks[o.A].Market.Venue, spec.Notional) {
					continue
				}
				spec.Fees = st.discountFees(o.WidePair)
			}
		} else {
			if len(s.Trades)-gaps >= c.MaxOpen || len(o.Paper) != 2 || o.Size < c.Notional*0.99 {
				continue
			}
			spec, err = autoSpec(o, st, c)
		}
		if err != nil {
			continue
		}
		tokens := map[string]string{}
		for k, id := range map[string]string{a: o.A, b: o.B} {
			if m := st.Checks[id].Market; m.Kind == "swap" {
				tokens[k] = m.Symbol
			}
		}
		prefix := s.account.prefix()
		if s.account != mixedAuto && !s.canFundGap(spec.Notional) {
			continue
		}
		t := autoTrade{Book: fmt.Sprintf("%s%s-%s", prefix, strings.ToLower(o.Coin), now.Format("0102-150405")), Type: o.Type, VerifiedReturn: o.Type == "gap", Coin: o.Coin, A: a, B: b, Expected: o.NetUSD, Started: now}
		if s.account != mixedAuto {
			t.Reserved = spec.Notional * autoSpare
			s.gapStats().Attempts++
		}
		if err := s.open(db, pid, t, spec, tokens, rpc); err != nil {
			return err
		}
		if coins[o.Coin] = true; o.Type == "gap" {
			gaps++
		}
	}
	return nil
}

// open records both markets, saves the plan, then makes the book. A restart
// in between leaves a trade without a book, which the next look drops.
func (s *autoState) open(db *sql.DB, pid string, t autoTrade, spec arb.VenueSpec, tokens map[string]string, rpc paperRPC) error {
	var r recorderState
	if err := rpc(map[string]any{"action": "status"}, &r); err != nil {
		return err
	}
	for k, token := range tokens {
		if old := r.Config.Tokens[k]; old != "" && old != token && slices.Contains(r.Config.Markets, k) {
			return fmt.Errorf("%s already follows another token of that name", k)
		}
		if r.Config.Tokens == nil {
			r.Config.Tokens = map[string]string{}
		}
		r.Config.Tokens[k] = token
	}
	added := []string{}
	for _, k := range []string{t.A, t.B} {
		if !slices.Contains(r.Config.Markets, k) {
			added = append(added, k)
		}
	}
	s.Added = append(s.Added, added...)
	s.Trades = append(s.Trades, t)
	if err := saveAuto(db, pid, true, s); err != nil {
		return err
	}
	var ack map[string]any
	if len(added) > 0 || !r.Recording {
		r.Config.Markets = append(r.Config.Markets, added...)
		if err := rpc(map[string]any{"action": "record", "config": r.Config}, &ack); err != nil {
			return err
		}
	}
	return rpc(map[string]any{"action": "create", "mode": "forward", "book": t.Book, "spec": spec}, &ack)
}

// gapSpec buys on a, sends the coins over the network both sides have open and
// sells on b. The proceeds then go back, so every round pays the full loop.
func gapSpec(o arb.WideOpportunity, a, b string, st *wideState, c autoConfig) (arb.VenueSpec, error) {
	x, y := st.Checks[o.A], st.Checks[o.B]
	state, network, fee := arb.Moving(x.Coin, y.Coin)
	buy, sell := st.Rates[x.Market.Quote].USD, st.Rates[y.Market.Quote].USD
	if state != "open" || buy <= 0 || sell <= 0 {
		return arb.VenueSpec{}, errors.New("the coin cannot be moved")
	}
	mid := x.Snap.Mid() * buy
	fee = arb.Withdrawal(x.Market, network, fee, mid) / mid
	back, err := arb.GapReturn(x, y, sell)
	if err != nil {
		return arb.VenueSpec{}, err
	}
	size := min(c.Notional, max(50, o.Size))
	spec := arb.VenueSpec{Policy: "move", Notional: size, EntryBps: c.MinNet, Cooldown: 60 * 24 * 365, LatencyMS: 500, SlipBps: 60, FailPct: 5, Seed: uint64(st.Sweep.Unix()),
		Routes:   []arb.VenueRoute{{Name: strings.ToLower(o.Coin), A: a, B: b}},
		Accounts: []arb.VenueAccount{{Venue: x.Market.Venue, Currency: x.Market.Quote, Amount: size * autoSpare / buy}, {Venue: y.Market.Venue, Currency: y.Market.Quote}},
		Lanes:    []arb.VenueLane{{From: x.Market.Venue, To: y.Market.Venue, Currency: o.Coin, FeeFlat: fee, Minutes: arb.Minutes(network)}, back}}
	spec.Fees = bookFees(spec, st.pairFees(o.WidePair, defaultVenueFees))
	spec.Step = max(st.Terms[o.A].Step, st.Terms[o.B].Step)
	return spec, spec.Normalize()
}

func autoSpec(o arb.WideOpportunity, st *wideState, c autoConfig) (arb.VenueSpec, error) {
	spec := arb.VenueSpec{Policy: o.Type, Notional: c.Notional, EntryBps: c.MinNet, HorizonHours: c.Horizon, HalfLife: 24, StartRates: map[string]float64{},
		Routes: []arb.VenueRoute{{Name: strings.ToLower(o.Coin), A: o.Paper[0], B: o.Paper[1]}},
		// It closes once. A new chance gets a new book.
		Cooldown: 60 * 24 * 365, LatencyMS: 500, LegDelayMS: 500, SlipBps: 60, FailPct: 5, Seed: uint64(st.Sweep.Unix())}
	for i, key := range []string{o.A, o.B} {
		m, err := arb.ParseVenueMarket(o.Paper[i])
		if err != nil {
			return spec, err
		}
		usd := st.Rates[m.Quote].USD
		if m.Quote == "USD" {
			usd = 1
		}
		if usd <= 0 {
			return spec, errors.New("no exchange rate for " + m.Quote)
		}
		amount := c.Notional * autoSpare / usd
		same := false
		for j := range spec.Accounts {
			if a := &spec.Accounts[j]; a.Venue == m.Venue && a.Currency == m.Quote {
				a.Amount += amount
				same = true
			}
		}
		if !same {
			spec.Accounts = append(spec.Accounts, arb.VenueAccount{Venue: m.Venue, Currency: m.Quote, Amount: amount})
		}
		if m.Kind == "perp" {
			h := st.Checks[key].History
			if h == nil {
				return spec, errors.New("no funding history")
			}
			spec.StartRates[o.Paper[i]] = h.Hourly
		}
	}
	spec.Fees = bookFees(spec, nil)
	return spec, spec.Normalize()
}

// Code generated from Trading by sync-paper.sh. DO NOT EDIT.
package venuearb

// Paper execution and accounting for positions spread over several venues.
// This file is pure: no clock, network, database or broker. Trading runs it to
// commit a book, and Strategies runs a byte-identical copy (sync-paper.sh) to
// forecast the same book while deciding. A book never has a broker, a
// portfolio ID or a live mode, so nothing here can reach a real account.
//
// Balances are kept per venue and per currency. USD, USDT and USDC are three
// different currencies; every value in USD goes through an observed rate.

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"time"
)

const VenueModel = "venue-paper/1"

// VenueMarket names one instrument on one venue, for example
// "binance:perp:BTC-USDT". Kind is spot, perp or swap (an on-chain pool).
type VenueMarket struct {
	Venue string `json:"venue"`
	Kind  string `json:"kind"`
	Base  string `json:"base"`
	Quote string `json:"quote"`
}

var venueKeyPattern = regexp.MustCompile(`^([a-z0-9-]{2,24}):(spot|perp|swap):([A-Z0-9]{2,12})-([A-Z]{3,5})$`)
var venueNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,60}$`)
var venueCurrencyPattern = regexp.MustCompile(`^[A-Z0-9]{2,12}$`)

func ParseVenueMarket(key string) (VenueMarket, error) {
	m := venueKeyPattern.FindStringSubmatch(key)
	if m == nil {
		return VenueMarket{}, fmt.Errorf("market %q must look like binance:perp:BTC-USDT", key)
	}
	return VenueMarket{m[1], m[2], m[3], m[4]}, nil
}
func (m VenueMarket) Key() string { return m.Venue + ":" + m.Kind + ":" + m.Base + "-" + m.Quote }

// VenueLevel is price then size in base units.
type VenueLevel [2]float64

type VenueSnap struct {
	Bids []VenueLevel `json:"b"`
	Asks []VenueLevel `json:"a"`
	Mark float64      `json:"m,omitempty"`
	// Rate is the venue's current funding estimate per interval. Positive
	// means longs pay shorts.
	Rate  float64   `json:"r,omitempty"`
	Hours float64   `json:"h,omitempty"`
	Next  time.Time `json:"n,omitempty"`
	// Gas is a fixed USD network cost charged per on-chain attempt.
	Gas float64   `json:"g,omitempty"`
	At  time.Time `json:"t"`
}

func (s VenueSnap) Mid() float64 {
	if len(s.Bids) == 0 || len(s.Asks) == 0 {
		return 0
	}
	return (s.Bids[0][0] + s.Asks[0][0]) / 2
}
func (s VenueSnap) mark() float64 {
	if s.Mark > 0 {
		return s.Mark
	}
	return s.Mid()
}

// VenueFunding is a settled payment, not an estimate.
type VenueFunding struct {
	Market string    `json:"k"`
	At     time.Time `json:"t"`
	Rate   float64   `json:"r"`
	Mark   float64   `json:"m,omitempty"`
}

type VenueRate struct {
	USD float64   `json:"v"` // USD for one unit
	At  time.Time `json:"t"`
}

type VenueFrame struct {
	Seq     int64                `json:"q"`
	At      time.Time            `json:"at"`
	Snaps   map[string]VenueSnap `json:"s"`
	Rates   map[string]VenueRate `json:"fx"`
	Funding []VenueFunding       `json:"f,omitempty"`
}

type VenueAccount struct {
	Venue    string  `json:"venue"`
	Currency string  `json:"currency"`
	Amount   float64 `json:"amount"`
}

// VenueRoute pairs two markets with the same underlying.
type VenueRoute struct {
	Name string `json:"name"`
	A    string `json:"a"`
	B    string `json:"b"`
}

// VenueLane is a permitted transfer. To may differ in currency, which models a
// bank conversion at the observed rate less the fee.
type VenueLane struct {
	From       string  `json:"from"`
	To         string  `json:"to"`
	Currency   string  `json:"currency"`
	ToCurrency string  `json:"to_currency,omitempty"`
	FeeFlat    float64 `json:"fee_flat"`
	FeeBps     float64 `json:"fee_bps"`
	Minutes    float64 `json:"minutes"`
	Min        float64 `json:"min"`
	Max        float64 `json:"max"`
}

type VenueSpec struct {
	// Empty preserves the semantics of already-open books during an upgrade.
	Execution  string  `json:"execution_model,omitempty"`
	MinEdgeUSD float64 `json:"minimum_edge_usd,omitempty"`

	Policy   string             `json:"policy"` // funding, gap, carry or move
	Accounts []VenueAccount     `json:"accounts"`
	Routes   []VenueRoute       `json:"routes"`
	Lanes    []VenueLane        `json:"lanes,omitempty"`
	Notional float64            `json:"notional_usd"`
	MaxOpen  int                `json:"max_open"`
	Fees     map[string]float64 `json:"fee_bps"` // "venue:kind" to taker fee
	Step     float64            `json:"qty_step"`

	EntryBps     float64 `json:"entry_bps"`
	ExitBps      float64 `json:"exit_bps"`
	HorizonHours float64 `json:"horizon_hours"`
	HalfLife     float64 `json:"smoothing_hours"`
	MaxHoldHours float64 `json:"max_hold_hours"`
	MinHoldHours float64 `json:"min_hold_hours"`
	Cooldown     float64 `json:"cooldown_minutes"`

	LatencyMS   int64   `json:"latency_ms"`
	LegDelayMS  int64   `json:"leg_delay_ms"`
	MaxAgeMS    int64   `json:"max_quote_age_ms"`
	RateAgeMin  float64 `json:"max_rate_age_minutes"`
	SlipBps     float64 `json:"max_slippage_bps"`
	Tries       int     `json:"max_attempts"`
	FailPct     float64 `json:"leg_failure_pct"`
	Seed        uint64  `json:"seed"`
	Initial     float64 `json:"initial_margin"`
	Maintenance float64 `json:"maintenance_margin"`
	PenaltyBps  float64 `json:"liquidation_bps"`
	MaxLossPct  float64 `json:"max_loss_pct"`
	// StartRates are average hourly funding rates already measured for these
	// markets. A book that has them can trade on its first observation.
	StartRates map[string]float64 `json:"start_rates,omitempty"`
}

func venueNumber(vs ...float64) bool {
	for _, v := range vs {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

func venueDefault(v *float64, d float64) {
	if *v == 0 {
		*v = d
	}
}

// Normalize fills defaults and rejects anything the model cannot represent.
func (s *VenueSpec) Normalize() error {
	if s.Execution != "" && (s.Policy != "move" || (s.Execution != "standard" && s.Execution != "conservative")) {
		return errors.New("invalid gap execution model")
	}
	if !venueNumber(s.MinEdgeUSD) || s.MinEdgeUSD < 0 {
		return errors.New("invalid minimum net")
	}

	if s.Policy != "funding" && s.Policy != "gap" && s.Policy != "carry" && s.Policy != "move" {
		return errors.New("policy must be funding, gap, carry or move")
	}
	venueDefault(&s.Step, 0.0001)
	venueDefault(&s.HorizonHours, 72)
	venueDefault(&s.HalfLife, 24)
	venueDefault(&s.RateAgeMin, 30)
	venueDefault(&s.SlipBps, 20)
	venueDefault(&s.Initial, 0.2)
	venueDefault(&s.Maintenance, 0.08)
	venueDefault(&s.PenaltyBps, 100)
	venueDefault(&s.MaxLossPct, 20)
	if s.MaxOpen == 0 {
		s.MaxOpen = 1
	}
	if s.Tries == 0 {
		s.Tries = 3
	}
	if s.MaxAgeMS == 0 {
		s.MaxAgeMS = 15000
	}
	if !venueNumber(s.Notional, s.Step, s.EntryBps, s.ExitBps, s.HorizonHours, s.HalfLife, s.MaxHoldHours, s.MinHoldHours, s.Cooldown, s.RateAgeMin, s.SlipBps, s.FailPct, s.Initial, s.Maintenance, s.PenaltyBps, s.MaxLossPct) {
		return errors.New("settings must be finite numbers")
	}
	if s.Notional < 10 || s.Notional > 1e8 || s.Step < 1e-9 || s.Step > 1e6 || s.MaxOpen < 1 || s.MaxOpen > 16 || s.Tries < 1 || s.Tries > 20 {
		return errors.New("notional_usd must be 10 to 100000000, max_open 1 to 16 and max_attempts 1 to 20")
	}
	if s.HorizonHours <= 0 || s.HorizonHours > 2160 || s.HalfLife <= 0 || s.HalfLife > 720 || s.MaxHoldHours < 0 || s.MinHoldHours < 0 || s.Cooldown < 0 || math.Abs(s.EntryBps) > 10000 || math.Abs(s.ExitBps) > 10000 {
		return errors.New("invalid entry, exit, horizon or smoothing settings")
	}
	if s.LatencyMS < 0 || s.LatencyMS > 3600000 || s.LegDelayMS < 0 || s.LegDelayMS > 3600000 || s.MaxAgeMS < 100 || s.MaxAgeMS > 7200000 || s.RateAgeMin < 1 || s.RateAgeMin > 10080 || s.SlipBps < 0 || s.SlipBps > 1000 || s.FailPct < 0 || s.FailPct > 90 {
		return errors.New("invalid delay, age, slippage or failure settings")
	}
	if s.Initial <= 0 || s.Initial > 1 || s.Maintenance <= 0 || s.Maintenance >= s.Initial || s.PenaltyBps < 0 || s.PenaltyBps > 1000 || s.MaxLossPct <= 0 || s.MaxLossPct > 100 {
		return errors.New("invalid margin or loss limits")
	}
	if len(s.Accounts) < 1 || len(s.Accounts) > 32 || len(s.Routes) < 1 || len(s.Routes) > 16 || len(s.Lanes) > 32 {
		return errors.New("use 1 to 32 accounts, 1 to 16 routes and at most 32 lanes")
	}
	seen := map[string]bool{}
	venues := map[string]bool{}
	for _, a := range s.Accounts {
		k := a.Venue + "/" + a.Currency
		if a.Venue == "" || !venueCurrencyPattern.MatchString(a.Currency) || !venueNumber(a.Amount) || a.Amount < 0 || a.Amount > 1e12 || seen[k] {
			return fmt.Errorf("invalid or repeated account %s", k)
		}
		seen[k], venues[a.Venue] = true, true
	}
	names := map[string]bool{}
	for _, r := range s.Routes {
		if !venueNamePattern.MatchString(r.Name) || names[r.Name] {
			return errors.New("routes need unique names")
		}
		names[r.Name] = true
		a, err := ParseVenueMarket(r.A)
		if err != nil {
			return err
		}
		b, err := ParseVenueMarket(r.B)
		if err != nil {
			return err
		}
		if a.Base != b.Base || r.A == r.B {
			return fmt.Errorf("route %s needs two different markets with the same underlying", r.Name)
		}
		if !venues[a.Venue] || !venues[b.Venue] {
			return fmt.Errorf("route %s needs an account on both venues", r.Name)
		}
		if s.Policy == "funding" && (a.Kind != "perp" || b.Kind != "perp") {
			return errors.New("funding routes need two perpetuals")
		}
		if s.Policy == "carry" && (a.Kind == "perp" || b.Kind != "perp") {
			return errors.New("carry routes buy the coin on a and short a perpetual on b")
		}
		if (s.Policy == "gap" || s.Policy == "move") && (a.Kind == "perp" || b.Kind == "perp") {
			return errors.New("gap and move routes trade coins, not perpetuals")
		}
		for _, m := range []VenueMarket{a, b} {
			fee, ok := s.Fees[m.Venue+":"+m.Kind]
			if !ok || !venueNumber(fee) || fee < 0 || fee > 500 {
				return fmt.Errorf("set fee_bps for %s:%s", m.Venue, m.Kind)
			}
		}
	}
	if len(s.StartRates) > 0 {
		perps := 0
		for _, k := range s.Markets() {
			if m, _ := ParseVenueMarket(k); m.Kind != "perp" {
				continue
			}
			if r, ok := s.StartRates[k]; !ok || !venueNumber(r) || math.Abs(r) > 0.05 {
				return errors.New("start_rates needs an hourly rate for every perpetual of the book")
			}
			perps++
		}
		if s.Policy == "gap" || perps != len(s.StartRates) {
			return errors.New("start_rates may only name the perpetuals of a funding or carry book")
		}
	}
	for i := range s.Lanes {
		l := &s.Lanes[i]
		if l.ToCurrency == "" {
			l.ToCurrency = l.Currency
		}
		if !venues[l.From] || !venues[l.To] || l.From == l.To || !venueCurrencyPattern.MatchString(l.Currency) || !venueCurrencyPattern.MatchString(l.ToCurrency) || !venueNumber(l.FeeFlat, l.FeeBps, l.Minutes, l.Min, l.Max) || l.FeeFlat < 0 || l.FeeBps < 0 || l.FeeBps > 1000 || l.Minutes < 0 || l.Minutes > 43200 || l.Min < 0 || l.Max < 0 || l.Max > 0 && l.Max < l.Min {
			return errors.New("invalid transfer lane")
		}
	}
	if s.Policy == "move" {
		return s.moves()
	}
	return nil
}

// moves checks a move book: buy on A, send the coins over the first lane, sell
// on B. An optional second lane brings the proceeds back.
func (s VenueSpec) moves() error {
	if len(s.Routes) != 1 || len(s.Lanes) < 1 || len(s.Lanes) > 2 {
		return errors.New("a move book has one route, a lane for the coins and optionally one for the proceeds")
	}
	a, _ := ParseVenueMarket(s.Routes[0].A)
	b, _ := ParseVenueMarket(s.Routes[0].B)
	if l := s.Lanes[0]; l.From != a.Venue || l.To != b.Venue || l.Currency != a.Base || l.ToCurrency != a.Base {
		return errors.New("the first lane must carry the coins from a to b")
	}
	if len(s.Lanes) == 2 {
		if l := s.Lanes[1]; l.From != b.Venue || l.To != a.Venue || l.Currency != b.Quote || l.ToCurrency != a.Quote {
			return errors.New("the second lane must bring the proceeds from b back to a")
		}
	}
	for _, x := range s.Accounts {
		if x.Currency == a.Base && x.Amount > 0 {
			return errors.New("a move book starts without coins")
		}
	}
	return nil
}

func (s VenueSpec) Markets() []string {
	set := map[string]bool{}
	for _, r := range s.Routes {
		set[r.A], set[r.B] = true, true
	}
	return venueSorted(set)
}

func venueSorted[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

type VenuePosition struct {
	Qty float64 `json:"qty"`
	Avg float64 `json:"avg"`
	// Before and Changed let a settlement that is published late charge the
	// quantity held at settlement time.
	Before  float64   `json:"before"`
	Changed time.Time `json:"changed"`
}

type VenueLeg struct {
	Market string    `json:"market"`
	Side   int       `json:"side"` // 1 buys, -1 sells
	Qty    float64   `json:"qty"`
	Filled float64   `json:"filled"`
	Value  float64   `json:"value"` // quote currency
	Limit  float64   `json:"limit,omitempty"`
	Due    time.Time `json:"due"`
	Tries  int       `json:"tries"`
	Failed int       `json:"failed"`
}

type VenueOrder struct {
	ID     int64      `json:"id"`
	Route  string     `json:"route"`
	Intent string     `json:"intent"` // open, close or repair
	Dir    int        `json:"dir"`
	At     time.Time  `json:"at"`
	Legs   []VenueLeg `json:"legs"`
}

// VenueHold is one route's matched position. Dir 1 is long A and short B.
type VenueHold struct {
	Dir    int       `json:"dir"`
	Qty    float64   `json:"qty"`
	Opened time.Time `json:"opened"`
	Equity float64   `json:"equity_at_open"`
}

type VenueTransfer struct {
	From       string    `json:"from"`
	To         string    `json:"to"`
	Currency   string    `json:"currency"`
	Amount     float64   `json:"amount"`
	ToCurrency string    `json:"to_currency"`
	Arrives    float64   `json:"arrives"`
	Due        time.Time `json:"due"`
}

type VenueEvent struct {
	At     time.Time      `json:"at"`
	Kind   string         `json:"kind"`
	Route  string         `json:"route,omitempty"`
	Market string         `json:"market,omitempty"`
	Detail map[string]any `json:"detail,omitempty"`
}

type VenueStats struct {
	Funding      float64 `json:"funding"`
	Fees         float64 `json:"fees"`
	Slippage     float64 `json:"slippage"`
	Gas          float64 `json:"gas"`
	TransferFees float64 `json:"transfer_fees"`
	Penalties    float64 `json:"penalties"`
	Turnover     float64 `json:"turnover"`
	Fills        int     `json:"fills"`
	FailedLegs   int     `json:"failed_legs"`
	Repairs      int     `json:"repairs"`
	Trades       int     `json:"trades"`
	Transfers    int     `json:"transfers"`
	Payments     int     `json:"funding_payments"`
	Liquidations int     `json:"liquidations"`
}

type VenueBook struct {
	Book     string    `json:"book"`
	Model    string    `json:"model"`
	Mode     string    `json:"mode"` // forward, replay or history
	Status   string    `json:"status"`
	Revision int64     `json:"revision"`
	Spec     VenueSpec `json:"spec"`
	Dataset  string    `json:"dataset"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end,omitempty"`
	LastSeq  int64     `json:"last_seq"`
	Last     time.Time `json:"last"`
	Error    string    `json:"error,omitempty"`
	Halt     string    `json:"halt,omitempty"`

	Balances  map[string]map[string]float64 `json:"balances"`
	Positions map[string]VenuePosition      `json:"positions"`
	Holds     map[string]VenueHold          `json:"holds"`
	// Exposure is each route's own signed quantity on A and B, so routes that
	// share a market never close each other's position. It counts perpetuals,
	// and for carry also the coins the route bought.
	Exposure map[string][2]float64 `json:"exposure"`
	Orders   []VenueOrder          `json:"orders"`
	Transit  []VenueTransfer       `json:"in_transit"`
	Rates    map[string]VenueRate  `json:"rates"`
	Prices   map[string]float64    `json:"prices"` // last mid or mark per market
	Smooth   map[string]float64    `json:"smoothed_rate_per_hour"`
	Resume   map[string]time.Time  `json:"cooldown_until"`
	OrderID  int64                 `json:"order_id"`

	Capital float64 `json:"capital"`
	Equity  float64 `json:"equity"`
	// Held is what the starting accounts would be worth now if untouched.
	// Profit is measured against it, so a rise in inventory that was there
	// from the start never looks like arbitrage profit.
	Held     float64    `json:"held"`
	Profit   float64    `json:"profit"`
	Peak     float64    `json:"peak"`
	Drawdown float64    `json:"max_drawdown_pct"`
	Stats    VenueStats `json:"stats"`
	Frames   int64      `json:"frames"`
	Hash     string     `json:"sha256"`

	// Quantities consumed within this transfer round survive frame, batch
	// and process boundaries. Each independent paper book owns its own ledger.
	Consumed map[string]map[string]float64 `json:"consumed_depth,omitempty"`
	used     map[string]float64
}

// VenueDecision is everything Strategies may ask for. Prices, balances and
// fills are never supplied by the caller.
type VenueDecision struct {
	Seq    int64   `json:"q"`
	Action string  `json:"do"` // open, close or transfer
	Route  string  `json:"route,omitempty"`
	Dir    int     `json:"dir,omitempty"`
	Qty    float64 `json:"qty,omitempty"`
	Lane   int     `json:"lane,omitempty"`
	Amount float64 `json:"amount,omitempty"`
}

func NewVenueBook(name, mode string, spec VenueSpec, start time.Time) *VenueBook {
	b := &VenueBook{Book: name, Model: VenueModel, Mode: mode, Status: "active", Spec: spec, Start: start,
		Balances: map[string]map[string]float64{}, Positions: map[string]VenuePosition{}, Holds: map[string]VenueHold{}, Exposure: map[string][2]float64{},
		Orders: []VenueOrder{}, Transit: []VenueTransfer{}, Rates: map[string]VenueRate{}, Prices: map[string]float64{}, Smooth: map[string]float64{}, Resume: map[string]time.Time{}}
	for _, a := range spec.Accounts {
		b.credit(a.Venue, a.Currency, a.Amount)
	}
	for k, r := range spec.StartRates {
		b.Smooth[k] = r
	}
	return b
}

func VenueDigest(v any) string {
	raw, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (b *VenueBook) route(name string) (VenueRoute, bool) {
	for _, r := range b.Spec.Routes {
		if r.Name == name {
			return r, true
		}
	}
	return VenueRoute{}, false
}
func (b *VenueBook) credit(venue, currency string, amount float64) {
	if b.Balances[venue] == nil {
		b.Balances[venue] = map[string]float64{}
	}
	v := b.Balances[venue][currency] + amount
	if math.Abs(v) < 1e-10 {
		v = 0
	}
	b.Balances[venue][currency] = v
}
func (b *VenueBook) fee(m VenueMarket) float64 { return b.Spec.Fees[m.Venue+":"+m.Kind] / 1e4 }

// USD converts at the last observed rate. A coin has one value everywhere: the
// average of its latest prices. Valuing it per venue would hide a captured gap
// (sold high, bought low) until the coins were physically moved back. A held
// coin is worth what it sells for, so perpetual prices only stand in when no
// coin price is known.
func (b *VenueBook) USD(currency string) (float64, bool) {
	if currency == "USD" {
		return 1, true
	}
	if r, ok := b.Rates[currency]; ok && r.USD > 0 {
		return r.USD, true
	}
	coins, others := [2]float64{}, [2]float64{}
	for _, k := range venueSorted(b.Prices) {
		m, err := ParseVenueMarket(k)
		if err != nil || m.Base != currency || b.Prices[k] <= 0 {
			continue
		}
		q := 1.0
		if m.Quote != "USD" {
			r, ok := b.Rates[m.Quote]
			if !ok || r.USD <= 0 {
				continue
			}
			q = r.USD
		}
		to := &coins
		if m.Kind == "perp" {
			to = &others
		}
		to[0] += b.Prices[k] * q
		to[1]++
	}
	if coins[1] == 0 {
		coins = others
	}
	if coins[1] == 0 {
		return 0, false
	}
	return coins[0] / coins[1], true
}

func (b *VenueBook) rateFresh(currency string, at time.Time) bool {
	if currency == "USD" {
		return true
	}
	r, ok := b.Rates[currency]
	return ok && r.USD > 0 && at.Sub(r.At) <= time.Duration(b.Spec.RateAgeMin*float64(time.Minute))
}

// Quote returns a usable snapshot: present, two-sided and fresh, with a fresh
// USD rate for its quote currency.
func (b *VenueBook) Quote(f VenueFrame, key string) (VenueSnap, bool) {
	s, ok := f.Snaps[key]
	if !ok || s.Mid() <= 0 || f.At.Sub(s.At) > time.Duration(b.Spec.MaxAgeMS)*time.Millisecond {
		return s, false
	}
	m, err := ParseVenueMarket(key)
	return s, err == nil && b.rateFresh(m.Quote, f.At)
}

// A refreshed quote is not evidence that a counterparty replaced an order.
// Credit only the excess over cumulative simulated fills at that exact price.
// A disappearing and reappearing level does not reset this ledger.
func (b *VenueBook) available(key string, side int, raw []VenueLevel) []VenueLevel {
	if b.Spec.Execution == "" {
		return raw
	}
	used := b.Consumed[fmt.Sprintf("%s/%d", key, side)]
	levels := make([]VenueLevel, 0, len(raw))
	for _, l := range raw {
		if len(levels) > 0 && l[0] == levels[len(levels)-1][0] {
			levels[len(levels)-1][1] += l[1]
		} else {
			levels = append(levels, l)
		}
	}
	for i, l := range levels {
		n := l[1]
		if b.Spec.Execution == "conservative" {
			n *= .5
		}
		levels[i][1] = math.Max(0, n-used[strconv.FormatFloat(l[0], 'g', -1, 64)])
	}
	out := levels[:0]
	for _, l := range levels {
		if l[1] > 1e-12 {
			out = append(out, l)
		}
	}
	return out
}
func (b *VenueBook) consume(key string, levels []VenueLevel, qty float64) {
	if b.Consumed == nil {
		b.Consumed = map[string]map[string]float64{}
	}
	if b.Consumed[key] == nil {
		b.Consumed[key] = map[string]float64{}
	}
	for _, l := range levels {
		n := math.Min(qty, l[1])
		b.Consumed[key][strconv.FormatFloat(l[0], 'g', -1, 64)] += n
		qty -= n
		if qty <= 1e-12 {
			break
		}
	}
}

// A marketable entry must still be fully covered on both sides at the
// execution observation. An exit never waits for a profit target.
func (b *VenueBook) covered(f VenueFrame, x VenueMarket, qty, value float64) bool {
	r := b.Spec.Routes[0]
	y, err := ParseVenueMarket(r.B)
	if err != nil || len(b.Spec.Lanes) < 2 {
		return false
	}
	ask, ok := b.Quote(f, r.A)
	if !ok {
		return false
	}
	bid, ok := b.Quote(f, r.B)
	if !ok {
		return false
	}
	fxA, ok := b.USD(x.Quote)
	if !ok {
		return false
	}
	fxB, ok := b.USD(y.Quote)
	if !ok {
		return false
	}
	lane, back := b.Spec.Lanes[0], b.Spec.Lanes[1]
	out := b.floor(qty*(1-lane.FeeBps/1e4) - lane.FeeFlat)
	if out <= 0 || value*fxA < 50 || value > qty*ask.Mid()*1.006 {
		return false
	}
	got, sale := WalkVenue(b.available(r.B, -1, bid.Bids), -1, out, 0, 0)
	if got+1e-10 < out || sale < out*bid.Mid()*.994 {
		return false
	}
	net := (sale*(1-b.fee(y))*(1-back.FeeBps/1e4)-back.FeeFlat)*fxB - value*(1+b.fee(x))*fxA - ask.Gas - bid.Gas
	return net >= b.Spec.MinEdgeUSD && net >= value*fxA*b.Spec.EntryBps/1e4
}

// WalkVenue fills qty through the visible levels, after skipping what this
// book already consumed in the same observation.
func WalkVenue(levels []VenueLevel, side int, qty, limit, skip float64) (filled, value float64) {
	for _, l := range levels {
		if l[0] <= 0 || l[1] <= 0 || limit > 0 && float64(side)*(l[0]-limit) > 0 {
			if l[0] > 0 && l[1] > 0 {
				break
			}
			continue
		}
		size := l[1]
		if skip > 0 {
			d := math.Min(skip, size)
			skip -= d
			size -= d
		}
		take := math.Min(size, qty-filled)
		if take <= 0 {
			continue
		}
		filled += take
		value += take * l[0]
		if qty-filled <= 1e-12 {
			break
		}
	}
	return
}
func (s VenueSnap) side(side int) []VenueLevel {
	if side > 0 {
		return s.Asks
	}
	return s.Bids
}

// roll gives a reproducible draw in [0,100) for one leg attempt.
func (b *VenueBook) roll(id int64, leg, try int) float64 {
	h := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%d/%d", b.Spec.Seed, id, leg, try)))
	return float64(binary.BigEndian.Uint64(h[:8])>>11) / (1 << 53) * 100
}

// Collateral is the venue's margin currency balance plus open P&L, with the
// gross perpetual notional held against it.
func (b *VenueBook) Collateral(venue, currency string) (equity, notional float64) {
	equity = b.Balances[venue][currency]
	for _, k := range venueSorted(b.Positions) {
		p := b.Positions[k]
		m, _ := ParseVenueMarket(k)
		if m.Venue != venue || m.Quote != currency {
			continue
		}
		mark := b.Prices[k]
		equity += p.Qty * (mark - p.Avg)
		notional += math.Abs(p.Qty) * mark
	}
	return
}

func (b *VenueBook) valuation() (float64, error) {
	total := 0.0
	for _, v := range venueSorted(b.Balances) {
		for _, c := range venueSorted(b.Balances[v]) {
			amount := b.Balances[v][c]
			if amount == 0 {
				continue
			}
			px, ok := b.USD(c)
			if !ok {
				return 0, fmt.Errorf("no USD value for %s on %s yet", c, v)
			}
			total += amount * px
		}
	}
	for _, t := range b.Transit {
		px, ok := b.USD(t.ToCurrency)
		if !ok {
			return 0, fmt.Errorf("no USD value for %s in transit", t.ToCurrency)
		}
		total += t.Arrives * px
	}
	for _, k := range venueSorted(b.Positions) {
		p := b.Positions[k]
		m, _ := ParseVenueMarket(k)
		px, ok := b.USD(m.Quote)
		if !ok {
			return 0, fmt.Errorf("no USD rate for %s", m.Quote)
		}
		total += p.Qty * (b.Prices[k] - p.Avg) * px
	}
	return total, nil
}

// trade moves balances for an executed quantity. value is in quote currency.
func (b *VenueBook) trade(at time.Time, m VenueMarket, side int, qty, value, feeRate float64) {
	key := m.Key()
	fee := value * feeRate
	usd, _ := b.USD(m.Quote)
	b.Stats.Fees += fee * usd
	b.Stats.Turnover += value * usd
	b.credit(m.Venue, m.Quote, -fee)
	if m.Kind != "perp" {
		b.credit(m.Venue, m.Base, float64(side)*qty)
		b.credit(m.Venue, m.Quote, -float64(side)*value)
		return
	}
	p := b.Positions[key]
	if !p.Changed.Equal(at) {
		p.Before, p.Changed = p.Qty, at
	}
	px, signed := value/qty, float64(side)*qty
	if p.Qty != 0 && p.Qty*signed < 0 {
		closing := math.Min(math.Abs(p.Qty), qty)
		dir := 1.0
		if p.Qty < 0 {
			dir = -1
		}
		b.credit(m.Venue, m.Quote, dir*closing*(px-p.Avg))
		if qty > math.Abs(p.Qty)+1e-12 {
			p.Avg = px
		}
	} else {
		p.Avg = (math.Abs(p.Qty)*p.Avg + value) / (math.Abs(p.Qty) + qty)
	}
	p.Qty += signed
	if math.Abs(p.Qty) < 1e-10 {
		p.Qty, p.Avg = 0, 0
	}
	b.Positions[key] = p
}

// Affordable limits a fill to what the venue account can actually support.
func (b *VenueBook) Affordable(m VenueMarket, side int, px, feeRate float64, reduce bool) float64 {
	quote := b.Balances[m.Venue][m.Quote]
	if m.Kind != "perp" {
		if side < 0 {
			return math.Max(0, b.Balances[m.Venue][m.Base])
		}
		// Cash that open perpetuals need as margin cannot buy coins.
		if equity, notional := b.Collateral(m.Venue, m.Quote); notional > 0 {
			quote = math.Min(quote, equity-notional*b.Spec.Initial)
		}
		return math.Max(0, quote/(px*(1+feeRate)))
	}
	if reduce {
		return math.Inf(1)
	}
	equity, notional := b.Collateral(m.Venue, m.Quote)
	return math.Max(0, (equity/b.Spec.Initial-notional)/(px*(1+feeRate/b.Spec.Initial)))
}

func (b *VenueBook) floor(q float64) float64 {
	return math.Floor(q/b.Spec.Step+1e-9) * b.Spec.Step
}

// Step advances the book by one observation, then accepts the decisions made
// on that observation. New orders can only fill on a later one.
func (b *VenueBook) Step(f VenueFrame, decisions []VenueDecision) ([]VenueEvent, error) {
	events, err := b.Advance(f)
	if err != nil {
		return nil, err
	}
	more, err := b.Accept(f, decisions)
	if err != nil {
		return nil, err
	}
	events = append(events, more...)
	b.Seal(f, events)
	return events, nil
}

// Seal chains the observation, its events and the resulting equity.
func (b *VenueBook) Seal(f VenueFrame, events []VenueEvent) {
	b.Hash = VenueDigest([]any{b.Hash, f.Seq, events, b.Equity})
}

func (b *VenueBook) Advance(f VenueFrame) ([]VenueEvent, error) {
	if f.Seq <= b.LastSeq || !b.Last.IsZero() && !f.At.After(b.Last) {
		return nil, errors.New("observations must move forward")
	}
	events := []VenueEvent{}
	emit := func(kind, route, market string, detail map[string]any) {
		events = append(events, VenueEvent{f.At, kind, route, market, detail})
	}
	elapsed := 0.0
	if !b.Last.IsZero() {
		elapsed = f.At.Sub(b.Last).Hours()
	}
	b.used = map[string]float64{}
	for _, c := range venueSorted(f.Rates) {
		if r := f.Rates[c]; venueNumber(r.USD) && r.USD > 0 && !r.At.Before(b.Rates[c].At) {
			b.Rates[c] = r
		}
	}
	for _, k := range b.Spec.Markets() {
		s, ok := f.Snaps[k]
		if !ok || s.mark() <= 0 {
			continue
		}
		b.Prices[k] = s.mark()
		if s.Hours > 0 {
			now := s.Rate / s.Hours
			old, seen := b.Smooth[k]
			if !seen {
				b.Smooth[k] = now
			} else {
				w := math.Exp(-math.Ln2 * elapsed / b.Spec.HalfLife)
				b.Smooth[k] = old*w + now*(1-w)
			}
		}
	}
	// Money in transit lands before anything can spend it.
	kept := []VenueTransfer{}
	for _, t := range b.Transit {
		if t.Due.After(f.At) {
			kept = append(kept, t)
			continue
		}
		b.credit(t.To, t.ToCurrency, t.Arrives)
		emit("transfer_arrived", "", "", map[string]any{"to": t.To, "currency": t.ToCurrency, "amount": t.Arrives})
	}
	b.Transit = kept
	for _, s := range f.Funding {
		p, ok := b.Positions[s.Market]
		if !ok || s.At.After(f.At) || !s.At.After(b.Start) {
			continue
		}
		qty := p.Qty
		if !p.Changed.Before(s.At) {
			qty = p.Before
		}
		if qty == 0 {
			continue
		}
		mark := s.Mark
		if mark <= 0 {
			mark = b.Prices[s.Market]
		}
		m, _ := ParseVenueMarket(s.Market)
		cash := -qty * mark * s.Rate
		b.credit(m.Venue, m.Quote, cash)
		usd, _ := b.USD(m.Quote)
		b.Stats.Funding += cash * usd
		b.Stats.Payments++
		emit("funding", "", s.Market, map[string]any{"rate": s.Rate, "qty": qty, "cash": cash, "settled_at": s.At})
	}
	b.liquidate(f, emit)
	b.fill(f, emit)
	equity, err := b.valuation()
	if err != nil {
		if b.Capital > 0 || b.Mode == "history" {
			return nil, err
		}
		// A forward book simply waits for its first complete observation.
		b.LastSeq, b.Last = f.Seq, f.At
		b.Frames++
		b.Error = err.Error()
		return events, nil
	}
	if b.Capital == 0 {
		if equity <= 0 {
			return nil, errors.New("accounts have no value")
		}
		b.Capital, b.Peak = equity, equity
		b.Error = ""
		emit("started", "", "", map[string]any{"capital": equity})
	}
	b.Equity = equity
	b.Held = 0
	for _, a := range b.Spec.Accounts {
		px, _ := b.USD(a.Currency)
		b.Held += a.Amount * px
	}
	b.Profit = equity - b.Held
	b.Peak = math.Max(b.Peak, b.Capital+b.Profit)
	b.Drawdown = math.Max(b.Drawdown, (1-(b.Capital+b.Profit)/b.Peak)*100)
	if b.Halt == "" && b.Profit < -b.Capital*b.Spec.MaxLossPct/100 {
		b.Halt = "loss limit reached"
		emit("halted", "", "", map[string]any{"reason": b.Halt, "profit": b.Profit})
	}
	b.LastSeq, b.Last = f.Seq, f.At
	b.Frames++
	return events, nil
}

type venueEmit func(kind, route, market string, detail map[string]any)

func (b *VenueBook) liquidate(f VenueFrame, emit venueEmit) {
	checked := map[string]bool{}
	for _, k := range venueSorted(b.Positions) {
		m, _ := ParseVenueMarket(k)
		id := m.Venue + "/" + m.Quote
		if checked[id] {
			continue
		}
		checked[id] = true
		equity, notional := b.Collateral(m.Venue, m.Quote)
		if notional <= 0 || equity > b.Spec.Maintenance*notional {
			continue
		}
		b.Halt = "liquidated on " + m.Venue
		b.Stats.Liquidations++
		for _, j := range venueSorted(b.Positions) {
			p := b.Positions[j]
			o, _ := ParseVenueMarket(j)
			if o.Venue != m.Venue || o.Quote != m.Quote || p.Qty == 0 {
				continue
			}
			side := -1
			if p.Qty < 0 {
				side = 1
			}
			qty := math.Abs(p.Qty)
			value := qty * b.Prices[j]
			usd, _ := b.USD(o.Quote)
			b.Stats.Penalties += value * b.Spec.PenaltyBps / 1e4 * usd
			b.credit(o.Venue, o.Quote, -value*b.Spec.PenaltyBps/1e4)
			b.trade(f.At, o, side, qty, value, b.fee(o))
			emit("liquidated", "", j, map[string]any{"qty": qty, "price": b.Prices[j], "collateral": equity, "maintenance": b.Spec.Maintenance * notional})
		}
		// The other legs are now naked. Flatten every affected route.
		for _, name := range venueSorted(b.Exposure) {
			r, _ := b.route(name)
			a, _ := ParseVenueMarket(r.A)
			c, _ := ParseVenueMarket(r.B)
			ex := b.Exposure[name]
			if a.Kind == "perp" && a.Venue == m.Venue && a.Quote == m.Quote {
				ex[0] = 0
			}
			if c.Kind == "perp" && c.Venue == m.Venue && c.Quote == m.Quote {
				ex[1] = 0
			}
			if ex != b.Exposure[name] {
				b.Exposure[name] = ex
				b.dropOrders(name)
				b.flatten(f, name, r)
			}
		}
	}
}
func (b *VenueBook) dropOrders(route string) {
	kept := []VenueOrder{}
	for _, o := range b.Orders {
		if o.Route != route {
			kept = append(kept, o)
		}
	}
	b.Orders = kept
}

// flatten closes whatever each leg of a route still holds, unmatched or not.
func (b *VenueBook) flatten(f VenueFrame, name string, r VenueRoute) {
	legs := []VenueLeg{}
	for i, k := range []string{r.A, r.B} {
		if q := b.Exposure[name][i]; math.Abs(q) > b.Spec.Step/2 {
			side := -1
			if q < 0 {
				side = 1
			}
			legs = append(legs, VenueLeg{Market: k, Side: side, Qty: math.Abs(q), Due: f.At})
		}
	}
	delete(b.Holds, name)
	if len(legs) > 0 {
		b.OrderID++
		b.Stats.Repairs++
		b.Orders = append(b.Orders, VenueOrder{ID: b.OrderID, Route: name, Intent: "repair", At: f.At, Legs: legs})
	}
}

func (b *VenueBook) fill(f VenueFrame, emit venueEmit) {
	pending := b.Orders
	b.Orders = []VenueOrder{}
	for _, o := range pending {
		waiting := false
		for i := range o.Legs {
			l := &o.Legs[i]
			left := l.Qty - l.Filled
			m, _ := ParseVenueMarket(l.Market)
			// Naked exposure is repaired for as long as it takes. In a gap book
			// the coins are inventory the account wants anyway, so there the
			// repair eventually stops.
			forced := o.Intent == "repair" && (m.Kind == "perp" || b.Spec.Policy == "carry" || l.Tries < 10*b.Spec.Tries)
			if left <= b.Spec.Step/2 || !forced && l.Tries >= b.Spec.Tries {
				continue
			}
			if l.Due.After(f.At) {
				waiting = true
				continue
			}
			s, ok := b.Quote(f, l.Market)
			if !ok {
				// A stale book consumes an attempt, except for repairs, which
				// must keep trying until the exposure is gone.
				if l.Tries++; forced || l.Tries < b.Spec.Tries {
					waiting = true
				}
				continue
			}
			l.Tries++
			if s.Gas > 0 {
				b.gas(m, s.Gas)
			}
			if b.Spec.FailPct > 0 && b.roll(o.ID, i, l.Tries) < b.Spec.FailPct {
				l.Failed++
				b.Stats.FailedLegs++
				emit("leg_failed", o.Route, l.Market, map[string]any{"order": o.ID, "attempt": l.Tries, "intent": o.Intent})
				if forced || l.Tries < b.Spec.Tries {
					waiting = true
				}
				continue
			}
			levels, usedKey := b.available(l.Market, l.Side, s.side(l.Side)), fmt.Sprintf("%s/%d", l.Market, l.Side)
			feeRate := b.fee(m)
			want := left
			if len(levels) > 0 {
				reduce := m.Kind == "perp" && o.Intent != "open"
				// Price the affordability check at the worst visible level.
				worst := levels[len(levels)-1][0]
				if l.Limit > 0 && l.Side > 0 {
					worst = math.Min(worst, l.Limit)
				}
				want = math.Min(want, b.Affordable(m, l.Side, worst, feeRate, reduce))
			}
			got, value := WalkVenue(levels, l.Side, want, l.Limit, b.used[usedKey])
			if b.Spec.Execution != "" {
				if o.Intent == "open" && (got+1e-10 < left || !b.covered(f, m, got, value)) {
					got = 0
				} else if o.Intent == "close" && got > 0 {
					got, value = WalkVenue(levels, l.Side, b.floor(got), l.Limit, 0)
				}
			}
			if got > b.Spec.Step/2 {
				if b.Spec.Execution != "" {
					b.consume(usedKey, levels, got)
				} else {
					b.used[usedKey] += got
				}
				mid := s.Mid()
				usd, _ := b.USD(m.Quote)
				b.Stats.Slippage += float64(l.Side) * (value - got*mid) * usd
				b.trade(f.At, m, l.Side, got, value, feeRate)
				if m.Kind == "perp" || b.Spec.Policy == "carry" {
					r, _ := b.route(o.Route)
					ex, side := b.Exposure[o.Route], 0
					if l.Market == r.B {
						side = 1
					}
					ex[side] += float64(l.Side) * got
					b.Exposure[o.Route] = ex
				}
				l.Filled += got
				l.Value += value
				b.Stats.Fills++
				emit("fill", o.Route, l.Market, map[string]any{"order": o.ID, "intent": o.Intent, "side": l.Side, "qty": got, "price": value / got, "fee": value * feeRate, "currency": m.Quote})
			}
			if l.Qty-l.Filled > b.Spec.Step/2 && (forced || l.Tries < b.Spec.Tries) {
				waiting = true
			}
		}
		if waiting {
			b.Orders = append(b.Orders, o)
			continue
		}
		b.settle(f, o, emit)
	}
}

func (b *VenueBook) gas(m VenueMarket, usdCost float64) {
	usd, ok := b.USD(m.Quote)
	if !ok {
		return
	}
	b.credit(m.Venue, m.Quote, -usdCost/usd)
	b.Stats.Gas += usdCost
}

// settle resolves a finished order. Any quantity that filled on one side only
// is reversed on the venue where it filled.
func (b *VenueBook) settle(f VenueFrame, o VenueOrder, emit venueEmit) {
	r, _ := b.route(o.Route)
	if o.Intent == "repair" {
		left := 0.0
		for _, l := range o.Legs {
			left += l.Qty - l.Filled
		}
		emit("repaired", o.Route, "", map[string]any{"order": o.ID, "unfilled": left})
		b.cool(f, o.Route)
		return
	}
	if b.Spec.Policy == "move" {
		b.moved(f, o, r, emit)
		return
	}
	x, y := o.Legs[0].Filled, o.Legs[1].Filled
	matched := math.Min(x, y)
	if o.Intent == "close" {
		h := b.Holds[o.Route]
		h.Qty -= matched
		if x > y+b.Spec.Step/2 || y > x+b.Spec.Step/2 {
			// Partially closed on one side: close the rest at market.
			b.Stats.Trades++
			emit("legs_mismatched", o.Route, "", map[string]any{"order": o.ID, "a": x, "b": y})
			b.flatten(f, o.Route, r)
			return
		}
		if h.Qty > b.Spec.Step/2 {
			b.Holds[o.Route] = h // nothing or part closed; policy may retry
			return
		}
		delete(b.Holds, o.Route)
		b.Stats.Trades++
		b.cool(f, o.Route)
		emit("closed", o.Route, "", map[string]any{"order": o.ID, "qty": matched})
		return
	}
	if d := math.Abs(x - y); d > b.Spec.Step/2 {
		big := o.Legs[0]
		if y > x {
			big = o.Legs[1]
		}
		b.OrderID++
		b.Stats.Repairs++
		b.Orders = append(b.Orders, VenueOrder{ID: b.OrderID, Route: o.Route, Intent: "repair", At: f.At, Legs: []VenueLeg{{Market: big.Market, Side: -big.Side, Qty: d, Due: f.At}}})
		emit("legs_mismatched", o.Route, "", map[string]any{"order": o.ID, "a": x, "b": y, "reversing": d, "on": big.Market})
	}
	if matched <= b.Spec.Step/2 {
		b.cool(f, o.Route)
		emit("not_filled", o.Route, "", map[string]any{"order": o.ID})
		return
	}
	if b.Spec.Policy == "gap" {
		b.Stats.Trades++
		b.cool(f, o.Route)
		emit("captured", o.Route, "", map[string]any{"order": o.ID, "qty": matched})
		return
	}
	b.Holds[o.Route] = VenueHold{Dir: o.Dir, Qty: matched, Opened: f.At, Equity: b.Equity}
	emit("opened", o.Route, "", map[string]any{"order": o.ID, "qty": matched, "dir": o.Dir})
}

// moved settles the single leg of a move book. Between buying and selling the
// coins are simply owned, with all the price risk that brings.
func (b *VenueBook) moved(f VenueFrame, o VenueOrder, r VenueRoute, emit venueEmit) {
	got := o.Legs[0].Filled
	if o.Intent == "open" {
		if got <= b.Spec.Step/2 {
			b.cool(f, o.Route)
			emit("not_filled", o.Route, "", map[string]any{"order": o.ID})
			return
		}
		b.Holds[o.Route] = VenueHold{Dir: 1, Qty: got, Opened: f.At, Equity: b.Equity}
		emit("opened", o.Route, "", map[string]any{"order": o.ID, "qty": got, "dir": 1})
		return
	}
	m, _ := ParseVenueMarket(r.B)
	if left := b.floor(b.Balances[m.Venue][m.Base]); left > 0 {
		h := b.Holds[o.Route]
		h.Qty = left
		b.Holds[o.Route] = h // policy sells the rest
		return
	}
	delete(b.Holds, o.Route)
	b.Stats.Trades++
	b.cool(f, o.Route)
	emit("closed", o.Route, "", map[string]any{"order": o.ID, "qty": got})
}
func (b *VenueBook) cool(f VenueFrame, route string) {
	b.Resume[route] = f.At.Add(time.Duration(b.Spec.Cooldown * float64(time.Minute)))
}

func (b *VenueBook) Busy(route string) bool {
	for _, o := range b.Orders {
		if o.Route == route {
			return true
		}
	}
	return false
}

// Accept validates decisions independently of whoever made them.
func (b *VenueBook) Accept(f VenueFrame, decisions []VenueDecision) ([]VenueEvent, error) {
	events := []VenueEvent{}
	if len(decisions) > 64 {
		return nil, errors.New("too many decisions for one observation")
	}
	for _, d := range decisions {
		if d.Seq != f.Seq {
			return nil, errors.New("decision belongs to another observation")
		}
		if !venueNumber(d.Qty, d.Amount) {
			return nil, errors.New("invalid decision")
		}
		if d.Action == "transfer" {
			t, err := b.send(f, d)
			if err != nil {
				return nil, err
			}
			events = append(events, VenueEvent{f.At, "transfer_sent", "", "", map[string]any{"from": t.From, "to": t.To, "currency": t.Currency, "amount": t.Amount, "arrives": t.Arrives, "to_currency": t.ToCurrency, "due": t.Due}})
			continue
		}
		r, ok := b.route(d.Route)
		if !ok || b.Busy(d.Route) {
			return nil, fmt.Errorf("route %q is unknown or already has an order", d.Route)
		}
		h, held := b.Holds[d.Route]
		dir, qty := d.Dir, b.floor(d.Qty)
		switch d.Action {
		case "open":
			if held || b.Halt != "" || b.Status != "active" || dir != 1 && dir != -1 || qty <= 0 {
				return nil, errors.New("route cannot open now")
			}
			if (b.Spec.Policy == "carry" || b.Spec.Policy == "move") && dir != 1 {
				return nil, errors.New("this book can only buy the coin on a")
			}
			open := len(b.Holds)
			for _, o := range b.Orders {
				if o.Intent == "open" {
					open++
				}
			}
			if open >= b.Spec.MaxOpen || b.Resume[d.Route].After(f.At) {
				return nil, errors.New("open limit or cooldown reached")
			}
		case "close":
			if !held {
				return nil, errors.New("route has nothing to close")
			}
			dir, qty = -h.Dir, h.Qty
			if b.Spec.Policy == "move" { // only what has arrived can be sold
				m, _ := ParseVenueMarket(r.B)
				if qty = b.floor(b.Balances[m.Venue][m.Base]); qty <= 0 {
					return nil, errors.New("the coins have not arrived")
				}
			}
		default:
			return nil, fmt.Errorf("unknown decision %q", d.Action)
		}
		first := f.At.Add(time.Duration(b.Spec.LatencyMS) * time.Millisecond)
		second := first.Add(time.Duration(b.Spec.LegDelayMS) * time.Millisecond)
		legs := []VenueLeg{{Market: r.A, Side: dir, Qty: qty, Due: first}, {Market: r.B, Side: -dir, Qty: qty, Due: second}}
		if b.Spec.Policy == "move" {
			legs = legs[:1]
			if d.Action == "close" {
				legs[0] = VenueLeg{Market: r.B, Side: -1, Qty: qty, Due: first}
			}
		}
		for i := range legs {
			s, ok := b.Quote(f, legs[i].Market)
			if !ok {
				return nil, fmt.Errorf("no fresh quote for %s", legs[i].Market)
			}
			levels := b.available(legs[i].Market, legs[i].Side, s.side(legs[i].Side))
			got, value := WalkVenue(levels, legs[i].Side, qty, 0, 0)
			if got <= 0 {
				return nil, errors.New("no visible depth")
			}
			m, _ := ParseVenueMarket(legs[i].Market)
			usd, _ := b.USD(m.Quote)
			if d.Action == "open" && value/got*qty*usd > b.Spec.Notional*1.02 {
				return nil, errors.New("order exceeds notional_usd")
			}
			// Hourly history fills at the next close. A limit meant for half a
			// second would miss on ordinary hourly moves and leave one leg open.
			if b.Mode != "history" {
				legs[i].Limit = value / got * (1 + float64(legs[i].Side)*b.Spec.SlipBps/1e4)
			}
		}
		b.OrderID++
		b.Orders = append(b.Orders, VenueOrder{ID: b.OrderID, Route: d.Route, Intent: d.Action, Dir: dir, At: f.At, Legs: legs})
		events = append(events, VenueEvent{f.At, "ordered", d.Route, "", map[string]any{"order": b.OrderID, "intent": d.Action, "dir": dir, "qty": qty}})
	}
	return events, nil
}

func (b *VenueBook) send(f VenueFrame, d VenueDecision) (VenueTransfer, error) {
	if d.Lane < 0 || d.Lane >= len(b.Spec.Lanes) {
		return VenueTransfer{}, errors.New("unknown transfer lane")
	}
	l := b.Spec.Lanes[d.Lane]
	if d.Amount <= 0 || d.Amount < l.Min || l.Max > 0 && d.Amount > l.Max*(1+1e-9) || d.Amount > b.Balances[l.From][l.Currency]+1e-9 {
		return VenueTransfer{}, errors.New("transfer is outside the lane limits or the available balance")
	}
	if equity, notional := b.Collateral(l.From, l.Currency); notional > 0 && equity-d.Amount < notional*b.Spec.Initial {
		return VenueTransfer{}, errors.New("transfer would use margin that open positions need")
	}
	from, ok := b.USD(l.Currency)
	to, ok2 := b.USD(l.ToCurrency)
	if !ok || !ok2 || l.Currency != l.ToCurrency && (!b.rateFresh(l.Currency, f.At) || !b.rateFresh(l.ToCurrency, f.At)) {
		return VenueTransfer{}, errors.New("no current rate for the transfer")
	}
	fee := l.FeeFlat + d.Amount*l.FeeBps/1e4
	net := d.Amount - fee
	if net <= 0 {
		return VenueTransfer{}, errors.New("transfer fee exceeds the amount")
	}
	if l.Currency != l.ToCurrency {
		net *= from / to
	}
	b.credit(l.From, l.Currency, -d.Amount)
	b.Stats.TransferFees += fee * from
	b.Stats.Transfers++
	t := VenueTransfer{l.From, l.To, l.Currency, d.Amount, l.ToCurrency, net, f.At.Add(time.Duration(l.Minutes * float64(time.Minute)))}
	b.Transit = append(b.Transit, t)
	return t, nil
}

// Flat reports that no perpetual, order or transfer is outstanding, and that a
// move book has sold its coins.
func (b *VenueBook) Flat() bool {
	if b.Spec.Policy == "move" && len(b.Holds) > 0 {
		return false
	}
	for _, p := range b.Positions {
		if p.Qty != 0 {
			return false
		}
	}
	return len(b.Orders) == 0 && len(b.Transit) == 0
}

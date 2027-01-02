// Code generated from Trading by sync-paper.sh. DO NOT EDIT.
package venuearb

// What Trading tells Strategies about every market. Strategies holds a
// byte-identical copy (sync-paper.sh).

import "time"

// WideMarket is one row of a sweep. Prices are in the quote currency for one
// coin; sizes are in coins. A venue's own symbol stays in Symbol.
type WideMarket struct {
	Venue  string    `json:"v"`
	Kind   string    `json:"k"`
	Coin   string    `json:"c"`
	Quote  string    `json:"q"`
	Symbol string    `json:"s"`
	Bid    float64   `json:"b"`
	Ask    float64   `json:"a"`
	Rough  bool      `json:"x,omitempty"` // a last or reference price, not a quote
	Unit   float64   `json:"u,omitempty"` // coins per traded unit, e.g. 1000 for 1000PEPE
	Rate   float64   `json:"r,omitempty"` // funding per interval
	Hours  float64   `json:"h,omitempty"`
	Next   time.Time `json:"n,omitzero"`
	Volume float64   `json:"w,omitempty"` // 24 h, quote currency; pool liquidity in USD on chain
}

// Key names a market across the apps. The symbol is included because one venue
// can list the same coin twice, such as PEPE and 1000PEPE.
func (m WideMarket) Key() string {
	return m.Venue + ":" + m.Kind + ":" + m.Coin + "-" + m.Quote + ":" + m.Symbol
}

type WideVenue struct {
	Markets int    `json:"markets"`
	Error   string `json:"error,omitempty"`
}
type WideSweep struct {
	At      time.Time            `json:"at"`
	Markets []WideMarket         `json:"markets"`
	Rates   map[string]VenueRate `json:"rates"`
	Venues  map[string]WideVenue `json:"venues"`
	Coins   int                  `json:"coins"`
	Tokens  int                  `json:"tokens"` // token contracts followed on chain
}

// WideHistory is the average funding actually paid over the last week.
type WideHistory struct {
	Hourly float64 `json:"hourly"` // average rate per hour
	Hours  float64 `json:"hours"`  // time covered
}

// WideNet is one network a venue uses for a coin. In and Out are 1 open,
// -1 closed, 0 not published.
type WideNet struct {
	Address string  `json:"a,omitempty"`
	In      int     `json:"i,omitempty"`
	Out     int     `json:"o,omitempty"`
	Fee     float64 `json:"f,omitempty"` // withdrawal, in coins
}

// WideCoin maps a common network name to its state. "*" means the venue only
// publishes one state for the whole coin.
type WideCoin map[string]WideNet

// WideCheck is everything known about one market right now.
type WideCheck struct {
	Market    WideMarket   `json:"market"`
	Snap      *VenueSnap   `json:"snap,omitempty"`
	Coin      WideCoin     `json:"coin,omitempty"`
	QuoteCoin WideCoin     `json:"quote_coin,omitempty"`
	History   *WideHistory `json:"history,omitempty"`
	Error     string       `json:"error,omitempty"`
}

// SpotTerms are public estimates, never a promise of a private account tier.
type SpotTerms struct {
	Taker float64 `json:"taker_bps"`
	Step  float64 `json:"step"`
}

// Code generated from Trading by sync-paper.sh. DO NOT EDIT.
package ruleengine

import (
	"encoding/json"
	"time"
)

// Portfolio specifications and checkpoints are stored unchanged for Strategies.
// Independent linear perpetuals. Higher scores are long candidates.
// The weights mix centered cross-sectional percentiles, not raw returns.
type crossConfig struct {
	Score      json.RawMessage `json:"score_expr,omitempty"`
	Rotation   *rotationConfig `json:"rotation,omitempty"`
	Reversal   bool            `json:"reversal_filter,omitempty"`
	Long       int             `json:"long_count"`
	Short      int             `json:"short_count"`
	Funding    float64         `json:"funding_weight"`
	Momentum   float64         `json:"momentum_weight"`
	SignalDays int             `json:"momentum_days"`
	History    int             `json:"history_days"`
	Volume     float64         `json:"min_daily_quote"`
	Every      int             `json:"rebalance_days"`
	VolDays    int             `json:"volatility_days"`
	Trend      bool            `json:"trend_filter"`
	Threshold  float64         `json:"short_min_bps,omitempty"`
	Exit       bool            `json:"exit_on_reversal"`
	Delay      int             `json:"delay_bars"`
}

// All thresholds are percentages. Nil disables a bound and zero is a valid bound.
type regimeConfig struct {
	Days       int      `json:"days"`
	Benchmark  string   `json:"benchmark,omitempty"`
	MinReturn  *float64 `json:"min_return_pct,omitempty"`
	MaxReturn  *float64 `json:"max_return_pct,omitempty"`
	MaxVol     *float64 `json:"max_daily_vol_pct,omitempty"`
	MinBreadth *float64 `json:"min_breadth_pct,omitempty"`
	MaxBreadth *float64 `json:"max_breadth_pct,omitempty"`
	MinMarkets int      `json:"min_markets,omitempty"`
	Off        float64  `json:"off_scale"`
}
type regimeState struct {
	Changed bool      `json:"changed,omitempty"`
	At      time.Time `json:"at"`
	Scale   float64   `json:"scale"`
	Reason  string    `json:"reason"`
	Return  *float64  `json:"return_pct,omitempty"`
	Vol     *float64  `json:"daily_vol_pct,omitempty"`
	Breadth *float64  `json:"breadth_pct,omitempty"`
	Markets int       `json:"markets,omitempty"`
}

// A strategy is an independent ranking of the common eligible markets.
// Budgets determine fixed proportions or relative inverse-volatility weights.
type sleeveSpec struct {
	Name      string  `json:"name"`
	Budget    float64 `json:"budget"`
	Funding   float64 `json:"funding_weight"`
	Momentum  float64 `json:"momentum_weight"`
	Days      int     `json:"momentum_days"`
	Direction string  `json:"direction,omitempty"`
}
type allocationConfig struct {
	Floor   *float64     `json:"min_strategy_return_pct,omitempty"`
	Method  string       `json:"method"`
	Window  int          `json:"risk_days"`
	Cap     float64      `json:"max_weight"`
	Target  float64      `json:"target_vol_pct,omitempty"`
	Sleeves []sleeveSpec `json:"sleeves"`
}
type sleeveShare struct {
	Return   float64 `json:"return_pct"`
	Excluded bool    `json:"excluded,omitempty"`
	Name     string  `json:"name"`
	Weight   float64 `json:"weight"`
	Vol      float64 `json:"annual_vol_pct"`
}
type allocationDecision struct {
	At           time.Time     `json:"at"`
	Observations int           `json:"observations"`
	Vol          float64       `json:"annual_vol_pct"`
	Scale        float64       `json:"risk_scale"`
	NetGross     float64       `json:"target_gross"`
	Shares       []sleeveShare `json:"shares"`
}

// Only the minimum accounting state is persisted for each standalone paper
// simulation. The public marks, settlement clock and lot settings are shared.
type sleeveTrack struct {
	Equity   float64            `json:"equity"`
	Midnight float64            `json:"midnight"`
	Returns  []float64          `json:"daily_returns"`
	Qty      map[string]float64 `json:"positions"`
	Weights  map[string]float64 `json:"pending_weights"`
	Due      time.Time          `json:"due"`
}

// Optional extensions to a ranked book. All windows use completed observations.
type rotationConfig struct {
	VolumeWeight float64 `json:"volume_weight"`
	Fast         int     `json:"volume_days"`
	Slow         int     `json:"base_days"`
	Liquidity    int     `json:"liquidity_days"`
	Limit        int     `json:"max_markets"`
	Average      int     `json:"average_days"`
	Benchmark    string  `json:"benchmark,omitempty"`
	Switch       int     `json:"switch_days"`
	Threshold    float64 `json:"switch_pct"`
	Above        float64 `json:"above_long_pct"`
	Below        float64 `json:"below_long_pct"`
	Risk         int     `json:"risk_days"`
	Target       float64 `json:"target_vol_pct"`
	Bars         int     `json:"squeeze_bars"`
	Jump         float64 `json:"squeeze_pct"`
}

type rotationDecision struct {
	At       time.Time `json:"at"`
	Eligible int       `json:"eligible"`
	Return   *float64  `json:"benchmark_pct,omitempty"`
	Long     float64   `json:"target_long"`
	Short    float64   `json:"target_short"`
	Reduced  int       `json:"vol_reductions"`
}

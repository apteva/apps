// Code generated from Trading by sync-paper.sh. DO NOT EDIT.
package ruleengine

// These books deliberately have no portfolio ID, broker, order router or live mode.
// Sizes are in contracts, ratios and rounding lots in underlying units.
import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"time"
)

const hedgeInterval = 4 * time.Hour
const hedgeModel = "paper-basket/1"

type hedgeLeg struct {
	Symbol     string  `json:"symbol"`
	Kind       string  `json:"kind"`
	Ratio      float64 `json:"ratio"`
	Multiplier float64 `json:"multiplier"`
}

func (l hedgeLeg) key() string { return l.Kind + ":" + l.Symbol }

type hedgeGroup struct {
	Name    string     `json:"name"`
	Step    float64    `json:"step"`
	Neutral bool       `json:"neutral"`
	Legs    []hedgeLeg `json:"legs"`
}

// Trading stores an immutable reference. Only Strategies resolves and runs source.
type pythonSpec struct {
	Version string             `json:"version"`
	Window  int                `json:"window"`
	Delay   int                `json:"delay_bars"`
	Params  map[string]float64 `json:"params,omitempty"`
}

// An optional review calendar for static matched pairs. GrossTrigger is
// combined notional divided by equity, checked at each four-hour close.
type staticReview struct {
	Days         int     `json:"days"`
	GrossTrigger float64 `json:"gross_trigger"`
}

type hedgeSpec struct {
	Review      *staticReview     `json:"static_review,omitempty"`
	SpotFee     *float64          `json:"spot_fee_bps,omitempty"`
	Python      *pythonSpec       `json:"python,omitempty"`
	Allocation  *allocationConfig `json:"allocation,omitempty"`
	Regime      *regimeConfig     `json:"regime,omitempty"`
	Cross       *crossConfig      `json:"ranking,omitempty"`
	Capital     float64           `json:"capital"`
	Gross       float64           `json:"gross"`
	Groups      []hedgeGroup      `json:"groups"`
	Policy      string            `json:"policy"`
	Top         int               `json:"top"`
	Days        int               `json:"lookback_days"`
	MinBps      float64           `json:"min_bps"`
	Band        float64           `json:"band_bps"`
	Initial     float64           `json:"initial_margin"`
	Maintenance float64           `json:"maintenance_margin"`
	Fee         float64           `json:"fee_bps"`
	Slip        float64           `json:"slippage_bps"`
}

var pythonVersion = regexp.MustCompile("^[0-9a-f]{64}$")
var hedgeName = regexp.MustCompile("^[A-Za-z0-9_.-]{1,60}$")
var hedgeMarket = regexp.MustCompile("^[A-Z0-9]{2,18}USDT$")

func (s *hedgeSpec) validateExecution() error {
	if s.Top == 0 {
		s.Top = len(s.Groups)
	}
	if s.Days == 0 {
		s.Days = 14
	}
	if s.Initial == 0 {
		s.Initial = .2
	}
	if s.Maintenance == 0 {
		s.Maintenance = .08
	}
	if s.Policy != "rank" && s.Policy != "static" && s.Policy != "funding" || s.Capital < 1 || s.Capital > 1e10 || s.Gross <= 0 || s.Gross > 1 || s.Top < 1 || s.Top > len(s.Groups) || s.Days < 1 || s.Days > 90 || s.Initial > 1 || s.Maintenance <= 0 || s.Maintenance >= s.Initial || s.Fee < 0 || s.Slip < 0 || s.Slip+s.Fee > 500 || s.Band < 0 || s.Band > 10000 || math.Abs(s.MinBps) > 10000 {
		return errors.New("invalid policy, exposure, cost, ranking or margin settings")
	}
	if s.SpotFee != nil && (!finite(*s.SpotFee) || *s.SpotFee < 0 || *s.SpotFee+s.Slip > 500) {
		return errors.New("invalid paper spot fee")
	}
	if r := s.Review; r != nil {
		if s.Policy != "static" || s.Regime != nil || s.Top != len(s.Groups) || r.Days < 1 || r.Days > 365 || !finite(r.GrossTrigger) || r.GrossTrigger <= s.Gross || r.GrossTrigger > 2 {
			return errors.New("static review requires a fixed basket, 1–365 days and gross trigger above target up to 2")
		}
		for _, g := range s.Groups {
			if !g.Neutral || len(g.Legs) != 2 {
				return errors.New("static review requires neutral pairs")
			}
		}
	}
	if (s.Policy == "rank") != (s.Cross != nil) || len(s.Groups) > 100 {
		return errors.New("invalid execution universe")
	}
	if p := s.Python; p != nil {
		if s.Cross == nil || s.Regime != nil || s.Allocation != nil || !pythonVersion.MatchString(p.Version) || p.Window < 1 || p.Window > 1200 || p.Delay < 1 || p.Delay > 5 || len(p.Params) > 64 || hedgeDigest(s.Cross) != hedgeDigest(&crossConfig{}) {
			return errors.New("Python needs a pinned version, 1–1200 bars, delay 1–5 and an empty ranking object")
		}
		for k, v := range p.Params {
			if !hedgeName.MatchString(k) || !finite(v) {
				return errors.New("invalid Python parameter")
			}
		}
	}
	used := map[string]bool{}
	names := map[string]bool{}
	for i := range s.Groups {
		g := &s.Groups[i]
		if !hedgeName.MatchString(g.Name) || names[g.Name] || g.Step < 1e-10 || g.Step > 1e6 || s.Cross == nil && len(g.Legs) < 2 {
			return errors.New("groups require unique names, a base lot and at least two legs")
		}
		if s.Cross != nil && (len(g.Legs) != 1 || g.Neutral || g.Legs[0].Kind != "perp" || g.Legs[0].Ratio != 1) {
			return errors.New("ranked execution needs a linear perpetual per group")
		}
		names[g.Name] = true
		sum := 0.
		var base string
		hasPerp := false
		for j := range g.Legs {
			l := &g.Legs[j]
			if l.Multiplier == 0 {
				l.Multiplier = 1
			}
			if used[l.key()] || !hedgeMarket.MatchString(l.Symbol) || l.Multiplier < 1e-9 || l.Multiplier > 1e9 || math.Abs(l.Ratio) < 1e-6 || math.Abs(l.Ratio) > 1e6 || (l.Kind != "spot" && l.Kind != "perp") || l.Kind == "spot" && (l.Ratio < 0 || l.Multiplier != 1) {
				return errors.New("require distinct USDT markets, valid ratios and multipliers, long-only spot")
			}
			if g.Neutral && base != "" && base != l.Symbol {
				return errors.New("neutral group requires matching underlying")
			}
			used[l.key()] = true
			base = l.Symbol
			sum += l.Ratio
			hasPerp = hasPerp || l.Kind == "perp"
		}
		if !hasPerp || g.Neutral && math.Abs(sum) > 1e-10 {
			return errors.New("require a perpetual leg and zero base imbalance for neutral groups")
		}
	}
	if s.Cross == nil && len(used) > 32 {
		return errors.New("maximum 32 legs per book")
	}
	return nil
}

type hedgeRate struct {
	At    time.Time `json:"at"`
	Rate  float64   `json:"rate"`
	Mark  float64   `json:"mark"`
	Proxy bool      `json:"proxy,omitempty"`
}
type hedgeFrame struct {
	Quote   map[string]float64     `json:"quote_volume,omitempty"`
	At      time.Time              `json:"at"`
	Marks   map[string]float64     `json:"marks"`
	Funding map[string][]hedgeRate `json:"funding,omitempty"`
}
type hedgeFill struct {
	Instrument string  `json:"instrument"`
	Qty        float64 `json:"qty"`
	Price      float64 `json:"price"`
	Cost       float64 `json:"cost"`
}
type hedgeEvent struct {
	Rotation *rotationDecision   `json:"rotation_decision,omitempty"`
	Guards   map[string]bool     `json:"short_blocks,omitempty"`
	Decision *allocationDecision `json:"allocation_decision,omitempty"`
	Regime   *regimeState        `json:"regime,omitempty"`
	Ranks    map[string]float64  `json:"rank_scores,omitempty"`
	Penalty  float64             `json:"stale_penalty,omitempty"`
	Frame    hedgeFrame          `json:"frame"`
	Equity   float64             `json:"equity"`
	Funding  float64             `json:"funding"`
	Payments map[string]float64  `json:"payments,omitempty"`
	Margin   float64             `json:"margin"`
	Cash     float64             `json:"free_cash"`
	Fills    []hedgeFill         `json:"fills,omitempty"`
	Reason   string              `json:"reason,omitempty"`
	Scores   map[string]float64  `json:"score_bps,omitempty"`
}
type hedgeBook struct {
	Memory      string              `json:"python_state,omitempty"`
	Replay      string              `json:"replay_book,omitempty"`
	ReplayHash  string              `json:"replay_sha256,omitempty"`
	Rotation    *rotationDecision   `json:"rotation_decision,omitempty"`
	Guards      map[string]bool     `json:"short_blocks,omitempty"`
	Tracks      []sleeveTrack       `json:"sleeve_history,omitempty"`
	Decision    *allocationDecision `json:"allocation_decision,omitempty"`
	Regime      *regimeState        `json:"regime,omitempty"`
	Ranks       map[string]float64  `json:"rank_scores,omitempty"`
	Weights     map[string]float64  `json:"weights"`
	Due         time.Time           `json:"due"`
	Penalty     float64             `json:"stale_penalty,omitempty"`
	Forced      int                 `json:"stale_exits,omitempty"`
	Trades      int                 `json:"closed_trades,omitempty"`
	Source      string              `json:"source"`
	CloseAfter  time.Time           `json:"close_after"`
	Model       string              `json:"model"`
	Book        string              `json:"book"`
	Spec        hedgeSpec           `json:"spec"`
	Status      string              `json:"status"`
	Start       time.Time           `json:"start"`
	End         time.Time           `json:"end,omitempty"`
	Mode        string              `json:"mode"`
	Last        time.Time           `json:"last"`
	Revision    int64               `json:"revision"`
	Hash        string              `json:"sha256"`
	Error       string              `json:"feed_error,omitempty"`
	Retry       time.Time           `json:"retry_after"`
	Equity      float64             `json:"equity"`
	PricePnL    float64             `json:"price_pnl"`
	Funding     float64             `json:"funding"`
	Payments    int                 `json:"payment_count"`
	Proxy       int                 `json:"proxy_marks"`
	Fees        float64             `json:"fees"`
	Slippage    float64             `json:"slippage"`
	Peak        float64             `json:"peak"`
	DD          float64             `json:"max_drawdown_pct"`
	Margin      float64             `json:"margin"`
	Maintenance float64             `json:"maintenance"`
	Free        float64             `json:"free_cash"`
	Exposure    float64             `json:"gross_notional"`
	Delta       map[string]float64  `json:"base_imbalance"`
	Qty         map[string]float64  `json:"positions"`
	Marks       map[string]float64  `json:"marks"`
	Pending     map[string]float64  `json:"pending"`
	Fills       int                 `json:"fills"`
	Rebalances  int                 `json:"rebalances"`
	Rejections  int                 `json:"rejections"`
	Scores      map[string]float64  `json:"score_bps"`
}

func newHedge(id string, s hedgeSpec, start time.Time) *hedgeBook {
	return &hedgeBook{Source: "Binance spot and USD-M, 4h closes and historical funding", Book: id, Spec: s, Model: hedgeModel, Start: start, Status: "active", Equity: s.Capital, Peak: s.Capital, Qty: map[string]float64{}}
}

// All legs must be present at one observation. Reserve spot principal separately
// from derivatives collateral. Recheck the whole basket before any fill.
func (b *hedgeBook) risk(q map[string]float64) (spot, initial, maintenance, gross float64, delta map[string]float64) {
	delta = map[string]float64{}
	for _, g := range b.Spec.Groups {
		for _, l := range g.Legs {
			units := q[l.key()] * l.Multiplier
			v := math.Abs(units) * b.Marks[l.key()]
			gross += v
			if g.Neutral {
				delta[g.Name] += units
			}
			if l.Kind == "spot" {
				spot += v
			} else {
				initial += v * b.Spec.Initial
				maintenance += v * b.Spec.Maintenance
			}
		}
	}
	return
}
func (b *hedgeBook) snapshot() {
	spot, m, mm, g, d := b.risk(b.Qty)
	b.Margin = m
	b.Maintenance = mm
	b.Free = b.Equity - spot - m
	b.Delta = d
	b.Exposure = g
	b.Peak = math.Max(b.Peak, b.Equity)
	b.DD = math.Max(b.DD, 100*(1-b.Equity/b.Peak))
}
func (b *hedgeBook) execute(target map[string]float64, e *hedgeEvent, force bool) {
	var fills []hedgeFill
	turnover, spotTurnover := 0., 0.
	for _, g := range b.Spec.Groups {
		for _, l := range g.Legs {
			k := l.key()
			diff := target[k] - b.Qty[k]
			if diff == 0 {
				continue
			}
			v := math.Abs(diff) * b.Marks[k] * l.Multiplier
			turnover += v
			feeBps := b.Spec.Fee
			if l.Kind == "spot" && b.Spec.SpotFee != nil {
				spotTurnover += v
				feeBps = *b.Spec.SpotFee
			}
			fills = append(fills, hedgeFill{k, diff, b.Marks[k], v * (feeBps + b.Spec.Slip) / 10000})
		}
	}
	fee, slip := turnover*b.Spec.Fee/10000, turnover*b.Spec.Slip/10000
	if b.Spec.SpotFee != nil {
		fee += spotTurnover * (*b.Spec.SpotFee - b.Spec.Fee) / 10000
	}
	spot, m, _, _, delta := b.risk(target)
	if !force {
		for _, v := range delta {
			if math.Abs(v) > 1e-8 {
				b.Rejections++
				e.Reason = "unbalanced basket rejected"
				return
			}
		}
		if b.Equity-fee-slip < spot+m {
			b.Rejections++
			e.Reason = "insufficient collateral for basket"
			return
		}
	}
	for k, q := range b.Qty {
		if q != 0 && target[k]*q <= 0 {
			b.Trades++
		}
	}
	b.Qty = target
	b.Fees += fee
	b.Slippage += slip
	b.Equity -= fee + slip
	e.Fills = fills
	b.Fills += len(fills)
	if len(fills) > 0 {
		b.Rebalances++
	}
}

// Build a target from information at the decision close only. Carry is
// the signed trailing funding received per group unit, in basis points.
// The signal fixes weights. Convert to contracts only at the delayed fill.
func (b *hedgeBook) contracts() map[string]float64 {
	t := map[string]float64{}
	for _, g := range b.Spec.Groups {
		l := g.Legs[0]
		k := l.key()
		w := b.Weights[k]
		if w == 0 || b.Marks[k] <= 0 {
			continue
		}
		q := math.Copysign(math.Floor(math.Abs(w)*b.Equity/b.Marks[k]/g.Step)*g.Step/l.Multiplier, w)
		if (b.Regime == nil || !b.Regime.Changed) && q*b.Qty[k] > 0 && math.Abs(q-b.Qty[k]) <= math.Abs(q)*b.Spec.Band/10000 {
			q = b.Qty[k]
		}
		if q != 0 {
			t[k] = q
		}
	}
	return t
}

// Mark old positions, settle funding, check maintenance, fill previous
// targets together. Only Strategies decides what to hold next.
func (b *hedgeBook) step(f hedgeFrame, end bool) (hedgeEvent, error) {
	e := hedgeEvent{Frame: f, Payments: map[string]float64{}}
	if b.Status != "active" && b.Status != "closing" || !b.Last.IsZero() && !f.At.Equal(b.Last.Add(hedgeInterval)) || f.At.Unix()%14400 != 0 {
		return e, errors.New("expected next 4h observation on active book")
	}
	var stale []string
	price := 0.
	n, proxy := 0, 0
	for _, g := range b.Spec.Groups {
		for _, l := range g.Legs {
			k := l.key()
			px := f.Marks[k]
			if b.Spec.Cross != nil && px == 0 {
				if b.Qty[k] == 0 {
					continue
				}
				if b.Mode != "history" {
					return e, fmt.Errorf("missing active mark for %s", k)
				}
				px = b.Marks[k]
				stale = append(stale, k)
				e.Penalty += .10 * math.Abs(b.Qty[k]*l.Multiplier) * px
			}
			if !finite(px) || px <= 0 {
				return e, fmt.Errorf("missing price for %s", k)
			}
			held := b.Qty[k] * l.Multiplier
			price += held * (px - b.Marks[k])
			last := f.At.Add(-hedgeInterval)
			for _, r := range f.Funding[k] {
				if l.Kind != "perp" || !r.At.After(last) || r.At.After(f.At) || !finite(r.Mark) || r.Mark <= 0 || !finite(r.Rate) || math.Abs(r.Rate) > 1 {
					return e, errors.New("invalid or duplicate funding event")
				}
				last = r.At
				if held != 0 {
					payment := -held * r.Mark * r.Rate
					e.Payments[k] += payment
					e.Funding += payment
					n++
					if r.Proxy {
						proxy++
					}
				}
			}
		}
	}
	b.Last = f.At
	if len(stale) > 0 {
		// Keep the frame immutable. Mark disappearing historical instruments at the
		// last close with an explicit 10% loss plus ordinary closing costs.
		marks := make(map[string]float64, len(f.Marks)+len(stale))
		for k, v := range f.Marks {
			marks[k] = v
		}
		for _, k := range stale {
			marks[k] = b.Marks[k]
			delete(b.Weights, k)
			delete(b.Pending, k)
		}
		b.Marks = marks
		b.Penalty += e.Penalty
		b.Equity -= e.Penalty
		b.Forced += len(stale)
		e.Reason = "missing historical mark, adverse exit"
	} else {
		b.Marks = f.Marks
	}
	b.Payments += n
	b.Proxy += proxy
	b.PricePnL += price
	b.Funding += e.Funding
	b.Equity += price + e.Funding
	b.snapshot()
	breach := b.Exposure > 0 && b.Free+b.Margin <= b.Maintenance
	if breach || end || b.Status == "closing" && f.At.After(b.CloseAfter) {
		e.Reason = "scheduled exit"
		b.Status = "completed"
		if breach {
			e.Reason = "maintenance breach"
			b.Status = "liquidated"
		}
		b.execute(map[string]float64{}, &e, true)
		b.Pending = nil
		b.Weights = nil
	} else {
		due := !f.At.Before(b.Due)
		if due && b.Weights != nil {
			b.Pending = b.contracts()
			b.Weights = nil
		}
		guardExit := false
		for k := range b.Guards {
			if due && b.Pending[k] < 0 {
				delete(b.Pending, k)
			}
			if b.Qty[k] < 0 {
				guardExit = true
			}
		}
		if guardExit {
			e.Reason = "short protection"
		}
		if (len(stale) > 0 || guardExit) && (!due || b.Pending == nil) {
			kept := map[string]float64{}
			for k, v := range b.Qty {
				if f.Marks[k] > 0 && !(v < 0 && b.Guards[k]) {
					kept[k] = v
				}
			}
			b.execute(kept, &e, true)
		}
		if due && b.Pending != nil {
			b.execute(b.Pending, &e, false)
			b.Pending = nil
		}
		b.snapshot()

	}
	b.snapshot()
	e.Equity = b.Equity
	e.Margin = b.Margin
	e.Cash = b.Free
	return e, nil
}

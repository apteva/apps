package main

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"time"
)

// A book represents one independent, cash-settled linear contract account.
// It has no broker or order_place path. Every quantity is an integer lot.
type contractSpec struct {
	Symbol       string     `json:"symbol"`
	Multiplier   float64    `json:"multiplier"`
	CurrencyRate float64    `json:"currency_rate"`
	Margin       float64    `json:"margin_fraction"`
	Tick         float64    `json:"tick"`
	Cash         float64    `json:"starting_cash"`
	Fee          float64    `json:"fee_per_side"`
	Slip         int        `json:"slippage_ticks"`
	Limit        int        `json:"max_contracts"`
	Source       string     `json:"source"`
	Timeframe    string     `json:"timeframe"`
	Zone         string     `json:"timezone"`
	Start        string     `json:"session_start"`
	Flat         string     `json:"flatten_at"`
	Expiry       *time.Time `json:"expiry,omitempty"`
}

var contractSymbol = regexp.MustCompile("^[A-Z0-9][A-Z0-9.=_-]{0,30}$")

func (c contractSpec) validate() error {
	if !contractSymbol.MatchString(c.Symbol) || c.Multiplier <= 0 || c.CurrencyRate <= 0 || c.Margin <= 0 || c.Margin > 1 || c.Tick <= 0 || c.Cash <= 0 || c.Fee < 0 || c.Slip < 0 || c.Slip > 1000 || c.Limit < 1 || c.Limit > 1000000 {
		return errors.New("invalid contract symbol, multiplier, conversion, tick, margin, cash, cost or position cap")
	}
	if c.Source != "stream" && c.Source != "yahoo_delayed" {
		return errors.New("source must be stream or yahoo_delayed")
	}
	if c.Source == "yahoo_delayed" && c.Timeframe != "5m" {
		return errors.New("delayed feed requires 5m")
	}
	if _, err := time.LoadLocation(c.Zone); err != nil || c.Zone == "" {
		return errors.New("IANA timezone required")
	}
	dur, err := time.ParseDuration(c.Timeframe)
	if err != nil || dur < time.Minute || dur > 24*time.Hour || dur%time.Minute != 0 {
		return errors.New("invalid intraday timeframe")
	}
	for _, v := range []string{c.Start, c.Flat} {
		if t, e := time.Parse("15:04", v); e != nil || v != t.Format("15:04") {
			return errors.New("use HH:MM session times")
		}
	}
	if c.Start == c.Flat {
		return errors.New("empty session")
	}
	return nil
}
func (c contractSpec) session(t time.Time) (string, bool) {
	loc, _ := time.LoadLocation(c.Zone)
	lt := t.In(loc)
	h := lt.Format("15:04")
	ok := h >= c.Start && h < c.Flat
	if c.Start > c.Flat {
		ok = h >= c.Start || h < c.Flat
		if h < c.Flat {
			lt = lt.AddDate(0, 0, -1)
		}
	}
	return lt.Format("2006-01-02"), ok
}

type contractFrame struct {
	At       time.Time                     `json:"at"`
	Source   string                        `json:"source"`
	Open     float64                       `json:"open,omitempty"`
	High     float64                       `json:"high,omitempty"`
	Low      float64                       `json:"low,omitempty"`
	Close    float64                       `json:"close,omitempty"`
	Volume   float64                       `json:"volume,omitempty"`
	Bid      float64                       `json:"bid,omitempty"`
	Ask      float64                       `json:"ask,omitempty"`
	Size     int                           `json:"size,omitempty"`
	Features map[string]map[string]float64 `json:"features,omitempty"`
	Flow     *flowInput                    `json:"flow,omitempty"`
}
type contractIntent struct {
	Side      string  `json:"side"`
	Qty       int     `json:"qty"`
	Stop      float64 `json:"stop,omitempty"`
	Target    float64 `json:"target,omitempty"`
	StopPct   float64 `json:"stop_pct,omitempty"`
	TargetPct float64 `json:"target_pct,omitempty"`
	Reward    float64 `json:"reward_risk,omitempty"`
	Trail     float64 `json:"trail,omitempty"`
	Arm       float64 `json:"activation,omitempty"`
}
type contractLot struct {
	Qty    int     `json:"qty"`
	Price  float64 `json:"price"`
	Stop   float64 `json:"stop"`
	Target float64 `json:"target"`
	Trail  float64 `json:"trail"`
	Arm    float64 `json:"activation"`
	Best   float64 `json:"best"`
}
type contractFill struct {
	At     time.Time `json:"at"`
	Qty    int       `json:"qty"`
	Price  float64   `json:"price"`
	Fee    float64   `json:"fee"`
	PnL    float64   `json:"net_change"`
	Reason string    `json:"reason"`
}
type contractBook struct {
	ID         string          `json:"book"`
	Strategy   int64           `json:"strategy_id"`
	Version    int             `json:"version"`
	Spec       contractSpec    `json:"spec"`
	Status     string          `json:"status"`
	Revision   int64           `json:"revision"`
	Cash       float64         `json:"cash"`
	Equity     float64         `json:"equity"`
	Margin     float64         `json:"margin_used"`
	Lots       []contractLot   `json:"lots"`
	Pending    *contractIntent `json:"pending,omitempty"`
	Closing    bool            `json:"closing"`
	Last       time.Time       `json:"last_at"`
	LastBar    time.Time       `json:"last_bar"`
	Decision   time.Time       `json:"decision_at"`
	Session    string          `json:"session"`
	Entries    int             `json:"entries"`
	Bars       []contractFrame `json:"bars,omitempty"`
	Checkpoint map[string]any  `json:"checkpoint,omitempty"`
	Flow       flowState       `json:"flow"`
	Note       string          `json:"note,omitempty"`
	Fills      []contractFill  `json:"recent_fills,omitempty"`
}

func (b *contractBook) pos() int {
	n := 0
	for _, l := range b.Lots {
		n += l.Qty
	}
	return n
}
func (b *contractBook) mark(price float64) {
	mult := b.Spec.Multiplier * b.Spec.CurrencyRate
	b.Equity = b.Cash
	for _, l := range b.Lots {
		b.Equity += (price - l.Price) * float64(l.Qty) * mult
	}
	b.Margin = math.Abs(float64(b.pos())) * price * mult * b.Spec.Margin
}
func (b *contractBook) intent(i *contractIntent) error {
	if i == nil {
		return nil
	}
	if i.Side == "flatten" {
		b.Pending = nil
		b.Closing = len(b.Lots) > 0
		return nil
	}
	if b.Status != "active" || b.Closing || b.Pending != nil || b.pos() != 0 || i.Qty < 1 || i.Qty > b.Spec.Limit || (i.Side != "buy" && i.Side != "sell") {
		return errors.New("ineligible paper entry or contract cap exceeded")
	}
	if i.Stop < 0 || i.Target < 0 || i.StopPct < 0 || i.StopPct >= 1 || i.TargetPct < 0 || i.TargetPct >= 1 || i.Trail < 0 || i.Trail >= 1 || i.Arm < 0 || i.Reward < 0 || i.Stop*i.StopPct != 0 || i.Target*i.TargetPct != 0 || i.Reward > 0 && (i.Stop+i.StopPct == 0 || i.Target+i.TargetPct != 0) {
		return errors.New("invalid bracket")
	}
	b.Pending = i
	return nil
}
func (c contractSpec) round(p float64) float64 { return math.Round(p/c.Tick) * c.Tick }
func (b *contractBook) deal(at time.Time, n int, px, gross float64, why string) contractFill {
	fee := math.Abs(float64(n)) * b.Spec.Fee
	b.Cash += gross - fee
	f := contractFill{at, n, px, fee, gross - fee, why}
	b.Fills = append(b.Fills, f)
	if len(b.Fills) > 50 {
		b.Fills = b.Fills[len(b.Fills)-50:]
	}
	return f
}

// A bracket belongs to a filled lot. Reducing the lot reduces both siblings;
// no orphan sibling or partial entry can reverse the position.
func (b *contractBook) match(f contractFrame, force bool) []contractFill {
	c := b.Spec
	slip := float64(c.Slip) * c.Tick
	mult := c.Multiplier * c.CurrencyRate
	cap := f.Size
	if cap == 0 {
		cap = c.Limit
	}
	b.mark((f.Bid + f.Ask) / 2)
	if force || b.Equity < b.Margin || b.Closing {
		b.Closing = true
		b.Pending = nil
	}
	var out []contractFill
	if i := b.Pending; i != nil {
		sign := 1
		px := c.round(f.Ask + slip)
		if i.Side == "sell" {
			sign = -1
			px = c.round(f.Bid - slip)
		}
		s := float64(sign)
		stop, target := c.round(i.Stop), c.round(i.Target)
		if i.StopPct > 0 {
			stop = c.round(px * (1 - s*i.StopPct))
		}
		if i.TargetPct > 0 {
			target = c.round(px * (1 + s*i.TargetPct))
		}
		if i.Reward > 0 {
			target = c.round(px + (px-stop)*i.Reward)
		}
		n := min(cap, i.Qty)
		if px <= 0 || ((i.Stop+i.StopPct) > 0 && (stop <= 0 || s*(px-stop) <= 0)) || ((i.Target+i.TargetPct+i.Reward) > 0 && (target <= 0 || s*(target-px) <= 0)) {
			b.Note = "entry canceled: gap through bracket"
			b.Pending = nil
		} else if float64(n)*(px*mult*c.Margin+c.Fee+math.Abs(px-(f.Bid+f.Ask)/2)*mult) > b.Equity-b.Margin {
			b.Note = "entry rejected: margin"
			b.Pending = nil
		} else {
			if len(b.Lots) == 0 {
				b.Entries++
			}
			b.Lots = append(b.Lots, contractLot{sign * n, px, stop, target, i.Trail, i.Arm, px})
			out = append(out, b.deal(f.At, sign*n, px, 0, "entry"))
			cap -= n
			i.Qty -= n
			if i.Qty == 0 {
				b.Pending = nil
			}
		}
	}
	kept := b.Lots[:0]
	for _, l := range b.Lots {
		s := math.Copysign(1, float64(l.Qty))
		touch := f.Bid
		if s < 0 {
			touch = f.Ask
		}
		if s*(touch-l.Best) > 0 {
			l.Best = touch
		}
		if l.Trail > 0 && s*(l.Best-l.Price) >= l.Price*l.Arm {
			trail := c.round(l.Best * (1 - s*l.Trail))
			if l.Stop == 0 || s*(trail-l.Stop) > 0 {
				l.Stop = trail
			}
		}
		why := ""
		px := c.round(touch - s*slip)
		switch {
		case b.Closing:
			why = "flatten"
		case l.Stop > 0 && s*(touch-l.Stop) <= 0:
			why = "stop"
		case l.Target > 0 && s*(touch-l.Target) >= 0:
			why = "target"
			px = l.Target
		}
		if why != "" {
			b.Pending = nil
			n := min(cap, int(math.Abs(float64(l.Qty)))) * int(s)
			if n != 0 {
				out = append(out, b.deal(f.At, -n, px, (px-l.Price)*float64(n)*mult, why))
				l.Qty -= n
				cap -= int(math.Abs(float64(n)))
			}
			if why == "stop" && l.Qty != 0 {
				b.Closing = true
			}
		}
		if l.Qty != 0 {
			kept = append(kept, l)
		}
	}
	b.Lots = kept
	if len(kept) == 0 {
		b.Closing = false
	}
	b.mark((f.Bid + f.Ask) / 2)
	return out
}
func (b *contractBook) observe(f contractFrame, now time.Time) ([]contractFill, error) {
	c := b.Spec
	if len(f.Source) > 256 || f.Source == "" || f.At.After(now) || !f.At.After(b.Last) || f.Size < 0 {
		return nil, errors.New("source and increasing nonfuture timestamps required")
	}
	dur, _ := time.ParseDuration(c.Timeframe)
	if f.Close != 0 && (f.Open <= 0 || f.Close <= 0 || f.Volume < 0 || f.Low <= 0 || f.High < math.Max(f.Open, f.Close) || f.Low > math.Min(f.Open, f.Close) || (!b.LastBar.IsZero() && f.At.Sub(b.LastBar) < dur)) {
		return nil, errors.New("invalid or overlapping contract candle")
	}
	if f.Bid <= 0 || f.Ask < f.Bid || math.Abs(c.round(f.Bid)-f.Bid) > 1e-7 || math.Abs(c.round(f.Ask)-f.Ask) > 1e-7 {
		return nil, errors.New("require positive tick-aligned bid and ask")
	}
	day, inside := c.session(f.At)
	if len(f.Features) > 32 {
		return nil, errors.New("too many feature groups")
	}
	fields := 0
	for name, values := range f.Features {
		if name == "" || len(name) > 100 || values == nil {
			return nil, errors.New("invalid feature")
		}
		fields += len(values)
		for field := range values {
			if len(field) > 100 || field == "" {
				return nil, errors.New("invalid field")
			}
		}
	}
	if fields > 128 {
		return nil, errors.New("too many feature fields")
	}
	expired := c.Expiry != nil && !f.At.Before(*c.Expiry)
	newDay := day != b.Session
	if newDay {
		b.Entries = 0
		b.Session = day
		b.Flow = flowState{}
	}
	if f.Flow != nil {
		if b.Flow.Last.IsZero() {
			loc, _ := time.LoadLocation(c.Zone)
			if f.At.Add(-dur).In(loc).Format("15:04:05") != c.Start+":00" {
				return nil, errors.New("raw flow must start at session open")
			}
		}
		if len(f.Features) > 0 && f.Features["flow"] != nil {
			return nil, errors.New("supply either raw flow or computed flow")
		}
		if !b.Flow.Last.IsZero() && !b.Flow.Last.Equal(f.At.Add(-dur)) {
			return nil, errors.New("missing flow interval; restart with a complete session")
		}
		if f.Close == 0 || !inside {
			return nil, errors.New("flow needs an in-session completed candle")
		}
		state := b.Flow
		data, err := state.add(f.At, dur, *f.Flow)
		if err != nil {
			return nil, err
		}
		if f.Features == nil {
			f.Features = map[string]map[string]float64{}
		}
		state.Last = f.At
		b.Flow = state
		f.Features["flow"] = data
		f.Flow = nil
	}
	if expired {
		b.Status = "expired"
	}
	force := newDay || expired || b.Status != "active" || f.At.Sub(b.Last) > 2*dur
	var fills []contractFill
	if c.Source == "yahoo_delayed" && f.Close > 0 {
		fills = b.delayed(f, force, dur)
	} else {
		fills = b.match(f, force || !inside)
	}
	b.Last = f.At
	if f.Close > 0 {
		b.LastBar = f.At
		b.Bars = append(b.Bars, f)
		if len(b.Bars) > 1500 {
			b.Bars = b.Bars[len(b.Bars)-1500:]
		}
		if !inside || expired || b.Status != "active" || b.Pending != nil {
			b.Decision = f.At
		}
	}
	return fills, nil
}
func (b *contractBook) roll(spec contractSpec) error {
	if b.pos() != 0 || b.Pending != nil || spec.Symbol == b.Spec.Symbol || spec.Timeframe != b.Spec.Timeframe || spec.Zone != b.Spec.Zone || spec.Cash != b.Spec.Cash {
		return fmt.Errorf("roll needs a flat book, new symbol and unchanged clock and starting cash")
	}
	if err := spec.validate(); err != nil {
		return err
	}
	b.Spec = spec
	b.Bars = nil
	b.Flow = flowState{}
	b.Checkpoint = nil
	b.LastBar = time.Time{}
	b.Decision = time.Time{}
	b.Status = "paused"
	b.Note = "rolled; resume explicitly"
	return nil
}

// Delayed candles carry no executable quotes. Use the subsequent open for
// market orders and resolve touches conservatively, stop before target.
// This model is never used for the bid/ask stream.
func (b *contractBook) delayed(f contractFrame, force bool, dur time.Duration) []contractFill {
	start := f.At.Add(-dur)
	q := contractFrame{At: start, Bid: f.Open, Ask: f.Open}
	_, open := b.Spec.session(start)
	if force || !open {
		b.Pending = nil
	}
	fills := b.match(q, force || !open)
	// Do not infer the order of intrabar extremes for a trailing exit.
	for _, l := range b.Lots {
		stop, target := l.Stop, l.Target
		if stop > 0 && ((l.Qty > 0 && f.Low <= stop) || (l.Qty < 0 && f.High >= stop)) {
			q.Bid, q.Ask = stop, stop
		} else if target > 0 && ((l.Qty > 0 && f.High >= target) || (l.Qty < 0 && f.Low <= target)) {
			q.Bid, q.Ask = target, target
		} else {
			continue
		}
		q.At = f.At
		fills = append(fills, b.match(q, false)...)
		break
	}
	_, inside := b.Spec.session(f.At)
	return append(fills, b.match(f, !inside)...)
}

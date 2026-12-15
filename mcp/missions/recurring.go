package main

import (
	"errors"
	"fmt"
	"time"
)

// Recurring limits are opt-in. The ledger contains UTC hour buckets, so
// windows use complete UTC calendar days. Never reset a lifetime counter.
type RecurringBudget struct {
	Period   string  `json:"period"`
	Tokens   int64   `json:"tokens,omitempty"`
	USD      float64 `json:"usd,omitempty"`
	HardStop bool    `json:"hard_stop,omitempty"`
}
type PeriodUsage struct {
	RecurringBudget
	From       string  `json:"from"`
	Until      string  `json:"until"`
	TokensUsed int64   `json:"tokens_used"`
	Spent      float64 `json:"spent_usd"`
	Over       bool    `json:"over"`
}

func (r *RecurringBudget) validate() error {
	if r == nil {
		return nil
	}
	if r.Period != "day" && r.Period != "week" && r.Period != "month" || r.Tokens < 0 || r.USD < 0 || r.Tokens == 0 && r.USD == 0 {
		return errors.New("choose a day, week or month with a positive token or USD cap")
	}
	return nil
}
func periodBounds(period string, t time.Time) (time.Time, time.Time) {
	y, m, d := t.UTC().Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	switch period {
	case "week":
		start = start.AddDate(0, 0, -(int(start.Weekday())+6)%7)
		return start, start.AddDate(0, 0, 7)
	case "month":
		start = start.AddDate(0, 0, 1-d)
		return start, start.AddDate(0, 1, 0)
	default:
		return start, start.AddDate(0, 0, 1)
	}
}
func (s *store) periodUsage(m *Mission, now time.Time) (*PeriodUsage, error) {
	if m.Recurring == nil {
		return nil, nil
	}
	from, to := periodBounds(m.Recurring.Period, now)
	p := &PeriodUsage{RecurringBudget: *m.Recurring, From: from.Format(time.RFC3339), Until: to.Format(time.RFC3339)}
	err := s.db.QueryRow("SELECT COALESCE(SUM(tokens),0),COALESCE(SUM(cost_usd),0) FROM mission_usage_hours WHERE mission_id=? AND hour>=? AND hour<?", m.ID, from.Format(hourLayout), to.Format(hourLayout)).Scan(&p.TokensUsed, &p.Spent)
	if err != nil {
		return nil, err
	}
	p.Over = p.Tokens > 0 && p.TokensUsed >= p.Tokens || p.USD > 0 && p.Spent >= p.USD
	return p, nil
}
func (b *Budget) periodHold() bool {
	return b != nil && b.Period != nil && b.Period.HardStop && b.Period.Over
}
func (p *PeriodUsage) text() string {
	s := "UTC " + p.Period + " through " + p.Until
	if p.Tokens > 0 {
		s += fmt.Sprintf(", %d of %d tokens", p.TokensUsed, p.Tokens)
	}
	if p.USD > 0 {
		s += fmt.Sprintf(", %s of %s measured", money(p.Spent), money(p.USD))
	}
	if p.HardStop {
		s += ", hard stop with operator resume"
	}
	return s
}
func recurringSchema() any {
	return object([]string{"period"}, map[string]any{
		"period": options("day", "week", "month", "off"), "tokens": field("integer", "Positive token cap"), "usd": field("number", "Positive measured USD cap"), "hard_stop": field("boolean", "Hold for operator resume when exhausted. Only if explicitly requested."),
	})
}

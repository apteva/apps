package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A budget is a target the team is responsible for, not a wall. The app
// counts what the team uses, tells the team where it stands in every reply,
// and stops a mission at its budget only when the operator asked for that.

const hourLayout = "2006-01-02T15"

// Budget is where a mission stands against its targets.
type Budget struct {
	Period       *PeriodUsage `json:"recurring,omitempty"`
	BudgetTokens int64        `json:"budget_tokens"`
	TokensUsed   int64        `json:"tokens_used"`
	TokensCached int64        `json:"tokens_cached"`
	BudgetUSD    float64      `json:"budget_usd"`
	SpentUSD     float64      `json:"spent_usd"`
	SpendKnown   bool         `json:"spend_known"`
	// UsedPercent is how much of the total is used, on the measure that is
	// furthest along. Measured is false when no total can be measured.
	UsedPercent int  `json:"used_percent"`
	Measured    bool `json:"measured"`
	Over        bool `json:"over"`
	HardStop    bool `json:"hard_stop"`

	PaceAmount float64 `json:"pace_amount"`
	PaceUnit   string  `json:"pace_unit,omitempty"`
	PaceWindow string  `json:"pace_window,omitempty"`
	PaceUsed   float64 `json:"pace_used"`
	PaceOver   bool    `json:"pace_over"`

	// ProjectedTokens and ProjectedUSD say where the mission ends at the
	// current use per percent done; zero until enough is done to tell.
	ProjectedTokens int64   `json:"projected_tokens,omitempty"`
	ProjectedUSD    float64 `json:"projected_usd,omitempty"`

	// Line is the one sentence agents read in every reply.
	Line string `json:"line"`

	marks        int
	paceNotified string
}

type BudgetInput struct {
	BudgetTokens int64
	PaceAmount   float64
	PaceUnit     string
	PaceWindow   string
	HardStop     bool
}

func (in *BudgetInput) clean(usd float64) error {
	if usd == 0 && in.BudgetTokens == 0 {
		in.HardStop = false
	}
	in.PaceUnit, in.PaceWindow = strings.ToLower(strings.TrimSpace(in.PaceUnit)), strings.ToLower(strings.TrimSpace(in.PaceWindow))
	if in.BudgetTokens < 0 || in.PaceAmount < 0 {
		return errors.New("budgets cannot be negative")
	}
	if in.PaceUnit == "" {
		in.PaceUnit = "tokens"
	}
	if in.PaceWindow == "" {
		in.PaceWindow = "hour"
	}
	if in.PaceUnit != "tokens" && in.PaceUnit != "usd" {
		return errors.New("pace_unit must be tokens or usd")
	}
	if in.PaceWindow != "hour" && in.PaceWindow != "day" {
		return errors.New("pace_window must be hour or day")
	}
	return nil
}

// AgentUsage is what one agent used on a mission.
type AgentUsage struct {
	AgentID int64   `json:"agent_id"`
	Tokens  int64   `json:"tokens"`
	Cached  int64   `json:"cached"`
	CostUSD float64 `json:"cost_usd"`
	Calls   int64   `json:"calls"`
}

func writeBudget(db interface {
	Exec(string, ...any) (sql.Result, error)
}, missionID int64, in BudgetInput) error {
	_, err := db.Exec(`INSERT INTO mission_budgets (mission_id,budget_tokens,pace_amount,pace_unit,pace_window,hard_stop) VALUES (?,?,?,?,?,?)
		ON CONFLICT(mission_id) DO UPDATE SET budget_tokens=excluded.budget_tokens,pace_amount=excluded.pace_amount,
		pace_unit=excluded.pace_unit,pace_window=excluded.pace_window,hard_stop=excluded.hard_stop`,
		missionID, in.BudgetTokens, in.PaceAmount, in.PaceUnit, in.PaceWindow, b2i(in.HardStop))
	return err
}

func (s *store) setBudgetMarks(missionID int64, marks int, paceNotified string) error {
	_, err := s.db.Exec(`INSERT INTO mission_budgets (mission_id,marks,pace_notified) VALUES (?,?,?)
		ON CONFLICT(mission_id) DO UPDATE SET marks=excluded.marks,pace_notified=excluded.pace_notified`, missionID, marks, paceNotified)
	return err
}

// usagePass is what one watch pass found, split by agent and by hour.
type usagePass struct {
	ByAgent map[int64]*AgentUsage
	ByHour  map[string]*AgentUsage
}

// Keep the cursor, deduplication window and usage in one transaction.
func (s *store) recordUsage(missionID int64, found spend, now time.Time, activity string, window usageWindow) error {
	pass := found.Usage
	raw, err := json.Marshal(window)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE missions SET spent_usd=spent_usd+?,spend_known=MAX(spend_known,?),spend_unpriced=MAX(spend_unpriced,?),spend_scanned_at=?,
		last_activity_at=CASE WHEN ?>last_activity_at THEN ? ELSE last_activity_at END WHERE id=?`, found.Total, b2i(found.Priced > 0), b2i(found.Unpriced > 0), now.Format(time.RFC3339Nano), activity, activity, missionID); err != nil {
		return err
	}
	var tokens, cached int64
	for agentID, use := range pass.ByAgent {
		tokens += use.Tokens
		cached += use.Cached
		if _, err := tx.Exec(`INSERT INTO mission_usage (mission_id,agent_id,tokens,cached,cost_usd,calls) VALUES (?,?,?,?,?,?)
			ON CONFLICT(mission_id,agent_id) DO UPDATE SET tokens=tokens+excluded.tokens,cached=cached+excluded.cached,
			cost_usd=cost_usd+excluded.cost_usd,calls=calls+excluded.calls`, missionID, agentID, use.Tokens, use.Cached, use.CostUSD, use.Calls); err != nil {
			return err
		}
	}
	for hour, use := range pass.ByHour {
		if _, err := tx.Exec(`INSERT INTO mission_usage_hours (mission_id,hour,tokens,cost_usd) VALUES (?,?,?,?)
			ON CONFLICT(mission_id,hour) DO UPDATE SET tokens=tokens+excluded.tokens,cost_usd=cost_usd+excluded.cost_usd`, missionID, hour, use.Tokens, use.CostUSD); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO mission_budgets (mission_id,tokens_used,tokens_cached,usage_window) VALUES (?,?,?,?)
		ON CONFLICT(mission_id) DO UPDATE SET tokens_used=tokens_used+excluded.tokens_used,tokens_cached=tokens_cached+excluded.tokens_cached,
        usage_window=excluded.usage_window`, missionID, tokens, cached, string(raw)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) usageByAgent(missionID int64) (map[int64]AgentUsage, error) {
	rows, err := s.db.Query(`SELECT agent_id,tokens,cached,cost_usd,calls FROM mission_usage WHERE mission_id=?`, missionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]AgentUsage{}
	for rows.Next() {
		var use AgentUsage
		if err := rows.Scan(&use.AgentID, &use.Tokens, &use.Cached, &use.CostUSD, &use.Calls); err != nil {
			return nil, err
		}
		out[use.AgentID] = use
	}
	return out, rows.Err()
}

// budget reads where the mission stands at the given moment.
func (s *store) budget(m *Mission, now time.Time) (*Budget, error) {
	b := &Budget{BudgetUSD: m.BudgetUSD, SpentUSD: m.SpentUSD, SpendKnown: m.SpendKnown, PaceUnit: "tokens", PaceWindow: "hour"}
	var hard int
	err := s.db.QueryRow(`SELECT budget_tokens,pace_amount,pace_unit,pace_window,hard_stop,tokens_used,tokens_cached,marks,pace_notified
		FROM mission_budgets WHERE mission_id=?`, m.ID).Scan(&b.BudgetTokens, &b.PaceAmount, &b.PaceUnit, &b.PaceWindow, &hard, &b.TokensUsed, &b.TokensCached, &b.marks, &b.paceNotified)
	if err != nil && !strings.Contains(err.Error(), "no rows") {
		return nil, err
	}
	b.HardStop = hard == 1
	if b.BudgetTokens > 0 {
		b.Measured = true
		b.UsedPercent = int(b.TokensUsed * 100 / b.BudgetTokens)
	}
	if b.BudgetUSD > 0 && b.SpendKnown {
		b.Measured = true
		if pct := int(b.SpentUSD * 100 / b.BudgetUSD); pct > b.UsedPercent {
			b.UsedPercent = pct
		}
	}
	b.Over = b.Measured && b.UsedPercent >= 100
	if b.PaceAmount > 0 {
		prefix := now.UTC().Format(hourLayout)
		if b.PaceWindow == "day" {
			prefix = now.UTC().Format("2006-01-02")
		}
		var tokens int64
		var cost float64
		if err := s.db.QueryRow(`SELECT COALESCE(SUM(tokens),0),COALESCE(SUM(cost_usd),0) FROM mission_usage_hours WHERE mission_id=? AND hour LIKE ?`, m.ID, prefix+"%").Scan(&tokens, &cost); err != nil {
			return nil, err
		}
		b.PaceUsed = float64(tokens)
		if b.PaceUnit == "usd" {
			b.PaceUsed = cost
		}
		b.PaceOver = b.PaceUsed >= b.PaceAmount
	}
	if m.Percent >= 5 && m.Percent < 100 {
		b.ProjectedTokens = b.TokensUsed * 100 / int64(m.Percent)
		if b.SpendKnown {
			b.ProjectedUSD = b.SpentUSD * 100 / float64(m.Percent)
		}
	}
	b.Period, err = s.periodUsage(m, now)
	if err != nil {
		return nil, err
	}
	b.Line = b.line(m)
	return b, nil
}

// paceKey names the current pace window, so a reminder goes out once per window.
func (b *Budget) paceKey(now time.Time) string {
	if b.PaceWindow == "day" {
		return now.UTC().Format("2006-01-02")
	}
	return now.UTC().Format(hourLayout)
}

func count(n int64) string {
	switch {
	case n >= 1_000_000:
		return strings.TrimSuffix(strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1_000_000), "0"), ".") + "M"
	case n >= 10_000:
		return fmt.Sprintf("%dk", n/1000)
	}
	return fmt.Sprintf("%d", n)
}

func (b *Budget) paceText() string {
	if b.PaceAmount <= 0 {
		return ""
	}
	window := "this hour"
	if b.PaceWindow == "day" {
		window = "today"
	}
	if b.PaceUnit == "usd" {
		return fmt.Sprintf("%s %s of %s", window, money(b.PaceUsed), money(b.PaceAmount))
	}
	return fmt.Sprintf("%s %s of %s tokens", window, count(int64(b.PaceUsed)), count(int64(b.PaceAmount)))
}

func (b *Budget) line(m *Mission) string {
	parts := []string{}
	if b.BudgetTokens > 0 {
		parts = append(parts, fmt.Sprintf("%s of %s tokens used (%d%%)", count(b.TokensUsed), count(b.BudgetTokens), b.TokensUsed*100/b.BudgetTokens))
	} else if b.TokensUsed > 0 {
		parts = append(parts, count(b.TokensUsed)+" tokens used")
	}
	if b.BudgetUSD > 0 && b.SpendKnown {
		parts = append(parts, fmt.Sprintf("%s of %s spent (%d%%)", money(b.SpentUSD), money(b.BudgetUSD), int(b.SpentUSD*100/b.BudgetUSD)))
	} else if b.SpendKnown && b.SpentUSD > 0 {
		parts = append(parts, money(b.SpentUSD)+" spent")
	}
	if len(parts) == 0 {
		parts = append(parts, "no usage recorded yet")
	}
	if m.Mode == continuous {
		parts = append(parts, "health "+m.Health)
	} else {
		parts = append(parts, fmt.Sprintf("mission %d%% done", m.Percent))
	}
	if b.Period != nil {
		parts = append(parts, b.Period.text())
	}
	if pace := b.paceText(); pace != "" {
		parts = append(parts, pace)
	}
	line := "Budget: " + strings.Join(parts, "; ") + "."
	switch {
	case b.periodHold():
		line += " Recurring compute cap reached. Stop until the operator resumes this mission."
	case b.Over && b.HardStop:
		line += " Budget hold. Stop work now. The operator has been notified. Do not investigate or submit another report."
	case b.Over && m.Mode == continuous:
		line += " The lifetime budget is used up. Explain the additional usage needed for continued coverage."
	case b.Over:
		line += " The mission is over its budget: finish with what is essential, or report what more is needed and why."
	case m.Mode != continuous && b.Measured && b.UsedPercent > m.Percent+20:
		line += " Spend is running ahead of progress: slow down and keep fewer agents active."
	case b.PaceOver:
		line += " The pace for this window is used up: wait where you can."
	}
	if b.Period == nil && !b.Measured && b.BudgetTokens == 0 && b.BudgetUSD == 0 && b.PaceAmount == 0 {
		line += " No budget was set."
	}
	return line
}

// budgetTargets is the budget part of the lead's start message.
func budgetTargets(b *Budget) string {
	parts := []string{}
	if b.Period != nil {
		parts = append(parts, b.Period.text())
	}
	if b.BudgetTokens > 0 {
		parts = append(parts, count(b.BudgetTokens)+" tokens in total")
	}
	if b.BudgetUSD > 0 {
		parts = append(parts, money(b.BudgetUSD)+" in total")
	}
	if b.PaceAmount > 0 {
		amount := count(int64(b.PaceAmount)) + " tokens"
		if b.PaceUnit == "usd" {
			amount = money(b.PaceAmount)
		}
		parts = append(parts, "about "+amount+" per "+b.PaceWindow)
	}
	if len(parts) == 0 {
		return ""
	}
	text := "Budget: " + strings.Join(parts, ", ") + ". The budget covers the whole team and is yours to manage: size the team to it, tell each agent its share, and slow down when spend runs ahead of progress. Every Missions reply shows where the budget stands."
	if b.HardStop {
		text += " When measured usage reaches the total, stop work and wait for the operator."
	} else if b.Period == nil || !b.Period.HardStop {
		text += " Nothing stops the mission at the budget; going over is yours to explain."
	}
	if b.Period != nil && b.Period.HardStop {
		text += " Stop at the recurring cap and wait for operator resume, even after a new window starts."
	}
	return text
}

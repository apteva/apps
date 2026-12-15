package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// The watch runs once a minute. For each open mission it adds up what the
// team has spent since the last pass, notes when the team last acted, and
// holds the mission to its limits. It never plans or assigns work.

const spendPageLimit = 500

// spend is what one pass over the team's model calls found.
type spend struct {
	Total    float64
	Priced   int // calls that reported a cost
	Unpriced int // calls that reported none
	Latest   time.Time
	Usage    usagePass
}

// A tool can trigger a scan before its model call has reached telemetry.
// Revisit the last minute, but never replay calls from before an upgrade.
type usageWindow struct {
	Since time.Time
	Seen  map[string]time.Time
}

func (s *store) usageWindow(id int64, cursor time.Time) (usageWindow, error) {
	window := usageWindow{Since: cursor, Seen: map[string]time.Time{}}
	var raw string
	err := s.db.QueryRow("SELECT usage_window FROM mission_budgets WHERE mission_id=?", id).Scan(&raw)
	if err == sql.ErrNoRows {
		return window, nil
	}
	if err == nil && raw != "" {
		err = json.Unmarshal([]byte(raw), &window)
	}
	return window, err
}

func (w *usageWindow) advance(now time.Time) {
	if cutoff := now.Add(-time.Minute); cutoff.After(w.Since) {
		w.Since = cutoff
	}
	for id, at := range w.Seen {
		if !at.After(w.Since) {
			delete(w.Seen, id)
		}
	}
}

// spendSince sums previously unseen calls in the scan window.
// Some models report no cost per call; those calls are counted apart so the
// mission never shows unmeasured spend as zero.
func spendSince(ctx context.Context, reader sdk.TelemetryClient, m *Mission, team []Member, window usageWindow, cursor, until time.Time) (spend, error) {
	out := spend{Usage: usagePass{ByAgent: map[int64]*AgentUsage{}, ByHour: map[string]*AgentUsage{}}}
	for _, member := range team {
		if member.Missing {
			continue
		}
		query := sdk.TelemetryQuery{ProjectID: m.ProjectID, AgentID: member.ID, Events: []string{"llm.done"}, Since: window.Since.Add(time.Nanosecond), Until: until, Limit: spendPageLimit}
		for page := 0; page < 20; page++ {
			result, err := reader.QueryTelemetry(ctx, query)
			if err != nil {
				return out, err
			}
			for _, event := range result.Events {
				if !event.Time.After(window.Since) || event.Time.After(until) {
					continue
				}
				if event.ID == "" {
					// Legacy events without an ID cannot be deduplicated.
					if !event.Time.After(cursor) {
						continue
					}
				} else {
					key := fmt.Sprintf("%d/%s", member.ID, event.ID)
					if _, seen := window.Seen[key]; seen {
						continue
					}
					window.Seen[key] = event.Time
				}
				var data struct {
					Cost   *float64 `json:"cost_usd"`
					In     float64  `json:"tokens_in"`
					Out    float64  `json:"tokens_out"`
					Cached float64  `json:"tokens_cached"`
				}
				_ = json.Unmarshal(event.Data, &data)
				cost := 0.0
				if data.Cost != nil && *data.Cost > 0 {
					cost = *data.Cost
					out.Total += cost
					out.Priced++
				} else {
					out.Unpriced++
				}
				// Cached input is context sent again, not new work: it is
				// kept apart and does not count against a token budget.
				fresh := data.In - data.Cached
				if fresh < 0 {
					fresh = 0
				}
				hour := event.Time.UTC().Format(hourLayout)
				for _, slot := range []*AgentUsage{usageSlot(out.Usage.ByAgent, member.ID), usageSlot(out.Usage.ByHour, hour)} {
					slot.Tokens += int64(fresh + data.Out)
					slot.Cached += int64(data.Cached)
					slot.CostUSD += cost
					slot.Calls++
				}
				if event.Time.After(out.Latest) {
					out.Latest = event.Time
				}
			}
			if result.NextCursor == "" || len(result.Events) == 0 {
				break
			}
			query.Cursor = result.NextCursor
		}
	}
	return out, nil
}

func usageSlot[K comparable](into map[K]*AgentUsage, key K) *AgentUsage {
	if into[key] == nil {
		into[key] = &AgentUsage{}
	}
	return into[key]
}

func (a *App) watch(ctx context.Context, app *sdk.AppCtx) {
	a.flushSubscriptions(app)
	missions, err := a.store.Active()
	if err != nil {
		app.Logger().Warn("mission watch: list", "error", err.Error())
		return
	}
	for _, m := range missions {
		if ctx.Err() != nil {
			return
		}
		scoped := app.WithProject(m.ProjectID)
		if err := a.pass(ctx, scoped, m.ProjectID, m.ID, 0); err != nil {
			app.Logger().Warn("mission watch", "mission", m.ID, "error", err.Error())
		}
	}
}

// refreshAfter is how old the last usage pass may be before a tool call
// triggers a new one. The minute-by-minute watch is too coarse for a team
// that finishes in a minute: agents must see current numbers when they ask.
const refreshAfter = 10 * time.Second

// pass runs one watch pass on a mission unless one ran less than minAge ago.
func (a *App) pass(ctx context.Context, app *sdk.AppCtx, projectID string, id int64, minAge time.Duration) error {
	a.watching.Lock()
	defer a.watching.Unlock()
	// Read it whole and inside the lock: the list carries neither percent
	// nor budget, and another pass may just have moved the scan time.
	m, err := a.store.Get(projectID, id)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if minAge > 0 {
		last, err := time.Parse(time.RFC3339, m.SpendScannedAt)
		if !open(m) || (err == nil && now.Sub(last) < minAge) {
			return nil
		}
	}
	return a.watchOne(ctx, app, m, now)
}

func specialistCount(team []Member) int {
	count := 0
	for _, member := range team {
		if member.Role == "member" {
			count++
		}
	}
	return count
}

func (a *App) watchOne(ctx context.Context, app *sdk.AppCtx, m *Mission, now time.Time) error {
	team, err := a.team(app, m)
	if err != nil {
		return err
	}
	if reader := app.TelemetryAPI(); reader != nil {
		since, parseErr := time.Parse(time.RFC3339, m.SpendScannedAt)
		if parseErr != nil {
			since, _ = time.Parse(time.RFC3339, m.CreatedAt)
		}
		window, err := a.store.usageWindow(m.ID, since)
		if err != nil {
			return err
		}
		found, err := spendSince(ctx, reader, m, team, window, since, now)
		if err != nil {
			return fmt.Errorf("read spend: %w", err)
		}
		spent, latest := found.Total, found.Latest
		activity := ""
		if !latest.IsZero() {
			activity = latest.UTC().Format(time.RFC3339)
		}
		window.advance(now)
		if err := a.store.recordUsage(m.ID, found, now, activity, window); err != nil {
			return err
		}
		if found.Unpriced > 0 && !m.SpendUnpriced {
			m.SpendUnpriced = true
			if m.BudgetUSD > 0 || m.Recurring != nil && m.Recurring.USD > 0 {
				_ = a.store.AddEvent(m, "notice", 0, "The team's model reports no cost per call, so spend in dollars is not measured. Tokens are counted; set a token budget to follow this mission.")
			}
		}
		if !latest.IsZero() && m.StallNudges > 0 {
			_ = a.store.SetStallNudges(m.ID, 0)
			m.StallNudges = 0
		}
		m.SpentUSD += spent
		m.SpendKnown = m.SpendKnown || found.Priced > 0
		if activity > m.LastActivityAt {
			m.LastActivityAt = activity
		}
	}
	if m.Status != statusRunning {
		return nil
	}
	budget, err := a.store.budget(m, now)
	if err != nil {
		return err
	}
	m.Budget = budget
	if held, err := a.budgetWatch(app, m, budget, now); held || err != nil {
		return err
	}
	if at, err := time.Parse(time.RFC3339, m.DeadlineAt); err == nil && !now.Before(at) {
		return a.hold(app, m, "deadline", "The time limit has passed.")
	}
	if m.MaxAgents > 0 {
		count := specialistCount(team)
		if count > m.MaxAgents {
			return a.hold(app, m, "team size", fmt.Sprintf("The team has %d agents; the mission allows %d.", count, m.MaxAgents))
		}
	}
	if m.Mode == continuous {
		return a.checkOverdue(app, m, team, now)
	}
	last, err := time.Parse(time.RFC3339, m.LastActivityAt)
	if err != nil || m.StallMinutes <= 0 {
		return nil
	}
	quiet := now.Sub(last)
	window := time.Duration(m.StallMinutes) * time.Minute
	switch {
	case quiet >= 2*window && m.StallNudges >= 1:
		return a.hold(app, m, "stalled", fmt.Sprintf("No activity for %d minutes, also after a reminder to the lead.", int(quiet.Minutes())))
	case quiet >= window && m.StallNudges == 0:
		if err := a.store.SetStallNudges(m.ID, 1); err != nil {
			return err
		}
		_ = a.store.AddEvent(m, "nudge", 0, fmt.Sprintf("No activity for %d minutes; the lead was reminded.", int(quiet.Minutes())))
		a.tell(app, m, m.LeadAgentID, fmt.Sprintf("nothing has happened for %d minutes and the mission stands at %d%%. Read it with mission_get and continue, or report a blocker with mission_report.", int(quiet.Minutes()), m.Percent))
	}
	return nil
}

// hold stops a running mission at a limit and hands the decision to the
// operator.
func (a *App) hold(app *sdk.AppCtx, m *Mission, reason, text string) error {
	if err := a.store.SetStatus(m.ID, statusWaiting, reason); err != nil {
		return err
	}
	m.Status, m.WaitingReason = statusWaiting, reason
	if err := a.store.AddEvent(m, "limit", 0, text+" The mission is waiting for the operator."); err != nil {
		return err
	}
	a.tell(app, m, m.LeadAgentID, fmt.Sprintf("%s Pause every agent carrying the label %s now and start nothing new until the operator resumes the mission.", text, m.Label))
	return nil
}

// budgetWatch keeps the lead aware of the budget: one message at half, at
// four fifths and at the total, and one per window when the pace is used
// up. It holds the mission only when the operator asked for a hard stop.
func (a *App) budgetWatch(app *sdk.AppCtx, m *Mission, b *Budget, now time.Time) (bool, error) {
	marks, notified := b.marks, b.paceNotified
	// A hard stop looks at the budget itself, not at which messages were
	// sent: it may be switched on, or the budget cut, when the total is
	// already used up.
	if b.periodHold() {
		return true, a.hold(app, m, "recurring_budget", "Recurring compute budget reached. "+b.Period.text())
	}
	if b.Period != nil && b.Period.Over {
		res, err := a.store.db.Exec("UPDATE mission_budgets SET period_notified=? WHERE mission_id=? AND period_notified<>?", b.Period.From, m.ID, b.Period.From)
		if err != nil {
			return false, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			msg := "Recurring compute target reached. " + b.Period.text()
			_ = a.store.AddEvent(m, "budget", 0, msg)
			a.tell(app, m, m.LeadAgentID, msg)
		}
	}
	if b.HardStop && b.Over {
		if err := a.store.setBudgetMarks(m.ID, 1<<3-1, notified); err != nil {
			return false, err
		}
		return true, a.hold(app, m, "budget", "The budget is used up. "+b.Line)
	}
	if b.Measured {
		thresholds := []int{50, 80, 100}
		for bit, at := range thresholds {
			if b.UsedPercent < at || marks&(1<<bit) != 0 {
				continue
			}
			marks |= 1 << bit
			if bit+1 < len(thresholds) && b.UsedPercent >= thresholds[bit+1] {
				continue // the message for the higher mark covers this one
			}
			text := fmt.Sprintf("%d%% of the budget is used and the mission is %d%% done. %s", b.UsedPercent, m.Percent, b.Line)
			if m.Mode == continuous {
				text = fmt.Sprintf("%d%% of the budget is used. Review remaining usage and report any risk to coverage. %s", b.UsedPercent, b.Line)
				_ = a.store.AddEvent(m, "budget", 0, text)
			} else if at == 100 {
				text = "the budget is used up and the mission is " + fmt.Sprintf("%d%%", m.Percent) + " done. It keeps running. Report with mission_report what is left, how much more it needs and why, and cut whatever is not essential. " + b.Line
				_ = a.store.AddEvent(m, "budget", 0, "The mission is over its budget. "+b.Line)
			} else {
				_ = a.store.AddEvent(m, "budget", 0, fmt.Sprintf("%d%% of the budget is used at %d%% done.", b.UsedPercent, m.Percent))
			}
			a.tell(app, m, m.LeadAgentID, text)
		}
	}
	if b.PaceOver && notified != b.paceKey(now) {
		notified = b.paceKey(now)
		_ = a.store.AddEvent(m, "budget", 0, "The pace is used up: "+b.paceText()+".")
		a.tell(app, m, m.LeadAgentID, "the pace for this "+b.PaceWindow+" is used up ("+b.paceText()+"). The mission keeps running; slow the team down until the next "+b.PaceWindow+": keep fewer agents active and wait longer between steps.")
	}
	if marks != b.marks || notified != b.paceNotified {
		if err := a.store.setBudgetMarks(m.ID, marks, notified); err != nil {
			return false, err
		}
		b.marks, b.paceNotified = marks, notified
	}
	return false, nil
}

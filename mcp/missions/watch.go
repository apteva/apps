package main

import (
	"context"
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
}

// spendSince sums the model cost the team's agents reported after since.
// Some models report no cost per call; those calls are counted apart so the
// mission never shows unmeasured spend as zero.
func spendSince(ctx context.Context, reader sdk.TelemetryClient, m *Mission, team []Member, since, until time.Time) (spend, error) {
	var out spend
	for _, member := range team {
		if member.Missing {
			continue
		}
		query := sdk.TelemetryQuery{ProjectID: m.ProjectID, AgentID: member.ID, Events: []string{"llm.done"}, Since: since, Until: until, Limit: spendPageLimit}
		for page := 0; page < 20; page++ {
			result, err := reader.QueryTelemetry(ctx, query)
			if err != nil {
				return out, err
			}
			for _, event := range result.Events {
				var data struct {
					Cost *float64 `json:"cost_usd"`
				}
				_ = json.Unmarshal(event.Data, &data)
				if data.Cost != nil && *data.Cost > 0 {
					out.Total += *data.Cost
					out.Priced++
				} else {
					out.Unpriced++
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

func (a *App) watch(ctx context.Context, app *sdk.AppCtx) {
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
		if err := a.watchOne(ctx, scoped, m, time.Now().UTC()); err != nil {
			app.Logger().Warn("mission watch", "mission", m.ID, "error", err.Error())
		}
	}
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
		// A second of overlap is not re-read: the next pass starts where
		// this one ended.
		found, err := spendSince(ctx, reader, m, team, since.Add(time.Second), now)
		if err != nil {
			return fmt.Errorf("read spend: %w", err)
		}
		spent, latest := found.Total, found.Latest
		activity := ""
		if !latest.IsZero() {
			activity = latest.UTC().Format(time.RFC3339)
		}
		if err := a.store.RecordSpend(m.ID, spent, found.Priced > 0, found.Unpriced > 0, now.Format(time.RFC3339), activity); err != nil {
			return err
		}
		if found.Unpriced > 0 && !m.SpendUnpriced {
			m.SpendUnpriced = true
			if m.BudgetUSD > 0 {
				_ = a.store.AddEvent(m, "notice", 0, "The team's model reports no cost per call, so spend is not measured and the budget cannot be enforced.", false)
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
	if m.BudgetUSD > 0 && m.SpendKnown && m.SpentUSD >= m.BudgetUSD {
		return a.hold(app, m, "budget", fmt.Sprintf("The budget of %s is used up (%s spent).", money(m.BudgetUSD), money(m.SpentUSD)))
	}
	if at, err := time.Parse(time.RFC3339, m.DeadlineAt); err == nil && !now.Before(at) {
		return a.hold(app, m, "deadline", "The time limit has passed.")
	}
	if m.MaxAgents > 0 {
		count := 0
		for _, member := range team {
			if member.Role == "member" {
				count++
			}
		}
		if count > m.MaxAgents {
			return a.hold(app, m, "team size", fmt.Sprintf("The team has %d agents; the mission allows %d.", count, m.MaxAgents))
		}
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
		_ = a.store.AddEvent(m, "nudge", 0, fmt.Sprintf("No activity for %d minutes; the lead was reminded.", int(quiet.Minutes())), false)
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
	if err := a.store.AddEvent(m, "limit", 0, text+" The mission is waiting for the operator.", false); err != nil {
		return err
	}
	a.tell(app, m, m.LeadAgentID, fmt.Sprintf("%s Pause every agent carrying the label %s now and start nothing new until the operator resumes the mission.", text, m.Label))
	return nil
}

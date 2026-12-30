package main

import (
	"fmt"
	sdk "github.com/apteva/app-sdk"
	"time"
)

const vwID = "us_vwap_reclaim_30m_liquid_v1"

const vwStageID = "us_vwap_reclaim_staged_extend_v1"

const vwCalmID = "us_vwap_reclaim_staged_spy_vol20_v1"

func vwStaged(selector string) bool   { return selector == vwStageID || selector == vwCalmID }
func vwSelector(selector string) bool { return selector == vwID || vwStaged(selector) }
func vwArgs(pid, selector string) map[string]any {
	args := map[string]any{"_project_id": pid}
	if selector == vwStageID {
		args["variant"] = "staged"
	} else if selector == vwCalmID {
		args["variant"] = "calm"
	}
	return args
}
func vwSlot(a *StrategyAssignment, open time.Time, selector string) time.Time {
	if vwStaged(selector) {
		// Do not add a morning trade retroactively to a newly assigned portfolio.
		created, err := time.Parse(time.RFC3339, a.CreatedAt)
		if err != nil || created.After(open.Add(-time.Minute)) {
			return time.Time{}
		}
		return open.Add(125 * time.Minute).UTC()
	}
	return open.Add(115 * time.Minute).UTC()
}
func vwAccount(p *Portfolio, selector string) bool {
	name := "US VWAP Reclaim 30m — Paper"
	if selector == vwStageID {
		name = "US VWAP Staged 30–40m — Paper"
	} else if selector == vwCalmID {
		name = "US VWAP Staged SPY Vol <20% — Paper"
	}
	return blendPaper(p) && vwSelector(selector) && p.Name == name && p.AgentID == "" && len(p.AllowedClasses) == 1 && p.AllowedClasses[0] == "equity"
}
func vwSchedule(a *StrategyAssignment, now time.Time, selector string) {
	a.Eligibility = "waiting"
	a.EligibilityReason = "waiting_for_delayed_sip"
	loc, _ := time.LoadLocation("America/New_York")
	for i := 0; i <= 12; i++ {
		d := usEquitySessionAt(now.In(loc).AddDate(0, 0, i))
		slot := vwSlot(a, d.Open, selector)
		if slot.IsZero() || !d.OpenDay || !now.Before(d.Close) || !strategyAssignmentCheckDue(a, slot) {
			continue
		}
		a.NextEligibleAt = slot.Format(time.RFC3339)
		if !now.Before(slot) {
			a.Eligibility = "eligible"
			a.EligibilityReason = "delayed_sip_replay"
		}
		return
	}
}
func vwEvaluate(e *engine, app *sdk.AppCtx, a *StrategyAssignment, strategy *Strategy, def *StrategyDefinition, now time.Time) (int, error) {
	d := usEquitySessionAt(now)
	slot := vwSlot(a, d.Open, def.Selector)
	if slot.IsZero() || !d.OpenDay || now.Before(slot) || !now.Before(d.Close) || !strategyAssignmentCheckDue(a, slot) || strategy.Version != 1 {
		return 0, nil
	}
	var r struct {
		Date, Status, Reason, Symbol string
		OrderIDs                     []string
		Staged, Calm                 bool
	}
	args := vwArgs(a.ProjectID, def.Selector)
	if err := callTrading(app, "market_vwap_paper", args, &r); err != nil {
		return 0, err
	}
	if r.Staged != vwStaged(def.Selector) || r.Calm != (def.Selector == vwCalmID) {
		return 0, fmt.Errorf("VWAP variant mismatch")
	}
	if r.Status != "ready" || r.Date != d.Open.Format(time.DateOnly) {
		return 0, nil
	}
	state, err := newTradingReader(app).State(a.ProjectID, a.PortfolioID, nil)
	if err != nil {
		return 0, err
	}
	pf := state.Portfolio
	if !vwAccount(pf, def.Selector) || pf.Status != "active" || !portfolioAllowsAutomatedExecution(pf) || state.UsesBacktestPricing() || validateStrategyUniverse(pf, def, state.Violations) != nil {
		return 0, fmt.Errorf("VWAP account unavailable")
	}
	if ok, reason := scorecardAllowsExecution(e.db, state, strategy.ID); !ok {
		return 0, fmt.Errorf("VWAP scorecard: %s", reason)
	}
	current, err := dbActiveStrategyAssignment(e.db, a.ProjectID, a.PortfolioID)
	if err != nil || *current != *a {
		return 0, err
	}
	latest, err := dbGetStrategy(e.db, a.ProjectID, strategy.ID)
	if err != nil || latest.Status != "active" || latest.Version != strategy.Version {
		return 0, err
	}
	args["session"] = r.Date
	args["portfolio_id"] = a.PortfolioID
	args["strategy_id"] = a.StrategyID
	// Trading atomically deduplicates both fills by account and date, including on RPC retry.
	if err = callTrading(app, "market_vwap_paper", args, &r); err != nil || r.Status != "ready" {
		return 0, err
	}
	_, err = dbClaimStrategyRun(e.db, &StrategyRunEvent{ProjectID: a.ProjectID, PortfolioID: a.PortfolioID, AssignmentID: a.ID, StrategyID: strategy.ID, StrategyVersion: strategy.Version, SignalBarAt: slot}, []string{fmt.Sprintf("%s %s delayed SIP: %s", r.Date, r.Symbol, r.Reason)}, []StrategyAllocation{})
	if err != nil {
		return 0, err
	}
	if err = dbFinishStrategyRun(e.db, a.ID, slot, "completed", r.OrderIDs, nil); err != nil {
		return 0, err
	}
	return len(r.OrderIDs), dbSetStrategyAssignmentEvaluated(e.db, a.ID, now, slot, slot)
}

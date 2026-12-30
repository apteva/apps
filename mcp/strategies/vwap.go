package main

import (
	"fmt"
	sdk "github.com/apteva/app-sdk"
	"time"
)

const vwID = "us_vwap_reclaim_30m_liquid_v1"

func vwAccount(p *Portfolio) bool {
	return blendPaper(p) && p.Name == "US VWAP Reclaim 30m — Paper" && p.AgentID == "" && len(p.AllowedClasses) == 1 && p.AllowedClasses[0] == "equity"
}
func vwSchedule(a *StrategyAssignment, now time.Time) {
	a.Eligibility = "waiting"
	a.EligibilityReason = "waiting_for_delayed_sip"
	loc, _ := time.LoadLocation("America/New_York")
	for i := 0; i <= 12; i++ {
		d := usEquitySessionAt(now.In(loc).AddDate(0, 0, i))
		slot := d.Open.Add(115 * time.Minute).UTC()
		if !d.OpenDay || !now.Before(d.Close) || !strategyAssignmentCheckDue(a, slot) {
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
	slot := d.Open.Add(115 * time.Minute).UTC()
	if !d.OpenDay || now.Before(slot) || !now.Before(d.Close) || !strategyAssignmentCheckDue(a, slot) || strategy.Version != 1 {
		return 0, nil
	}
	var r struct {
		Date, Status, Reason, Symbol string
		OrderIDs                     []string
	}
	args := map[string]any{"_project_id": a.ProjectID}
	if err := callTrading(app, "market_vwap_paper", args, &r); err != nil {
		return 0, err
	}
	if r.Status != "ready" || r.Date != d.Open.Format(time.DateOnly) {
		return 0, nil
	}
	state, err := newTradingReader(app).State(a.ProjectID, a.PortfolioID, nil)
	if err != nil {
		return 0, err
	}
	pf := state.Portfolio
	if !vwAccount(pf) || pf.Status != "active" || !portfolioAllowsAutomatedExecution(pf) || state.UsesBacktestPricing() || validateStrategyUniverse(pf, def, state.Violations) != nil {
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

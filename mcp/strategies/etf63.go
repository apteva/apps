package main

import (
	"errors"
	"fmt"
	sdk "github.com/apteva/app-sdk"
	"time"
)

const etfMonthly = "etf_calm_63_monthly_v1"
const etfStagger = "etf_calm_63_stagger_v1"

func etfSelector(s string) bool { return s == etfMonthly || s == etfStagger }

var etfTargets = map[string]string{"SPY": "SPXL", "QQQ": "TQQQ", "SMH": "SOXL", "XLK": "TECL", "IWM": "TNA", "XLF": "FAS", "XLV": "CURE", "XLE": "ERX", "EEM": "EDC", "IYR": "DRN", "TLT": "TMF", "GLD": "UGL", "SLV": "AGQ"}

type etfRank struct {
	Leader, Target    string
	Members, Eligible int
	Score             float64
	Geared            bool
}

func etfName(selector string, phase int) string {
	if selector == etfMonthly {
		return "ETF Momentum 63D — Monthly — Paper"
	}
	return fmt.Sprintf("ETF Momentum 63D — Staggered %+d — Paper", phase)
}
func etfAccount(s *TradingState, selector string) bool {
	p := s.Portfolio
	if !blendPaper(p) || p.AgentID != "" || len(p.AllowedClasses) != 1 || p.AllowedClasses[0] != "equity" {
		return false
	}
	slot, _ := s.Config["etf63_slot"].(string)
	if selector == etfMonthly {
		return p.Name == etfName(selector, 0) && p.StartingCash == 10000 && slot == "monthly"
	}
	for i := -2; i <= 2; i++ {
		if p.Name == etfName(selector, i) && p.StartingCash == 2000 && slot == fmt.Sprintf("%+d", i) {
			return true
		}
	}
	return false
}

// Phase refers to the completed signal session. Execution is one open session later.
func etfPhase(end time.Time) (int, bool) {
	if end.IsZero() {
		return 0, false
	}
	if blendMonthEnd(end) {
		return 0, true
	}
	left, right := end, end
	for i := 1; i <= 2; i++ {
		left = blendClose(left.Add(-time.Minute))
		right = usEquitySessionAt(nextUSEquityOpen(right.Add(time.Minute))).Close
		if blendMonthEnd(left) {
			return i, true
		}
		if blendMonthEnd(right) {
			return -i, true
		}
	}
	return 0, false
}
func etfDue(selector, name string, end time.Time) bool {
	phase, ok := etfPhase(end)
	return ok && (selector == etfStagger || phase == 0) && name == etfName(selector, phase)
}
func etfRotation(app *sdk.AppCtx, pid, selector string, end time.Time) (*liveRuleResult, error) {
	var snapshot struct {
		Rank          etfRank
		Date, Problem string
	}
	if err := callTrading(app, "market_etf_calm63", map[string]any{"_project_id": pid}, &snapshot); err != nil {
		return nil, err
	}
	if snapshot.Problem != "" {
		return nil, errors.New(snapshot.Problem)
	}
	r := snapshot.Rank
	if snapshot.Date != end.Format(time.DateOnly) || r.Members != 13 || r.Eligible < 0 || r.Eligible > 13 {
		return nil, errors.New("invalid ETF snapshot")
	}
	alloc := []StrategyAllocation{}
	if r.Eligible > 0 {
		gear, ok := etfTargets[r.Leader]
		if !ok || r.Score <= 0 || r.Geared && gear != r.Target || !r.Geared && r.Target != r.Leader {
			return nil, errors.New("invalid ETF allocation")
		}
		alloc = append(alloc, StrategyAllocation{Symbol: r.Target, Weight: 1})
	} else if r.Leader != "" || r.Target != "" || r.Geared || r.Score != 0 {
		return nil, errors.New("invalid ETF cash signal")
	}
	out := &liveRuleResult{BarAt: end.UTC(), Checkpoint: []byte("{}")}
	report := map[string]any{"status": "preview", "members": r.Members, "eligible": r.Eligible, "leader": r.Leader, "target": r.Target, "geared": r.Geared, "score": r.Score}
	if rotationDue(selector, end) {
		phase, _ := etfPhase(end)
		report["phase"] = phase
		report["status"] = "rebalanced"
		out.Targets = &StrategyEvaluation{AsOf: end.UTC().Format(time.RFC3339), TargetAllocations: alloc, Decisions: []string{fmt.Sprintf("ETF momentum 63 sessions, signal offset %+d, winner %s, target %s, score %.6f", phase, r.Leader, r.Target, r.Score)}}
	}
	out.Reports = []map[string]any{report}
	return out, nil
}

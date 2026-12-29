package main

import (
	"errors"
	"fmt"
	sdk "github.com/apteva/app-sdk"
	"time"
)

const blendID = "sp500_blend_63_126_252_v1"

func blendPaper(p *Portfolio) bool {
	return p != nil && p.Mode == "paper" && p.ExecutionEnvironment == "simulation" && !p.LiveArmed && p.BrokerSlug == ""
}
func blendClose(now time.Time) time.Time {
	loc, _ := time.LoadLocation("America/New_York")
	for i := 0; i <= 10; i++ {
		s := usEquitySessionAt(now.In(loc).AddDate(0, 0, -i))
		if s.OpenDay && !s.Close.After(now) {
			return s.Close
		}
	}
	return time.Time{}
}
func blendMonthEnd(close time.Time) bool {
	return !close.IsZero() && nextUSEquityOpen(close.Add(time.Minute)).In(close.Location()).Month() != close.Month()
}

type blendRank struct {
	Leader            string
	Score             float64
	Members, Eligible int
}

func blendLookup(app *sdk.AppCtx, pid string, end time.Time) (blendRank, error) {
	var response struct {
		Rank          blendRank
		Date, Problem string
	}
	if err := callTrading(app, "market_sp500_blend", map[string]any{"_project_id": pid}, &response); err != nil {
		return blendRank{}, err
	}
	if response.Problem != "" {
		return blendRank{}, errors.New(response.Problem)
	}
	r := response.Rank
	if response.Date != end.Format(time.DateOnly) || r.Members < 490 || r.Members > 515 || r.Eligible < 0 || r.Eligible > r.Members || (r.Leader == "") != (r.Eligible == 0) {
		return blendRank{}, errors.New("invalid or stale blend snapshot")
	}
	return r, nil
}
func blendResult(r blendRank, end time.Time) *liveRuleResult {
	out := &liveRuleResult{BarAt: end.UTC(), Checkpoint: []byte("{}")}
	report := map[string]any{"status": "preview", "members": r.Members, "eligible": r.Eligible, "leader": r.Leader, "score": r.Score}
	if blendMonthEnd(end) {
		report["status"] = "rebalanced"
		out.Targets = &StrategyEvaluation{AsOf: end.UTC().Format(time.RFC3339), Decisions: []string{fmt.Sprintf("Monthly S&P 500 blend, %d of %d eligible, leader %s (%.6f)", r.Eligible, r.Members, r.Leader, r.Score)}}
		if r.Leader != "" {
			out.Targets.TargetAllocations = []StrategyAllocation{{Symbol: r.Leader, Weight: 1}}
		}
	}
	out.Reports = []map[string]any{report}
	return out
}

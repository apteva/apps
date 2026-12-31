package main

import (
	"errors"
	"fmt"
	"regexp"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const breakoutID = "iwv_weekly_breakout_126_top5_v1"

var weeklyTicker = regexp.MustCompile("^[A-Z]{1,6}(-[A-Z]{1,2})?$")

type weeklyRank struct {
	Members, Priced, Eligible int
	Holdings                  string
	Leaders                   []string
	Scores                    []float64
}

func rotationDue(selector string, end time.Time) bool {
	if selector == blendID {
		return blendMonthEnd(end)
	}
	if etfSelector(selector) {
		phase, ok := etfPhase(end)
		return ok && (selector == etfStagger || phase == 0)
	}
	if selector != breakoutID || end.IsZero() {
		return false
	}
	next := nextUSEquityOpen(end.Add(time.Minute)).In(end.Location())
	y, w := end.ISOWeek()
	ny, nw := next.ISOWeek()
	return !next.IsZero() && (y != ny || w != nw)
}

func paperRotation(app *sdk.AppCtx, pid, selector string, end time.Time) (*liveRuleResult, error) {
	if selector == blendID {
		rank, err := blendLookup(app, pid, end)
		if err != nil {
			return nil, err
		}
		return blendResult(rank, end), nil
	}
	if etfSelector(selector) {
		return etfRotation(app, pid, selector, end)
	}
	if selector != breakoutID {
		return nil, errors.New("unknown paper rotation")
	}
	var response struct {
		Rank          weeklyRank
		Date, Problem string
	}
	if err := callTrading(app, "market_weekly_breakout", map[string]any{"_project_id": pid}, &response); err != nil {
		return nil, err
	}
	if response.Problem != "" {
		return nil, errors.New(response.Problem)
	}
	if response.Date != end.Format(time.DateOnly) {
		return nil, errors.New("stale breakout snapshot")
	}
	return weeklyResult(response.Rank, end)
}

func weeklyResult(r weeklyRank, end time.Time) (*liveRuleResult, error) {
	d, err := time.Parse(time.DateOnly, r.Holdings)
	if err != nil || d.After(end) || end.Sub(d) > 8*24*time.Hour || r.Members < 2200 || r.Members > 3500 || r.Priced > r.Members || r.Priced*100 < 98*r.Members || r.Eligible > r.Priced || len(r.Leaders) != min(r.Eligible, 5) || len(r.Scores) != len(r.Leaders) {
		return nil, errors.New("invalid breakout coverage")
	}
	alloc := []StrategyAllocation{}
	seen := map[string]bool{}
	for i, s := range r.Leaders {
		if !weeklyTicker.MatchString(s) || seen[s] || (i > 0 && r.Scores[i] > r.Scores[i-1]) {
			return nil, errors.New("invalid breakout leaders")
		}
		seen[s] = true
		alloc = append(alloc, StrategyAllocation{Symbol: s, Weight: .2})
	}
	out := &liveRuleResult{BarAt: end.UTC(), Checkpoint: []byte("{}")}
	report := map[string]any{"status": "preview", "members": r.Members, "priced": r.Priced, "holdings": r.Holdings, "eligible": r.Eligible, "leaders": r.Leaders, "scores": r.Scores}
	if rotationDue(breakoutID, end) {
		report["status"] = "rebalanced"
		out.Targets = &StrategyEvaluation{AsOf: end.UTC().Format(time.RFC3339), TargetAllocations: alloc, Decisions: []string{fmt.Sprintf("Weekly IWV breakout, %d of %d priced stocks eligible, 20%% each %v", r.Eligible, r.Priced, r.Leaders)}}
	}
	out.Reports = []map[string]any{report}
	return out, nil
}

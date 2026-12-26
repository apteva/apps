package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Repeating targets. A repeating target stores only its first period; the
// current one follows from the calendar, so nothing has to run for a new
// period to begin. The goal-periods worker keeps the result of each finished
// period.

const (
	goalHistoryShown = 12 // finished periods returned with a target
	goalHistoryKept  = 36 // how far back finished periods are measured
	// Events can arrive after their period: a result is measured again for
	// this long after the period ended, then left alone.
	goalSettleTime  = 72 * time.Hour
	goalSettleEvery = time.Hour
)

// TargetPeriod is the result of one finished period of a repeating target.
type TargetPeriod struct {
	PeriodStart int64    `json:"period_start"`
	PeriodEnd   int64    `json:"period_end"`
	TargetValue float64  `json:"target_value"`
	Direction   string   `json:"direction"`
	ActualValue *float64 `json:"actual_value,omitempty"`
	Achieved    bool     `json:"achieved"`
	Status      string   `json:"status"`
	Error       string   `json:"error,omitempty"`
	MeasuredAt  int64    `json:"measured_at"`
}

// repeatPeriod is the calendar period containing at.
func repeatPeriod(repeat string, loc *time.Location, at int64) (start, end int64) {
	t := time.UnixMilli(at).In(loc)
	switch repeat {
	case "week":
		s := startOfWeek(t)
		return s.UnixMilli(), s.AddDate(0, 0, 7).UnixMilli()
	case "quarter":
		s := time.Date(t.Year(), t.Month()-(t.Month()-1)%3, 1, 0, 0, 0, 0, loc)
		return s.UnixMilli(), s.AddDate(0, 3, 0).UnixMilli()
	case "year":
		s := time.Date(t.Year(), 1, 1, 0, 0, 0, 0, loc)
		return s.UnixMilli(), s.AddDate(1, 0, 0).UnixMilli()
	}
	s := startOfMonth(t)
	return s.UnixMilli(), s.AddDate(0, 1, 0).UnixMilli()
}

func targetLocation(t ObjectiveTarget) *time.Location {
	if loc, err := time.LoadLocation(t.Timezone); err == nil {
		return loc
	}
	return time.UTC
}

// resolvePeriod turns the stored first period into the current one.
func (t *ObjectiveTarget) resolvePeriod(now int64) {
	if t.Repeat == "" {
		return
	}
	t.RepeatFrom = t.PeriodStart
	t.PeriodStart, t.PeriodEnd = repeatPeriod(t.Repeat, targetLocation(*t), max(now, t.RepeatFrom))
}

// settleTargetPeriod fills PeriodStart and PeriodEnd of an incoming target
// from whichever form the caller used: days in the target's timezone, a
// repeat, or Unix milliseconds.
func settleTargetPeriod(t *ObjectiveTarget) error {
	loc, err := time.LoadLocation(t.Timezone)
	if err != nil {
		return fmt.Errorf("invalid timezone %q", t.Timezone)
	}
	day := func(name, value string) (time.Time, error) {
		d, err := time.ParseInLocation("2006-01-02", value, loc)
		if err != nil {
			return d, fmt.Errorf("%s must be YYYY-MM-DD", name)
		}
		return d, nil
	}
	if !oneOf(t.Repeat, "", "week", "month", "quarter", "year") {
		return errors.New("repeat must be week, month, quarter or year")
	}
	if t.FirstDay != "" {
		d, err := day("first_day", t.FirstDay)
		if err != nil {
			return err
		}
		t.PeriodStart, t.RepeatFrom = d.UnixMilli(), 0
	}
	if t.Repeat != "" {
		from := t.RepeatFrom
		if from <= 0 {
			from = t.PeriodStart
		}
		if from <= 0 {
			from = time.Now().UnixMilli()
		}
		t.PeriodStart, t.PeriodEnd = repeatPeriod(t.Repeat, loc, from)
	} else if t.LastDay != "" {
		d, err := day("last_day", t.LastDay)
		if err != nil {
			return err
		}
		t.PeriodEnd = d.AddDate(0, 0, 1).UnixMilli()
	}
	t.FirstDay, t.LastDay, t.RepeatFrom = "", "", 0
	if t.PeriodStart <= 0 || t.PeriodEnd <= 0 {
		return errors.New("a period is required: repeat, first_day and last_day, or period_start and period_end")
	}
	if t.PeriodEnd <= t.PeriodStart {
		return errors.New("period_end must be after period_start")
	}
	return nil
}

func targetDefinition(t ObjectiveTarget) string {
	parts := []any{t.Query, t.Repeat, t.Timezone, t.Unit, t.Currency}
	if len(t.Projects) > 0 {
		parts = append(parts, t.Projects)
	}
	raw, _ := json.Marshal(parts)
	return fmt.Sprintf("%x", sha256.Sum256(raw))[:32]
}

// targetHistory lists the finished periods of a repeating target, oldest first.
func targetHistory(db sqlRunner, t ObjectiveTarget, limit int) ([]TargetPeriod, error) {
	if t.Repeat == "" {
		return nil, nil
	}
	rows, err := db.Query(`SELECT period_start,period_end,target_value,direction,actual_value,achieved,status,error,measured_at
		FROM (SELECT * FROM objective_periods WHERE target_id=? AND definition=? AND period_start>=? ORDER BY period_start DESC LIMIT ?) ORDER BY period_start`,
		t.ID, targetDefinition(t), t.RepeatFrom, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TargetPeriod{}
	for rows.Next() {
		var p TargetPeriod
		var actual sql.NullFloat64
		if err := rows.Scan(&p.PeriodStart, &p.PeriodEnd, &p.TargetValue, &p.Direction, &actual, &p.Achieved, &p.Status, &p.Error, &p.MeasuredAt); err != nil {
			return nil, err
		}
		if actual.Valid {
			p.ActualValue = &actual.Float64
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// duePeriods are the finished periods of a target that have no result yet, or
// one that may still change. Oldest first.
func duePeriods(t ObjectiveTarget, known map[int64]TargetPeriod, now int64) []ObjectiveTarget {
	loc := targetLocation(t)
	due := []ObjectiveTarget{}
	end := t.PeriodStart
	for i := 0; i < goalHistoryKept && end > t.RepeatFrom && end <= now; i++ {
		p := t
		p.PeriodStart, p.PeriodEnd = repeatPeriod(t.Repeat, loc, end-1)
		end = p.PeriodStart
		if have, ok := known[p.PeriodStart]; ok {
			settled := have.Status != "error" && have.MeasuredAt >= p.PeriodEnd+goalSettleTime.Milliseconds()
			if settled || have.MeasuredAt > now-goalSettleEvery.Milliseconds() {
				continue
			}
		}
		due = append([]ObjectiveTarget{p}, due...)
	}
	return due
}

func (a *App) goalPeriodsWorker(parent context.Context, app *sdk.AppCtx) error {
	project := app.CurrentProject()
	if project == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	err := recordGoalPeriods(ctx, app, project, time.Now().UnixMilli())
	if periodsTurn.take(app.AppDB()) {
		err = errors.Join(err, recordGoalPeriods(ctx, app, globalMetricProject, time.Now().UnixMilli()))
	}
	return err
}

// recordGoalPeriods measures finished periods, a few per call.
func recordGoalPeriods(ctx context.Context, app *sdk.AppCtx, project string, now int64) error {
	read := contextualDB{db: readPool(app), ctx: ctx}
	rows, err := read.Query(`SELECT `+targetColumns+` FROM objective_targets t JOIN objectives o ON o.id=t.objective_id
		WHERE o.project_id=? AND o.status='active' AND t.retired_at IS NULL AND t.repeat!='' ORDER BY t.id`, project)
	if err != nil {
		return err
	}
	targets := []ObjectiveTarget{}
	for rows.Next() {
		t, err := scanTarget(rows, now)
		if err != nil {
			rows.Close()
			return err
		}
		targets = append(targets, t)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(targets) == 0 {
		return err
	}
	budget := 12
	var failed error
	for _, t := range targets {
		eventDays, err := goalRetentionDays(read, project, t)
		if err != nil {
			return err
		}
		history, err := targetHistory(read, t, goalHistoryKept)
		if err != nil {
			return err
		}
		known := map[int64]TargetPeriod{}
		for _, p := range history {
			known[p.PeriodStart] = p
		}
		for _, period := range duePeriods(t, known, now) {
			if budget == 0 || ctx.Err() != nil {
				return errors.Join(failed, ctx.Err())
			}
			_, exists := known[period.PeriodStart]
			erased := eventDays > 0 && period.PeriodStart < now-int64(eventDays)*86400000
			if erased && exists {
				// Measuring again would only lose the events deleted since.
				continue
			}
			budget--
			result := measureClosedPeriod(ctx, app, project, period)
			if erased {
				result.ActualValue, result.Status = nil, "error"
				result.Error = fmt.Sprintf("Part of this period was already deleted: data retention keeps %d days", eventDays)
			}
			if err := saveGoalPeriod(ctx, app, period, result, now); err != nil {
				failed = errors.Join(failed, err)
			}
		}
	}
	return failed
}

func measureClosedPeriod(parent context.Context, app *sdk.AppCtx, project string, period ObjectiveTarget) TargetProgress {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	db := contextualDB{db: readPool(app), ctx: ctx}
	progress := measureObjectiveTarget(newEvaluationPlan(db), project, period, false)
	if progress.Status == "ok" {
		if err := financialFXCoverage(db, project, period); err != nil {
			progress.Status, progress.Error = "error", err.Error()
		}
	}
	return progress
}

func saveGoalPeriod(ctx context.Context, app *sdk.AppCtx, period ObjectiveTarget, result TargetProgress, now int64) error {
	var actual any
	if result.Status == "ok" && result.ActualValue != nil {
		actual = *result.ActualValue
	}
	tx, err := app.AppDB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// The period keeps the target it was first judged on, and a failed
	// re-measurement never replaces a result.
	_, err = tx.Exec(`INSERT INTO objective_periods(target_id,definition,period_start,period_end,target_value,direction,actual_value,status,error,measured_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(target_id,definition,period_start) DO UPDATE SET
		actual_value=CASE WHEN excluded.status='error' THEN actual_value ELSE excluded.actual_value END,
		error=CASE WHEN excluded.status='error' AND status!='error' THEN error ELSE excluded.error END,
		status=CASE WHEN excluded.status='error' THEN status ELSE excluded.status END,
		measured_at=excluded.measured_at`, period.ID, targetDefinition(period), period.PeriodStart, period.PeriodEnd,
		period.TargetValue, period.Direction, actual, result.Status, result.Error, now)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE objective_periods SET achieved=(actual_value IS NOT NULL AND CASE direction WHEN 'at_most' THEN actual_value<=target_value ELSE actual_value>=target_value END)
		WHERE target_id=? AND definition=? AND period_start=?`, period.ID, targetDefinition(period), period.PeriodStart); err != nil {
		return err
	}
	// A period just ended: have the new one measured on the next refresh.
	if _, err = tx.Exec(`UPDATE financial_targets SET last_attempt=0 WHERE target_id=? AND last_attempt<?`, period.ID, period.PeriodEnd); err != nil {
		return err
	}
	return tx.Commit()
}

// setTargetHealth says in one word how a target is doing. Totals grow through
// the period, so they are compared with an even pace; an average or a latest
// value simply meets its target or does not.
func setTargetHealth(p *TargetProgress, accumulates bool) {
	switch {
	case p.Status == "error":
		p.Health = "error"
		return
	case p.PeriodState == "upcoming":
		p.Health = "upcoming"
		return
	case p.ActualValue == nil:
		p.Health = "no_data"
		return
	case p.PeriodState == "ended":
		p.Health = "missed"
		if p.Achieved {
			p.Health = "reached"
		}
		return
	}
	limit := p.Direction == "at_most"
	if limit && !p.Achieved {
		p.Health = "over"
		return
	}
	if !accumulates {
		p.Health = "not_met"
		if p.Achieved {
			p.Health = "met"
		}
		return
	}
	at := p.UpdatedAt
	if p.MeasuredAt != nil {
		at = *p.MeasuredAt
	}
	elapsed := float64(min(at, p.PeriodEnd)-p.PeriodStart) / float64(p.PeriodEnd-p.PeriodStart)
	if elapsed >= 0.05 {
		expected, projected := p.TargetValue*elapsed, *p.ActualValue/elapsed
		p.ExpectedValue, p.ProjectedValue = &expected, &projected
	}
	switch {
	case !limit && p.Achieved:
		p.Health = "reached"
	case p.ProjectedValue == nil:
		p.Health = "early"
	case limit && *p.ProjectedValue > p.TargetValue:
		p.Health = "heading_over"
	case !limit && *p.ProjectedValue < p.TargetValue:
		p.Health = "behind"
	default:
		p.Health = "on_track"
	}
}

// targetAccumulates reports whether a target's value is a running total.
func targetAccumulates(db sqlRunner, project string, q ObjectiveMetricQuery) bool {
	if q.Aggregation != "metric" {
		return oneOf(q.Aggregation, "count", "sum", "sum_money")
	}
	return metricAccumulates(db, project, map[string]any{"metric": q.Metric}, 0)
}

func metricAccumulates(db sqlRunner, project string, expr map[string]any, depth int) bool {
	if depth > 32 {
		return false
	}
	if key, ok := expr["metric"].(string); ok {
		m, err := getMetricDefinition(db, project, key)
		return err == nil && metricAccumulates(db, project, m.Expression, depth+1)
	}
	if source, ok := expr["source"].(map[string]any); ok {
		return oneOf(metricSourceAggregation(source), "count", "sum", "sum_money", "weighted_sum")
	}
	if op, _ := expr["op"].(string); op != "add" && op != "subtract" {
		return false
	}
	left, _ := expr["left"].(map[string]any)
	right, _ := expr["right"].(map[string]any)
	return metricAccumulates(db, project, left, depth+1) && metricAccumulates(db, project, right, depth+1)
}

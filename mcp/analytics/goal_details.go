package main

// What stands behind a goal's number: each project's part, the months of a
// longer period, and sources that went quiet.

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"sort"
	"time"
)

const (
	goalQuietAfter  = 30 * 24 * time.Hour
	goalQuietWithin = 180 * 24 * time.Hour
	// A source is expected to keep going when its last three events fell
	// within this long.
	goalRegularSpan = 90 * 24 * time.Hour
)

type GoalProjectPart struct {
	ProjectID string   `json:"project_id"`
	Name      string   `json:"name,omitempty"`
	Value     *float64 `json:"value,omitempty"`
}

type GoalMonth struct {
	Start int64   `json:"start"`
	End   int64   `json:"end"`
	Value float64 `json:"value"`
}

type GoalQuietSource struct {
	ProjectID string `json:"project_id"`
	Name      string `json:"name,omitempty"`
	App       string `json:"app,omitempty"`
	Topic     string `json:"topic"`
	LastAt    int64  `json:"last_at"`
}

// goalExpr is a target's measurement as a metric expression, and the currency
// it reports in. Distinct counts have none.
func goalExpr(q ObjectiveMetricQuery) (map[string]any, string, bool) {
	switch q.Aggregation {
	case "metric":
		return map[string]any{"metric": q.Metric}, "", true
	case "distinct":
		return nil, "", false
	}
	return map[string]any{"source": map[string]any{"aggregation": q.Aggregation, "value": q.Value, "currency_field": q.CurrencyField,
		"amount_unit": q.AmountUnit, "rate_date_field": q.RateDateField}}, q.ReportingCurrency, true
}

// addGoalDetails adds the parts to a fresh measurement. They are extra: when
// they cannot be read in time the goal keeps its number and goes without.
func addGoalDetails(parent context.Context, tx *sql.Tx, project string, t ObjectiveTarget, p *TargetProgress) {
	if p.PeriodState != "active" || !oneOf(p.Status, "ok", "no_data") {
		return
	}
	budget := 700 * time.Millisecond
	if deadline, ok := parent.Deadline(); ok {
		budget = min(budget, time.Until(deadline)-300*time.Millisecond)
	}
	if budget <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(parent, budget)
	defer cancel()
	db := newEvaluationPlan(contextualDB{db: tx, ctx: ctx})
	f, err := targetFilter(db, project, t)
	if err != nil {
		return
	}
	if p.Details == nil {
		p.Details = map[string]any{}
	}
	scale := 1.0
	if t.Query.Metric != "" && t.Unit == "percent" {
		if m, err := getMetricDefinition(db, project, t.Query.Metric); err == nil && m.Format == "percent" {
			scale = 100
		}
	}
	if project == globalMetricProject {
		if parts, err := goalProjectParts(db, project, t, f, scale); err == nil {
			p.Details["projects"] = parts
			// The other projects have nothing to add to the months.
			if len(parts) > 0 {
				f.ProjectIDs = make([]string, len(parts))
				for i, part := range parts {
					f.ProjectIDs[i] = part.ProjectID
				}
			}
		}
	}
	if targetAccumulates(db, project, t.Query) {
		if months, err := goalMonths(db, project, t, f, *p); err == nil && len(months) > 0 {
			p.Details["months"] = months
		}
	}
	if quiet, err := goalQuietSources(db, project, t, p.UpdatedAt); err == nil && len(quiet) > 0 {
		p.Details["quiet"] = quiet
	}
}

func goalProjectParts(db sqlRunner, project string, t ObjectiveTarget, f Filter, scale float64) ([]GoalProjectPart, error) {
	names, err := platformProjects(db)
	if err != nil {
		return nil, err
	}
	parts := []GoalProjectPart{}
	expr, currency, ok := goalExpr(t.Query)
	if !ok {
		for _, id := range f.ProjectIDs {
			pf := f
			pf.ProjectID, pf.ProjectIDs = id, nil
			n, err := distinctCount(db, pf, t.Query.By)
			if err != nil {
				return nil, err
			}
			if v := float64(n); n > 0 {
				parts = append(parts, GoalProjectPart{ProjectID: id, Name: names[id], Value: &v})
			}
		}
	} else {
		// safe_divide counts "costs but no income" as 0%; for one project that
		// is no share at all.
		if key := t.Query.Metric; t.Query.Aggregation == "metric" && key != "" {
			m, err := getMetricDefinition(db, project, key)
			if err != nil {
				return nil, err
			}
			if m.Expression["op"] == "safe_divide" {
				expr, currency = map[string]any{"op": "divide", "left": m.Expression["left"], "right": m.Expression["right"]}, m.Currency
			}
		}
		group, _ := metricGroupExpr("project_id")
		node, err := metricExprGroups(db, project, expr, f, group, map[string]bool{}, currency)
		if err != nil {
			return nil, err
		}
		for id := range node.keys {
			part := GoalProjectPart{ProjectID: id, Name: names[id]}
			v, err := node.at(id)
			if err == nil {
				v *= scale
				part.Value = &v
			} else if !errors.Is(err, errDivisionByZero) && !errors.Is(err, errNoMetricValue) {
				return nil, err
			}
			parts = append(parts, part)
		}
	}
	sort.Slice(parts, func(i, j int) bool {
		a, b := math.Inf(-1), math.Inf(-1)
		if parts[i].Value != nil {
			a = *parts[i].Value
		}
		if parts[j].Value != nil {
			b = *parts[j].Value
		}
		if a != b {
			return a > b
		}
		return parts[i].ProjectID < parts[j].ProjectID
	})
	return parts, nil
}

// calendarMonths counts the calendar months a period touches.
func calendarMonths(start, end int64, loc *time.Location) int {
	a, b := time.UnixMilli(start).In(loc), time.UnixMilli(end-1).In(loc)
	return (b.Year()-a.Year())*12 + int(b.Month()) - int(a.Month()) + 1
}

// goalMonths splits a running total into the months so far.
func goalMonths(db sqlRunner, project string, t ObjectiveTarget, f Filter, p TargetProgress) ([]GoalMonth, error) {
	loc := targetLocation(t)
	if n := calendarMonths(t.PeriodStart, t.PeriodEnd, loc); n < 2 || n > 24 {
		return nil, nil
	}
	expr, currency, ok := goalExpr(t.Query)
	if !ok {
		return nil, nil
	}
	out := []GoalMonth{}
	for start := t.PeriodStart; start < min(t.PeriodEnd, p.UpdatedAt+1); {
		_, next := repeatPeriod("month", loc, start)
		end := min(next, t.PeriodEnd)
		mf := f
		mf.Since, mf.Until, mf.PeriodEnd = start, end, end
		v, err := evaluateMetricExpr(db, project, expr, mf, map[string]bool{}, currency)
		if err != nil && !errors.Is(err, errNoMetricValue) {
			return nil, err
		}
		out = append(out, GoalMonth{Start: start, End: end, Value: v})
		start = end
	}
	return out, nil
}

// goalSources lists the events a target reads, one filter per source.
func goalSources(db sqlRunner, project string, t ObjectiveTarget) ([]Filter, error) {
	f, err := targetFilter(db, project, t)
	if err != nil {
		return nil, err
	}
	if t.Query.Aggregation != "metric" {
		return []Filter{f}, nil
	}
	out := []Filter{}
	err = walkMetricSources(db, project, t.Query.Metric, func(source map[string]any, _ string) error {
		out = append(out, metricSourceFilter(f, source))
		return nil
	})
	return out, err
}

// goalQuietSources finds projects that used to record what a goal reads and
// stopped: "no expenses" and "nobody entered them" look the same in a total.
func goalQuietSources(db sqlRunner, project string, t ObjectiveTarget, now int64) ([]GoalQuietSource, error) {
	sources, err := goalSources(db, project, t)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	if project == globalMetricProject {
		if names, err = platformProjects(db); err != nil {
			return nil, err
		}
	}
	out := []GoalQuietSource{}
	seen := map[GoalQuietSource]bool{}
	for _, source := range sources {
		if source.Topic == "" {
			continue
		}
		for _, id := range filterProjects(source) {
			f := source
			f.ProjectID, f.ProjectIDs = id, nil
			f.Since, f.Until = now-goalQuietWithin.Milliseconds(), now+1
			where, args, err := f.buildWhere()
			if err != nil {
				return nil, err
			}
			var count, last, first sql.NullInt64
			if err := db.QueryRow(`SELECT COUNT(*),MAX(ts),MIN(ts) FROM (SELECT ts FROM events WHERE `+where+` ORDER BY ts DESC LIMIT 3)`, args...).Scan(&count, &last, &first); err != nil {
				return nil, err
			}
			if count.Int64 < 3 || last.Int64 > now-goalQuietAfter.Milliseconds() || last.Int64-first.Int64 > goalRegularSpan.Milliseconds() {
				continue
			}
			q := GoalQuietSource{ProjectID: id, Name: names[id], App: f.App, Topic: f.Topic, LastAt: last.Int64}
			if !seen[q] {
				seen[q] = true
				out = append(out, q)
			}
		}
	}
	return out, nil
}

// setMonthlyNeed says what each remaining month has to bring, or may still
// use, for a running total over several months.
func setMonthlyNeed(p *TargetProgress, accumulates bool) {
	if !accumulates || p.PeriodState == "ended" || p.Status == "error" {
		return
	}
	loc, err := time.LoadLocation(p.Timezone)
	if err != nil {
		loc = time.UTC
	}
	months := calendarMonths(p.PeriodStart, p.PeriodEnd, loc)
	if months < 2 {
		return
	}
	at := max(p.UpdatedAt, p.PeriodStart)
	left := float64(months) * float64(p.PeriodEnd-at) / float64(p.PeriodEnd-p.PeriodStart)
	if left < 1 {
		return // the rest of the last month is not a month
	}
	remaining := p.TargetValue
	if p.ActualValue != nil {
		remaining -= *p.ActualValue
	}
	if remaining <= 0 {
		return
	}
	need := remaining / left
	p.PerMonth, p.MonthsLeft = &need, &left
}

package main

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"
)

// Calculated metrics per group, for tables. Every event source of the
// expression is read once, grouped in SQL, and the arithmetic then runs per
// group, so the cost does not grow with the number of groups.

// metricNode is one evaluated expression node: its value for any group, and
// the groups its sources have events for.
type metricNode struct {
	at   func(group string) (float64, error)
	keys map[string]bool
}

// metricPeriod is the time range a group covers, for period contexts.
type metricPeriod struct{ since, until, end int64 }

func filterPeriod(f Filter) metricPeriod {
	end := f.PeriodEnd
	if end == 0 {
		end = f.Until
	}
	return metricPeriod{f.Since, f.Until, end}
}

// metricContextValue is a number describing the period itself, for run rates
// such as "income so far / elapsed_days * days_in_period".
func metricContextValue(name string, p metricPeriod) (float64, error) {
	if p.since <= 0 || p.end <= p.since {
		return 0, fmt.Errorf("metric context %q needs a window with a start and an end", name)
	}
	until := p.end
	switch name {
	case "elapsed_days":
		until = min(p.until, time.Now().UnixMilli()+1)
	case "days_in_period":
	default:
		return 0, fmt.Errorf("unsupported metric context %q", name)
	}
	days := float64(until-p.since) / 86400000
	// A daylight saving change makes a local month an hour longer or shorter.
	if whole := math.Round(days); math.Abs(days-whole) < 0.05 {
		days = whole
	}
	return math.Max(1, days), nil
}

func applyMetricOp(op string, left, right float64) (float64, error) {
	switch op {
	case "add":
		return left + right, nil
	case "subtract":
		return left - right, nil
	case "multiply":
		return left * right, nil
	case "divide":
		if right == 0 {
			return 0, errDivisionByZero
		}
		return left / right, nil
	case "safe_divide":
		if right == 0 {
			return 0, nil
		}
		return left / right, nil
	}
	return 0, fmt.Errorf("unsupported metric operator %q", op)
}

// metricSourceFilter applies a source's own settings to the widget's filter.
// The source names its app, topic and source; its where conditions narrow
// the widget's.
func metricSourceFilter(f Filter, source map[string]any) Filter {
	if v, ok := source["app"].(string); ok && v != "" {
		f.App = v
	}
	if v, ok := source["topic"].(string); ok && v != "" {
		f.Topic = v
	}
	if v, ok := source["source"].(string); ok && v != "" {
		f.Source = v
	}
	where, _ := source["where"].(map[string]any)
	return f.narrowed(where)
}

func metricSourceAggregation(source map[string]any) string {
	switch agg, _ := source["aggregation"].(string); agg {
	case "":
		return "sum"
	case "avg":
		return "average"
	default:
		return agg
	}
}

// metricGroupExpr is the group of a row as text: true and false by name, and
// ” for a missing or empty value.
func metricGroupExpr(by string) (string, bool) {
	expr, ok := dashboardGroupExpr(by)
	if !ok || by == "" {
		return "", false
	}
	if path, isProp := propsJSONPath(by); isProp {
		return "COALESCE(CASE json_type(props,'" + path + "') WHEN 'true' THEN 'true' WHEN 'false' THEN 'false' ELSE CAST(" + expr + " AS TEXT) END,'')", true
	}
	return "COALESCE(CAST(" + expr + " AS TEXT),'')", true
}

func evaluateMetricGroups(db sqlRunner, project string, metric MetricDefinition, f Filter, groupExpr string, stack map[string]bool) (metricNode, error) {
	if stack[metric.Key] {
		return metricNode{}, fmt.Errorf("metric dependency cycle at %q", metric.Key)
	}
	stack[metric.Key] = true
	defer delete(stack, metric.Key)
	return metricExprGroups(db, project, metric.Expression, f, groupExpr, stack, metric.Currency)
}

func metricExprGroups(db sqlRunner, project string, expr map[string]any, f Filter, groupExpr string, stack map[string]bool, currency string) (metricNode, error) {
	if name, ok := expr["context"].(string); ok {
		return metricNode{at: func(string) (float64, error) { return metricContextValue(name, filterPeriod(f)) }}, nil
	}
	if key, ok := expr["metric"].(string); ok {
		m, err := getMetricDefinition(db, project, key)
		if err != nil {
			return metricNode{}, fmt.Errorf("metric %q: %w", key, err)
		}
		return evaluateMetricGroups(db, project, m, f, groupExpr, stack)
	}
	if source, ok := expr["source"].(map[string]any); ok {
		return metricSourceGroups(db, metricSourceFilter(f, source), source, groupExpr, currency)
	}
	leftExpr, _ := expr["left"].(map[string]any)
	rightExpr, _ := expr["right"].(map[string]any)
	left, err := metricExprGroups(db, project, leftExpr, f, groupExpr, stack, currency)
	if err != nil {
		return metricNode{}, err
	}
	right, err := metricExprGroups(db, project, rightExpr, f, groupExpr, stack, currency)
	if err != nil {
		return metricNode{}, err
	}
	op, _ := expr["op"].(string)
	keys := map[string]bool{}
	for _, side := range []map[string]bool{left.keys, right.keys} {
		for key := range side {
			keys[key] = true
		}
	}
	return metricNode{keys: keys, at: func(group string) (float64, error) {
		l, err := left.at(group)
		if err != nil {
			return 0, err
		}
		r, err := right.at(group)
		if err != nil {
			return 0, err
		}
		return applyMetricOp(op, l, r)
	}}, nil
}

var errNoMetricValue = errors.New("metric source returned no numeric value")
var errDivisionByZero = errors.New("division by zero")

func metricSourceGroups(db sqlRunner, f Filter, source map[string]any, groupExpr, currency string) (metricNode, error) {
	agg := metricSourceAggregation(source)
	if agg == "sum_money" {
		return moneySourceGroups(db, f, source, groupExpr, currency)
	}
	value, _ := source["value"].(string)
	if value == "" && agg != "count" {
		return metricNode{}, errors.New("metric source value is required")
	}
	where, args, err := f.buildWhere()
	if err != nil {
		return metricNode{}, err
	}
	from := " FROM events"
	if where != "" {
		from += " WHERE " + where
	}
	// Each query returns: group, value, count of rows with a non-numeric value.
	var query string
	if agg == "count" {
		query = "SELECT " + groupExpr + " AS g, COUNT(*), 0" + from + " GROUP BY g"
	} else {
		expr, numeric, ok := numericValueExtract(value)
		if !ok {
			return metricNode{}, errors.New("value must be a numeric event field or props.X")
		}
		bad := "CASE WHEN " + expr + " IS NULL OR " + numeric + " THEN 0 ELSE 1 END"
		number := "CASE WHEN " + numeric + " THEN CAST(" + expr + " AS REAL) END"
		switch agg {
		case "sum", "average", "min", "max":
			fn := map[string]string{"sum": "SUM", "average": "AVG", "min": "MIN", "max": "MAX"}[agg]
			query = "SELECT " + groupExpr + " AS g, " + fn + "(" + number + "), SUM(" + bad + ")" + from + " GROUP BY g"
		case "weighted_sum":
			weight, _ := source["weight"].(string)
			weightExpr, weightNumeric, ok := numericValueExtract(weight)
			if !ok {
				return metricNode{}, errors.New("weighted source weight must be numeric")
			}
			query = "SELECT " + groupExpr + " AS g, COALESCE(SUM(CASE WHEN " + numeric + " AND " + weightNumeric + " THEN CAST(" + expr + " AS REAL)*CAST(" + weightExpr + " AS REAL) END),0), 0" + from + " GROUP BY g"
		case "latest", "change":
			result := "MAX(CASE WHEN newest=1 THEN v END)"
			if agg == "change" {
				result = "CASE WHEN COUNT(v)>1 THEN " + result + "-MAX(CASE WHEN oldest=1 THEN v END) END"
			}
			query = "SELECT g, " + result + ", SUM(bad) FROM (SELECT g, v, bad," +
				" ROW_NUMBER() OVER (PARTITION BY g ORDER BY v IS NULL, ts DESC, id DESC) AS newest," +
				" ROW_NUMBER() OVER (PARTITION BY g ORDER BY v IS NULL, ts, id) AS oldest" +
				" FROM (SELECT " + groupExpr + " AS g, " + number + " AS v, " + bad + " AS bad, ts, id" + from + ")) GROUP BY g"
		default:
			return metricNode{}, fmt.Errorf("unsupported numeric aggregation %q", agg)
		}
	}
	rows, err := db.Query(query, args...)
	if err != nil {
		return metricNode{}, err
	}
	defer rows.Close()
	type cell struct {
		value   float64
		present bool
		bad     int64
	}
	cells := map[string]cell{}
	keys := map[string]bool{}
	for rows.Next() {
		var group string
		var number sql.NullFloat64
		var bad int64
		if err := rows.Scan(&group, &number, &bad); err != nil {
			return metricNode{}, err
		}
		cells[group] = cell{number.Float64, number.Valid, bad}
		keys[group] = true
	}
	if err := rows.Err(); err != nil {
		return metricNode{}, err
	}
	// Nothing recorded counts and sums to zero; an average, minimum, maximum
	// or latest value of nothing does not exist.
	zero := agg == "count" || agg == "sum" || agg == "weighted_sum"
	return metricNode{keys: keys, at: func(group string) (float64, error) {
		c := cells[group]
		switch {
		case c.bad > 0:
			return 0, fmt.Errorf("value %q contains %d non-numeric row(s)", value, c.bad)
		case c.present && (math.IsNaN(c.value) || math.IsInf(c.value, 0)):
			return 0, errors.New("numeric aggregate overflow")
		case c.present:
			return c.value, nil
		case zero:
			return 0, nil
		}
		return 0, errNoMetricValue
	}}, nil
}

// moneySourceGroups converts each project's amounts with that project's own
// FX rates. A row that cannot be converted only fails its own group.
func moneySourceGroups(db sqlRunner, f Filter, source map[string]any, groupExpr, currency string) (metricNode, error) {
	q, err := metricMoneyQuery(source, currency)
	if err != nil {
		return metricNode{}, err
	}
	scale := math.Pow10(currencyMinorDigits(q.ReportingCurrency))
	totals, failed, keys := map[string]float64{}, map[string]error{}, map[string]bool{}
	for _, project := range filterProjects(f) {
		pf := f
		pf.ProjectID, pf.ProjectIDs = project, nil
		buckets, err := moneyAggregate(db, pf, q, groupExpr, failed)
		if err != nil {
			return metricNode{}, err
		}
		for group, bucket := range buckets {
			totals[group] += float64(bucket.ValueMinor) / scale
			keys[group] = true
		}
	}
	for group := range failed {
		keys[group] = true
	}
	return metricNode{keys: keys, at: func(group string) (float64, error) {
		if err := failed[group]; err != nil {
			return 0, err
		}
		return totals[group], nil
	}}, nil
}

func filterProjects(f Filter) []string {
	if len(f.ProjectIDs) > 0 {
		return f.ProjectIDs
	}
	return []string{f.ProjectID}
}

// metricSeries asks once per bucket: each question is a short walk along the
// time index, which beats sorting the whole range into buckets.
func metricSeries(db sqlRunner, project string, metric MetricDefinition, f Filter, interval string, loc *time.Location) ([]map[string]any, error) {
	g, err := buildGrid(db, f, interval, loc)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(g.Starts))
	for i, start := range g.Starts {
		bf := f
		bf.Since, bf.Until, bf.PeriodEnd = start, g.bucketEnd(i), g.bucketPeriodEnd(i)
		row := map[string]any{"bucket": time.UnixMilli(start).UTC().Format("2006-01-02"), "ts": start, "interval_ms": bf.Until - start, "aggregation": "calculated"}
		if label := g.label(start); label != "" {
			row["label"] = label
		}
		if value, err := evaluateMetric(db, project, metric, bf, map[string]bool{}); err != nil {
			row["error"] = err.Error()
		} else {
			row["value"] = value
		}
		out = append(out, row)
	}
	return out, nil
}

func groupedCalculatedMetricRows(db sqlRunner, project string, metric MetricDefinition, f Filter, by string, limit int) ([]map[string]any, error) {
	groupExpr, ok := metricGroupExpr(by)
	if !ok {
		return nil, errors.New("invalid metric table group")
	}
	node, err := evaluateMetricGroups(db, project, metric, f, groupExpr, map[string]bool{})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(node.keys))
	for group := range node.keys {
		label := group
		if group == "" {
			label = "(none)"
		}
		value, err := node.at(group)
		row := map[string]any{"group": label, "value": value, "count": 0}
		if err != nil {
			row["error"] = err.Error()
		}
		out = append(out, row)
	}
	// Tables rank groups, so the largest values come first and equal values
	// stay in name order.
	sortMetricRows(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

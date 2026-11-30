package main

import (
	"errors"
	"fmt"
	"strings"
)

// Money inside calculated metrics. A metric source may use
// aggregation "sum_money" with the same fields as a sum_money widget
// (value, currency_field, amount_unit, rate_date_field); amounts convert,
// per event date, into the metric's currency. Nothing here knows an app.

// moneySourceSum sums one money source in the metric's currency. FX rates
// are project-scoped, so across several projects each project converts with
// its own rates and the results are added.
func moneySourceSum(db sqlRunner, f Filter, source map[string]any, currency string) (float64, error) {
	if !validCurrencyCode(currency) {
		return 0, errors.New("a metric with a sum_money source needs a currency")
	}
	cfg := map[string]any{}
	for k, v := range source {
		cfg[k] = v
	}
	cfg["reporting_currency"] = currency
	projects := []string{f.ProjectID}
	if len(f.ProjectIDs) > 0 {
		projects = f.ProjectIDs
	}
	total := 0.0
	for _, project := range projects {
		pf := f
		pf.ProjectID, pf.ProjectIDs = project, nil
		out, err := moneyScalarForWidget(db, pf, cfg)
		if err != nil {
			return 0, err
		}
		n, _ := numericMapValue(out["value"])
		total += n
	}
	return total, nil
}

type metricKind int

const (
	kindNumber metricKind = iota
	kindMoney
)

// validateMetricMoney checks a metric's units before it is saved: money
// needs a currency; money cannot be added to or subtracted from a plain
// number; money times money is meaningless; a referenced money metric must
// use the same currency.
func validateMetricMoney(db sqlRunner, m MetricDefinition) error {
	kind, err := metricExprKind(db, m.ProjectID, m.Expression, strings.ToUpper(m.Currency), map[string]bool{m.Key: true})
	if err != nil {
		return err
	}
	if kind == kindMoney && !validCurrencyCode(m.Currency) {
		return errors.New("a metric with a sum_money source needs a currency")
	}
	return nil
}

func metricExprKind(db sqlRunner, project string, expr map[string]any, currency string, stack map[string]bool) (metricKind, error) {
	if _, ok := expr["context"].(string); ok {
		return kindNumber, nil
	}
	if key, ok := expr["metric"].(string); ok {
		if stack[key] {
			return 0, fmt.Errorf("metric dependency cycle at %q", key)
		}
		ref, err := getMetricDefinition(db, project, key)
		if err != nil {
			return 0, fmt.Errorf("metric %q: %w", key, err)
		}
		stack[key] = true
		defer delete(stack, key)
		kind, err := metricExprKind(db, project, ref.Expression, strings.ToUpper(ref.Currency), stack)
		if err != nil {
			return 0, err
		}
		if kind == kindMoney && !strings.EqualFold(ref.Currency, currency) {
			return 0, fmt.Errorf("metric %q is in %s, not %s", key, ref.Currency, currency)
		}
		return kind, nil
	}
	if source, ok := expr["source"].(map[string]any); ok {
		if agg, _ := source["aggregation"].(string); agg == "sum_money" {
			cfg := map[string]any{"reporting_currency": "EUR"}
			for k, v := range source {
				cfg[k] = v
			}
			if _, err := moneyQueryFromConfig(cfg); err != nil {
				return 0, err
			}
			if rc, _ := source["reporting_currency"].(string); rc != "" && !strings.EqualFold(rc, currency) {
				return 0, fmt.Errorf("source reporting_currency %s differs from the metric currency %s", rc, currency)
			}
			return kindMoney, nil
		}
		return kindNumber, nil
	}
	left, _ := expr["left"].(map[string]any)
	right, _ := expr["right"].(map[string]any)
	l, err := metricExprKind(db, project, left, currency, stack)
	if err != nil {
		return 0, err
	}
	r, err := metricExprKind(db, project, right, currency, stack)
	if err != nil {
		return 0, err
	}
	switch op, _ := expr["op"].(string); op {
	case "add", "subtract":
		if l != r {
			return 0, fmt.Errorf("cannot %s money and a plain number", op)
		}
		return l, nil
	case "multiply":
		if l == kindMoney && r == kindMoney {
			return 0, errors.New("cannot multiply money by money")
		}
		if l == kindMoney || r == kindMoney {
			return kindMoney, nil
		}
		return kindNumber, nil
	default: // divide, safe_divide
		if l == kindNumber && r == kindMoney {
			return 0, errors.New("cannot divide a plain number by money")
		}
		if l == kindMoney && r == kindNumber {
			return kindMoney, nil
		}
		return kindNumber, nil // money / money is a ratio
	}
}

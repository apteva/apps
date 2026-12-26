package main

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Several series on one timeseries widget. A widget config may carry
// "series": a list of entries, each a saved metric ({"metric": key}) or a
// plain filter + aggregation ({"app", "topic", "aggregation", "value", ...}),
// plus optional "key", "label" and "style" ("bar" or "line"). Every entry
// shares the widget's window, interval, timezone, where and dashboard
// filters, so buckets line up. A config without "series" is unchanged.

const maxWidgetSeries = 8

// widgetSeriesKeys are the per-entry settings; everything else comes from
// the widget.
var widgetSeriesKeys = map[string]bool{"key": true, "label": true, "style": true}

func widgetSeriesEntries(cfg map[string]any) ([]map[string]any, bool) {
	raw, ok := cfg["series"].([]any)
	if !ok {
		return nil, false
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		entry, _ := item.(map[string]any)
		out = append(out, entry)
	}
	return out, true
}

// seriesUnit describes what an entry measures, so entries on one chart can
// be checked to share an axis: money in one currency, or plain numbers.
func seriesUnit(db sqlRunner, projectID string, entry map[string]any) (string, error) {
	if key, _ := entry["metric"].(string); key != "" {
		m, err := getMetricDefinition(db, projectID, key)
		if err != nil {
			return "", fmt.Errorf("series metric %q: %w", key, err)
		}
		kind, err := metricExprKind(db, projectID, m.Expression, strings.ToUpper(m.Currency), map[string]bool{key: true})
		if err != nil {
			return "", err
		}
		if kind == kindMoney {
			return "money:" + strings.ToUpper(m.Currency), nil
		}
		return "number", nil
	}
	if agg, _ := entry["aggregation"].(string); agg == "sum_money" {
		currency, _ := entry["reporting_currency"].(string)
		return "money:" + strings.ToUpper(currency), nil
	}
	return "number", nil
}

// validateWidgetSeries checks a series list before it is saved.
func validateWidgetSeries(db sqlRunner, projectID, widgetType string, cfg map[string]any) error {
	entries, ok := widgetSeriesEntries(cfg)
	if !ok {
		if _, present := cfg["series"]; present {
			return errors.New("series must be a list")
		}
		return nil
	}
	if widgetType != "timeseries" {
		return errors.New("series is only supported on timeseries widgets")
	}
	if len(entries) == 0 || len(entries) > maxWidgetSeries {
		return fmt.Errorf("series needs 1 to %d entries", maxWidgetSeries)
	}
	unit := ""
	keys := map[string]bool{}
	for i, entry := range entries {
		if entry == nil {
			return fmt.Errorf("series entry %d must be an object", i+1)
		}
		key := seriesEntryKey(entry, i)
		if keys[key] {
			return fmt.Errorf("series key %q is used twice", key)
		}
		keys[key] = true
		if style, _ := entry["style"].(string); style != "" && style != "bar" && style != "line" {
			return fmt.Errorf("series style must be bar or line, not %q", style)
		}
		u, err := seriesUnit(db, projectID, entry)
		if err != nil {
			return err
		}
		if unit != "" && u != unit {
			return fmt.Errorf("series on one chart must share a unit: %s and %s", strings.TrimPrefix(unit, "money:"), strings.TrimPrefix(u, "money:"))
		}
		unit = u
	}
	return nil
}

func seriesEntryKey(entry map[string]any, i int) string {
	if key, _ := entry["key"].(string); key != "" {
		return key
	}
	if key, _ := entry["metric"].(string); key != "" {
		return key
	}
	return fmt.Sprintf("series_%d", i+1)
}

// evaluateMultiSeries evaluates each entry as a single-series timeseries
// over the widget's shared settings.
func evaluateMultiSeries(db sqlRunner, projectID string, projectIDs []string, w DashboardWidget, selectedFilters map[string]any, entries []map[string]any) (map[string]any, error) {
	if err := validateWidgetSeries(db, projectID, w.Type, w.Config); err != nil {
		return nil, err
	}
	shared, err := sharedSeriesRange(db, projectID, projectIDs, w.Config, entries)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(entries))
	for i, entry := range entries {
		cfg := map[string]any{}
		for k, v := range w.Config {
			switch k {
			case "series", "metric", "app", "topic", "source", "aggregation", "value", "by",
				"currency_field", "reporting_currency", "amount_unit", "rate_date_field":
			default:
				cfg[k] = v
			}
		}
		for k, v := range entry {
			if !widgetSeriesKeys[k] {
				cfg[k] = v
			}
		}
		// An entry's own filter applies on top of the widget's.
		if _, own := entry["where"]; own {
			if where, ok := w.Config["where"]; ok {
				cfg[sharedWhere] = where
			}
		}
		for k, v := range shared {
			cfg[k] = v
		}
		result, err := evaluateWidgetScoped(db, projectID, projectIDs, DashboardWidget{Type: "timeseries", Config: cfg}, selectedFilters)
		if err != nil {
			return nil, fmt.Errorf("series %q: %w", seriesEntryKey(entry, i), err)
		}
		style, _ := entry["style"].(string)
		if style == "" {
			style = "line"
		}
		label, _ := entry["label"].(string)
		if label == "" {
			label, _ = result["metric_label"].(string)
		}
		item := map[string]any{"key": seriesEntryKey(entry, i), "label": label, "style": style, "series": result["series"]}
		for _, k := range []string{"metric", "metric_label", "aggregation", "format", "currency", "unit", "fx", "breakdown"} {
			if v, ok := result[k]; ok {
				item[k] = v
			}
		}
		out = append(out, item)
	}
	return map[string]any{"type": "timeseries", "multi": out}, nil
}

// Internal config keys giving an unbounded ("all") multi-series chart one
// range, so every series gets the same buckets.
const (
	sharedRangeSince = "__range_since"
	sharedRangeUntil = "__range_until"
	sharedWhere      = "__where"
)

// sharedSeriesRange spans the events of every entry when the window has no
// bound. A metric entry spans the whole project, as a metric series does.
func sharedSeriesRange(db sqlRunner, projectID string, projectIDs []string, cfg map[string]any, entries []map[string]any) (map[string]any, error) {
	loc, err := widgetTimezone(cfg)
	if err != nil {
		return nil, err
	}
	if _, _, bounded := windowRange(stringConfig(cfg, "window", "24h"), loc, time.Now()); bounded {
		return nil, nil
	}
	var lo, hi int64
	for _, entry := range entries {
		f := Filter{ProjectID: projectID, ProjectIDs: projectIDs}
		if projectIDs != nil {
			f.ProjectID = ""
		}
		if key, _ := entry["metric"].(string); key == "" {
			f.App = stringConfig(entry, "app", stringConfig(cfg, "app", ""))
			f.Topic = stringConfig(entry, "topic", stringConfig(cfg, "topic", ""))
		}
		l, h, found, err := eventRange(db, f)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		if lo == 0 || l < lo {
			lo = l
		}
		if h > hi {
			hi = h
		}
	}
	if lo == 0 {
		return nil, nil
	}
	return map[string]any{sharedRangeSince: lo, sharedRangeUntil: hi + 1}, nil
}

package main

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Calendar windows and buckets. Fixed intervals (minute, hour, day) stay
// evenly spaced in UTC as before; week and month buckets and the calendar
// windows below follow the calendar of the widget's timezone (default UTC),
// so a month is a month whatever its length and a DST change moves nothing.

const maxCalendarMonths = 120

// widgetTimezone returns the widget's IANA timezone, UTC when unset.
func widgetTimezone(cfg map[string]any) (*time.Location, error) {
	name := strings.TrimSpace(stringConfig(cfg, "timezone", ""))
	if name == "" || name == "UTC" {
		return time.UTC, nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("timezone %q: %w", name, err)
	}
	return loc, nil
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func startOfWeek(t time.Time) time.Time {
	weekday := int(t.Weekday())
	if weekday == 0 {
		weekday = 7
	}
	return startOfDay(t).AddDate(0, 0, 1-weekday)
}

func startOfMonth(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
}

// calendarWindow is a window expressed in calendar units.
type calendarWindow struct {
	unit   string // "week" or "month"
	count  int    // length in units
	offset int    // 0 = ends now (to date), 1 = the previous complete unit
}

// parseCalendarWindow recognises this_week, last_week, this_month,
// last_month and Nmo (the current month and the N-1 before it).
func parseCalendarWindow(s string) (calendarWindow, bool) {
	switch s {
	case "this_week":
		return calendarWindow{unit: "week", count: 1}, true
	case "last_week":
		return calendarWindow{unit: "week", count: 1, offset: 1}, true
	case "this_month":
		return calendarWindow{unit: "month", count: 1}, true
	case "last_month":
		return calendarWindow{unit: "month", count: 1, offset: 1}, true
	}
	if strings.HasSuffix(s, "mo") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "mo"))
		if err == nil && n > 0 && n <= maxCalendarMonths {
			return calendarWindow{unit: "month", count: n}, true
		}
	}
	return calendarWindow{}, false
}

func (w calendarWindow) shift(t time.Time, units int) time.Time {
	if w.unit == "week" {
		return t.AddDate(0, 0, 7*units)
	}
	return t.AddDate(0, units, 0)
}

// windowRange resolves a widget window to [since, until) in unix ms.
// ok is false for "all" (no bound).
func windowRange(window string, loc *time.Location, now time.Time) (since, until int64, ok bool) {
	if window == "" {
		window = "24h"
	}
	if cw, isCal := parseCalendarWindow(window); isCal {
		local := now.In(loc)
		var current time.Time
		if cw.unit == "week" {
			current = startOfWeek(local)
		} else {
			current = startOfMonth(local)
		}
		if cw.offset > 0 {
			end := cw.shift(current, 1-cw.offset)
			return cw.shift(end, -cw.count).UnixMilli(), end.UnixMilli(), true
		}
		return cw.shift(current, 1-cw.count).UnixMilli(), now.UnixMilli() + 1, true
	}
	ms := windowMillis(window)
	if ms <= 0 {
		return 0, 0, false
	}
	until = now.UnixMilli() + 1
	return until - ms, until, true
}

// windowPeriodEnd is when the calendar period containing a window is over:
// the end of this month for this_month. Other windows end at until.
func windowPeriodEnd(window string, loc *time.Location, until int64) int64 {
	cw, isCal := parseCalendarWindow(window)
	if !isCal || cw.offset > 0 {
		return until
	}
	last := time.UnixMilli(until - 1).In(loc)
	if cw.unit == "week" {
		return cw.shift(startOfWeek(last), 1).UnixMilli()
	}
	return cw.shift(startOfMonth(last), 1).UnixMilli()
}

// previousWindowRange is the period a stat compares against: the same
// window moved back by its own length. Calendar windows move by calendar
// units, so this_month compares the same days of last month.
func previousWindowRange(window string, loc *time.Location, since, until int64) (int64, int64, bool) {
	if cw, isCal := parseCalendarWindow(window); isCal {
		s := time.UnixMilli(since).In(loc)
		u := time.UnixMilli(until).In(loc)
		// The last days of a long month have no counterpart in a shorter one
		// and AddDate would spill into the current period: stop where it starts.
		end := min(cw.shift(u, -cw.count).UnixMilli(), since)
		return cw.shift(s, -cw.count).UnixMilli(), end, true
	}
	period := windowMillis(window)
	if period <= 0 || since <= 0 {
		return 0, 0, false
	}
	return since - period, since, true
}

// timeGrid lists the starts of a series' buckets and the series end.
type timeGrid struct {
	Starts   []int64
	End      int64
	Interval string
	Loc      *time.Location
	Step     int64 // fixed grids only
}

func (g timeGrid) calendar() bool { return g.Step == 0 }

// bucketExpr is a SQL expression giving, for each row, the start (unix ms)
// of the bucket it falls in. Callers filter rows to [Starts[0], End).
func (g timeGrid) bucketExpr() string {
	if !g.calendar() {
		return fmt.Sprintf("((ts / %d) * %d)", g.Step, g.Step)
	}
	if len(g.Starts) == 0 {
		return "0"
	}
	if len(g.Starts) == 1 {
		return strconv.FormatInt(g.Starts[0], 10)
	}
	var b strings.Builder
	b.WriteString("(CASE")
	for i := 1; i < len(g.Starts); i++ {
		fmt.Fprintf(&b, " WHEN ts < %d THEN %d", g.Starts[i], g.Starts[i-1])
	}
	fmt.Fprintf(&b, " ELSE %d END)", g.Starts[len(g.Starts)-1])
	return b.String()
}

func (g timeGrid) bucketEnd(i int) int64 {
	if i+1 < len(g.Starts) {
		return g.Starts[i+1]
	}
	return g.End
}

// bucketPeriodEnd is when bucket i is over, also for the last one, which the
// series cuts off at the end of its range.
func (g timeGrid) bucketPeriodEnd(i int) int64 {
	if !g.calendar() {
		return g.Starts[i] + g.Step
	}
	t := time.UnixMilli(g.Starts[i]).In(g.Loc)
	switch g.Interval {
	case "day":
		return t.AddDate(0, 0, 1).UnixMilli()
	case "week":
		return t.AddDate(0, 0, 7).UnixMilli()
	}
	return t.AddDate(0, 1, 0).UnixMilli()
}

// label is a human bucket name in the grid's timezone: 2026-03 for a
// month, 2026-W11 for a week; empty for fixed grids.
func (g timeGrid) label(start int64) string {
	if !g.calendar() {
		return ""
	}
	t := time.UnixMilli(start).In(g.Loc)
	switch g.Interval {
	case "day":
		return t.Format("2006-01-02")
	case "week":
		year, week := t.ISOWeek()
		return fmt.Sprintf("%04d-W%02d", year, week)
	}
	return t.Format("2006-01")
}

// buildGrid returns the buckets for a series over f's range. Without a
// range it spans the matching events, as seriesGrid always has.
func buildGrid(db sqlRunner, f Filter, interval string, loc *time.Location) (timeGrid, error) {
	if loc == nil {
		loc = time.UTC
	}
	if interval == "auto" {
		var err error
		if interval, err = autoInterval(db, f); err != nil {
			return timeGrid{}, err
		}
	}
	// Days follow the widget's timezone (local midnights, 23- and 25-hour
	// days included); in UTC they stay fixed steps as before.
	localDays := interval == "day" && loc != time.UTC
	if interval != "week" && interval != "month" && !localDays {
		start, end, step, err := seriesGrid(db, f, interval)
		if err != nil {
			return timeGrid{}, err
		}
		g := timeGrid{End: end, Interval: interval, Loc: time.UTC, Step: step}
		for ts := start; ts < end && len(g.Starts) < maxSeriesPoints; ts += step {
			g.Starts = append(g.Starts, ts)
		}
		return g, nil
	}
	start, end := f.Since, f.Until
	if start == 0 || end == 0 {
		lo, hi, found, err := eventRange(db, f)
		if err != nil {
			return timeGrid{}, err
		}
		if !found {
			return timeGrid{Interval: interval, Loc: loc}, nil
		}
		if start == 0 {
			start = lo
		}
		if end == 0 {
			end = hi + 1
		}
	}
	if end <= start {
		return timeGrid{}, fmt.Errorf("until must be after since")
	}
	g := timeGrid{End: end, Interval: interval, Loc: loc}
	t := time.UnixMilli(start).In(loc)
	switch interval {
	case "day":
		t = startOfDay(t)
	case "week":
		t = startOfWeek(t)
	default:
		t = startOfMonth(t)
	}
	for t.UnixMilli() < end && len(g.Starts) < maxSeriesPoints {
		g.Starts = append(g.Starts, t.UnixMilli())
		switch interval {
		case "day":
			t = t.AddDate(0, 0, 1)
		case "week":
			t = t.AddDate(0, 0, 7)
		default:
			t = t.AddDate(0, 1, 0)
		}
	}
	return g, nil
}

// clip narrows f to the grid, so rows before the first bucket (a calendar
// bucket starting before the window) are counted in full and none fall
// outside the CASE.
func (g timeGrid) clip(f Filter) Filter {
	if len(g.Starts) == 0 {
		return f
	}
	f.Since = g.Starts[0]
	f.Until = g.End
	return f
}

// fill returns one row per bucket in order, zero-filling empty buckets.
// rows carry "bucket" as the start in ms (number or numeric string) or as
// an RFC3339 / date string.
func (g timeGrid) fill(rows []map[string]any, aggregation string) []map[string]any {
	if len(g.Starts) == 0 {
		return []map[string]any{}
	}
	byStart := map[int64]map[string]any{}
	for _, row := range rows {
		if start, ok := bucketStart(row["bucket"]); ok {
			byStart[start] = row
		}
	}
	out := make([]map[string]any, 0, len(g.Starts))
	for i, start := range g.Starts {
		row := byStart[start]
		if row == nil {
			row = map[string]any{"count": int64(0), "value": nil, "aggregation": aggregation}
			if aggregation == "count" || aggregation == "sum" || aggregation == "sum_money" || aggregation == "distinct" {
				row["value"] = float64(0)
			}
		}
		row["bucket"] = time.UnixMilli(start).UTC().Format(time.RFC3339)
		row["ts"] = start
		row["interval_ms"] = g.bucketEnd(i) - start
		if label := g.label(start); label != "" {
			row["label"] = label
		}
		out = append(out, row)
	}
	return out
}

func bucketStart(v any) (int64, bool) {
	switch b := v.(type) {
	case int64:
		return b, true
	case float64:
		return int64(b), true
	case string:
		if n, err := strconv.ParseInt(b, 10, 64); err == nil {
			return n, true
		}
		if t, err := time.Parse(time.RFC3339, b); err == nil {
			return t.UnixMilli(), true
		}
		if t, err := time.Parse("2006-01-02", b); err == nil {
			return t.UnixMilli(), true
		}
	}
	return 0, false
}

// eventRange is the first and last ts of events matching f.
func eventRange(db sqlRunner, f Filter) (lo, hi int64, found bool, err error) {
	where, args, err := f.buildWhere()
	if err != nil {
		return 0, 0, false, err
	}
	q := `SELECT MIN(ts),MAX(ts) FROM events`
	if where != "" {
		q += " WHERE " + where
	}
	var l, h sql.NullInt64
	if err := db.QueryRow(q, args...).Scan(&l, &h); err != nil {
		return 0, 0, false, err
	}
	return l.Int64, h.Int64, l.Valid, nil
}

// autoInterval picks buckets that suit the range: days up to about six
// weeks, weeks up to about seven months, months beyond. An unbounded range
// uses the span of the matching events.
func autoInterval(db sqlRunner, f Filter) (string, error) {
	start, end := f.Since, f.Until
	if start == 0 || end == 0 {
		lo, hi, found, err := eventRange(db, f)
		if err != nil {
			return "", err
		}
		if !found {
			return "day", nil
		}
		if start == 0 {
			start = lo
		}
		if end == 0 {
			end = hi
		}
	}
	const day = int64(24 * time.Hour / time.Millisecond)
	switch span := end - start; {
	case span <= 45*day:
		return "day", nil
	case span <= 215*day:
		return "week", nil
	default:
		return "month", nil
	}
}

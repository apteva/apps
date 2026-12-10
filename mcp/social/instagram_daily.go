// instagram_daily — daily Instagram views and interactions. Meta reports
// these only as a total for a window, never as a daily series, so Social
// asks for one day at a time and keeps the days it already collected.
package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	// instagramDailyMaxCalls bounds one collection; a longer range fills in
	// over the next ones.
	instagramDailyMaxCalls = 35
	// Meta still revises recent days, so these are read again every time.
	instagramDailyRecentDays = 2
)

// instagramDailyMetrics maps Meta's names to Social's, in request order.
var instagramDailyMetrics = []struct{ name, as string }{
	{"views", "views"},
	{"total_interactions", "engagements"},
	{"likes", "likes"},
	{"comments", "comments"},
	{"shares", "shares"},
	{"saves", "saves"},
}

// instagramDailySeries returns every completed day in the query's range that
// is stored or can be read now. missing counts the days left out.
func instagramDailySeries(ctx *sdk.AppCtx, connID, socialAccountID int64, instagramAccountID, token string, query analyticsQuery, now time.Time) (series insightSeries, missing int, err error) {
	start, end := query.dates()
	first, err := time.Parse("2006-01-02", start)
	if err != nil {
		return nil, 0, err
	}
	last, err := time.Parse("2006-01-02", end)
	if err != nil {
		return nil, 0, err
	}
	yesterday := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -1)
	if last.After(yesterday) {
		last = yesterday
	}
	if last.Before(first) {
		return nil, 0, nil
	}
	values, err := storedInstagramDays(ctx.AppDB(), socialAccountID, first, last)
	if err != nil {
		return nil, 0, err
	}
	recent := yesterday.AddDate(0, 0, -(instagramDailyRecentDays - 1))
	calls := 0
	// Newest first, so a limit or an error costs the oldest days.
	for day := last; !day.Before(first) && calls < instagramDailyMaxCalls; day = day.AddDate(0, 0, -1) {
		date := day.Format("2006-01-02")
		if _, stored := values[date]["views"]; stored && day.Before(recent) {
			continue
		}
		calls++
		var got map[string]int64
		if got, err = fetchInstagramDay(ctx, connID, instagramAccountID, token, day); err != nil {
			break
		}
		if len(got) > 0 {
			values[date] = got
		}
	}
	series = insightSeries{}
	for day := first; !day.After(last); day = day.AddDate(0, 0, 1) {
		date := day.Format("2006-01-02")
		if _, ok := values[date]["views"]; !ok {
			missing++
		}
		for _, metric := range instagramDailyMetrics {
			if value, ok := values[date][metric.as]; ok {
				// The hour Meta stamps on its own daily reach.
				series[metric.as] = append(series[metric.as], insightPoint{Time: date + "T08:00:00+0000", Value: value})
			}
		}
	}
	return series, missing, err
}

func storedInstagramDays(db *sql.DB, socialAccountID int64, first, last time.Time) (map[string]map[string]int64, error) {
	out := map[string]map[string]int64{}
	rows, err := db.Query(`SELECT metric, substr(point_time,1,10), value FROM social_metric_points
		WHERE social_account_id=? AND platform='instagram' AND scope='account' AND period='day' AND status='ok' AND dimensions_key='' AND source=?
		  AND point_time>=? AND point_time<? ORDER BY point_time, id`,
		socialAccountID, accountMetricSource("instagram", "series"), first.Format("2006-01-02"), last.AddDate(0, 0, 1).Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var metric, date string
		var value int64
		if err := rows.Scan(&metric, &date, &value); err != nil {
			return nil, err
		}
		if out[date] == nil {
			out[date] = map[string]int64{}
		}
		out[date][metric] = value
	}
	return out, rows.Err()
}

func fetchInstagramDay(ctx *sdk.AppCtx, connID int64, instagramAccountID, token string, day time.Time) (map[string]int64, error) {
	names := make([]string, 0, len(instagramDailyMetrics))
	as := map[string]string{}
	for _, metric := range instagramDailyMetrics {
		names = append(names, metric.name)
		as[metric.name] = metric.as
	}
	res, err := ctx.PlatformAPI().ExecuteIntegrationTool(connID, "get_account_insights", map[string]any{
		"instagramAccountId": instagramAccountID,
		"metric":             strings.Join(names, ","),
		"period":             "day",
		"metric_type":        "total_value",
		"since":              day.Format("2006-01-02"),
		"until":              day.AddDate(0, 0, 1).Format("2006-01-02"),
		"access_token":       token,
	})
	if err == nil && (res == nil || !res.Success) {
		err = upstreamError(res)
	}
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data []struct {
			Name  string `json:"name"`
			Total *struct {
				Value int64 `json:"value"`
			} `json:"total_value"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.Data, &resp); err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, item := range resp.Data {
		if name := as[item.Name]; name != "" && item.Total != nil {
			out[name] = item.Total.Value
		}
	}
	return out, nil
}

// addInstagramDaily adds daily views and interactions, and their totals for
// the range. Reach and followers stand even when these are unavailable.
func addInstagramDaily(ctx *sdk.AppCtx, out *accountMetricsResult, connID int64, instagramAccountID, token string, query analyticsQuery, now time.Time) {
	series, missing, err := instagramDailySeries(ctx, connID, out.SocialAccountID, instagramAccountID, token, query, now)
	if err != nil {
		out.Reason = "Some Instagram views and interactions are unavailable: " + err.Error()
	} else if missing > 0 {
		out.Reason = fmt.Sprintf("Instagram views and interactions are missing for %d days of this range.", missing)
	}
	totals := map[string]*int64{"views": &out.Views, "engagements": &out.Engagements, "likes": &out.Likes, "comments": &out.Comments, "shares": &out.Shares, "saves": &out.Saves}
	for name, points := range series {
		if len(points) == 0 {
			continue
		}
		if out.Insights == nil {
			out.Insights = insightSeries{}
		}
		out.Insights[name] = points
		for _, point := range points {
			*totals[name] += point.Value
		}
		out.known = append(out.known, name)
	}
}

package main

import (
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func TestTikTokVideoTotalsWalkEveryPage(t *testing.T) {
	pf := funcPlatform{recordingPlatform: newRecordingPlatform()}
	pf.answer = func(tool string, input map[string]any) *sdk.ExecuteResult {
		if tool != "list_videos" {
			t.Errorf("unexpected tool %s", tool)
		}
		if input["cursor"] == nil {
			return okJSON(`{"data":{"videos":[{"view_count":100,"like_count":10,"comment_count":2,"share_count":1}],"cursor":1747915200,"has_more":true}}`)
		}
		if input["cursor"] != int64(1747915200) {
			t.Errorf("cursor not passed on: %v", input["cursor"])
		}
		return okJSON(`{"data":{"videos":[{"view_count":50,"like_count":5,"comment_count":1,"share_count":0}],"cursor":0,"has_more":false}}`)
	}
	ctx := newSocialCtx(t, pf)
	totals, err := tiktokVideoTotals(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	if totals["views"] != 150 || totals["likes"] != 15 || totals["comments"] != 3 || totals["shares"] != 1 {
		t.Fatalf("%v", totals)
	}
}

func TestTikTokVideoTotalsRefuseAPartialWalk(t *testing.T) {
	pf := funcPlatform{recordingPlatform: newRecordingPlatform()}
	pf.answer = func(string, map[string]any) *sdk.ExecuteResult {
		return okJSON(`{"data":{"videos":[],"has_more":true}}`)
	}
	ctx := newSocialCtx(t, pf)
	if totals, err := tiktokVideoTotals(ctx, 20); err == nil {
		t.Fatalf("partial totals accepted: %v", totals)
	}
}

func lifetimeDay(t *testing.T, app *App, ctx *sdk.AppCtx, lifetime map[string]int64) {
	t.Helper()
	res := accountMetricsResult{SocialAccountID: 4, Platform: "tiktok", Status: "ok", Followers: 10, Lifetime: lifetime}
	if err := app.persistAccountMetrics(ctx, "test-proj", res, analyticsQuery{RangeDays: 28}); err != nil {
		t.Fatal(err)
	}
}

func dayValue(t *testing.T, ctx *sdk.AppCtx, metric, day string) (int64, bool) {
	t.Helper()
	var value int64
	err := ctx.AppDB().QueryRow(`SELECT value FROM social_metric_points WHERE social_account_id=4 AND metric=? AND period='day' AND date(point_time)=?`, metric, day).Scan(&value)
	return value, err == nil
}

func seedLifetime(t *testing.T, ctx *sdk.AppCtx, metric string, at time.Time, value int64) {
	t.Helper()
	if err := insertSocialMetricPointDB(ctx.AppDB(), "test-proj", 0, 4, 0, 0, "tiktok", "account", "lifetime_"+metric, "lifetime", at.Format(time.RFC3339), value, "tiktok_totals", "ok", ""); err != nil {
		t.Fatal(err)
	}
}

func TestTikTokDailyViewsAreTheGrowthSinceYesterday(t *testing.T) {
	app := &App{}
	ctx := newSocialCtx(t, newRecordingPlatform())
	now := time.Now().UTC()
	today, yesterday := now.Format("2006-01-02"), now.AddDate(0, 0, -1)

	// First collection: nothing to compare with yet.
	lifetimeDay(t, app, ctx, map[string]int64{"views": 1000, "likes": 100, "comments": 10, "shares": 5})
	if _, ok := dayValue(t, ctx, "views", today); ok {
		t.Fatal("a day value was recorded without yesterday's total")
	}

	for metric, value := range map[string]int64{"views": 900, "likes": 90, "comments": 10, "shares": 4} {
		seedLifetime(t, ctx, metric, yesterday, value)
	}
	lifetimeDay(t, app, ctx, map[string]int64{"views": 1000, "likes": 100, "comments": 10, "shares": 5})
	// A later collection the same day replaces the day's value.
	lifetimeDay(t, app, ctx, map[string]int64{"views": 1040, "likes": 103, "comments": 12, "shares": 5})
	for metric, want := range map[string]int64{"views": 140, "likes": 13, "comments": 2, "shares": 1} {
		if got, ok := dayValue(t, ctx, metric, today); !ok || got != want {
			t.Errorf("%s today = %d (%v), want %d", metric, got, ok, want)
		}
	}
}

func TestTikTokDailyViewsSkipGapsAndDrops(t *testing.T) {
	app := &App{}
	ctx := newSocialCtx(t, newRecordingPlatform())
	now := time.Now().UTC()
	today := now.Format("2006-01-02")
	// Last total is two days old: today's value would cover two days.
	seedLifetime(t, ctx, "views", now.AddDate(0, 0, -2), 500)
	// A video was deleted since yesterday: the total shrank.
	seedLifetime(t, ctx, "likes", now.AddDate(0, 0, -1), 80)
	lifetimeDay(t, app, ctx, map[string]int64{"views": 900, "likes": 60})
	if _, ok := dayValue(t, ctx, "views", today); ok {
		t.Error("a two-day gap was recorded as one day")
	}
	if _, ok := dayValue(t, ctx, "likes", today); ok {
		t.Error("a shrinking total was recorded")
	}
}

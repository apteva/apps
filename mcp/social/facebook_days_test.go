package main

import (
	"os"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func TestFacebookInsightDaysAreDatedByTheDayTheyCover(t *testing.T) {
	pf := funcPlatform{recordingPlatform: newRecordingPlatform()}
	pf.answer = func(tool string, input map[string]any) *sdk.ExecuteResult {
		if tool == "list_pages" {
			return okJSON(`{"data":[{"id":"p1","followers_count":50}]}`)
		}
		if input["since"] != "2026-10-30" || input["until"] != "2026-11-02" {
			t.Errorf("range %v..%v must include the last day asked for", input["since"], input["until"])
		}
		// The clocks change on Nov 1.
		return okJSON(`{"data":[{"name":"` + input["metric"].(string) + `","values":[{"value":1,"end_time":"2026-10-31T07:00:00+0000"},{"value":2,"end_time":"2026-11-01T07:00:00+0000"},{"value":3,"end_time":"2026-11-02T08:00:00+0000"}]}]}`)
	}
	ctx := newSocialCtx(t, pf)
	out := (&App{}).getFacebookAccountMetrics(ctx, accountMetricsResult{Platform: "facebook"}, 14, "p1", testPageCreds, "day", analyticsQuery{StartDate: "2026-10-30", EndDate: "2026-11-01"})
	for _, name := range []string{"views", "reach", "page_post_engagements"} {
		points := out.Insights[name]
		if len(points) != 3 {
			t.Fatalf("%s: %+v", name, points)
		}
		for i, want := range []string{"2026-10-30", "2026-10-31", "2026-11-01"} {
			if points[i].Time[:10] != want || points[i].Value != int64(i+1) {
				t.Fatalf("%s[%d] = %+v, want %s", name, i, points[i], want)
			}
		}
	}
}

func TestFacebookInsightRangeStopsBeforeToday(t *testing.T) {
	now := time.Date(2026, 12, 10, 7, 0, 0, 0, time.UTC)
	for end, want := range map[string]string{"2026-12-10": "2026-12-10", "2026-12-09": "2026-12-10", "2026-12-01": "2026-12-02"} {
		if _, until := facebookInsightRange(analyticsQuery{StartDate: "2026-11-20", EndDate: end}, now); until != want {
			t.Errorf("end %s: until %s, want %s", end, until, want)
		}
	}
}

func TestFacebookInsightDaysMigration(t *testing.T) {
	ctx := newSocialCtx(t, funcPlatform{recordingPlatform: newRecordingPlatform()})
	db := ctx.AppDB()
	add := func(platform, source, period, at string, value int) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO social_metric_points(project_id,social_account_id,platform,scope,metric,period,point_time,value,source) VALUES('p',1,?,'account','views',?,?,?,?)`, platform, period, at, value, source); err != nil {
			t.Fatal(err)
		}
	}
	for i, at := range []string{"2026-11-01T07:00:00Z", "2026-11-02T08:00:00Z", "2026-11-03T08:00:00Z", "2026-11-04T08:00:00Z"} {
		add("facebook", "facebook_insights", "day", at, i)
	}
	add("facebook", "facebook_snapshot", "snapshot", "2026-11-04T09:00:00Z", 10)
	add("instagram", "instagram_insights", "day", "2026-11-04T08:00:00Z", 11)
	script, err := os.ReadFile("migrations/043_facebook_insight_days.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(script)); err != nil {
		t.Fatal(err)
	}
	for value, want := range map[int]string{0: "2026-10-31T07:00:00Z", 1: "2026-11-01T08:00:00Z", 2: "2026-11-02T08:00:00Z", 3: "2026-11-03T08:00:00Z", 10: "2026-11-04T09:00:00Z", 11: "2026-11-04T08:00:00Z"} {
		var got string
		if err := db.QueryRow(`SELECT point_time FROM social_metric_points WHERE value=?`, value).Scan(&got); err != nil || got != want {
			t.Errorf("value %d at %q, want %q (%v)", value, got, want, err)
		}
	}
}

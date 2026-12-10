package main

import (
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

const testPageCreds = `{"access_token":"page-token"}`

func metaError(code int, message string) *sdk.ExecuteResult {
	body, _ := json.Marshal(map[string]any{"error": map[string]any{"code": code, "message": message}})
	return &sdk.ExecuteResult{Success: false, Status: 400, Data: body}
}

func TestFacebookFollowersSurviveRemovedInsights(t *testing.T) {
	pf := funcPlatform{recordingPlatform: newRecordingPlatform()}
	pf.answer = func(tool string, input map[string]any) *sdk.ExecuteResult {
		if tool == "list_pages" {
			return okJSON(`{"data":[{"id":"p1","followers_count":3168,"fan_count":3100}]}`)
		}
		return metaError(100, "(#100) The value must be a valid insights metric")
	}
	ctx := newSocialCtx(t, pf)
	out := (&App{}).getFacebookAccountMetrics(ctx, accountMetricsResult{Platform: "facebook"}, 14, "p1", testPageCreds, "day", analyticsQuery{RangeDays: 7})
	if out.Status != "ok" || out.Followers != 3168 {
		t.Fatalf("followers lost with insights: %+v", out)
	}
	if !strings.Contains(out.Reason, "page_media_view") || !strings.Contains(out.Reason, "valid insights metric") {
		t.Fatalf("reason must name the failing metric and Meta's message: %q", out.Reason)
	}
}

func TestFacebookInsightsUseCurrentMetrics(t *testing.T) {
	pf := funcPlatform{recordingPlatform: newRecordingPlatform()}
	pf.answer = func(tool string, input map[string]any) *sdk.ExecuteResult {
		if tool == "list_pages" {
			return okJSON(`{"data":[{"id":"p1","followers_count":50}]}`)
		}
		metric := input["metric"].(string)
		if input["access_token"] != "page-token" {
			t.Errorf("%s not called with the Page token", metric)
		}
		switch metric {
		case "page_media_view":
			return okJSON(`{"data":[{"name":"page_media_view","values":[{"value":10,"end_time":"2026-12-01T08:00:00+0000"},{"value":15,"end_time":"2026-12-02T08:00:00+0000"}]}]}`)
		case "page_total_media_view_unique":
			return okJSON(`{"data":[{"name":"page_total_media_view_unique","values":[{"value":7,"end_time":"2026-12-02T08:00:00+0000"}]}]}`)
		case "page_post_engagements":
			return okJSON(`{"data":[{"name":"page_post_engagements","values":[{"value":3,"end_time":"2026-12-02T08:00:00+0000"}]}]}`)
		}
		t.Errorf("removed or unknown metric requested: %s", metric)
		return metaError(100, "(#100) The value must be a valid insights metric")
	}
	ctx := newSocialCtx(t, pf)
	out := (&App{}).getFacebookAccountMetrics(ctx, accountMetricsResult{Platform: "facebook"}, 14, "p1", testPageCreds, "day", analyticsQuery{RangeDays: 7})
	if out.Status != "ok" || out.Reason != "" || out.Followers != 50 || out.Views != 25 || out.Reach != 7 || out.Engagements != 3 {
		t.Fatalf("%+v", out)
	}
	if len(out.Insights["views"]) != 2 || len(out.Insights["reach"]) != 1 || out.Insights["page_media_view"] != nil {
		t.Fatalf("daily series should use Social's names: %v", out.Insights)
	}
}

func TestInstagramFollowersSurviveMissingInsightsPermission(t *testing.T) {
	pf := funcPlatform{recordingPlatform: newRecordingPlatform()}
	pf.answer = func(tool string, input map[string]any) *sdk.ExecuteResult {
		if tool == "list_pages" {
			return okJSON(`{"data":[{"id":"p1","instagram_business_account":{"id":"ig1","followers_count":420,"follows_count":3,"media_count":12}}]}`)
		}
		return metaError(10, "(#10) Application does not have permission for this action")
	}
	ctx := newSocialCtx(t, pf)
	out := (&App{}).getInstagramAccountMetrics(ctx, accountMetricsResult{Platform: "instagram"}, 14, "ig1", testPageCreds, "day", analyticsQuery{RangeDays: 7})
	if out.Status != "ok" || out.Followers != 420 || out.TotalVideos != 12 || !strings.Contains(out.Reason, "does not have permission") {
		t.Fatalf("%+v", out)
	}
}

func TestFacebookEmptyInsightsSayWhy(t *testing.T) {
	pf := funcPlatform{recordingPlatform: newRecordingPlatform()}
	pf.answer = func(tool string, input map[string]any) *sdk.ExecuteResult {
		if tool == "list_pages" {
			return okJSON(`{"data":[{"id":"p1","followers_count":3168}]}`)
		}
		return okJSON(`{"data":[]}`)
	}
	ctx := newSocialCtx(t, pf)
	out := (&App{}).getFacebookAccountMetrics(ctx, accountMetricsResult{Platform: "facebook"}, 14, "p1", testPageCreds, "day", analyticsQuery{RangeDays: 7})
	if out.Status != "ok" || out.Followers != 3168 || !strings.Contains(out.Reason, "returned no Page Insights data") || !strings.Contains(out.Reason, "read_insights") {
		t.Fatalf("%+v", out)
	}
}

func TestFacebookMissingPageStillFails(t *testing.T) {
	pf := funcPlatform{recordingPlatform: newRecordingPlatform()}
	pf.answer = func(tool string, input map[string]any) *sdk.ExecuteResult {
		if tool == "list_pages" {
			return okJSON(`{"data":[{"id":"other","followers_count":5}]}`)
		}
		return okJSON(`{"data":[]}`)
	}
	ctx := newSocialCtx(t, pf)
	out := (&App{}).getFacebookAccountMetrics(ctx, accountMetricsResult{Platform: "facebook"}, 14, "p1", testPageCreds, "day", analyticsQuery{RangeDays: 7})
	if out.Status != "failed" {
		t.Fatalf("a Page the login cannot see must fail: %+v", out)
	}
}

func TestInstagramZeroFollowersIsACount(t *testing.T) {
	pf := funcPlatform{recordingPlatform: newRecordingPlatform()}
	pf.answer = func(tool string, input map[string]any) *sdk.ExecuteResult {
		if tool == "list_pages" {
			return okJSON(`{"data":[{"id":"p1","instagram_business_account":{"id":"ig1","followers_count":0,"media_count":4}}]}`)
		}
		return metaError(10, "(#10) Application does not have permission for this action")
	}
	ctx := newSocialCtx(t, pf)
	out := (&App{}).getInstagramAccountMetrics(ctx, accountMetricsResult{Platform: "instagram"}, 14, "ig1", testPageCreds, "day", analyticsQuery{RangeDays: 7})
	if out.Status != "ok" || out.Followers != 0 || !accountMetricKnown(out, "followers") {
		t.Fatalf("0 followers should be a stored count, not a failure: %+v", out)
	}
}

// Marking followers as known must not hide the other totals in the report.
func TestMetaReportKeepsEveryTotal(t *testing.T) {
	pf := funcPlatform{recordingPlatform: newRecordingPlatform()}
	pf.answer = func(tool string, input map[string]any) *sdk.ExecuteResult {
		if tool == "list_pages" {
			return okJSON(`{"data":[{"id":"p1","followers_count":0,"instagram_business_account":{"id":"ig1","followers_count":0,"media_count":4}}]}`)
		}
		metric, _ := input["metric"].(string)
		return okJSON(`{"data":[{"name":"` + metric + `","period":"day","values":[{"value":40,"end_time":"2026-12-09T08:00:00+0000"}]}]}`)
	}
	ctx := newSocialCtx(t, pf)
	check := func(out accountMetricsResult, want map[string]float64) {
		t.Helper()
		decorateAccountReport(&out, 14, "native", "", "x", analyticsQuery{RangeDays: 7})
		body, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		for name, value := range want {
			if got[name] != value {
				t.Fatalf("%s: %s = %v, want %v", out.Platform, name, got[name], value)
			}
		}
	}
	check((&App{}).getFacebookAccountMetrics(ctx, accountMetricsResult{Platform: "facebook"}, 14, "p1", testPageCreds, "day", analyticsQuery{RangeDays: 7}),
		map[string]float64{"followers": 0, "views": 40, "reach": 40, "engagements": 40})
	check((&App{}).getInstagramAccountMetrics(ctx, accountMetricsResult{Platform: "instagram"}, 14, "ig1", testPageCreds, "day", analyticsQuery{RangeDays: 7}),
		map[string]float64{"followers": 0, "reach": 40, "total_videos": 4})
}

func metaReportJSON(t *testing.T, out accountMetricsResult) map[string]any {
	t.Helper()
	decorateAccountReport(&out, 14, "native", "", "x", analyticsQuery{RangeDays: 7})
	body, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// A day Meta reports as 0 shows 0; a metric Meta did not report stays null.
func TestMetaReportShowsRealZeros(t *testing.T) {
	for _, reported := range []bool{true, false} {
		pf := funcPlatform{recordingPlatform: newRecordingPlatform()}
		pf.answer = func(tool string, input map[string]any) *sdk.ExecuteResult {
			if tool == "list_pages" {
				return okJSON(`{"data":[{"id":"p1","followers_count":7,"instagram_business_account":{"id":"ig1","followers_count":7}}]}`)
			}
			if !reported {
				return okJSON(`{"data":[]}`)
			}
			metric, _ := input["metric"].(string)
			return okJSON(`{"data":[{"name":"` + metric + `","period":"day","values":[{"value":0,"end_time":"2026-12-09T08:00:00+0000"}]}]}`)
		}
		ctx := newSocialCtx(t, pf)
		fb := metaReportJSON(t, (&App{}).getFacebookAccountMetrics(ctx, accountMetricsResult{Platform: "facebook"}, 14, "p1", testPageCreds, "day", analyticsQuery{RangeDays: 7}))
		ig := metaReportJSON(t, (&App{}).getInstagramAccountMetrics(ctx, accountMetricsResult{Platform: "instagram"}, 14, "ig1", testPageCreds, "day", analyticsQuery{RangeDays: 7}))
		var want any
		if reported {
			want = float64(0)
		}
		for _, name := range []string{"views", "reach", "engagements"} {
			if fb[name] != want {
				t.Fatalf("reported=%v facebook %s = %v, want %v", reported, name, fb[name], want)
			}
		}
		if ig["reach"] != want || ig["engagements"] != nil {
			t.Fatalf("reported=%v instagram reach=%v engagements=%v", reported, ig["reach"], ig["engagements"])
		}
	}
}

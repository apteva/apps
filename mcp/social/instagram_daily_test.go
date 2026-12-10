package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func instagramDayReply(views, likes int) *sdk.ExecuteResult {
	return okJSON(fmt.Sprintf(`{"data":[{"name":"views","total_value":{"value":%d}},{"name":"total_interactions","total_value":{"value":%d}},
		{"name":"likes","total_value":{"value":%d}},{"name":"comments","total_value":{"value":0}},{"name":"shares","total_value":{"value":0}},{"name":"saves","total_value":{"value":1}}]}`, views, likes+1, likes))
}

func TestInstagramDailyViewsAndInteractions(t *testing.T) {
	var asked []string
	pf := funcPlatform{recordingPlatform: newRecordingPlatform()}
	pf.answer = func(tool string, input map[string]any) *sdk.ExecuteResult {
		if tool == "list_pages" {
			return okJSON(`{"data":[{"id":"p1","instagram_business_account":{"id":"ig1","followers_count":12}}]}`)
		}
		if input["metric"] == "reach" {
			return okJSON(`{"data":[{"name":"reach","values":[{"value":5,"end_time":"2026-12-09T08:00:00+0000"}]}]}`)
		}
		since, until := input["since"].(string), input["until"].(string)
		day, _ := time.Parse("2006-01-02", since)
		if day.AddDate(0, 0, 1).Format("2006-01-02") != until || input["metric_type"] != "total_value" || input["access_token"] != "page-token" {
			t.Errorf("bad day request: %v", input)
		}
		asked = append(asked, since)
		return instagramDayReply(10, 2)
	}
	ctx := newSocialCtx(t, pf)
	q := analyticsQuery{RangeDays: 7}
	out := (&App{}).getInstagramAccountMetrics(ctx, accountMetricsResult{SocialAccountID: 19, Platform: "instagram"}, 14, "ig1", testPageCreds, "day", q)
	// Seven days ending today: today is not finished, so six are read.
	if len(asked) != 6 || out.Reason != "" || len(out.Insights["views"]) != 6 || len(out.Insights["reach"]) != 1 {
		t.Fatalf("asked=%v out=%+v", asked, out)
	}
	got := metaReportJSON(t, out)
	for name, want := range map[string]float64{"views": 60, "engagements": 18, "likes": 12, "comments": 0, "shares": 0, "saves": 6, "reach": 5} {
		if got[name] != want {
			t.Fatalf("%s = %v, want %v", name, got[name], want)
		}
	}

	// Store it, then collect again: only the recent days are read again.
	decorateAccountReport(&out, 14, "native", "", "ig1", q)
	if err := (&App{}).persistAccountMetrics(ctx, "proj", out, q); err != nil {
		t.Fatal(err)
	}
	asked = nil
	again := (&App{}).getInstagramAccountMetrics(ctx, accountMetricsResult{SocialAccountID: 19, Platform: "instagram"}, 14, "ig1", testPageCreds, "day", q)
	if len(asked) != instagramDailyRecentDays || again.Views != 60 {
		t.Fatalf("second collection asked %v, views %d", asked, again.Views)
	}
}

func TestInstagramDailyErrorKeepsReach(t *testing.T) {
	calls := 0
	pf := funcPlatform{recordingPlatform: newRecordingPlatform()}
	pf.answer = func(tool string, input map[string]any) *sdk.ExecuteResult {
		if tool == "list_pages" {
			return okJSON(`{"data":[{"id":"p1","instagram_business_account":{"id":"ig1","followers_count":12}}]}`)
		}
		if input["metric"] == "reach" {
			return okJSON(`{"data":[{"name":"reach","values":[{"value":5,"end_time":"2026-12-09T08:00:00+0000"}]}]}`)
		}
		if calls++; calls > 1 {
			return metaError(4, "(#4) Application request limit reached")
		}
		return instagramDayReply(10, 2)
	}
	ctx := newSocialCtx(t, pf)
	out := (&App{}).getInstagramAccountMetrics(ctx, accountMetricsResult{SocialAccountID: 19, Platform: "instagram"}, 14, "ig1", testPageCreds, "day", analyticsQuery{RangeDays: 7})
	if calls != 2 || out.Status != "ok" || out.Reach != 5 || out.Views != 10 || !strings.Contains(out.Reason, "request limit") {
		t.Fatalf("calls=%d out=%+v", calls, out)
	}
}

func TestInstagramDailyLimitsCalls(t *testing.T) {
	calls := 0
	pf := funcPlatform{recordingPlatform: newRecordingPlatform()}
	pf.answer = func(tool string, input map[string]any) *sdk.ExecuteResult {
		calls++
		return instagramDayReply(1, 0)
	}
	ctx := newSocialCtx(t, pf)
	_, missing, err := instagramDailySeries(ctx, 14, 19, "ig1", "t", analyticsQuery{StartDate: "2026-09-01", EndDate: "2026-11-29"}, time.Date(2026, 12, 10, 7, 0, 0, 0, time.UTC))
	if err != nil || calls != instagramDailyMaxCalls || missing != 90-instagramDailyMaxCalls {
		t.Fatalf("calls=%d missing=%d err=%v", calls, missing, err)
	}
}

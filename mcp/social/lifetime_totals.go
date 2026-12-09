// lifetime_totals — daily account numbers for providers that only report
// running totals. TikTok gives each public video's lifetime views, likes,
// comments and shares; Social sums them at every collection and records
// each day's growth as that day's value, so the account's views and
// interactions chart like any other platform.
package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// tiktokVideoPageLimit bounds one collection at 2,000 videos.
const tiktokVideoPageLimit = 100

var lifetimeMetrics = []string{"views", "likes", "comments", "shares"}

// tiktokVideoTotals sums every public video's counts. A partial walk is an
// error: an incomplete total would read as a drop the next day.
func tiktokVideoTotals(ctx *sdk.AppCtx, connID int64) (map[string]int64, error) {
	totals := map[string]int64{}
	var cursor any
	for page := 0; page < tiktokVideoPageLimit; page++ {
		input := map[string]any{"max_count": 20, "fields": "id,view_count,like_count,comment_count,share_count"}
		if cursor != nil {
			input["cursor"] = cursor
		}
		res, err := ctx.PlatformAPI().ExecuteIntegrationTool(connID, "list_videos", input)
		if err == nil && (res == nil || !res.Success) {
			err = upstreamError(res)
		}
		if err != nil {
			return nil, err
		}
		var resp struct {
			Data struct {
				Videos []struct {
					Views    int64 `json:"view_count"`
					Likes    int64 `json:"like_count"`
					Comments int64 `json:"comment_count"`
					Shares   int64 `json:"share_count"`
				} `json:"videos"`
				Cursor  json.Number `json:"cursor"`
				HasMore bool        `json:"has_more"`
			} `json:"data"`
		}
		if err := json.Unmarshal(res.Data, &resp); err != nil {
			return nil, fmt.Errorf("decode video list: %w", err)
		}
		for _, video := range resp.Data.Videos {
			totals["views"] += video.Views
			totals["likes"] += video.Likes
			totals["comments"] += video.Comments
			totals["shares"] += video.Shares
		}
		if !resp.Data.HasMore {
			return totals, nil
		}
		next, err := resp.Data.Cursor.Int64()
		if err != nil || len(resp.Data.Videos) == 0 {
			return nil, errors.New("video list did not return a usable cursor")
		}
		cursor = next
	}
	return nil, fmt.Errorf("more than %d videos", tiktokVideoPageLimit*20)
}

// persistLifetimeDeltas stores the running totals and, when yesterday's
// totals are known, today's growth as the day's value. Later collections
// the same day replace it (the newest observation of a day wins). A
// missed day stays missing rather than being folded into the next one;
// a total that shrank (a video was deleted or made private) records no
// value for the day.
func persistLifetimeDeltas(tx *sql.Tx, pid string, profileID int64, res accountMetricsResult, scope, now string) error {
	if len(res.Lifetime) == 0 {
		return nil
	}
	observed, err := time.Parse(time.RFC3339, now)
	if err != nil {
		return err
	}
	today := observed.UTC().Format("2006-01-02")
	yesterday := observed.UTC().AddDate(0, 0, -1).Format("2006-01-02")
	source := accountMetricSource(res.Platform, "lifetime")
	for _, metric := range lifetimeMetrics {
		current, ok := res.Lifetime[metric]
		if !ok {
			continue
		}
		name := "lifetime_" + metric
		var previous int64
		var previousAt string
		err := tx.QueryRow(`SELECT value, point_time FROM social_metric_points
			WHERE project_id=? AND social_account_id=? AND scope=? AND metric=? AND status='ok' AND dimensions_key=''
			  AND date(point_time)<date(?)
			ORDER BY datetime(point_time) DESC, id DESC LIMIT 1`, pid, res.SocialAccountID, scope, name, now).Scan(&previous, &previousAt)
		found := err == nil
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err := insertSocialMetricPointDB(tx, pid, profileID, res.SocialAccountID, 0, 0, res.Platform, scope, name, "lifetime", now, current, source, "ok", ""); err != nil {
			return err
		}
		if !found || len(previousAt) < 10 || previousAt[:10] != yesterday || current < previous {
			continue
		}
		if err := insertSocialMetricPointDB(tx, pid, profileID, res.SocialAccountID, 0, 0, res.Platform, scope, metric, "day", today+"T00:00:00Z", current-previous, source, "ok", ""); err != nil {
			return err
		}
	}
	return nil
}

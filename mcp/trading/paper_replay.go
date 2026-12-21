package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

func validMemory(s string) bool {
	var m map[string]any
	return s == "" || (json.Unmarshal([]byte(s), &m) == nil && m != nil)
}

func compatibleReplay(src, dest *hedgeBook) bool {
	return src.Mode == "history" && src.Status == "completed" && src.Hash != "" && src.Last.Equal(src.End) && src.Start.Equal(dest.Start) && src.End.Equal(dest.End) && hedgeDigest(src.Spec.Groups) == hedgeDigest(dest.Spec.Groups)
}

// Only public observations can cross into another run. Never read old decisions,
// holdings, costs or fills into the new strategy's input.
func capturedFrames(ctx context.Context, db *sql.DB, pid string, src *hedgeBook, after int64, limit int) ([]hedgeFrame, error) {
	rows, err := db.QueryContext(ctx, "SELECT at,event FROM hedge_events WHERE project=? AND book=? AND at>? ORDER BY at LIMIT ?", pid, src.Book, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	next := src.Start
	if after != 0 {
		next = time.Unix(after, 0).UTC().Add(hedgeInterval)
	}
	var out []hedgeFrame
	for rows.Next() {
		var raw string
		var at int64
		var x struct {
			Frame hedgeFrame `json:"frame"`
		}
		if err := rows.Scan(&at, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &x); err != nil {
			return nil, err
		}
		if !x.Frame.At.Equal(next) || at != next.Unix() || next.After(src.End) {
			return nil, errors.New("discontinuous paper history")
		}
		out = append(out, x.Frame)
		next = next.Add(hedgeInterval)
	}
	return out, rows.Err()
}
func capturedPage(db *sql.DB, pid string, b *hedgeBook, after int64) (any, error) {
	fs, err := capturedFrames(context.Background(), db, pid, b, after, 96)
	if err != nil {
		return nil, err
	}
	if len(fs) == 0 {
		return nil, errors.New("empty paper frame page")
	}
	data, err := sealPaper(fs)
	return map[string]any{"data": data, "after": fs[len(fs)-1].At.Unix()}, err
}
func (j *marketBatch) loadFrames(ctx context.Context, db *sql.DB, feed hedgeFeed) ([]hedgeFrame, error) {
	start := j.first.Add(-time.Duration(j.window-1) * hedgeInterval)
	b := j.book
	if b.Replay == "" {
		return feed.load(ctx, b.Spec, start, j.end)
	}
	src, err := readHedge(db, j.pid, b.Replay)
	if err != nil || b.Mode != "history" || !compatibleReplay(src, &b) || src.Hash != b.ReplayHash {
		return nil, errors.New("paper replay source changed")
	}
	var fs []hedgeFrame
	// Older histories record the decision bars but omit the initial lookback.
	if j.window > 1 {
		fs, err = feed.load(ctx, b.Spec, start, j.first.Add(-hedgeInterval))
		if err != nil {
			return nil, err
		}
	}
	body, err := capturedFrames(ctx, db, j.pid, src, 0, 14401)
	if err != nil {
		return nil, err
	}
	if len(body) != 1+int(j.end.Sub(j.first)/hedgeInterval) {
		return nil, errors.New("incomplete paper replay")
	}
	return append(fs, body...), nil
}

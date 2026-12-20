package main

import (
	"errors"
	"time"

	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
)

// Validate an isolated copy. Frozen and staged books must never enter
// PaperTargets or the worker queue just to check an upgrade.
func portfolioHealth(b rules.PaperBook, now time.Time) (map[string]any, error) {
	status := b.Status
	if b.Mode != "forward" || (status != "active" && status != "frozen" && status != "staged") || b.Revision <= 0 || b.Start.IsZero() {
		return nil, errors.New("select an active, frozen or staged forward paper book")
	}
	b.Status = "active"
	window, err := b.PaperWindow()
	if err != nil {
		return nil, err
	}
	next := b.Start
	if !b.Last.IsZero() {
		if b.Last.Before(b.Start) || b.Last.Unix()%14400 != 0 || b.Last.After(now) || len(b.Hash) != 64 {
			return nil, errors.New("invalid paper checkpoint time or hash")
		}
		next = b.Last.Add(4 * time.Hour)
	}
	markets := 0
	for _, g := range b.Spec.Groups {
		markets += len(g.Legs)
	}
	missing := 0
	if !b.Last.IsZero() {
		for _, g := range b.Spec.Groups {
			for _, l := range g.Legs {
				key := l.Kind + ":" + l.Symbol
				if b.Marks[key] <= 0 {
					missing++
				}
			}
		}
	}
	for k, q := range b.Qty {
		if q != 0 && b.Marks[k] <= 0 {
			return nil, errors.New("unpriced open paper position")
		}
	}
	return map[string]any{"book": b.Book, "mode": b.Mode, "status": status, "revision": b.Revision, "sha256": b.Hash,
		"last": b.Last, "next_bar": next, "overdue": status == "active" && !now.Before(next.Add(15*time.Minute)),
		"warmup_bars": window, "markets": markets, "missing_marks": missing, "positions": len(b.Qty), "pending": len(b.Pending) + len(b.Weights),
		"gross_notional": b.Exposure, "equity": b.Equity, "feed_error": b.Error, "rejections": b.Rejections}, nil
}

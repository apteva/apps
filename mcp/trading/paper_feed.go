package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// A transient, bounded market snapshot. No durable strategy queue to migrate:
// existing queued/active books are the work list. Loss of either process
// before commit leaves the old revision authoritative and safe to replay.
type marketBatch struct {
	pid        string
	book       hedgeBook
	first, end time.Time
	window     int
	touched    time.Time
	loading    bool
	frames     []hedgeFrame
	upload     []byte
}

var snapshots struct {
	sync.Mutex
	job *marketBatch
}

func paperRange(b *hedgeBook, now time.Time) (first, end time.Time) {
	first, end = b.Start, b.End
	if b.Mode == "forward" {
		if !b.Last.IsZero() {
			first = b.Last.Add(hedgeInterval)
		}
		end = now.UTC().Add(-5 * time.Minute).Truncate(hedgeInterval)
		if end.After(first.Add(7 * 24 * time.Hour)) {
			end = first.Add(7 * 24 * time.Hour)
		}
	}
	return
}
func recordPaperError(db *sql.DB, pid string, b *hedgeBook, msg string) error {
	b.Error = msg
	if b.Mode == "history" {
		b.Status = "failed"
	} else {
		b.Retry = time.Now().UTC().Add(5 * time.Minute)
	}
	return saveHedge(db, pid, b, nil)
}

func pollHedges(ctx context.Context, app *sdk.AppCtx) error {
	if sdk.CurrentEnvironmentID() != "" {
		return nil
	}
	snapshots.Lock()
	j := snapshots.job
	if j == nil || j.loading || j.frames != nil {
		snapshots.Unlock()
		return nil
	}
	j.loading = true
	snapshots.Unlock()
	deadline, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	frames, err := j.loadFrames(deadline, app.AppDB(), publicHedgeFeed())
	snapshots.Lock()
	defer snapshots.Unlock()
	if j != snapshots.job {
		return nil
	}
	if err != nil {
		snapshots.job = nil
		return recordPaperError(app.AppDB(), j.pid, &j.book, err.Error())
	}
	j.frames = frames
	j.loading = false
	j.touched = time.Now()
	return nil
}

func nextPaper(db *sql.DB, pid string, now time.Time) (any, error) {
	ids, err := db.Query("SELECT book FROM hedge_books WHERE project=? AND status IN ('queued','active','closing') ORDER BY CASE status WHEN 'closing' THEN 0 WHEN 'active' THEN 1 ELSE 2 END,rowid", pid)
	if err != nil {
		return nil, err
	}
	var names []string
	for ids.Next() {
		var name string
		if err := ids.Scan(&name); err != nil {
			ids.Close()
			return nil, err
		}
		names = append(names, name)
	}
	ids.Close()
	if err := ids.Err(); err != nil {
		return nil, err
	}
	for _, name := range names {
		b, err := readHedge(db, pid, name)
		if err != nil {
			return nil, err
		}
		first, end := paperRange(b, now)
		if (b.Status == "active" || b.Status == "queued" || b.Status == "closing") && !b.Retry.After(now) && !end.Before(first) {
			return map[string]any{"state": b}, nil
		}
	}
	return map[string]any{}, nil
}

func paperExchange(db *sql.DB, pid string, args map[string]any) (any, error) {
	now := time.Now().UTC()
	action := strArg(args, "action")
	snapshots.Lock()
	defer snapshots.Unlock()
	j := snapshots.job
	if j != nil {
		current, err := readHedge(db, j.pid, j.book.Book)
		if err != nil || current.Revision != j.book.Revision || now.Sub(j.touched) > 6*time.Minute {
			snapshots.job = nil
			j = nil
		}
	}
	if action == "paper_next" {
		if j == nil {
			return nextPaper(db, pid, now)
		}
		if j.pid != pid || len(j.frames) == 0 {
			return map[string]any{}, nil
		}
		return map[string]any{"state": j.book}, nil
	}
	id := strArg(args, "book")
	b, err := readHedge(db, pid, id)
	if err != nil {
		return nil, err
	}
	rev := int64Arg(args, "revision", 0)
	first, end := paperRange(b, now)
	if rev != b.Revision || b.Status != "queued" && b.Status != "active" && b.Status != "closing" || end.Before(first) || b.Retry.After(now) {
		return nil, errors.New("stale or inactive paper request")
	}
	if j != nil && (j.pid != pid || j.book.Book != id || j.book.Revision != rev) {
		return nil, errors.New("another market snapshot is in progress")
	}
	if action == "paper_error" {
		snapshots.job = nil
		msg := strArg(args, "message")
		if len(msg) > 512 {
			msg = msg[:512]
		}
		return map[string]bool{"stored": true}, recordPaperError(db, pid, b, "Strategies: "+msg)
	}
	window := int(int64Arg(args, "window", 0))
	offset := int(int64Arg(args, "after", 0))
	if action == "paper_read" && j == nil {
		if window < 1 || window > 1200 || offset != 0 {
			return nil, errors.New("invalid warmup or cursor")
		}
		if err := paperCapacity(b.Spec, first, end, window); err != nil {
			return nil, err
		}
		// Trading's own intake can contain omitted optional rule defaults.
		// Strategies normalizes those fields. Execution parameters stay pinned.
		if args["spec"] != nil {
			var normalized hedgeSpec
			if err := decodeContract(args["spec"], &normalized); err != nil {
				return nil, err
			}
			b.Spec.Regime, b.Spec.Allocation, b.Spec.Cross = normalized.Regime, normalized.Allocation, normalized.Cross
			if err := b.Spec.validateExecution(); err != nil {
				return nil, err
			}
		}
		snapshots.job = &marketBatch{pid: pid, book: *b, first: first, end: end, window: window, touched: now}
		return map[string]bool{"waiting": true}, nil
	}
	if j == nil || len(j.frames) == 0 || j.window != window {
		return nil, errors.New("market snapshot unavailable")
	}
	j.touched = now
	switch action {
	case "paper_read":
		if offset < 0 || offset >= len(j.frames) {
			return nil, errors.New("invalid market cursor")
		}
		stop := min(len(j.frames), offset+96)
		blob, err := sealPaper(j.frames[offset:stop])
		if err != nil {
			return nil, err
		}
		return map[string]any{"data": blob, "after": stop, "total": len(j.frames)}, nil
	case "paper_targets":
		chunk, err := base64.StdEncoding.DecodeString(strArg(args, "data"))
		if err != nil || len(chunk) == 0 || len(chunk) > 256<<10 || offset < 0 || offset > 32<<20 || offset != 0 && offset != len(j.upload) {
			return nil, errors.New("invalid target page")
		}
		if offset == 0 {
			j.upload = nil
		}
		j.upload = append(j.upload, chunk...)
		if args["final"] != true {
			return map[string]any{"after": len(j.upload)}, nil
		}
		var plan paperPlan
		if err := openPaper(j.upload, &plan, 128<<20); err != nil {
			return nil, err
		}
		b.Spec = j.book.Spec
		if b.Status == "queued" {
			b.Status = "active"
		}
		b.Error = ""
		b.Retry = time.Time{}
		events, err := b.executeTape(j.frames, j.window, plan.Targets, plan.Tracks)
		if err != nil {
			return nil, err
		}
		if b.Spec.Python != nil {
			if len(plan.Memory) > 8192 || !validMemory(plan.Memory) {
				return nil, errors.New("invalid Python checkpoint")
			}
			b.Memory = plan.Memory
		} else if plan.Memory != "" {
			return nil, errors.New("unexpected Python checkpoint")
		}
		if b.Hash != plan.Hash || hedgeDigest(b) != plan.Checkpoint {
			return nil, fmt.Errorf("paper execution mismatch at %v, no balances saved", b.Last)
		}
		if err = saveHedge(db, pid, b, events); err != nil {
			return nil, err
		}
		snapshots.job = nil
		return map[string]any{"after": len(j.upload), "committed": true, "sha256": b.Hash}, nil
	}
	return nil, errors.New("unknown paper exchange action")
}

func paperCapacity(s hedgeSpec, first, end time.Time, window int) error {
	legs := 0
	for _, g := range s.Groups {
		legs += len(g.Legs)
	}
	limit := 150000
	if s.Cross != nil {
		limit = 700000
	}
	if (int(end.Sub(first)/hedgeInterval)+window)*legs > limit {
		return errors.New("reduce history or basket to 150000 leg observations (700000 for ranking)")
	}
	return nil
}

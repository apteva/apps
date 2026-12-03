package main

// Automatic conversion of legacy databases (auto_vacuum=NONE) to incremental
// reclamation (1.29.0). Databases created before 1.18.0 never return freed
// pages to disk. Converting needs a full VACUUM, which rewrites the live data
// while holding the write lock, so the app only runs it when that cannot hurt
// calls:
//
//   - no call or build is running in any runtime sharing the file,
//   - no new call was recorded for twice the expected duration (at least
//     storageConversionQuiet), so it runs in a gap between calls,
//   - cleanup has caught up, so only rows that are kept get copied,
//   - free disk covers the copy (the rewritten data plus its WAL),
//   - it finishes within the conversion limit (25 s by default), under the
//     30 s that writers wait for the lock, so a call arriving meanwhile waits
//     and does not fail. A database whose live data would take longer at
//     storageConversionRate is not tried; one that still runs over is
//     interrupted and rolled back by SQLite, leaving the file unchanged, and
//     the next try waits storageConversionBackoff.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const (
	storageConversionQuiet   = 15 * time.Second
	storageConversionBackoff = 6 * time.Hour
	storageConversionMargin  = 256 << 20
	// storageConversionRate is a conservative copy speed used to predict the
	// VACUUM duration (measured about 60 MiB/s on a laptop SSD).
	storageConversionRate = 40 << 20
	// storageWriterWait is how long the SDK's writers wait for the lock.
	storageWriterWait = 30
)

// storageConversion is the automatic conversion's state, shown in the storage
// report. State is "pending" (waits for its conditions), "converting",
// "converted", "blocked" (cannot run until something changes) or "" for
// databases that need no conversion.
type storageConversion struct {
	State      string `json:"state,omitempty"`
	Reason     string `json:"reason,omitempty"`
	LiveBytes  int64  `json:"live_bytes,omitempty"`
	LastTry    string `json:"last_attempt,omitempty"`
	RetryAfter string `json:"retry_after,omitempty"`
	TookMS     int64  `json:"took_ms,omitempty"`
}

// conversionSeconds is the time limit of one conversion; 0 disables it.
func conversionSeconds() int {
	return storageSetting("storage_conversion_seconds", "APTEVA_FUNCTIONS_STORAGE_CONVERSION_SECONDS", 25, 0, 1800)
}

// diskFree reports the bytes available to this process on dir's filesystem
// and the filesystem's id.
func diskFree(dir string) (free uint64, dev uint64, err error) {
	var st syscall.Statfs_t
	if err = syscall.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return 0, 0, err
	}
	if s, ok := info.Sys().(*syscall.Stat_t); ok {
		dev = uint64(s.Dev)
	}
	return uint64(st.Bavail) * uint64(st.Bsize), dev, nil
}

// conversionDiskCheck returns "" when the database directory and the temp
// directory can hold a copy of the live data each (both, when they share a
// filesystem), with a margin.
func conversionDiskCheck(path string, live int64) string {
	need := uint64(live) + storageConversionMargin
	dbFree, dbDev, err := diskFree(filepath.Dir(path))
	if err != nil {
		return "free disk unknown: " + err.Error()
	}
	tmpFree, tmpDev, err := diskFree(os.TempDir())
	if err != nil {
		return "free temp space unknown: " + err.Error()
	}
	if dbDev == tmpDev {
		if dbFree < 2*need {
			return fmt.Sprintf("needs %s free disk, %s available", bytesText(2*need), bytesText(dbFree))
		}
		return ""
	}
	if dbFree < need {
		return fmt.Sprintf("needs %s free disk next to the database, %s available", bytesText(need), bytesText(dbFree))
	}
	if tmpFree < need {
		return fmt.Sprintf("needs %s free temp space, %s available", bytesText(need), bytesText(tmpFree))
	}
	return ""
}

func bytesText(n uint64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d B", n)
}

// liveBytes is the data a VACUUM copies: every page that is not free.
func liveBytes(ctx context.Context, db *sql.DB) (mode int, live int64, err error) {
	var pageSize, pages, free int64
	for _, q := range []struct {
		sql  string
		dest any
	}{{"PRAGMA auto_vacuum", &mode}, {"PRAGMA page_size", &pageSize}, {"PRAGMA page_count", &pages}, {"PRAGMA freelist_count", &free}} {
		if err = db.QueryRowContext(ctx, q.sql).Scan(q.dest); err != nil {
			return 0, 0, err
		}
	}
	return mode, (pages - free) * pageSize, nil
}

// convertStorage switches a NONE-mode database to incremental reclamation
// with one VACUUM, interrupted (and rolled back by SQLite) at the context's
// deadline. It re-checks for running work right before starting.
func convertStorage(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var active bool
	if err = conn.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM function_active_work)").Scan(&active); err != nil {
		return err
	}
	if active {
		return errConversionActive
	}
	// VACUUM waits for the write lock like any writer, then holds it.
	if _, err = conn.ExecContext(ctx, "PRAGMA busy_timeout=2000"); err != nil {
		return err
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "PRAGMA busy_timeout=10") }()
	if _, err = conn.ExecContext(ctx, "PRAGMA auto_vacuum=INCREMENTAL"); err != nil {
		return err
	}
	if _, err = conn.ExecContext(ctx, "VACUUM"); err != nil {
		return err
	}
	var mode int
	if err = conn.QueryRowContext(context.Background(), "PRAGMA auto_vacuum").Scan(&mode); err != nil {
		return err
	}
	if mode != 2 {
		return fmt.Errorf("auto_vacuum=%d after conversion, want incremental", mode)
	}
	// Copy the rewritten pages back and shrink the file now; a busy reader
	// only delays this to the regular checkpoints.
	_, _ = conn.ExecContext(context.Background(), "PRAGMA wal_checkpoint(TRUNCATE)")
	return nil
}

var errConversionActive = errors.New("work started")

// maybeConvertStorage runs from the cleanup loop. It tracks the quiet window,
// checks the conditions and converts when they all hold.
func (p *pool) maybeConvertStorage(db *sql.DB, idle bool, now time.Time) {
	p.mu.Lock()
	state := p.storageConversion.State
	retry := p.storageConversionRetry
	backlog := p.storageBacklog
	p.mu.Unlock()
	if state == "converted" || state == "none" {
		return
	}
	ctx, cancel := context.WithTimeout(p.life, time.Second)
	mode, live, err := liveBytes(ctx, db)
	var newest int64
	if err == nil {
		err = db.QueryRowContext(ctx, "SELECT COALESCE(MAX(rowid),0) FROM function_invocations").Scan(&newest)
	}
	cancel()
	if err != nil {
		return // retried next tick; the regular cleanup reports database errors
	}
	set := func(c storageConversion) {
		p.mu.Lock()
		c.LiveBytes, c.LastTry, c.RetryAfter, c.TookMS = live, p.storageConversion.LastTry, p.storageConversion.RetryAfter, p.storageConversion.TookMS
		p.storageConversion = c
		p.mu.Unlock()
	}
	if mode != 0 {
		p.mu.Lock()
		if p.storageConversion.State == "" {
			p.storageConversion = storageConversion{State: "none"}
		}
		p.mu.Unlock()
		return
	}
	p.mu.Lock()
	if newest != p.storageNewestCall || p.storageQuietSince.IsZero() {
		p.storageNewestCall, p.storageQuietSince = newest, now
	}
	quiet := now.Sub(p.storageQuietSince)
	p.mu.Unlock()

	limit := conversionSeconds()
	path, _ := storageMaintenancePath(db)
	switch {
	case limit == 0:
		set(storageConversion{State: "blocked", Reason: "automatic conversion is turned off (storage_conversion_seconds is 0)"})
		return
	case now.Before(retry):
		return // keeps the reason of the last attempt
	case backlog:
		set(storageConversion{State: "pending", Reason: "waiting for cleanup to catch up"})
		return
	}
	estimate := int(live/storageConversionRate) + 1
	if estimate > limit {
		reason := fmt.Sprintf("would take about %d s for %s of data, over the %d s limit", estimate, bytesText(uint64(live)), limit)
		if limit <= storageWriterWait {
			reason += fmt.Sprintf("; calls wait up to %d s for the database, so a higher storage_conversion_seconds lets calls that arrive during the conversion fail", storageWriterWait)
		}
		set(storageConversion{State: "blocked", Reason: reason})
		return
	}
	if path != "" {
		if reason := conversionDiskCheck(path, live); reason != "" {
			set(storageConversion{State: "blocked", Reason: reason})
			return
		}
	}
	if !idle {
		set(storageConversion{State: "pending", Reason: "waits until no call or build is running"})
		return
	}
	if need := max(storageConversionQuiet, 2*time.Duration(estimate)*time.Second); quiet < need {
		set(storageConversion{State: "pending", Reason: fmt.Sprintf("waits for %d s without calls", int(need.Seconds()))})
		return
	}

	set(storageConversion{State: "converting"})
	started := time.Now()
	ctx, cancel = context.WithTimeout(p.life, time.Duration(limit)*time.Second)
	err = convertStorage(ctx, db)
	timedOut := ctx.Err() != nil
	cancel()
	took := time.Since(started)
	p.mu.Lock()
	p.storageConversion.LastTry = started.UTC().Format(time.RFC3339)
	p.storageConversion.TookMS = took.Milliseconds()
	p.mu.Unlock()
	log := p.ctx.Logger()
	switch {
	case err == nil:
		set(storageConversion{State: "converted"})
		p.mu.Lock()
		p.storageConversion.RetryAfter = ""
		p.mu.Unlock()
		log.Info("functions storage converted to incremental reclamation", "live_bytes", live, "took_ms", took.Milliseconds())
		p.ctx.Emit("storage.converted", map[string]any{"live_bytes": live, "took_ms": took.Milliseconds()})
	case errors.Is(err, errConversionActive):
		set(storageConversion{State: "pending", Reason: "waits until no call or build is running in any runtime"})
	default:
		reason := "conversion failed: " + err.Error()
		if timedOut {
			reason = fmt.Sprintf("conversion took longer than %d s and was rolled back; raise storage_conversion_seconds or retry in a quieter period", limit)
		}
		next := now.Add(storageConversionBackoff)
		p.mu.Lock()
		p.storageConversionRetry = next
		p.storageQuietSince = time.Time{}
		p.mu.Unlock()
		set(storageConversion{State: "blocked", Reason: reason})
		p.mu.Lock()
		p.storageConversion.RetryAfter = next.UTC().Format(time.RFC3339)
		p.mu.Unlock()
		log.Warn("functions storage conversion deferred", "reason", reason, "live_bytes", live, "took_ms", took.Milliseconds())
	}
}

// storageMaintenancePath is the file behind the maintenance connection.
func storageMaintenancePath(db *sql.DB) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return storageDatabasePath(ctx, db)
}

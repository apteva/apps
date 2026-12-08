package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// A transfer fails when it stops moving, not after a fixed wall-clock time.
// Large archives on slow links may legitimately take many hours; a stalled
// network or disk is caught by the idle window instead. The overall cap is a
// last resort so a pathological stream cannot hold the operation lock forever.
var (
	transferIdleTimeout = 30 * time.Minute
	transferMaxDuration = 48 * time.Hour
	progressCheckEvery  = 30 * time.Second
)

var errTransferStalled = errors.New("transfer made no progress")

type transferProgressKey struct{}

type transferProgress struct {
	last    atomic.Int64
	waiting atomic.Int32
}

func (p *transferProgress) touch() {
	if p != nil {
		p.last.Store(time.Now().UnixNano())
	}
}

// wait marks a phase where the remote side works without sending bytes (the
// server preparing a snapshot or applying a restore). Those phases have their
// own bounds (response-header limit, overall cap) and are not idle stalls.
func (p *transferProgress) wait() func() {
	if p == nil {
		return func() {}
	}
	p.waiting.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			p.touch()
			p.waiting.Add(-1)
		})
	}
}

func progressFrom(ctx context.Context) *transferProgress {
	if ctx == nil {
		return nil
	}
	p, _ := ctx.Value(transferProgressKey{}).(*transferProgress)
	return p
}

// withTransferDeadline returns a context cancelled when no progress is reported
// for transferIdleTimeout, or after transferMaxDuration in total.
func withTransferDeadline(parent context.Context) (context.Context, context.CancelFunc) {
	p := &transferProgress{}
	p.touch()
	capped, cancelCap := context.WithTimeoutCause(parent, transferMaxDuration, fmt.Errorf("transfer exceeded %s", transferMaxDuration))
	ctx, cancel := context.WithCancelCause(context.WithValue(capped, transferProgressKey{}, p))
	go func() {
		ticker := time.NewTicker(progressCheckEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if p.waiting.Load() > 0 {
					continue
				}
				if time.Since(time.Unix(0, p.last.Load())) > transferIdleTimeout {
					cancel(fmt.Errorf("%w for %s", errTransferStalled, transferIdleTimeout))
					return
				}
			}
		}
	}()
	return ctx, func() {
		cancel(context.Canceled)
		cancelCap()
	}
}

// transferError replaces a bare "context canceled" with the reason the
// operation context ended, so run history says "no progress for 30m0s".
func transferError(ctx context.Context, err error) error {
	if err == nil || ctx == nil || ctx.Err() == nil {
		return err
	}
	cause := context.Cause(ctx)
	if cause == nil || cause == context.Canceled || cause == context.DeadlineExceeded {
		return err
	}
	if strings.Contains(err.Error(), cause.Error()) {
		return err
	}
	return fmt.Errorf("%w (%s)", err, cause.Error())
}

type passphraseKey struct{}

// runPassphrase returns the passphrase pinned for this operation. Reading the
// install config once per run keeps the wrapped recovery key and the age
// envelope on the same secret even if an operator edits the setting mid-run.
func runPassphrase(ctx context.Context, fallback func() string) string {
	if ctx != nil {
		if v, ok := ctx.Value(passphraseKey{}).(string); ok {
			return v
		}
	}
	return fallback()
}

func withPassphrase(ctx context.Context, passphrase string) context.Context {
	return context.WithValue(ctx, passphraseKey{}, passphrase)
}

// Temporary archives live in a directory owned by this install so a restart can
// remove whatever an OOM kill or host reboot left behind.
var backupTempRoot atomic.Value

func backupTempDir() string {
	if v, ok := backupTempRoot.Load().(string); ok && v != "" {
		return v
	}
	return os.TempDir()
}

var legacyTempPatterns = []string{"apteva-snapshot-*", "apteva-restore-object-*", "apteva-restored-*", "apteva-instance-restore-*"}

// prepareTempDir empties this install's temp directory (only one Backup
// process runs per install, and nothing is in flight at mount) and removes
// pre-0.3.8 leftovers in the shared temp dir that are old enough to be dead.
func prepareTempDir(installID string) (removed int, err error) {
	name := "apteva-backup-" + sanitizeTempName(installID)
	dir := filepath.Join(os.TempDir(), name)
	if entries, readErr := os.ReadDir(dir); readErr == nil {
		removed += len(entries)
	}
	if err := os.RemoveAll(dir); err != nil {
		return removed, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return removed, err
	}
	backupTempRoot.Store(dir)
	cutoff := time.Now().Add(-legacyTempAge)
	for _, pattern := range legacyTempPatterns {
		matches, _ := filepath.Glob(filepath.Join(os.TempDir(), pattern))
		for _, path := range matches {
			info, statErr := os.Lstat(path)
			if statErr != nil || !info.Mode().IsRegular() || info.ModTime().After(cutoff) {
				continue
			}
			if os.Remove(path) == nil {
				removed++
			}
		}
	}
	return removed, nil
}

// Older releases capped every operation at two hours, so their temp files are
// orphaned well before this age.
var legacyTempAge = 6 * time.Hour

func sanitizeTempName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)
	if s == "" {
		return "default"
	}
	return s
}

// progressFile reports upload reads while keeping *os.File's ReaderAt/Seeker,
// which the S3 client uses for parallel part uploads.
type progressFile struct {
	*os.File
	progress *transferProgress
}

func (f *progressFile) Read(p []byte) (int, error) {
	n, err := f.File.Read(p)
	if n > 0 {
		f.progress.touch()
	}
	return n, err
}

func (f *progressFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	if n > 0 {
		f.progress.touch()
	}
	return n, err
}

// tempOwner names this install's temp directory. Installs sharing a host (local
// development) must never sweep each other's in-flight archives.
func tempOwner(ctx interface{ DataDir() string }) string {
	if id := strings.TrimSpace(os.Getenv("APTEVA_INSTALL_ID")); id != "" && id != "0" {
		return "install-" + id
	}
	sum := sha256.Sum256([]byte(ctx.DataDir()))
	return "data-" + hex.EncodeToString(sum[:6])
}

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	sdk "github.com/apteva/app-sdk"
	backends "github.com/apteva/apps/mcp/computer/internal/browser"
	"github.com/apteva/apps/mcp/computer/internal/browser/providerhttp"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	cleanupWorkers   = 4
	cleanupBatch     = 40
	unmountWorkers   = 8
	cleanupMaxDelay  = 5 * time.Minute
	cleanupSlowDelay = time.Hour
	// cleanupGiveUpAfter exceeds the longest session any supported provider
	// runs (24 h) by a wide margin. Nothing extends a session once its release
	// is pending, so after this long there is nothing left to release.
	cleanupGiveUpAfter = 7 * 24 * time.Hour
	// remoteHandoff outlasts the worker's own 35-minute idle limit, so cleanup
	// never closes a browser that could still be reconnected after a restart.
	remoteHandoff = 40 * time.Minute
)

type providerLease struct {
	SessionID, Backend, ProviderID        string
	ConnectionID                          int64
	ProjectID, ProviderProjectID, BaseURL string
	Pending                               bool
	Attempts                              int
	RetryAfter, PendingSince              string
	TerminalStatus                        string
}

// cleanupGates serializes finalizing and releasing one session without making
// other sessions wait. Its zero value is ready for use.
type cleanupGates struct {
	mu    sync.Mutex
	gates map[string]chan struct{} // closed when the holder leaves
}

func (c *cleanupGates) lock(id string) (unlock func()) {
	for {
		c.mu.Lock()
		busy := c.gates[id]
		if busy == nil {
			defer c.mu.Unlock()
			return c.enter(id)
		}
		c.mu.Unlock()
		<-busy
	}
}

// enter runs with c.mu held and the session free.
func (c *cleanupGates) enter(id string) (unlock func()) {
	if c.gates == nil {
		c.gates = map[string]chan struct{}{}
	}
	done := make(chan struct{})
	c.gates[id] = done
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.gates, id)
		close(done)
	}
}

// tryLock fails when the session is already being finalized or released.
func (c *cleanupGates) tryLock(id string) (unlock func(), ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gates[id] != nil {
		return nil, false
	}
	return c.enter(id), true
}

func storeProviderLease(ctx *sdk.AppCtx, id string, comp backends.Computer, cfg backends.Config) error {
	return storeProviderLeaseID(ctx, id, backendSessionID(comp), cfg)
}

// storeProviderLeaseID records what must be released if this process dies. It
// runs as soon as the provider names the session, before the browser connects.
func storeProviderLeaseID(ctx *sdk.AppCtx, id, providerID string, cfg backends.Config) error {
	if cfg.Type == "local" || cfg.Type == "service" || providerID == "" || ctx == nil || ctx.AppDB() == nil {
		return nil
	}
	var connectionID int64
	if binding := ctx.IntegrationFor(cfg.Type); binding != nil {
		connectionID = int64(binding.ConnectionID)
	}
	_, err := ctx.AppDB().Exec(`INSERT INTO computer_provider_leases(session_id,backend,provider_id,connection_id,project_id,provider_project_id,base_url) VALUES(?,?,?,?,?,?,?) ON CONFLICT(session_id) DO NOTHING`, id, cfg.Type, providerID, connectionID, ctx.CurrentProject(), cfg.ProjectID, cfg.URL)
	return err
}

// markLeasePending must be saved before the release is attempted.
func markLeasePending(db *sql.DB, id, terminalStatus string) error {
	_, err := db.Exec(`UPDATE computer_provider_leases SET pending=1,terminal_status=?,pending_since=? WHERE session_id=? AND terminal_status<>'released'`, terminalStatus, nowUTC(), id)
	return err
}

// markLeaseReleased also drops the lease of an open that never became a
// session: no history row refers to it.
func markLeaseReleased(db *sql.DB, id string) error {
	if _, err := db.Exec(`UPDATE computer_provider_leases SET pending=0,terminal_status='released' WHERE session_id=?`, id); err != nil {
		return err
	}
	_, err := db.Exec(`DELETE FROM computer_provider_leases WHERE session_id=? AND NOT EXISTS (SELECT 1 FROM computer_sessions WHERE id=?)`, id, id)
	return err
}

// markInterruptedLeases queues every session of the previous process for
// release. A remote browser with a checkpoint is left alone long enough to be
// reconnected; the ones already queued keep their schedule.
func markInterruptedLeases(db *sql.DB, now time.Time) error {
	_, err := db.Exec(`UPDATE computer_provider_leases SET
		pending=1,
		terminal_status=CASE WHEN pending=1 THEN terminal_status ELSE 'interrupted' END,
		pending_since=CASE WHEN pending=1 AND pending_since<>'' THEN pending_since ELSE ? END,
		retry_after=CASE
			WHEN pending=1 THEN retry_after
			WHEN backend='remote' AND EXISTS (SELECT 1 FROM computer_remote_resume r WHERE r.session_id=computer_provider_leases.session_id) THEN ?
			ELSE '' END
		WHERE terminal_status<>'released'`,
		now.UTC().Format(time.RFC3339Nano), now.Add(remoteHandoff).UTC().Format(time.RFC3339Nano))
	return err
}

// abandonOpen closes a browser whose open failed. A failed close is retried
// like any other pending release instead of being forgotten.
func (a *App) abandonOpen(ctx *sdk.AppCtx, id string, comp backends.Computer, cfg backends.Config) {
	defer a.cleanup.lock(id)()
	if ctx == nil || ctx.AppDB() == nil {
		_ = comp.Close()
		return
	}
	// Mobile reports its id only after opening, so it may not be saved yet.
	err := storeProviderLease(ctx, id, comp, cfg)
	err = errors.Join(err, markLeasePending(ctx.AppDB(), id, "failed"))
	if closeErr := comp.Close(); closeErr != nil {
		ctx.Logger().Warn("failed open left a provider session; release will be retried", "session_id", id, "backend", cfg.Type, "err", closeErr.Error())
	} else {
		err = errors.Join(err, markLeaseReleased(ctx.AppDB(), id))
	}
	if err != nil {
		ctx.Logger().Warn("record failed browser open", "session_id", id, "err", err.Error())
	}
}

var providerSessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:~-]*$`)

// authorizeProviderAttach refuses a provider session that this install opened
// for another project, with the same error as an id the provider does not know.
// Ids that were created outside this install stay attachable.
func authorizeProviderAttach(ctx *sdk.AppCtx, backend, providerID string) error {
	if backend != "browserbase" && backend != "browser-engine" {
		return nil // No other backend attaches; each gives its own refusal.
	}
	// The id becomes part of a provider URL: "id/", "id?x" and "id" would
	// otherwise reach the same session under different names.
	if !providerSessionIDPattern.MatchString(providerID) {
		return providerSessionNotFound(backend, providerID)
	}
	if ctx == nil || ctx.AppDB() == nil {
		return nil
	}
	// The first project to use a session owns it. Case and dashes are ignored
	// because providers accept a UUID in several spellings.
	const same = `backend=? AND replace(lower(%s),'-','')=replace(lower(?),'-','')`
	var owner string
	err := ctx.AppDB().QueryRow(`SELECT project_id FROM computer_sessions WHERE `+fmt.Sprintf(same, "backend_session_id")+` ORDER BY opened_at LIMIT 1`, backend, providerID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		err = ctx.AppDB().QueryRow(`SELECT project_id FROM computer_provider_leases WHERE `+fmt.Sprintf(same, "provider_id")+` ORDER BY rowid LIMIT 1`, backend, providerID).Scan(&owner)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if owner != ctx.CurrentProject() {
		return providerSessionNotFound(backend, providerID)
	}
	return nil
}

func providerSessionNotFound(backend, providerID string) error {
	return fmt.Errorf("provider_session_expired: %s provider session %s is not attachable; open a new browser session with context_id or context_name instead", backend, providerID)
}

func leaseForSession(db *sql.DB, id string) (providerLease, error) {
	var l providerLease
	err := db.QueryRow(`SELECT session_id,backend,provider_id,connection_id,project_id,provider_project_id,base_url,pending,attempts,retry_after,pending_since,terminal_status FROM computer_provider_leases WHERE session_id=?`, id).Scan(&l.SessionID, &l.Backend, &l.ProviderID, &l.ConnectionID, &l.ProjectID, &l.ProviderProjectID, &l.BaseURL, &l.Pending, &l.Attempts, &l.RetryAfter, &l.PendingSince, &l.TerminalStatus)
	return l, err
}
func leaseConfig(ctx *sdk.AppCtx, l providerLease) (backends.Config, error) {
	if l.ProjectID != "" {
		ctx = ctx.WithProject(l.ProjectID)
	}
	cfg := backends.Config{Type: l.Backend}
	if l.ConnectionID == 0 {
		// No saved connection: use whatever is configured now.
		cfg = backendConfig(ctx, map[string]any{}, l.Backend, 0, 0, backends.EnvironmentOptions{})
	} else {
		creds, err := ctx.PlatformAPI().GetConnectionCredentials(l.ConnectionID)
		if err != nil {
			return cfg, err
		}
		if creds == nil {
			return cfg, fmt.Errorf("provider credentials unavailable")
		}
		f := creds.Fields
		switch l.Backend {
		case "browserbase":
			cfg.APIKey = firstNonEmpty(f["api_key"], f["BROWSERBASE_API_KEY"])
		case "steel":
			cfg.APIKey = firstNonEmpty(f["token"], f["api_key"], f["STEEL_API_KEY"])
		case "browser-engine":
			cfg.APIKey = firstNonEmpty(f["BROWSER_API_KEY"], f["api_key"], f["token"])
		}
	}
	cfg.ProjectID, cfg.URL = l.ProviderProjectID, l.BaseURL
	return cfg, validateBackendConfigured(cfg)
}

var releaseProviderLease = func(ctx *sdk.AppCtx, l providerLease) error {
	if l.Backend == "mobile" {
		if l.ProjectID == "" {
			return fmt.Errorf("mobile cleanup requires the original project")
		}
		callCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out any
		return mobileCaller(ctx.WithProject(l.ProjectID))(callCtx, "mobile_session", map[string]any{"action": "close", "session_id": l.ProviderID}, &out)
	}
	if l.Backend == "remote" {
		callCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return releaseRemote(callCtx, ctx, l)
	}
	cfg, err := leaseConfig(ctx, l)
	if err != nil {
		return err
	}
	method, base, suffix, header := "POST", "", "", ""
	var body []byte
	switch l.Backend {
	case "browserbase":
		base = "https://api.browserbase.com/v1"
		header = "X-BB-API-Key"
		body, _ = json.Marshal(map[string]string{"projectId": cfg.ProjectID, "status": "REQUEST_RELEASE"})
	case "steel":
		base = "https://api.steel.dev/v1"
		suffix = "/release"
		header = "Steel-Api-Key"
	case "browser-engine":
		method = "DELETE"
		base = firstNonEmpty(cfg.URL, "https://api.browserengine.co")
		header = "x-api-key"
	default:
		return fmt.Errorf("unsupported cleanup backend %s", l.Backend)
	}
	requestCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, method, strings.TrimRight(base, "/")+"/sessions/"+url.PathEscape(l.ProviderID)+suffix, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set(header, cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return providerhttp.Redact(err, cfg.APIKey)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == 404 || resp.StatusCode == 410 || resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return fmt.Errorf("provider release HTTP %d", resp.StatusCode)
}

// reconcileProviderCleanup releases what earlier closes, failed opens and
// crashes left behind, the longest overdue first.
func (a *App) reconcileProviderCleanup(ctx *sdk.AppCtx) {
	rows, err := ctx.AppDB().Query(`SELECT session_id FROM computer_provider_leases WHERE pending=1 AND retry_after<=? ORDER BY retry_after, pending_since, session_id LIMIT ?`, nowUTC(), cleanupBatch)
	if err != nil {
		ctx.Logger().Warn("provider cleanup unavailable", "err", err.Error())
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	forEachBounded(ids, cleanupWorkers, func(id string) {
		select {
		case <-ctx.Done():
		default:
			a.releasePendingLease(ctx, id)
		}
	})
}

// forEachBounded runs work for every item, at most limit at a time.
func forEachBounded[T any](items []T, limit int, work func(T)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, limit)
	for _, item := range items {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			work(item)
		})
	}
	wg.Wait()
}

func (a *App) releasePendingLease(ctx *sdk.AppCtx, id string) {
	unlock, ok := a.cleanup.tryLock(id)
	if !ok {
		return // Being closed, released or reconnected right now.
	}
	defer unlock()
	// Read again: it may have been released while this one was queued.
	lease, err := leaseForSession(ctx.AppDB(), id)
	if err != nil || !lease.Pending || lease.RetryAfter > nowUTC() {
		return
	}
	if err := releaseProviderLease(ctx, lease); err != nil {
		now := time.Now().UTC()
		since, parseErr := time.Parse(time.RFC3339Nano, lease.PendingSince)
		if parseErr != nil {
			since = now // Queued by an older version; start counting here.
		}
		if now.Sub(since) < cleanupGiveUpAfter {
			delay := min(cleanupMaxDelay, 5*time.Second<<min(lease.Attempts, 6))
			if now.Sub(since) > 24*time.Hour {
				delay = cleanupSlowDelay
			}
			if _, dbErr := ctx.AppDB().Exec(`UPDATE computer_provider_leases SET attempts=attempts+1,retry_after=?,pending_since=? WHERE session_id=?`, now.Add(delay).Format(time.RFC3339Nano), since.Format(time.RFC3339Nano), id); dbErr != nil {
				err = errors.Join(err, dbErr)
			}
			ctx.Logger().Warn("provider cleanup pending", "session_id", id, "err", err.Error())
			return
		}
		ctx.Logger().Warn("provider cleanup abandoned: the session has outlived every provider limit", "session_id", id, "backend", lease.Backend, "attempts", lease.Attempts+1, "err", err.Error())
	}
	_, err = ctx.AppDB().Exec(`UPDATE computer_sessions SET status=?,updated_at=? WHERE id=? AND status IN ('cleanup_pending','interrupted')`, lease.TerminalStatus, nowUTC(), id)
	if err == nil && lease.Backend == "remote" {
		err = forgetRemote(ctx.AppDB(), id)
	}
	if err == nil {
		err = markLeaseReleased(ctx.AppDB(), id)
	}
	if err != nil {
		// The lease is still pending, and releasing twice is harmless.
		ctx.Logger().Warn("record provider cleanup", "session_id", id, "err", err.Error())
	}
}

func (a *App) pruneSessionHistory(ctx *sdk.AppCtx) {
	days, err := strconv.Atoi(os.Getenv("APTEVA_COMPUTER_HISTORY_RETENTION_DAYS"))
	if err != nil || days <= 0 {
		return
	}
	if err := dbPruneSessionHistory(ctx.AppDB(), time.Now().AddDate(0, 0, -days)); err != nil {
		ctx.Logger().Warn("computer history retention failed", "err", err.Error())
	}
}

// Pre-upgrade rows have a provider id but no saved credential binding. Retain
// those ids too; reconciliation can try the operator's current configuration.
// Do not invent a historic connection identity or silently forget the resource.
func recoverLegacyProviderLeases(ctx *sdk.AppCtx) error {
	const missing = ` FROM computer_sessions s
		WHERE backend=? AND backend_session_id<>'' AND status IN ('active','interrupted','cleanup_pending')
		AND NOT EXISTS (SELECT 1 FROM computer_provider_leases l WHERE l.session_id=s.id)`
	for _, backend := range []string{"browserbase", "steel", "browser-engine"} {
		var count int
		if err := ctx.AppDB().QueryRow(`SELECT COUNT(*)`+missing, backend).Scan(&count); err != nil {
			return err
		}
		if count == 0 {
			continue // Reading the configuration calls the platform.
		}
		cfg := backendConfig(ctx, map[string]any{}, backend, 0, 0, backends.EnvironmentOptions{})
		_, err := ctx.AppDB().Exec(`INSERT INTO computer_provider_leases(session_id,backend,provider_id,project_id,provider_project_id,base_url,pending,pending_since,terminal_status)
			SELECT id,backend,backend_session_id,project_id,?,?,1,?,'interrupted'`+missing, cfg.ProjectID, cfg.URL, nowUTC(), backend)
		if err != nil {
			return err
		}
	}
	// Remote handles were not kept after a failed close. The worker has closed
	// such a browser by itself long ago, so nothing is left to retry.
	_, err := ctx.AppDB().Exec(`UPDATE computer_sessions SET status='closed',updated_at=?
		WHERE backend='remote' AND status='cleanup_pending' AND updated_at<?
		AND NOT EXISTS (SELECT 1 FROM computer_provider_leases l WHERE l.session_id=computer_sessions.id)`,
		nowUTC(), time.Now().Add(-remoteHandoff).UTC().Format(time.RFC3339Nano))
	return err
}

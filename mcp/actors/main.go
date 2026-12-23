package main

import (
	"context"
	_ "embed"
	_ "modernc.org/sqlite"

	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	sdk "github.com/apteva/app-sdk"
	"golang.org/x/net/html"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	defaultMaxChars = 20000
)

var blockedNetworkPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
	netip.MustParsePrefix("2001:db8::/32"),
}

type App struct {
	queueMu      sync.Mutex
	queueWorkers sync.WaitGroup
	queueActive  int
	queueStopped bool
	queueScope   *sdk.AppCtx
}

//go:embed apteva.yaml
var manifestYAML []byte

var globalCtx *sdk.AppCtx

type browserSession struct {
	Target            *actorSessionTarget `json:"target,omitempty"`
	Capabilities      *actorCapabilities  `json:"capabilities,omitempty"`
	AppContextID      string              `json:"app_context_id,omitempty"`
	ProviderExpiresAt string              `json:"provider_expires_at,omitempty"`
	SessionID         string              `json:"session_id"`
	Backend           string              `json:"backend"`
	RequestedBackend  *string             `json:"requested_backend"`
	EffectiveBackend  string              `json:"effective_backend"`
	CurrentURL        string              `json:"current_url"`
	DebugURL          string              `json:"debug_url,omitempty"`
	StreamURL         string              `json:"stream_url,omitempty"`
	Width             int                 `json:"width"`
	Height            int                 `json:"height"`
	Proxy             browserProxyState   `json:"proxy"`
	// Startup failure fields: Computer reports a phone that could not be
	// opened as a normal result with no session_id.
	ErrorCode     string `json:"error_code,omitempty"`
	Error         string `json:"error,omitempty"`
	NextStep      string `json:"next_step,omitempty"`
	WaitedSeconds int    `json:"waited_seconds,omitempty"`
}

type browserProxyState struct {
	Mode        string `json:"mode"`
	Provider    string `json:"provider,omitempty"`
	ProfileID   string `json:"profile_id,omitempty"`
	ProfileName string `json:"profile_name,omitempty"`
	Country     string `json:"country,omitempty"`
	StickyScope string `json:"sticky_scope,omitempty"`
}

type browserExtractResult struct {
	SessionID         string          `json:"session_id"`
	Backend           string          `json:"backend"`
	CurrentURL        string          `json:"current_url"`
	URL               string          `json:"url"`
	Title             string          `json:"title"`
	Description       string          `json:"description"`
	Text              string          `json:"text"`
	Markdown          string          `json:"markdown"`
	HTML              string          `json:"html"`
	Links             []linkInfo      `json:"links"`
	Images            []string        `json:"images"`
	Regions           []browserRegion `json:"regions"`
	Metadata          map[string]any  `json:"metadata"`
	StructuredData    map[string]any  `json:"structured_data"`
	Rendered          bool            `json:"rendered"`
	Truncated         bool            `json:"truncated"`
	ExtractionBackend string          `json:"extraction_backend"`
	Width             int             `json:"width"`
	Height            int             `json:"height"`
}

type browserRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type browserRegion struct {
	ID              string      `json:"id"`
	Tag             string      `json:"tag,omitempty"`
	Role            string      `json:"role,omitempty"`
	Selector        string      `json:"selector,omitempty"`
	Heading         string      `json:"heading,omitempty"`
	Text            string      `json:"text,omitempty"`
	Rect            browserRect `json:"rect"`
	ViewportRect    browserRect `json:"viewport_rect"`
	CoordinateFrame string      `json:"coordinate_frame"`
	Visible         bool        `json:"visible"`
	LinkCount       int         `json:"link_count,omitempty"`
	ImageCount      int         `json:"image_count,omitempty"`
}

type browserScreenshot struct {
	PNGB64     string `json:"png_b64"`
	CurrentURL string `json:"current_url"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
}

type computerSOMScreenshot struct {
	CurrentURL  string            `json:"current_url"`
	Width       int               `json:"width"`
	Height      int               `json:"height"`
	SOM         []setOfMarkTarget `json:"som"`
	SOMRevision any               `json:"som_revision"`
}

type setOfMarkTarget struct {
	Effect         string `json:"effect"`
	Dangerous      bool   `json:"dangerous"`
	Loading        bool   `json:"loading"`
	ID             string `json:"id"`
	AccessibleName string `json:"accessible_name"`
	Disabled       bool   `json:"disabled"`
	Label          int    `json:"label"`
	X              int    `json:"x"`
	Y              int    `json:"y"`
	W              int    `json:"w"`
	H              int    `json:"h"`
	Tag            string `json:"tag"`
	Role           string `json:"role"`
	Text           string `json:"text"`
	Type           string `json:"type"`
}

type linkInfo struct {
	URL  string `json:"url"`
	Text string `json:"text,omitempty"`
}

type artifactSummary struct {
	ID        int64  `json:"id"`
	StorageID int64  `json:"storage_id,omitempty"`
	URL       string `json:"url,omitempty"`
}

func clampInt(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func (a *App) openBrowser(callCtx context.Context, ctx *sdk.AppCtx, target string, args map[string]any) (*browserSession, error) {
	if target != "" {
		if err := validateBrowserTarget(ctx, target); err != nil {
			return nil, err
		}
	} else if stringArg(args, "backend") != "mobile" {
		return nil, errors.New("empty URL requires mobile backend")
	}
	openArgs := map[string]any{"url": target}
	requestedBackend := ""
	if rawBackend := stringArg(args, "backend"); rawBackend != "" {
		b := strings.ToLower(strings.TrimSpace(rawBackend))
		if !validBrowserBackend(b) {
			return nil, fmt.Errorf("unsupported browser backend %q; omit backend to use Computer's configured default, or choose one of: local, browserbase, steel, browser-engine, service, mobile", rawBackend)
		}
		requestedBackend = b
		openArgs["backend"] = b
	}
	for _, key := range []string{"device_id", "target", "viewport", "environment", "context_id", "persist", "timeout", "extraction_only", "proxy", "proxy_mode", "proxy_profile", "proxy_country", "proxy_sticky", "wait_seconds"} {
		if v, ok := args[key]; ok {
			openArgs[key] = v
		}
	}
	var out browserSession
	err := sdk.CallAppResultContext(callCtx, ctx.PlatformAPI(), "computer", "browser_open", withProjectID(ctx, openArgs), &out)
	if err != nil && rejectedWaitSeconds(err, openArgs) {
		// Computer before 0.19.0 rejects wait_seconds before touching the
		// phone, so opening again without it is safe; it just won't wait.
		delete(openArgs, "wait_seconds")
		out = browserSession{}
		err = sdk.CallAppResultContext(callCtx, ctx.PlatformAPI(), "computer", "browser_open", withProjectID(ctx, openArgs), &out)
	}
	if err != nil {
		if requestedBackend == "" {
			return nil, fmt.Errorf("computer.browser_open using Computer's configured default failed: %w; configure Computer's default backend and provider binding", err)
		}
		return nil, fmt.Errorf("computer.browser_open: %w", err)
	}
	if out.SessionID == "" {
		if out.ErrorCode != "" {
			return nil, browserOpenFailure(out, openArgs)
		}
		return nil, errors.New("computer.browser_open returned empty session_id")
	}
	out.Backend = strings.ToLower(strings.TrimSpace(out.Backend))
	if out.Backend == "" {
		a.closeBrowser(ctx, out.SessionID)
		return nil, errors.New("computer.browser_open returned no effective backend; configure Computer's default backend and provider binding")
	}
	if requestedBackend != "" {
		out.RequestedBackend = &requestedBackend
	}
	out.EffectiveBackend = out.Backend
	return &out, nil
}

const actorCleanupTimeout = 5 * time.Second

// Computer captures final session state and Browserbase waits for saved
// context synchronization after releasing the session.
const actorBrowserCloseTimeout = 30 * time.Second

func (a *App) closeBrowser(ctx *sdk.AppCtx, sessionID string) error {
	if sessionID == "" {
		return nil
	}
	callCtx, cancel := context.WithTimeout(context.Background(), actorBrowserCloseTimeout)
	defer cancel()
	var out struct {
		Status         string `json:"status"`
		CleanupPending bool   `json:"cleanup_pending"`
	}
	err := sdk.CallAppResultContext(callCtx, ctx.PlatformAPI(), "computer", "browser_close", withProjectID(ctx, map[string]any{"session_id": sessionID}), &out)
	if err == nil && (out.CleanupPending || out.Status == "cleanup_pending") {
		err = errors.New("computer browser session cleanup is pending")
	}
	if err != nil {
		ctx.Logger().Warn("computer.browser_close failed", "session_id", sessionID, "err", err.Error())
		return err
	}
	return nil
}

func (a *App) extractBrowserDOM(callCtx context.Context, ctx *sdk.AppCtx, sessionID string, args map[string]any, includeText bool) (*browserExtractResult, error) {
	formats := stringSliceArg(args, "formats")
	if len(formats) == 0 {
		formats = []string{"metadata", "structured_data", "links", "images"}
		if includeText {
			formats = append([]string{"text", "markdown"}, formats...)
		}
	}
	extractArgs := withProjectID(ctx, map[string]any{
		"session_id":  sessionID,
		"formats":     formats,
		"max_chars":   boundedInt(intArg(args, "max_chars"), defaultMaxChars, 1000, maxActorExtractChars),
		"readability": true,
	})
	if value, ok := args["readability"].(bool); ok {
		extractArgs["readability"] = value
	}
	if waitMS := intArg(args, "wait_ms"); waitMS > 0 {
		extractArgs["wait_ms"] = waitMS
	}
	var out browserExtractResult
	if err := sdk.CallAppResultContext(callCtx, ctx.PlatformAPI(), "computer", "browser_extract", extractArgs, &out); err != nil {
		return nil, fmt.Errorf("computer.browser_extract: %w", err)
	}
	if out.ExtractionBackend == "" {
		out.ExtractionBackend = "browser_dom"
	}
	return &out, nil
}

func stringSliceFromAny(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s := stringFromAny(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func recoverInterruptedRuns(ctx *sdk.AppCtx) error {
	// Schema v2 contains only reconstructible read operations. In-flight pages
	// return to the frontier, while v1 actions retain their original failure policy.
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE actors_crawl_queue SET status='pending',fence=fence+1,lease_until=NULL WHERE status='running'`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE actors_runs SET status=CASE WHEN cancel_requested_at IS NULL THEN 'queued' ELSE 'cancelled' END, queued_at=?, started_at=NULL, completed_at=CASE WHEN cancel_requested_at IS NULL THEN NULL ELSE ? END WHERE status='running' AND json_extract(definition_snapshot_json,'$.schema_version')=2`, time.Now().UTC(), time.Now().UTC()); err != nil {
		return err
	}
	// V1 writes keep their uncertain-outcome failure policy. Finish this in the
	// same transaction as releasing stale context locks so a restarted worker
	// cannot mistake an interrupted terminal run for a live context owner.
	if _, err := tx.Exec(`UPDATE actors_runs SET status='failed', error='interrupted by app restart', completed_at=?, output_json=CASE WHEN json_extract(output_json,'$.execution_progress.possible_external_write')=1
		OR json_extract(output_json,'$.execution_progress.commit_attempted')=1
		THEN json_set(output_json,'$.reconciliation_required',json('true')) ELSE output_json END WHERE status='running'`, time.Now().UTC()); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM actors_context_locks WHERE (cleanup_pending=0 OR expires_at<=unixepoch()) AND run_id IN (SELECT id FROM actors_runs WHERE status IN ('queued','cancelled','failed','completed'))`); err != nil {
		return err
	}
	if err := backfillActorQueueKeys(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func rollbackStoredFile(ctx *sdk.AppCtx, storageID int64) {
	callCtx, cancel := context.WithTimeout(context.Background(), actorCleanupTimeout)
	defer cancel()
	rollbackStoredFileContext(callCtx, ctx, storageID)
}

func rollbackStoredFileContext(callCtx context.Context, ctx *sdk.AppCtx, storageID int64) {
	if ctx == nil || storageID <= 0 {
		return
	}
	var out map[string]any
	if err := sdk.CallAppResultContext(callCtx, ctx.PlatformAPI(), "storage", "files_delete", withProjectID(ctx, map[string]any{"id": storageID}), &out); err != nil {
		ctx.Logger().Warn("rollback uploaded Actors artifact failed", "storage_id", storageID, "err", err.Error())
	}
}

func compactArtifactMetadata(kind, artifactURL, title, contentType string, size int) map[string]any {
	return map[string]any{
		"kind":         kind,
		"url":          artifactURL,
		"title":        title,
		"content_type": contentType,
		"bytes":        size,
	}
}

func insertArtifact(ctx *sdk.AppCtx, runID int64, kind, artifactURL, title string, storageID int64, storageURL, contentType string, size int, metadata any) (*artifactSummary, error) {
	metaBytes, _ := json.Marshal(metadata)
	res, err := ctx.AppDB().Exec(
		`INSERT INTO actors_artifacts (project_id, run_id, kind, url, title, storage_id, storage_url, content_type, bytes, metadata_json)
		 VALUES (?,?,?,?,?,?,?,?,?,?)`,
		projectID(ctx), nullInt64(runID), kind, nullIfEmpty(artifactURL), nullIfEmpty(title), nullInt64(storageID), nullIfEmpty(storageURL), contentType, size, string(metaBytes),
	)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &artifactSummary{ID: id, StorageID: storageID, URL: storageURL}, nil
}

// runListFilter narrows the run list. Summary keeps only the fields a list row
// shows; the complete details of one run come from filtering by ID.
type runListFilter struct {
	ID, ActorID int64
	Status      string
	Query       string
	Summary     bool
}

const runListSummaryDetails = `json_object('item_count',json_extract(output_json,'$.item_count'),'page_count',json_extract(output_json,'$.page_count'),'session_id',json_extract(output_json,'$.session_id'),'dataset_truncated',json_extract(output_json,'$.dataset_truncated'),'reconciliation_required',json_extract(output_json,'$.reconciliation_required'))`

func (f runListFilter) where(ctx *sdk.AppCtx) (string, []any) {
	where := `queued.project_id = ?`
	params := []any{projectID(ctx)}
	if f.ID > 0 {
		where += ` AND queued.id = ?`
		params = append(params, f.ID)
	}
	if f.ActorID > 0 {
		where += ` AND queued.actor_id = ?`
		params = append(params, f.ActorID)
	}
	if f.Status != "" {
		where += ` AND queued.status = ?`
		params = append(params, f.Status)
	}
	if query := strings.TrimSpace(f.Query); query != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query) + "%"
		where += ` AND (COALESCE(queued.summary,'') LIKE ? ESCAPE '\' OR COALESCE(queued.error,'') LIKE ? ESCAPE '\' OR COALESCE(json_extract(queued.input_json,'$.operation'),'') LIKE ? ESCAPE '\' OR queued.actor_id IN (SELECT id FROM actors_definitions WHERE project_id=queued.project_id AND name LIKE ? ESCAPE '\') OR queued.id = ?)`
		id, _ := strconv.ParseInt(strings.TrimPrefix(query, "#"), 10, 64)
		params = append(params, like, like, like, like, id)
	}
	return where, params
}

func listRuns(ctx *sdk.AppCtx, filter runListFilter, limit, offset int) ([]map[string]any, error) {
	output := `output_json`
	if filter.Summary {
		output = runListSummaryDetails
	}
	where, params := filter.where(ctx)
	params = append(append([]any{actorWorkerLimit(ctx)}, params...), limit, offset)
	rows, err := ctx.AppDB().Query(
		`SELECT id, kind, status, COALESCE(error,''), COALESCE(summary,''),
		        created_at, completed_at, `+output+`, COALESCE(actor_id,0),
		        COALESCE(actor_revision,0), cancel_requested_at, queued_at, started_at, `+actorWaitReason+`,
		        COALESCE((SELECT name FROM actors_definitions WHERE id=queued.actor_id AND project_id=queued.project_id),''),
		        COALESCE(json_extract(input_json,'$.operation'),'')
		 FROM actors_runs AS queued
		 WHERE `+where+`
		 ORDER BY created_at DESC, id DESC
		 LIMIT ? OFFSET ?`, params...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var kind, status, errText, summary string
		var created time.Time
		var completed sql.NullTime
		var outputJSON sql.NullString
		var actorID, actorRevision int64
		var cancelRequested, enqueued, started sql.NullTime
		var waitReason, actorName, operation string
		if err := rows.Scan(&id, &kind, &status, &errText, &summary, &created, &completed, &outputJSON, &actorID, &actorRevision, &cancelRequested, &enqueued, &started, &waitReason, &actorName, &operation); err != nil {
			return nil, err
		}
		run := map[string]any{
			"id":         id,
			"kind":       kind,
			"status":     status,
			"error":      errText,
			"summary":    summary,
			"created_at": created.Format(time.RFC3339),
		}
		setActorQueueTiming(run, enqueued, started, completed, created, waitReason)
		if completed.Valid {
			run["completed_at"] = completed.Time.UTC().Format(time.RFC3339)
			run["duration_ms"] = maxInt64(0, completed.Time.Sub(created).Milliseconds())
		}
		if actorID > 0 {
			run["actor_id"] = actorID
			run["actor_revision"] = actorRevision
			run["actor_name"] = actorName
			run["operation"] = operation
		}
		if cancelRequested.Valid {
			run["cancel_requested_at"] = cancelRequested.Time.UTC().Format(time.RFC3339)
		}
		if outputJSON.Valid && outputJSON.String != "" {
			var details map[string]any
			if json.Unmarshal([]byte(outputJSON.String), &details) == nil {
				if filter.Summary {
					for key, value := range details {
						if value == nil {
							delete(details, key)
						}
					}
				}
				run["details"] = details
			}
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

func countRuns(ctx *sdk.AppCtx, filter runListFilter) (int, error) {
	where, params := filter.where(ctx)
	var count int
	err := ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM actors_runs AS queued WHERE `+where, params...).Scan(&count)
	return count, err
}

func (a *App) handleRuns(w http.ResponseWriter, r *http.Request) {
	if globalCtx == nil {
		httpErr(w, http.StatusServiceUnavailable, "actors app is not mounted")
		return
	}
	query := r.URL.Query()
	filter := runListFilter{Status: query.Get("status"), Query: query.Get("q"), Summary: query.Get("view") == "summary"}
	for key, target := range map[string]*int64{"id": &filter.ID, "actor_id": &filter.ActorID} {
		if raw := query.Get(key); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n <= 0 {
				httpErr(w, http.StatusBadRequest, "invalid "+key)
				return
			}
			*target = n
		}
	}
	// Summary rows are small, so a refresh can cover every page already shown.
	maxLimit := 200
	if filter.Summary {
		maxLimit = 500
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= maxLimit {
			limit = n
		}
	}
	offset := 0
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}
	ctx, contextErr := actorHTTPContext(r)
	if contextErr != nil {
		httpErr(w, http.StatusForbidden, contextErr.Error())
		return
	}
	runs, err := listRuns(ctx, filter, limit, offset)
	if err != nil {
		writeJSON(w, nil, err)
		return
	}
	total, err := countRuns(ctx, filter)
	writeJSON(w, map[string]any{"runs": runs, "total": total, "limit": limit, "offset": offset}, err)
}

func schemaObject(props map[string]any, req []string) map[string]any {
	m := map[string]any{"type": "object", "properties": props}
	if len(req) > 0 {
		m["required"] = req
	}
	return m
}

func validBrowserBackend(backend string) bool {
	switch strings.ToLower(strings.TrimSpace(backend)) {
	case "local", "browserbase", "steel", "browser-engine", "service", "mobile":
		return true
	default:
		return false
	}
}

func validateHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("url host required")
	}
	if u.User != nil {
		return errors.New("url credentials are not allowed")
	}
	return nil
}

func validateBrowserTarget(ctx *sdk.AppCtx, raw string) error {
	if err := validateHTTPURL(raw); err != nil {
		return err
	}
	if allowPrivateNetworks(ctx) {
		return nil
	}
	u, _ := url.Parse(raw)
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return fmt.Errorf("private network URL blocked: %s", host)
	}
	if addr, err := netip.ParseAddr(host); err == nil && isBlockedAddress(addr) {
		return fmt.Errorf("private network URL blocked: %s", host)
	}
	return nil
}

func allowPrivateNetworks(ctx *sdk.AppCtx) bool {
	return boolArgDefault(map[string]any{"enabled": configString(ctx, "allow_private_networks")}, "enabled", false)
}

func isBlockedAddress(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.WithZone("").Unmap()
	if !addr.IsGlobalUnicast() {
		return true
	}
	for _, prefix := range blockedNetworkPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func stringArg(m map[string]any, k string) string {
	if v, ok := m[k]; ok {
		switch x := v.(type) {
		case string:
			return x
		case fmt.Stringer:
			return x.String()
		}
	}
	return ""
}

func intArg(m map[string]any, k string) int {
	v, ok := m[k]
	if !ok {
		return 0
	}
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(x)
		return n
	default:
		return 0
	}
}

func boolArgDefault(m map[string]any, k string, def bool) bool {
	v, ok := m[k]
	if !ok {
		return def
	}
	switch x := v.(type) {
	case bool:
		return x
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "1", "true", "yes", "on":
			return true
		case "0", "false", "no", "off":
			return false
		}
	}
	return def
}

func stringSliceArg(m map[string]any, k string) []string {
	v, ok := m[k]
	if !ok {
		return nil
	}
	var out []string
	switch x := v.(type) {
	case []string:
		out = append(out, x...)
	case []any:
		for _, item := range x {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	}
	return out
}

func boundedInt(got, def, min, max int) int {
	if got == 0 {
		got = def
	}
	if got < min {
		return min
	}
	if got > max {
		return max
	}
	return got
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func stringFromAny(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case fmt.Stringer:
		return strings.TrimSpace(x.String())
	default:
		return ""
	}
}

func intFromAny(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case json.Number:
		n, _ := strconv.Atoi(x.String())
		return n
	default:
		return 0
	}
}

func truncateString(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	end := max
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func dedupeStrings(in []string, limit int) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

func withProjectID(ctx *sdk.AppCtx, args map[string]any) map[string]any {
	out := make(map[string]any, len(args)+1)
	for k, v := range args {
		out[k] = v
	}
	if pid := ctx.CurrentProject(); pid != "" {
		out["_project_id"] = pid
	}
	return out
}

func projectID(ctx *sdk.AppCtx) string {
	if pid := ctx.CurrentProject(); pid != "" {
		return pid
	}
	return "global"
}

func configString(ctx *sdk.AppCtx, key string) string {
	if ctx == nil || ctx.Config() == nil {
		return ""
	}
	return strings.TrimSpace(ctx.Config().Get(key))
}

func configInt(ctx *sdk.AppCtx, key string) int {
	v := configString(ctx, key)
	if v == "" {
		return 0
	}
	n, _ := strconv.Atoi(v)
	return n
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullInt64(n int64) any {
	if n <= 0 {
		return nil
	}
	return n
}

func randName() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(b[:])
}

func safeFilename(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_':
			b.WriteRune(r)
		case r == ' ' || r == '.' || r == '/':
			b.WriteByte('-')
		}
		if b.Len() >= 48 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "actors"
	}
	return out
}

func mapFromAny(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	b, err := json.Marshal(v)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return map[string]any{}
	}
	return out
}

func writeJSON(w http.ResponseWriter, payload any, err error) {
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}

func httpErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func main() { sdk.Run(&App{}) }

func (a *App) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest(manifestYAML)
	if err != nil {
		panic(err)
	}
	return *m
}
func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx.AppDB() == nil {
		return errors.New("actors requires a database")
	}
	globalCtx = ctx
	a.queueScope = ctx
	return recoverInterruptedRuns(ctx)
}
func (a *App) OnUnmount(*sdk.AppCtx) error {
	a.queueMu.Lock()
	a.queueStopped = true
	a.queueMu.Unlock()
	a.queueWorkers.Wait()
	return nil
}
func (a *App) Channels() []sdk.ChannelFactory    { return nil }
func (a *App) EventHandlers() []sdk.EventHandler { return nil }
func (a *App) Workers() []sdk.Worker {
	return []sdk.Worker{{Name: "actor-runner", Schedule: "@every 2s", Run: a.runActorWorker}, {Name: "read-continuation-cleanup", Schedule: "@every 1m", Run: a.cleanupReadContinuations}, {Name: "history-cleanup", Schedule: "@every 15m", Run: a.cleanupHistory}}
}
func (a *App) MCPTools() []sdk.Tool { return append(a.actorTools(), a.platformTools()...) }
func (a *App) HTTPRoutes() []sdk.Route {
	return append([]sdk.Route{
		{Method: "GET", Pattern: "/runs", Handler: a.handleRuns},
		{Method: "GET", Pattern: "/runs/{id}", Handler: a.handleRunItem},
		{Method: "POST", Pattern: "/runs/{id}/cancel", Handler: a.handleRunCancel},
		{Method: "POST", Pattern: "/runs/{id}/retry", Handler: a.handleRunRetry},
		{Method: "POST", Pattern: "/runs/{id}/recover", Handler: a.handleRunRecover},
		{Method: "GET", Pattern: "/actors", Handler: a.handleActors},
		{Method: "POST", Pattern: "/actors", Handler: a.handleActorSave},
		{Method: "GET", Pattern: "/actors/{id}", Handler: a.handleActorGet},
		{Method: "GET", Pattern: "/actors/{id}/definition/file", Handler: a.handleActorDefinitionFile},
		{Method: "DELETE", Pattern: "/actors/{id}", Handler: a.handleActorDelete},
		{Method: "POST", Pattern: "/actors/run", Handler: a.handleActorRun},
		{Method: "GET", Pattern: "/schedules", Handler: a.handleActorSchedules},
		{Method: "POST", Pattern: "/schedules", Handler: a.handleActorSchedule},
		{Method: "POST", Pattern: "/schedules/{id}/run", Handler: a.handleActorScheduleRunNow},
		{Method: "POST", Pattern: "/schedules/{id}/pause", Handler: a.handleActorSchedulePause},
		{Method: "POST", Pattern: "/schedules/{id}/resume", Handler: a.handleActorScheduleResume},
		{Method: "POST", Pattern: "/schedules/{id}/cancel", Handler: a.handleActorUnschedule},
	}, a.platformRoutes()...)
}

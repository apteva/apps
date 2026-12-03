package main

// Shared market data (v0.8.0).
//
// Provider data is stored once per install and keyed by shared identities:
// seo_terms (keyword text + provider location) and seo_hosts. Projects keep
// their own working set (domains, keywords, entities, trackers, settings) and
// read shared data through it.
//
// Every paid refresh outside scheduled tracking goes through runSharedFetch:
// it reuses data that is still fresh, joins a fetch another project already
// started, or claims the fetch and calls the provider. Each request is logged
// in seo_spend for the asking project. The project that starts a fetch pays
// for it; reuse is free.

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	fetchKindDomain         = "domain"
	fetchKindBacklinks      = "backlinks"
	fetchKindSERP           = "serp"
	fetchKindKeywordIdeas   = "keyword_ideas"
	fetchKindKeywordMetrics = "keyword_metrics"
	fetchKindSERPTracking   = "serp_tracking"
)

// Default freshness per kind. Callers may pass max_age_hours or force=true.
var defaultFetchMaxAge = map[string]time.Duration{
	fetchKindDomain:         24 * time.Hour,
	fetchKindBacklinks:      7 * 24 * time.Hour,
	fetchKindSERP:           24 * time.Hour,
	fetchKindKeywordIdeas:   30 * 24 * time.Hour,
	fetchKindKeywordMetrics: 30 * 24 * time.Hour,
}

const (
	sharedFetchWaitTimeout = 2 * time.Minute
	sharedFetchStaleAfter  = 15 * time.Minute
)

type sqlRunner interface {
	Exec(string, ...any) (sql.Result, error)
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

// ─── Freshness ───────────────────────────────────────────────────

type freshness struct {
	Force  bool
	MaxAge time.Duration
}

func freshnessFromArgs(kind string, args map[string]any) freshness {
	f := freshness{Force: boolArg(args, "force", false), MaxAge: defaultFetchMaxAge[kind]}
	if raw, ok := args["force"].(string); ok {
		f.Force = raw == "1" || strings.EqualFold(raw, "true")
	}
	hours := toInt64(args["max_age_hours"])
	if raw, ok := args["max_age_hours"].(string); ok {
		hours, _ = strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	}
	if hours > 0 {
		f.MaxAge = time.Duration(hours) * time.Hour
	}
	if f.MaxAge <= 0 {
		f.MaxAge = 24 * time.Hour
	}
	return f
}

type fetchOutcome struct {
	CacheHit  bool  `json:"cache_hit"`
	Joined    bool  `json:"joined,omitempty"`
	FetchedAt int64 `json:"fetched_at"`
}

func (o fetchOutcome) apply(out map[string]any) map[string]any {
	if out == nil {
		out = map[string]any{}
	}
	out["cache_hit"] = o.CacheHit
	out["fetched_at"] = o.FetchedAt
	if o.CacheHit {
		out["charged"] = false
	} else {
		out["charged"] = true
	}
	return out
}

// latestFetchAt returns when data for this key was last fetched successfully.
// Keyword metrics are read from the metric rows themselves because bulk jobs
// write them outside runSharedFetch.
func latestFetchAt(db sqlRunner, kind, key, provider, device string, depth int) (int64, bool) {
	var at sql.NullInt64
	if kind == fetchKindKeywordMetrics {
		termID, locationID, ok := splitKeyPair(key)
		if !ok {
			return 0, false
		}
		_ = db.QueryRow(`SELECT MAX(ts) FROM keyword_metrics
			WHERE term_id = ? AND location_id = ? AND provider = ?
			  AND volume IS NOT NULL AND difficulty IS NOT NULL`,
			termID, locationID, provider).Scan(&at)
		return at.Int64, at.Valid
	}
	_ = db.QueryRow(`SELECT MAX(completed_at) FROM seo_fetches
		WHERE kind = ? AND data_key = ? AND provider = ? AND device = ?
		  AND status = 'complete' AND depth >= ?`,
		kind, key, provider, device, depth).Scan(&at)
	return at.Int64, at.Valid
}

func splitKeyPair(key string) (int64, int64, bool) {
	parts := strings.SplitN(key, ":", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	a, errA := strconv.ParseInt(parts[0], 10, 64)
	b, errB := strconv.ParseInt(parts[1], 10, 64)
	return a, b, errA == nil && errB == nil
}

func keyPair(a, b int64) string {
	return strconv.FormatInt(a, 10) + ":" + strconv.FormatInt(b, 10)
}

// runSharedFetch reuses fresh data, joins a fetch in progress, or claims the
// fetch and runs fn. fn must write only shared tables.
func runSharedFetch(db *sql.DB, pid, kind, key, provider, device string, depth int, f freshness, fn func() error) (fetchOutcome, error) {
	if device == "" {
		device = "desktop"
	}
	if !f.Force {
		if at, ok := latestFetchAt(db, kind, key, provider, device, depth); ok && time.Since(time.Unix(at, 0)) <= f.MaxAge {
			logSpend(db, pid, kind, provider, key, 1, true, nil)
			return fetchOutcome{CacheHit: true, FetchedAt: at}, nil
		}
	}
	requestedAt := time.Now().Unix()
	deadline := time.Now().Add(sharedFetchWaitTimeout)
	waited := false
	for {
		now := time.Now().Unix()
		res, err := db.Exec(`INSERT INTO seo_fetches
			(kind, data_key, provider, device, depth, status, created_by_project_id, started_at)
			VALUES (?, ?, ?, ?, ?, 'running', ?, ?)`, kind, key, provider, device, depth, pid, now)
		if err == nil {
			fetchID, _ := res.LastInsertId()
			runErr := fn()
			done := time.Now().Unix()
			if runErr != nil {
				_, _ = db.Exec(`UPDATE seo_fetches SET status = 'failed', completed_at = ?, last_error = ? WHERE id = ?`,
					done, runErr.Error(), fetchID)
				return fetchOutcome{}, runErr
			}
			_, _ = db.Exec(`UPDATE seo_fetches SET status = 'complete', completed_at = ? WHERE id = ?`, done, fetchID)
			logSpend(db, pid, kind, provider, key, 1, false, nil)
			return fetchOutcome{FetchedAt: done}, nil
		}
		if !isUniqueViolation(err) {
			return fetchOutcome{}, err
		}
		// Another request is fetching the same data. Wait for it, then reuse
		// its result instead of paying again.
		waited = true
		_, _ = db.Exec(`UPDATE seo_fetches SET status = 'failed', completed_at = ?, last_error = 'abandoned fetch'
			WHERE kind = ? AND data_key = ? AND provider = ? AND device = ? AND status = 'running' AND started_at < ?`,
			now, kind, key, provider, device, now-int64(sharedFetchStaleAfter/time.Second))
		if time.Now().After(deadline) {
			return fetchOutcome{}, fmt.Errorf("another project is still fetching this %s data; try again shortly", strings.ReplaceAll(kind, "_", " "))
		}
		time.Sleep(250 * time.Millisecond)
		if at, ok := latestFetchAt(db, kind, key, provider, device, depth); ok && at >= requestedAt {
			logSpend(db, pid, kind, provider, key, 1, true, nil)
			return fetchOutcome{CacheHit: true, Joined: waited, FetchedAt: at}, nil
		}
	}
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

func recordCompletedFetch(db sqlRunner, pid, kind, key, provider, device string, depth int, at int64) {
	if device == "" {
		device = "desktop"
	}
	_, _ = db.Exec(`INSERT INTO seo_fetches
		(kind, data_key, provider, device, depth, status, created_by_project_id, started_at, completed_at)
		VALUES (?, ?, ?, ?, ?, 'complete', ?, ?, ?)`, kind, key, provider, device, depth, pid, at, at)
}

// ─── Spend ───────────────────────────────────────────────────────

func logSpend(db sqlRunner, pid, kind, provider, key string, units int, cacheHit bool, charged *float64) {
	if units <= 0 {
		return
	}
	var amount any
	if charged != nil {
		amount = *charged
	}
	_, _ = db.Exec(`INSERT INTO seo_spend (project_id, kind, provider, data_key, units, cache_hit, charged_usd, ts)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, pid, kind, provider, key, units, boolInt(cacheHit), amount, time.Now().Unix())
}

type spendKindSummary struct {
	Kind          string  `json:"kind"`
	ProviderCalls int64   `json:"provider_calls"`
	CacheHits     int64   `json:"cache_hits"`
	ChargedUSD    float64 `json:"charged_usd"`
}

type spendSummary struct {
	ProjectID     string             `json:"project_id"`
	Month         string             `json:"month"`
	ProviderCalls int64              `json:"provider_calls"`
	CacheHits     int64              `json:"cache_hits"`
	ChargedUSD    float64            `json:"charged_usd"`
	CostNote      string             `json:"cost_note"`
	Kinds         []spendKindSummary `json:"kinds"`
}

func projectSpendSummary(db *sql.DB, pid string, now time.Time) (*spendSummary, error) {
	now = now.UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).Unix()
	rows, err := db.Query(`SELECT kind,
		COALESCE(SUM(CASE WHEN cache_hit = 0 THEN units ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN cache_hit = 1 THEN units ELSE 0 END), 0),
		COALESCE(SUM(charged_usd), 0)
		FROM seo_spend WHERE project_id = ? AND ts >= ? GROUP BY kind ORDER BY kind`, pid, start)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &spendSummary{ProjectID: pid, Month: now.Format("2006-01"), Kinds: []spendKindSummary{},
		CostNote: "Dollar amounts cover scheduled rank checks, where DataForSEO reports a price. Other refreshes are counted as provider calls."}
	for rows.Next() {
		var item spendKindSummary
		if err := rows.Scan(&item.Kind, &item.ProviderCalls, &item.CacheHits, &item.ChargedUSD); err != nil {
			return nil, err
		}
		out.ProviderCalls += item.ProviderCalls
		out.CacheHits += item.CacheHits
		out.ChargedUSD += item.ChargedUSD
		out.Kinds = append(out.Kinds, item)
	}
	return out, rows.Err()
}

// ─── Project settings ────────────────────────────────────────────

type projectSettings struct {
	ProjectID      string `json:"project_id"`
	ShareToLibrary bool   `json:"share_to_library"`
}

func getProjectSettings(db sqlRunner, pid string) projectSettings {
	settings := projectSettings{ProjectID: pid, ShareToLibrary: true}
	var share int
	if err := db.QueryRow(`SELECT share_to_library FROM seo_project_settings WHERE project_id = ?`, pid).Scan(&share); err == nil {
		settings.ShareToLibrary = share != 0
	}
	return settings
}

func saveProjectSettings(db sqlRunner, settings projectSettings) error {
	_, err := db.Exec(`INSERT INTO seo_project_settings (project_id, share_to_library, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(project_id) DO UPDATE SET share_to_library = excluded.share_to_library, updated_at = excluded.updated_at`,
		settings.ProjectID, boolInt(settings.ShareToLibrary), time.Now().Unix())
	return err
}

// privateScopeFor returns the project id to stamp on newly seen terms and
// hosts when the project keeps its own discoveries out of the library.
func privateScopeFor(db sqlRunner, pid string) string {
	if getProjectSettings(db, pid).ShareToLibrary {
		return ""
	}
	return pid
}

// ─── Shared identities ───────────────────────────────────────────

func locationLocale(loc *SEOLocation) (string, string) {
	country := ""
	if loc != nil && loc.CountryISO != nil {
		country = strings.ToUpper(*loc.CountryISO)
	}
	lang := ""
	if loc != nil {
		lang = strings.ToLower(loc.LanguageCode)
	}
	return country, lang
}

// upsertTerm returns the shared term for text + location. privateScope is the
// project id when that project opted out of the library, else "". A term
// seen by a second project, or by a shared source, becomes public.
func upsertTerm(db sqlRunner, searchEngine, text string, locationID int64, country, lang, source, privateScope string) (int64, error) {
	text = normaliseKeyword(text)
	if text == "" || locationID == 0 {
		return 0, errors.New("keyword text and location are required")
	}
	if searchEngine == "" {
		searchEngine = "google"
	}
	if source == "" {
		source = "manual"
	}
	var private any
	if privateScope != "" {
		private = privateScope
	}
	now := time.Now().Unix()
	if _, err := db.Exec(`INSERT INTO seo_terms
		(search_engine, text, location_id, country_iso, language_iso, source, private_project_id, first_seen_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(text, location_id) DO UPDATE SET
		  last_seen_at = excluded.last_seen_at,
		  country_iso = CASE WHEN seo_terms.country_iso = '' THEN excluded.country_iso ELSE seo_terms.country_iso END,
		  language_iso = CASE WHEN seo_terms.language_iso = '' THEN excluded.language_iso ELSE seo_terms.language_iso END,
		  private_project_id = CASE
		    WHEN seo_terms.private_project_id IS NOT NULL AND seo_terms.private_project_id = excluded.private_project_id
		    THEN seo_terms.private_project_id ELSE NULL END`,
		searchEngine, text, locationID, strings.ToUpper(country), strings.ToLower(lang), source, private, now, now); err != nil {
		return 0, fmt.Errorf("upsert keyword %q: %w", text, err)
	}
	var id int64
	if err := db.QueryRow(`SELECT id FROM seo_terms WHERE text = ? AND location_id = ?`, text, locationID).Scan(&id); err != nil {
		return 0, fmt.Errorf("read keyword %q: %w", text, err)
	}
	return id, nil
}

func upsertHost(db sqlRunner, host, privateScope string) (int64, error) {
	host = normaliseHost(host)
	if host == "" {
		return 0, errors.New("host required")
	}
	var private any
	if privateScope != "" {
		private = privateScope
	}
	now := time.Now().Unix()
	if _, err := db.Exec(`INSERT INTO seo_hosts (host, private_project_id, first_seen_at, last_seen_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(host) DO UPDATE SET
		  last_seen_at = excluded.last_seen_at,
		  private_project_id = CASE
		    WHEN seo_hosts.private_project_id IS NOT NULL AND seo_hosts.private_project_id = excluded.private_project_id
		    THEN seo_hosts.private_project_id ELSE NULL END`, host, private, now, now); err != nil {
		return 0, fmt.Errorf("upsert host %q: %w", host, err)
	}
	var id int64
	if err := db.QueryRow(`SELECT id FROM seo_hosts WHERE host = ?`, host).Scan(&id); err != nil {
		return 0, fmt.Errorf("read host %q: %w", host, err)
	}
	return id, nil
}

// refreshTermLibraryMetrics copies the latest non-empty metric values into
// seo_terms so library search does not scan keyword_metrics.
func refreshTermLibraryMetrics(db sqlRunner, termIDs ...int64) error {
	for _, id := range termIDs {
		if id == 0 {
			continue
		}
		if _, err := db.Exec(`UPDATE seo_terms SET
			volume = (SELECT m.volume FROM keyword_metrics m WHERE m.term_id = seo_terms.id AND m.volume IS NOT NULL ORDER BY m.ts DESC, m.id DESC LIMIT 1),
			difficulty = (SELECT m.difficulty FROM keyword_metrics m WHERE m.term_id = seo_terms.id AND m.difficulty IS NOT NULL ORDER BY m.ts DESC, m.id DESC LIMIT 1),
			cpc_usd = (SELECT m.cpc_usd FROM keyword_metrics m WHERE m.term_id = seo_terms.id AND m.cpc_usd IS NOT NULL ORDER BY m.ts DESC, m.id DESC LIMIT 1),
			metrics_provider = (SELECT m.provider FROM keyword_metrics m WHERE m.term_id = seo_terms.id ORDER BY m.ts DESC, m.id DESC LIMIT 1),
			metrics_fetched_at = (SELECT MAX(m.ts) FROM keyword_metrics m WHERE m.term_id = seo_terms.id)
			WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

func refreshHostLibraryMetrics(db sqlRunner, hostID int64) error {
	_, err := db.Exec(`UPDATE seo_hosts SET
		authority_score = (SELECT m.authority_score FROM domain_metrics m WHERE m.host_id = seo_hosts.id AND m.authority_score IS NOT NULL ORDER BY m.ts DESC, m.id DESC LIMIT 1),
		organic_traffic = (SELECT m.organic_traffic FROM domain_metrics m WHERE m.host_id = seo_hosts.id AND m.organic_traffic IS NOT NULL ORDER BY m.ts DESC, m.id DESC LIMIT 1),
		organic_keywords = (SELECT m.organic_keywords FROM domain_metrics m WHERE m.host_id = seo_hosts.id AND m.organic_keywords IS NOT NULL ORDER BY m.ts DESC, m.id DESC LIMIT 1),
		backlinks_count = (SELECT m.backlinks_count FROM domain_metrics m WHERE m.host_id = seo_hosts.id AND m.backlinks_count IS NOT NULL ORDER BY m.ts DESC, m.id DESC LIMIT 1),
		referring_domains_count = (SELECT m.referring_domains_count FROM domain_metrics m WHERE m.host_id = seo_hosts.id AND m.referring_domains_count IS NOT NULL ORDER BY m.ts DESC, m.id DESC LIMIT 1),
		metrics_provider = (SELECT m.provider FROM domain_metrics m WHERE m.host_id = seo_hosts.id ORDER BY m.ts DESC, m.id DESC LIMIT 1),
		metrics_fetched_at = (SELECT MAX(m.ts) FROM domain_metrics m WHERE m.host_id = seo_hosts.id)
		WHERE id = ?`, hostID)
	return err
}

// ─── Project side effects of shared data ─────────────────────────

// applyRankedKeywordsToProject adds the host's latest ranked keywords to the
// project's keyword list. It runs after fresh fetches and cache hits alike, so
// a project's list does not depend on which project fetched first.
func applyRankedKeywordsToProject(db sqlRunner, pid string, hostID, locationID int64, provider string) (int, error) {
	res, err := db.Exec(`INSERT OR IGNORE INTO keywords
		(project_id, search_engine, text, location_id, country_iso, language_iso, term_id)
		SELECT ?, t.search_engine, t.text, t.location_id, t.country_iso, t.language_iso, t.id
		  FROM rankings r
		  JOIN seo_terms t ON t.id = r.term_id
		 WHERE r.host_id = ? AND r.location_id = ? AND r.provider = ? AND r.device = 'desktop'
		   AND r.observed_date = (
		       SELECT MAX(o.observed_date) FROM ranking_observations o
		        WHERE o.host_id = ? AND o.location_id = ? AND o.provider = ? AND o.device = 'desktop')
		 GROUP BY t.id`,
		pid, hostID, locationID, provider, hostID, locationID, provider)
	if err != nil {
		return 0, fmt.Errorf("add ranked keywords to project: %w", err)
	}
	n, _ := res.RowsAffected()
	// A term now followed by a second project is no longer one project's
	// private research: the same rule upsertTerm applies.
	if _, err := db.Exec(`UPDATE seo_terms SET private_project_id = NULL
		 WHERE private_project_id IS NOT NULL AND private_project_id <> ?
		   AND id IN (SELECT term_id FROM keywords WHERE project_id = ? AND term_id IS NOT NULL)`, pid, pid); err != nil {
		return int(n), fmt.Errorf("publish shared ranked keywords: %w", err)
	}
	return int(n), nil
}

func recordProjectSearch(db sqlRunner, pid string, termID int64) {
	if termID == 0 {
		return
	}
	now := time.Now().Unix()
	_, _ = db.Exec(`INSERT INTO project_searches (project_id, term_id, first_at, last_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(project_id, term_id) DO UPDATE SET last_at = excluded.last_at`, pid, termID, now, now)
}

// applySERPToProject makes a shared snapshot visible to the project and adds
// its results as project entities, as v0.7 did when it stored the snapshot.
func applySERPToProject(db *sql.DB, pid string, snapshotID int64) error {
	var termID sql.NullInt64
	var engine string
	var locationID sql.NullInt64
	if err := db.QueryRow(`SELECT term_id, search_engine, location_id FROM search_serp_snapshots WHERE id = ?`, snapshotID).
		Scan(&termID, &engine, &locationID); err != nil {
		return err
	}
	recordProjectSearch(db, pid, termID.Int64)
	rows, err := db.Query(`SELECT entity_type, identifier, title, url, raw_json FROM search_serp_results
		WHERE snapshot_id = ? AND entity_type <> '' AND identifier <> '' ORDER BY rank`, snapshotID)
	if err != nil {
		return err
	}
	type entityRow struct{ etype, ident, title, url, raw string }
	entities := []entityRow{}
	for rows.Next() {
		var e entityRow
		if err := rows.Scan(&e.etype, &e.ident, &e.title, &e.url, &e.raw); err != nil {
			rows.Close()
			return err
		}
		entities = append(entities, e)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	var loc any
	if locationID.Valid {
		loc = locationID.Int64
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, e := range entities {
		if _, err := upsertSearchEntity(tx, pid, engine, e.etype, e.ident, e.title, e.url, loc, e.raw); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// projectVisibleTermsSQL lists the terms whose shared SERPs a project sees:
// the keywords it follows and the searches it ran.
const projectVisibleTermsSQL = `SELECT term_id FROM keywords WHERE project_id = ? AND term_id IS NOT NULL
	UNION SELECT term_id FROM project_searches WHERE project_id = ?`

// snapshotRankingsForProject reads a shared snapshot with the project's own
// keyword and entity ids.
func snapshotRankingsForProject(db *sql.DB, pid string, snapshotID int64) ([]SearchRanking, error) {
	rows, err := db.Query(`SELECT r.id, r.snapshot_id, e.id, s.search_engine, k.id, s.keyword_text,
		       s.location_id, s.provider, s.ts, r.rank, r.result_type, r.title, r.url,
		       r.identifier, r.channel_identifier, r.channel_title, r.snippet, r.published_at
		  FROM search_serp_results r
		  JOIN search_serp_snapshots s ON s.id = r.snapshot_id
		  LEFT JOIN keywords k ON k.project_id = ? AND k.term_id = s.term_id
		  LEFT JOIN search_entities e ON e.project_id = ? AND e.search_engine = s.search_engine
		       AND e.entity_type = r.entity_type AND e.identifier = r.identifier AND r.entity_type <> ''
		 WHERE r.snapshot_id = ?
		 ORDER BY r.rank ASC, r.id ASC`, pid, pid, snapshotID)
	if err != nil {
		return nil, err
	}
	return scanSearchRankings(rows)
}

func latestSnapshotForTerm(db sqlRunner, termID int64, provider, device string, depth int) (int64, bool) {
	var id int64
	err := db.QueryRow(`SELECT id FROM search_serp_snapshots
		WHERE term_id = ? AND provider = ? AND device = ? AND depth >= ?
		ORDER BY ts DESC, id DESC LIMIT 1`, termID, provider, device, depth).Scan(&id)
	if err != nil {
		// Snapshots store how many results they kept; a shallow SERP can hold
		// fewer rows than the requested depth, so fall back to the newest.
		err = db.QueryRow(`SELECT id FROM search_serp_snapshots
			WHERE term_id = ? AND provider = ? AND device = ?
			ORDER BY ts DESC, id DESC LIMIT 1`, termID, provider, device).Scan(&id)
	}
	return id, err == nil
}

// ─── Library ─────────────────────────────────────────────────────

type libraryTerm struct {
	TermID           int64    `json:"term_id"`
	Keyword          string   `json:"keyword"`
	SearchEngine     string   `json:"search_engine"`
	LocationID       int64    `json:"location_id"`
	CountryISO       string   `json:"country_iso"`
	LanguageISO      string   `json:"language_iso"`
	Volume           *int64   `json:"volume,omitempty"`
	Difficulty       *int64   `json:"difficulty,omitempty"`
	CPCUSD           *float64 `json:"cpc_usd,omitempty"`
	MetricsProvider  string   `json:"metrics_provider,omitempty"`
	MetricsFetchedAt *int64   `json:"metrics_fetched_at,omitempty"`
	Source           string   `json:"source"`
	InProject        bool     `json:"in_project"`
	KeywordID        *int64   `json:"keyword_id,omitempty"`
	LastSeenAt       int64    `json:"last_seen_at"`
}

type librarySearchResult struct {
	Items  []libraryTerm `json:"items"`
	Total  int64         `json:"total"`
	Limit  int           `json:"limit"`
	Offset int           `json:"offset"`
}

func searchKeywordLibrary(db *sql.DB, pid string, args map[string]any) (*librarySearchResult, error) {
	where := []string{"(t.private_project_id IS NULL OR t.private_project_id = ?)"}
	qargs := []any{pid}
	if raw := strings.TrimSpace(strArg(args, "search_engine", "")); raw != "" {
		engine, err := normalizeSearchEngine(raw)
		if err != nil {
			return nil, err
		}
		where = append(where, "t.search_engine = ?")
		qargs = append(qargs, engine)
	}
	if id := toInt64(args["location_id"]); id != 0 {
		where = append(where, "t.location_id = ?")
		qargs = append(qargs, id)
	}
	if country := strings.ToUpper(strings.TrimSpace(strArg(args, "country_iso", ""))); country != "" {
		where = append(where, "t.country_iso = ?")
		qargs = append(qargs, country)
	}
	if lang := strings.ToLower(strings.TrimSpace(strArg(args, "language_code", strArg(args, "language_iso", "")))); lang != "" {
		where = append(where, "t.language_iso = ?")
		qargs = append(qargs, lang)
	}
	if q := strings.TrimSpace(strArg(args, "query", strArg(args, "q", ""))); q != "" {
		where = append(where, `t.text LIKE ? ESCAPE '\'`)
		qargs = append(qargs, backlinkSearchPattern(q))
	}
	if _, ok := args["min_volume"]; ok {
		where = append(where, "t.volume >= ?")
		qargs = append(qargs, toInt64(args["min_volume"]))
	}
	if _, ok := args["max_difficulty"]; ok {
		where = append(where, "t.difficulty <= ?")
		qargs = append(qargs, toInt64(args["max_difficulty"]))
	}
	if boolArg(args, "has_metrics", false) {
		where = append(where, "t.metrics_fetched_at IS NOT NULL")
	}
	if boolArg(args, "not_in_project", false) {
		where = append(where, "k.id IS NULL")
	}
	order := "t.volume IS NULL, t.volume DESC, t.text"
	switch strings.ToLower(strings.TrimSpace(strArg(args, "sort", ""))) {
	case "difficulty":
		order = "t.difficulty IS NULL, t.difficulty ASC, t.volume DESC, t.text"
	case "cpc":
		order = "t.cpc_usd IS NULL, t.cpc_usd DESC, t.text"
	case "last_seen":
		order = "t.last_seen_at DESC, t.text"
	case "keyword", "text":
		order = "t.text"
	}
	limit := int(toInt64(args["limit"]))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	offset := int(toInt64(args["offset"]))
	if offset < 0 {
		offset = 0
	}
	from := ` FROM seo_terms t LEFT JOIN keywords k ON k.project_id = ? AND k.term_id = t.id WHERE ` + strings.Join(where, " AND ")
	fromArgs := append([]any{pid}, qargs...)
	var total int64
	if err := db.QueryRow(`SELECT COUNT(*)`+from, fromArgs...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT t.id, t.text, t.search_engine, t.location_id, t.country_iso, t.language_iso,
		t.volume, t.difficulty, t.cpc_usd, COALESCE(t.metrics_provider, ''), t.metrics_fetched_at,
		t.source, k.id, t.last_seen_at`+from+` ORDER BY `+order+` LIMIT ? OFFSET ?`,
		append(fromArgs, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &librarySearchResult{Items: []libraryTerm{}, Total: total, Limit: limit, Offset: offset}
	for rows.Next() {
		var item libraryTerm
		var volume, difficulty, fetchedAt, keywordID sql.NullInt64
		var cpc sql.NullFloat64
		if err := rows.Scan(&item.TermID, &item.Keyword, &item.SearchEngine, &item.LocationID,
			&item.CountryISO, &item.LanguageISO, &volume, &difficulty, &cpc, &item.MetricsProvider,
			&fetchedAt, &item.Source, &keywordID, &item.LastSeenAt); err != nil {
			return nil, err
		}
		if volume.Valid {
			item.Volume = &volume.Int64
		}
		if difficulty.Valid {
			item.Difficulty = &difficulty.Int64
		}
		if cpc.Valid {
			item.CPCUSD = &cpc.Float64
		}
		if fetchedAt.Valid {
			item.MetricsFetchedAt = &fetchedAt.Int64
		}
		if keywordID.Valid {
			item.InProject = true
			item.KeywordID = &keywordID.Int64
		}
		out.Items = append(out.Items, item)
	}
	return out, rows.Err()
}

// addKeywordsFromLibrary follows library terms in the project. No provider
// call: the metrics are already stored.
func addKeywordsFromLibrary(db *sql.DB, pid string, termIDs []int64) ([]Keyword, error) {
	termIDs = uniquePositiveInt64s(termIDs)
	if len(termIDs) == 0 {
		return nil, errors.New("term_ids required")
	}
	if len(termIDs) > 1000 {
		return nil, errors.New("term_ids supports at most 1000 ids per call")
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	ids := make([]int64, 0, len(termIDs))
	for _, termID := range termIDs {
		var engine, text, country, lang string
		var locationID int64
		err := tx.QueryRow(`SELECT search_engine, text, location_id, country_iso, language_iso FROM seo_terms
			WHERE id = ? AND (private_project_id IS NULL OR private_project_id = ?)`, termID, pid).
			Scan(&engine, &text, &locationID, &country, &lang)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("library keyword %d not found", termID)
		}
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO keywords
			(project_id, search_engine, text, location_id, country_iso, language_iso, term_id)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, pid, engine, text, locationID, country, lang, termID); err != nil {
			return nil, err
		}
		var id int64
		if err := tx.QueryRow(`SELECT id FROM keywords WHERE project_id = ? AND term_id = ?`, pid, termID).Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	out := make([]Keyword, 0, len(ids))
	for _, id := range ids {
		k, err := getKeyword(db, pid, id)
		if err != nil {
			return nil, err
		}
		out = append(out, *k)
	}
	return out, nil
}

type libraryHost struct {
	HostID                int64  `json:"host_id"`
	Host                  string `json:"host"`
	AuthorityScore        *int64 `json:"authority_score,omitempty"`
	OrganicTraffic        *int64 `json:"organic_traffic,omitempty"`
	OrganicKeywords       *int64 `json:"organic_keywords,omitempty"`
	BacklinksCount        *int64 `json:"backlinks_count,omitempty"`
	ReferringDomainsCount *int64 `json:"referring_domains_count,omitempty"`
	MetricsProvider       string `json:"metrics_provider,omitempty"`
	MetricsFetchedAt      *int64 `json:"metrics_fetched_at,omitempty"`
	InProject             bool   `json:"in_project"`
	DomainID              *int64 `json:"domain_id,omitempty"`
	LastSeenAt            int64  `json:"last_seen_at"`
}

func searchDomainLibrary(db *sql.DB, pid string, args map[string]any) (map[string]any, error) {
	where := []string{"(h.private_project_id IS NULL OR h.private_project_id = ?)"}
	qargs := []any{pid}
	if q := strings.TrimSpace(strArg(args, "query", strArg(args, "q", ""))); q != "" {
		where = append(where, `h.host LIKE ? ESCAPE '\'`)
		qargs = append(qargs, backlinkSearchPattern(q))
	}
	if boolArg(args, "has_metrics", false) {
		where = append(where, "h.metrics_fetched_at IS NOT NULL")
	}
	if boolArg(args, "not_in_project", false) {
		where = append(where, "d.id IS NULL")
	}
	order := "h.organic_traffic IS NULL, h.organic_traffic DESC, h.host"
	switch strings.ToLower(strings.TrimSpace(strArg(args, "sort", ""))) {
	case "authority":
		order = "h.authority_score IS NULL, h.authority_score DESC, h.host"
	case "keywords":
		order = "h.organic_keywords IS NULL, h.organic_keywords DESC, h.host"
	case "last_seen":
		order = "h.last_seen_at DESC, h.host"
	case "host":
		order = "h.host"
	}
	limit := int(toInt64(args["limit"]))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	offset := int(toInt64(args["offset"]))
	if offset < 0 {
		offset = 0
	}
	from := ` FROM seo_hosts h LEFT JOIN domains d ON d.project_id = ? AND d.host_id = h.id WHERE ` + strings.Join(where, " AND ")
	fromArgs := append([]any{pid}, qargs...)
	var total int64
	if err := db.QueryRow(`SELECT COUNT(*)`+from, fromArgs...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT h.id, h.host, h.authority_score, h.organic_traffic, h.organic_keywords,
		h.backlinks_count, h.referring_domains_count, COALESCE(h.metrics_provider, ''), h.metrics_fetched_at,
		d.id, h.last_seen_at`+from+` ORDER BY `+order+` LIMIT ? OFFSET ?`, append(fromArgs, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []libraryHost{}
	for rows.Next() {
		var item libraryHost
		var authority, traffic, keywords, backlinks, referring, fetchedAt, domainID sql.NullInt64
		if err := rows.Scan(&item.HostID, &item.Host, &authority, &traffic, &keywords, &backlinks,
			&referring, &item.MetricsProvider, &fetchedAt, &domainID, &item.LastSeenAt); err != nil {
			return nil, err
		}
		item.AuthorityScore = nullInt64Ptr(authority)
		item.OrganicTraffic = nullInt64Ptr(traffic)
		item.OrganicKeywords = nullInt64Ptr(keywords)
		item.BacklinksCount = nullInt64Ptr(backlinks)
		item.ReferringDomainsCount = nullInt64Ptr(referring)
		item.MetricsFetchedAt = nullInt64Ptr(fetchedAt)
		if domainID.Valid {
			item.InProject = true
			item.DomainID = &domainID.Int64
		}
		items = append(items, item)
	}
	return map[string]any{"items": items, "total": total, "limit": limit, "offset": offset}, rows.Err()
}

func nullInt64Ptr(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	value := v.Int64
	return &value
}

// ─── Keyword ideas cache ─────────────────────────────────────────

func keywordIdeaSeedsKey(seeds []string, limit int) string {
	sorted := append([]string(nil), seeds...)
	sort.Strings(sorted)
	return strings.Join(sorted, "\x1f") + "\x1e" + strconv.Itoa(limit)
}

// ─── Cleanup ─────────────────────────────────────────────────────

// cleanupSharedData removes shared rows nothing uses any more. Keyword
// metrics are kept even when no project follows the keyword: that is the
// library. Only bare keyword text (never measured, never followed, not seen
// for 180 days) is dropped, and unfollowed hosts lose their backlink and
// ranking detail after 90 days while keeping their latest metrics.
func cleanupSharedData(db *sql.DB, now time.Time) error {
	termCutoff := now.Add(-180 * 24 * time.Hour).Unix()
	if _, err := db.Exec(`DELETE FROM seo_terms
		WHERE last_seen_at < ? AND metrics_fetched_at IS NULL
		  AND id NOT IN (SELECT term_id FROM keywords WHERE term_id IS NOT NULL)
		  AND id NOT IN (SELECT term_id FROM serp_refresh_jobs)
		  AND id NOT IN (SELECT term_id FROM keyword_metrics)
		  AND id NOT IN (SELECT term_id FROM rankings)`, termCutoff); err != nil {
		return err
	}
	hostCutoff := now.Add(-90 * 24 * time.Hour).Unix()
	stale := `SELECT id FROM seo_hosts WHERE last_seen_at < ? AND id NOT IN (SELECT host_id FROM domains WHERE host_id IS NOT NULL)`
	if _, err := db.Exec(`DELETE FROM backlinks WHERE host_id IN (`+stale+`)`, hostCutoff); err != nil {
		return err
	}
	if _, err := db.Exec(`DELETE FROM rankings WHERE host_id IN (`+stale+`)`, hostCutoff); err != nil {
		return err
	}
	_, _ = db.Exec(`DELETE FROM seo_fetches WHERE completed_at IS NOT NULL AND completed_at < ?`, now.Add(-400*24*time.Hour).Unix())
	_, _ = db.Exec(`UPDATE seo_fetches SET status = 'failed', completed_at = ?, last_error = 'abandoned fetch'
		WHERE status = 'running' AND started_at < ?`, now.Unix(), now.Add(-sharedFetchStaleAfter).Unix())
	return nil
}

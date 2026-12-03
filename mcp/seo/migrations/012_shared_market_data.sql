-- seo v0.8.0 -- shared market data, per-project tracking, keyword library.
--
-- Provider data (keyword metrics, volume history, domain metrics, pages,
-- backlinks, ranked keywords, SERP snapshots) used to hang off per-project
-- keywords/domains rows, so two projects following the same keyword or host
-- paid for and stored the same data twice. From here on it is keyed by shared
-- identities: seo_terms (keyword text + provider location) and seo_hosts.
-- Project tables (domains, keywords, search_entities, trackers, settings) keep
-- their ids and point at those identities.
--
-- Table rebuilds need foreign keys off; the app-sdk migration runner turns
-- them off for this file, runs it in one transaction and checks
-- PRAGMA foreign_key_check before committing.
PRAGMA foreign_keys=OFF;

-- ─── Shared identities ────────────────────────────────────────────

CREATE TABLE seo_terms (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    search_engine       TEXT    NOT NULL DEFAULT 'google',
    text                TEXT    NOT NULL,
    location_id         INTEGER NOT NULL REFERENCES seo_locations(id),
    country_iso         TEXT    NOT NULL DEFAULT '',
    language_iso        TEXT    NOT NULL DEFAULT '',
    source              TEXT    NOT NULL DEFAULT 'manual'
                                CHECK (source IN ('manual', 'ideas', 'ranked', 'serp', 'library')),
    -- Set while only one project that opted out of the library knows the term.
    private_project_id  TEXT,
    first_seen_at       INTEGER NOT NULL,
    last_seen_at        INTEGER NOT NULL,
    -- Latest known metrics, denormalised for library search.
    volume              INTEGER,
    difficulty          INTEGER,
    cpc_usd             REAL,
    metrics_provider    TEXT,
    metrics_fetched_at  INTEGER,
    UNIQUE(text, location_id)
);

CREATE INDEX idx_seo_terms_library ON seo_terms(search_engine, location_id, volume DESC);
CREATE INDEX idx_seo_terms_country ON seo_terms(search_engine, country_iso, language_iso, volume DESC);
CREATE INDEX idx_seo_terms_private ON seo_terms(private_project_id);

CREATE TABLE seo_hosts (
    id                       INTEGER PRIMARY KEY AUTOINCREMENT,
    host                     TEXT    NOT NULL UNIQUE,
    private_project_id       TEXT,
    first_seen_at            INTEGER NOT NULL,
    last_seen_at             INTEGER NOT NULL,
    authority_score          INTEGER,
    organic_traffic          INTEGER,
    organic_keywords         INTEGER,
    backlinks_count          INTEGER,
    referring_domains_count  INTEGER,
    metrics_provider         TEXT,
    metrics_fetched_at       INTEGER
);

CREATE INDEX idx_seo_hosts_private ON seo_hosts(private_project_id);

INSERT INTO seo_terms
    (search_engine, text, location_id, country_iso, language_iso, source, first_seen_at, last_seen_at)
SELECT COALESCE(NULLIF(l.search_engine, ''), NULLIF(k.search_engine, ''), 'google'),
       k.text, k.location_id, MAX(k.country_iso), MAX(k.language_iso), 'manual',
       CAST(strftime('%s', MIN(k.created_at)) AS INTEGER),
       CAST(strftime('%s', MAX(k.created_at)) AS INTEGER)
  FROM keywords k
  LEFT JOIN seo_locations l ON l.id = k.location_id
 GROUP BY k.text, k.location_id;

INSERT OR IGNORE INTO seo_terms
    (search_engine, text, location_id, country_iso, language_iso, source, first_seen_at, last_seen_at)
SELECT s.search_engine, lower(trim(s.keyword_text)), s.location_id,
       COALESCE(upper(l.country_iso), ''), lower(COALESCE(l.language_code, '')), 'serp',
       MIN(s.ts), MAX(s.ts)
  FROM search_serp_snapshots s
  JOIN seo_locations l ON l.id = s.location_id
 WHERE trim(s.keyword_text) <> ''
 GROUP BY lower(trim(s.keyword_text)), s.location_id;

INSERT INTO seo_hosts (host, first_seen_at, last_seen_at)
SELECT host, CAST(strftime('%s', MIN(created_at)) AS INTEGER), CAST(strftime('%s', MAX(created_at)) AS INTEGER)
  FROM domains
 GROUP BY host;

ALTER TABLE keywords ADD COLUMN term_id INTEGER REFERENCES seo_terms(id);
UPDATE keywords
   SET term_id = (SELECT t.id FROM seo_terms t WHERE t.text = keywords.text AND t.location_id = keywords.location_id);
CREATE UNIQUE INDEX idx_keywords_project_term ON keywords(project_id, term_id);
CREATE INDEX idx_keywords_term ON keywords(term_id);

ALTER TABLE domains ADD COLUMN host_id INTEGER REFERENCES seo_hosts(id);
UPDATE domains SET host_id = (SELECT h.id FROM seo_hosts h WHERE h.host = domains.host);
CREATE UNIQUE INDEX idx_domains_project_host ON domains(project_id, host_id);
CREATE INDEX idx_domains_host ON domains(host_id);

-- ─── Keyword metrics and volume history (shared, by term) ─────────

CREATE TABLE keyword_metrics_new (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    term_id            INTEGER NOT NULL REFERENCES seo_terms(id) ON DELETE CASCADE,
    location_id        INTEGER NOT NULL REFERENCES seo_locations(id),
    provider           TEXT    NOT NULL,
    ts                 INTEGER NOT NULL,
    volume             INTEGER,
    difficulty         INTEGER,
    cpc_usd            REAL,
    clicks             INTEGER,
    organic_ctr        REAL,
    intent_json        TEXT    NOT NULL DEFAULT '[]',
    serp_features_json TEXT    NOT NULL DEFAULT '[]',
    raw_json           TEXT    NOT NULL DEFAULT '{}'
);

INSERT INTO keyword_metrics_new
    (id, term_id, location_id, provider, ts, volume, difficulty, cpc_usd, clicks,
     organic_ctr, intent_json, serp_features_json, raw_json)
SELECT m.id, k.term_id, m.location_id, m.provider, m.ts, m.volume, m.difficulty, m.cpc_usd,
       m.clicks, m.organic_ctr, m.intent_json, m.serp_features_json, m.raw_json
  FROM keyword_metrics m
  JOIN keywords k ON k.id = m.keyword_id
 WHERE m.id IN (
       SELECT MAX(m2.id)
         FROM keyword_metrics m2
         JOIN keywords k2 ON k2.id = m2.keyword_id
        GROUP BY k2.term_id, m2.provider, m2.location_id, m2.ts
 );

UPDATE keyword_metric_job_items
   SET metric_snapshot_id = NULL
 WHERE metric_snapshot_id IS NOT NULL
   AND metric_snapshot_id NOT IN (SELECT id FROM keyword_metrics_new);

DROP TABLE keyword_metrics;
ALTER TABLE keyword_metrics_new RENAME TO keyword_metrics;
CREATE INDEX idx_keyword_metrics_lookup ON keyword_metrics(term_id, provider, location_id, ts DESC);

CREATE TABLE keyword_volume_history_new (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    term_id     INTEGER NOT NULL REFERENCES seo_terms(id) ON DELETE CASCADE,
    location_id INTEGER NOT NULL REFERENCES seo_locations(id),
    provider    TEXT    NOT NULL,
    year        INTEGER NOT NULL,
    month       INTEGER NOT NULL CHECK(month BETWEEN 1 AND 12),
    volume      INTEGER NOT NULL,
    UNIQUE(term_id, location_id, provider, year, month)
);

INSERT INTO keyword_volume_history_new (id, term_id, location_id, provider, year, month, volume)
SELECT h.id, k.term_id, h.location_id, h.provider, h.year, h.month, h.volume
  FROM keyword_volume_history h
  JOIN keywords k ON k.id = h.keyword_id
 WHERE h.id IN (
       SELECT MAX(h2.id)
         FROM keyword_volume_history h2
         JOIN keywords k2 ON k2.id = h2.keyword_id
        GROUP BY k2.term_id, h2.location_id, h2.provider, h2.year, h2.month
 );

DROP TABLE keyword_volume_history;
ALTER TABLE keyword_volume_history_new RENAME TO keyword_volume_history;
CREATE INDEX idx_keyword_volume_history_lookup
    ON keyword_volume_history(term_id, location_id, year DESC, month DESC);

-- ─── Domain metrics, pages, backlinks (shared, by host) ───────────

CREATE TABLE domain_metrics_new (
    id                       INTEGER PRIMARY KEY AUTOINCREMENT,
    host_id                  INTEGER NOT NULL REFERENCES seo_hosts(id) ON DELETE CASCADE,
    location_id              INTEGER NOT NULL REFERENCES seo_locations(id),
    provider                 TEXT    NOT NULL,
    ts                       INTEGER NOT NULL,
    country_iso              TEXT,
    authority_score          INTEGER,
    spam_score               REAL,
    organic_traffic          INTEGER,
    organic_keywords         INTEGER,
    paid_traffic             INTEGER,
    paid_keywords            INTEGER,
    backlinks_count          INTEGER,
    referring_domains_count  INTEGER,
    raw_json                 TEXT    NOT NULL DEFAULT '{}'
);

INSERT INTO domain_metrics_new
    (id, host_id, location_id, provider, ts, country_iso, authority_score, spam_score,
     organic_traffic, organic_keywords, paid_traffic, paid_keywords, backlinks_count,
     referring_domains_count, raw_json)
SELECT m.id, d.host_id, m.location_id, m.provider, m.ts, m.country_iso, m.authority_score,
       m.spam_score, m.organic_traffic, m.organic_keywords, m.paid_traffic, m.paid_keywords,
       m.backlinks_count, m.referring_domains_count, m.raw_json
  FROM domain_metrics m
  JOIN domains d ON d.id = m.domain_id
 WHERE m.id IN (
       SELECT MAX(m2.id)
         FROM domain_metrics m2
         JOIN domains d2 ON d2.id = m2.domain_id
        GROUP BY d2.host_id, m2.provider, m2.location_id, m2.ts
 );

DROP TABLE domain_metrics;
ALTER TABLE domain_metrics_new RENAME TO domain_metrics;
CREATE INDEX idx_domain_metrics_lookup ON domain_metrics(host_id, provider, location_id, ts DESC);

CREATE TEMP TABLE page_map AS
SELECT p.id AS old_id,
       d.host_id,
       p.path,
       MAX(p.id) OVER (PARTITION BY d.host_id, p.path) AS new_id
  FROM pages p
  JOIN domains d ON d.id = p.domain_id;

CREATE TABLE pages_new (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    host_id     INTEGER NOT NULL REFERENCES seo_hosts(id) ON DELETE CASCADE,
    path        TEXT    NOT NULL,
    label       TEXT    NOT NULL DEFAULT '',
    created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(host_id, path)
);

INSERT INTO pages_new (id, host_id, path, label, created_at)
SELECT pm.new_id, pm.host_id, pm.path,
       COALESCE((SELECT p2.label FROM pages p2 JOIN page_map m2 ON m2.old_id = p2.id
                  WHERE m2.new_id = pm.new_id AND p2.label <> '' ORDER BY p2.id DESC LIMIT 1), ''),
       (SELECT MIN(p3.created_at) FROM pages p3 JOIN page_map m3 ON m3.old_id = p3.id WHERE m3.new_id = pm.new_id)
  FROM page_map pm
 WHERE pm.old_id = pm.new_id;

CREATE TABLE page_metrics_new (
    id                       INTEGER PRIMARY KEY AUTOINCREMENT,
    page_id                  INTEGER NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
    location_id              INTEGER NOT NULL REFERENCES seo_locations(id),
    provider                 TEXT    NOT NULL,
    ts                       INTEGER NOT NULL,
    country_iso              TEXT,
    authority_score          INTEGER,
    organic_traffic          INTEGER,
    organic_keywords         INTEGER,
    backlinks_count          INTEGER,
    referring_domains_count  INTEGER,
    raw_json                 TEXT    NOT NULL DEFAULT '{}'
);

INSERT INTO page_metrics_new
    (id, page_id, location_id, provider, ts, country_iso, authority_score, organic_traffic,
     organic_keywords, backlinks_count, referring_domains_count, raw_json)
SELECT m.id, pm.new_id, m.location_id, m.provider, m.ts, m.country_iso, m.authority_score,
       m.organic_traffic, m.organic_keywords, m.backlinks_count, m.referring_domains_count, m.raw_json
  FROM page_metrics m
  JOIN page_map pm ON pm.old_id = m.page_id;

DROP TABLE page_metrics;
DROP TABLE pages;
ALTER TABLE pages_new RENAME TO pages;
ALTER TABLE page_metrics_new RENAME TO page_metrics;
CREATE INDEX idx_pages_host ON pages(host_id);
CREATE INDEX idx_page_metrics_lookup ON page_metrics(page_id, provider, location_id, ts DESC);
DROP TABLE page_map;

CREATE TABLE backlinks_new (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    host_id           INTEGER NOT NULL REFERENCES seo_hosts(id) ON DELETE CASCADE,
    provider          TEXT    NOT NULL,
    source_url        TEXT    NOT NULL,
    dest_url          TEXT    NOT NULL,
    anchor            TEXT    NOT NULL DEFAULT '',
    is_dofollow       INTEGER,
    is_nofollow       INTEGER,
    is_ugc            INTEGER,
    is_sponsored      INTEGER,
    source_authority  INTEGER,
    first_seen        INTEGER,
    last_seen         INTEGER,
    is_lost           INTEGER NOT NULL DEFAULT 0,
    raw_json          TEXT    NOT NULL DEFAULT '{}',
    UNIQUE(host_id, provider, source_url, dest_url, anchor)
);

INSERT INTO backlinks_new
    (id, host_id, provider, source_url, dest_url, anchor, is_dofollow, is_nofollow, is_ugc,
     is_sponsored, source_authority, first_seen, last_seen, is_lost, raw_json)
SELECT id, host_id, provider, source_url, dest_url, anchor, is_dofollow, is_nofollow, is_ugc,
       is_sponsored, source_authority, earliest_first_seen, last_seen, is_lost, raw_json
  FROM (
       SELECT b.*, d.host_id,
              MIN(b.first_seen) OVER w AS earliest_first_seen,
              ROW_NUMBER() OVER (PARTITION BY d.host_id, b.provider, b.source_url, b.dest_url, b.anchor
                                 ORDER BY COALESCE(b.last_seen, 0) DESC, b.id DESC) AS rn
         FROM backlinks b
         JOIN domains d ON d.id = b.domain_id
       WINDOW w AS (PARTITION BY d.host_id, b.provider, b.source_url, b.dest_url, b.anchor)
  )
 WHERE rn = 1;

DROP TABLE backlinks;
ALTER TABLE backlinks_new RENAME TO backlinks;
CREATE INDEX idx_backlinks_host_lastseen ON backlinks(host_id, last_seen DESC);
CREATE INDEX idx_backlinks_host_lost ON backlinks(host_id, is_lost);
CREATE INDEX idx_backlinks_summary
    ON backlinks(host_id, provider, first_seen / 86400, last_seen / 86400,
                 is_lost, first_seen, last_seen);

-- ─── Ranked keywords per host (shared) ───────────────────────────

DROP TRIGGER IF EXISTS trg_rankings_daily_upsert;
DROP TRIGGER IF EXISTS trg_rankings_current_upsert;

CREATE TABLE rankings_new (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    host_id             INTEGER NOT NULL REFERENCES seo_hosts(id) ON DELETE CASCADE,
    term_id             INTEGER NOT NULL REFERENCES seo_terms(id) ON DELETE CASCADE,
    location_id         INTEGER NOT NULL REFERENCES seo_locations(id),
    provider            TEXT    NOT NULL,
    ts                  INTEGER NOT NULL,
    observed_date       TEXT,
    rank                INTEGER,
    rank_url            TEXT    NOT NULL DEFAULT '',
    device              TEXT    NOT NULL DEFAULT 'desktop'
                        CHECK(device IN ('desktop','mobile')),
    serp_features_json  TEXT    NOT NULL DEFAULT '[]'
);

INSERT INTO rankings_new
    (id, host_id, term_id, location_id, provider, ts, observed_date, rank, rank_url, device, serp_features_json)
SELECT id, host_id, term_id, location_id, provider, ts, observed_date, rank, rank_url, device, serp_features_json
  FROM (
       SELECT r.*, d.host_id, k.term_id,
              ROW_NUMBER() OVER (PARTITION BY d.host_id, k.term_id, r.location_id, r.provider,
                                              r.rank_url, r.device, r.observed_date
                                 ORDER BY r.ts DESC, r.id DESC) AS rn
         FROM rankings r
         JOIN domains d ON d.id = r.domain_id
         JOIN keywords k ON k.id = r.keyword_id
  )
 WHERE rn = 1;

DROP TABLE rankings;
ALTER TABLE rankings_new RENAME TO rankings;
CREATE UNIQUE INDEX idx_rankings_daily_unique
    ON rankings(host_id, term_id, location_id, provider, rank_url, device, observed_date);
CREATE INDEX idx_rankings_host_term_ts ON rankings(host_id, term_id, location_id, ts DESC);
CREATE INDEX idx_rankings_term_ts ON rankings(term_id, location_id, ts DESC);
CREATE INDEX idx_rankings_observed_date ON rankings(observed_date DESC);
CREATE INDEX idx_rankings_current_observation
    ON rankings(host_id, location_id, provider, device, observed_date DESC, rank);

CREATE TABLE ranking_observations_new (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    host_id       INTEGER NOT NULL REFERENCES seo_hosts(id) ON DELETE CASCADE,
    location_id   INTEGER NOT NULL REFERENCES seo_locations(id),
    provider      TEXT    NOT NULL,
    device        TEXT    NOT NULL DEFAULT 'desktop',
    ts            INTEGER NOT NULL,
    observed_date TEXT    NOT NULL,
    result_count  INTEGER NOT NULL DEFAULT 0,
    UNIQUE(host_id, location_id, provider, device, observed_date)
);

INSERT INTO ranking_observations_new
    (id, host_id, location_id, provider, device, ts, observed_date, result_count)
SELECT id, host_id, location_id, provider, device, ts, observed_date, result_count
  FROM (
       SELECT o.*, d.host_id,
              ROW_NUMBER() OVER (PARTITION BY d.host_id, o.location_id, o.provider, o.device, o.observed_date
                                 ORDER BY o.ts DESC, o.id DESC) AS rn
         FROM ranking_observations o
         JOIN domains d ON d.id = o.domain_id
  )
 WHERE rn = 1;

DROP TABLE ranking_observations;
ALTER TABLE ranking_observations_new RENAME TO ranking_observations;
CREATE INDEX idx_ranking_observations_latest
    ON ranking_observations(host_id, location_id, provider, device, observed_date DESC);

-- ─── SERP snapshots and results (shared, by term) ─────────────────

CREATE TABLE search_serp_snapshots_new (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    term_id       INTEGER REFERENCES seo_terms(id) ON DELETE CASCADE,
    search_engine TEXT    NOT NULL DEFAULT 'google',
    keyword_text  TEXT    NOT NULL,
    location_id   INTEGER REFERENCES seo_locations(id),
    provider      TEXT    NOT NULL,
    device        TEXT    NOT NULL DEFAULT 'desktop',
    depth         INTEGER NOT NULL DEFAULT 0,
    ts            INTEGER NOT NULL,
    raw_json      TEXT    NOT NULL DEFAULT '{}'
);

INSERT INTO search_serp_snapshots_new
    (id, term_id, search_engine, keyword_text, location_id, provider, device, depth, ts, raw_json)
SELECT s.id,
       (SELECT t.id FROM seo_terms t WHERE t.text = lower(trim(s.keyword_text)) AND t.location_id = s.location_id),
       s.search_engine, s.keyword_text, s.location_id, s.provider, 'desktop',
       (SELECT COUNT(*) FROM search_serp_results r WHERE r.snapshot_id = s.id),
       s.ts, s.raw_json
  FROM search_serp_snapshots s;

-- Which searches each project has run or received, so cached snapshots stay
-- visible to the projects that asked for them.
CREATE TABLE project_searches (
    project_id  TEXT    NOT NULL,
    term_id     INTEGER NOT NULL REFERENCES seo_terms(id) ON DELETE CASCADE,
    first_at    INTEGER NOT NULL,
    last_at     INTEGER NOT NULL,
    PRIMARY KEY (project_id, term_id)
);

INSERT OR IGNORE INTO project_searches (project_id, term_id, first_at, last_at)
SELECT s.project_id, n.term_id, MIN(s.ts), MAX(s.ts)
  FROM search_serp_snapshots s
  JOIN search_serp_snapshots_new n ON n.id = s.id
 WHERE n.term_id IS NOT NULL
 GROUP BY s.project_id, n.term_id;

CREATE TABLE search_serp_results_new (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    snapshot_id         INTEGER NOT NULL REFERENCES search_serp_snapshots(id) ON DELETE CASCADE,
    entity_type         TEXT    NOT NULL DEFAULT '',
    rank                INTEGER,
    result_type         TEXT    NOT NULL DEFAULT '',
    title               TEXT    NOT NULL DEFAULT '',
    url                 TEXT    NOT NULL DEFAULT '',
    identifier          TEXT    NOT NULL DEFAULT '',
    channel_identifier  TEXT    NOT NULL DEFAULT '',
    channel_title       TEXT    NOT NULL DEFAULT '',
    snippet             TEXT    NOT NULL DEFAULT '',
    published_at        TEXT    NOT NULL DEFAULT '',
    raw_json            TEXT    NOT NULL DEFAULT '{}'
);

INSERT INTO search_serp_results_new
    (id, snapshot_id, entity_type, rank, result_type, title, url, identifier,
     channel_identifier, channel_title, snippet, published_at, raw_json)
SELECT r.id, r.snapshot_id,
       COALESCE(e.entity_type, ''),
       r.rank, r.result_type, r.title, r.url, r.identifier,
       r.channel_identifier, r.channel_title, r.snippet, r.published_at, r.raw_json
  FROM search_serp_results r
  LEFT JOIN search_entities e ON e.id = r.entity_id;

DROP TABLE search_serp_results;
DROP TABLE search_serp_snapshots;
ALTER TABLE search_serp_snapshots_new RENAME TO search_serp_snapshots;
ALTER TABLE search_serp_results_new RENAME TO search_serp_results;

-- Keep the 30 newest snapshots per search, now shared between projects.
DELETE FROM search_serp_snapshots
 WHERE id IN (
       SELECT id FROM (
              SELECT id, ROW_NUMBER() OVER (
                       PARTITION BY search_engine, keyword_text, location_id
                       ORDER BY ts DESC, id DESC) AS snapshot_rank
                FROM search_serp_snapshots)
        WHERE snapshot_rank > 30);
DELETE FROM search_serp_results WHERE snapshot_id NOT IN (SELECT id FROM search_serp_snapshots);

CREATE INDEX idx_search_serp_snapshots_term ON search_serp_snapshots(term_id, provider, ts DESC, id DESC);
CREATE INDEX idx_search_serp_snapshots_latest
    ON search_serp_snapshots(search_engine, keyword_text, location_id, ts DESC, id DESC);
CREATE INDEX idx_search_serp_results_snapshot ON search_serp_results(snapshot_id, rank);
CREATE INDEX idx_search_serp_results_identifier ON search_serp_results(entity_type, identifier);
CREATE INDEX idx_search_serp_results_channel ON search_serp_results(channel_identifier, rank);

-- ─── Scheduled SERP checks (shared fetch, per-project links) ──────

CREATE TEMP TABLE serp_job_map AS
SELECT j.id AS old_id,
       k.term_id,
       MIN(j.id) OVER (PARTITION BY k.term_id, j.provider, j.device, j.observed_date) AS new_id
  FROM serp_refresh_jobs j
  JOIN keywords k ON k.id = j.keyword_id;

CREATE TABLE serp_refresh_jobs_new (
    id                     INTEGER PRIMARY KEY AUTOINCREMENT,
    term_id                INTEGER NOT NULL REFERENCES seo_terms(id) ON DELETE CASCADE,
    location_id            INTEGER NOT NULL REFERENCES seo_locations(id),
    search_engine          TEXT    NOT NULL DEFAULT 'google',
    provider               TEXT    NOT NULL,
    device                 TEXT    NOT NULL DEFAULT 'desktop',
    depth                  INTEGER NOT NULL,
    observed_date          TEXT    NOT NULL,
    status                 TEXT    NOT NULL DEFAULT 'pending'
                                   CHECK (status IN ('pending', 'submitted', 'complete', 'failed', 'budget_blocked')),
    created_by_project_id  TEXT    NOT NULL DEFAULT '',
    provider_task_id       TEXT    NOT NULL DEFAULT '',
    estimated_cost_usd     REAL    NOT NULL DEFAULT 0,
    actual_cost_usd        REAL    NOT NULL DEFAULT 0,
    attempts               INTEGER NOT NULL DEFAULT 0,
    next_attempt_at        INTEGER NOT NULL DEFAULT 0,
    submitted_at           INTEGER,
    completed_at           INTEGER,
    snapshot_id            INTEGER REFERENCES search_serp_snapshots(id) ON DELETE SET NULL,
    last_error             TEXT    NOT NULL DEFAULT '',
    created_at             TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at             TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(term_id, provider, device, observed_date)
);

INSERT INTO serp_refresh_jobs_new
    (id, term_id, location_id, search_engine, provider, device, depth, observed_date, status,
     created_by_project_id, provider_task_id, estimated_cost_usd, actual_cost_usd, attempts,
     next_attempt_at, submitted_at, completed_at, snapshot_id, last_error, created_at, updated_at)
SELECT j.id, m.term_id, j.location_id, j.search_engine, j.provider, j.device,
       (SELECT MAX(j2.depth) FROM serp_refresh_jobs j2 JOIN serp_job_map m2 ON m2.old_id = j2.id WHERE m2.new_id = j.id),
       j.observed_date, j.status, j.project_id, j.provider_task_id, j.estimated_cost_usd,
       j.actual_cost_usd, j.attempts, j.next_attempt_at, j.submitted_at, j.completed_at,
       CASE WHEN j.snapshot_id IN (SELECT id FROM search_serp_snapshots) THEN j.snapshot_id END,
       j.last_error, j.created_at, j.updated_at
  FROM serp_refresh_jobs j
  JOIN serp_job_map m ON m.old_id = j.id
 WHERE m.old_id = m.new_id;

-- Each project's share of a scheduled check: who paid, who joined, who was
-- held back by its budget.
CREATE TABLE serp_refresh_job_projects (
    job_id       INTEGER NOT NULL REFERENCES serp_refresh_jobs(id) ON DELETE CASCADE,
    project_id   TEXT    NOT NULL,
    role         TEXT    NOT NULL DEFAULT 'joined'
                         CHECK (role IN ('payer', 'joined', 'budget_blocked')),
    charged_usd  REAL    NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL,
    PRIMARY KEY (job_id, project_id)
);

INSERT OR IGNORE INTO serp_refresh_job_projects (job_id, project_id, role, charged_usd, created_at)
SELECT m.new_id, j.project_id,
       CASE WHEN j.status = 'budget_blocked' THEN 'budget_blocked'
            WHEN j.id = m.new_id OR j.provider_task_id <> '' OR j.actual_cost_usd > 0 THEN 'payer'
            ELSE 'joined' END,
       CASE WHEN j.status = 'budget_blocked' THEN 0
            WHEN j.actual_cost_usd > 0 THEN j.actual_cost_usd
            WHEN j.status IN ('pending', 'submitted', 'complete') OR j.provider_task_id <> '' THEN j.estimated_cost_usd
            ELSE 0 END,
       CAST(strftime('%s', j.created_at) AS INTEGER)
  FROM serp_refresh_jobs j
  JOIN serp_job_map m ON m.old_id = j.id;

UPDATE serp_rank_observations
   SET job_id = (SELECT m.new_id FROM serp_job_map m WHERE m.old_id = serp_rank_observations.job_id)
 WHERE job_id IS NOT NULL;
UPDATE serp_rank_observations
   SET snapshot_id = NULL
 WHERE snapshot_id IS NOT NULL AND snapshot_id NOT IN (SELECT id FROM search_serp_snapshots);

DROP TABLE serp_refresh_jobs;
ALTER TABLE serp_refresh_jobs_new RENAME TO serp_refresh_jobs;
CREATE INDEX idx_serp_refresh_jobs_work ON serp_refresh_jobs(created_by_project_id, status, next_attempt_at);
CREATE INDEX idx_serp_refresh_job_projects_project ON serp_refresh_job_projects(project_id, job_id);
DROP TABLE serp_job_map;

-- ─── Fetch log, spend, settings, library caches ───────────────────

-- One row per provider fetch the app makes outside scheduled tracking. The
-- latest complete row per key is the freshness signal; a running row is the
-- lock other projects join instead of calling the provider again.
CREATE TABLE seo_fetches (
    id                     INTEGER PRIMARY KEY AUTOINCREMENT,
    kind                   TEXT    NOT NULL,
    data_key               TEXT    NOT NULL,
    provider               TEXT    NOT NULL,
    device                 TEXT    NOT NULL DEFAULT 'desktop',
    depth                  INTEGER NOT NULL DEFAULT 0,
    status                 TEXT    NOT NULL DEFAULT 'running'
                                   CHECK (status IN ('running', 'complete', 'failed')),
    created_by_project_id  TEXT    NOT NULL DEFAULT '',
    started_at             INTEGER NOT NULL,
    completed_at           INTEGER,
    last_error             TEXT    NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX idx_seo_fetches_running
    ON seo_fetches(kind, data_key, provider, device) WHERE status = 'running';
CREATE INDEX idx_seo_fetches_latest
    ON seo_fetches(kind, data_key, provider, device, status, completed_at DESC);

-- Existing data counts as fetched at its own timestamp, so the first refresh
-- after the upgrade reuses anything that is still fresh.
INSERT INTO seo_fetches (kind, data_key, provider, status, started_at, completed_at)
SELECT 'domain', CAST(host_id AS TEXT) || ':' || CAST(location_id AS TEXT), provider, 'complete', MAX(ts), MAX(ts)
  FROM domain_metrics GROUP BY host_id, location_id, provider;

INSERT INTO seo_fetches (kind, data_key, provider, device, depth, status, started_at, completed_at)
SELECT 'serp', CAST(term_id AS TEXT), provider, device, MAX(depth), 'complete', MAX(ts), MAX(ts)
  FROM search_serp_snapshots WHERE term_id IS NOT NULL GROUP BY term_id, provider, device;

-- Per-project record of every refresh request: whether it reused cached data
-- and what it cost when the provider reports a price.
CREATE TABLE seo_spend (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id   TEXT    NOT NULL,
    kind         TEXT    NOT NULL,
    provider     TEXT    NOT NULL DEFAULT '',
    data_key     TEXT    NOT NULL DEFAULT '',
    units        INTEGER NOT NULL DEFAULT 1,
    cache_hit    INTEGER NOT NULL DEFAULT 0 CHECK (cache_hit IN (0, 1)),
    charged_usd  REAL,
    ts           INTEGER NOT NULL
);

CREATE INDEX idx_seo_spend_project ON seo_spend(project_id, ts DESC);

CREATE TABLE seo_project_settings (
    project_id        TEXT PRIMARY KEY,
    share_to_library  INTEGER NOT NULL DEFAULT 1 CHECK (share_to_library IN (0, 1)),
    updated_at        INTEGER NOT NULL
);

-- Cached keyword-idea results, shared by seed set and locale.
CREATE TABLE seo_keyword_idea_sets (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    provider     TEXT    NOT NULL,
    location_id  INTEGER NOT NULL REFERENCES seo_locations(id),
    seeds_key    TEXT    NOT NULL,
    item_limit   INTEGER NOT NULL DEFAULT 0,
    tool         TEXT    NOT NULL DEFAULT '',
    fetched_at   INTEGER NOT NULL,
    UNIQUE(provider, location_id, seeds_key)
);

CREATE TABLE seo_keyword_idea_items (
    set_id    INTEGER NOT NULL REFERENCES seo_keyword_idea_sets(id) ON DELETE CASCADE,
    position  INTEGER NOT NULL,
    term_id   INTEGER NOT NULL REFERENCES seo_terms(id) ON DELETE CASCADE,
    raw_json  TEXT    NOT NULL DEFAULT '{}',
    PRIMARY KEY (set_id, position)
);

-- Bulk keyword metric jobs can ask for new data even when the library has
-- fresh metrics.
ALTER TABLE keyword_metric_jobs ADD COLUMN force INTEGER NOT NULL DEFAULT 0;

-- ─── Library denormalised metrics ─────────────────────────────────

UPDATE seo_terms
   SET volume = (SELECT m.volume FROM keyword_metrics m WHERE m.term_id = seo_terms.id AND m.volume IS NOT NULL ORDER BY m.ts DESC, m.id DESC LIMIT 1),
       difficulty = (SELECT m.difficulty FROM keyword_metrics m WHERE m.term_id = seo_terms.id AND m.difficulty IS NOT NULL ORDER BY m.ts DESC, m.id DESC LIMIT 1),
       cpc_usd = (SELECT m.cpc_usd FROM keyword_metrics m WHERE m.term_id = seo_terms.id AND m.cpc_usd IS NOT NULL ORDER BY m.ts DESC, m.id DESC LIMIT 1),
       metrics_provider = (SELECT m.provider FROM keyword_metrics m WHERE m.term_id = seo_terms.id ORDER BY m.ts DESC, m.id DESC LIMIT 1),
       metrics_fetched_at = (SELECT MAX(m.ts) FROM keyword_metrics m WHERE m.term_id = seo_terms.id);

UPDATE seo_hosts
   SET authority_score = (SELECT m.authority_score FROM domain_metrics m WHERE m.host_id = seo_hosts.id AND m.authority_score IS NOT NULL ORDER BY m.ts DESC, m.id DESC LIMIT 1),
       organic_traffic = (SELECT m.organic_traffic FROM domain_metrics m WHERE m.host_id = seo_hosts.id AND m.organic_traffic IS NOT NULL ORDER BY m.ts DESC, m.id DESC LIMIT 1),
       organic_keywords = (SELECT m.organic_keywords FROM domain_metrics m WHERE m.host_id = seo_hosts.id AND m.organic_keywords IS NOT NULL ORDER BY m.ts DESC, m.id DESC LIMIT 1),
       backlinks_count = (SELECT m.backlinks_count FROM domain_metrics m WHERE m.host_id = seo_hosts.id AND m.backlinks_count IS NOT NULL ORDER BY m.ts DESC, m.id DESC LIMIT 1),
       referring_domains_count = (SELECT m.referring_domains_count FROM domain_metrics m WHERE m.host_id = seo_hosts.id AND m.referring_domains_count IS NOT NULL ORDER BY m.ts DESC, m.id DESC LIMIT 1),
       metrics_provider = (SELECT m.provider FROM domain_metrics m WHERE m.host_id = seo_hosts.id ORDER BY m.ts DESC, m.id DESC LIMIT 1),
       metrics_fetched_at = (SELECT MAX(m.ts) FROM domain_metrics m WHERE m.host_id = seo_hosts.id);

PRAGMA foreign_keys=ON;

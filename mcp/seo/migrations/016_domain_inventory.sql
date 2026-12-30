-- Domain IDs belong to one project. Schedules are opt-in. The shared
-- observation is keyed by host + DataForSEO Google locale (organic, desktop).
CREATE TABLE inventory_settings (
    domain_id INTEGER PRIMARY KEY REFERENCES domains(id) ON DELETE CASCADE,
    enabled INTEGER NOT NULL DEFAULT 0,
    frequency TEXT NOT NULL CHECK (frequency IN ('monthly','weekly','daily')),
    refresh_day INTEGER NOT NULL CHECK (refresh_day BETWEEN 1 AND 28),
    keyword_limit INTEGER NOT NULL CHECK (keyword_limit >= 0),
    budget_micros INTEGER NOT NULL CHECK (budget_micros >= 0)
);
CREATE TABLE inventory_markets (
    domain_id INTEGER NOT NULL REFERENCES inventory_settings(domain_id) ON DELETE CASCADE,
    location_id INTEGER NOT NULL REFERENCES seo_locations(id),
    next_due INTEGER NOT NULL,
    PRIMARY KEY (domain_id,location_id)
);
CREATE INDEX inventory_due ON inventory_markets(next_due,domain_id);

-- Each consumer gets its own receipt. A cache hit points at an immutable
-- published snapshot without inheriting the payer's settings or spend.
CREATE TABLE inventory_runs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    domain_id INTEGER NOT NULL,
    project_id TEXT NOT NULL,
    host_id INTEGER NOT NULL REFERENCES seo_hosts(id) ON DELETE CASCADE,
    location_id INTEGER NOT NULL REFERENCES seo_locations(id),
    scheduled_for INTEGER,
    started INTEGER NOT NULL,
    updated INTEGER NOT NULL,
    status TEXT NOT NULL CHECK(status IN ('running','queued','complete','limited','budget','failed','paused','uncertain')),
    message TEXT NOT NULL DEFAULT '',
    keyword_limit INTEGER NOT NULL,
    snapshot_id INTEGER REFERENCES inventory_runs(id),
    metrics_id INTEGER,
    adopted INTEGER NOT NULL DEFAULT 0,
    overview TEXT,
    traffic REAL,
    organic_keywords INTEGER,
    total INTEGER,
    fetched INTEGER NOT NULL DEFAULT 0,
    pages INTEGER NOT NULL DEFAULT 0,
    invalid INTEGER NOT NULL DEFAULT 0,
    UNIQUE(domain_id,location_id,scheduled_for)
);
CREATE UNIQUE INDEX inventory_owner ON inventory_runs(host_id,location_id) WHERE status IN ('queued','running');
CREATE INDEX inventory_latest ON inventory_runs(domain_id,location_id,id DESC);
CREATE INDEX inventory_reuse ON inventory_runs(domain_id,snapshot_id,id DESC);
CREATE INDEX inventory_payer ON inventory_runs(project_id,host_id);
CREATE INDEX inventory_shared ON inventory_runs(host_id,location_id,id DESC);
CREATE TABLE inventory_entries (
    run_id INTEGER NOT NULL REFERENCES inventory_runs(id) ON DELETE CASCADE,
    keyword TEXT NOT NULL,
    rank INTEGER NOT NULL,
    url TEXT NOT NULL,
    page TEXT NOT NULL,
    title TEXT NOT NULL,
    etv REAL,
    volume INTEGER,
    difficulty INTEGER,
    cpc REAL,
    PRIMARY KEY (run_id,keyword)
);
CREATE INDEX inventory_page ON inventory_entries(run_id,page);

-- Persist the maximum liability before dispatch. A crash or uncertain
-- response must never silently free the budget or repurchase a page.
CREATE TABLE inventory_calls (
    id INTEGER PRIMARY KEY,
    run_id INTEGER NOT NULL REFERENCES inventory_runs(id) ON DELETE CASCADE,
    ts INTEGER NOT NULL,
    operation TEXT NOT NULL,
    page_offset INTEGER NOT NULL,
    reserved INTEGER NOT NULL,
    actual INTEGER,
    state TEXT NOT NULL CHECK(state IN ('pending','settled','uncertain','acknowledged'))
);
CREATE INDEX inventory_run_calls ON inventory_calls(run_id,ts);
CREATE UNIQUE INDEX inventory_dispatch ON inventory_calls(run_id) WHERE state='pending';

-- A second project can subscribe to in-flight work without authorizing any
-- further requests or gaining access to the first project's billing history.
CREATE TABLE inventory_waiters (
    run_id INTEGER NOT NULL REFERENCES inventory_runs(id) ON DELETE CASCADE,
    domain_id INTEGER NOT NULL REFERENCES domains(id) ON DELETE CASCADE,
    keyword_limit INTEGER NOT NULL,
    PRIMARY KEY (run_id,domain_id)
);

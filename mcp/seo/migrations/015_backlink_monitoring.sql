-- Policy is local to the tracked domain. Coverage and evidence follow the shared host.
CREATE TABLE backlink_settings (
    domain_id INTEGER PRIMARY KEY REFERENCES domains(id) ON DELETE CASCADE,
    row_limit INTEGER NOT NULL CHECK(row_limit >= 0),
    budget_micros INTEGER NOT NULL CHECK(budget_micros >= 0),
    monthly INTEGER NOT NULL DEFAULT 0,
    last_month TEXT NOT NULL DEFAULT ''
);

CREATE TABLE backlink_runs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    host_id INTEGER NOT NULL REFERENCES seo_hosts(id) ON DELETE CASCADE,
    project_id TEXT NOT NULL,
    domain_id INTEGER NOT NULL,
    scheduled INTEGER NOT NULL,
    status TEXT NOT NULL CHECK(status IN ('running','complete','limited','budget','paused','failed')),
    started INTEGER NOT NULL,
    updated INTEGER NOT NULL,
    fetched INTEGER NOT NULL DEFAULT 0,
    total INTEGER,
    pages INTEGER NOT NULL DEFAULT 0,
    page_size INTEGER NOT NULL DEFAULT 0,
    cursor TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX one_backlink_refresh ON backlink_runs(host_id) WHERE status = 'running';
CREATE INDEX backlink_latest ON backlink_runs(host_id, id DESC);

CREATE TABLE backlink_pages (
    run_id INTEGER NOT NULL REFERENCES backlink_runs(id) ON DELETE CASCADE,
    fingerprint BLOB NOT NULL,
    PRIMARY KEY (run_id,fingerprint)
);

-- Hold the maximum page price before making a paid request. An ambiguous
-- response or interrupted call keeps its hold until the UTC month rolls over.
CREATE TABLE backlink_charges (
    id INTEGER PRIMARY KEY,
    run_id INTEGER NOT NULL REFERENCES backlink_runs(id) ON DELETE CASCADE,
    project_id TEXT NOT NULL,
    host_id INTEGER NOT NULL,
    ts INTEGER NOT NULL,
    reserved INTEGER NOT NULL,
    actual INTEGER
);
CREATE INDEX backlink_charges_month ON backlink_charges(project_id,host_id,ts);
CREATE INDEX backlink_charges_run ON backlink_charges(run_id);

ALTER TABLE backlinks ADD COLUMN referring_domain TEXT;
ALTER TABLE backlinks ADD COLUMN target_page TEXT;
CREATE INDEX backlink_sources ON backlinks(host_id,provider,is_lost,target_page,referring_domain);
CREATE TABLE backlink_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    backlink_id INTEGER NOT NULL REFERENCES backlinks(id) ON DELETE CASCADE,
    host_id INTEGER NOT NULL,
    provider TEXT NOT NULL,
    event TEXT NOT NULL,
    observed_at INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE INDEX backlink_changes ON backlink_events(host_id,provider,id DESC);

-- Never infer a loss from absence. The first observation is not the date
-- the publisher added or removed the link.
CREATE TRIGGER backlink_discovery AFTER INSERT ON backlinks
BEGIN
    INSERT INTO backlink_events(backlink_id,host_id,provider,event)
    VALUES(NEW.id,NEW.host_id,NEW.provider,CASE NEW.is_lost WHEN 1 THEN 'first_seen_lost' ELSE 'discovered' END);
END;
CREATE TRIGGER backlink_transition AFTER UPDATE OF is_lost ON backlinks
WHEN OLD.is_lost <> NEW.is_lost
BEGIN
    INSERT INTO backlink_events(backlink_id,host_id,provider,event)
    VALUES(NEW.id,NEW.host_id,NEW.provider,CASE NEW.is_lost WHEN 1 THEN 'lost' ELSE 'recovered' END);
END;

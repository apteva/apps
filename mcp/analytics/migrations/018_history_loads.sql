-- Analytics v0.21 — event history loads.
--
-- Capture only sees events from the moment it is on. A producing app that
-- offers history (provides.publishes[].history) can rebuild earlier events
-- from its own tables; one row here tracks loading one topic into one
-- project, page by page, so a load survives restarts and can be re-run.
CREATE TABLE IF NOT EXISTS history_loads (
  id                INTEGER PRIMARY KEY,
  project_id        TEXT    NOT NULL,
  app               TEXT    NOT NULL,
  topic             TEXT    NOT NULL,
  source_install_id INTEGER NOT NULL,
  status            TEXT    NOT NULL,          -- running | done | unsupported | failed
  cursor            TEXT    NOT NULL DEFAULT '',
  until_ms          INTEGER NOT NULL,          -- live capture covers events after this
  loaded            INTEGER NOT NULL DEFAULT 0,
  skipped           INTEGER NOT NULL DEFAULT 0,
  error             TEXT    NOT NULL DEFAULT '',
  started_at        INTEGER NOT NULL,
  updated_at        INTEGER NOT NULL,
  UNIQUE (project_id, app, topic)
);
CREATE INDEX IF NOT EXISTS ix_history_loads_status ON history_loads(status);

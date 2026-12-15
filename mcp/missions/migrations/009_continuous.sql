ALTER TABLE missions ADD COLUMN mode TEXT NOT NULL DEFAULT 'finite' CHECK(mode IN ('finite','continuous'));
ALTER TABLE missions ADD COLUMN round INTEGER NOT NULL DEFAULT 1;
ALTER TABLE missions ADD COLUMN agreement_revision INTEGER NOT NULL DEFAULT 1;
ALTER TABLE missions ADD COLUMN plan TEXT NOT NULL DEFAULT '{}';
ALTER TABLE missions ADD COLUMN review_state TEXT NOT NULL DEFAULT '{}';
ALTER TABLE missions ADD COLUMN review_due TEXT NOT NULL DEFAULT '';
ALTER TABLE missions ADD COLUMN review_notice INTEGER NOT NULL DEFAULT 0;
ALTER TABLE missions ADD COLUMN last_request_at TEXT NOT NULL DEFAULT '';
CREATE INDEX missions_due ON missions(project_id,lead_agent_id,status,review_due);
CREATE TABLE mission_reviews(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 mission_id INTEGER NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL,
 actor INTEGER NOT NULL,
 request_id TEXT NOT NULL,
 payload TEXT NOT NULL,
 digest TEXT NOT NULL,
 UNIQUE(mission_id,actor,request_id)
);
CREATE TABLE mission_changes(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 mission_id INTEGER NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL,
 actor TEXT NOT NULL,
 token TEXT NOT NULL UNIQUE,
 action TEXT NOT NULL,
 reason TEXT NOT NULL,
 prior TEXT NOT NULL,
 created_at TEXT NOT NULL,
 UNIQUE(mission_id,revision)
);

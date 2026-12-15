-- Desired AppBus subscriptions and their delivery receipts survive restarts.
CREATE TABLE mission_subscriptions(
 mission_id INTEGER NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
 slot INTEGER NOT NULL, source INTEGER NOT NULL, topic TEXT NOT NULL,
 revision INTEGER NOT NULL, enabled INTEGER NOT NULL, synced INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(mission_id,slot)
);
CREATE TABLE mission_signals(
 mission_id INTEGER NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
 source INTEGER NOT NULL, event_id TEXT NOT NULL, received_at TEXT NOT NULL,
 PRIMARY KEY(mission_id,source,event_id)
);
ALTER TABLE mission_budgets ADD COLUMN period_notified TEXT NOT NULL DEFAULT '';
CREATE TABLE mission_metric_points(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 mission_id INTEGER NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
 revision INTEGER NOT NULL, objective INTEGER NOT NULL,
 request_id TEXT NOT NULL, observed_at TEXT NOT NULL, verified_at TEXT NOT NULL,
 value REAL, health TEXT NOT NULL, superseded INTEGER NOT NULL DEFAULT 0,
 UNIQUE(mission_id,revision,objective,request_id)
);
CREATE INDEX metric_history ON mission_metric_points(mission_id,revision,objective,id);

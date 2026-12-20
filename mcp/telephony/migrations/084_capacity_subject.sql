CREATE INDEX IF NOT EXISTS routing_capacity_subject ON routing_destinations(project_id,CASE WHEN json_valid(config_json) THEN json_extract(config_json,'$.capacity.identity.subject_id') END) WHERE kind='browser';
ALTER TABLE routing_decisions ADD COLUMN line_wake_id TEXT NOT NULL DEFAULT '';
ALTER TABLE routing_decisions ADD COLUMN line_wake_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE routing_decisions ADD COLUMN line_wake_at TEXT NOT NULL DEFAULT '';

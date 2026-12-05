CREATE TABLE exercises (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id TEXT NOT NULL,
    name TEXT NOT NULL COLLATE NOCASE,
    fields TEXT NOT NULL,
    aliases TEXT NOT NULL DEFAULT '[]',
    version INTEGER NOT NULL DEFAULT 1,
    UNIQUE(project_id, name)
);

CREATE TABLE routines (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id TEXT NOT NULL,
    name TEXT NOT NULL COLLATE NOCASE,
    parts TEXT NOT NULL DEFAULT '[]',
    version INTEGER NOT NULL DEFAULT 1,
    UNIQUE(project_id, name)
);

ALTER TABLE workouts ADD COLUMN parts TEXT NOT NULL DEFAULT '[]';
ALTER TABLE workouts ADD COLUMN state TEXT NOT NULL DEFAULT 'finished';
ALTER TABLE workouts ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE workouts ADD COLUMN counts_as_workout INTEGER NOT NULL DEFAULT 1;
-- Older clients require an integer duration. Keep the missing-value marker
-- separate so new clients can distinguish an unknown duration from zero.
ALTER TABLE workouts ADD COLUMN duration_known INTEGER NOT NULL DEFAULT 1;
UPDATE workouts SET duration_known = 0 WHERE duration_min = 0;

CREATE TABLE activity_requests (
    project_id TEXT NOT NULL,
    request_id TEXT NOT NULL,
    digest TEXT NOT NULL,
    result TEXT NOT NULL,
    PRIMARY KEY(project_id, request_id)
);

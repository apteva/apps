-- One sequence per project in this installation, shared by every chat and
-- action. Message IDs cannot order routes, transfers and archive transitions.
CREATE TABLE conversation_activity_revisions (
    project_id TEXT PRIMARY KEY,
    revision INTEGER NOT NULL
);

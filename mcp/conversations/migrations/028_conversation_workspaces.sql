-- Each reader's open app views in a conversation: which tabs, their order,
-- the active one and what the reader closed. Opaque view keys and a pointer to
-- the message that carries each card; never component props.
CREATE TABLE IF NOT EXISTS conversation_workspaces (
    user_id         INTEGER NOT NULL,
    conversation_id TEXT    NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    state_json      TEXT    NOT NULL DEFAULT '{}',
    revision        INTEGER NOT NULL DEFAULT 0,
    updated_at      TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (user_id, conversation_id)
);

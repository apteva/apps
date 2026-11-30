-- An activity heading is a short line an agent writes over a run of its own
-- tool calls ("Rescheduling 81 todos to 4 dates") and then closes with the
-- outcome. Calls from the same model response share request_id with the
-- heading's own call, which is how the chat groups them under it.
CREATE TABLE conversation_activity_headings (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
 agent_id INTEGER NOT NULL,
 thread_id TEXT NOT NULL,
 call_id TEXT NOT NULL,
 request_id TEXT NOT NULL DEFAULT '',
 title TEXT NOT NULL DEFAULT '',
 result TEXT NOT NULL DEFAULT '',
 status TEXT NOT NULL DEFAULT 'running',
 started_at TEXT NOT NULL,
 ended_at TEXT NOT NULL DEFAULT '',
 revision INTEGER NOT NULL DEFAULT 1,
 UNIQUE(agent_id, call_id)
);
CREATE INDEX activity_headings_chat ON conversation_activity_headings(conversation_id, id);
CREATE INDEX activity_headings_open ON conversation_activity_headings(conversation_id, agent_id, thread_id, status);

-- request_id is the model response a call came from. subject is the name of
-- the item a call acted on, read from its result (a todo's title), kept only
-- in operator conversations.
ALTER TABLE conversation_tool_activity ADD COLUMN request_id TEXT NOT NULL DEFAULT '';
ALTER TABLE conversation_tool_activity ADD COLUMN subject TEXT NOT NULL DEFAULT '';

ALTER TABLE messages ADD COLUMN chat_type TEXT NOT NULL DEFAULT 'direct';
ALTER TABLE messages ADD COLUMN chat_name TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN sender_name TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN mentions_me INTEGER NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS idx_messages_project_chat_time ON messages(project_id, chat_jid, occurred_at DESC);

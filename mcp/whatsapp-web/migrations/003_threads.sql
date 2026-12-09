-- One thread per conversation: the peer's phone for one-to-one chats (the
-- same person can appear under a phone JID or a LID), the group JID for groups.
ALTER TABLE messages ADD COLUMN thread_id TEXT NOT NULL DEFAULT '';
UPDATE messages
   SET thread_id = CASE
       WHEN chat_type = 'group' THEN chat_jid
       WHEN direction = 'in' THEN from_addr
       ELSE to_addr
   END;
CREATE INDEX IF NOT EXISTS idx_messages_project_thread_time ON messages(project_id, thread_id, occurred_at DESC);

-- Display names for threads: group subjects, address-book or WhatsApp names.
CREATE TABLE IF NOT EXISTS chats (
  project_id TEXT NOT NULL,
  thread_id TEXT NOT NULL,
  chat_type TEXT NOT NULL DEFAULT 'direct',
  chat_jid TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL DEFAULT '',
  name_source TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (project_id, thread_id)
);

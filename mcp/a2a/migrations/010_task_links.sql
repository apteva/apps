-- Each nested ask owns a separate async result. Keep its local ancestry
-- across restarts without sharing installation-specific IDs with peers.
ALTER TABLE a2a_tasks ADD COLUMN intent TEXT NOT NULL DEFAULT '';
ALTER TABLE a2a_tasks ADD COLUMN parent_task_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE a2a_tasks ADD COLUMN root_task_id INTEGER NOT NULL DEFAULT 0;

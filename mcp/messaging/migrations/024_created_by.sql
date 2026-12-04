-- Who created each sender (mailbox/phone) and identity (domain).
-- created_by_type: agent | app | user | system. NULL = created before
-- this migration, or by a path that recorded nobody.
ALTER TABLE senders ADD COLUMN created_by_type TEXT;
ALTER TABLE senders ADD COLUMN created_by_id TEXT;
ALTER TABLE senders ADD COLUMN created_by_name TEXT;
ALTER TABLE identities ADD COLUMN created_by_type TEXT;
ALTER TABLE identities ADD COLUMN created_by_id TEXT;
ALTER TABLE identities ADD COLUMN created_by_name TEXT;

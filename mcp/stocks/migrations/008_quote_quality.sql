-- Old installations mix estimates and fetched caps without provenance.
-- Discard that cache column once. Keep watchlists, pins and payment history.
UPDATE instrument SET last_mcap = NULL;
DELETE FROM cache WHERE key LIKE 'get:%' OR key LIKE 'div:%' OR key LIKE 'chart:%:max:%';
ALTER TABLE instrument ADD COLUMN spark TEXT;
ALTER TABLE instrument ADD COLUMN retry_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE instrument ADD COLUMN failures INTEGER NOT NULL DEFAULT 0;

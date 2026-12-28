-- How many times a phone reset restarted itself after a failed clean. Kept in
-- the run, so a Hosting restart never grants a second automatic retry.
ALTER TABLE hosting_operations ADD COLUMN auto_retries INTEGER NOT NULL DEFAULT 0;

ALTER TABLE compute_invocations ADD COLUMN operation TEXT NOT NULL DEFAULT '';
ALTER TABLE compute_invocations ADD COLUMN provider_http_status INTEGER NOT NULL DEFAULT 0;
ALTER TABLE compute_invocations ADD COLUMN provider_request_id TEXT NOT NULL DEFAULT '';

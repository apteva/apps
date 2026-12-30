-- Alert state (v0.3.0) for job.failed, job.missed and job.recovered. It is
-- stored so a restart neither repeats an alert nor forgets an open failure.
-- *_notices counts alerts already sent and drives the widening repeat gap.
ALTER TABLE jobs ADD COLUMN failure_streak INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN failing_since TIMESTAMP;
ALTER TABLE jobs ADD COLUMN failure_notices INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN failure_notified_at TIMESTAMP;
ALTER TABLE jobs ADD COLUMN missed_streak INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN missed_notices INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN missed_notified_at TIMESTAMP;

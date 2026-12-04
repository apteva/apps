-- Bookings v0.5: invitee emails through Messaging, per-type sender, intake questions.

-- Per booking type sender. Existing types keep emails off (DEFAULT 0) so an
-- upgrade never starts mailing invitees from the project's default sender;
-- booking_types_create turns emails on for new types.
ALTER TABLE booking_types ADD COLUMN email_enabled INTEGER NOT NULL DEFAULT 0;
ALTER TABLE booking_types ADD COLUMN email_sender TEXT NOT NULL DEFAULT '';
ALTER TABLE booking_types ADD COLUMN email_from_name TEXT NOT NULL DEFAULT '';
ALTER TABLE booking_types ADD COLUMN email_reply_to TEXT NOT NULL DEFAULT '';
ALTER TABLE booking_types ADD COLUMN email_language TEXT NOT NULL DEFAULT 'en';

-- Invitee's own timezone (from the booking page) for email times, and the
-- calendar-invite SEQUENCE, bumped on every reschedule and on cancel.
ALTER TABLE bookings ADD COLUMN invitee_timezone TEXT NOT NULL DEFAULT '';
ALTER TABLE bookings ADD COLUMN ics_sequence INTEGER NOT NULL DEFAULT 0;

-- One row per invitee email. Content is rendered when it is sent, from the
-- booking's state at that moment.
--   kind:   confirmation | rescheduled | cancelled | reminder_24h | reminder_1h
--   status: pending | sending | sent | failed | skipped | superseded
CREATE TABLE IF NOT EXISTS booking_notifications (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id      TEXT NOT NULL,
  booking_id      INTEGER NOT NULL REFERENCES bookings(id) ON DELETE CASCADE,
  kind            TEXT NOT NULL,
  scheduled_for   TEXT NOT NULL,
  status          TEXT NOT NULL DEFAULT 'pending',
  attempts        INTEGER NOT NULL DEFAULT 0,
  next_attempt_at TEXT NOT NULL DEFAULT '',
  claimed_at      TEXT NOT NULL DEFAULT '',
  message_id      INTEGER NOT NULL DEFAULT 0,
  error           TEXT NOT NULL DEFAULT '',
  sent_at         TEXT NOT NULL DEFAULT '',
  created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
  updated_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE INDEX IF NOT EXISTS ix_booking_notifications_due
  ON booking_notifications(status, scheduled_for)
  WHERE status IN ('pending', 'sending');

CREATE INDEX IF NOT EXISTS ix_booking_notifications_booking
  ON booking_notifications(booking_id, status);

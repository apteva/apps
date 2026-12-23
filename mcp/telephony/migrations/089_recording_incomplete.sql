-- Why a kept recording does not cover the whole call. Empty: complete.
-- Schema-only change: no row is rewritten, whatever the size of the table.
ALTER TABLE recordings ADD COLUMN incomplete_reason TEXT NOT NULL DEFAULT '';

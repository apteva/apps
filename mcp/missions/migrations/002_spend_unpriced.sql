-- Model calls that reported no cost: spend for these cannot be measured.
ALTER TABLE missions ADD COLUMN spend_unpriced INTEGER NOT NULL DEFAULT 0;

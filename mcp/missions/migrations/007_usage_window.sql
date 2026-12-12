-- IDs of recently counted calls for overlapping telemetry scans.
ALTER TABLE mission_budgets ADD COLUMN usage_window TEXT NOT NULL DEFAULT '';

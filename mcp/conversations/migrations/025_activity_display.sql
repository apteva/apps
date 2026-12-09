-- How this conversation shows an agent's work: '' follows the install's
-- activity_display setting, 'detailed' shows each tool call, 'compact' folds
-- a reply's work into one bubble with the current tool's icon and dots.
ALTER TABLE conversations ADD COLUMN activity_display TEXT NOT NULL DEFAULT '';

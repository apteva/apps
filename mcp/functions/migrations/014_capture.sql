-- Per-function payload capture (1.31.0). full: invocation history keeps
-- what store_responses allows. metadata: no input event or response body;
-- console output and error messages are kept. none: status, timing, exit code,
-- trigger and error code only (no event, response, console output, error
-- message, caller identity or downstream error details).
ALTER TABLE functions ADD COLUMN capture TEXT NOT NULL DEFAULT 'full'
 CHECK (capture IN ('full', 'metadata', 'none'));
-- The capture mode a call was recorded under (NULL for rows written before
-- 014), so history can say "not captured" instead of showing an empty value.
ALTER TABLE function_invocations ADD COLUMN capture TEXT;

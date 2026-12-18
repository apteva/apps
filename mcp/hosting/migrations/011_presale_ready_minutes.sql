-- A presale promise in minutes (a Mac fetched from storage and set up within
-- hours). When set it replaces presale_ready_days; existing profiles keep
-- their days value.
ALTER TABLE hosting_profiles ADD COLUMN presale_ready_minutes INTEGER;

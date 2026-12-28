CREATE TABLE IF NOT EXISTS mobile_management (
  device_id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL,
  state TEXT NOT NULL,
  required_apps TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS mobile_reset_checks (
  device_id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL
);

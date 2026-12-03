-- 0.17.0: OpenAPI per API/configuration and restricted API keys.
-- Every column defaults to "off", so existing APIs and keys keep their
-- 0.16.x behaviour until someone opts in.
ALTER TABLE apis ADD COLUMN openapi_json TEXT NOT NULL DEFAULT '{}';
ALTER TABLE apis ADD COLUMN openapi_document TEXT NOT NULL DEFAULT '';
ALTER TABLE api_configurations ADD COLUMN openapi_json TEXT NOT NULL DEFAULT '{}';
ALTER TABLE api_configurations ADD COLUMN openapi_document TEXT NOT NULL DEFAULT '';
ALTER TABLE api_routes ADD COLUMN openapi_json TEXT NOT NULL DEFAULT '{}';
ALTER TABLE api_configuration_routes ADD COLUMN openapi_json TEXT NOT NULL DEFAULT '{}';

ALTER TABLE api_keys ADD COLUMN limits_json TEXT NOT NULL DEFAULT '{}';
ALTER TABLE api_keys ADD COLUMN template_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE api_keys ADD COLUMN updated_at TEXT NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS api_key_templates (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  project_id    TEXT NOT NULL,
  api_id        INTEGER NOT NULL,
  name          TEXT NOT NULL,
  description   TEXT NOT NULL DEFAULT '',
  scopes_json   TEXT NOT NULL DEFAULT '[]',
  claims_json   TEXT NOT NULL DEFAULT '{}',
  limits_json   TEXT NOT NULL DEFAULT '{}',
  ttl_seconds   INTEGER NOT NULL DEFAULT 0,
  usage_plan_id INTEGER NOT NULL DEFAULT 0,
  created_at    TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at    TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE(project_id, api_id, name),
  FOREIGN KEY(api_id) REFERENCES apis(id) ON DELETE CASCADE
);

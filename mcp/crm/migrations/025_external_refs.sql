-- Records CRM imported from another service (Pipedrive, Mailchimp, ...):
-- the service's id and link, and the values the import last wrote. A later
-- import changes a field only while it still holds that value, so an edit
-- made in CRM is never overwritten.
CREATE TABLE crm_external_refs (
  project_id  TEXT    NOT NULL,
  entity      TEXT    NOT NULL,              -- contact | opportunity | pipeline | stage | list | activity
  local_id    INTEGER NOT NULL,
  source      TEXT    NOT NULL,              -- connector slug: pipedrive | mailchimp
  external_id TEXT    NOT NULL,
  url         TEXT,
  imported    TEXT    NOT NULL DEFAULT '{}', -- JSON: field -> value the import last wrote
  updated_at  TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  PRIMARY KEY (project_id, entity, local_id, source, external_id)
);
CREATE INDEX ix_crm_external_refs_external ON crm_external_refs(project_id, source, entity, external_id);

ALTER TABLE candidates ADD COLUMN commercial_json TEXT NOT NULL DEFAULT 'null';
ALTER TABLE prospecting_jobs ADD COLUMN source_attempts INTEGER NOT NULL DEFAULT 0;
CREATE TABLE prospecting_query_claims (
    project_id TEXT NOT NULL,
    scope TEXT NOT NULL,
    source TEXT NOT NULL,
    normalized_query TEXT NOT NULL,
    run_id INTEGER NOT NULL REFERENCES prospecting_jobs(id) ON DELETE CASCADE,
    PRIMARY KEY (project_id,scope,source,normalized_query)
);

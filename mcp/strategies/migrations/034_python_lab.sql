CREATE TABLE python_versions (
 project TEXT NOT NULL, version TEXT NOT NULL, name TEXT NOT NULL,
 source TEXT NOT NULL, interpreter TEXT NOT NULL, defaults_json TEXT NOT NULL,
 created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
 PRIMARY KEY (project, version, name, defaults_json)
);
CREATE TABLE python_studies (
 project TEXT NOT NULL, id TEXT NOT NULL, book TEXT NOT NULL, version TEXT NOT NULL,
 status TEXT NOT NULL, report TEXT NOT NULL, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
 PRIMARY KEY(project,id)
);

CREATE TABLE gig_media_deliveries (
 project_id TEXT NOT NULL, gig_id INTEGER NOT NULL REFERENCES gigs(id) ON DELETE CASCADE,
 submission_id INTEGER NOT NULL, file_id INTEGER NOT NULL,
 media_install_id INTEGER NOT NULL, storage_install_id INTEGER NOT NULL,
 attempts INTEGER NOT NULL DEFAULT 0, next_attempt TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
 PRIMARY KEY(gig_id,file_id)
);

-- applied_at marks when a finished rank check reached a project, so a result
-- interrupted halfway is delivered on the next run instead of being lost.
ALTER TABLE serp_refresh_job_projects ADD COLUMN applied_at INTEGER;
UPDATE serp_refresh_job_projects SET applied_at = created_at
 WHERE job_id IN (SELECT id FROM serp_refresh_jobs WHERE status = 'complete');
CREATE INDEX idx_serp_refresh_job_projects_unapplied
    ON serp_refresh_job_projects(project_id) WHERE applied_at IS NULL;

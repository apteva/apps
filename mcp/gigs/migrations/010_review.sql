ALTER TABLE gigs ADD COLUMN accepted_submission_id INTEGER;
ALTER TABLE gig_assignments ADD COLUMN revision_feedback TEXT;
ALTER TABLE gig_assignments ADD COLUMN withdrawn_by_submission INTEGER;

-- Older reviews persisted only the payload. Never guess between identical revisions.
UPDATE gigs SET accepted_submission_id=(
 SELECT min(s.id) FROM gig_submissions s JOIN gig_assignments a ON a.id=s.assignment_id
 WHERE a.gig_id=gigs.id AND a.status='reviewed' AND s.payload_json=gigs.result_json
 HAVING count(*)=1
) WHERE status='reviewed';

-- Restore submissions hidden by another broadcast worker declining or revising.
UPDATE gigs SET status='submitted' WHERE status IN ('open','offered','accepted')
 AND EXISTS(SELECT 1 FROM gig_assignments a WHERE a.gig_id=gigs.id AND a.status='submitted');

-- A cleared deadline used to leave its inherited expiry on active links.
-- Preserve worker-specific deadlines and never undo a revocation.
UPDATE gig_assignments SET token_expires_at=NULL, access_expiry_source='none'
 WHERE access_expiry_source='due' AND token_revoked_at IS NULL
 AND gig_id IN (SELECT id FROM gigs WHERE due_at IS NULL AND access_expires_at IS NULL
   AND access_expiry_source='none' AND status IN ('open','offered','accepted','submitted'));

CREATE TABLE gig_inbound_replies (
 project_id TEXT NOT NULL, activity_id INTEGER NOT NULL,
 PRIMARY KEY(project_id,activity_id)
);

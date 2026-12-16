package main

import "database/sql"

// Recompute the aggregate while the assignment mutation is still locked.
func refreshReviewStatus(tx *sql.Tx, gid int64) (string, error) {
	var status string
	err := tx.QueryRow(`UPDATE gigs SET status=CASE
  WHEN EXISTS(SELECT 1 FROM gig_assignments WHERE gig_id=gigs.id AND status='submitted') THEN 'submitted'
  WHEN EXISTS(SELECT 1 FROM gig_assignments WHERE gig_id=gigs.id AND status='accepted' AND token_revoked_at IS NULL) THEN 'accepted'
  WHEN EXISTS(SELECT 1 FROM gig_assignments WHERE gig_id=gigs.id AND status='offered' AND token_revoked_at IS NULL) THEN 'offered'
  ELSE 'open' END, updated_at=CURRENT_TIMESTAMP
  WHERE id=? AND status IN ('open','offered','accepted','submitted') RETURNING status`, gid).Scan(&status)
	return status, err
}

func otherWorkerSubmitted(tx *sql.Tx, gid, aid int64) (bool, error) {
	var exists bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM gig_assignments WHERE gig_id=? AND id<>? AND status='submitted')`, gid, aid).Scan(&exists)
	return exists, err
}

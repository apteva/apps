package main

import (
	"database/sql"
	"fmt"
)

// requiredQueryIndexes are named in queries with INDEXED BY, because SQLite,
// which has no statistics to go by here, otherwise reads a project's whole
// history to find the few rows still waiting. SQLite refuses such a query when
// its index is missing, so they are put back at startup if a database that was
// restored or repaired by hand lost one.
var requiredQueryIndexes = []string{
	`CREATE INDEX IF NOT EXISTS idx_routing_outcome_marks_due ON routing_outcome_marks(id) WHERE published=0`,
	`CREATE INDEX IF NOT EXISTS idx_routing_decisions_delivery ON routing_decisions(project_id,created_at,id)
 WHERE applied=0 AND status NOT IN ('pending','running')`,
	`CREATE INDEX IF NOT EXISTS idx_call_queue_entries_active ON call_queue_entries(project_id, queue_id, priority, entered_at) WHERE status IN ('waiting','offering')`,
	`CREATE INDEX IF NOT EXISTS idx_calls_log ON calls(project_id,placed_at DESC,id DESC,direction,status,answered_at,media_connected_at,ingress_path,from_number,to_number,routing_destination_id)`,
}

func ensureQueryIndexes(db *sql.DB) error {
	for _, statement := range requiredQueryIndexes {
		if _, err := db.Exec(statement); err != nil {
			return fmt.Errorf("prepare query indexes: %w", err)
		}
	}
	return nil
}

// readDB runs reads that need no write on the read-only pool, so that they
// never hold up the one connection that writes calls. A read there sees every
// change committed before it starts.
func (a *App) readDB() *callsDB {
	if globalCtx != nil {
		if db := globalCtx.AppReadDB(); db != nil {
			return &callsDB{db: db}
		}
	}
	return a.db()
}

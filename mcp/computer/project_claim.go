package main

import (
	"database/sql"

	sdk "github.com/apteva/app-sdk"
)

// claimTables hold rows written before 0.21.0 stamped every row with its
// project. Browser contexts and sessions used to keep project_id empty.
var claimTables = []string{"computer_contexts", "computer_sessions", "computer_provider_leases"}

// claimUnscopedRows gives a project-scoped install's empty-project rows to
// that install's project, so they stay with it if the install later moves
// to global scope. A global install has no project of its own and never
// claims: there an empty project_id means "made without a project".
// Running it again finds nothing to change.
func claimUnscopedRows(ctx *sdk.AppCtx) error {
	projectID := ctx.CurrentProject()
	if projectID == "" {
		return nil
	}
	counts, err := claimRowsForProject(ctx.AppDB(), projectID)
	if err != nil {
		return err
	}
	total := 0
	for _, n := range counts {
		total += int(n)
	}
	if total > 0 {
		ctx.Logger().Info("claimed rows without a project for this install's project",
			"project_id", projectID, "contexts", counts["computer_contexts"],
			"sessions", counts["computer_sessions"], "provider_leases", counts["computer_provider_leases"])
	}
	return nil
}

func claimRowsForProject(db *sql.DB, projectID string) (map[string]int64, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	counts := map[string]int64{}
	for _, table := range claimTables {
		res, err := tx.Exec(`UPDATE `+table+` SET project_id = ? WHERE project_id = ''`, projectID)
		if err != nil {
			return nil, err
		}
		counts[table], _ = res.RowsAffected()
	}
	return counts, tx.Commit()
}

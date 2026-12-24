package main

import (
	"context"
	"database/sql"
	"net/http"

	sdk "github.com/apteva/app-sdk"
)

const folderDeleteBatch = 500

// httpDeleteFolder permanently deletes a folder with everything below it.
// It is a dashboard action: agents delete files through their folder grants.
func (a *App) httpDeleteFolder(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("X-User-ID") == "" {
		httpErr(w, http.StatusForbidden, "authentication required")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	folder, err := validateFolder(r.URL.Query().Get("path"))
	if err != nil || folder == "" || folder == "/" {
		httpErr(w, http.StatusBadRequest, "path must name a folder below the root")
		return
	}
	deleted, err := deleteFolderTree(r.Context(), globalCtx, pid, folder)
	if deleted > 0 {
		// Rows are gone; their bytes follow in the background.
		select {
		case a.cleanupWake <- struct{}{}:
		default:
		}
	}
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if deleted == 0 {
		httpErr(w, http.StatusNotFound, "folder not found")
		return
	}
	httpJSON(w, map[string]any{"path": folder, "deleted": deleted})
}

// deleteFolderTree works in batches so other writers get a turn. Stopping
// halfway leaves the remaining files intact, and repeating finishes the job.
func deleteFolderTree(ctx context.Context, app *sdk.AppCtx, pid, folder string) (int, error) {
	total := 0
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		files, err := deleteFolderBatch(app.AppDB(), pid, folder)
		if err != nil {
			return total, err
		}
		total += len(files)
		for _, f := range files {
			emitFileEvent(app, "file.deleted", f, false)
		}
		if len(files) < folderDeleteBatch {
			return total, nil
		}
	}
}

func deleteFolderBatch(db *sql.DB, pid, folder string) ([]*File, error) {
	catalogMu.Lock()
	defer catalogMu.Unlock()
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	args := append(append([]any{pid}, folderTreeArgs(folder)...), folderDeleteBatch)
	rows, err := tx.Query(`DELETE FROM files WHERE id IN (
 SELECT id FROM files WHERE project_id=? AND deleted_at IS NULL AND `+folderTreeSQL+` LIMIT ?)
 RETURNING `+fileSelectColumns, args...)
	if err != nil {
		return nil, err
	}
	var files []*File
	for rows.Next() {
		f, err := scanFile(rows, false)
		if err != nil {
			rows.Close()
			return nil, err
		}
		files = append(files, f)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	// Queued in the same transaction, so no crash can leave unowned bytes.
	for _, f := range files {
		if _, err := tx.Exec(`INSERT INTO blob_cleanup(object_key) VALUES(?) ON CONFLICT(object_key) DO UPDATE SET not_before=0`, fileObjectKey(f)); err != nil {
			return nil, err
		}
	}
	return files, tx.Commit()
}

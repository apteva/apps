package main

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

func isGigUpload(f *StorageFile) bool {
	return f != nil && f.Source == "gigs-worker" && strings.Contains(f.Folder, "/submissions/") &&
		(isMediaContentType(f.ContentType) || isMediaByExt(f.Name))
}

// An ordinary explicit reindex has no Gigs checksum. Verify queued
// Gigs deliveries again at processing time in case Storage changed.
func matchesGigDelivery(db *sql.DB, pid string, f *StorageFile) bool {
	var hash sql.NullString
	if err := db.QueryRow(`SELECT gig_delivery_sha256 FROM media WHERE project_id=? AND file_id=?`, pid, strconv.FormatInt(f.ID, 10)).Scan(&hash); err != nil {
		return false
	}
	return !hash.Valid || (isGigUpload(f) && f.SHA256 != "" && f.SHA256 == hash.String)
}

func (a *App) toolIndexGigDelivery(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	fid, _ := args["file_id"].(string)
	id, err := strconv.ParseInt(fid, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != fid {
		return nil, errors.New("invalid Storage file ID")
	}
	hash, _ := args["sha256"].(string)
	if b, err := hex.DecodeString(hash); err != nil || len(b) != 32 {
		return nil, errors.New("verified SHA-256 required")
	}
	files, err := newStorageClient().ResolveFiles(context.Background(), pid, []string{fid})
	if err != nil {
		return nil, err
	}
	f := files[fid]
	if !isGigUpload(f) || f.SHA256 != hash {
		return nil, errors.New("Storage file does not match the Gigs upload")
	}
	err = queueGigDelivery(ctx.AppDB(), pid, fid, hash)
	if err != nil {
		return nil, err
	}
	return map[string]any{"file_id": fid, "queued": true}, nil
}

func queueGigDelivery(db *sql.DB, pid, fid, hash string) error {
	res, err := db.Exec(`INSERT INTO media(file_id,project_id,source_sha256,probe_status,probe_error,updated_at,gig_delivery_sha256)
 VALUES (?,?,'','pending','',CURRENT_TIMESTAMP,?)
 ON CONFLICT(file_id) DO UPDATE SET gig_delivery_sha256=excluded.gig_delivery_sha256, index_failures=0,index_retry_at=NULL,
 probe_status=CASE WHEN media.probe_status='ok' AND media.source_sha256=excluded.gig_delivery_sha256 THEN 'ok' ELSE 'pending' END
 WHERE media.project_id=excluded.project_id`, fid, pid, hash)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.New("Storage identity conflict")
	}
	return nil
}

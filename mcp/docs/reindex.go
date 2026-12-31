package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

func (a *App) toolReindexDocumentCtx(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	id, _ := int64Arg(args, "document_id")
	if id <= 0 {
		return nil, errors.New("document_id required")
	}
	d, err := getDocumentWhere(app.AppDB(), "id = ?", id)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return map[string]any{"found": false}, nil
	}
	for _, permission := range []string{"docs.write", "docs.read"} {
		if err := authorizeDocument(ctx, permission, d); err != nil {
			return nil, err
		}
	}
	if err := reindexDocument(ctx, app, d); err != nil {
		return nil, err
	}
	return documentResult(d, 0, false), nil
}

// Only the derived index is mutable. Check the original digest before
// extraction and avoid replacing a concurrently repaired index.
func reindexDocument(ctx context.Context, app *sdk.AppCtx, d *Document) error {
	_, body, err := downloadStoragePDF(app, d.FileID)
	if err != nil {
		return err
	}
	if !strings.EqualFold(d.SHA256, sha256Hex(body)) {
		return errors.New("Storage PDF does not match the original document checksum")
	}
	before := d.TextStatus
	applyPDFText(d, body)
	if before == "ok" && d.TextStatus != "ok" {
		return errors.New("no usable text extracted; existing index preserved")
	}
	pages, err := json.Marshal(nonNilPages(d.Pages))
	if err != nil {
		return err
	}
	res, err := app.AppDB().ExecContext(ctx, `UPDATE documents SET page_count=?, pages_json=?, text_status=?, text_error=?
 WHERE id=? AND file_id=? AND sha256=? AND text_status=?`, d.PageCount, string(pages), d.TextStatus, d.TextError, d.ID, d.FileID, d.SHA256, before)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("document changed during reindex")
	}
	return nil
}

// Process a bounded batch per tick. Retry transient Storage errors, but
// don't repeatedly download a PDF that still cannot be decoded.
func retryFailedDocuments(ctx context.Context, app *sdk.AppCtx) error {
	db := app.AppDB()
	for range 5 {
		var id int64
		var attempts int
		err := db.QueryRowContext(ctx, `SELECT document_id, attempts FROM document_retries ORDER BY attempts, document_id LIMIT 1`).Scan(&id, &attempts)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		d, err := getDocumentWhere(db, "id = ?", id)
		if err != nil {
			return err
		}
		if d != nil && d.TextStatus == "failed" {
			if err := reindexDocument(ctx, app, d); err != nil {
				app.Logger().Warn("document retry failed", "document_id", id, "attempt", attempts+1)
				if attempts < 2 {
					_, err = db.ExecContext(ctx, "UPDATE document_retries SET attempts=attempts+1 WHERE document_id=?", id)
					return err
				}
			}
		}
		if _, err := db.ExecContext(ctx, "DELETE FROM document_retries WHERE document_id=?", id); err != nil {
			return err
		}
	}
	return nil
}

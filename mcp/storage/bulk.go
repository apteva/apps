package main

import (
	"log"
	"net/http"
	"strconv"
)

const bulkFileLimit = 50

type bulkFileRequest struct {
	IDs        []string `json:"ids"`
	Action     string   `json:"action"`
	Folder     string   `json:"folder"`
	Visibility string   `json:"visibility"`
}

type bulkFileResult struct {
	ID    string `json:"id"`
	Error string `json:"error,omitempty"`
}

func (a *App) httpBulkFiles(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	if r.Header.Get("X-User-ID") == "" {
		httpErr(w, http.StatusForbidden, "authentication required")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var body bulkFileRequest
	if err := decodeJSON(r, &body, 16<<10, false); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid bulk request")
		return
	}
	if len(body.IDs) < 1 || len(body.IDs) > bulkFileLimit {
		httpErr(w, http.StatusBadRequest, "select between 1 and 50 files per request")
		return
	}
	ids := make([]int64, 0, len(body.IDs))
	seen := make(map[int64]bool, len(body.IDs))
	for _, value := range body.IDs {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil || id < 1 || seen[id] || strconv.FormatInt(id, 10) != value {
			httpErr(w, http.StatusBadRequest, "file IDs must be unique positive integers")
			return
		}
		ids = append(ids, id)
		seen[id] = true
	}

	// Validate the full request before touching any files.
	field, value := "", ""
	switch body.Action {
	case "delete":
	case "move":
		field = "folder"
		value, err = validateFolder(body.Folder)
		if err != nil || body.Folder == "" {
			httpErr(w, http.StatusBadRequest, "invalid destination folder")
			return
		}
	case "visibility":
		field, value = "visibility", body.Visibility
		if value != "private" && value != "public" {
			httpErr(w, http.StatusBadRequest, "visibility must be private or public")
			return
		}
	default:
		httpErr(w, http.StatusBadRequest, "unknown bulk file action")
		return
	}

	results := make([]bulkFileResult, 0, len(ids))
	for i, id := range ids {
		if r.Context().Err() != nil {
			return
		}
		item := bulkFileResult{ID: body.IDs[i]}
		if body.Action == "delete" {
			// A repeated delete is safe if a prior attempt finished without a response.
			_, err = deleteFile(globalCtx, pid, id, false)
		} else {
			var file *File
			file, err = dbUpdate(globalCtx.AppDB(), pid, id, map[string]any{field: value})
			if err == nil && file == nil {
				item.Error = "File is no longer available"
			}
		}
		if err != nil {
			log.Printf("[storage] bulk %s failed for file %d: %v", body.Action, id, err)
			item.Error = "Storage could not update this file"
		}
		results = append(results, item)
	}
	httpJSON(w, map[string]any{"results": results})
}

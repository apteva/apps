package main

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"modernc.org/sqlite"
)

func init() {
	sqlite.MustRegisterCollationUtf8("storage_natural_name", compareFileNames)
}

func compareFileNames(left, right string) int {
	left, right = strings.ToLower(left), strings.ToLower(right)
	for len(left) > 0 && len(right) > 0 {
		if isNameDigit(left[0]) && isNameDigit(right[0]) {
			a, b := digitPrefix(left), digitPrefix(right)
			x, y := strings.TrimLeft(left[:a], "0"), strings.TrimLeft(right[:b], "0")
			if len(x) != len(y) {
				return len(x) - len(y)
			}
			if cmp := strings.Compare(x, y); cmp != 0 {
				return cmp
			}
			left, right = left[a:], right[b:]
			continue
		}
		if left[0] != right[0] {
			return int(left[0]) - int(right[0])
		}
		left, right = left[1:], right[1:]
	}
	return len(left) - len(right)
}

func isNameDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func digitPrefix(name string) int {
	n := 0
	for n < len(name) && isNameDigit(name[n]) {
		n++
	}
	return n
}

type browsePage struct {
	Folders      []FolderInfo `json:"folders"`
	Files        []browseFile `json:"files"`
	Offset       int          `json:"offset"`
	Total        int          `json:"total"`
	TotalFiles   int          `json:"total_files"`
	TotalFolders int          `json:"total_folders"`
}

type browseFile struct {
	*File
	IDString     string `json:"id_string"`
	HasThumbnail bool   `json:"has_thumbnail"`
}

func (a *App) httpBrowse(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET only")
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
	q := r.URL.Query()
	folder, err := validateFolder(q.Get("folder"))
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit != 50 && limit != 100 {
		limit = 25
	}
	offset, _ := strconv.Atoi(q.Get("offset"))
	// Read pool: a deep page of a large folder sorts the whole folder, and
	// on the single writer connection that held up every upload meanwhile.
	page, err := browseFolder(r.Context(), globalCtx.AppReadDB(), pid, folder, limit, max(0, offset), q.Get("sort") == "name_desc")
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, file := range page.Files {
		if file.Visibility == "public" {
			populateFileURL(file.File)
		}
	}
	httpJSON(w, page)
}

func browseFolder(ctx context.Context, db *sql.DB, project, folder string, limit, offset int, descending bool) (browsePage, error) {
	result := browsePage{Folders: []FolderInfo{}, Files: []browseFile{}}
	// One snapshot keeps totals and entries consistent during uploads and deletes.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	folders, err := dbListChildFolderInfos(tx, project, folder)
	if err != nil {
		return result, err
	}
	const directFiles = " FROM files WHERE project_id = ? AND folder = ? AND deleted_at IS NULL AND name != '.placeholder'"
	if err := tx.QueryRowContext(ctx, "SELECT count(*)"+directFiles, project, folder).Scan(&result.TotalFiles); err != nil {
		return result, err
	}
	result.TotalFolders = len(folders)
	result.Total = result.TotalFolders + result.TotalFiles
	lastOffset := max(0, result.Total-1) / limit * limit
	result.Offset = min(offset/limit*limit, lastOffset)
	if result.Offset < len(folders) {
		slices.SortFunc(folders, func(a, b FolderInfo) int {
			if descending {
				a, b = b, a
			}
			if cmp := compareFileNames(a.Name, b.Name); cmp != 0 {
				return cmp
			}
			return strings.Compare(a.Name, b.Name)
		})
		result.Folders = folders[result.Offset:min(len(folders), result.Offset+limit)]
	}
	remaining := limit - len(result.Folders)
	if remaining == 0 || result.TotalFiles == 0 {
		return result, nil
	}

	order := " ORDER BY name COLLATE storage_natural_name, name COLLATE BINARY, id"
	if descending {
		order = " ORDER BY name COLLATE storage_natural_name DESC, name COLLATE BINARY DESC, id"
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+fileSelectColumns+directFiles+order+" LIMIT ? OFFSET ?",
		project, folder, remaining, max(0, result.Offset-len(folders)))
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		file, err := scanFile(rows, false)
		if err != nil {
			return result, err
		}
		// Browser rows do not need backend object identifiers.
		file.StorageKey = ""
		result.Files = append(result.Files, browseFile{
			File: file, IDString: strconv.FormatInt(file.ID, 10), HasThumbnail: thumbnailKind(file) != "",
		})
	}
	return result, rows.Err()
}

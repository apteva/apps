package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// REST surface — mirror of the MCP tools, used by the SPA and curl.
// The path scheme is:
//
//   /api/repos                                  collection
//   /api/repos/<slug>                           one repo
//   /api/repos/<slug>/tree                      file tree
//   /api/repos/<slug>/files/<path>              read/write/delete one file
//   /api/repos/<slug>/edit                      POST {path, old, new, replace_all}
//   /api/repos/<slug>/multi-edit                POST {path, edits[]}
//   /api/repos/<slug>/move                      POST {from, to}
//   /api/repos/<slug>/grep                      POST {pattern, ...}
//   /api/repos/<slug>/glob                      POST {pattern}
//   /api/repos/<slug>/import                    POST multipart zip OR {url}
//   /api/repos/<slug>/export                    GET zip stream
//   /api/issues                                 all repo issues in project

func (a *App) handleReposCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.httpListRepos(w, r)
	case http.MethodPost:
		a.httpCreateRepo(w, r)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "GET or POST")
	}
}

func (a *App) handleRepoItem(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/repos/")
	if rest == "" {
		httpErr(w, http.StatusBadRequest, "slug required")
		return
	}
	parts := strings.SplitN(rest, "/", 2)
	slug := parts[0]
	tail := ""
	if len(parts) == 2 {
		tail = parts[1]
	}

	switch {
	case tail == "":
		a.httpRepoMeta(w, r, slug)
	case tail == "summary":
		a.httpRepoSummary(w, r, slug)
	case tail == "tree":
		a.httpRepoTree(w, r, slug)
	case strings.HasPrefix(tail, "files/"):
		path := strings.TrimPrefix(tail, "files/")
		a.httpRepoFile(w, r, slug, path)
	case tail == "edit":
		a.httpRepoEdit(w, r, slug)
	case tail == "multi-edit":
		a.httpRepoMultiEdit(w, r, slug)
	case tail == "move":
		a.httpRepoMove(w, r, slug)
	case tail == "glob":
		a.httpRepoGlob(w, r, slug)
	case tail == "grep":
		a.httpRepoGrep(w, r, slug)
	case tail == "import":
		a.httpRepoImport(w, r, slug)
	case tail == "export":
		a.httpRepoExport(w, r, slug)
	case tail == "mark-template":
		a.httpRepoMarkTemplate(w, r, slug)
	case tail == "unmark-template":
		a.httpRepoUnmarkTemplate(w, r, slug)
	case tail == "fork":
		a.httpRepoFork(w, r, slug)
	case tail == "issues":
		a.httpRepoIssuesCollection(w, r, slug)
	case strings.HasPrefix(tail, "issues/"):
		a.httpRepoIssueItem(w, r, slug, strings.TrimPrefix(tail, "issues/"))
	case strings.HasPrefix(tail, "dev/") || tail == "dev":
		a.httpRepoDev(w, r, slug, strings.TrimPrefix(tail, "dev/"))
	case tail == "runs" || strings.HasPrefix(tail, "runs/"):
		a.httpRepoRuns(w, r, slug, strings.TrimPrefix(strings.TrimPrefix(tail, "runs"), "/"))
	case strings.HasPrefix(tail, "git/") || tail == "git":
		a.httpRepoGit(w, r, slug, strings.TrimPrefix(tail, "git/"))
	case strings.HasPrefix(tail, "version/") || tail == "version":
		a.httpRepoVersion(w, r, slug, strings.TrimPrefix(tail, "version/"))
	default:
		httpErr(w, http.StatusNotFound, "no such resource")
	}
}

// ─── Collection ────────────────────────────────────────────────────

func (a *App) httpListRepos(w http.ResponseWriter, r *http.Request) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	includeArchived := r.URL.Query().Get("archived") == "1" || r.URL.Query().Get("archived") == "true"
	q := r.URL.Query().Get("q")
	repos, err := dbListRepos(globalCtx.AppDB(), pid, includeArchived, q)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"repositories": repos, "count": len(repos)})
}

func (a *App) httpCreateRepo(w http.ResponseWriter, r *http.Request) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var body struct {
		Name           string `json:"name"`
		Slug           string `json:"slug"`
		Framework      string `json:"framework"`
		Description    string `json:"description"`
		WorkspaceImage string `json:"workspace_image"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	repo, err := dbCreateRepo(globalCtx.AppDB(), pid, CreateRepoInput{
		Name:           body.Name,
		Slug:           body.Slug,
		Framework:      body.Framework,
		Description:    body.Description,
		WorkspaceImage: body.WorkspaceImage,
	})
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	repoStore := a.storeFor(repo)
	if err := repoStore.CreateRepo(repo.Slug); err != nil {
		_ = dbHardDeleteRepo(globalCtx.AppDB(), pid, repo.Slug)
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	count, err := applyTemplate(repoStore, repo.Slug, repo.Framework)
	if err != nil {
		_ = repoStore.DropRepo(repo.Slug)
		_ = dbHardDeleteRepo(globalCtx.AppDB(), pid, repo.Slug)
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if count > 0 {
		_ = dbRecordImport(globalCtx.AppDB(), repo.ID, "template:"+repo.Framework)
	}
	if err := a.ensureNativeRevision(repo); err != nil {
		_ = repoStore.DropRepo(repo.Slug)
		_ = dbHardDeleteRepo(globalCtx.AppDB(), pid, repo.Slug)
		httpErr(w, http.StatusInternalServerError, "initialize native version control: "+err.Error())
		return
	}
	if globalCtx != nil {
		globalCtx.Emit("repo.added", map[string]any{
			"id": repo.ID, "slug": repo.Slug, "name": repo.Name, "framework": repo.Framework,
		})
	}
	httpJSON(w, map[string]any{"repository": repo, "files_created": count})
}

// ─── One repo ─────────────────────────────────────────────────────

func (a *App) httpRepoMeta(w http.ResponseWriter, r *http.Request, slug string) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	switch r.Method {
	case http.MethodGet:
		repo, err := dbGetRepoBySlug(globalCtx.AppDB(), pid, slug)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if repo == nil {
			httpErr(w, http.StatusNotFound, "repo not found")
			return
		}
		repoStore := a.storeFor(repo)
		files, _ := repoStore.List(slug, "", true)
		size, _ := repoStore.TotalSize(slug)
		httpJSON(w, map[string]any{
			"repository": repo, "file_count": len(files), "total_size": size,
		})
	case http.MethodPatch:
		var body repoMetadataPatch
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			httpErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		repo, err := dbPatchRepoMetadata(globalCtx.AppDB(), pid, slug, body)
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if globalCtx != nil && repo != nil {
			globalCtx.Emit("repo.updated", map[string]any{
				"id": repo.ID, "slug": repo.Slug, "name": repo.Name, "framework": repo.Framework,
			})
		}
		httpJSON(w, map[string]any{"repository": repo})
	case http.MethodDelete:
		_, err := requireRepoSlug(globalCtx, pid, slug)
		if err != nil {
			httpErr(w, http.StatusNotFound, err.Error())
			return
		}
		force := r.URL.Query().Get("force") == "1"
		if force {
			if err := a.hardDeleteRepo(globalCtx.AppDB(), pid, slug); err != nil {
				httpErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			if globalCtx != nil {
				globalCtx.Emit("repo.deleted", map[string]any{"slug": slug})
			}
			httpJSON(w, map[string]any{"slug": slug, "deleted": true})
			return
		}
		_ = dbArchiveRepo(globalCtx.AppDB(), pid, slug)
		if globalCtx != nil {
			globalCtx.Emit("repo.archived", map[string]any{"slug": slug})
		}
		httpJSON(w, map[string]any{"slug": slug, "archived": true})
	default:
		httpErr(w, http.StatusMethodNotAllowed, "GET, PATCH, or DELETE")
	}
}

// ─── Tree ─────────────────────────────────────────────────────────

func (a *App) httpRepoTree(w http.ResponseWriter, r *http.Request, slug string) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, err := requireRepoSlug(globalCtx, pid, slug)
	if err != nil {
		httpErr(w, http.StatusNotFound, err.Error())
		return
	}
	files, err := listSourceFiles(a.storeFor(repo), slug, "", true, r.URL.Query().Get("include_generated") == "1")
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"files": files, "count": len(files)})
}

// ─── Per-file ─────────────────────────────────────────────────────

func (a *App) httpRepoFile(w http.ResponseWriter, r *http.Request, slug, rawPath string) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, err := requireRepoSlug(globalCtx, pid, slug)
	if err != nil {
		httpErr(w, http.StatusNotFound, err.Error())
		return
	}
	rel, err := normalisePath(rawPath)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	repoStore := a.storeFor(repo)
	switch r.Method {
	case http.MethodGet:
		// Lines + line numbers if ?annotated=1, else raw bytes.
		if r.URL.Query().Get("annotated") == "1" {
			res, err := readWithLineNumbers(repoStore, slug, rel,
				atoiOr(r.URL.Query().Get("offset"), 0),
				atoiOr(r.URL.Query().Get("limit"), 0))
			if err != nil {
				httpErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			httpJSON(w, res)
			return
		}
		body, err := repoStore.Read(slug, rel)
		if err != nil {
			httpErr(w, http.StatusNotFound, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("ETag", `"`+shaOf(body)+`"`)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(body)

	case http.MethodPut:
		r.Body = http.MaxBytesReader(w, r.Body, maxFileBytes())
		body, err := io.ReadAll(r.Body)
		if err != nil {
			status := http.StatusBadRequest
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				status = http.StatusRequestEntityTooLarge
			}
			httpErr(w, status, err.Error())
			return
		}
		meta, err := writeConditional(repoStore, slug, rel, body, strings.Trim(r.Header.Get("If-Match"), `"`), r.Header.Get("If-None-Match") == "*")
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, errRevisionConflict) {
				status = http.StatusConflict
			}
			httpErr(w, status, err.Error())
			return
		}
		emitFileChange(globalCtx, "file.changed", slug, rel)
		httpJSON(w, map[string]any{"file": meta})

	case http.MethodDelete:
		if err := repoStore.DeleteTree(slug, rel); err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		emitFileChange(globalCtx, "file.deleted", slug, rel)
		httpJSON(w, map[string]any{"path": rel, "deleted": true})

	default:
		httpErr(w, http.StatusMethodNotAllowed, "GET, PUT, or DELETE")
	}
}

// ─── Edit / multi-edit ────────────────────────────────────────────

func (a *App) httpRepoEdit(w http.ResponseWriter, r *http.Request, slug string) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, err := requireRepoSlug(globalCtx, pid, slug)
	if err != nil {
		httpErr(w, http.StatusNotFound, err.Error())
		return
	}
	var body struct {
		Path       string `json:"path"`
		OldString  string `json:"old_string"`
		NewString  string `json:"new_string"`
		ReplaceAll bool   `json:"replace_all"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	rel, err := normalisePath(body.Path)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := editFile(a.storeFor(repo), slug, rel, body.OldString, body.NewString, body.ReplaceAll)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	emitFileChange(globalCtx, "file.changed", slug, rel)
	httpJSON(w, res)
}

func (a *App) httpRepoMultiEdit(w http.ResponseWriter, r *http.Request, slug string) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, err := requireRepoSlug(globalCtx, pid, slug)
	if err != nil {
		httpErr(w, http.StatusNotFound, err.Error())
		return
	}
	var body struct {
		Path  string   `json:"path"`
		Edits []EditOp `json:"edits"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	rel, err := normalisePath(body.Path)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := multiEditFile(a.storeFor(repo), slug, rel, body.Edits)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	emitFileChange(globalCtx, "file.changed", slug, rel)
	httpJSON(w, res)
}

// ─── Move / glob / grep ───────────────────────────────────────────

func (a *App) httpRepoMove(w http.ResponseWriter, r *http.Request, slug string) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, err := requireRepoSlug(globalCtx, pid, slug)
	if err != nil {
		httpErr(w, http.StatusNotFound, err.Error())
		return
	}
	var body struct{ From, To string }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	from, err := normalisePath(body.From)
	if err != nil {
		httpErr(w, http.StatusBadRequest, "from: "+err.Error())
		return
	}
	to, err := normalisePath(body.To)
	if err != nil {
		httpErr(w, http.StatusBadRequest, "to: "+err.Error())
		return
	}
	moved, err := a.storeFor(repo).Move(slug, from, to)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if globalCtx != nil {
		globalCtx.Emit("file.renamed", map[string]any{
			"slug": slug, "from": from, "to": to, "count": len(moved),
		})
	}
	httpJSON(w, map[string]any{"moved": moved, "count": len(moved)})
}

func (a *App) httpRepoGlob(w http.ResponseWriter, r *http.Request, slug string) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, err := requireRepoSlug(globalCtx, pid, slug)
	if err != nil {
		httpErr(w, http.StatusNotFound, err.Error())
		return
	}
	var body struct {
		Pattern          string
		Limit            int
		IncludeGenerated bool
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	matches, err := globRepoWithOptions(a.storeFor(repo), slug, body.Pattern, body.IncludeGenerated, body.Limit)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpJSON(w, map[string]any{"paths": matches, "count": len(matches)})
}

func (a *App) httpRepoGrep(w http.ResponseWriter, r *http.Request, slug string) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, err := requireRepoSlug(globalCtx, pid, slug)
	if err != nil {
		httpErr(w, http.StatusNotFound, err.Error())
		return
	}
	var body struct {
		Pattern          string `json:"pattern"`
		Path             string `json:"path"`
		FilePattern      string `json:"file_pattern"`
		Regex            bool   `json:"regex"`
		IgnoreCase       bool   `json:"ignore_case"`
		Context          int    `json:"context"`
		Limit            int    `json:"limit"`
		OutputMode       string `json:"output_mode"`
		MatchesPerFile   int    `json:"matches_per_file"`
		IncludeGenerated bool   `json:"include_generated"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	o := GrepOptions{
		Pattern:          body.Pattern,
		Path:             body.Path,
		FilePattern:      body.FilePattern,
		Regex:            body.Regex,
		IgnoreCase:       body.IgnoreCase,
		Context:          body.Context,
		Limit:            body.Limit,
		OutputMode:       body.OutputMode,
		MatchesPerFile:   body.MatchesPerFile,
		IncludeGenerated: body.IncludeGenerated,
	}
	if o.Path != "" {
		clean, err := normalisePath(o.Path)
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		o.Path = clean
	}
	res, err := grepRepo(a.storeFor(repo), slug, o)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpJSON(w, res)
}

// ─── Import / export ──────────────────────────────────────────────

func (a *App) httpRepoExport(w http.ResponseWriter, r *http.Request, slug string) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, err := requireRepoSlug(globalCtx, pid, slug)
	if err != nil {
		httpErr(w, http.StatusNotFound, err.Error())
		return
	}
	if r.URL.Query().Get("snapshot_id") != "" {
		a.serveSourceSnapshot(w, r, repo)
		return
	}
	if err := writeZip(w, a.storeFor(repo), slug); err != nil {
		// Headers already written; the client gets a truncated zip
		// which they'll catch via CRC. Log + move on.
		globalCtx.Logger().Warn("export zip", "slug", slug, "err", err)
	}
}

func (a *App) httpRepoImport(w http.ResponseWriter, r *http.Request, slug string) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, err := requireRepoSlug(globalCtx, pid, slug)
	if err != nil {
		httpErr(w, http.StatusNotFound, err.Error())
		return
	}
	limits := currentImportLimits()
	r.Body = http.MaxBytesReader(w, r.Body, limits.CompressedBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		httpErr(w, http.StatusBadRequest, "not a valid zip")
		return
	}
	count, err := readZipInto(a.storeFor(repo), slug, zr)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = dbRecordImport(globalCtx.AppDB(), repo.ID, "zip")
	globalCtx.Emit("repo.imported", map[string]any{"slug": slug})
	httpJSON(w, map[string]any{"files_imported": count})
}

// ─── Helpers ──────────────────────────────────────────────────────

func requireRepoSlug(_ any, pid, slug string) (*Repo, error) {
	if globalCtx == nil {
		return nil, errors.New("not mounted")
	}
	if slug == "" {
		return nil, errors.New("slug required")
	}
	r, err := dbGetRepoBySlug(globalCtx.AppDB(), pid, slug)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, fmt.Errorf("repository %q not found", slug)
	}
	return r, nil
}

func atoiOr(s string, def int) int {
	if s == "" {
		return def
	}
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return def
		}
		n = n*10 + int(c-'0')
	}
	return n
}

func httpJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func httpErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": msg})
}

// ─── Issues ───────────────────────────────────────────────────────

func (a *App) httpIssuesCollection(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	state := r.URL.Query().Get("state")
	status := r.URL.Query().Get("status")
	if state == "" {
		state = "all"
	}
	if status == "" {
		status = "all"
	}
	total := 0
	issues, err := dbSearchIssues(globalCtx.AppDB(), pid, IssueListOptions{
		RepoSlug: r.URL.Query().Get("repo"),
		State:    state,
		Status:   status,
		Type:     r.URL.Query().Get("type"),
		Priority: r.URL.Query().Get("priority"),
		Assignee: r.URL.Query().Get("assignee"),
		Q:        r.URL.Query().Get("q"),
		Limit:    atoiOr(r.URL.Query().Get("limit"), 100),
		Offset:   atoiOr(r.URL.Query().Get("offset"), 0), Total: &total,
	})
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"issues": issues, "count": len(issues), "total": total, "offset": max(0, atoiOr(r.URL.Query().Get("offset"), 0))})
}

func (a *App) httpRepoIssuesCollection(w http.ResponseWriter, r *http.Request, slug string) {
	pid, repo, ok := a.httpIssueRepo(w, r, slug)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		state := r.URL.Query().Get("state")
		status := r.URL.Query().Get("status")
		if status == "" {
			status = "all"
		}
		total := 0
		issues, err := dbListIssues(globalCtx.AppDB(), pid, repo.ID, IssueListOptions{
			State:    state,
			Status:   status,
			Type:     r.URL.Query().Get("type"),
			Priority: r.URL.Query().Get("priority"),
			Assignee: r.URL.Query().Get("assignee"),
			Q:        r.URL.Query().Get("q"),
			Limit:    atoiOr(r.URL.Query().Get("limit"), 100),
			Offset:   atoiOr(r.URL.Query().Get("offset"), 0), Total: &total,
		})
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		httpJSON(w, map[string]any{"issues": issues, "count": len(issues), "total": total, "offset": max(0, atoiOr(r.URL.Query().Get("offset"), 0))})
	case http.MethodPost:
		var body IssueCreateInput
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			httpErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		iss, err := dbCreateIssue(globalCtx.AppDB(), pid, repo, func() IssueCreateInput { body.CreatedBy = httpActor(r); return body }())
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		emitIssueEvent(globalCtx, "issue.created", repo, iss)
		httpJSON(w, map[string]any{"issue": iss})
	default:
		httpErr(w, http.StatusMethodNotAllowed, "GET or POST")
	}
}

func (a *App) httpRepoIssueItem(w http.ResponseWriter, r *http.Request, slug, rest string) {
	pid, repo, ok := a.httpIssueRepo(w, r, slug)
	if !ok {
		return
	}
	parts := strings.SplitN(strings.Trim(rest, "/"), "/", 2)
	n := atoiOr(parts[0], 0)
	if n <= 0 {
		httpErr(w, http.StatusBadRequest, "issue number required")
		return
	}
	action := ""
	if len(parts) == 2 {
		action = parts[1]
	}
	iss, err := dbGetIssueByNumber(globalCtx.AppDB(), pid, repo.ID, n)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if iss == nil {
		httpErr(w, http.StatusNotFound, "issue not found")
		return
	}

	switch action {
	case "":
		switch r.Method {
		case http.MethodGet:
			if r.URL.Query().Get("summary") == "1" {
				httpJSON(w, map[string]any{"issue": issueCardData(iss)})
				return
			}
			detail, err := dbGetIssueDetailPage(globalCtx.AppDB(), pid, repo.ID, n, atoiOr(r.URL.Query().Get("history_offset"), 0), 200)
			if err != nil {
				httpErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			httpJSON(w, detail)
		case http.MethodPatch:
			var body IssuePatch
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				httpErr(w, http.StatusBadRequest, "invalid JSON")
				return
			}
			body.Actor = httpActor(r)
			updated, err := dbUpdateIssue(globalCtx.AppDB(), iss, body)
			if err != nil {
				httpErr(w, http.StatusBadRequest, err.Error())
				return
			}
			emitIssueEvent(globalCtx, "issue.updated", repo, updated)
			httpJSON(w, map[string]any{"issue": updated})
		default:
			httpErr(w, http.StatusMethodNotAllowed, "GET or PATCH")
		}
	case "comments":
		if r.Method != http.MethodPost {
			httpErr(w, http.StatusMethodNotAllowed, "POST")
			return
		}
		var body struct {
			Author string `json:"author"`
			Body   string `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			httpErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		comment, err := dbAddIssueComment(globalCtx.AppDB(), iss.ID, httpActor(r), body.Body)
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		refreshed, _ := dbGetIssueByID(globalCtx.AppDB(), iss.ID)
		emitIssueEvent(globalCtx, "issue.commented", repo, refreshed)
		httpJSON(w, map[string]any{"comment": comment, "issue": refreshed})
	case "claim", "release":
		if r.Method != http.MethodPost {
			httpErr(w, http.StatusMethodNotAllowed, "POST")
			return
		}
		owner, label, err := httpIssueClaimant(r)
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		var outcome *IssueClaimOutcome
		if action == "claim" {
			outcome, err = dbClaimIssue(globalCtx.AppDB(), iss.ID, owner, label)
		} else {
			outcome, err = dbReleaseIssueClaim(globalCtx.AppDB(), iss.ID, owner, label)
		}
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if outcome.Changed {
			topic := "issue.claimed"
			if action == "release" {
				topic = "issue.claim_released"
			}
			emitIssueEvent(globalCtx, topic, repo, outcome.Issue)
		}
		httpJSON(w, outcome)
	case "close":
		if r.Method != http.MethodPost {
			httpErr(w, http.StatusMethodNotAllowed, "POST")
			return
		}
		var body struct {
			Resolution  string `json:"resolution"`
			StateReason string `json:"state_reason"`
			Actor       string `json:"actor"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if strings.TrimSpace(body.Resolution) != "" {
			if _, err := dbAddIssueComment(globalCtx.AppDB(), iss.ID, body.Actor, body.Resolution); err != nil {
				httpErr(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		state := issueStateClosed
		status := issueStatusDone
		reason := strings.TrimSpace(body.StateReason)
		if reason == "" {
			reason = issueReasonCompleted
		}
		updated, err := dbUpdateIssue(globalCtx.AppDB(), iss, IssuePatch{State: &state, StateReason: &reason, Status: &status, Actor: httpActor(r)})
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		emitIssueEvent(globalCtx, "issue.closed", repo, updated)
		httpJSON(w, map[string]any{"issue": updated})
	case "reopen":
		if r.Method != http.MethodPost {
			httpErr(w, http.StatusMethodNotAllowed, "POST")
			return
		}
		var body struct{ Actor string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		state := issueStateOpen
		status := issueStatusTodo
		reason := ""
		updated, err := dbUpdateIssue(globalCtx.AppDB(), iss, IssuePatch{State: &state, StateReason: &reason, Status: &status, Actor: httpActor(r)})
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		emitIssueEvent(globalCtx, "issue.reopened", repo, updated)
		httpJSON(w, map[string]any{"issue": updated})
	case "links/path":
		if r.Method != http.MethodPost {
			httpErr(w, http.StatusMethodNotAllowed, "POST")
			return
		}
		var body struct {
			Path      string `json:"path"`
			LineStart int    `json:"line_start"`
			LineEnd   int    `json:"line_end"`
			Title     string `json:"title"`
			Actor     string `json:"actor"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			httpErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		link, err := issuePathLink(globalCtx.AppDB(), iss, body.Path, body.LineStart, body.LineEnd, body.Title, httpActor(r))
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		refreshed, _ := dbGetIssueByID(globalCtx.AppDB(), iss.ID)
		emitIssueEvent(globalCtx, "issue.linked", repo, refreshed)
		httpJSON(w, map[string]any{"link": link, "issue": refreshed})
	default:
		httpErr(w, http.StatusNotFound, "no such issue action: "+action)
	}
}

func httpIssueClaimant(r *http.Request) (string, string, error) {
	if subjectType := strings.TrimSpace(r.Header.Get("X-Apteva-Subject-Type")); subjectType != "" {
		subjectID := strings.TrimSpace(r.Header.Get("X-Apteva-Subject-ID"))
		if subjectID == "" {
			return "", "", errors.New("authenticated subject id missing")
		}
		label := strings.TrimSpace(r.Header.Get("X-Apteva-Subject-Email"))
		return normaliseClaimant("user:"+subjectType+":"+subjectID, label)
	}
	var body struct {
		Label string `json:"label"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		return "", "", errors.New("invalid JSON")
	}
	userID, err := strconv.ParseInt(strings.TrimSpace(r.Header.Get("X-User-ID")), 10, 64)
	if err != nil || userID <= 0 {
		return "", "", errors.New("authenticated user id required")
	}
	return normaliseClaimant(fmt.Sprintf("user:%d", userID), body.Label)
}

func (a *App) httpIssueRepo(w http.ResponseWriter, r *http.Request, slug string) (string, *Repo, bool) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return "", nil, false
	}
	repo, err := requireRepoSlug(globalCtx, pid, slug)
	if err != nil {
		httpErr(w, http.StatusNotFound, err.Error())
		return "", nil, false
	}
	return pid, repo, true
}

// ─── Templates / fork ─────────────────────────────────────────────

func (a *App) handleTemplatesList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	includeEmbedded := true
	if v := r.URL.Query().Get("include_embedded"); v == "0" || v == "false" {
		includeEmbedded = false
	}
	out := []TemplateEntry{}
	repos, err := dbListUserTemplates(globalCtx.AppDB(), pid)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, repo := range repos {
		files, _ := a.storeFor(repo).List(repo.Slug, "", true)
		out = append(out, TemplateEntry{
			Kind: "user", Name: repo.Name, Slug: repo.Slug,
			Tagline: repo.TemplateTagline, Icon: repo.TemplateIcon,
			Scope: repo.TemplateScope, FileCount: len(files),
			ProjectID: repo.ProjectID,
		})
	}
	if includeEmbedded {
		for _, name := range embeddedTemplateNames() {
			paths, _ := embeddedReader{}.ListPaths(name)
			out = append(out, TemplateEntry{
				Kind: "embedded", Name: name, Slug: name,
				Tagline: "Built-in " + name + " starter", FileCount: len(paths),
			})
		}
	}
	httpJSON(w, map[string]any{"templates": out, "count": len(out)})
}

func (a *App) httpRepoMarkTemplate(w http.ResponseWriter, r *http.Request, slug string) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var body struct {
		Scope   string `json:"scope"`
		Tagline string `json:"tagline"`
		Icon    string `json:"icon"`
	}
	if r.ContentLength > 0 {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			httpErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
	}
	repo, err := dbSetTemplate(globalCtx.AppDB(), pid, slug, true, body.Scope, body.Tagline, body.Icon)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if globalCtx != nil {
		globalCtx.Emit("template.marked", map[string]any{"slug": slug, "scope": repo.TemplateScope})
	}
	httpJSON(w, map[string]any{"repository": repo})
}

func (a *App) httpRepoUnmarkTemplate(w http.ResponseWriter, r *http.Request, slug string) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, err := dbSetTemplate(globalCtx.AppDB(), pid, slug, false, "", "", "")
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if globalCtx != nil {
		globalCtx.Emit("template.unmarked", map[string]any{"slug": slug})
	}
	httpJSON(w, map[string]any{"repository": repo})
}

func (a *App) httpRepoFork(w http.ResponseWriter, r *http.Request, slug string) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var body struct {
		Name        string `json:"name"`
		Slug        string `json:"slug"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if body.Name == "" {
		httpErr(w, http.StatusBadRequest, "name required")
		return
	}
	res, err := a.toolReposFork(globalCtx, map[string]any{
		"name":        body.Name,
		"slug":        body.Slug,
		"description": body.Description,
		"from_slug":   slug,
		"_project_id": pid,
	})
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpJSON(w, res)
}

// ─── GitHub import (panel-driven) ─────────────────────────────────

// POST /api/github/import — body: {owner, repo, ref?, slug?, framework?}
//
// Same logic as the repos_import_github MCP tool. Surfaced as a REST
// route so the panel can call it without going through the agent's
// MCP gateway.
func (a *App) handleGithubImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST")
		return
	}
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var body struct {
		Owner     string `json:"owner"`
		Repo      string `json:"repo"`
		Ref       string `json:"ref"`
		Slug      string `json:"slug"`
		Framework string `json:"framework"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	res, err := importGitHub(globalCtx, a.store, importGitHubInput{
		Owner:     body.Owner,
		Repo:      body.Repo,
		Ref:       body.Ref,
		Slug:      body.Slug,
		Framework: body.Framework,
		ProjectID: pid,
	})
	if err != nil {
		// Map a known set of error strings to status codes the panel
		// can branch on. Unmatched falls through to 500.
		msg := err.Error()
		switch {
		case strings.Contains(msg, "github not connected"):
			httpErr(w, http.StatusFailedDependency, msg)
		case strings.Contains(msg, "owner and repo are required"):
			httpErr(w, http.StatusBadRequest, msg)
		case strings.Contains(msg, "UNIQUE") || strings.Contains(msg, "duplicate"):
			httpErr(w, http.StatusConflict, msg)
		default:
			httpErr(w, http.StatusInternalServerError, msg)
		}
		return
	}
	httpJSON(w, map[string]any{
		"repository":    res.Repository,
		"file_count":    res.FileCount,
		"bytes_written": res.BytesWritten,
		"source_url":    res.SourceURL,
		"ref":           res.Ref,
	})
}

// GET /api/github/repos — calls list_repos via the bound github
// integration so the panel's import dialog can render a picker. Pass
// query params through (sort, per_page, etc.) so panel-side filters
// reach GitHub directly.
func (a *App) handleGithubReposList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET")
		return
	}
	bound := boundGitIntegrationForSlug(globalCtx, "github")
	if bound == nil || bound.ConnectionID == 0 {
		httpErr(w, http.StatusFailedDependency, "github not connected: bind a github connection on this install first")
		return
	}
	input := map[string]any{}
	if v := r.URL.Query().Get("sort"); v != "" {
		input["sort"] = v
	}
	if v := r.URL.Query().Get("per_page"); v != "" {
		input["per_page"] = v
	} else {
		input["per_page"] = "100"
	}
	if v := r.URL.Query().Get("page"); v != "" {
		input["page"] = v
	}
	res, err := globalCtx.PlatformAPI().ExecuteIntegrationTool(
		bound.ConnectionID,
		bound.ToolFor("list_repos"),
		input,
	)
	if err != nil {
		httpErr(w, http.StatusBadGateway, "list_repos: "+err.Error())
		return
	}
	if !res.Success {
		httpErr(w, http.StatusBadGateway, fmt.Sprintf("github list_repos status=%d", res.Status))
		return
	}
	// Pass the upstream payload through verbatim — a JSON array of
	// repo objects with the fields the panel needs (name, full_name,
	// default_branch, language, private, pushed_at, …).
	w.Header().Set("X-GitHub-Connection-ID", strconv.FormatInt(bound.ConnectionID, 10))
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(res.Data)
}

// ─── dev runtime (panel-driven) ────────────────────────────────────

// /api/repos/<slug>/dev/{start,stop,status,device,devices,stream,log}
func (a *App) httpRepoDev(w http.ResponseWriter, r *http.Request, slug, action string) {
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, err := requireRepoSlug(globalCtx, pid, slug)
	if err != nil {
		httpErr(w, http.StatusNotFound, err.Error())
		return
	}
	switch action {
	case "execution":
		a.httpExecutionPermission(w, r, repo)
	case "start":
		if r.Method != http.MethodPost {
			httpErr(w, http.StatusMethodNotAllowed, "POST")
			return
		}
		var body struct {
			Framework string `json:"framework"`
			RunCmd    string `json:"run_cmd"`
			EnvJSON   string `json:"env_json"`

			DeviceType string `json:"device_type"`
			Image      string `json:"image"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if a.dev == nil {
			httpErr(w, http.StatusInternalServerError, "dev runtime not initialised")
			return
		}
		dr, err := a.dev.startDevRunContext(r.Context(), globalCtx, startDevInput{
			ProjectID: pid, Repo: repo,
			Framework: body.Framework, RunCmd: body.RunCmd, EnvJSON: body.EnvJSON,
			DeviceType: body.DeviceType, DeviceImage: body.Image,
		})
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		emitDevEvent(globalCtx, repo, dr)
		httpJSON(w, map[string]any{"dev_run": dr})
	case "stop":
		if r.Method != http.MethodPost {
			httpErr(w, http.StatusMethodNotAllowed, "POST")
			return
		}
		if a.dev != nil {
			if err := a.dev.stopDevRun(globalCtx, pid, repo.ID); err != nil {
				httpErr(w, http.StatusConflict, err.Error())
				return
			}
		}
		dr, _ := dbGetDevRun(globalCtx.AppDB(), pid, repo.ID)
		emitDevEvent(globalCtx, repo, dr)
		httpJSON(w, map[string]any{"stopped": true})
	case "status", "":
		if r.Method != http.MethodGet {
			httpErr(w, http.StatusMethodNotAllowed, "GET")
			return
		}
		dr, err := dbGetDevRun(globalCtx.AppDB(), pid, repo.ID)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if dr != nil && dr.Runner == workspacesAppName {
			dr, err = a.refreshWorkspacePreview(r.Context(), globalCtx, repo, dr)
			if err != nil {
				httpErr(w, 502, err.Error())
				return
			}
		}
		httpJSON(w, map[string]any{"dev_run": dr})
	case "device":
		a.httpSimDevice(w, r, repo)
	case "devices":
		a.httpSimDevices(w, r, repo)
	case "stream":
		a.httpSimStream(w, r, repo)
	case "log":
		a.httpRepoDevLog(w, r, pid, repo)
	default:
		httpErr(w, http.StatusNotFound, "no such dev action: "+action)
	}
}

// httpRepoDevLog serves the dev run's log file. ?follow=1 streams via
// SSE so the panel's EventSource can render lines as they appear; the
// default response is a plain-text tail of the last `tail` lines (or
// 200 by default), matching the deploy app's deploy_logs REST shape.
func (a *App) httpRepoDevLog(w http.ResponseWriter, r *http.Request, pid string, repo *Repo) {
	dr, err := dbGetDevRun(globalCtx.AppDB(), pid, repo.ID)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if dr != nil && dr.Runner == workspacesAppName {
		a.httpWorkspacePreviewLogs(w, r, dr)
		return
	}
	if dr == nil || dr.LogPath == "" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(""))
		return
	}
	if r.URL.Query().Get("follow") == "1" {
		streamLogSSE(w, r, dr.LogPath)
		return
	}
	tail := atoiOr(r.URL.Query().Get("tail"), 200)
	body, _ := tailFile(dr.LogPath, tail)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(body))
}

// streamLogSSE emits the file's current contents (last 200 lines) and
// then polls every 200ms for new bytes, pushing each new chunk as a
// `data:` SSE event. Closes when the request context is cancelled
// (panel closed the EventSource). Cheap: one short read per tick, no
// inotify, no fanout — there's at most one viewer per dev run in
// practice.
func streamLogSSE(w http.ResponseWriter, r *http.Request, path string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		httpErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	f, err := os.Open(path)
	if err != nil {
		writeSSEEvent(w, "error", err.Error())
		flusher.Flush()
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return
	}
	id := filepath.Base(path)
	offset := max(int64(0), info.Size()-64*1024)
	if last := r.Header.Get("Last-Event-ID"); strings.HasPrefix(last, id+":") {
		if parsed, e := strconv.ParseInt(strings.TrimPrefix(last, id+":"), 10, 64); e == nil && parsed >= 0 && parsed <= info.Size() {
			offset = parsed
		}
	}
	_, _ = f.Seek(offset, io.SeekStart)
	buf := make([]byte, 16*1024)
	send := func() {
		for {
			n, e := f.Read(buf)
			if n > 0 {
				offset += int64(n)
				fmt.Fprintf(w, "id: %s:%d\n", id, offset)
				writeSSE(w, string(buf[:n]))
				flusher.Flush()
			}
			if e != nil || n == 0 {
				return
			}
		}
	}
	send()
	lastMod := info.ModTime()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
			if now, e := f.Stat(); e == nil {
				if now.Size() < offset || (now.Size() <= offset && !now.ModTime().Equal(lastMod)) {
					offset = 0
					_, _ = f.Seek(0, io.SeekStart)
					writeSSEEvent(w, "reset", "")
					flusher.Flush()
				}
				lastMod = now.ModTime()
			}
			send()
		}
	}
}

func writeSSE(w http.ResponseWriter, payload string) {
	for _, line := range strings.Split(payload, "\n") {
		_, _ = fmt.Fprintf(w, "data: %s\n", line)
	}
	_, _ = fmt.Fprint(w, "\n")
}

func writeSSEEvent(w http.ResponseWriter, event, payload string) {
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload)
}

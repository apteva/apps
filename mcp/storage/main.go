// Storage v0.6 — file storage with pluggable backend (disk or
// S3-compatible), virtual folders, signed URLs, dedup.
//
// Legacy blob layout (key, identical on both backends):
//
//	<sha256[:2]>/<storage_key>
//
// Disk: relative to blobsDir (filesystem path). S3: bucket-relative
// object key. The two-byte hex prefix exists for the disk's benefit
// (avoids 1M files in one directory) and is harmless on S3.
//
// Each upload writes a fresh storage_key. New rows also persist the complete
// backend object key so learning a checksum later never relocates bytes.
package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

// ─── Manifest ──────────────────────────────────────────────────────

//go:embed apteva.yaml
var manifestYAML []byte

type App struct {
	sweepCancel context.CancelFunc
	sweepDone   chan struct{}
	cleanupWake chan struct{} // objects to remove after a folder delete
}

func (a *App) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest(manifestYAML)
	if err != nil {
		panic("invalid embedded manifest: " + err.Error())
	}
	return *m
}

func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx.AppDB() == nil {
		return errors.New("storage requires a db block")
	}
	globalCtx = ctx

	// Resolve the configured backend (disk by default, s3 when wired
	// via the install's config_schema). Boot fails loud here when s3
	// creds are missing — better than silently routing writes to the
	// wrong place.
	be, err := initBackend(ctx)
	if err != nil {
		return fmt.Errorf("init backend: %w", err)
	}
	if err := verifyBackendIdentity(ctx, be); err != nil {
		return err
	}
	globalBackend = be

	// uploads scratch + (for disk) blobs root always live on the
	// local FS — uploads.go stitches parts there before handing the
	// final blob to the backend. On s3 installs the blobs dir is
	// effectively empty (only used as a transient stitch target);
	// keeping the mkdir keeps boot simple.
	if err := os.MkdirAll(blobsDir(ctx), 0755); err != nil {
		return fmt.Errorf("mkdir blobs: %w", err)
	}
	if err := os.MkdirAll(uploadsDir(ctx), 0755); err != nil {
		return fmt.Errorf("mkdir uploads: %w", err)
	}
	if err := recoverStorageState(ctx); err != nil {
		return err
	}
	// Queue a bounded repair batch on every boot. The durable job table keeps
	// this idempotent and the periodic sweeper advances through the remainder.
	enqueueChecksumScan(ctx, checksumScanBatch)
	ctx.Logger().Info("storage mounted",
		"scope_project_id", os.Getenv("APTEVA_PROJECT_ID"),
		"backend", be.Kind(),
		"blobs_dir", blobsDir(ctx),
		"uploads_dir", uploadsDir(ctx))

	// Background sweeper for stale upload sessions. Runs once on
	// boot (so a restart immediately reclaims anything older than
	// the TTL) and then on the configured interval. Goroutine has
	// exits when OnUnmount cancels the lifecycle context.
	sweepCtx, cancel := context.WithCancel(context.Background())
	a.sweepCancel = cancel
	a.sweepDone = make(chan struct{})
	a.cleanupWake = make(chan struct{}, 1)
	checksumDone := make(chan struct{})
	go func() {
		defer close(checksumDone)
		runChecksumWorker(sweepCtx, ctx)
	}()
	go func() {
		defer close(a.sweepDone)
		defer func() { <-checksumDone }()
		prepareBrowserUpload(sweepCtx, ctx, "")
		sweepBlobCleanup(ctx)
		pruneFileChanges(ctx, time.Now())
		sweepStaleUploads(ctx)
		sweepStalePendingUploads(ctx)
		pruneThumbnailCache(ctx, thumbnailCacheMax)
		enqueueChecksumScan(ctx, checksumScanBatch)
		interval := configuredSweepInterval(ctx)
		ctx.Logger().Info("upload sweeper started",
			"interval", interval.String(),
			"ttl", configuredUploadIdleTTL(ctx).String(),
		)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-sweepCtx.Done():
				return
			case <-a.cleanupWake:
				drainBlobCleanup(sweepCtx, ctx)
				continue
			case <-t.C:
			}
			prepareBrowserUpload(sweepCtx, ctx, "")
			sweepBlobCleanup(ctx)
			pruneFileChanges(ctx, time.Now())
			sweepStaleUploads(ctx)
			sweepStalePendingUploads(ctx)
			pruneThumbnailCache(ctx, thumbnailCacheMax)
			enqueueChecksumScan(ctx, checksumScanBatch)
		}
	}()
	return nil
}

func (a *App) OnUnmount(*sdk.AppCtx) error {
	if a.sweepCancel != nil {
		a.sweepCancel()
		<-a.sweepDone
	}
	return nil
}
func (a *App) Channels() []sdk.ChannelFactory    { return nil }
func (a *App) Workers() []sdk.Worker             { return nil }
func (a *App) EventHandlers() []sdk.EventHandler { return nil }

// ─── HTTP routes ────────────────────────────────────────────────────

func (a *App) HTTPRoutes() []sdk.Route {
	return []sdk.Route{
		a.overviewExportRoute(),
		// /files/* dispatches in-handler by method + path tail.
		{Pattern: "/files", Handler: a.handleFilesCollection},
		{Pattern: "/files/", Handler: a.handleFilesItem},
		// Shareable downloads have their own no-auth gateway route. The
		// handler accepts only content reads and still enforces each file's
		// visibility or HMAC signature.
		{Pattern: "/public/files/", Handler: a.handlePublicFilesItem, NoAuth: true},
		// Exact pattern — ServeMux picks this over /files/ for this path.
		// HTTP wrapper around the files_from_url MCP tool so non-MCP
		// callers (ad-hoc scripts shipping a Drive/CDN URL) can have
		// storage fetch the bytes server-side instead of proxying them
		// through the caller.
		{Pattern: "/files/from-url", Handler: a.httpFromURL},
		// Ordered change feed (see changes.go). Exact pattern, like
		// /files/from-url, so it never parses as a file id.
		{Pattern: "/files/changes", Handler: a.httpFileChanges},
		{Pattern: "/files/bulk", Handler: a.httpBulkFiles},
		{Pattern: "/browse", Handler: a.httpBrowse},
		{Pattern: "/folders", Handler: a.handleFolders},
		// Resumable upload protocol (browser-only — not in MCP). See
		// uploads.go for the on-disk session layout + endpoint shapes.
		{Pattern: "/uploads", Handler: a.handleUploadsCollection},
		{Pattern: "/uploads/", Handler: a.handleUploadsItem},
	}
}

// ─── MCP tools ─────────────────────────────────────────────────────

func (a *App) MCPTools() []sdk.Tool {
	return []sdk.Tool{
		{
			Name:        "files_upload",
			Description: "Upload bytes via base64. Args: name, content_base64, folder?, content_type?, tags?, source?, visibility?. Returns {id, url, sha256, was_existing}. was_existing=true only when bytes, name, and folder all match; identical bytes at another destination create a distinct file.",
			InputSchema: schemaObject(map[string]any{
				"name":           map[string]any{"type": "string"},
				"content_base64": map[string]any{"type": "string"},
				"folder":         map[string]any{"type": "string"},
				"content_type":   map[string]any{"type": "string"},
				"tags":           map[string]any{"type": "array"},
				"source":         map[string]any{"type": "string"},
				"visibility":     map[string]any{"type": "string"},
			}, []string{"name", "content_base64"}),
			HandlerCtx: a.toolUploadCtx,
		},
		{
			Name:        "files_get",
			Description: "Fetch metadata for one file. Args: id. Returns {found:true,file:{...}} when present or {found:false,file:null} when missing/deleted.",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}),
			HandlerCtx:  a.toolGetCtx,
		},
		{
			Name:        "files_ensure_checksum",
			Description: "Queue or inspect whole-file SHA-256 verification for one file. Returns checksum_status (pending, running, verified, or failed), sha256, and revision. Idempotent; never moves or replaces the stored object.",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}),
			HandlerCtx:  a.toolEnsureChecksumCtx,
		},
		{
			Name:        "files_get_url",
			Description: "Mint a signed time-limited URL. Args: id, ttl_seconds?, disposition? (inline|attachment), delivery? (apteva|direct|proxy). Proxy streams through Storage without exposing or redirecting to the backend. Omitting delivery uses revocable Storage delivery. Explicit direct links remain valid until their expiry.",
			InputSchema: schemaObject(map[string]any{
				"id":          map[string]any{"type": "integer"},
				"ttl_seconds": map[string]any{"type": "integer"},
				"disposition": map[string]any{"type": "string"},
				"delivery":    map[string]any{"type": "string"},
			}, []string{"id"}),
			HandlerCtx: a.toolGetURLCtx,
		},
		{
			Name:        "files_read",
			Description: "Read a stored file into model context. Returns actual image content for PNG/JPEG/GIF/WebP; rendered PDF pages (including scanned documents); or readable UTF-8 text and DOCX body text. Args: id, pages? (PDF only, 1-based '1-3,5', at most 4, default '1'), offset? (text character offset), max_chars? (text, default 12000, max 60000). Files up to 25 MiB. Check total_pages/truncated/next_offset and read more when needed. Use files_get_content only for lossless bytes consumed by another app.",
			InputSchema: schemaObject(map[string]any{
				"id":        map[string]any{"type": "integer"},
				"pages":     map[string]any{"type": "string"},
				"offset":    map[string]any{"type": "integer", "minimum": 0},
				"max_chars": map[string]any{"type": "integer", "minimum": 1, "maximum": readMaxChars},
			}, []string{"id"}),
			HandlerCtx: a.toolReadCtx,
		},
		{
			Name:        "files_get_content",
			Description: "Fetch the file's bytes inline as base64 (≤25 MB). Use this for cross-sidecar reads where the platform's HTTP-routed signed URL doesn't resolve to the right storage instance — this call goes through the binding (CallAppResult) so it always hits the storage install bound to the caller. For files >25 MB or for handing URLs to third parties (Deepgram, browsers, humans) use files_get_url instead. Args: id. Returns {id, name, content_type, size_bytes, content_base64}.",
			InputSchema: schemaObject(map[string]any{"id": map[string]any{"type": "integer"}}, []string{"id"}),
			HandlerCtx:  a.toolGetContentCtx,
		},
		{
			Name:        "files_search",
			Description: "Filtered list. Args: q?, folder?, content_type?, sha256?, tag?, source?, limit?.",
			InputSchema: schemaObject(map[string]any{
				"q":            map[string]any{"type": "string"},
				"folder":       map[string]any{"type": "string"},
				"content_type": map[string]any{"type": "string"},
				"sha256":       map[string]any{"type": "string"},
				"tag":          map[string]any{"type": "string"},
				"source":       map[string]any{"type": "string"},
				"limit":        map[string]any{"type": "integer"},
				"offset":       map[string]any{"type": "integer"},
			}, nil),
			HandlerCtx: a.toolSearchCtx,
		},
		{
			Name:        "files_list",
			Description: "List files in one folder. Args: folder (default '/'), recursive?, limit?.",
			InputSchema: schemaObject(map[string]any{
				"folder":    map[string]any{"type": "string"},
				"recursive": map[string]any{"type": "boolean"},
				"limit":     map[string]any{"type": "integer"},
				"offset":    map[string]any{"type": "integer"},
			}, nil),
			HandlerCtx: a.toolListCtx,
		},
		{
			Name:        "files_list_folders",
			Description: "List immediate child folders one level under a parent (default '/'). Args: parent?.",
			InputSchema: schemaObject(map[string]any{
				"parent": map[string]any{"type": "string"},
			}, nil),
			HandlerCtx: a.toolListFoldersCtx,
		},
		{
			Name:        "files_create_folder",
			Description: "Create an empty folder by uploading a 0-byte .placeholder file at the given path. Idempotent — silently no-ops if the path already exists. Args: path (e.g. '/raw-footage/2026-05/').",
			InputSchema: schemaObject(map[string]any{
				"path": map[string]any{"type": "string"},
			}, []string{"path"}),
			HandlerCtx: a.toolCreateFolderCtx,
		},
		{
			Name:        "files_rename_folder",
			Description: "Rename or move a virtual folder and all files below it. Args: from, to, merge?. Fails if the destination folder already exists, unless merge=true combines both folders. Example: from='/work/drafts/' to='/archive/drafts/'.",
			InputSchema: schemaObject(map[string]any{
				"from":  map[string]any{"type": "string"},
				"to":    map[string]any{"type": "string"},
				"merge": map[string]any{"type": "boolean"},
			}, []string{"from", "to"}),
			HandlerCtx: a.toolRenameFolderCtx,
		},
		{
			Name:        "files_move",
			Description: "Move and/or rename a file. Args: id, folder?, name?. Requires write access to both the source and destination folders.",
			InputSchema: schemaObject(map[string]any{
				"id":     map[string]any{"type": "integer"},
				"folder": map[string]any{"type": "string"},
				"name":   map[string]any{"type": "string"},
			}, []string{"id"}),
			HandlerCtx: a.toolMoveCtx,
		},
		{
			Name:        "files_set_tags",
			Description: "Replace a file's tags. Args: id, tags (array of strings).",
			InputSchema: schemaObject(map[string]any{
				"id":   map[string]any{"type": "integer"},
				"tags": map[string]any{"type": "array"},
			}, []string{"id", "tags"}),
			HandlerCtx: a.toolSetTagsCtx,
		},
		{
			Name:        "files_set_visibility",
			Description: "Change visibility. Args: id, visibility (private | signed | public).",
			InputSchema: schemaObject(map[string]any{
				"id":         map[string]any{"type": "integer"},
				"visibility": map[string]any{"type": "string"},
			}, []string{"id", "visibility"}),
			HandlerCtx: a.toolSetVisibilityCtx,
		},
		{
			Name:        "files_dedupe_check",
			Description: "Find an existing file by sha256. Args: sha256. Returns {found, file?}.",
			InputSchema: schemaObject(map[string]any{
				"sha256": map[string]any{"type": "string"},
			}, []string{"sha256"}),
			HandlerCtx: a.toolDedupeCtx,
		},
		{
			Name:        "files_delete",
			Description: "Delete a file. Default is hard delete: row removed from the database AND bytes removed from disk. Pass keep_record=true to soft-delete instead — sets deleted_at on the row, leaves bytes on disk (audit-history use cases). Either path emits file.deleted with the pre-delete metadata so subscribers see what went. Args: id, keep_record? (default false).",
			InputSchema: schemaObject(map[string]any{
				"id":          map[string]any{"type": "integer"},
				"keep_record": map[string]any{"type": "boolean"},
			}, []string{"id"}),
			HandlerCtx: a.toolDeleteCtx,
		},
		{
			Name:        "files_from_url",
			Description: "Fetch a remote URL into storage. Args: url, name?, folder?, tags?.",
			InputSchema: schemaObject(map[string]any{
				"url":        map[string]any{"type": "string"},
				"name":       map[string]any{"type": "string"},
				"folder":     map[string]any{"type": "string"},
				"tags":       map[string]any{"type": "array"},
				"visibility": map[string]any{"type": "string", "enum": []string{"private", "signed", "public"}},
			}, []string{"url"}),
			HandlerCtx: a.toolFromURLCtx,
		},
		{
			Name:        "storage_upload_init",
			Description: "Start an agent multipart upload. Args: name, size_bytes, folder?, content_type?, sha256?, tags?, visibility?, source?. Returns upload_id/part_size or was_existing=true when sha256, name, and folder all match. Identical bytes at a different destination create a distinct file.",
			InputSchema: schemaObject(map[string]any{
				"name":         map[string]any{"type": "string"},
				"size_bytes":   map[string]any{"type": "integer"},
				"folder":       map[string]any{"type": "string"},
				"content_type": map[string]any{"type": "string"},
				"sha256":       map[string]any{"type": "string"},
				"tags":         map[string]any{"type": "array"},
				"visibility":   map[string]any{"type": "string"},
				"source":       map[string]any{"type": "string"},
			}, []string{"name", "size_bytes"}),
			HandlerCtx: a.toolUploadInitCtx,
		},
		{
			Name:        "storage_upload_status",
			Description: "Inspect an agent multipart upload session. Args: upload_id. Returns uploaded parts, bytes_uploaded, declared_size, and status.",
			InputSchema: schemaObject(map[string]any{
				"upload_id": map[string]any{"type": "string"},
			}, []string{"upload_id"}),
			HandlerCtx: a.toolUploadStatusCtx,
		},
		{
			Name:        "storage_upload_part",
			Description: "Upload one small base64 chunk to an agent multipart upload session. Args: upload_id, part_number, content_base64. Decoded chunks are capped at 1 MiB; use HTTP uploads for large browser files.",
			InputSchema: schemaObject(map[string]any{
				"upload_id":      map[string]any{"type": "string"},
				"part_number":    map[string]any{"type": "integer"},
				"content_base64": map[string]any{"type": "string"},
			}, []string{"upload_id", "part_number", "content_base64"}),
			HandlerCtx: a.toolUploadPartCtx,
		},
		{
			Name:        "storage_upload_complete",
			Description: "Complete an agent multipart upload after all parts are present. Args: upload_id, sha256?. Validates contiguous parts and final hash, then creates the file row.",
			InputSchema: schemaObject(map[string]any{
				"upload_id": map[string]any{"type": "string"},
				"sha256":    map[string]any{"type": "string"},
			}, []string{"upload_id"}),
			HandlerCtx: a.toolUploadCompleteCtx,
		},
		{
			Name:        "storage_abort_upload",
			Description: "Abort an in-progress multipart upload session. Requires files.write access to its destination folder, removes partial bytes, and emits upload.aborted. Idempotent: aborting an already-removed session returns found=false. Args: id (the upload session id from /uploads init), reason? (free-text label for the audit log).",
			InputSchema: schemaObject(map[string]any{
				"id":     map[string]any{"type": "string"},
				"reason": map[string]any{"type": "string"},
			}, []string{"id"}),
			HandlerCtx: a.toolAbortUploadCtx,
		},
	}
}

func main() { sdk.Run(&App{}) }

// ─── Upload payload decoding ───────────────────────────────────────

// decodeUploadPayload accepts either a plain base64 string (legacy
// path — direct base64 from the agent or an HTTP client) or a
// {"_binary": true, "base64": ..., ...} envelope. The envelope is
// what apteva-core's MCP proxy substitutes when the agent passes a
// blobref://<id> file handle as the argument value (see
// blobs.go RehydrateFileRefs); without unwrapping it here, the
// JSON would fail base64 decode and reject the upload.
func decodeUploadPayload(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "{") && strings.Contains(trimmed, `"_binary"`) {
		var env struct {
			Binary bool   `json:"_binary"`
			Base64 string `json:"base64"`
		}
		if err := json.Unmarshal([]byte(trimmed), &env); err == nil && env.Binary && env.Base64 != "" {
			body, err := base64.StdEncoding.DecodeString(env.Base64)
			if err != nil {
				return nil, fmt.Errorf("invalid base64 in _binary envelope: %w", err)
			}
			return body, nil
		}
	}
	body, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid base64: %w", err)
	}
	return body, nil
}

// ─── Project resolution ────────────────────────────────────────────

func resolveProjectFromArgs(args map[string]any) (string, error) {
	if env := strings.TrimSpace(os.Getenv("APTEVA_PROJECT_ID")); env != "" {
		return env, nil
	}
	if v, ok := args["_project_id"].(string); ok && v != "" {
		return v, nil
	}
	return "", errors.New("project_id missing — pass _project_id when scope=global")
}

func resolveProjectFromRequest(r *http.Request) (string, error) {
	if env := strings.TrimSpace(os.Getenv("APTEVA_PROJECT_ID")); env != "" {
		return env, nil
	}
	if v := r.URL.Query().Get("project_id"); v != "" {
		return v, nil
	}
	return "", errors.New("project_id required in query string when install scope=global")
}

// ─── Domain types ──────────────────────────────────────────────────

type File struct {
	ID             int64    `json:"id"`
	ProjectID      string   `json:"project_id,omitempty"`
	Name           string   `json:"name"`
	Folder         string   `json:"folder"`
	StorageKey     string   `json:"storage_key,omitempty"`
	BackendKey     string   `json:"-"`
	ContentType    string   `json:"content_type,omitempty"`
	SizeBytes      int64    `json:"size_bytes"`
	SHA256         string   `json:"sha256"`
	ChecksumStatus string   `json:"checksum_status"`
	ChecksumError  string   `json:"checksum_error,omitempty"`
	Revision       int64    `json:"revision"`
	UploadedBy     string   `json:"uploaded_by,omitempty"`
	Source         string   `json:"source,omitempty"`
	Tags           []string `json:"tags"`
	Visibility     string   `json:"visibility"`
	// URL — the file's canonical absolute URL. Reachable per the
	// file's visibility:
	//
	//   public  → anyone can fetch (no auth, no signature)
	//   signed  → requires the ?sig=&exp= query the URL was minted
	//             with; agents call files_get_url to get one
	//   private → requires an authenticated request (dashboard
	//             session, API key, or app-install bearer)
	//
	// Same path shape across all three — like S3, where a public
	// bucket's object URL and a presigned URL share the same prefix
	// and only differ in query params. Agents share `url` with
	// external recipients when visibility=public; for signed sharing
	// they call files_get_url and share the returned (signed) form.
	URL       string `json:"url,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

type FolderInfo struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	CreatedAt string `json:"created_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	FileCount int    `json:"file_count"`
	SizeBytes int64  `json:"size_bytes"`
}

// ─── Path / folder normalisation ───────────────────────────────────

// normaliseFolder ensures the folder string is well-formed:
// always starts and ends with "/", no doubled slashes, no segments
// of just "." or "..", root is "/".
func normaliseFolder(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "/"
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	if !strings.HasSuffix(s, "/") {
		s = s + "/"
	}
	// Collapse multiple slashes.
	for strings.Contains(s, "//") {
		s = strings.ReplaceAll(s, "//", "/")
	}
	// Reject path-traversal-ish segments. We don't touch the FS by
	// folder name but rejecting them keeps the data clean and the
	// dashboard breadcrumbs predictable.
	for _, seg := range strings.Split(s, "/") {
		if seg == "." || seg == ".." {
			return "/"
		}
	}
	return s
}

// normaliseFilename strips path separators from the name field —
// the folder column is the only place a slash should ever appear.
func normaliseFilename(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.ReplaceAll(s, "\\", "_")
	if s == "" {
		s = "untitled"
	}
	return s
}

// ─── Tool handlers ─────────────────────────────────────────────────

// toolCreateFolderCtx materialises an empty folder by uploading a
// 0-byte .placeholder file at the requested path. S3-style folders
// only exist when something lives in them; the placeholder is the
// universal trick for "make this folder visible to listings without
// putting real content in it yet".
//
// Idempotent: if the folder already has any file (placeholder or
// otherwise), returns {created: false, path}. The dashboard panel
// has been doing this inline since v0.1; this just exposes the same
// semantics as a proper MCP tool so agents and other apps can call
// it without learning storage's HTTP surface.
func (a *App) toolCreateFolderCtx(c context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	path, err := authorizeFolder(c, "files.write", strArg(args, "path"))
	if err != nil {
		return nil, err
	}
	if path == "" || path == "/" {
		return nil, errors.New("path required (e.g. '/raw/2026-05/')")
	}
	// Idempotency: if any file already lives in this folder, do
	// nothing and report created=false. Cheap sub-second query —
	// the project_id+folder index is the same one /folders walks.
	if hasFiles, err := dbFolderHasFiles(ctx.AppDB(), pid, path); err == nil && hasFiles {
		return map[string]any{"created": false, "path": path}, nil
	}
	in := uploadInput{
		Name:        ".placeholder",
		Folder:      path,
		ContentType: "application/x-empty",
		Source:      "system",
	}
	f, existed, err := saveBytes(ctx, pid, in, []byte{})
	if err != nil {
		return nil, err
	}
	emitFileEvent(ctx, "file.added", f, existed)
	return map[string]any{"created": true, "path": path}, nil
}

func renameFolderArgs(args map[string]any) (string, string, error) {
	from, err := validateFolder(strArg(args, "from"))
	if err != nil {
		return "", "", err
	}
	to, err := validateFolder(strArg(args, "to"))
	if err != nil {
		return "", "", err
	}
	if from == "" || from == "/" {
		return "", "", errors.New("from required and cannot be root")
	}
	if to == "" || to == "/" {
		return "", "", errors.New("to required and cannot be root")
	}
	if from == to {
		return "", "", errors.New("from and to are the same folder")
	}
	if strings.HasPrefix(to, from) {
		return "", "", errors.New("cannot move a folder inside itself")
	}
	return from, to, nil
}

func (a *App) toolRenameFolder(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	from, to, err := renameFolderArgs(args)
	if err != nil {
		return nil, err
	}
	merge, _ := args["merge"].(bool)
	files, err := dbRenameFolderAuthorized(ctx.AppDB(), pid, from, to, merge, nil)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		emitFileEvent(ctx, "file.updated", f, false)
	}
	return map[string]any{
		"from":    from,
		"to":      to,
		"updated": len(files),
	}, nil
}

func (a *App) toolUpload(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return a.toolUploadCtx(context.Background(), ctx, args)
}

func (a *App) toolUploadCtx(c context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	folder, err := authorizeFolder(c, "files.write", strArg(args, "folder"))
	if err != nil {
		return nil, err
	}
	if err = validateVisibility(strArg(args, "visibility")); err != nil {
		return nil, err
	}
	release, err := acquireTransfer(c)
	if err != nil {
		return nil, err
	}
	defer release()
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	name, err := validateFilename(strArg(args, "name"))
	if err != nil {
		return nil, err
	}
	if name == "" {
		return nil, errors.New("name required")
	}
	b64 := strArg(args, "content_base64")
	if b64 == "" {
		return nil, errors.New("content_base64 required")
	}
	maxBytes := min(maxUploadBytes(ctx), 25<<20)
	if int64(len(b64)) > maxUploadRequestBytes(maxBytes) {
		return nil, fmt.Errorf("encoded upload exceeds max_upload_size_mb")
	}
	body, err := decodeUploadPayload(b64)
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("upload exceeds max_upload_size_mb (%d bytes > %d)", len(body), maxBytes)
	}
	in := uploadInput{
		Name:        name,
		Folder:      folder,
		ContentType: strArg(args, "content_type"),
		Tags:        strArrayArg(args, "tags"),
		Source:      strArg(args, "source"),
		Visibility:  strArg(args, "visibility"),
	}
	f, existed, err := saveStream(c, ctx, pid, in, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	emitFileEvent(ctx, "file.added", f, existed)
	return map[string]any{
		"id":           f.ID,
		"url":          absoluteContentURL(ctx, f),
		"sha256":       f.SHA256,
		"size_bytes":   f.SizeBytes,
		"folder":       f.Folder,
		"name":         f.Name,
		"was_existing": existed,
	}, nil
}

func (a *App) toolGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	f, err := dbGetByID(ctx.AppReadDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if f == nil {
		return map[string]any{"file": nil, "found": false}, nil
	}
	return map[string]any{"file": f, "found": true}, nil
}

func (a *App) toolGetURL(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	f, err := dbGetByID(ctx.AppReadDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if f == nil {
		return nil, errors.New("file not found")
	}
	ttl := intArg(args, "ttl_seconds", defaultSignedTTL(ctx))
	if ttl > 7*24*3600 {
		ttl = 7 * 24 * 3600
	}
	if ttl <= 0 {
		ttl = defaultSignedTTL(ctx)
	}
	exp := time.Now().Add(time.Duration(ttl) * time.Second).Unix()

	requestedDisposition, err := parseContentDisposition(strArg(args, "disposition"))
	if err != nil {
		return nil, err
	}
	be := backend()
	delivery := strings.ToLower(strings.TrimSpace(strArg(args, "delivery")))
	if delivery == "" {
		delivery = "apteva"
	}
	if delivery != "apteva" && delivery != "direct" && delivery != "proxy" {
		return nil, badInput(errors.New("delivery must be one of: apteva, direct, proxy"))
	}
	disposition := effectiveContentDisposition(requestedDisposition, f.ContentType)
	options := GetObjectOptions{
		Filename: f.Name, ContentType: f.ContentType, Disposition: disposition,
	}
	if delivery == "proxy" {
		sig := signProxyFile(f.ID, f.ProjectID, exp, disposition)
		url := signedAbsoluteProxyURL(ctx, f, sig, exp, disposition)
		return map[string]any{
			"url": url, "expires_at": exp, "file_id": f.ID,
			"presigned": false, "proxied": true, "delivery": "proxy",
			"disposition": string(disposition),
		}, nil
	}

	if delivery == "direct" && be.Kind() == "s3" {
		key := fileObjectKey(f)
		url, err := be.PresignGet(context.Background(), key, options, time.Duration(ttl)*time.Second)
		if err != nil {
			return nil, fmt.Errorf("presign: %w", err)
		}
		return map[string]any{
			"url":         url,
			"expires_at":  exp,
			"file_id":     f.ID,
			"presigned":   true,
			"proxied":     false,
			"delivery":    "direct",
			"disposition": string(disposition),
		}, nil
	}

	// Disk has no direct backend URL, so an explicit direct request falls
	// back to the stable Apteva route and reports the effective delivery.
	sig := signFile(f.ID, exp)
	// Absolute URL so callers can hand it to third-party services
	// (Deepgram, Cloudinary, plain links shared with humans) without
	// having to know the platform's host. Falls back to relative
	// when public_url isn't configured (dev, no-network installs).
	url := signedAbsoluteURLWithDisposition(ctx, f, sig, exp, disposition)
	return map[string]any{
		"url": url, "expires_at": exp, "file_id": f.ID,
		"presigned": false, "proxied": false, "delivery": "apteva", "disposition": string(disposition),
	}, nil
}

// toolGetContent reads bytes inline and returns them as base64. Built
// for the cross-sidecar case where the platform routes app HTTP paths
// to one storage install but the bound storage is a different one —
// e.g. a project has multiple storage installs and the bills sidecar
// uploaded via the bound storage but its signed-URL fetch lands at
// the wrong instance and 404s. CallAppResult always routes via
// binding, so this tool is the route-correct way to get bytes back.
//
// 25 MB cap matches the multipart upload limit. Larger files should
// use files_get_url + http.GET (the routing fragility is an operator
// problem at that scale; the right fix is to consolidate to one
// storage install per project).
func (a *App) toolGetContent(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	f, err := dbGetByID(ctx.AppReadDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if f == nil {
		return nil, fmt.Errorf("file %d not found", id)
	}

	const maxBytes int64 = 25 << 20
	if f.SizeBytes > maxBytes {
		return nil, fmt.Errorf(
			"file %d is %d bytes, exceeds %d-byte limit for files_get_content; use files_get_url for large files",
			id, f.SizeBytes, maxBytes)
	}

	key := fileObjectKey(f)
	c, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	read, err := backend().OpenObject(c, key, ObjectReadOptions{})
	if err != nil {
		return nil, err
	}
	defer read.Body.Close()
	data, err := io.ReadAll(io.LimitReader(read.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file %d exceeded %d bytes during read", id, maxBytes)
	}

	return map[string]any{
		"id":             f.ID,
		"name":           f.Name,
		"content_type":   f.ContentType,
		"size_bytes":     int64(len(data)),
		"content_base64": base64.StdEncoding.EncodeToString(data),
	}, nil
}

func (a *App) toolSearch(app *sdk.AppCtx, args map[string]any) (any, error) {
	return a.listFilesPage(context.Background(), app, args, false)
}

func (a *App) toolList(app *sdk.AppCtx, args map[string]any) (any, error) {
	return a.listFilesPage(context.Background(), app, args, true)
}

func (a *App) toolListFolders(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	parent := normaliseFolder(strArg(args, "parent"))
	folders, err := dbListChildFolders(ctx.AppReadDB(), pid, parent)
	if err != nil {
		return nil, err
	}
	return map[string]any{"folders": folders, "count": len(folders), "parent": parent}, nil
}

func (a *App) toolMove(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	updates := map[string]any{}
	if v, ok := args["folder"]; ok {
		if s, ok := v.(string); ok {
			updates["folder"] = s
		}
	}
	if v, ok := args["name"]; ok {
		if s, ok := v.(string); ok {
			updates["name"] = s
		}
	}
	if len(updates) == 0 {
		return nil, errors.New("specify folder and/or name")
	}
	f, err := dbUpdate(ctx.AppDB(), pid, id, updates)
	if err != nil {
		return nil, err
	}
	// Fan out file.updated so subscribers (storage panel,
	// media's storageevents.go cascade, FileCard chat attachments)
	// can react instantly. Existed=false because move/rename is
	// always a real change — the dedup short-circuit doesn't apply.
	return map[string]any{"file": f}, nil
}

func (a *App) toolSetTags(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	tags := strArrayArg(args, "tags")
	raw, _ := json.Marshal(tags)
	f, err := dbUpdate(ctx.AppDB(), pid, id, map[string]any{"tags": string(raw)})
	if err != nil {
		return nil, err
	}
	return map[string]any{"file": f}, nil
}

func (a *App) toolSetVisibility(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	vis := visibilityOrDefault(strArg(args, "visibility"))
	if vis == "" {
		return nil, errors.New("visibility must be one of: private, signed, public")
	}
	f, err := dbUpdate(ctx.AppDB(), pid, id, map[string]any{"visibility": vis})
	if err != nil {
		return nil, err
	}
	return map[string]any{"file": f}, nil
}

func (a *App) toolDedupe(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	hash := strings.ToLower(strings.TrimSpace(strArg(args, "sha256")))
	if hash == "" {
		return nil, errors.New("sha256 required")
	}
	f, err := dbFindBySHA(ctx.AppReadDB(), pid, hash)
	if err != nil {
		return nil, err
	}
	if f == nil {
		return map[string]any{"found": false}, nil
	}
	return map[string]any{"found": true, "file": f}, nil
}

func (a *App) toolDelete(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	id := int64Arg(args, "id")
	if id == 0 {
		return nil, errors.New("id required")
	}
	keepRecord := false
	if v, ok := args["keep_record"].(bool); ok {
		keepRecord = v
	}
	hard, err := deleteFile(ctx, pid, id, keepRecord)
	if err != nil {
		return nil, err
	}
	return map[string]any{"deleted": true, "hard": hard}, nil
}

func (a *App) toolFromURL(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return a.toolFromURLCtx(context.Background(), ctx, args)
}

func (a *App) toolFromURLCtx(c context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	folder, err := authorizeFolder(c, "files.write", strArg(args, "folder"))
	if err != nil {
		return nil, err
	}
	if err = validateVisibility(strArg(args, "visibility")); err != nil {
		return nil, err
	}
	u, err := url.Parse(strArg(args, "url"))
	if err != nil {
		return nil, badInput(errors.New("invalid url"))
	}
	if err = validateImportURL(u); err != nil {
		return nil, badInput(err)
	}
	release, err := acquireTransfer(c)
	if err != nil {
		return nil, err
	}
	defer release()
	req, err := http.NewRequestWithContext(c, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Apteva-Storage)")
	req.Header.Set("Accept", "*/*")
	client := importClient(ctx)
	defer client.CloseIdleConnections()
	// One logical import request, including redirects and reading the response.
	// Neither the URL nor credentials belong on AppBus.
	requestID := rand.Text()
	status := 0
	phase := "failed"
	emit := func(state string) {
		if ctx == nil || pid == "" {
			return
		}
		data := map[string]any{"phase": state, "service": "file-import", "request_id": requestID, "status_code": status}
		if trace := sdk.ActivityTrace(c); trace != "" {
			data["trace_id"] = trace
		}
		ctx.EmitWithProject("import.request", pid, data)
	}
	emit("started")
	defer func() { emit(phase) }()
	resp, err := client.Do(req)
	if resp != nil {
		status = resp.StatusCode
	}
	if err != nil {
		return nil, fmt.Errorf("fetch: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("fetch status %d", resp.StatusCode)
	}
	name := strArg(args, "name")
	if name == "" {
		if name = filepath.Base(u.Path); name == "." || name == "/" {
			name = u.Hostname()
		}
	}
	in := uploadInput{Name: name, Folder: folder, ContentType: resp.Header.Get("Content-Type"), Tags: strArrayArg(args, "tags"), Source: "imported", Visibility: strArg(args, "visibility")}
	f, existed, err := saveStream(c, ctx, pid, in, resp.Body)
	if err != nil {
		return nil, err
	}
	phase = "completed"
	emitFileEvent(ctx, "file.added", f, existed)
	return map[string]any{"id": f.ID, "url": absoluteContentURL(ctx, f), "sha256": f.SHA256, "was_existing": existed}, nil
}

// ─── HTTP handlers ─────────────────────────────────────────────────

func (a *App) handleFilesCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.httpListOrSearch(w, r)
	case http.MethodPost:
		a.httpUpload(w, r)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *App) handleFilesItem(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/files/")

	// Direct presigned-upload protocol (Phase 3): /files/init and
	// /files/{upload_id}/finalize live in this path namespace alongside
	// the numeric file_id routes. Try those first; on miss, fall
	// through to the per-file routes below.
	if a.dispatchDirectUpload(w, r, rest) {
		return
	}

	parts := strings.SplitN(rest, "/", 2)
	id, _ := strconv.ParseInt(parts[0], 10, 64)
	if id == 0 {
		httpErr(w, http.StatusBadRequest, "id required")
		return
	}
	tail := ""
	if len(parts) == 2 {
		tail = parts[1]
	}
	// First segment of the tail decides the action — the rest is
	// cosmetic. /files/6/content/foo.mp4 routes to httpServeContent
	// the same as /files/6/content; the trailing filename is for
	// content-sniffers (Twitter cards, OG scrapers, CDN edges) that
	// route by URL path extension regardless of Content-Type header.
	firstSeg := tail
	if i := strings.IndexByte(tail, '/'); i >= 0 {
		firstSeg = tail[:i]
	}
	switch firstSeg {
	case "thumbnail":
		a.httpThumbnail(w, r, id)
	case "content":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			httpErr(w, http.StatusMethodNotAllowed, "GET or HEAD only")
			return
		}
		a.httpServeContent(w, r, id, DispositionInline)
	case "download":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			httpErr(w, http.StatusMethodNotAllowed, "GET or HEAD only")
			return
		}
		a.httpServeContent(w, r, id, DispositionAttachment)
	case "url":
		// POST /files/:id/url — mint a signed time-limited URL.
		// Mirrors the files_get_url MCP tool but available over plain
		// HTTP for callers that aren't speaking MCP (the dashboard,
		// the media app's storageclient, ad-hoc scripts).
		// Body: {ttl_seconds?, delivery?, disposition?}.
		// Response: {url, expires_at, file_id, delivery, disposition}.
		if r.Method != http.MethodPost {
			httpErr(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		a.httpMintSignedURL(w, r, id)
	case "":
		switch r.Method {
		case http.MethodGet:
			a.httpGetMetadata(w, r, id)
		case http.MethodPatch:
			a.httpPatch(w, r, id)
		case http.MethodDelete:
			a.httpDelete(w, r, id)
		default:
			httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	default:
		httpErr(w, http.StatusNotFound, "not found")
	}
}

func (a *App) handlePublicFilesItem(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httpErr(w, http.StatusMethodNotAllowed, "GET or HEAD only")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/public/files/")
	parts := strings.SplitN(rest, "/", 2)
	id, _ := strconv.ParseInt(parts[0], 10, 64)
	if id <= 0 || len(parts) != 2 {
		httpErr(w, http.StatusNotFound, "not found")
		return
	}
	tailParts := strings.SplitN(parts[1], "/", 3)
	tail := tailParts[0]
	var disposition ContentDisposition
	switch tail {
	case "content":
		disposition = DispositionInline
	case "download":
		disposition = DispositionAttachment
	case "proxy":
		if len(tailParts) < 2 {
			httpErr(w, http.StatusNotFound, "not found")
			return
		}
		switch tailParts[1] {
		case "content":
			disposition = DispositionInline
		case "download":
			disposition = DispositionAttachment
		default:
			httpErr(w, http.StatusNotFound, "not found")
			return
		}
		a.httpServeProxy(w, r, id, disposition)
		return
	default:
		httpErr(w, http.StatusNotFound, "not found")
		return
	}
	a.httpServeContent(w, r, id, disposition)
}

// httpMintSignedURL is the HTTP-protocol wrapper around the
// files_get_url MCP tool. Same logic, plain-HTTP envelope. Lets the
// media app (and any non-Go caller) skip the JSON-RPC dance just to
// mint a signed URL.
func (a *App) httpMintSignedURL(w http.ResponseWriter, r *http.Request, id int64) {
	ctx := globalCtx
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var body struct {
		TTLSeconds  int    `json:"ttl_seconds"`
		Delivery    string `json:"delivery"`
		Disposition string `json:"disposition"`
	}
	if err := decodeJSON(r, &body, 1024, true); err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	args := map[string]any{"_project_id": pid, "id": id}
	if body.TTLSeconds > 0 {
		args["ttl_seconds"] = body.TTLSeconds
	}
	if strings.TrimSpace(body.Delivery) != "" {
		args["delivery"] = body.Delivery
	}
	if strings.TrimSpace(body.Disposition) != "" {
		args["disposition"] = body.Disposition
	}
	out, err := a.toolGetURL(ctx, args)
	if err != nil {
		// Reuse toolGetURL's error semantics: not-found → 404.
		if strings.Contains(err.Error(), "not found") {
			httpErr(w, http.StatusNotFound, err.Error())
			return
		}
		httpErr(w, inputStatus(err), err.Error())
		return
	}
	httpJSON(w, out)
}

// httpFromURL is the HTTP-protocol wrapper around the files_from_url
// MCP tool. Same logic, plain-HTTP envelope. Lets non-MCP callers
// (scripts, sibling apps that already speak HTTP) hand storage a URL
// and have it fetch the bytes server-side rather than proxying them
// through the caller's memory.
//
// Body: {url, name?, folder?, tags?, visibility?}.
// Response: {id, url, sha256, was_existing} — same shape as the tool.
func (a *App) httpFromURL(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	ctx := globalCtx
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body, 32*1024, false); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if body == nil {
		body = map[string]any{}
	}
	// Thread the query-string project_id into args so toolFromURL's
	// resolveProjectFromArgs path finds it on global-scope installs —
	// same reason httpUpload does this for its JSON body.
	body["_project_id"] = pid
	out, err := a.toolFromURLCtx(context.WithValue(r.Context(), actorContextKey{}, requestActor(r)), ctx, body)
	if err != nil {
		if errors.Is(err, errInternalImportForbidden) {
			httpErr(w, http.StatusForbidden, err.Error())
			return
		}
		// Match toolFromURL error semantics: upstream-status / url-required
		// errors are caller mistakes (400), everything else is a 500.
		msg := err.Error()
		if strings.Contains(msg, "status 4") {
			httpErr(w, http.StatusBadRequest, msg)
			return
		}
		httpErr(w, inputStatus(err), msg)
		return
	}
	httpJSON(w, out)
}

func (a *App) handleFolders(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPatch {
		a.httpRenameFolder(w, r)
		return
	}
	if r.Method == http.MethodDelete {
		a.httpDeleteFolder(w, r)
		return
	}
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ctx := globalCtx
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// format=picker returns the {items:[{id,label,parent}]} envelope
	// the dashboard's permission tree-picker expects (per the
	// list_endpoint convention in app-sdk's ResourceDecl). Without
	// the param, behavior is the original "list child folders of
	// `parent`" — used by the storage-panel UI.
	if r.URL.Query().Get("format") == "picker" {
		items, err := dbAllFoldersAsPickerTree(ctx.AppReadDB(), pid)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		httpJSON(w, map[string]any{"items": items})
		return
	}
	parent := normaliseFolder(r.URL.Query().Get("parent"))
	folderDetails, err := dbListChildFolderInfos(ctx.AppReadDB(), pid, parent)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	folders := make([]string, 0, len(folderDetails))
	for _, f := range folderDetails {
		folders = append(folders, f.Name)
	}
	httpJSON(w, map[string]any{
		"folders":        folders,
		"folder_details": folderDetails,
		"parent":         parent,
	})
}

func (a *App) httpRenameFolder(w http.ResponseWriter, r *http.Request) {
	ctx := globalCtx
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body, 32*1024, false); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	body["_project_id"] = pid
	out, err := a.toolRenameFolder(ctx, body)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, errFolderExists) {
			code = http.StatusConflict
		}
		httpErr(w, code, err.Error())
		return
	}
	if out.(map[string]any)["updated"] == 0 {
		httpErr(w, http.StatusNotFound, "folder not found")
		return
	}
	httpJSON(w, out)
}

// dbAllFoldersAsPickerTree returns every folder in the project as a
// flat list of {id, label, parent} rows the dashboard's tree picker
// stitches into a tree. ID is a complete resource string ("folder/x/y")
// so the operator's selection becomes a grant.resource directly.
//
// Folders are derived from files.folder; we don't store empty folders
// today, which is fine — operators don't need to grant access to a
// folder that doesn't yet contain anything.
func dbAllFoldersAsPickerTree(db *sql.DB, pid string) ([]map[string]any, error) {
	rows, err := db.Query(
		`SELECT DISTINCT folder FROM files
		 WHERE project_id = ? AND deleted_at IS NULL
		 ORDER BY folder`, pid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	var paths []string
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			continue
		}
		// Decompose into ancestors so intermediate folders surface
		// even if no file is at that level. Trailing-slash form
		// throughout — matches normaliseFolder.
		f = strings.TrimSuffix(f, "/")
		for f != "" {
			if !seen[f] {
				paths = append(paths, f)
				seen[f] = true
			}
			i := strings.LastIndexByte(f, '/')
			if i < 0 {
				break
			}
			f = f[:i]
		}
	}
	sort.Strings(paths)
	items := make([]map[string]any, 0, len(paths))
	for _, p := range paths {
		// p is "/invoices/q3" form. Strip leading slash for the ID
		// (resources don't double-slash the namespace separator).
		stripped := strings.TrimPrefix(p, "/")
		if stripped == "" {
			continue
		}
		entry := map[string]any{
			"id":    "folder/" + stripped,
			"label": stripped,
		}
		if i := strings.LastIndexByte(stripped, '/'); i > 0 {
			entry["parent"] = "folder/" + stripped[:i]
		}
		items = append(items, entry)
	}
	return items, nil
}

func (a *App) httpListOrSearch(w http.ResponseWriter, r *http.Request) {
	ctx := globalCtx
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()

	// Batch lookup by id — used by the media app's enrichment helper
	// to resolve a search-result's URLs/metadata in one round-trip.
	// Comma-separated ids; missing rows are silently absent (caller
	// chose how to render the gap). Caps at 500 to keep URL length
	// under the typical 8 KB reverse-proxy limit; callers chunk.
	if idsRaw := q.Get("ids"); idsRaw != "" {
		ids := parseIDList(idsRaw)
		if len(ids) > 500 {
			httpErr(w, http.StatusBadRequest, "ids exceeds 500 — chunk and retry")
			return
		}
		out, err := dbGetByIDs(ctx.AppReadDB(), pid, ids)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		httpJSON(w, map[string]any{"files": out})
		return
	}

	// Keyset pagination for inventory sweeps (see changes.go). Takes
	// precedence over offset; other filters are not applied in this mode.
	if q.Has("after_id") {
		httpDiscoveryPage(w, r, pid)
		return
	}

	limit, _ := strconv.Atoi(q.Get("limit"))
	// 200 was the historical cap; anything above silently reset to 50
	// (the default page size for UIs). That dropped the result set
	// below media's orphan-sweep safety threshold, so the indexer
	// thought every file older than the 50 newest was an orphan and
	// purged it. Bumping to 10000 keeps small-list defaults intact
	// (caller passes nothing / 0 → 50) while letting media + any
	// future sweeper request a complete project view.
	if limit <= 0 || limit > 10000 {
		limit = 50
	}
	offset, _ := strconv.Atoi(q.Get("offset"))
	if offset < 0 {
		offset = 0
	}
	out, err := dbSearch(ctx.AppReadDB(), pid, searchOpts{
		Q: q.Get("q"), Folder: q.Get("folder"),
		ContentType: q.Get("content_type"), SHA256: q.Get("sha256"),
		Tag: q.Get("tag"), Source: q.Get("source"),
		Limit: limit + 1, Offset: offset, Recursive: q.Get("recursive") == "true" || q.Get("recursive") == "1", SortByName: q.Get("folder") != "",
	})
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	httpJSON(w, map[string]any{
		"files":  out,
		"folder": q.Get("folder"), "recursive": q.Get("recursive") == "true",
		"offset":      offset,
		"next_offset": offset + len(out),
		"has_more":    hasMore,
	})
}

// parseIDList splits "1,2,3" into a slice of int64. Bad entries are
// silently skipped — the endpoint silently absent-bys missing rows
// anyway, so an unparseable id is treated the same as a missing one.
func parseIDList(raw string) []int64 {
	parts := strings.Split(raw, ",")
	out := make([]int64, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if id, err := strconv.ParseInt(p, 10, 64); err == nil && id > 0 {
			out = append(out, id)
		}
	}
	return out
}

func (a *App) httpUpload(w http.ResponseWriter, r *http.Request) {
	ctx := globalCtx
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	maxBytes := maxUploadBytes(ctx)
	// Bound the encoded request before parsing. JSON/base64 needs roughly
	// 4/3 of the decoded file size; multipart needs a small allowance for
	// boundaries and form fields. This is a request cap, not the file cap
	// below, so a file exactly maxBytes remains valid.
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadRequestBytes(maxBytes))
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "multipart/form-data" {
		// Fallback: JSON body with content_base64. Used by sibling
		// apps like media that upload derivations (thumbnails,
		// waveforms) via the HTTP path because building a multipart
		// envelope for an in-memory byte slice is gratuitous.
		//
		// pid was already resolved from the query string above; thread
		// it into the body as _project_id so toolUpload's
		// resolveProjectFromArgs path finds it. Without this, JSON
		// uploads from global-scope callers hit a confusing
		// "project_id missing — pass _project_id when scope=global"
		// error even though the caller did pass project_id (just in
		// the query string, not the body).
		var body map[string]any
		jerr := decodeJSON(r, &body, maxUploadRequestBytes(min(maxBytes, 25<<20)), false)
		if jerr == nil {
			if body == nil {
				body = map[string]any{}
			}
			body["_project_id"] = pid
			out, err := a.toolUploadCtx(context.WithValue(r.Context(), actorContextKey{}, requestActor(r)), ctx, body)
			if err != nil {
				if strings.Contains(err.Error(), "exceeds max_upload_size_mb") {
					httpErr(w, http.StatusRequestEntityTooLarge, err.Error())
					return
				}
				httpErr(w, http.StatusBadRequest, err.Error())
				return
			}
			httpJSON(w, out)
			return
		}
		var maxErr *http.MaxBytesError
		if errors.As(jerr, &maxErr) {
			httpErr(w, http.StatusRequestEntityTooLarge, "upload request exceeds configured limit")
			return
		}
		httpErr(w, http.StatusBadRequest, "expected multipart/form-data or JSON body")
		return
	}
	release, err := acquireTransfer(r.Context())
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	defer release()
	// #nosec G120 -- r.Body is bounded by MaxBytesReader above.
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			httpErr(w, http.StatusRequestEntityTooLarge, "upload request exceeds configured limit")
			return
		}
		httpErr(w, http.StatusBadRequest, "invalid multipart upload: "+err.Error())
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		httpErr(w, http.StatusBadRequest, "field 'file' required")
		return
	}
	defer file.Close()
	in := uploadInput{
		Name:        header.Filename,
		Folder:      r.FormValue("folder"),
		ContentType: header.Header.Get("Content-Type"),
		Source:      ifEmpty(strings.TrimSpace(r.FormValue("source")), "human"),
		Visibility:  r.FormValue("visibility"),
	}
	if t := r.FormValue("tags"); t != "" {
		in.Tags = parseUploadTags(t)
	}
	f, existed, err := saveStream(context.WithValue(r.Context(), actorContextKey{}, requestActor(r)), ctx, pid, in, file)
	if err != nil {
		code := http.StatusBadRequest
		if strings.Contains(err.Error(), "exceeds max_upload_size_mb") {
			code = http.StatusRequestEntityTooLarge
		}
		httpErr(w, code, err.Error())
		return
	}
	emitFileEvent(ctx, "file.added", f, existed)
	httpJSON(w, map[string]any{
		"id": f.ID, "url": absoluteContentURL(ctx, f), "sha256": f.SHA256,
		"size_bytes": f.SizeBytes, "name": f.Name, "folder": f.Folder,
		"was_existing": existed,
	})
}

func (a *App) httpGetMetadata(w http.ResponseWriter, r *http.Request, id int64) {
	ctx := globalCtx
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	f, err := dbGetByID(ctx.AppReadDB(), pid, id)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if f == nil {
		httpErr(w, http.StatusNotFound, "not found")
		return
	}
	httpJSON(w, map[string]any{"file": f})
}

func (a *App) httpServeContent(w http.ResponseWriter, r *http.Request, id int64, requested ...ContentDisposition) {
	ctx := globalCtx
	requestedDisposition := DispositionInline
	if len(requested) > 0 {
		requestedDisposition = requested[0]
	}
	pid, err := resolveProjectFromRequest(r)
	// For signed/public access we don't require a project_id query
	// param — visibility + signature are the only auth that matters.
	// We still need the project to look up the file though, so we
	// fall back to scanning every project when pid is missing. v0.2:
	// embed pid in storage_key or signed URL.
	if err != nil {
		pid = ""
	}
	var f *File
	if pid != "" {
		f, err = dbGetByID(ctx.AppReadDB(), pid, id)
	} else {
		f, err = dbGetByIDAnyProject(ctx.AppReadDB(), id)
	}
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if f == nil {
		httpErr(w, http.StatusNotFound, "not found")
		return
	}

	// Authorise based on visibility + signature. The platform's
	// authMiddleware lets unauthenticated GETs through to app
	// routes, leaving the per-resource decision to the app — same
	// shape as S3, where the bucket's public-read ACL governs
	// anonymous access without the URL needing to be different.
	//
	// X-User-ID is set by authMiddleware on authenticated requests
	// (session cookie, API key, app-install bearer); its absence
	// means the request reached us anonymously, in which case
	// private/signed files are gated by their own auth carrier.
	q := r.URL.Query()
	sig := q.Get("sig")
	exp, _ := strconv.ParseInt(q.Get("exp"), 10, 64)
	authed := !strings.HasPrefix(r.URL.Path, "/public/") && r.Header.Get("X-User-ID") != ""
	authorizedBySignature := false
	visibility := f.Visibility
	if visibility != "public" && visibility != "signed" && visibility != "private" {
		visibility = "private"
	}
	switch visibility {
	case "public":
		// Anyone can fetch — no auth, no signature.
	case "signed":
		// Signed URL required. Authenticated users (the dashboard
		// browsing files) also get to fetch via their session, so we
		// accept either a valid sig OR a present X-User-ID.
		if !authed && !verifySignature(f.ID, exp, sig) {
			httpErr(w, http.StatusForbidden, "invalid or expired signature")
			return
		}
		authorizedBySignature = !authed
	case "private":
		// Authenticated request, OR a valid sig (private files can
		// still be shared via files_get_url). Anonymous requests with
		// no sig are refused — this is the gap that needed closing
		// once we relaxed the platform's auth gate for app routes.
		if !authed {
			if !verifySignature(f.ID, exp, sig) {
				httpErr(w, http.StatusForbidden, "private file requires authentication or a valid signature")
				return
			}
			authorizedBySignature = true
		}
	}

	key := fileObjectKey(f)
	contentType := safeResponseContentType(f.ContentType)
	disposition := effectiveContentDisposition(requestedDisposition, contentType)

	// Disk: serve via http.ServeFile (Range + Last-Modified + 304 for
	// free). Remote canonical requests use the streaming proxy so future
	// reads continue to enforce visibility and share generations.
	if path, ok := backend().LocalPath(key); ok {
		etag := `"` + f.SHA256 + `"`
		w.Header().Set("ETag", etag)
		switch visibility {
		case "public":
			w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
		case "signed":
			if authorizedBySignature {
				remaining := exp - time.Now().Unix()
				if remaining < 0 {
					remaining = 0
				}
				w.Header().Set("Cache-Control", "private, no-store")
			} else {
				w.Header().Set("Cache-Control", "private, no-store")
			}
		default:
			w.Header().Set("Cache-Control", "private, no-store")
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", contentDispositionHeader(disposition, f.Name))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if im := r.Header.Get("If-None-Match"); im == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		http.ServeFile(w, r, path)
		return
	}

	// Authorization above has already checked the original carrier. Route the
	// remote read through the same streaming implementation used by proxy links.
	rr := r.Clone(r.Context())
	uu := *r.URL
	rr.URL = &uu
	proxyExp := time.Now().Add(time.Minute).Unix()
	if authorizedBySignature {
		proxyExp = exp
	}
	query := rr.URL.Query()
	query.Set("project_id", f.ProjectID)
	query.Set("sig", signProxyFile(f.ID, f.ProjectID, proxyExp, disposition))
	query.Set("exp", strconv.FormatInt(proxyExp, 10))
	rr.URL.RawQuery = query.Encode()
	a.httpServeProxy(w, rr, id, disposition)

}

// httpServeProxy is the explicit bandwidth-through-Storage delivery path.
// Unlike canonical Apteva delivery it never redirects or exposes a backend
// URL. Authorization is purpose-bound: ordinary signed content URLs cannot be
// rewritten into proxy URLs because their signatures use a different domain.
func (a *App) httpServeProxy(w http.ResponseWriter, r *http.Request, id int64, requested ContentDisposition) {
	started := time.Now()
	recorder := &proxyResponseRecorder{ResponseWriter: w}
	completed := false
	resultLabel := "rejected"
	defer func() {
		cancelled := errors.Is(r.Context().Err(), context.Canceled)
		if globalCtx != nil {
			globalCtx.Logger().Info("storage proxy delivery",
				"file_id", id,
				"status", recorder.Status(),
				"range", boundedRangeForLog(r.Header.Get("Range")),
				"bytes", recorder.BytesWritten(),
				"duration_ms", time.Since(started).Milliseconds(),
				"completed", completed,
				"cancelled", cancelled,
				"result", resultLabel,
			)
		}
	}()

	ctx := globalCtx
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		pid = ""
	}
	var f *File
	if pid != "" {
		f, err = dbGetByID(ctx.AppReadDB(), pid, id)
	} else {
		f, err = dbGetByIDAnyProject(ctx.AppReadDB(), id)
	}
	if err != nil {
		resultLabel = "metadata_error"
		httpErr(recorder, http.StatusInternalServerError, "file metadata unavailable")
		return
	}
	if f == nil {
		resultLabel = "not_found"
		httpErr(recorder, http.StatusNotFound, "not found")
		return
	}

	exp, _ := strconv.ParseInt(r.URL.Query().Get("exp"), 10, 64)
	disposition := effectiveContentDisposition(requested, safeResponseContentType(f.ContentType))
	if !verifyProxySignature(f.ID, f.ProjectID, exp, disposition, r.URL.Query().Get("sig")) {
		resultLabel = "invalid_signature"
		httpErr(recorder, http.StatusForbidden, "invalid or expired proxy signature")
		return
	}

	rangeHeader := strings.TrimSpace(r.Header.Get("Range"))
	if _, err := parseSingleByteRange(rangeHeader); err != nil {
		resultLabel = "invalid_range"
		writeRangeNotSatisfiable(recorder, f.SizeBytes)
		return
	}

	key := fileObjectKey(f)
	contentType := safeResponseContentType(f.ContentType)
	recorder.Header().Set("Cache-Control", "private, no-store")
	recorder.Header().Set("Pragma", "no-cache")
	recorder.Header().Set("Accept-Ranges", "bytes")
	recorder.Header().Set("Content-Type", contentType)
	recorder.Header().Set("Content-Disposition", contentDispositionHeader(disposition, f.Name))
	recorder.Header().Set("X-Content-Type-Options", "nosniff")
	recorder.Header().Del("Location")

	be := backend()
	if path, ok := be.LocalPath(key); ok {
		recorder.Header().Set("ETag", quoteETag(f.SHA256))
		http.ServeFile(recorder, r, path)
		completed = recorder.WriteError() == nil
		resultLabel = "disk"
		return
	}

	if r.Method == http.MethodHead {
		metadata, err := be.HeadObject(r.Context(), key)
		if err != nil {
			resultLabel = proxyBackendErrorLabel(err)
			writeProxyBackendError(recorder, err)
			return
		}
		applyProxyMetadataHeaders(recorder.Header(), f, metadata)
		recorder.Header().Set("Content-Length", strconv.FormatInt(metadata.Size, 10))
		recorder.WriteHeader(http.StatusOK)
		completed = true
		resultLabel = "head"
		return
	}

	read, err := be.OpenObject(r.Context(), key, ObjectReadOptions{Range: rangeHeader})
	if err != nil {
		if errors.Is(err, ErrRangeNotSatisfiable) {
			size := f.SizeBytes
			if metadata, headErr := be.HeadObject(r.Context(), key); headErr == nil {
				size = metadata.Size
			}
			resultLabel = "range_not_satisfiable"
			writeRangeNotSatisfiable(recorder, size)
			return
		}
		resultLabel = proxyBackendErrorLabel(err)
		writeProxyBackendError(recorder, err)
		return
	}
	defer read.Body.Close()
	if rangeHeader != "" && (read.StatusCode != http.StatusPartialContent || read.ContentRange == "") {
		resultLabel = "invalid_backend_range"
		httpErr(recorder, http.StatusBadGateway, "backend returned an invalid range response")
		return
	}
	applyProxyReadHeaders(recorder.Header(), f, read)
	status := read.StatusCode
	if status != http.StatusPartialContent {
		status = http.StatusOK
	}
	recorder.WriteHeader(status)
	_, copyErr := io.CopyBuffer(recorder, read.Body, make([]byte, 128*1024))
	completed = copyErr == nil && recorder.WriteError() == nil
	if completed {
		resultLabel = "streamed"
	} else if errors.Is(r.Context().Err(), context.Canceled) {
		resultLabel = "cancelled"
	} else {
		resultLabel = "stream_error"
	}
}

type proxyResponseRecorder struct {
	http.ResponseWriter
	status     int
	bytes      int64
	writeError error
}

func (w *proxyResponseRecorder) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *proxyResponseRecorder) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	if err != nil && w.writeError == nil {
		w.writeError = err
	}
	return n, err
}

// Flush and Unwrap preserve optional ResponseWriter capabilities through the
// metrics wrapper, allowing streaming servers and ResponseController to flush
// proxy bytes as they are written.
func (w *proxyResponseRecorder) Flush() {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *proxyResponseRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *proxyResponseRecorder) Status() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *proxyResponseRecorder) BytesWritten() int64 { return w.bytes }
func (w *proxyResponseRecorder) WriteError() error   { return w.writeError }

func applyProxyMetadataHeaders(headers http.Header, f *File, metadata ObjectMetadata) {
	if metadata.ContentType != "" {
		headers.Set("Content-Type", safeResponseContentType(metadata.ContentType))
		if effectiveContentDisposition(DispositionInline, metadata.ContentType) == DispositionAttachment {
			headers.Set("Content-Disposition", contentDispositionHeader(DispositionAttachment, f.Name))
		}
	}
	etag := metadata.ETag
	if etag == "" {
		etag = f.SHA256
	}
	if etag != "" {
		headers.Set("ETag", quoteETag(etag))
	}
	if !metadata.LastModified.IsZero() {
		headers.Set("Last-Modified", metadata.LastModified.UTC().Format(http.TimeFormat))
	}
}

func applyProxyReadHeaders(headers http.Header, f *File, read *ObjectReadResult) {
	applyProxyMetadataHeaders(headers, f, ObjectMetadata{
		ContentType: read.ContentType, ETag: read.ETag, LastModified: read.LastModified,
	})
	if read.ContentLength >= 0 {
		headers.Set("Content-Length", strconv.FormatInt(read.ContentLength, 10))
	}
	if read.StatusCode == http.StatusPartialContent && read.ContentRange != "" {
		headers.Set("Content-Range", read.ContentRange)
	}
}

func quoteETag(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, `"`) || strings.HasPrefix(raw, "W/\"") {
		return raw
	}
	return `"` + strings.Trim(raw, `"`) + `"`
}

func writeRangeNotSatisfiable(w http.ResponseWriter, size int64) {
	w.Header().Set("Accept-Ranges", "bytes")
	if size >= 0 {
		w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(size, 10))
	}
	httpErr(w, http.StatusRequestedRangeNotSatisfiable, "range not satisfiable")
}

func writeProxyBackendError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotFound) {
		httpErr(w, http.StatusNotFound, "object not found")
		return
	}
	httpErr(w, http.StatusBadGateway, "object backend unavailable")
}

func proxyBackendErrorLabel(err error) string {
	if errors.Is(err, ErrNotFound) {
		return "object_not_found"
	}
	return "backend_error"
}

func boundedRangeForLog(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) > 128 {
		return raw[:128]
	}
	return raw
}

func (a *App) httpPatch(w http.ResponseWriter, r *http.Request, id int64) {
	ctx := globalCtx
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var body map[string]any
	if err := decodeJSON(r, &body, 32*1024, false); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	updates := map[string]any{}
	if v, ok := body["folder"].(string); ok {
		updates["folder"] = v
	}
	if v, ok := body["name"].(string); ok {
		updates["name"] = v
	}
	if v, ok := body["visibility"].(string); ok {
		vis := visibilityOrDefault(v)
		if vis == "" {
			httpErr(w, http.StatusBadRequest, "visibility must be one of: private, signed, public")
			return
		}
		updates["visibility"] = vis
	}
	if v, ok := body["tags"].([]any); ok {
		strs := []string{}
		for _, it := range v {
			if s, ok := it.(string); ok {
				strs = append(strs, s)
			}
		}
		raw, _ := json.Marshal(strs)
		updates["tags"] = string(raw)
	}
	f, err := dbUpdate(ctx.AppDB(), pid, id, updates)
	if err != nil {
		httpErr(w, inputStatus(err), err.Error())
		return
	}
	if f == nil {
		httpErr(w, http.StatusNotFound, "file not found")
		return
	}
	httpJSON(w, map[string]any{"file": f})
}

func (a *App) httpDelete(w http.ResponseWriter, r *http.Request, id int64) {
	ctx := globalCtx
	pid, err := resolveProjectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	keepRecord := r.URL.Query().Get("keep_record") == "true"
	hard, err := deleteFile(ctx, pid, id, keepRecord)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"deleted": true, "hard": hard})
}

// emitFileEvent broadcasts a single file change onto the platform's
// app-event bus. Best-effort: ctx.EmitWithProject is fire-and-forget,
// so a flapping platform can't slow down the upload/delete handler.
// Pass `existed=true` for dedup-resolved uploads so subscribers can
// skip a duplicate row in the UI when the same content was already
// present (the file is reused, not re-added).
//
// We pass f.ProjectID explicitly via EmitWithProject rather than
// relying on ctx.CurrentProject() because storage's HTTP handlers
// run from the parent (unscoped) AppCtx — the project anchor is on
// the *row*, not on the dispatch context. When the install is
// global, this is the only way subscribers (media, the dashboard's
// per-project tab) can route the event to the right project.
func emitFileEvent(ctx *sdk.AppCtx, topic string, f *File, existed bool) {
	if ctx == nil || f == nil {
		return
	}
	ctx.EmitWithProject(topic, f.ProjectID, map[string]any{
		"id":              f.ID,
		"name":            f.Name,
		"folder":          f.Folder,
		"size_bytes":      f.SizeBytes,
		"content_type":    f.ContentType,
		"sha256":          f.SHA256,
		"checksum_status": f.ChecksumStatus,
		"checksum_error":  f.ChecksumError,
		"file_revision":   f.Revision,
		"visibility":      f.Visibility,
		"was_existing":    existed,
	})
}

// ─── Disk + DB helpers ─────────────────────────────────────────────

type uploadInput struct {
	ExpectedSHA  string
	ExpectedSize int64
	UploadID     string
	UserID       int64
	Name         string
	Folder       string
	ContentType  string
	Tags         []string
	Source       string
	Visibility   string
	// AnyVisibility: the caller did not ask for a visibility, so an identical
	// file already stored with another one still matches.
	AnyVisibility bool
}

// saveBytes writes the bytes to disk, computes sha256, dedupes if a
// row with the same hash already exists for this project, and
// returns the resulting file row + a boolean indicating whether the
// content was already present.
func saveBytes(ctx *sdk.AppCtx, pid string, in uploadInput, body []byte) (*File, bool, error) {
	return saveStream(context.Background(), ctx, pid, in, bytes.NewReader(body))
}

// dbFindExact returns the file whose (project, sha, folder, name)
// matches — used for upload dedup at the row level.
//
// Uses QueryRow rather than Query so the connection is released
// before the dbGetByID call below grabs one. With MaxOpenConns(1)
// in tests, holding a Rows cursor open while issuing a nested
// QueryRow deadlocks.
func dbFindExact(db *sql.DB, pid, hash, folder, name string) (*File, error) {
	// Direct multipart uploads have no whole-file digest. Unknown hashes
	// must never deduplicate unrelated files.
	if hash == "" {
		return nil, nil
	}
	var id int64
	err := db.QueryRow(
		`SELECT id FROM files WHERE project_id = ? AND sha256 = ? AND folder = ? AND name = ?
		 AND deleted_at IS NULL LIMIT 1`,
		pid, hash, folder, name).Scan(&id)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return dbGetByID(db, pid, id)
}

func dbFindBySHA(db *sql.DB, pid, hash string) (*File, error) {
	if hash == "" {
		return nil, nil
	}
	var id int64
	err := db.QueryRow(
		`SELECT id FROM files WHERE project_id = ? AND sha256 = ? AND deleted_at IS NULL
		 ORDER BY id DESC LIMIT 1`, pid, hash).Scan(&id)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return dbGetByID(db, pid, id)
}

func dbGetByID(db *sql.DB, pid string, id int64) (*File, error) {
	row := db.QueryRow(
		`SELECT `+fileSelectColumns+`
		 FROM files WHERE id = ? AND project_id = ? AND deleted_at IS NULL`,
		id, pid)
	return scanFile(row, true)
}

func dbGetByIDAnyProject(db *sql.DB, id int64) (*File, error) {
	row := db.QueryRow(
		`SELECT `+fileSelectColumns+`
		 FROM files WHERE id = ? AND deleted_at IS NULL`, id)
	return scanFile(row, true)
}

// dbGetByIDs resolves a batch in one query while preserving the caller's ID
// order (including duplicates) and the historical missing-row omission.
func dbGetByIDs(db *sql.DB, pid string, ids []int64) ([]*File, error) {
	if len(ids) == 0 {
		return []*File{}, nil
	}
	unique := make(map[int64]struct{}, len(ids))
	queryArgs := make([]any, 0, len(ids)+1)
	queryArgs = append(queryArgs, pid)
	placeholders := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, ok := unique[id]; ok {
			continue
		}
		unique[id] = struct{}{}
		placeholders = append(placeholders, "?")
		queryArgs = append(queryArgs, id)
	}
	q := `SELECT ` + fileSelectColumns + ` FROM files
		WHERE project_id = ? AND deleted_at IS NULL AND id IN (` + strings.Join(placeholders, ",") + `)`
	rows, err := db.Query(q, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := make(map[int64]*File, len(unique))
	for rows.Next() {
		f, err := scanFile(rows, false)
		if err != nil {
			return nil, err
		}
		byID[f.ID] = f
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]*File, 0, len(ids))
	for _, id := range ids {
		if f := byID[id]; f != nil {
			out = append(out, populateFileURL(f))
		}
	}
	return out, nil
}

const fileSelectColumns = `id, project_id, name, folder, storage_key,
	COALESCE(object_key,''), COALESCE(content_type,''), COALESCE(size_bytes,0), COALESCE(sha256,''),
	COALESCE(checksum_status, CASE WHEN length(COALESCE(sha256,''))=64 THEN 'verified' ELSE 'pending' END),
	COALESCE(checksum_error,''), COALESCE(revision,1), COALESCE(uploaded_by,''), COALESCE(source,''), COALESCE(tags,'[]'),
	visibility, COALESCE(created_at,''), COALESCE(updated_at,'')`

type fileRowScanner interface {
	Scan(dest ...any) error
}

// scanFile accepts both *sql.Row and *sql.Rows. Bulk list/search paths
// leave withURL=false until after permission filtering, avoiding CDN work
// for rows the caller will never receive.
func scanFile(row fileRowScanner, withURL bool) (*File, error) {
	f := &File{}
	var tagsRaw string
	err := row.Scan(&f.ID, &f.ProjectID, &f.Name, &f.Folder, &f.StorageKey, &f.BackendKey,
		&f.ContentType, &f.SizeBytes, &f.SHA256, &f.ChecksumStatus, &f.ChecksumError, &f.Revision, &f.UploadedBy, &f.Source,
		&tagsRaw, &f.Visibility, &f.CreatedAt, &f.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(tagsRaw), &f.Tags)
	if f.Tags == nil {
		f.Tags = []string{}
	}
	// Absolute URL derived live from the platform's public_url
	// setting (via WhoAmI's sub-second cache) so changing the
	// setting in Settings → Server reflects immediately. The same
	// URL shape is used regardless of visibility — public files just
	// don't require auth at the platform layer (see the GET-app-route
	// carve-out in authMiddleware).
	if withURL {
		f.URL = absoluteContentURL(globalCtx, f)
	}
	return f, nil
}

func populateFileURL(f *File) *File {
	if f != nil && f.URL == "" {
		f.URL = absoluteContentURL(globalCtx, f)
	}
	return f
}

type searchOpts struct {
	Q, Folder, ContentType, SHA256, Tag, Source string
	Limit, Offset                               int
	Recursive, SortByName                       bool
}

func dbSearch(db *sql.DB, pid string, opts searchOpts) ([]*File, error) {
	return dbSearchFiltered(db, pid, opts, nil)
}

// dbSearchFiltered scans one SQL rowset and stops after opts.Limit accepted
// rows. When allow is non-nil the SQL limit is intentionally omitted: applying
// LIMIT before permission filtering can return an empty/short page even when
// later matching rows are authorized.
func dbSearchFiltered(db *sql.DB, pid string, opts searchOpts, allow func(*File) bool) ([]*File, error) {
	where := []string{"project_id = ?", "deleted_at IS NULL"}
	args := []any{pid}
	if opts.Q != "" {
		where = append(where, `name LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(opts.Q)+"%")
	}
	if opts.Folder != "" {
		folder, err := validateFolder(opts.Folder)
		if err != nil {
			return nil, err
		}
		if opts.Recursive {
			where = append(where, "folder >= ? AND folder < ? AND substr(folder,1,length(?))=?")
			args = append(args, folder, folder+"\U0010ffff", folder, folder)
		} else {
			where = append(where, "folder = ?")
			args = append(args, folder)
		}
	}
	if opts.ContentType != "" {
		where = append(where, `content_type LIKE ? ESCAPE '\'`)
		args = append(args, escapeLike(opts.ContentType)+"%")
	}
	if opts.SHA256 != "" {
		where = append(where, "sha256 = ?")
		args = append(args, strings.ToLower(opts.SHA256))
	}
	if opts.Tag != "" {
		// Match a literal JSON array element, including percent/underscore.
		where = append(where, `EXISTS(SELECT 1 FROM json_each(files.tags) WHERE json_each.type='text' AND json_each.value=?)`)
		args = append(args, opts.Tag)
	}
	if opts.Source != "" {
		where = append(where, "source = ?")
		args = append(args, opts.Source)
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}
	q := `SELECT ` + fileSelectColumns + ` FROM files WHERE ` + strings.Join(where, " AND ") +
		` ORDER BY updated_at DESC, id DESC`
	if opts.SortByName {
		q = `SELECT ` + fileSelectColumns + ` FROM files WHERE ` + strings.Join(where, " AND ") + ` ORDER BY folder,name,id`
	}
	if allow == nil {
		q += ` LIMIT ? OFFSET ?`
		offset := opts.Offset
		if offset < 0 {
			offset = 0
		}
		args = append(args, limit, offset)
	}
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*File, 0, limit)
	skipped := 0
	for rows.Next() {
		f, err := scanFile(rows, false)
		if err != nil {
			return nil, err
		}
		if allow != nil && !allow(f) {
			continue
		}
		if allow != nil && skipped < max(opts.Offset, 0) {
			skipped++
			continue
		}
		out = append(out, f)
		if len(out) >= limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for _, f := range out {
		populateFileURL(f)
	}
	return out, nil
}

func dbListFolder(db *sql.DB, pid, folder string, recursive bool, limit int) ([]*File, error) {
	return dbListFolderFiltered(db, pid, folder, recursive, limit, nil)
}

func dbListFolderFiltered(db *sql.DB, pid, folder string, recursive bool, limit int, allow func(*File) bool) ([]*File, error) {
	return dbSearchFiltered(db, pid, searchOpts{Folder: normaliseFolder(folder), Recursive: recursive, SortByName: true, Limit: limit}, allow)
}

// dbFolderHasFiles reports whether any non-deleted file exists at
// the EXACT folder path (children don't count). Used by
// toolCreateFolderCtx for idempotency — if anything is already
// there, the folder doesn't need a placeholder.
func dbFolderHasFiles(db *sql.DB, pid, folder string) (bool, error) {
	folder = normaliseFolder(folder)
	var n int
	err := db.QueryRow(
		`SELECT 1 FROM files
		 WHERE project_id = ? AND folder = ? AND deleted_at IS NULL
		 LIMIT 1`,
		pid, folder,
	).Scan(&n)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// dbListChildFolders returns the immediate child folder names ONE
// level under `parent`. parent="/reports/" + a row at folder=
// "/reports/2026/q1/" returns "2026" (one entry, deduped).
func dbListChildFolders(db *sql.DB, pid, parent string) ([]string, error) {
	infos, err := dbListChildFolderInfos(db, pid, parent)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(infos))
	for _, info := range infos {
		out = append(out, info.Name)
	}
	return out, nil
}

func dbListChildFolderInfos(db interface {
	Query(string, ...any) (*sql.Rows, error)
}, pid, parent string) ([]FolderInfo, error) {
	parent, err := validateFolder(parent)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`WITH descendants AS (
 SELECT substr(folder,length(?)+1) AS suffix,min(created_at) AS created_at,max(updated_at) AS updated_at,sum(name!='.placeholder') AS file_count,sum(size_bytes) AS size_bytes FROM files
 WHERE project_id=? AND folder>=? AND folder<? AND substr(folder,1,length(?))=? AND folder!=? AND deleted_at IS NULL
 GROUP BY folder
 ), children AS (SELECT substr(suffix,1,instr(suffix,'/')-1) AS child,created_at,updated_at,file_count,size_bytes FROM descendants)
 SELECT child,COALESCE(min(created_at),''),COALESCE(max(updated_at),''),sum(file_count),COALESCE(sum(size_bytes),0) FROM children WHERE child!='' GROUP BY child ORDER BY child`, parent, pid, parent, parent+"\U0010ffff", parent, parent, parent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FolderInfo{}
	for rows.Next() {
		var f FolderInfo
		if err = rows.Scan(&f.Name, &f.CreatedAt, &f.UpdatedAt, &f.FileCount, &f.SizeBytes); err != nil {
			return nil, err
		}
		f.Path = parent + f.Name + "/"
		out = append(out, f)
	}
	return out, rows.Err()
}

func dbUpdate(db *sql.DB, pid string, id int64, updates map[string]any) (*File, error) {
	catalogMu.Lock()
	defer catalogMu.Unlock()
	if raw, ok := updates["folder"].(string); ok {
		v, e := validateFolder(raw)
		if e != nil {
			return nil, badInput(e)
		}
		updates["folder"] = v
	}
	if raw, ok := updates["name"].(string); ok {
		v, e := validateFilename(raw)
		if e != nil {
			return nil, badInput(e)
		}
		updates["name"] = v
	}
	if raw, ok := updates["visibility"].(string); ok {
		if e := validateVisibility(raw); e != nil {
			return nil, badInput(e)
		}
	}
	allowed := map[string]bool{
		"name": true, "folder": true, "tags": true,
		"visibility": true, "metadata": true,
	}
	sets := []string{}
	args := []any{}
	for k, v := range updates {
		if !allowed[k] {
			continue
		}
		sets = append(sets, k+" = ?")
		args = append(args, v)
	}
	if len(sets) == 0 {
		return dbGetByID(db, pid, id)
	}
	if vis, ok := updates["visibility"].(string); ok && vis != "public" {
		sets = append(sets, "share_generation = share_generation + 1")
	}
	sets = append(sets, "updated_at = CURRENT_TIMESTAMP")
	args = append(args, id, pid)
	_, err := db.Exec(
		`UPDATE files SET `+strings.Join(sets, ", ")+` WHERE id = ? AND project_id = ? AND deleted_at IS NULL`,
		args...)
	if err != nil {
		return nil, err
	}
	f, err := dbGetByID(db, pid, id)
	if err == nil {
		emitFileEvent(globalCtx, "file.updated", f, false)
	}
	return f, err
}

func dbRenameFolder(db *sql.DB, pid, from, to string) ([]*File, error) {
	return dbRenameFolderAuthorized(db, pid, from, to, false, nil)
}

var errFolderExists = errors.New("a folder with that name already exists")

// folderTreeSQL matches a folder and everything below it. The range uses the
// (project_id, folder) index; substr keeps the match exact.
const folderTreeSQL = `(folder>=? AND folder<? AND substr(folder,1,length(?))=?)`

func folderTreeArgs(folder string) []any {
	return []any{folder, folder + "\U0010ffff", folder, folder}
}

func dbRenameFolderAuthorized(db *sql.DB, pid, from, to string, merge bool, allow func(string) error) ([]*File, error) {
	catalogMu.Lock()
	defer catalogMu.Unlock()
	from = normaliseFolder(from)
	to = normaliseFolder(to)
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if allow != nil {
		rows, e := tx.Query(`SELECT DISTINCT folder FROM files WHERE project_id=? AND deleted_at IS NULL AND `+folderTreeSQL, append([]any{pid}, folderTreeArgs(from)...)...)
		if e != nil {
			return nil, e
		}
		for rows.Next() {
			var folder string
			if e = rows.Scan(&folder); e != nil {
				rows.Close()
				return nil, e
			}
			for _, target := range []string{folder, to + strings.TrimPrefix(folder, from)} {
				if e = allow(target); e != nil {
					rows.Close()
					return nil, e
				}
			}
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, e
		}
	}
	if !merge {
		// Merging two folders cannot be undone, so it has to be asked for.
		args := append(append([]any{pid}, folderTreeArgs(to)...), folderTreeArgs(from)...)
		var taken int
		e := tx.QueryRow(`SELECT 1 FROM files WHERE project_id=? AND deleted_at IS NULL AND `+folderTreeSQL+` AND NOT `+folderTreeSQL+` LIMIT 1`, args...).Scan(&taken)
		if e == nil {
			return nil, errFolderExists
		}
		if e != sql.ErrNoRows {
			return nil, e
		}
	}
	// One set-based update replaces the former SELECT + one UPDATE per
	// file + one reload per file. RETURNING preserves the response/event
	// payload without additional database round trips.
	rows, err := tx.Query(
		`UPDATE files
		 SET folder = ? || substr(folder, length(?)+1), updated_at = CURRENT_TIMESTAMP
		 WHERE project_id = ? AND deleted_at IS NULL
		   AND `+folderTreeSQL+`
		 RETURNING `+fileSelectColumns,
		append([]any{to, from, pid}, folderTreeArgs(from)...)...,
	)
	if err != nil {
		return nil, err
	}
	out := []*File{}
	for rows.Next() {
		f, err := scanFile(rows, false)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	for _, f := range out {
		populateFileURL(f)
	}
	return out, nil
}

func dbSoftDelete(db *sql.DB, pid string, id int64) error {
	_, err := db.Exec(
		`UPDATE files SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
		 WHERE id = ? AND project_id = ?`,
		id, pid)
	return err
}

// dbHardDelete removes the row entirely. Caller is responsible for
// removing the blob bytes from disk separately — order matters
// (row first, then blob; if blob removal fails we log + continue,
// leaving an orphan blob recoverable via a sweep, vs the inverse
// where the row points at missing bytes).
func dbHardDelete(db *sql.DB, pid string, id int64) error {
	_, err := db.Exec(
		`DELETE FROM files WHERE id = ? AND project_id = ?`,
		id, pid)
	return err
}

// deleteFile is the unified delete path used by both the MCP tool
// and the HTTP route. keepRecord=true preserves the soft-delete
// behaviour (audit history, dangling bytes); default = hard delete
// (row gone + blob removed). Either way emits file.deleted with
// the pre-delete row so subscribers see the metadata.
//
// Returns hard=true when bytes were physically removed.
func deleteFile(ctx *sdk.AppCtx, pid string, id int64, keepRecord bool) (bool, error) {
	catalogMu.Lock()
	prior, err := scanFile(ctx.AppDB().QueryRow(`SELECT `+fileSelectColumns+` FROM files WHERE id=? AND project_id=?`, id, pid), false)
	if err != nil || prior == nil {
		catalogMu.Unlock()
		return false, err
	}
	if keepRecord {
		err = dbSoftDelete(ctx.AppDB(), pid, id)
		catalogMu.Unlock()
		if err == nil {
			emitFileEvent(ctx, "file.deleted", prior, false)
		}
		return false, err
	}
	key := fileObjectKey(prior)
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		catalogMu.Unlock()
		return false, err
	}
	_, err = tx.Exec(`INSERT INTO blob_cleanup(object_key) VALUES(?) ON CONFLICT(object_key) DO UPDATE SET not_before=0`, key)
	if err == nil {
		_, err = tx.Exec(`DELETE FROM files WHERE id=? AND project_id=?`, id, pid)
	}
	if err == nil {
		err = tx.Commit()
	} else {
		_ = tx.Rollback()
	}
	catalogMu.Unlock()
	if err != nil {
		return false, err
	}
	emitFileEvent(ctx, "file.deleted", prior, false)
	return cleanupBlob(ctx, key), nil
}

// ─── Signed URL ────────────────────────────────────────────────────

func signFile(id int64, expires int64) string {
	mac := hmac.New(sha256.New, signingKey())
	fmt.Fprintf(mac, "storage-share:v2:%d:%d:%s:%s", id, expires, os.Getenv("APTEVA_INSTALL_ID"), shareGeneration(id))
	return hex.EncodeToString(mac.Sum(nil))
}

func verifySignature(id int64, expires int64, sig string) bool {
	if sig == "" || expires == 0 {
		return false
	}
	if time.Now().Unix() > expires {
		return false
	}
	want := signFile(id, expires)
	return hmac.Equal([]byte(want), []byte(sig))
}

// signProxyFile domain-separates bandwidth-consuming proxy links from ordinary
// content signatures and binds the tenant + disposition. A canonical signed
// URL therefore cannot be rewritten into a proxy URL.
func signProxyFile(id int64, projectID string, expires int64, disposition ContentDisposition) string {
	mac := hmac.New(sha256.New, signingKey())
	fmt.Fprintf(mac, "storage-proxy:v2:%d:%d:%d:%s:%s:%s:%s",
		id, expires, len(projectID), projectID, disposition, os.Getenv("APTEVA_INSTALL_ID"), shareGeneration(id))
	return hex.EncodeToString(mac.Sum(nil))
}

func verifyProxySignature(id int64, projectID string, expires int64, disposition ContentDisposition, sig string) bool {
	if sig == "" || expires == 0 || time.Now().Unix() > expires {
		return false
	}
	want := signProxyFile(id, projectID, expires, disposition)
	return hmac.Equal([]byte(want), []byte(sig))
}

// signingKey is derived from the platform's APTEVA_APP_TOKEN. Same
// value across this sidecar's lifetime; rotates when the platform
// re-spawns. v0.2 may move to a per-install key persisted in app DB.
func signingKey() []byte {
	if globalCtx == nil || globalCtx.AppDB() == nil {
		return ephemeralSigningKey
	}
	var key string
	if err := globalCtx.AppReadDB().QueryRow(`SELECT value FROM storage_state WHERE key='signing_key'`).Scan(&key); err == nil {
		return []byte(key)
	}
	candidate := uuid.NewString() + uuid.NewString()
	if _, err := globalCtx.AppDB().Exec(`INSERT INTO storage_state(key,value) VALUES('signing_key',?) ON CONFLICT(key) DO NOTHING`, candidate); err != nil {
		return ephemeralSigningKey
	}
	if err := globalCtx.AppDB().QueryRow(`SELECT value FROM storage_state WHERE key='signing_key'`).Scan(&key); err != nil {
		return ephemeralSigningKey
	}
	return []byte(key)
}

var ephemeralSigningKey = []byte(uuid.NewString() + uuid.NewString())

func shareGeneration(id int64) string {
	if globalCtx == nil || globalCtx.AppDB() == nil {
		return "0"
	}
	var generation string
	if err := globalCtx.AppReadDB().QueryRow(`SELECT project_id||':'||share_generation FROM files WHERE id=? AND deleted_at IS NULL`, id).Scan(&generation); err != nil {
		return "missing"
	}
	return generation
}

// ─── Misc helpers ──────────────────────────────────────────────────

var globalCtx *sdk.AppCtx

func blobsDir(ctx *sdk.AppCtx) string {
	// Override via env for tests; default sits next to the DB.
	if v := os.Getenv("STORAGE_BLOBS_DIR"); v != "" {
		return v
	}
	if ctx != nil && ctx.Manifest() != nil && ctx.Manifest().DB != nil {
		base := filepath.Dir(ctx.Manifest().DB.Path)
		if dbp := os.Getenv("DB_PATH"); dbp != "" {
			base = filepath.Dir(dbp)
		}
		return filepath.Join(base, "storage-blobs")
	}
	return "/data/storage-blobs"
}

func blobPath(ctx *sdk.AppCtx, sha256 string, storageKey string) string {
	prefix := "00"
	if len(sha256) >= 2 {
		prefix = sha256[:2]
	}
	return filepath.Join(blobsDir(ctx), prefix, storageKey)
}

// buildContentURL returns the path-only content URL for a file.
// The filename is appended (URL-escaped) so the URL ends in the
// proper extension — Twitter/Slack/OG scrapers and CDN edges sniff
// content type from the path even when Content-Type headers are
// correct. Storage's router treats the trailing path segment as
// cosmetic (httpServeContent looks the file up by id and ignores
// what comes after `/content`).
//
// Example: /files/6/content/14246297_2160_3840_60fps.mp4
//
// When name is empty (rare — shouldn't happen on a saved row but
// defensive against junk data), falls back to the bare id form
// rather than producing a trailing slash.
func buildContentURL(f *File) string {
	return buildDeliveryURL(f, DispositionInline)
}

func buildDownloadURL(f *File) string {
	return buildDeliveryURL(f, DispositionAttachment)
}

func buildDeliveryURL(f *File, disposition ContentDisposition) string {
	action := "content"
	if disposition == DispositionAttachment {
		action = "download"
	}
	if f == nil {
		return "/files/0/" + action
	}
	if f.Name == "" {
		return fmt.Sprintf("/files/%d/%s", f.ID, action)
	}
	return fmt.Sprintf("/files/%d/%s/%s", f.ID, action, url.PathEscape(f.Name))
}

// buildPublicContentURL is the read-only, no-auth gateway path used for
// public files and HMAC-signed shares. Administrative file routes remain
// under /files and require platform authentication.
func buildPublicContentURL(f *File) string {
	return strings.Replace(buildContentURL(f), "/files/", "/public/files/", 1)
}

func buildPublicDownloadURL(f *File) string {
	return strings.Replace(buildDownloadURL(f), "/files/", "/public/files/", 1)
}

func buildPublicProxyURL(f *File, disposition ContentDisposition) string {
	action := "content"
	if disposition == DispositionAttachment {
		action = "download"
	}
	if f == nil {
		return "/public/files/0/proxy/" + action
	}
	base := fmt.Sprintf("/public/files/%d/proxy/%s", f.ID, action)
	if f.Name == "" {
		return base
	}
	return base + "/" + url.PathEscape(f.Name)
}

func extOf(name, contentType string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i:]
	}
	switch contentType {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "application/pdf":
		return ".pdf"
	case "text/plain":
		return ".txt"
	case "application/json":
		return ".json"
	}
	return ".bin"
}

// visibilityOrDefault normalises an explicit visibility arg. Returns
// "" when the arg is empty / unknown so callers can fall back to the
// install's configured default via configuredDefaultVisibility.
func visibilityOrDefault(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "public":
		return "public"
	case "signed":
		return "signed"
	case "private":
		return "private"
	}
	return ""
}

// configuredDefaultVisibility reads the install's default_visibility
// setting (operator-set via the dashboard's settings panel) and falls
// back to "private" when unset or invalid. Source-of-truth is the
// install's config_encrypted blob, surfaced by the framework as
// AppCtx.Config().
func configuredDefaultVisibility(ctx *sdk.AppCtx) string {
	v := visibilityOrDefault(ctx.Config().Get("default_visibility"))
	if v == "" {
		return "private"
	}
	return v
}

// effectiveVisibility picks the visibility for a new upload: the
// explicit arg if it's a valid value, otherwise the install's
// configured default. Used by files_upload + the multipart upload
// route so settings changes take effect immediately without
// per-tool plumbing.
func effectiveVisibility(ctx *sdk.AppCtx, s string) string {
	if v := visibilityOrDefault(s); v != "" {
		return v
	}
	return configuredDefaultVisibility(ctx)
}

func defaultSignedTTL(ctx *sdk.AppCtx) int {
	v := ctx.Config().Get("signed_url_default_ttl_seconds")
	if v == "" {
		return 86400
	}
	n, _ := strconv.Atoi(v)
	if n <= 0 {
		return 86400
	}
	if n > 7*24*3600 {
		n = 7 * 24 * 3600
	}
	return n
}

func maxUploadBytes(ctx *sdk.AppCtx) int64 {
	v := ctx.Config().Get("max_upload_size_mb")
	if v == "" {
		return 100 * 1024 * 1024
	}
	mb, _ := strconv.ParseInt(v, 10, 64)
	if mb <= 0 {
		mb = 100
	}
	if mb > 10240 {
		mb = 10240
	}
	return mb * 1024 * 1024
}

// maxUploadRequestBytes caps the encoded HTTP request. Base64 JSON is
// ~4/3 the decoded payload size; one MiB leaves ample room for JSON keys,
// multipart boundaries, filenames, tags, and other small form fields.
func maxUploadRequestBytes(maxFileBytes int64) int64 {
	const overhead = int64(1 << 20)
	const maxInt64 = int64(^uint64(0) >> 1)
	if maxFileBytes >= (maxInt64-overhead)/4*3 {
		return maxInt64
	}
	return ((maxFileBytes + 2) / 3 * 4) + overhead
}

func callerLabel() string {
	// The platform ought to inject the calling instance — for v0.1 we
	// just use "agent" as a default; humans get tagged by the panel
	// upload form via source="human".
	return "agent"
}

// ─── tiny utilities ────────────────────────────────────────────────

func parseUploadTags(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var tags []string
	if strings.HasPrefix(raw, "[") {
		if err := json.Unmarshal([]byte(raw), &tags); err == nil {
			return cleanTags(tags)
		}
	}
	return cleanTags(strings.Split(raw, ","))
}

func cleanTags(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, tag := range in {
		tag = strings.TrimSpace(tag)
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
	}
	return out
}

func intArg(args map[string]any, key string, def int) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err == nil {
			return n
		}
	}
	return def
}

func int64Arg(args map[string]any, key string) int64 {
	switch v := args[key].(type) {
	case float64:
		return int64(v)
	case int:
		return int64(v)
	case int64:
		return v
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err == nil {
			return n
		}
	}
	return 0
}

func strArg(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return v
	}
	return ""
}

func strArrayArg(args map[string]any, key string) []string {
	out := []string{}
	if arr, ok := args[key].([]any); ok {
		for _, v := range arr {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func schemaObject(props map[string]any, required []string) map[string]any {
	out := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func httpJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func httpErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

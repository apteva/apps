package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/apteva/apps/mcp/database/enginehost/engine"
)

// The Backup app runs Database's own backup tools (see docs/backups.md,
// "Backup app"). Its calls arrive as a calling app, so the apps named in
// backup_provider_apps may back up, download and restore every database of
// the install. Archives move over one-time links served at transferPath.

const (
	transferPath     = "/backup-transfers/"
	transferTTL      = time.Hour
	restorePrefix    = "restore-"
	beforeRestore    = "database.before-restore-"
	maxRestoreReport = 50
)

func providerAppsFrom(config map[string]string) map[string]bool {
	raw, ok := config["backup_provider_apps"]
	if !ok {
		raw = "backup"
	}
	out := map[string]bool{}
	for _, name := range strings.Split(raw, ",") {
		if name = strings.TrimSpace(name); name != "" {
			out[name] = true
		}
	}
	return out
}

func isBackupOp(op string) bool {
	return op == "backup" || op == "backups_list" || op == "backup_restore"
}

func providerOnly() error {
	return &engine.Error{Code: "permission_denied", Message: "install-wide backups, download links and restores are for the apps named in backup_provider_apps (default: backup)"}
}

// enter admits one operation unless a restore holds the gate.
func (a *App) enter() (func(), error) {
	if !a.gate.TryRLock() {
		return nil, &engine.Error{Code: "database_unavailable", Message: "a restore is replacing the databases; retry shortly"}
	}
	return a.gate.RUnlock, nil
}

// providerBackupOp serves db_backup, db_backups_list and db_backup_restore
// for the Backup app. Its backups cover the whole install (project "").
func (a *App) providerBackupOp(ctx context.Context, caller *sdk.Caller, op string, r engine.Request) (any, error) {
	if a.backups == nil {
		return nil, backupError("storage_error", "app is not mounted")
	}
	switch op {
	case "backup":
		if r.Database != "" {
			return nil, engine.Invalid("an install-wide backup takes no database")
		}
		return a.backups.start(ctx, "", "", r.Label)
	case "backups_list":
		list := a.backups.list("")
		if r.ID == "" {
			if r.Download {
				return nil, engine.Invalid("download needs the backup id")
			}
			return map[string]any{"backups": list, "dir": a.backups.settings.dir, "keep": a.backups.settings.keep, "schedule": a.backups.settings.schedule}, nil
		}
		for _, info := range list {
			if info.ID != r.ID {
				continue
			}
			out := providerEntry{backupInfo: info}
			if r.Download && info.State == "done" {
				link, err := a.transferLink(&transfer{kind: "download", backupID: info.ID})
				if err != nil {
					return nil, err
				}
				out.DownloadURL = link
			}
			return out, nil
		}
		return nil, backupError("not_found", "backup %s does not exist", r.ID)
	case "backup_restore":
		if !r.PrepareStream {
			return nil, engine.Invalid("prepare_stream=true is required; the archive is uploaded to the returned upload_url")
		}
		link, err := a.transferLink(&transfer{kind: "restore", project: caller.ProjectID})
		if err != nil {
			return nil, err
		}
		return map[string]any{"upload_url": link, "streaming": true}, nil
	}
	return nil, engine.Invalid("unsupported backup operation %s", op)
}

type providerEntry struct {
	backupInfo
	DownloadURL string `json:"download_url,omitempty"`
}

// --- one-time links ---

type transfer struct {
	kind     string // download | restore
	backupID string
	project  string
	expires  time.Time
}

type transferStore struct {
	mu sync.Mutex
	m  map[string]*transfer
}

func (s *transferStore) add(t *transfer) (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]*transfer{}
	}
	now := time.Now()
	for k, v := range s.m {
		if now.After(v.expires) {
			delete(s.m, k)
		}
	}
	t.expires = now.Add(transferTTL)
	s.m[token] = t
	return token, nil
}

// take returns a link's transfer once; the link is spent.
func (s *transferStore) take(token string) *transfer {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.m[token]
	delete(s.m, token)
	if t == nil || time.Now().After(t.expires) {
		return nil
	}
	return t
}

func (a *App) transferLink(t *transfer) (string, error) {
	token, err := a.transfers.add(t)
	if err != nil {
		return "", err
	}
	return transferURL(a.publicBaseURL(), token)
}

// publicBaseURL is the platform's public URL, which proxies to this app at
// /api/apps/database/. Empty means links go straight to this sidecar's port.
func (a *App) publicBaseURL() string {
	if a.appCtx != nil {
		if info, err := a.appCtx.PlatformInfo(); err == nil && info != nil && strings.TrimSpace(info.PublicURL) != "" {
			return strings.TrimSpace(info.PublicURL)
		}
	}
	return strings.TrimSpace(os.Getenv("APTEVA_PUBLIC_URL"))
}

// transferURL builds a link Backup accepts: HTTPS, or HTTP on loopback.
func transferURL(publicBase, token string) (string, error) {
	if publicBase == "" {
		port := os.Getenv("APTEVA_APP_PORT")
		if port == "" {
			port = "8080"
		}
		return "http://127.0.0.1:" + port + transferPath + token, nil
	}
	u, err := url.Parse(strings.TrimRight(publicBase, "/"))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("platform public URL %q is not a URL", publicBase)
	}
	host := u.Hostname()
	if u.Scheme != "https" && !(u.Scheme == "http" && (host == "localhost" || host == "127.0.0.1" || host == "::1")) {
		return "", fmt.Errorf("backup links need an HTTPS platform public URL, got %s", u.Scheme+"://"+u.Host)
	}
	u.Path += "/api/apps/database" + transferPath + token
	if id := strings.TrimSpace(os.Getenv("APTEVA_INSTALL_ID")); id != "" {
		q := u.Query()
		q.Set("install_id", id)
		u.RawQuery = q.Encode()
	}
	return u.String(), nil
}

// handleTransfer serves the one-time links. The token is the only
// credential, so a spent, expired or unknown one gets the same 404.
func (a *App) handleTransfer(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.URL.Path, transferPath)
	t := a.transfers.peek(token, r.Method)
	if t == nil {
		http.Error(w, "link not found or already used", http.StatusNotFound)
		return
	}
	t = a.transfers.take(token)
	if t == nil {
		http.Error(w, "link not found or already used", http.StatusNotFound)
		return
	}
	switch t.kind {
	case "download":
		a.serveDownload(w, r, t)
	case "restore":
		report, status := a.restoreUpload(r.Context(), r.Body, t)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(report)
	}
}

// peek checks the method without spending the link, so a stray GET of an
// upload link does not burn it.
func (s *transferStore) peek(token, method string) *transfer {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.m[token]
	if t == nil || time.Now().After(t.expires) {
		return nil
	}
	if (t.kind == "download" && method != http.MethodGet) || (t.kind == "restore" && method != http.MethodPost) {
		return nil
	}
	return t
}

// --- download ---

func (a *App) serveDownload(w http.ResponseWriter, r *http.Request, t *transfer) {
	dir := filepath.Join(a.backups.settings.dir, t.backupID)
	if _, err := os.Stat(filepath.Join(dir, backupManifestFile)); err != nil {
		http.Error(w, "backup not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", "database-"+t.backupID+".tar.gz"))
	if err := writeBackupArchive(r.Context(), w, dir); err != nil && a.log != nil {
		a.log.Warn("database backup download failed", "id", t.backupID, "error", err)
	}
}

// writeBackupArchive streams a finished backup folder as a gzip tar with
// manifest.json first, at the root.
func writeBackupArchive(ctx context.Context, w io.Writer, dir string) error {
	gz, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(gz)
	add := func(rel string, info fs.FileInfo) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		hdr.Uname, hdr.Gname, hdr.Uid, hdr.Gid = "", "", 0, 0
		if info.IsDir() {
			hdr.Name += "/"
			return tw.WriteHeader(hdr)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		f, err := os.Open(filepath.Join(dir, rel))
		if err != nil {
			return err
		}
		defer f.Close()
		hdr.Size = info.Size()
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err = io.CopyN(tw, f, hdr.Size)
		return err
	}
	manifest, err := os.Stat(filepath.Join(dir, backupManifestFile))
	if err != nil {
		return err
	}
	if err := add(backupManifestFile, manifest); err != nil {
		return err
	}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if rel == "." || rel == backupManifestFile {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return add(rel, info)
	})
	if err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

// --- restore ---

// restoreReport is the JSON Backup receives. Backup reads status and error;
// partial_failure and failures name what did not come back.
type restoreReport struct {
	Status         string   `json:"status"`
	Error          string   `json:"error,omitempty"`
	BackupID       string   `json:"backup_id,omitempty"`
	Kind           string   `json:"kind,omitempty"`
	Databases      int      `json:"databases"`
	ScopesMoved    int      `json:"scopes_moved,omitempty"`
	PreviousData   string   `json:"previous_data,omitempty"`
	PartialFailure bool     `json:"partial_failure"`
	Failures       []string `json:"failures"`
}

func failedReport(err error) restoreReport {
	return restoreReport{Status: "error", Error: err.Error(), PartialFailure: true, Failures: []string{err.Error()}}
}

func removeStaleRestores(dataDir string) {
	entries, _ := os.ReadDir(dataDir)
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), restorePrefix) {
			_ = os.RemoveAll(filepath.Join(dataDir, e.Name()))
		}
	}
}

// restoreUpload unpacks a full backup archive next to the live engine
// folder, then swaps it in while no operation runs. The previous folder is
// kept as database.before-restore-<id>; an older one is removed.
func (a *App) restoreUpload(ctx context.Context, body io.Reader, t *transfer) (restoreReport, int) {
	if a.backups == nil || a.dataDir == "" {
		return failedReport(errors.New("app is not mounted")), http.StatusServiceUnavailable
	}
	if err := a.backups.beginRestore(); err != nil {
		return failedReport(err), http.StatusConflict
	}
	defer a.backups.endRestore()
	id := newBackupID(time.Now())
	staging := filepath.Join(a.dataDir, restorePrefix+id)
	defer os.RemoveAll(staging)
	info, err := unpackBackup(ctx, body, staging)
	if err != nil {
		return failedReport(fmt.Errorf("read the archive: %w", err)), http.StatusBadRequest
	}
	root := filepath.Join(staging, "database")
	if err := engine.SyncTree(root); err != nil {
		return failedReport(err), http.StatusInternalServerError
	}
	report := restoreReport{Status: "ok", BackupID: info.ID, Kind: info.Kind, Failures: []string{}}
	if from := archiveProject(info); from != "" && t.project != "" && from != t.project {
		moved, err := engine.RemapScopes(ctx, root, id, func(raw string) (string, bool) {
			return restoredScope(raw, sdk.RestoreContext{OldProjectID: from, NewProjectID: t.project})
		})
		if err != nil {
			return failedReport(fmt.Errorf("move the backup to this project: %w", err)), http.StatusInternalServerError
		}
		report.ScopesMoved = moved
	}
	previous, err := a.swapEngine(root, id)
	if err != nil {
		return failedReport(err), http.StatusInternalServerError
	}
	report.PreviousData = previous
	a.checkRestored(ctx, info, &report)
	if a.log != nil {
		a.log.Info("database restore finished", "backup", info.ID, "databases", report.Databases, "failures", len(report.Failures), "previous_data", previous)
	}
	return report, http.StatusOK
}

// archiveProject is the one project every database in the backup belongs
// to, or "" when there are several (a global install) or none.
func archiveProject(info backupInfo) string {
	project := ""
	for _, d := range info.Databases {
		p := scopeProject(d.Scope)
		if project != "" && p != project {
			return ""
		}
		project = p
	}
	return project
}

// unpackBackup writes the archive into dst/database in the live layout
// (control.db and databases/<id>/ without registry.json) and returns its
// manifest. Only full backups carry control.db, so only they restore.
func unpackBackup(ctx context.Context, body io.Reader, dst string) (backupInfo, error) {
	var info backupInfo
	root := filepath.Join(dst, "database")
	if err := os.MkdirAll(filepath.Join(root, "databases"), 0700); err != nil {
		return info, err
	}
	gz, err := gzip.NewReader(body)
	if err != nil {
		return info, err
	}
	tr := tar.NewReader(gz)
	haveManifest, haveControl := false, false
	for {
		if err := ctx.Err(); err != nil {
			return info, err
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return info, err
		}
		name := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if name == "." {
			continue
		}
		if path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return info, fmt.Errorf("unsafe path %q", hdr.Name)
		}
		parts := strings.Split(name, "/")
		var target string
		switch {
		case name == backupManifestFile:
			if hdr.Typeflag != tar.TypeReg || hdr.Size > 16<<20 {
				return info, errors.New("manifest.json is not a small file")
			}
			raw, err := io.ReadAll(tr)
			if err != nil {
				return info, err
			}
			if err := json.Unmarshal(raw, &info); err != nil {
				return info, fmt.Errorf("manifest.json: %w", err)
			}
			haveManifest = true
			continue
		case name == "control.db":
			target, haveControl = filepath.Join(root, "control.db"), true
		case name == "databases" && hdr.Typeflag == tar.TypeDir:
			continue
		case parts[0] == "databases" && len(parts) >= 2:
			if !backupDatabaseID(parts[1]) {
				return info, fmt.Errorf("unexpected database folder %q", parts[1])
			}
			if len(parts) == 3 && parts[2] == "registry.json" {
				continue // the registry rows are in control.db
			}
			target = filepath.Join(root, filepath.FromSlash(name))
		default:
			return info, fmt.Errorf("unexpected entry %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0700); err != nil {
				return info, err
			}
		case tar.TypeReg:
			if err := writeRestoredFile(target, tr, hdr.Size); err != nil {
				return info, err
			}
		default:
			return info, fmt.Errorf("%q is not a file or folder", hdr.Name)
		}
	}
	switch {
	case !haveManifest:
		return info, errors.New("manifest.json is missing")
	case info.State != "done" || !backupIDPattern.MatchString(info.ID):
		return info, errors.New("manifest.json is not a finished Database backup")
	case info.Kind != backupKindFull || !haveControl:
		return info, errors.New("only full backups (every database of the install, with control.db) can be restored")
	}
	for _, d := range info.Databases {
		if _, err := os.Stat(filepath.Join(root, "databases", d.ID)); err != nil {
			return info, fmt.Errorf("database %s is listed in manifest.json but missing from the archive", d.Name)
		}
	}
	return info, nil
}

func backupDatabaseID(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func writeRestoredFile(target string, r io.Reader, size int64) error {
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.CopyN(f, r, size)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// swapEngine closes the engine, moves the live folder aside, moves root into
// its place and reopens. If the new folder does not open, the old one comes
// back and the error is returned.
func (a *App) swapEngine(root, id string) (string, error) {
	a.gate.Lock()
	defer a.gate.Unlock()
	if stored, err := a.manager.Stored(context.Background()); err == nil {
		for _, d := range stored {
			if d.Moving {
				return "", fmt.Errorf("database %s is moving between engines; restore after the move ends", d.Name)
			}
		}
	}
	live := a.manager.Root()
	previous := filepath.Join(a.dataDir, beforeRestore+id)
	if err := a.manager.Close(); err != nil && a.log != nil {
		a.log.Warn("closing the engine for a restore", "error", err)
	}
	reopen := func() {
		if m, err := engine.OpenWithConfig(live, a.options); err == nil {
			a.useManager(m)
		} else if a.log != nil {
			a.log.Error("reopening the engine after a failed restore", "error", err)
		}
	}
	if err := os.Rename(live, previous); err != nil {
		reopen()
		return "", fmt.Errorf("move the live databases aside: %w", err)
	}
	if err := os.Rename(root, live); err != nil {
		_ = os.Rename(previous, live)
		reopen()
		return "", fmt.Errorf("move the restored databases into place: %w", err)
	}
	m, err := engine.OpenWithConfig(live, a.options)
	if err != nil {
		_ = os.Rename(live, filepath.Join(a.dataDir, restorePrefix+id+"-failed"))
		_ = os.Rename(previous, live)
		reopen()
		return "", fmt.Errorf("open the restored databases: %w", err)
	}
	a.useManager(m)
	_ = syncDir(a.dataDir)
	removeOlderBeforeRestore(a.dataDir, filepath.Base(previous))
	return previous, nil
}

func (a *App) useManager(m *engine.Manager) {
	a.manager = m
	a.backups.mu.Lock()
	a.backups.manager = m
	a.backups.mu.Unlock()
	a.stats.mu.Lock()
	a.stats.byDB = map[string]databaseStats{}
	a.stats.mu.Unlock()
}

func removeOlderBeforeRestore(dataDir, keep string) {
	entries, _ := os.ReadDir(dataDir)
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), beforeRestore) && e.Name() != keep {
			_ = os.RemoveAll(filepath.Join(dataDir, e.Name()))
		}
	}
}

// checkRestored lists what the restored install cannot serve: databases the
// backup skipped, and registered local databases with no files.
func (a *App) checkRestored(ctx context.Context, info backupInfo, report *restoreReport) {
	for _, s := range info.Skipped {
		report.Failures = append(report.Failures, fmt.Sprintf("%s was not in the backup (%s)", s.Name, s.Reason))
	}
	stored, err := a.manager.Stored(ctx)
	if err != nil {
		report.Failures = append(report.Failures, "list restored databases: "+err.Error())
	}
	inBackup := map[string]bool{}
	for _, d := range info.Databases {
		inBackup[d.ID] = true
	}
	sort.Slice(stored, func(i, j int) bool { return stored[i].Name < stored[j].Name })
	for _, d := range stored {
		if d.Engine != "" {
			continue // its files are on the engine component, not in the backup
		}
		report.Databases++
		if !inBackup[d.ID] {
			if _, err := os.Stat(filepath.Join(a.manager.Root(), "databases", d.ID)); err != nil {
				report.Failures = append(report.Failures, fmt.Sprintf("%s has no files in the backup", d.Name))
			}
		}
	}
	if len(report.Failures) > maxRestoreReport {
		n := len(report.Failures) - maxRestoreReport
		report.Failures = append(report.Failures[:maxRestoreReport], fmt.Sprintf("and %d more", n))
	}
	if len(report.Failures) > 0 {
		// Backup turns status "error" into a partial failure with this text.
		report.Status, report.PartialFailure = "error", true
		report.Error = fmt.Sprintf("restored, but %d item(s) did not come back: %s", len(report.Failures), strings.Join(report.Failures, "; "))
	}
}

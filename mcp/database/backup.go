package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/apteva/apps/mcp/database/enginehost/engine"
	native "github.com/apteva/db"
)

// Online backups: see docs/backups.md. A backup pins its databases, copies
// the registry, copies each database with its adapter's online copy and
// writes manifest.json last. A folder without a manifest is unfinished.

const (
	backupManifestFile = "manifest.json"
	backupPartial      = ".partial"
	backupKindFull     = "full"
	backupKindProject  = "project"
)

var backupIDPattern = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[0-9a-f]{6}$`)

type backupSettings struct {
	dir      string
	keep     int
	schedule string // HH:MM UTC, empty = manual only
	rate     int64  // bytes per second, 0 = no limit
}

func backupSettingsFrom(config map[string]string, dataDir string) (backupSettings, error) {
	s := backupSettings{dir: filepath.Join(dataDir, "backups"), keep: 2, rate: 100 << 20}
	if v := strings.TrimSpace(config["backup_dir"]); v != "" {
		if !filepath.IsAbs(v) {
			return s, fmt.Errorf("backup_dir must be an absolute path")
		}
		s.dir = filepath.Clean(v)
	}
	root := filepath.Join(dataDir, "database")
	if rel, e := filepath.Rel(root, s.dir); e == nil && (rel == "." || !strings.HasPrefix(rel, "..")) {
		return s, fmt.Errorf("backup_dir must not be inside %s", root)
	}
	if v := strings.TrimSpace(config["backup_keep"]); v != "" {
		n, e := strconv.Atoi(v)
		if e != nil || n < 1 || n > 30 {
			return s, fmt.Errorf("backup_keep must be 1 to 30")
		}
		s.keep = n
	}
	if v := strings.TrimSpace(config["backup_schedule"]); v != "" {
		if _, e := time.Parse("15:04", v); e != nil {
			return s, fmt.Errorf("backup_schedule must be HH:MM (UTC) or empty")
		}
		s.schedule = v
	}
	if v := strings.TrimSpace(config["backup_max_mb_per_s"]); v != "" {
		n, e := strconv.ParseInt(v, 10, 64)
		if e != nil || n < 0 || n > 10000 {
			return s, fmt.Errorf("backup_max_mb_per_s must be 0 to 10000")
		}
		s.rate = n << 20
	}
	return s, nil
}

type backupDatabase struct {
	ID      string  `json:"id"`
	Scope   string  `json:"scope"`
	Name    string  `json:"name"`
	Adapter string  `json:"adapter"`
	Bytes   int64   `json:"bytes"`
	Seconds float64 `json:"seconds"`
}

type backupSkipped struct {
	Name   string `json:"name"`
	Scope  string `json:"scope"`
	Reason string `json:"reason"`
}

// backupInfo is both manifest.json and what db_backups_list returns.
type backupInfo struct {
	ID              string           `json:"id"`
	Label           string           `json:"label,omitempty"`
	Project         string           `json:"project,omitempty"` // empty = install-wide (scheduled)
	Kind            string           `json:"kind"`
	State           string           `json:"state"`
	AppVersion      string           `json:"appVersion"`
	AptevaDBVersion string           `json:"aptevadbVersion"`
	Started         time.Time        `json:"started"`
	Finished        time.Time        `json:"finished,omitzero"`
	Bytes           int64            `json:"bytes"`
	BytesDone       int64            `json:"bytesDone,omitempty"`
	BytesEstimate   int64            `json:"bytesEstimate,omitempty"`
	Databases       []backupDatabase `json:"databases"`
	Skipped         []backupSkipped  `json:"skipped"`
	Error           string           `json:"error,omitempty"`
	// Set only when listing for a project: the backup also covers other
	// projects, so this project sees its own part and cannot delete it.
	InstallWide bool `json:"installWide,omitempty"`
}

type backups struct {
	settings   backupSettings
	root       string // engine root, <DataDir>/database
	manager    *engine.Manager
	log        sdk.Logger
	emit       func(topic, project string, data any)
	appVersion string

	mu         sync.Mutex
	running    *backupInfo
	cancel     context.CancelFunc
	lastFailed map[string]backupInfo // by project
	restoring  bool                  // a restore is replacing the engine folder
	life       context.Context
	stop       context.CancelFunc
	wg         sync.WaitGroup
}

func newBackups(settings backupSettings, root string, m *engine.Manager, log sdk.Logger, emit func(string, string, any), version string) (*backups, error) {
	if err := os.MkdirAll(settings.dir, 0700); err != nil {
		return nil, err
	}
	b := &backups{settings: settings, root: root, manager: m, log: log, emit: emit, appVersion: version, lastFailed: map[string]backupInfo{}}
	b.life, b.stop = context.WithCancel(context.Background())
	b.removeStalePartials()
	if settings.schedule != "" {
		b.wg.Add(1)
		go func() {
			defer b.wg.Done()
			b.scheduleWorker(b.life, time.Now)
		}()
	}
	return b, nil
}

// close cancels a running backup and waits for it to clean up.
func (b *backups) close() {
	if b == nil {
		return
	}
	b.stop()
	b.wg.Wait()
}

func backupError(code, format string, args ...any) error {
	return &engine.Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// scopeProject is the project of a stored scope (["project","owner"]).
func scopeProject(scope string) string {
	var parts []string
	if json.Unmarshal([]byte(scope), &parts) != nil || len(parts) == 0 {
		return ""
	}
	return parts[0]
}

// start begins a backup and returns at once. project "" backs up every
// database in the install (the schedule); database "" backs up every
// database of the project.
func (b *backups) start(ctx context.Context, project, database, label string) (backupInfo, error) {
	if len(label) > 120 {
		return backupInfo{}, engine.Invalid("label is at most 120 characters")
	}
	b.mu.Lock()
	manager, restoring := b.manager, b.restoring
	b.mu.Unlock()
	if restoring {
		return backupInfo{}, &engine.Error{Code: "backup_busy", Message: "a restore is running"}
	}
	stored, err := manager.Stored(ctx)
	if err != nil {
		return backupInfo{}, err
	}
	info := backupInfo{Label: label, Project: project, Kind: backupKindProject, State: "running", AppVersion: b.appVersion, AptevaDBVersion: native.Version, Databases: []backupDatabase{}, Skipped: []backupSkipped{}}
	var chosen []engine.StoredDatabase
	whole := true
	for _, d := range stored {
		mine := project == "" || scopeProject(d.Scope) == project
		if !mine {
			whole = false
			continue
		}
		if database != "" && (d.Name != database || d.Scope != scope(project, nil)) {
			continue
		}
		if reason := engine.IsLocalBackupCandidate(d); reason != "" {
			info.Skipped = append(info.Skipped, backupSkipped{Name: d.Name, Scope: d.Scope, Reason: reason})
			continue
		}
		chosen = append(chosen, d)
	}
	if database != "" && len(chosen) == 0 && len(info.Skipped) == 0 {
		return backupInfo{}, backupError("not_found", "database %s does not exist", database)
	}
	// control.db holds every scope and the engine secret: only a backup of
	// every database in the install may carry it.
	if database == "" && whole {
		info.Kind = backupKindFull
	}
	var estimate, nativeBytes int64
	for _, d := range chosen {
		n, e := engine.DirBytes(filepath.Join(b.root, "databases", d.ID))
		if e != nil && !os.IsNotExist(e) {
			return backupInfo{}, e
		}
		estimate += n
		if d.Adapter == "aptevadb" {
			nativeBytes += n
		}
	}
	if err = checkFree(b.settings.dir, estimate+estimate/5); err != nil {
		return backupInfo{}, err
	}
	if err = checkFree(b.root, nativeBytes/5); err != nil {
		return backupInfo{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running != nil {
		return backupInfo{}, &engine.Error{Code: "backup_busy", Message: "backup " + b.running.ID + " is running; one backup runs at a time"}
	}
	if b.restoring {
		return backupInfo{}, &engine.Error{Code: "backup_busy", Message: "a restore is running"}
	}
	if b.life.Err() != nil {
		return backupInfo{}, backupError("storage_error", "database app is closing")
	}
	info.ID = newBackupID(time.Now())
	info.Started = time.Now().UTC()
	info.BytesEstimate = estimate
	partial := filepath.Join(b.settings.dir, info.ID+backupPartial)
	if err = os.Mkdir(partial, 0700); err != nil {
		return backupInfo{}, err
	}
	runCtx, cancel := context.WithCancel(b.life)
	running := info
	b.running, b.cancel = &running, cancel
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		defer cancel()
		b.run(runCtx, partial, &running, chosen)
	}()
	return info, nil
}

func newBackupID(now time.Time) string {
	var r [3]byte
	_, _ = rand.Read(r[:])
	return now.UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(r[:])
}

func (b *backups) progress(update func(*backupInfo)) {
	b.mu.Lock()
	if b.running != nil {
		update(b.running)
	}
	b.mu.Unlock()
}

func (b *backups) run(ctx context.Context, partial string, info *backupInfo, chosen []engine.StoredDatabase) {
	if b.log != nil {
		b.log.Info("database backup started", "id", info.ID, "kind", info.Kind, "project", info.Project, "databases", len(chosen), "bytes_estimate", info.BytesEstimate)
	}
	final, err := b.copyAll(ctx, partial, info, chosen)
	if err == nil {
		err = b.publish(partial, final)
	}
	final.Finished = time.Now().UTC()
	if err != nil {
		_ = os.RemoveAll(partial)
		final.State, final.Error = "failed", publicBackupError(err)
	} else {
		final.State = "done"
	}
	b.mu.Lock()
	b.running, b.cancel = nil, nil
	if err != nil {
		b.lastFailed[final.Project] = final
	} else {
		delete(b.lastFailed, final.Project)
	}
	b.mu.Unlock()
	seconds := final.Finished.Sub(final.Started).Seconds()
	event := map[string]any{"id": final.ID, "kind": final.Kind, "label": final.Label, "bytes": final.Bytes, "databases": len(final.Databases), "skipped": len(final.Skipped), "seconds": seconds}
	if err != nil {
		event["error"] = final.Error
		if b.log != nil {
			b.log.Warn("database backup failed", "id", final.ID, "seconds", seconds, "error", err)
		}
		b.emit("backup.failed", final.Project, event)
		return
	}
	if b.log != nil {
		b.log.Info("database backup finished", "id", final.ID, "kind", final.Kind, "bytes", final.Bytes, "databases", len(final.Databases), "skipped", len(final.Skipped), "seconds", seconds)
	}
	b.emit("backup.done", final.Project, event)
	b.retain(final.Project)
}

// copyAll pins every chosen database, copies the registry, then copies each
// database in turn, releasing its pin as soon as its copy is done.
func (b *backups) copyAll(ctx context.Context, partial string, info *backupInfo, chosen []engine.StoredDatabase) (backupInfo, error) {
	out := *info
	out.Databases = []backupDatabase{}
	out.Skipped = append([]backupSkipped{}, info.Skipped...)
	pins := make([]*engine.BackupPin, 0, len(chosen))
	defer func() {
		for _, p := range pins {
			p.Release()
		}
	}()
	for _, d := range chosen {
		p, err := b.manager.PinForBackup(ctx, d.Scope, d.Name)
		var known *engine.Error
		if errors.As(err, &known) && (known.Code == "database_moving" || known.Code == "database_moved" || known.Code == "not_found") {
			out.Skipped = append(out.Skipped, backupSkipped{Name: d.Name, Scope: d.Scope, Reason: known.Message})
			continue
		}
		if err != nil {
			return out, err
		}
		pins = append(pins, p)
	}
	// After the pins: control.db then lists exactly the databases copied
	// below (plus any created since, whose files are not in the backup).
	if out.Kind == backupKindFull {
		if err := b.manager.BackupRegistry(ctx, filepath.Join(partial, "control.db")); err != nil {
			return out, err
		}
	}
	var done int64
	for i, p := range pins {
		dir := filepath.Join(partial, "databases", p.Info.ID)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return out, err
		}
		rows, err := p.Rows(ctx)
		if err != nil {
			return out, err
		}
		if err = writeJSONFile(filepath.Join(dir, "registry.json"), rows); err != nil {
			return out, err
		}
		started := time.Now()
		base := done
		err = p.Copy(ctx, dir, engine.BackupOptions{MaxBytesPerSecond: b.settings.rate, Progress: func(n int64) {
			b.progress(func(r *backupInfo) { r.BytesDone = base + n })
		}})
		if err != nil {
			return out, fmt.Errorf("%s: %w", p.Info.Name, err)
		}
		n, err := engine.DirBytes(dir)
		if err != nil {
			return out, err
		}
		pins[i].Release()
		done += n
		out.Bytes += n
		out.Databases = append(out.Databases, backupDatabase{ID: p.Info.ID, Scope: p.Info.Scope, Name: p.Info.Name, Adapter: p.Info.Adapter, Bytes: n, Seconds: time.Since(started).Seconds()})
		b.progress(func(r *backupInfo) { r.BytesDone = done; r.Databases = append([]backupDatabase{}, out.Databases...) })
	}
	if info, err := os.Stat(filepath.Join(partial, "control.db")); err == nil {
		out.Bytes += info.Size()
	}
	return out, ctx.Err()
}

// publish makes the copy durable, writes the manifest last and renames the
// folder into place.
func (b *backups) publish(partial string, info backupInfo) error {
	if err := engine.SyncTree(partial); err != nil {
		return err
	}
	done := info
	done.State, done.Finished, done.BytesDone, done.BytesEstimate = "done", time.Now().UTC(), 0, 0
	if err := writeJSONFile(filepath.Join(partial, backupManifestFile), done); err != nil {
		return err
	}
	if err := syncDir(partial); err != nil {
		return err
	}
	if err := os.Rename(partial, filepath.Join(b.settings.dir, info.ID)); err != nil {
		return err
	}
	return syncDir(b.settings.dir)
}

func writeJSONFile(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(append(data, '\n')); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func checkFree(dir string, need int64) error {
	if need <= 0 {
		return nil
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return err
	}
	free := int64(uint64(st.Bavail) * uint64(st.Bsize))
	if free < need {
		return backupError("resource_limit", "backup needs %d MiB free on %s; %d MiB available", need>>20, dir, free>>20)
	}
	return nil
}

func publicBackupError(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled: the app stopped during the backup"
	case errors.Is(err, syscall.ENOSPC):
		return "the backup disk is full"
	}
	return err.Error()
}

// finished lists finished backups, newest first.
func (b *backups) finished() []backupInfo {
	entries, err := os.ReadDir(b.settings.dir)
	if err != nil {
		return nil
	}
	out := []backupInfo{}
	for _, e := range entries {
		if !e.IsDir() || !backupIDPattern.MatchString(e.Name()) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(b.settings.dir, e.Name(), backupManifestFile))
		if err != nil {
			continue
		}
		var info backupInfo
		if json.Unmarshal(data, &info) != nil || info.ID != e.Name() {
			continue
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

// visible reports whether a project's caller may see all of a backup and
// delete it:
// its own, or an install-wide one that holds only its databases.
func visible(info backupInfo, project string) bool {
	if info.Project == project {
		return true
	}
	if info.Project != "" {
		return false
	}
	for _, d := range info.Databases {
		if scopeProject(d.Scope) != project {
			return false
		}
	}
	return true
}

// shared is a project's view of an install-wide backup: its own databases
// and their size, and nothing that names another project's.
func shared(info backupInfo, project string) backupInfo {
	info.InstallWide = true
	info.Databases = filterDatabases(info.Databases, project)
	info.Bytes = 0
	for _, d := range info.Databases {
		info.Bytes += d.Bytes
	}
	skipped := []backupSkipped{}
	for _, s := range info.Skipped {
		if scopeProject(s.Scope) == project {
			skipped = append(skipped, s)
		}
	}
	info.Skipped = skipped
	if info.Error != "" {
		info.Error = "the install-wide backup failed; the app log has the reason"
	}
	return info
}

func (b *backups) list(project string) []backupInfo {
	out := []backupInfo{}
	b.mu.Lock()
	if b.running != nil {
		if b.running.Project == project {
			out = append(out, *b.running)
		} else if b.running.Project == "" {
			out = append(out, shared(*b.running, project))
		}
	}
	if f, ok := b.lastFailed[project]; ok {
		out = append(out, f)
	}
	if f, ok := b.lastFailed[""]; ok && project != "" {
		out = append(out, shared(f, project))
	}
	b.mu.Unlock()
	for _, info := range b.finished() {
		if len(out) > 0 && out[0].ID == info.ID {
			continue // just finished, and still listed as running
		}
		if visible(info, project) {
			out = append(out, info)
		} else if info.Project == "" {
			if s := shared(info, project); len(s.Databases)+len(s.Skipped) > 0 {
				out = append(out, s)
			}
		}
	}
	// Newest first: a failure that a later backup followed is not the latest.
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

func filterDatabases(in []backupDatabase, project string) []backupDatabase {
	out := []backupDatabase{}
	for _, d := range in {
		if scopeProject(d.Scope) == project {
			out = append(out, d)
		}
	}
	return out
}

func (b *backups) remove(project, id string, confirm bool) (any, error) {
	if !confirm {
		return nil, engine.Invalid("confirm=true is required")
	}
	if !backupIDPattern.MatchString(id) {
		return nil, backupError("not_found", "backup %s does not exist", id)
	}
	doomed, err := b.claimRemoval(project, id)
	if err != nil {
		return nil, err
	}
	if doomed != "" {
		if err = os.RemoveAll(doomed); err != nil {
			return nil, err
		}
		_ = syncDir(b.settings.dir)
	}
	return map[string]any{"deleted": id}, nil
}

// claimRemoval renames a finished backup to an unfinished folder, so its
// files can be deleted without holding the lock; a crash in between leaves a
// partial that the next start removes. "" means only a failure was forgotten.
func (b *backups) claimRemoval(project, id string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running != nil && b.running.ID == id {
		return "", &engine.Error{Code: "backup_busy", Message: "backup " + id + " is running"}
	}
	if f, ok := b.lastFailed[project]; ok && f.ID == id {
		delete(b.lastFailed, project)
		return "", nil
	}
	dir := filepath.Join(b.settings.dir, id)
	data, err := os.ReadFile(filepath.Join(dir, backupManifestFile))
	if err != nil {
		return "", backupError("not_found", "backup %s does not exist", id)
	}
	var info backupInfo
	if json.Unmarshal(data, &info) != nil {
		return "", backupError("not_found", "backup %s does not exist", id)
	}
	if !visible(info, project) {
		if info.Project == "" && len(shared(info, project).Databases) > 0 {
			return "", backupError("permission_denied", "backup %s also holds other projects' databases and cannot be deleted from this project", id)
		}
		return "", backupError("not_found", "backup %s does not exist", id)
	}
	doomed := dir + backupPartial
	if err = os.Rename(dir, doomed); err != nil {
		return "", err
	}
	return doomed, nil
}

// retain deletes a project's finished backups beyond backup_keep, oldest
// first, and unfinished folders no running backup owns.
func (b *backups) retain(project string) {
	kept := 0
	for _, info := range b.finished() {
		if info.Project != project {
			continue
		}
		if kept++; kept <= b.settings.keep {
			continue
		}
		if err := os.RemoveAll(filepath.Join(b.settings.dir, info.ID)); err != nil && b.log != nil {
			b.log.Warn("database backup retention failed", "id", info.ID, "error", err)
		}
	}
	b.removeStalePartials()
	_ = syncDir(b.settings.dir)
}

func (b *backups) removeStalePartials() {
	entries, err := os.ReadDir(b.settings.dir)
	if err != nil {
		return
	}
	b.mu.Lock()
	running := ""
	if b.running != nil {
		running = b.running.ID
	}
	b.mu.Unlock()
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, backupPartial) || strings.TrimSuffix(name, backupPartial) == running {
			continue
		}
		if !backupIDPattern.MatchString(strings.TrimSuffix(name, backupPartial)) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(b.settings.dir, name))
	}
}

// beginRestore claims the install for one restore; backups and other
// restores are refused until endRestore.
func (b *backups) beginRestore() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.restoring:
		return &engine.Error{Code: "backup_busy", Message: "another restore is running"}
	case b.running != nil:
		return &engine.Error{Code: "backup_busy", Message: "backup " + b.running.ID + " is running; restore after it ends"}
	}
	b.restoring = true
	return nil
}

func (b *backups) endRestore() {
	b.mu.Lock()
	b.restoring = false
	b.mu.Unlock()
}

// nextScheduled is the next HH:MM UTC strictly after now.
func nextScheduled(now time.Time, hhmm string) time.Time {
	t, _ := time.Parse("15:04", hhmm)
	now = now.UTC()
	next := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

// scheduleWorker backs up every database of the install once a day at
// backup_schedule, until ctx ends. It runs as the app's own goroutine rather
// than an SDK worker: SDK schedules take only "@every", and an unscheduled
// worker is dispatched once per project, while this is one install-wide
// job. A run missed while the app was down is not made up.
func (b *backups) scheduleWorker(ctx context.Context, now func() time.Time) {
	for {
		wait := time.Until(nextScheduled(now(), b.settings.schedule))
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		if _, err := b.start(ctx, "", "", "scheduled"); err != nil && b.log != nil {
			b.log.Warn("scheduled database backup did not start", "error", err)
			b.emit("backup.failed", "", map[string]any{"error": publicBackupError(err), "scheduled": true})
		}
	}
}

// backupOp serves db_backup, db_backups_list and db_backup_delete. Backups
// belong to the caller's project; private app scopes cannot manage them.
func (a *App) backupOp(ctx context.Context, scopeKey, op string, r engine.Request) (any, error) {
	if a.backups == nil {
		return nil, backupError("storage_error", "app is not mounted")
	}
	var parts []string
	if json.Unmarshal([]byte(scopeKey), &parts) != nil || len(parts) != 2 || parts[0] == "" || parts[1] != "" {
		return nil, backupError("permission_denied", "backups belong to a project")
	}
	project := parts[0]
	if op == "backup_restore" {
		return nil, providerOnly()
	}
	switch op {
	case "backup":
		return a.backups.start(ctx, project, r.Database, r.Label)
	case "backups_list":
		return map[string]any{"backups": a.backups.list(project), "dir": a.backups.settings.dir, "keep": a.backups.settings.keep, "schedule": a.backups.settings.schedule}, nil
	}
	return a.backups.remove(project, r.ID, r.Confirm)
}

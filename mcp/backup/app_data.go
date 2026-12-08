package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// App-data backups let any app that keeps live data outside SQLite (the
// Database app's AptevaDB/Pebble stores, for example) hand Backup a
// consistent archive instead of the raw files a platform snapshot copies.
//
// Backup reuses each provider's own backup tools. A profile names them; an
// app without a profile is expected to offer the default names:
//
//	backup  (profile args, or {scope_kind:"app_data", scope_id:<app>, supports_streaming:true})
//	  → {archive_url}             ready now: download it
//	  → {id, state:"running"}     started: poll status until it is done
//	status  {id, download:true}
//	  → {id, state, download_url, error}, or {backups:[...]} holding it.
//	    state running|done|failed; download_url (or downloadUrl) is a
//	    one-time link to the finished backup as a gzip tar with
//	    manifest.json at its root.
//	restore (profile args, or {scope_kind, scope_id}) plus prepare_stream:true
//	  → {upload_url}              Backup POSTs the verified archive; the
//	                              response body is the JSON restore report
//
// The operator binds the provider to Backup's app_data_provider role; Backup
// only ever calls bound apps. Links must be HTTPS, or HTTP on loopback.
const (
	appDataScopeKind    = "app_data"
	appDataProviderRole = "app_data_provider"
	appDataSnapshotTool = "app_backup_snapshot"
	appDataRestoreTool  = "app_backup_restore"
)

// appDataProfile names a provider's existing backup tools and the fixed
// arguments Backup sends them. Empty Args means the generic scope args.
type appDataProfile struct {
	Backup      string
	BackupArgs  map[string]any
	Status      string
	Restore     string
	RestoreArgs map[string]any
}

// appDataProfiles maps provider apps to their own tools. Adding a provider
// is a row here plus its name in the role's compatible_app_names; the flow
// itself is the same for every app.
var appDataProfiles = map[string]appDataProfile{
	"database": {
		Backup:      "db_backup",
		BackupArgs:  map[string]any{"install_wide": true, "label": "Backup app"},
		Status:      "db_backups_list",
		Restore:     "db_backup_restore",
		RestoreArgs: map[string]any{},
	},
}

func appDataProfileFor(app string) appDataProfile {
	if p, ok := appDataProfiles[app]; ok {
		return p
	}
	return appDataProfile{Backup: appDataSnapshotTool, Restore: appDataRestoreTool}
}

// args returns a fresh copy so callers can add keys without touching the
// shared table.
func (p appDataProfile) args(fixed map[string]any, s Scope) map[string]any {
	out := map[string]any{}
	if fixed == nil {
		out["scope_kind"] = appDataScopeKind
		out["scope_id"] = s.SourceApp
	}
	for k, v := range fixed {
		out[k] = v
	}
	return out
}

func appDataProviders(ctx *sdk.AppCtx) []string {
	if ctx == nil || ctx.Manifest() == nil || len(ctx.IntegrationsFor(appDataProviderRole)) == 0 {
		return nil
	}
	// BoundIntegration.AppName comes from the legacy agent directory and can
	// name an unrelated agent with the same numeric id, so the provider names
	// come from this role's closed compatible_app_names list. The platform
	// still authorizes each call against the bound install id.
	names := []string{}
	for _, dep := range ctx.Manifest().Requires.Integrations {
		if dep.Role == appDataProviderRole {
			names = append(names, dep.CompatibleAppNames...)
		}
	}
	sort.Strings(names)
	return names
}

func validateAppDataScope(s Scope) error {
	if s.SourceApp == "" {
		return errors.New("app_data backups require source_app (the provider app's name)")
	}
	if s.ID != "" && s.ID != s.SourceApp {
		return errors.New("app_data scope_id must equal source_app")
	}
	if s.Config.Method != "" || len(s.Config.Paths) > 0 {
		return errors.New("app_data backups do not take source_config")
	}
	if strings.ContainsAny(s.SourceApp, "/\\ ") {
		return errors.New("invalid app_data source_app")
	}
	return nil
}

// requireAppDataProvider is checked when a scope is created and again before
// every snapshot or restore: a binding removed later must stop the calls.
func requireAppDataProvider(ctx *sdk.AppCtx, s *Scope) error {
	if err := validateAppDataScope(*s); err != nil {
		return err
	}
	s.ID = s.SourceApp
	for _, name := range appDataProviders(ctx) {
		if name == s.SourceApp {
			return nil
		}
	}
	return fmt.Errorf("%s is not bound to Backup's app data role; bind it in Backup's install settings first", s.SourceApp)
}

func addAppDataScopes(ctx *sdk.AppCtx, out map[string]any) {
	apps := []map[string]any{}
	for _, name := range appDataProviders(ctx) {
		apps = append(apps, map[string]any{"app": name})
	}
	out["app_data_bound"] = len(apps) > 0
	out["app_data"] = apps
}

// appDataPollInterval is how often Backup asks a provider about a backup it
// started. Tests shorten it.
var appDataPollInterval = 3 * time.Second

// appDataBackupEntry is one backup as a provider's status tool reports it.
type appDataBackupEntry struct {
	ID             string `json:"id"`
	State          string `json:"state"`
	Error          string `json:"error"`
	DownloadURL    string `json:"download_url"`
	DownloadURLAlt string `json:"downloadUrl"`
	ArchiveURL     string `json:"archive_url"`
	BytesDone      *int64 `json:"bytesDone"`
	BytesDoneAlt   *int64 `json:"bytes_done"`
	raw            json.RawMessage
}

func (e appDataBackupEntry) link() string {
	for _, v := range []string{e.DownloadURL, e.DownloadURLAlt, e.ArchiveURL} {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (e appDataBackupEntry) progress() (int64, bool) {
	if e.BytesDone != nil {
		return *e.BytesDone, true
	}
	if e.BytesDoneAlt != nil {
		return *e.BytesDoneAlt, true
	}
	return 0, false
}

// decodeAppDataEntry reads a status reply: the backup itself, or a list
// under "backups" that holds it.
func decodeAppDataEntry(raw json.RawMessage, id string) (appDataBackupEntry, bool, error) {
	var list struct {
		Backups []json.RawMessage `json:"backups"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return appDataBackupEntry{}, false, err
	}
	candidates := list.Backups
	if list.Backups == nil {
		candidates = []json.RawMessage{raw}
	}
	for _, c := range candidates {
		var e appDataBackupEntry
		if err := json.Unmarshal(c, &e); err != nil {
			return appDataBackupEntry{}, false, err
		}
		if e.ID == id || (list.Backups == nil && e.ID == "") {
			// A provider answering with the backup itself may omit its id.
			e.raw = c
			return e, true, nil
		}
	}
	return appDataBackupEntry{}, false, nil
}

// streamAppDataSnapshot runs a provider's own backup: start it, wait until
// the provider reports it done with a download link, then download it.
func streamAppDataSnapshot(opCtx context.Context, ctx *sdk.AppCtx, dst io.Writer, scope Scope) (int64, string, error) {
	profile := appDataProfileFor(scope.SourceApp)
	app := scope.SourceApp
	args := profile.args(profile.BackupArgs, scope)
	if profile.BackupArgs == nil {
		args["supports_streaming"] = true
	}
	var started json.RawMessage
	prepared := progressFrom(opCtx).wait()
	err := sdk.CallAppResultContext(opCtx, ctx.PlatformAPI(), app, profile.Backup, args, &started)
	prepared()
	if err != nil {
		return 0, "", fmt.Errorf("%s.%s: %w", app, profile.Backup, err)
	}
	var entry appDataBackupEntry
	if err := json.Unmarshal(started, &entry); err != nil {
		return 0, "", fmt.Errorf("decode %s.%s reply: %w", app, profile.Backup, err)
	}
	entry.raw = started
	var withManifest struct {
		Manifest json.RawMessage `json:"manifest"`
	}
	_ = json.Unmarshal(started, &withManifest)
	for entry.link() == "" {
		if entry.State == "failed" {
			return 0, "", fmt.Errorf("%s backup %s failed: %s", app, entry.ID, entry.Error)
		}
		if entry.ID == "" || profile.Status == "" {
			return 0, "", fmt.Errorf("%s.%s returned neither a download link nor a backup id to follow", app, profile.Backup)
		}
		if entry, err = waitAppDataBackup(opCtx, ctx, app, profile.Status, entry.ID); err != nil {
			return 0, "", err
		}
		withManifest.Manifest = nil
	}
	manifest := string(entry.raw)
	if len(withManifest.Manifest) > 0 && string(withManifest.Manifest) != "null" {
		manifest = string(withManifest.Manifest)
	}
	n, err := downloadProviderArchive(opCtx, entry.link(), dst)
	return n, manifest, err
}

// waitAppDataBackup polls the provider's status tool until the backup is
// done (with a link) or failed. A provider that reports bytes copied must
// keep them moving, so a stuck backup still hits Backup's idle limit; one
// that reports only its state counts each "running" answer as alive.
func waitAppDataBackup(opCtx context.Context, ctx *sdk.AppCtx, app, tool, id string) (appDataBackupEntry, error) {
	progress := progressFrom(opCtx)
	last, seen := int64(-1), false
	timer := time.NewTimer(appDataPollInterval)
	defer timer.Stop()
	for {
		select {
		case <-opCtx.Done():
			return appDataBackupEntry{}, opCtx.Err()
		case <-timer.C:
		}
		var raw json.RawMessage
		if err := sdk.CallAppResultContext(opCtx, ctx.PlatformAPI(), app, tool, map[string]any{"id": id, "download": true}, &raw); err != nil {
			return appDataBackupEntry{}, fmt.Errorf("%s.%s: %w", app, tool, err)
		}
		entry, found, err := decodeAppDataEntry(raw, id)
		if err != nil {
			return appDataBackupEntry{}, fmt.Errorf("decode %s.%s reply: %w", app, tool, err)
		}
		if !found {
			return appDataBackupEntry{}, fmt.Errorf("%s backup %s is no longer listed by %s", app, id, tool)
		}
		switch entry.State {
		case "failed", "cancelled":
			return entry, fmt.Errorf("%s backup %s failed: %s", app, id, entry.Error)
		case "done", "finished", "success":
			if entry.link() == "" {
				return entry, fmt.Errorf("%s backup %s finished but %s gave no download link; upgrade the provider app", app, id, tool)
			}
			return entry, nil
		}
		if n, ok := entry.progress(); ok {
			if !seen || n != last {
				progress.touch()
			}
			last, seen = n, true
		} else {
			progress.touch()
		}
		timer.Reset(appDataPollInterval)
	}
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// App-data backups let any app that keeps live data outside SQLite (the
// Database app's AptevaDB/Pebble stores, for example) hand Backup a
// consistent archive instead of the raw files a platform snapshot copies.
//
// Backup runs the provider's own backup tools. The provider says which ones
// in its apteva.yaml, by tagging them in provides.mcp_tools[].meta:
//
//	io.apteva/backup:     start | status | restore
//	io.apteva/backupArgs: {...}   fixed arguments Backup sends that tool
//
// Backup reads the tags from the provider's tools/list through the platform's
// app proxy. A provider with no tags is expected to offer the default tools,
// app_backup_snapshot and app_backup_restore, called with
// {scope_kind:"app_data", scope_id:<app>}.
//
//	start   (backupArgs, or the scope args plus supports_streaming:true)
//	  → {archive_url}             ready now: download it
//	  → {id, state:"running"}     started: poll status until it is done
//	status  {id, download:true}
//	  → {id, state, download_url, error}, or {backups:[...]} holding it.
//	    state running|done|failed; download_url (or downloadUrl) is a
//	    one-time link to the finished backup as a gzip tar with
//	    manifest.json at its root.
//	restore (backupArgs, or the scope args) plus prepare_stream:true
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
	appDataMetaRole     = "io.apteva/backup"
	appDataMetaArgs     = "io.apteva/backupArgs"
)

// appDataTools are the provider tools Backup runs and the fixed arguments it
// sends them. Nil args mean the generic scope args.
type appDataTools struct {
	Start       string
	StartArgs   map[string]any
	Status      string
	Restore     string
	RestoreArgs map[string]any
}

// providerTool is one entry of an app's MCP tools/list.
type providerTool struct {
	Name string         `json:"name"`
	Meta map[string]any `json:"_meta"`
}

// providerToolLister lets tests answer tools/list without a platform.
type providerToolLister interface {
	ListAppTools(ctx context.Context, app string) ([]providerTool, error)
}

// appDataToolsFor reads which of the provider's tools are tagged for
// backups. An app with no tags gets the default tools.
func appDataToolsFor(opCtx context.Context, ctx *sdk.AppCtx, app string) (appDataTools, error) {
	var (
		tools []providerTool
		err   error
	)
	if lister, ok := ctx.PlatformAPI().(providerToolLister); ok {
		tools, err = lister.ListAppTools(opCtx, app)
	} else {
		tools, err = listProviderTools(opCtx, app)
	}
	if err != nil {
		return appDataTools{}, fmt.Errorf("read %s's backup tools: %w", app, err)
	}
	return appDataToolsFromList(app, tools)
}

func appDataToolsFromList(app string, tools []providerTool) (appDataTools, error) {
	var out appDataTools
	tagged := false
	for _, t := range tools {
		role, _ := t.Meta[appDataMetaRole].(string)
		if role == "" {
			continue
		}
		tagged = true
		var args map[string]any
		if raw, ok := t.Meta[appDataMetaArgs]; ok && raw != nil {
			m, ok := raw.(map[string]any)
			if !ok {
				return appDataTools{}, fmt.Errorf("%s.%s: %s must be an object", app, t.Name, appDataMetaArgs)
			}
			args = m
		}
		var slot *string
		switch role {
		case "start":
			slot, out.StartArgs = &out.Start, args
		case "status":
			slot = &out.Status
		case "restore":
			slot, out.RestoreArgs = &out.Restore, args
		default:
			return appDataTools{}, fmt.Errorf("%s.%s: unknown %s value %q", app, t.Name, appDataMetaRole, role)
		}
		if *slot != "" {
			return appDataTools{}, fmt.Errorf("%s tags two %q backup tools: %s and %s", app, role, *slot, t.Name)
		}
		*slot = t.Name
	}
	if !tagged {
		return appDataTools{Start: appDataSnapshotTool, Restore: appDataRestoreTool}, nil
	}
	if out.Start == "" {
		return appDataTools{}, fmt.Errorf("%s tags backup tools but none as start", app)
	}
	return out, nil
}

// listProviderTools asks the bound provider for its tools/list through the
// platform's app proxy. The platform checks the binding and, for a provider
// installed in a project, runs the call in that project.
func listProviderTools(opCtx context.Context, app string) ([]providerTool, error) {
	token := os.Getenv("APTEVA_OUTBOUND_TOKEN")
	if token == "" {
		token = os.Getenv("APTEVA_APP_TOKEN")
	}
	gateway := strings.TrimRight(os.Getenv("APTEVA_GATEWAY_URL"), "/")
	if token == "" || gateway == "" {
		return nil, errors.New("platform gateway is not configured")
	}
	body := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	req, err := http.NewRequestWithContext(opCtx, http.MethodPost, gateway+"/api/apps/callback/apps/"+url.PathEscape(app)+"/proxy/mcp", body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if id := os.Getenv("APTEVA_INSTALL_ID"); id != "" {
		req.Header.Set("X-Apteva-App-Install-ID", id)
	}
	client := *platformTransferClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("http %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var rpc struct {
		Result struct {
			Tools []providerTool `json:"tools"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &rpc); err != nil {
		return nil, fmt.Errorf("decode tools/list: %w", err)
	}
	if rpc.Error != nil {
		return nil, errors.New(rpc.Error.Message)
	}
	return rpc.Result.Tools, nil
}

// scopeArgs returns a fresh copy of fixed, or the generic scope args when
// the provider declared none.
func scopeArgs(fixed map[string]any, s Scope) map[string]any {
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
	app := scope.SourceApp
	tools, err := appDataToolsFor(opCtx, ctx, app)
	if err != nil {
		return 0, "", err
	}
	args := scopeArgs(tools.StartArgs, scope)
	if tools.StartArgs == nil {
		args["supports_streaming"] = true
	}
	var started json.RawMessage
	prepared := progressFrom(opCtx).wait()
	err = sdk.CallAppResultContext(opCtx, ctx.PlatformAPI(), app, tools.Start, args, &started)
	prepared()
	if err != nil {
		return 0, "", fmt.Errorf("%s.%s: %w", app, tools.Start, err)
	}
	var entry appDataBackupEntry
	if err := json.Unmarshal(started, &entry); err != nil {
		return 0, "", fmt.Errorf("decode %s.%s reply: %w", app, tools.Start, err)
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
		if entry.ID == "" || tools.Status == "" {
			return 0, "", fmt.Errorf("%s.%s returned neither a download link nor a backup id to follow", app, tools.Start)
		}
		if entry, err = waitAppDataBackup(opCtx, ctx, app, tools.Status, entry.ID); err != nil {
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

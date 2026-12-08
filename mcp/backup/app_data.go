package main

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// App-data backups let any app that keeps live data outside SQLite (the
// Database app's AptevaDB/Pebble stores, for example) hand Backup a
// consistent archive instead of the raw files a platform snapshot copies.
//
// Contract for a provider app (same streaming protocol as Fleet tenants):
//
//	app_backup_snapshot {scope_kind:"app_data", scope_id:<app>, supports_streaming:true}
//	  → {archive_url, manifest?}   a gzip tar with manifest.json, served once
//	app_backup_restore  {scope_kind:"app_data", scope_id:<app>, prepare_stream:true}
//	  → {upload_url}               Backup POSTs the verified archive; the
//	                               response body is the JSON restore report
//
// Both tools should be exposure: app_only. The operator binds the provider to
// Backup's app_data_provider role; Backup only ever calls bound apps.
const (
	appDataScopeKind    = "app_data"
	appDataProviderRole = "app_data_provider"
	appDataSnapshotTool = "app_backup_snapshot"
	appDataRestoreTool  = "app_backup_restore"
)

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

package main

// Device choice for mobile dev runs. The Simulator app owns the devices;
// Code remembers which one each repository runs on and passes it along.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// SimDevice is a device model plus an optional system version, using the
// identifiers Simulator's sims_devices returns.
type SimDevice struct {
	Platform   string `json:"platform"`
	DeviceType string `json:"device_type"`
	Image      string `json:"image,omitempty"`
	Name       string `json:"name,omitempty"`
}

func dbGetSimDevice(db *sql.DB, repoID int64, platform string) (*SimDevice, error) {
	var d SimDevice
	err := db.QueryRow(`SELECT platform, device_type, image, name FROM repo_sim_devices WHERE repo_id = ? AND platform = ?`,
		repoID, platform).Scan(&d.Platform, &d.DeviceType, &d.Image, &d.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// dbSetSimDevice saves the choice; an empty device type clears it.
func dbSetSimDevice(db *sql.DB, repoID int64, d SimDevice) error {
	if d.DeviceType == "" {
		_, err := db.Exec(`DELETE FROM repo_sim_devices WHERE repo_id = ?`, repoID)
		return err
	}
	_, err := db.Exec(`INSERT INTO repo_sim_devices (repo_id, platform, device_type, image, name) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(repo_id) DO UPDATE SET platform = excluded.platform, device_type = excluded.device_type,
			image = excluded.image, name = excluded.name`, repoID, d.Platform, d.DeviceType, d.Image, d.Name)
	return err
}

// resolveSimDevice returns the device named by the caller, else the one saved
// for the repository. Nil leaves the choice to Simulator's own default.
func resolveSimDevice(db *sql.DB, in startDevInput, platform string) (*SimDevice, error) {
	saved, err := dbGetSimDevice(db, in.Repo.ID, platform)
	if err != nil {
		return nil, err
	}
	if in.DeviceType == "" && in.DeviceImage == "" {
		return saved, nil
	}
	d := &SimDevice{Platform: platform, DeviceType: in.DeviceType, Image: in.DeviceImage}
	if saved != nil && saved.DeviceType == d.DeviceType {
		d.Name = saved.Name
	}
	return d, nil
}

const iosDeviceTypePrefix = "com.apple.CoreSimulator.SimDeviceType."

// simDeviceName turns an identifier such as "iPhone-17-Pro" or "pixel_8" into
// a readable name.
func simDeviceName(deviceType string) string {
	name := strings.TrimPrefix(deviceType, iosDeviceTypePrefix)
	name = strings.TrimSpace(strings.NewReplacer("-", " ", "_", " ").Replace(name))
	if strings.HasPrefix(name, "pixel") {
		name = "P" + name[1:]
	}
	return name
}

var swiftApplePlatform = regexp.MustCompile(`\.(iOS|watchOS|tvOS|visionOS)\(`)

// swiftPackagePlatforms lists the simulator platforms a Package.swift names.
func swiftPackagePlatforms(manifest string) map[string]bool {
	out := map[string]bool{}
	for _, m := range swiftApplePlatform.FindAllStringSubmatch(manifest, -1) {
		out[m[1]] = true
	}
	return out
}

// requireNonPhoneDevice rejects a run that would build a Watch, TV or Vision
// only package for Simulator's default iPhone.
func requireNonPhoneDevice(srcDir string) error {
	for _, pattern := range []string{"*.xcodeproj", "*.xcworkspace"} {
		if found, _ := filepath.Glob(filepath.Join(srcDir, pattern)); len(found) > 0 {
			return nil
		}
	}
	body, err := os.ReadFile(filepath.Join(srcDir, "Package.swift"))
	if err != nil {
		return nil
	}
	platforms := swiftPackagePlatforms(string(body))
	if len(platforms) == 0 || platforms["iOS"] {
		return nil
	}
	return errors.New("this package has no iPhone or iPad target; choose a Watch, TV or Vision device first (the Device button, or device_type from Simulator's sims_devices)")
}

// ─── HTTP ───────────────────────────────────────────────────────────

// mobilePlatform returns "ios", "android", or "" for other repositories.
func (a *App) mobilePlatform(repo *Repo) string {
	fw := detectDevFramework(a.storeFor(repo), repo.Slug)
	if def := devFrameworkByName(fw); def != nil && def.RemoteRunner == simulatorAppName {
		return fw
	}
	return ""
}

// httpSimDevice reads or saves the repository's device. PUT with an empty
// device_type goes back to Simulator's default.
func (a *App) httpSimDevice(w http.ResponseWriter, r *http.Request, repo *Repo) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		httpErr(w, http.StatusMethodNotAllowed, "GET or PUT")
		return
	}
	platform := a.mobilePlatform(repo)
	if r.Method == http.MethodPut {
		var d SimDevice
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&d) != nil {
			httpErr(w, http.StatusBadRequest, "device_type required")
			return
		}
		if platform == "" {
			httpErr(w, http.StatusBadRequest, "only iOS and Android repositories run on a device")
			return
		}
		d.Platform = platform
		if err := dbSetSimDevice(globalCtx.AppDB(), repo.ID, d); err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	selected, err := dbGetSimDevice(globalCtx.AppDB(), repo.ID, platform)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, map[string]any{"platform": platform, "selected": selected})
}

// httpSimDevices returns Simulator's device list for the repository's platform.
func (a *App) httpSimDevices(w http.ResponseWriter, r *http.Request, repo *Repo) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET")
		return
	}
	platform := a.mobilePlatform(repo)
	if platform == "" {
		httpErr(w, http.StatusBadRequest, "only iOS and Android repositories run on a device")
		return
	}
	var out struct {
		Platforms []json.RawMessage `json:"platforms"`
	}
	if err := callSimulator(globalCtx, "sims_devices", map[string]any{"platform": platform, "_project_id": repo.ProjectID}, &out); err != nil {
		httpErr(w, http.StatusBadGateway, "could not list devices (needs Simulator 0.2.0 or later): "+err.Error())
		return
	}
	httpJSON(w, map[string]any{"platforms": out.Platforms})
}

// httpSimStream mints a new stream URL for the live run. The one sims_run
// returned expires after an hour, so a view opened later cannot use it.
func (a *App) httpSimStream(w http.ResponseWriter, r *http.Request, repo *Repo) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST")
		return
	}
	dr, err := dbGetDevRun(globalCtx.AppDB(), repo.ProjectID, repo.ID)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if dr == nil || dr.Runner != simulatorAppName || dr.Status != "live" || dr.SimID == "" {
		httpErr(w, http.StatusConflict, "no app is running on a device")
		return
	}
	var out struct {
		StreamURL string `json:"stream_url"`
	}
	if err := callSimulator(globalCtx, "sims_stream_url", map[string]any{"sim_id": dr.SimID, "_project_id": repo.ProjectID}, &out); err != nil {
		httpErr(w, http.StatusBadGateway, err.Error())
		return
	}
	httpJSON(w, map[string]any{"stream_url": out.StreamURL})
}

// callSimulator calls the bound Simulator app.
func callSimulator(ctx *sdk.AppCtx, tool string, input map[string]any, out any) error {
	if ctx.PlatformAPI() == nil {
		return errors.New("platform API unavailable; cannot reach the Simulator app")
	}
	if ctx.IntegrationFor(simulatorAppName) == nil {
		return errors.New("the Simulator app isn't installed/bound — install it to run iOS/Android repos")
	}
	return ctx.PlatformAPI().CallAppResult(simulatorAppName, tool, input, out)
}

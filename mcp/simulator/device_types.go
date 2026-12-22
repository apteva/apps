package main

// Device families and the list of devices a host can run. The platform stays
// "ios" or "android" because it selects the backend. The family says what
// kind of device a row is, so a Watch is never treated as an iPhone.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	familyIPhone  = "iphone"
	familyIPad    = "ipad"
	familyWatch   = "watch"
	familyTV      = "tv"
	familyVision  = "vision"
	familyAndroid = "android"
)

// appleFamily holds the names Apple's tools use for one device family.
type appleFamily struct {
	RuntimeOS   string // SimRuntime identifier segment, e.g. "watchOS-27-3"
	Destination string // xcodebuild -destination platform
	SDK         string // build products directory suffix
	SchemeHint  string // preferred when a project has several schemes
}

var appleFamilies = map[string]appleFamily{
	familyIPhone: {"iOS", "iOS Simulator", "iphonesimulator", ""},
	familyIPad:   {"iOS", "iOS Simulator", "iphonesimulator", ""},
	familyWatch:  {"watchOS", "watchOS Simulator", "watchsimulator", "watch"},
	familyTV:     {"tvOS", "tvOS Simulator", "appletvsimulator", "tv"},
	familyVision: {"xrOS", "visionOS Simulator", "xrsimulator", "vision"},
}

// appleFamilyFor uses iOS rules for an unknown family.
func appleFamilyFor(family string) appleFamily {
	if spec, ok := appleFamilies[family]; ok {
		return spec
	}
	return appleFamilies[familyIPhone]
}

// deviceFamily derives the family from identifiers already stored on every
// row, so devices created by earlier versions are classified correctly too.
func deviceFamily(platform, deviceType, runtimeID string) string {
	if platform == "android" {
		return familyAndroid
	}
	switch runtimeOS(runtimeID) {
	case "watchOS":
		return familyWatch
	case "tvOS":
		return familyTV
	case "xrOS":
		return familyVision
	}
	name := strings.ToLower(strings.NewReplacer("-", " ", "_", " ").Replace(
		strings.TrimPrefix(deviceType, iosDeviceTypePrefix)))
	switch {
	case strings.Contains(name, "watch"):
		return familyWatch
	case strings.Contains(name, "apple tv"):
		return familyTV
	case strings.Contains(name, "vision"):
		return familyVision
	case strings.Contains(name, "ipad"):
		return familyIPad
	}
	return familyIPhone
}

// runtimeOS returns "iOS", "watchOS", … from a short or full runtime id.
func runtimeOS(id string) string {
	id = strings.TrimPrefix(strings.TrimSpace(id), iosRuntimePrefix)
	name, _, _ := strings.Cut(id, "-")
	return name
}

func (s Sim) Family() string { return deviceFamily(s.Platform, s.DeviceType, s.Runtime) }

func (s Sim) MarshalJSON() ([]byte, error) {
	type plain Sim
	return json.Marshal(struct {
		plain
		Family string `json:"family"`
	}{plain(s), s.Family()})
}

// compareVersions orders dotted versions numerically (27.10 > 27.9).
func compareVersions(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// bootDefaults fills blank fields from the install settings. The configured
// iOS runtime applies only to devices that run that operating system.
func bootDefaults(ctx *sdk.AppCtx, platform, image, deviceType string) (string, string) {
	if platform == "android" {
		return valueOrConfigDefault(ctx, image, "android_image"),
			valueOrConfigDefault(ctx, deviceType, "android_device_type")
	}
	deviceType = valueOrConfigDefault(ctx, deviceType, "ios_device_type")
	if image = strings.TrimSpace(image); image == "" {
		configured := configOrDefault(ctx, "ios_runtime")
		if runtimeOS(configured) == appleFamilyFor(deviceFamily(platform, deviceType, "")).RuntimeOS {
			image = configured
		}
	}
	return image, deviceType
}

// ─── Run target ─────────────────────────────────────────────────────

// deviceTarget is the device a caller chose for a build or run. Its zero
// value means "reuse a suitable running device, or boot the default".
type deviceTarget struct {
	Sim        *Sim
	DeviceType string
	Image      string
}

// resolveTarget reads sim_id / device_type / image and returns the host the
// operation runs on. A known sim brings its own host.
func (a *App) resolveTarget(ctx *sdk.AppCtx, args map[string]any, framework string) (deviceTarget, int64, error) {
	hostID := resolvedHostID(ctx, args, framework)
	target := deviceTarget{DeviceType: strArg(args, "device_type"), Image: strArg(args, "image")}
	simID := strArg(args, "sim_id")
	if simID == "" {
		return target, hostID, nil
	}
	if target.DeviceType != "" || target.Image != "" {
		return target, 0, errors.New("pass sim_id, or device_type with an optional image, not both")
	}
	sim, err := dbGetProjectSim(ctx, args, simID)
	if err != nil {
		return target, 0, err
	}
	if sim == nil {
		return target, 0, fmt.Errorf("sim %q not known to this project", simID)
	}
	if sim.Platform != framework {
		return target, 0, fmt.Errorf("sim %q runs %s, not %s", simID, sim.Platform, framework)
	}
	if _, explicit := args["host_id"]; explicit && hostID != sim.InstanceID {
		return target, 0, fmt.Errorf("sim %q is on host %d, not host %d", simID, sim.InstanceID, hostID)
	}
	target.Sim = sim
	return target, sim.InstanceID, nil
}

// bootTarget returns the chosen device booted.
func (a *App) bootTarget(ctx *sdk.AppCtx, framework string, hostID int64, target deviceTarget) (*Sim, error) {
	if sim := target.Sim; sim != nil {
		if refreshed := a.refreshSimStatus(sim); refreshed.Status == "booted" &&
			(refreshed.IsRemote() || a.sup.probeAlive(*refreshed)) {
			return refreshed, nil
		}
		return a.bootOnHost(ctx, framework, sim.Runtime, sim.DeviceType, hostID)
	}
	if target.DeviceType == "" && target.Image == "" {
		return a.ensureBootedSimOnHost(ctx, framework, hostID)
	}
	image, deviceType := bootDefaults(ctx, framework, target.Image, target.DeviceType)
	return a.bootOnHost(ctx, framework, image, deviceType, hostID)
}

// reusableForDefault reports whether a running device can stand in for the
// default one. iPhone and iPad share builds; other families never mix.
func reusableForDefault(ctx *sdk.AppCtx, sim *Sim) bool {
	if sim.Platform == "android" {
		return true
	}
	want := deviceFamily("ios", configOrDefault(ctx, "ios_device_type"), "")
	return appleFamilyFor(sim.Family()).RuntimeOS == appleFamilyFor(want).RuntimeOS
}

// ─── Catalog ────────────────────────────────────────────────────────

type catalogRuntime struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

type catalogDevice struct {
	Family     string           `json:"family"`
	DeviceType string           `json:"device_type"`
	Name       string           `json:"name"`
	Runtimes   []catalogRuntime `json:"runtimes"` // newest first
}

type deviceCatalog struct {
	Platform string          `json:"platform"`
	HostID   int64           `json:"host_id"`
	Devices  []catalogDevice `json:"devices"`
	// MissingFamilies have no system installed on the host.
	MissingFamilies []string `json:"missing_families,omitempty"`
	Error           string   `json:"error,omitempty"`
}

func localCatalog(ctx context.Context, platform string) (deviceCatalog, error) {
	switch platform {
	case "ios":
		return appleCatalog(ctx)
	case "android":
		return androidCatalog(ctx)
	}
	return deviceCatalog{}, errBadPlatform
}

func appleCatalog(ctx context.Context) (deviceCatalog, error) {
	out := deviceCatalog{Platform: "ios", Devices: []catalogDevice{}}
	runtimes, err := listIOSRuntimes(ctx)
	if err != nil {
		return out, err
	}
	index := map[string]int{}
	present := map[string]bool{}
	for _, r := range runtimes {
		for _, d := range r.SupportedDeviceTypes {
			short := strings.TrimPrefix(d.Identifier, iosDeviceTypePrefix)
			i, ok := index[short]
			if !ok {
				i = len(out.Devices)
				index[short] = i
				family := deviceFamily("ios", short, r.Identifier)
				present[family] = true
				out.Devices = append(out.Devices, catalogDevice{Family: family, DeviceType: short, Name: d.Name})
			}
			out.Devices[i].Runtimes = append(out.Devices[i].Runtimes, catalogRuntime{
				ID: strings.TrimPrefix(r.Identifier, iosRuntimePrefix), Name: r.Name, Version: r.Version,
			})
		}
	}
	for _, family := range []string{familyIPhone, familyIPad, familyWatch, familyTV, familyVision} {
		if !present[family] {
			out.MissingFamilies = append(out.MissingFamilies, family)
		}
	}
	return out, nil
}

func androidCatalog(ctx context.Context) (deviceCatalog, error) {
	out := deviceCatalog{Platform: "android", Devices: []catalogDevice{}}
	images := installedAndroidImages()
	if len(images) == 0 {
		out.MissingFamilies = []string{familyAndroid}
		return out, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	body, err := exec.CommandContext(cctx, "avdmanager", "list", "device", "-c").Output()
	if err != nil {
		return out, fmt.Errorf("avdmanager list device: %w", err)
	}
	for _, line := range strings.Split(string(body), "\n") {
		id := strings.TrimSpace(line)
		// Older command-line tools print loader progress on stdout.
		if id == "" || strings.HasPrefix(id, "[") || strings.Contains(id, "...") {
			continue
		}
		out.Devices = append(out.Devices, catalogDevice{
			Family: familyAndroid, DeviceType: id, Name: strings.ReplaceAll(id, "_", " "), Runtimes: images,
		})
	}
	return out, nil
}

// installedAndroidImages scans the SDK for system images this CPU can run.
func installedAndroidImages() []catalogRuntime {
	root := os.Getenv("ANDROID_HOME")
	if root == "" {
		root = os.Getenv("ANDROID_SDK_ROOT")
	}
	if root == "" {
		// <sdk>/cmdline-tools/<version>/bin/avdmanager
		if bin, err := exec.LookPath("avdmanager"); err == nil {
			if resolved, err := filepath.EvalSymlinks(bin); err == nil {
				bin = resolved
			}
			root = filepath.Join(filepath.Dir(bin), "..", "..", "..")
		}
	}
	abi := "x86_64"
	if runtime.GOARCH == "arm64" {
		abi = "arm64-v8a"
	}
	dirs, _ := filepath.Glob(filepath.Join(root, "system-images", "android-*", "*", abi))
	images := make([]catalogRuntime, 0, len(dirs))
	for _, dir := range dirs {
		tag := filepath.Base(filepath.Dir(dir))
		api := filepath.Base(filepath.Dir(filepath.Dir(dir)))
		version := strings.TrimPrefix(api, "android-")
		images = append(images, catalogRuntime{
			ID:      strings.Join([]string{"system-images", api, tag, abi}, ";"),
			Name:    "Android API " + version + " (" + strings.ReplaceAll(tag, "_", " ") + ")",
			Version: version,
		})
	}
	sort.SliceStable(images, func(i, j int) bool {
		return compareVersions(images[i].Version, images[j].Version) > 0
	})
	return images
}

func (a *App) catalogForHost(ctx *sdk.AppCtx, platform string, hostID int64) (deviceCatalog, error) {
	if err := a.capabilityCheckForHost(ctx, platform, hostID, false, false); err != nil {
		return deviceCatalog{}, err
	}
	if hostID == 0 {
		return localCatalog(context.Background(), platform)
	}
	client, err := a.ensureRemoteWorker(ctx, hostID, platform)
	if err != nil {
		return deviceCatalog{}, err
	}
	reqCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var out deviceCatalog
	err = client.getJSON(reqCtx, "/v1/device-types?platform="+url.QueryEscape(platform), &out)
	out.HostID = hostID
	return out, err
}

// catalogs reports each platform separately so an unavailable Android host
// doesn't hide the Apple devices.
func (a *App) catalogs(ctx *sdk.AppCtx, args map[string]any) ([]deviceCatalog, error) {
	platforms := []string{"ios", "android"}
	if only := strArg(args, "platform"); only != "" {
		if only != "ios" && only != "android" {
			return nil, errBadPlatform
		}
		platforms = []string{only}
	}
	out := make([]deviceCatalog, 0, len(platforms))
	for _, platform := range platforms {
		hostID := resolvedHostID(ctx, args, platform)
		catalog, err := a.catalogForHost(ctx, platform, hostID)
		if err != nil {
			catalog = deviceCatalog{Error: err.Error()}
		}
		catalog.Platform, catalog.HostID = platform, hostID
		if catalog.Devices == nil {
			catalog.Devices = []catalogDevice{}
		}
		out = append(out, catalog)
	}
	return out, nil
}

func (a *App) toolSimsDevices() sdk.Tool {
	return sdk.Tool{
		Name:        "sims_devices",
		Description: "List the device models a host can run (iPhone, iPad, Watch, TV, Vision, Android) with their installed system versions. Pass a returned device_type, and optionally a runtime id as image, to sims_boot, sims_build or sims_run.",
		InputSchema: schemaObject(map[string]any{
			"platform": map[string]any{"type": "string", "enum": []string{"android", "ios"}, "description": "Optional. ios covers every Apple device. Empty lists both."},
			"host_id":  map[string]any{"type": "integer", "description": "Optional Instances host override. 0 runs locally."},
		}, nil),
		Handler: func(ctx *sdk.AppCtx, args map[string]any) (any, error) {
			catalogs, err := a.catalogs(ctx, args)
			if err != nil {
				return nil, err
			}
			return map[string]any{"platforms": catalogs}, nil
		},
	}
}

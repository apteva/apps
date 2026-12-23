package main

// iOS Simulator device discovery + creation, via `xcrun simctl`. The
// host-managed Simulator service owns the device lifecycle — we don't
// spawn child processes the way the android emulator path does. Each
// device is identified by its UDID (a UUID-shaped string simctl mints
// on create); that UDID becomes the sim_id for ios sims rows.
//
// `simctl list devices --json` is the source of truth for what's
// available; `simctl list runtimes --json` enumerates installed iOS
// runtimes; `simctl list devicetypes --json` enumerates device-type
// identifiers. The relevant identifier shapes:
//
//   runtime    "com.apple.CoreSimulator.SimRuntime.iOS-17-5"
//   devicetype "com.apple.CoreSimulator.SimDeviceType.iPhone-15-Pro"
//
// Config + tool args accept the trailing segment ("iOS-17-5",
// "iPhone-15-Pro") and we prefix the canonical bundle id ourselves.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"
)

const (
	iosRuntimePrefix    = "com.apple.CoreSimulator.SimRuntime."
	iosDeviceTypePrefix = "com.apple.CoreSimulator.SimDeviceType."
)

// simctlDevice mirrors the relevant fields of an entry in
// `simctl list devices --json`. Other fields (logPath, dataPath, …)
// are present but uninteresting at this layer.
type simctlDevice struct {
	UDID    string `json:"udid"`
	Name    string `json:"name"`
	State   string `json:"state"`     // "Booted" | "Shutdown" | …
	Runtime string `json:"-"`         // populated from the map key, see listIOSDevices
	DeviceType string `json:"deviceTypeIdentifier,omitempty"`
}

type simctlRuntime struct {
	Identifier string `json:"identifier"`
	Name       string `json:"name"`
	Version    string `json:"version"`
	IsAvailable bool  `json:"isAvailable"`
	SupportedDeviceTypes []simctlDeviceType `json:"supportedDeviceTypes"`
}

type simctlDeviceType struct {
	Identifier string `json:"identifier"`
	Name       string `json:"name"`
}

// listIOSDevices flattens `simctl list devices --json`'s
// runtime-keyed map into a single slice with Runtime populated per
// entry. Skips unavailable runtimes — devices under those can't boot
// anyway and listing them confuses the picker.
func listIOSDevices(ctx context.Context) ([]simctlDevice, error) {
	out, err := runSimctlJSON(ctx, "list", "devices", "--json")
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Devices map[string][]simctlDevice `json:"devices"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil, fmt.Errorf("decode simctl devices: %w", err)
	}
	flat := []simctlDevice{}
	for runtime, devs := range parsed.Devices {
		// Runtime key is the full SimRuntime identifier. Strip the
		// prefix so callers see the readable short form.
		shortRuntime := strings.TrimPrefix(runtime, iosRuntimePrefix)
		for _, d := range devs {
			d.Runtime = shortRuntime
			flat = append(flat, d)
		}
	}
	sort.Slice(flat, func(i, j int) bool { return flat[i].Runtime < flat[j].Runtime })
	return flat, nil
}

// listIOSRuntimes returns installed runtimes of every Apple OS, highest
// version first. Callers must pick by OS: iOS and watchOS versions overlap.
func listIOSRuntimes(ctx context.Context) ([]simctlRuntime, error) {
	out, err := runSimctlJSON(ctx, "list", "runtimes", "--json")
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Runtimes []simctlRuntime `json:"runtimes"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil, fmt.Errorf("decode simctl runtimes: %w", err)
	}
	avail := parsed.Runtimes[:0]
	for _, r := range parsed.Runtimes {
		if r.IsAvailable {
			avail = append(avail, r)
		}
	}
	sort.SliceStable(avail, func(i, j int) bool {
		return compareVersions(avail[i].Version, avail[j].Version) > 0
	})
	return avail, nil
}

// supports reports whether the runtime can run the device type. Xcode
// versions that omit the supported list fall back to matching the OS.
func (r simctlRuntime) supports(deviceType string) bool {
	if len(r.SupportedDeviceTypes) == 0 {
		return runtimeOS(r.Identifier) == appleFamilyFor(deviceFamily("ios", deviceType, "")).RuntimeOS
	}
	for _, d := range r.SupportedDeviceTypes {
		if d.Identifier == deviceType {
			return true
		}
	}
	return false
}

// resolveIOSRuntime turns a caller's short-form runtime ("iOS-17-5") — or
// empty, meaning "newest installed one that runs this device" — into the
// full identifier simctl wants. deviceType is a full identifier.
func resolveIOSRuntime(ctx context.Context, short, deviceType string) (string, error) {
	short = strings.TrimSpace(short)
	runtimes, err := listIOSRuntimes(ctx)
	if err != nil {
		return "", err
	}
	device := strings.TrimPrefix(deviceType, iosDeviceTypePrefix)
	full := short
	if full != "" && !strings.HasPrefix(full, iosRuntimePrefix) {
		full = iosRuntimePrefix + short
	}
	names := []string{}
	for _, r := range runtimes {
		if !r.supports(deviceType) {
			if full != "" && r.Identifier == full {
				return "", fmt.Errorf("%s does not run on %s", strings.TrimPrefix(full, iosRuntimePrefix), device)
			}
			continue
		}
		if full == "" || r.Identifier == full {
			return r.Identifier, nil
		}
		names = append(names, strings.TrimPrefix(r.Identifier, iosRuntimePrefix))
	}
	if full == "" {
		return "", fmt.Errorf("no installed system runs %s; add one in Xcode → Settings → Components", device)
	}
	return "", fmt.Errorf("runtime %q not installed; available for %s: %s", short, device, strings.Join(names, ", "))
}

// resolveIOSDeviceType maps a short id ("iPhone-15-Pro") or display name
// ("iPhone 15 Pro") to the full SimDeviceType identifier.
func resolveIOSDeviceType(ctx context.Context, short string) (string, error) {
	short = strings.TrimSpace(short)
	if short == "" {
		return "", errors.New("ios device_type required")
	}
	out, err := runSimctlJSON(ctx, "list", "devicetypes", "--json")
	if err != nil {
		return "", err
	}
	var parsed struct {
		DeviceTypes []simctlDeviceType `json:"devicetypes"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return "", fmt.Errorf("decode simctl devicetypes: %w", err)
	}
	full := short
	if !strings.HasPrefix(full, iosDeviceTypePrefix) {
		full = iosDeviceTypePrefix + short
	}
	for _, d := range parsed.DeviceTypes {
		if d.Identifier == full {
			return d.Identifier, nil
		}
	}
	for _, d := range parsed.DeviceTypes {
		if strings.EqualFold(d.Name, short) {
			return d.Identifier, nil
		}
	}
	return "", fmt.Errorf("ios device_type %q unknown; call sims_devices to see the options", short)
}

// iosTarget is a concrete simulator: its UDID, full runtime identifier and
// short device type.
type iosTarget struct {
	UDID       string
	Runtime    string
	DeviceType string
}

// ensureIOSDevice finds a device matching (device_type, runtime) on
// this host, or creates one.
//
// Naming rule: simulator devices created by us are named
// "apteva-<device>-<runtime>" so listIOSDevices can identify and
// reuse them on the next boot. Existing devices with that same name
// match-and-reuse before we create another.
func ensureIOSDevice(ctx context.Context, deviceType, runtime string) (iosTarget, error) {
	fullDeviceType, err := resolveIOSDeviceType(ctx, deviceType)
	if err != nil {
		return iosTarget{}, err
	}
	fullRuntime, err := resolveIOSRuntime(ctx, runtime, fullDeviceType)
	if err != nil {
		return iosTarget{}, err
	}
	// Name from the canonical id so a display name reuses the same device.
	target := iosTarget{Runtime: fullRuntime, DeviceType: strings.TrimPrefix(fullDeviceType, iosDeviceTypePrefix)}
	desiredName := "apteva-" + slugForAVD(target.DeviceType) + "-" + slugForAVD(strings.TrimPrefix(fullRuntime, iosRuntimePrefix))

	devices, err := listIOSDevices(ctx)
	if err != nil {
		return iosTarget{}, err
	}
	for _, d := range devices {
		if d.Name == desiredName && strings.HasSuffix(fullRuntime, d.Runtime) && d.DeviceType == fullDeviceType {
			target.UDID = d.UDID
			return target, nil
		}
	}

	// Need to create. `simctl create <name> <devicetype> <runtime>`
	// prints the new UDID on stdout.
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "xcrun", "simctl", "create", desiredName, fullDeviceType, fullRuntime).CombinedOutput()
	if err != nil {
		return iosTarget{}, fmt.Errorf("simctl create: %w (output: %s)", err, strings.TrimSpace(string(out)))
	}
	target.UDID = strings.TrimSpace(string(out))
	if target.UDID == "" {
		return iosTarget{}, errors.New("simctl create returned empty UDID")
	}
	return target, nil
}

// runSimctlJSON runs an `xcrun simctl ...` invocation expected to
// produce JSON on stdout, with a 10s timeout. Used by every list
// helper above.
func runSimctlJSON(ctx context.Context, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	full := append([]string{"simctl"}, args...)
	cmd := exec.CommandContext(cctx, "xcrun", full...)
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("xcrun simctl %s: %w (stderr: %s)",
				strings.Join(args, " "), err, strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("xcrun simctl %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

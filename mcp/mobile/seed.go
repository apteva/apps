package main

import (
	"context"
	"database/sql"
	_ "embed"
	"os"
	"strings"
)

const fixturePackage = "ai.apteva.cleanupfixture"

//go:embed android-helper/fixture/fixture.apk
var fixtureAPK []byte

// The fixture has no code, permissions or launcher. Never replace an existing package.
func (d *drivers) installFixture(ctx context.Context, serial string) error {
	f, err := os.CreateTemp("", "mobile-test-*.apk")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(fixtureAPK)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	out, err := d.adb(ctx, serial, "install", f.Name())
	if err != nil || !strings.Contains(string(out), "Success") {
		return problem("device_unavailable", "fixture installation failed")
	}
	return nil
}

// Check each item against a fresh, recognizable inventory. A failed command
// must never count as evidence that an item disappeared.
func (d *drivers) seedState(ctx context.Context, serial, seed, kind string) string {
	switch kind {
	case "app":
		out, err := d.shell(ctx, serial, "pm", "list", "packages", "-3", "--user", "0")
		if err != nil {
			return "unknown"
		}
		helper := false
		for _, p := range strings.Fields(string(out)) {
			if p == "package:"+fixturePackage {
				return "present"
			}
			if p == "package:"+ownerPackage {
				helper = true
			}
		}
		if helper {
			return "absent"
		}
	case "file":
		out, err := d.shell(ctx, serial, "ls", "-1a", "/sdcard/Download")
		if err != nil {
			return "unknown"
		}
		for _, line := range strings.Split(string(out), "\n") {
			if line == seed+".txt" {
				return "present"
			}
		}
		return "absent"
	case "wifi":
		out, err := d.shell(ctx, serial, "cmd", "wifi", "list-networks")
		if err != nil {
			return "unknown"
		}
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(line, seed) {
				return "present"
			}
		}
		if strings.Contains(string(out), "SSID") || strings.Contains(string(out), "No networks") {
			return "absent"
		}
	case "pin":
		lock, err := d.readLock(ctx, serial)
		if err == nil && lock.Keyguard == "secure" {
			return "present"
		}
		if err == nil && (lock.Keyguard == "none" || lock.Keyguard == "swipe") {
			return "absent"
		}
	}
	return "unknown"
}

var seedKinds = []string{"app", "file", "wifi", "pin"}

func (a androidLifecycle) seed(ctx context.Context, s Session) (any, error) {
	d, serial := a.drivers, s.Device.UDID
	b, others, err := a.sharedBaseline(s)
	if err != nil {
		return nil, err
	}
	if !b.Managed || others != 0 || slicesContains(b.Apps, fixturePackage) {
		return nil, problem("setup_required", "capture a dedicated managed baseline without test data")
	}
	if !d.userUnlocked(ctx, serial) {
		return nil, problem("device_locked", "unlock the test phone first")
	}
	now, err := d.captureBaseline(ctx, serial)
	if err != nil {
		return nil, err
	}
	if err = d.managedCheck(ctx, serial, now); err != nil {
		return nil, err
	}
	if slicesContains(now.Apps, fixturePackage) {
		return nil, problem("setup_required", "test package already present")
	}
	seed := id("mobile_")[:23]
	if _, err = a.db.Exec("INSERT INTO mobile_test_seeds(device_id,seed_id) VALUES(?,?)", s.DeviceID, seed); err != nil {
		return nil, problem("setup_required", "cannot start another seed before verification")
	}
	if _, err = a.db.Exec("DELETE FROM mobile_reset_checks WHERE device_id=?", s.DeviceID); err != nil {
		return nil, err
	}
	added := []string{}
	failed := map[string]string{}
	for _, kind := range seedKinds {
		if ctx.Err() != nil {
			failed[kind] = "interrupted"
			continue
		}
		switch kind {
		case "app":
			err = d.installFixture(ctx, serial)
		case "file":
			// The identifier is runner-generated hexadecimal. Do not truncate existing files.
			_, err = d.adb(ctx, serial, "shell", "mkdir -p /sdcard/Download && set -C && echo mobile > /sdcard/Download/"+seed+".txt")
		case "wifi":
			err = d.ownerOp(ctx, serial, "seed_wifi", "ok", 0, seed)
		case "pin":
			err = d.ownerCall(ctx, serial, "seed_pin", "ok")
		}
		if err != nil {
			failed[kind] = errorCode(err)
			continue
		}
		if d.seedState(ctx, serial, seed, kind) != "present" {
			failed[kind] = "unconfirmed"
			continue
		}
		added = append(added, kind)
	}
	if len(failed) == 0 {
		if _, err = a.db.Exec("UPDATE mobile_test_seeds SET complete=1 WHERE device_id=?", s.DeviceID); err != nil {
			return nil, err
		}
	}
	return map[string]any{"seed_id": seed, "added": added, "failed": failed, "complete": len(failed) == 0}, nil
}

func (a androidLifecycle) verifySeed(ctx context.Context, s Session, expected string, diff []map[string]any) (any, error) {
	report := map[string]any{"clean": len(diff) == 0, "differences": diff}
	var seed string
	var complete bool
	err := a.db.QueryRow("SELECT seed_id,complete FROM mobile_test_seeds WHERE device_id=?", s.DeviceID).Scan(&seed, &complete)
	if err == sql.ErrNoRows && expected == "" {
		return report, nil
	}
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	if seed == "" || expected != "" && expected != seed {
		return nil, problem("not_found", "no matching test seed")
	}
	if !operator(ctx) || !maintenanceID(s.ID) {
		return nil, problem("forbidden", "maintenance verification required")
	}
	checks := map[string]string{}
	for _, kind := range seedKinds {
		checks[kind] = a.drivers.seedState(ctx, s.Device.UDID, seed, kind)
		if checks[kind] != "absent" {
			diff = append(diff, map[string]any{"kind": "seed_unverified", "item": kind})
		}
	}
	clean := len(diff) == 0
	if clean {
		if _, err = a.db.Exec("DELETE FROM mobile_test_seeds WHERE device_id=? AND seed_id=?", s.DeviceID, seed); err != nil {
			return nil, err
		}
	}
	return map[string]any{"clean": clean, "differences": diff, "seed_id": seed, "seed_verified": clean && complete, "checks": checks}, nil
}

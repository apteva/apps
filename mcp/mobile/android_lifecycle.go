package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const ownerPackage = "ai.apteva.deviceowner"

func (a androidLifecycle) actions() []string {
	ops := []string{"system_apps", "baseline_capture", "baseline_get", "clean", "verify_clean", "wake", "reboot"}
	if len(ownerAPK) > 0 {
		ops = append(ops, "prepare", "release", "test_seed", "drill")
	}
	return ops
}

func (d *drivers) verifyOwnerAPK(ctx context.Context, serial string) error {
	// Check the installed bytes before trusting a package name or a broadcast response.
	path, err := d.shell(ctx, serial, "pm", "path", ownerPackage)
	apk, ok := strings.CutPrefix(strings.TrimSpace(string(path)), "package:")
	if err != nil || !ok || !strings.HasPrefix(apk, "/data/app/") || strings.ContainsAny(apk, "\r\n") || len(ownerAPK) == 0 {
		return problem("setup_required", "managed helper missing or unavailable")
	}
	hash, err := d.shell(ctx, serial, "sha256sum", apk)
	if err != nil || !strings.HasPrefix(string(hash), fmt.Sprintf("%x ", sha256.Sum256(ownerAPK))) {
		return problem("setup_required", "managed helper version or signature changed")
	}
	return nil
}

func (d *drivers) ownerCall(ctx context.Context, serial, op, want string) error {
	return d.ownerOp(ctx, serial, op, want, 0, "")
}
func (d *drivers) ownerOp(ctx context.Context, serial, op, want string, seconds int, seed string) error {
	if err := d.verifyOwnerAPK(ctx, serial); err != nil {
		return err
	}
	cmd := []string{"am", "broadcast", "--user", "0", "-n", ownerPackage + "/.Control", "--es", "op", op}
	if seconds > 0 {
		cmd = append(cmd, "--ei", "seconds", strconv.Itoa(seconds))
	}
	if seed != "" {
		cmd = append(cmd, "--es", "seed", seed)
	}
	out, err := d.shell(ctx, serial, cmd...)
	if err == nil && strings.Contains(string(out), `data="mobile_v1_locked"`) {
		return problem("device_locked", "management operation requires an unlocked device or a successful credential reset")
	}
	if err != nil || !strings.Contains(string(out), `data="mobile_v1_`+want+`"`) {
		return problem("device_unavailable", "management check failed: "+op)
	}
	return nil
}

var accountCountRE = regexp.MustCompile(`(?m)^[ \t]*Accounts:[ \t]*(\d+)[ \t\r]*$`)

func accountCount(out string) (int, error) {
	matches := accountCountRE.FindAllStringSubmatch(out, -1)
	if len(matches) == 1 {
		n, err := strconv.Atoi(matches[0][1])
		if err == nil && n == len(accountRe.FindAllString(out, -1)) {
			return n, nil
		}
	}
	return 0, problem("device_unavailable", "incomplete account inventory")
}
func (d *drivers) primaryUser(ctx context.Context, serial string) error {
	users, err := d.shell(ctx, serial, "pm", "list", "users")
	if err != nil || strings.Count(string(users), "UserInfo{") != 1 || !strings.Contains(string(users), "UserInfo{0:") {
		return problem("unsupported", "management needs exactly one primary user")
	}
	return nil
}

func (d *drivers) inventory(ctx context.Context, serial string) (int, error) {
	if err := d.primaryUser(ctx, serial); err != nil {
		return 0, err
	}
	out, err := d.shell(ctx, serial, "dumpsys", "account")
	if err != nil {
		return 0, problem("device_unavailable", "cannot verify accounts")
	}
	return accountCount(string(out))
}

func (a androidLifecycle) enroll(ctx context.Context, s Session, args map[string]any, m management) (any, error) {
	d, serial := a.drivers, s.Device.UDID
	var others int
	if err := a.db.QueryRow("SELECT count(*) FROM mobile_baselines WHERE device_id=? AND project_id<>?", s.DeviceID, s.ProjectID).Scan(&others); err != nil {
		return nil, err
	}
	if others != 0 {
		return nil, problem("forbidden", "cannot manage another project's baseline")
	}
	if str(args, "action") == "release" {
		if m.state == "" {
			return nil, problem("not_found", "device is not managed")
		}
		if err := d.ownerCall(ctx, serial, "release", "released"); err != nil {
			return nil, err
		}
		out, err := d.adb(ctx, serial, "uninstall", ownerPackage)
		if err != nil || strings.TrimSpace(string(out)) != "Success" {
			return nil, problem("setup_required", "management release incomplete; inspect the device")
		}
		tx, err := a.db.Begin()
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		if _, err = tx.Exec("DELETE FROM mobile_baselines WHERE device_id=?", s.DeviceID); err != nil {
			return nil, err
		}
		if _, err = tx.Exec("DELETE FROM mobile_management WHERE device_id=?", s.DeviceID); err != nil {
			return nil, err
		}
		return map[string]any{"released": true, "note": "Verify remaining device policies manually."}, tx.Commit()
	}
	n, err := d.inventory(ctx, serial)
	if err != nil {
		return nil, err
	}
	st, err := d.readLock(ctx, serial)
	if err != nil || n != 0 || st.Keyguard == "" || st.Keyguard == "secure" {
		return nil, problem("setup_required", "prepare requires an account-free device without a credential")
	}
	required := m.required
	if raw, ok := args["clear_data"]; ok {
		apps, ok := raw.([]any)
		if !ok || len(apps) > 50 {
			return nil, problem("invalid_argument", "invalid clear_data")
		}
		required = nil
		for _, v := range apps {
			p, _ := v.(string)
			if p == ownerPackage || !slicesContains(d.cfg.CleanSystemApps, p) {
				return nil, problem("invalid_argument", "required system apps must be in clean_system_apps")
			}
			required = append(required, p)
		}
	}
	// Persist the intent before changing the phone. Interrupted preparation must never
	// silently downgrade a device to legacy cleanup.
	if _, err = a.db.Exec(`INSERT INTO mobile_management VALUES(?,?,'pending',?) ON CONFLICT(device_id) DO UPDATE SET state='pending',required_apps=excluded.required_apps`, s.DeviceID, s.ProjectID, jsonText(required)); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp("", "mobile-owner-*.apk")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(ownerAPK)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return nil, problem("infrastructure_error", "could not stage helper")
	}
	out, err := d.adb(ctx, serial, "install", "-r", f.Name())
	if err != nil || !strings.Contains(string(out), "Success") {
		return nil, problem("setup_required", "helper install failed")
	}
	// Do not grant privileges until the installed APK matches this release.
	if err = d.verifyOwnerAPK(ctx, serial); err != nil {
		return nil, err
	}
	// On updates set-device-owner may reject an already owned phone. The signed
	// helper independently checks device ownership and active policy below.
	_, _ = d.shell(ctx, serial, "dpm", "set-device-owner", ownerPackage+"/.Admin")
	if err = d.ownerCall(ctx, serial, "prepare", "ready"); err != nil {
		return nil, err
	}
	if _, err = a.db.Exec("DELETE FROM mobile_baselines WHERE device_id=?", s.DeviceID); err != nil {
		return nil, err
	}
	_, err = a.db.Exec("UPDATE mobile_management SET state='prepared' WHERE device_id=?", s.DeviceID)
	return map[string]any{"prepared": true, "baseline_required": true}, err
}

func (a androidLifecycle) reboot(ctx context.Context, s Session, managed bool) (any, error) {
	d, serial := a.drivers, s.Device.UDID
	read := func(args ...string) string {
		out, err := d.shell(ctx, serial, args...)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	boot := func() string { return read("cat", "/proc/sys/kernel/random/boot_id") }
	old := boot()
	if len(old) != 36 {
		return nil, problem("device_unavailable", "cannot verify boot identity")
	}
	transport, lastDrop := a.health.connection(serial)
	finish, err := a.ops.beginReboot(s.ID)
	if err != nil {
		return nil, err
	}
	defer finish()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if _, err := d.adb(ctx, serial, "reboot"); err != nil {
		return nil, problem("device_unavailable", "reboot failed")
	}

	reason := "did not reconnect after reboot"
	for {
		if err := sleepCtx(ctx, 2*time.Second); err != nil {
			if ctx.Err() == context.Canceled {
				return nil, ctx.Err()
			}
			return nil, problem("device_unavailable", reason)
		}
		if s.ExpiresAt <= time.Now().Unix() {
			return nil, problem("session_expired", "session expired during reboot")
		}
		if b := boot(); len(b) != 36 || b == old {
			reason = "did not reconnect after reboot"
			continue
		}
		reason = "device reconnected but did not become ready after reboot"
		// A secure credential may prevent the user from reaching RUNNING_UNLOCKED.
		// Inspect it before waiting for that state, including during direct boot.
		if !d.userUnlocked(ctx, serial) {
			if lock, err := d.readLock(ctx, serial); err == nil && lock.Keyguard == "secure" {
				return nil, problem("device_locked", "device requires a PIN, pattern or password after reboot")
			}
			continue
		}
		if read("getprop", "sys.boot_completed") != "1" {
			continue
		}
		if _, err := d.wake(ctx, serial); err != nil {
			if errorCode(err) == "device_locked" {
				// A slow, nonsecure lock screen can also time out in wake.
				if lock, probeErr := d.readLock(ctx, serial); probeErr == nil && lock.Keyguard == "secure" {
					return nil, err
				}
			}
			continue
		}
		if managed && d.ownerCall(ctx, serial, "status", "ready") != nil {
			reason = "management helper did not become ready after reboot"
			continue
		}
		if d.cfg.PresenceInterval > 0 {
			listing := a.health.refresh(ctx)[serial]
			_, drop := a.health.connection(serial)
			// A stale pre-reboot transport can still be listed briefly. Wait
			// for a changed ID or an observed disconnect when IDs are available.
			if listing.state != "device" || (transport != "" && listing.transport == transport && lastDrop == drop) {
				reason = "did not reconnect after reboot"
				continue
			}
		}
		current, err := a.session(s.ProjectID, s.ID)
		if err != nil {
			return nil, err
		}
		if current.Status == "paused" {
			continue
		}
		if current.Status != "active" || a.ops.isStopping(s.ID) {
			return nil, problem("session_stopped", "session ended during reboot")
		}
		if current.ExpiresAt <= time.Now().Unix() {
			return nil, problem("session_expired", "session expired during reboot")
		}
		if ctx.Err() != nil {
			continue
		}
		return map[string]any{"ready": true, "session_id": s.ID}, nil
	}
}

func (d *drivers) userUnlocked(ctx context.Context, serial string) bool {
	state, err := d.shell(ctx, serial, "am", "get-started-user-state", "0")
	if err == nil && strings.TrimSpace(string(state)) == "RUNNING_UNLOCKED" {
		return true
	}
	out, err := d.shell(ctx, serial, "cmd", "user", "is-user-unlocked", "0")
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// Only management metadata is available reliably during Direct Boot. Never
// interpret inaccessible account or file stores as empty.
func (d *drivers) beginManagedClean(ctx context.Context, serial string) error {
	if err := d.ownerCall(ctx, serial, "status", "ready"); err != nil {
		return err
	}
	if err := d.primaryUser(ctx, serial); err != nil {
		return err
	}
	if err := d.ownerCall(ctx, serial, "clear_lock", "ok"); err != nil {
		return err
	}
	wait, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for !d.userUnlocked(wait, serial) {
		if err := sleepCtx(wait, 500*time.Millisecond); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return problem("device_locked", "could not confirm user unlock after clearing the screen lock")
		}
	}
	n, err := d.inventory(ctx, serial)
	if err != nil || n == 0 {
		return err
	}
	if err = d.ownerCall(ctx, serial, "remove_accounts", "ok"); err != nil {
		return err
	}
	n, err = d.inventory(ctx, serial)
	if err != nil {
		return err
	}
	if n != 0 {
		return problem("device_unavailable", "accounts remain after removal")
	}
	return nil
}

func (d *drivers) managedCheck(ctx context.Context, serial string, b Baseline) error {
	if err := d.ownerCall(ctx, serial, "status", "ready"); err != nil {
		return err
	}
	if !d.userUnlocked(ctx, serial) {
		return problem("device_locked", "cannot verify locked storage")
	}
	n, err := d.inventory(ctx, serial)
	if err != nil {
		return err
	}
	for _, key := range baselineSettings {
		if b.Settings[key] == "" {
			return problem("device_unavailable", "incomplete managed settings inventory")
		}
	}
	if b.Settings["global adb_enabled"] != "1" {
		return problem("device_unavailable", "managed USB debugging unavailable")
	}
	if !b.helperListed {
		return problem("device_unavailable", "incomplete managed package inventory")
	}
	if n != 0 || b.Users != 1 || b.PhoneTime <= 0 || b.Lock == "" || b.Lock == "secure" || len(b.Accounts) > 0 {
		return problem("device_unavailable", "managed baseline incomplete, locked or contains accounts")
	}
	return nil
}

// Capture effective browser and locale separately from settings-provider keys.
// Unresolvable defaults must not look like a verified match.
func (d *drivers) preferences(ctx context.Context, serial string, b *Baseline) error {
	out, err := d.shell(ctx, serial, "cmd", "package", "resolve-activity", "--brief", "--user", "0", "-a", "android.intent.action.VIEW", "-c", "android.intent.category.BROWSABLE", "-d", "https://example.invalid/")
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	pkg, _, ok := strings.Cut(lines[len(lines)-1], "/")
	if err != nil || !ok || !appIDPattern.MatchString(pkg) || pkg == "android" {
		return problem("device_unavailable", "set a default browser before verification")
	}
	b.Settings["default_browser"] = pkg
	out, err = d.shell(ctx, serial, "settings", "get", "system", "system_locales")
	lang := strings.TrimSpace(string(out))
	if err != nil || lang == "" || lang == "null" || len(lang) > 256 || strings.ContainsAny(lang, "\r\n") {
		return problem("device_unavailable", "cannot read system locales")
	}
	b.Settings["system system_locales"] = lang
	return d.ownerCall(ctx, serial, "check_locale", "ok")
}

func (d *drivers) restore(ctx context.Context, serial string, b, now Baseline) {
	// Only fixed keys. Never disable the management connection.
	for _, k := range append(append([]string{}, baselineSettings...), "system system_locales", "default_browser") {
		v, ok := b.Settings[k]
		if !ok || v == now.Settings[k] || v == "" {
			continue
		}
		switch k {
		case "global adb_enabled", "global development_settings_enabled":
			continue
		case "default_browser":
			if appIDPattern.MatchString(v) {
				_, _ = d.shell(ctx, serial, "cmd", "role", "add-role-holder", "--user", "0", "android.app.role.BROWSER", v)
			}
		case "secure default_input_method":
			if componentRe.MatchString(v) {
				_, _ = d.shell(ctx, serial, "ime", "set", v)
			}
		case "global wifi_on", "global bluetooth_on", "global airplane_mode_on":
			if v != "0" && v != "1" {
				continue
			}
			state := "disable"
			if v == "1" {
				state = "enable"
			}
			switch k {
			case "global wifi_on":
				_, _ = d.shell(ctx, serial, "svc", "wifi", state)
			case "global bluetooth_on":
				_, _ = d.shell(ctx, serial, "svc", "bluetooth", state)
			default:
				_, _ = d.shell(ctx, serial, "cmd", "connectivity", "airplane-mode", state)
			}
		default:
			ns, key, _ := strings.Cut(k, " ")
			if v == "null" {
				_, _ = d.shell(ctx, serial, "settings", "delete", ns, key)
			} else {
				_, _ = d.shell(ctx, serial, "settings", "put", ns, key, v)
			}
		}
	}
}

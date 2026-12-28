package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestLifecycleInventoryPrivacy(t *testing.T) {
	text := "Accounts: 1\n Account {name=person@example.org, type=com.google}\n"
	if n, err := accountCount(text); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	for _, bad := range []string{"", "permission denied", "Accounts: 1", "Accounts: 0\nAccounts: 0", text + " Account {name=another, type=example}"} {
		if _, err := accountCount(bad); err == nil {
			t.Fatal("unreadable inventory accepted")
		}
	}
	b := parseBaseline("@apps\npackage:" + ownerPackage + "\n@accounts\n" + text)
	if len(b.Apps) > 0 || len(b.Accounts) != 1 {
		t.Fatal("helper or inventory")
	}
	diff := jsonText(compareBaseline(Baseline{}, b))
	if strings.Contains(jsonText(b)+diff, "person@") || !strings.Contains(diff, "com.google") || publicBaseline(b).Accounts[0] != "com.google" {
		t.Fatal("account redaction")
	}
	legacy := Baseline{Accounts: []string{"com.google: person@example.org"}}
	normalizeAccounts(&legacy)
	if len(compareBaseline(legacy, b)) != 0 {
		t.Fatal("legacy fingerprints differ")
	}
}

func TestLifecycleProviderAndOwnership(t *testing.T) {
	e, _ := fixture(t)
	s := openFixture(t, e, "one")
	ctx := context.Background()
	other := s
	other.Device.Platform = "ios"
	if _, err := e.deviceTool(ctx, other, map[string]any{"action": "clean", "confirm": true}); errorCode(err) != "unsupported" {
		t.Fatal(err)
	}
	if _, err := e.db.Exec("INSERT INTO mobile_management VALUES(?,?,'pending','[]')", s.DeviceID, s.ProjectID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.deviceTool(ctx, s, map[string]any{"action": "verify_clean"}); errorCode(err) != "setup_required" {
		t.Fatal(err)
	}
	other = s
	other.ProjectID = "two"
	if _, err := e.managementFor(other); errorCode(err) != "forbidden" {
		t.Fatal(err)
	}
}

func TestManagedCleanupChecksBeforeRemoval(t *testing.T) {
	saved := ownerAPK
	ownerAPK = []byte("fixture")
	defer func() { ownerAPK = saved }()
	d := newDrivers(runnerConfig{})
	events := []string{}
	present := true
	d.command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		cmd := args[len(args)-1]
		switch {
		case strings.Contains(cmd, "'path'"):
			return []byte("package:/data/app/helper/base.apk"), nil
		case strings.Contains(cmd, "sha256sum"):
			return []byte(fmt.Sprintf("%x  base.apk", sha256.Sum256(ownerAPK))), nil
		case strings.Contains(cmd, "'users'"):
			return []byte("UserInfo{0:user:0}"), nil
		case strings.Contains(cmd, "get-started-user-state"):
			events = append(events, "unlocked")
			return []byte("RUNNING_UNLOCKED"), nil
		case strings.Contains(cmd, "'account'"):
			events = append(events, "inventory")
			if present {
				return []byte("Accounts: 1\n Account {name=test, type=com.google}"), nil
			}
			return []byte("Accounts: 0"), nil
		case strings.Contains(cmd, "'status'"):
			events = append(events, "status")
			return []byte(`data="mobile_v1_ready"`), nil
		case strings.Contains(cmd, "'clear_lock'"):
			events = append(events, "clear_lock")
		case strings.Contains(cmd, "'remove_accounts'"):
			events = append(events, "remove_accounts")
		default:
			t.Fatalf("unexpected command %s", cmd)
		}
		return []byte(`data="mobile_v1_ok"`), nil
	}
	if err := d.beginManagedClean(context.Background(), "phone"); err == nil {
		t.Fatal("helper's false success accepted")
	}
	if strings.Join(events, ",") != "status,clear_lock,unlocked,inventory,remove_accounts,inventory" {
		t.Fatal(events)
	}
	present = false
	if err := d.beginManagedClean(context.Background(), "phone"); err != nil {
		t.Fatal(err)
	}
	ownerAPK = nil
	if err := d.beginManagedClean(context.Background(), "phone"); err == nil {
		t.Fatal("missing helper accepted")
	}
}

func TestFailedDataClearIsNotClean(t *testing.T) {
	f := fakePhone{state: v2Phone}
	d := newDrivers(runnerConfig{})
	d.command = f.run
	out, err := d.cleanPhone(context.Background(), "phone", parseBaseline(v2Phone), map[string]any{"clear_data": []any{"com.example.shop"}})
	if err != nil || !strings.Contains(jsonText(out), "data_clear_failed") || out.(map[string]any)["clean"] != false {
		t.Fatal(out, err)
	}
}
func TestRebootWaitsForNewBoot(t *testing.T) {
	e, _ := fixture(t)
	s := openFixture(t, e, "p")
	e.drivers.command = func(context.Context, string, ...string) ([]byte, error) { return []byte(strings.Repeat("a", 36)), nil }
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond*10)
	defer cancel()
	if _, err := e.Execute(ctx, "p", "mobile_device", map[string]any{"session_id": s.ID, "action": "reboot"}); err == nil {
		t.Fatal("same boot accepted")
	}
}
func TestPolicyRefusesUnknownRequirements(t *testing.T) {
	m := management{state: "prepared"}
	for _, policy := range []any{true, map[string]any{"reset_strategy": "factory"}, map[string]any{"require_verification": false}, map[string]any{"unknown": true}} {
		if _, err := m.validatePolicy(map[string]any{"action": "clean", "policy": policy}); err == nil {
			t.Fatal(policy)
		}
	}
}

// Exercise the entire public workflow with a scripted transport. This is a
// protocol regression test, not evidence that a Google authenticator consents.
type preparedState struct {
	broken, settingsRestored bool
	cleared                  map[string]bool
	call                     func(string, bool) map[string]any
}

func preparedFixture(t *testing.T) (*engine, Session, *fakeBackend, *preparedState) {
	e, backend := fixture(t)
	s := openFixture(t, e, "p")
	e.drivers.cfg.CleanSystemApps = []string{"example.browser"}
	phone := strings.Replace(v2Phone, "@apps\n", "@apps\npackage:"+ownerPackage+"\n", 1)
	for _, key := range baselineSettings {
		if key != "global wifi_on" {
			phone = strings.Replace(phone, "@settings\n", "@settings\n"+key+"=1\n", 1)
		}
	}
	boot := false
	state := &preparedState{cleared: map[string]bool{}}
	// App data clearing changes the previously correct defaults.
	browser, language := "example.browser", "en-US"

	wentHome := false

	e.drivers.command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		cmd := args[len(args)-1]
		switch {
		case strings.Contains(cmd, "echo @time"):
			return []byte(phone + "@newfiles\n0\n"), nil
		case strings.Contains(cmd, "echo @lock"):
			return []byte("@lock\nCredentialType: NONE\ndisabled=false\nisKeyguardShowing=false\nmWakefulness=Awake\n"), nil
		case strings.Contains(cmd, "'pm' 'path'"):
			return []byte("package:/data/app/helper/base.apk"), nil
		case strings.Contains(cmd, "sha256sum"):
			if state.broken {
				return []byte("wrong helper"), nil
			}
			return []byte(fmt.Sprintf("%x  base.apk", sha256.Sum256(ownerAPK))), nil
		case strings.Contains(cmd, "'users'"):
			return []byte("UserInfo{0:user:0}"), nil
		case strings.Contains(cmd, "'account'"):
			return []byte("Accounts: 0"), nil
		case strings.Contains(cmd, "'broadcast'"):
			switch {
			case strings.Contains(cmd, "'release'"):
				return []byte(`data="mobile_v1_released"`), nil
			case strings.Contains(cmd, "'prepare'"), strings.Contains(cmd, "'status'"):
				return []byte(`data="mobile_v1_ready"`), nil
			default:
				return []byte(`data="mobile_v1_ok"`), nil
			}
		case strings.Contains(cmd, "'resolve-activity'"):
			return []byte(browser + "/.Main"), nil
		case strings.Contains(cmd, "'input' 'keyevent' '3'"):
			wentHome = true
		case strings.Contains(cmd, "'add-role-holder'"):
			if !wentHome || len(state.cleared) != 2 || !strings.HasSuffix(cmd, "'example.browser'") {
				t.Fatal("browser restored before cleanup or to wrong package", cmd)
			}
			browser = "example.browser"
		case strings.Contains(cmd, "'settings' 'put' 'system' 'system_locales'"):
			if !wentHome || !strings.HasSuffix(cmd, "'en-US'") {
				t.Fatal("locale restoration out of order", cmd)
			}
			language = "en-US"
			state.settingsRestored = true
		case strings.Contains(cmd, "'system_locales'"):
			return []byte(language), nil
		case strings.Contains(cmd, "'pm' 'clear'"):
			state.cleared[cmd] = true
			browser, language = "other.browser", "fr-FR"
		case strings.Contains(cmd, "boot_id"):
			if boot {
				return []byte(strings.Repeat("b", 36)), nil
			}
			return []byte(strings.Repeat("a", 36)), nil
		case cmd == "reboot":
			boot = true
		case strings.Contains(cmd, "sys.boot_completed"):
			return []byte("1"), nil
		case strings.Contains(cmd, "get-started-user-state"):
			return []byte("RUNNING_UNLOCKED"), nil
		}
		return []byte("Success"), nil
	}
	state.call = func(action string, fail bool) map[string]any {
		t.Helper()
		args := map[string]any{"action": action, "session_id": s.ID, "confirm": true}
		if action == "prepare" {
			args["clear_data"] = []any{"example.browser"}
		}
		v, err := e.Execute(context.Background(), "p", "mobile_device", args)
		if (err != nil) != fail {
			t.Fatalf("%s error %v expected failure %v", action, err, fail)
		}
		if err != nil {
			return nil
		}
		return v.(map[string]any)
	}
	state.call("prepare", false)
	state.call("baseline_capture", false)
	if state.call("verify_clean", false)["clean"] != false {
		t.Fatal("missing data-clear evidence accepted")
	}
	return e, s, backend, state
}
func TestPreparedLifecycle(t *testing.T) {
	_, s, _, state := preparedFixture(t)
	if out := state.call("clean", false); out["clean"] != true {
		t.Fatal(out)
	}
	if !state.settingsRestored || len(state.cleared) != 2 || !state.cleared["'pm' 'clear' 'example.browser'"] || !state.cleared["'pm' 'clear' 'com.example.shop'"] {
		t.Fatal(state.cleared)
	}
	if state.call("reboot", false)["session_id"] != s.ID {
		t.Fatal("lost lease")
	}
	if state.call("verify_clean", false)["clean"] != true {
		t.Fatal("not verified")
	}
	state.broken = true
	state.call("verify_clean", true)
	state.broken = false
	state.call("release", false)
	state.call("baseline_get", true)
}

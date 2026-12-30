package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestStandardBuildOwner(t *testing.T) {
	// Digest of the zipaligned APK verified with apksigner at release time.
	if fmt.Sprintf("%x", sha256.Sum256(ownerAPK)) != "0a0794af1bb7700a74e09e9df5f324cbc053c6776b8f045e1e84b0030e6f8c11" {
		t.Fatal("bundled signed APK changed")
	}
	e, _ := fixture(t)
	s := openFixture(t, e, "p")
	actions := e.lifecycle(s.Device).actions()
	for _, action := range []string{"prepare", "release"} {
		if !slicesContains(actions, action) {
			t.Fatal(action, "missing")
		}
		if _, err := e.deviceTool(context.Background(), s, map[string]any{"action": action}); errorCode(err) != "invalid_argument" {
			t.Fatal("confirmation not enforced", err)
		}
		restricted := withDeviceAccess(context.Background(), accessFromList([]string{s.DeviceID}))
		if _, err := e.deviceTool(restricted, s, map[string]any{"action": action, "confirm": true}); errorCode(err) != "forbidden" {
			t.Fatal("restricted access accepted", err)
		}
	}
}

func TestSystemAppsReadOnly(t *testing.T) {
	e, _ := fixture(t)
	s := openFixture(t, e, "project")
	e.drivers.cfg.CleanSystemApps = []string{"builtin.web"}
	e.drivers.command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		c := args[len(args)-1]
		switch {
		case c == "'pm' 'list' 'packages' '-s' '--user' '0'":
			return []byte("package:builtin.web\r\npackage:" + ownerPackage + "\npackage:builtin.keyboard\npackage:system.other\npackage:builtin.web\n"), nil
		case strings.HasPrefix(c, "'ime' 'list'"):
			return []byte("builtin.keyboard/.Service\nother.app/.Service"), nil
		case strings.HasPrefix(c, "'cmd' 'package' 'query-activities'"):
			switch {
			case strings.Contains(c, "BROWSABLE"):
				return []byte("builtin.web/.Browser\nbuiltin.web/.Other\nthird.party/.Browser"), nil
			case strings.Contains(c, "APP_CALENDAR"):
				return nil, fmt.Errorf("query unavailable")
			case strings.Contains(c, "image/*"):
				return []byte("builtin.web/.Viewer"), nil
			}
			return []byte("No activities found"), nil
		}
		return nil, fmt.Errorf("unexpected command %s", c)
	}
	server := httptest.NewServer(runnerHandler(e, testToken))
	defer server.Close()
	client, err := newRemote(server.URL, testToken)
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"session_id": s.ID, "action": "system_apps"}
	if _, err := client.Execute(context.Background(), "other", "mobile_device", args); err == nil {
		t.Fatal("cross-project session accepted")
	}
	if _, err = e.db.Exec("INSERT INTO mobile_management VALUES(?,?,'prepared',?)", s.DeviceID, s.ProjectID, `["builtin.web"]`); err != nil {
		t.Fatal(err)
	}
	want := systemInventory{Apps: []systemApp{
		{"builtin.keyboard", []string{"keyboard"}, false, false},
		{"builtin.web", []string{"browser", "gallery"}, true, true},
		{"system.other", []string{}, false, false},
	}, Unavailable: []string{"calendar"}}
	for _, api := range []Executor{e, client} {
		var got systemInventory
		if err := decodeMap(execute(t, api, "project", "mobile_device", args), &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("inventory %+v: %v", got, err)
		}
	}
	if !reflect.DeepEqual(e.drivers.cfg.CleanSystemApps, []string{"builtin.web"}) {
		t.Fatal("discovery changed policy")
	}
}

func TestSystemAppsBeforePreparation(t *testing.T) {
	e, _ := fixture(t)
	s := openFixture(t, e, "project")
	raw := "package:os.calendar"
	e.drivers.command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if strings.Contains(args[len(args)-1], "'pm' 'list'") {
			return []byte(raw), nil
		}
		return nil, fmt.Errorf("unavailable")
	}
	args := map[string]any{"action": "system_apps", "session_id": s.ID}
	inv := execute(t, e, "project", "mobile_device", args).(systemInventory)
	if len(inv.Apps) != 1 || inv.Apps[0].Allowed || len(inv.Unavailable) != len(androidRoleQueries) {
		t.Fatal(inv)
	}
	for _, raw = range []string{"", "permission denied", "package:bad id", "package:" + ownerPackage} {
		if _, err := e.deviceTool(context.Background(), s, args); errorCode(err) != "device_unavailable" {
			t.Fatal(raw, err)
		}
	}
	s.Device.Platform = "ios"
	if _, err := e.deviceTool(context.Background(), s, args); errorCode(err) != "unsupported" {
		t.Fatal(err)
	}
}

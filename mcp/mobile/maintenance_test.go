package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func privateContext() context.Context {
	return context.WithValue(context.Background(), maintenanceKey{}, true)
}
func maintenanceFixture(t *testing.T) (*engine, Session) {
	e, old, _, _ := preparedFixture(t)
	execute(t, e, "p", "mobile_session", map[string]any{"action": "close", "session_id": old.ID})
	cmd := e.drivers.command
	e.drivers.command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if args[0] == "devices" {
			return []byte("phone device transport_id:2\n"), nil
		}
		if args[len(args)-1] == healthScript {
			return []byte(samsungHealth), nil
		}
		return cmd(ctx, name, args...)
	}
	s, err := e.open(privateContext(), "p", map[string]any{"device_id": "android:phone"})
	if err != nil {
		t.Fatal(err)
	}
	return e, s
}

func TestMaintenanceBoundary(t *testing.T) {
	e, _ := fixture(t)
	normal := runnerHandler(e, testToken)
	local := privateHandler(normal)
	call := func(h http.Handler, tool string, args map[string]any) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/v1/call", strings.NewReader(jsonText(map[string]any{"protocol": protocol, "project_id": "p", "tool": tool, "args": args, "allowed_devices": []string{"*"}})))
		r.Header.Set("Authorization", "Bearer "+testToken)
		r.Header.Set("X-Mobile-Maintenance", "true")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	customer := openFixture(t, e, "p")
	denied := func(h http.Handler, sid string) {
		for _, action := range []string{"test_seed", "drill"} {
			args := map[string]any{"action": action, "kind": "disconnect", "seconds": 1, "session_id": sid, "caller_ref": "operator:root", "confirm": true}
			if w := call(h, "mobile_device", args); w.Code != 403 {
				t.Fatalf("%s: %d %s", action, w.Code, w.Body)
			}
			if _, err := (&App{executor: e}).call(context.Background(), "p", "mobile_device", args); errorCode(err) != "forbidden" {
				t.Fatal(err)
			}
		}
	}
	denied(normal, customer.ID)
	denied(local, customer.ID)
	if w := call(normal, "mobile_session", map[string]any{"action": "open", "maintenance": true}); w.Code != 403 {
		t.Fatal(w.Code)
	}
	execute(t, e, "p", "mobile_session", map[string]any{"action": "close", "session_id": customer.ID})
	w := call(local, "mobile_session", map[string]any{"action": "open", "device_id": "android:phone"})
	var out struct{ Session Session }
	if json.Unmarshal(w.Body.Bytes(), &out) != nil || !maintenanceID(out.Session.ID) {
		t.Fatal(w.Body)
	}
	denied(normal, out.Session.ID)
	if w = call(local, "mobile_device", map[string]any{"action": "test_seed", "session_id": out.Session.ID}); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w = call(local, "mobile_device", map[string]any{"action": "capabilities", "session_id": out.Session.ID}); !strings.Contains(w.Body.String(), "test_seed") {
		t.Fatal(w.Body)
	}
}

func TestSeedAndIndependentVerification(t *testing.T) {
	for _, partial := range []bool{false, true} {
		e, s := maintenanceFixture(t)
		original := e.drivers.command
		seed := ""
		present := false
		residual := false
		e.drivers.command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			cmd := args[len(args)-1]
			switch {
			case strings.Contains(cmd, "echo mobile >"):
				seed = strings.TrimSuffix(filepath.Base(cmd), ".txt")
			case strings.Contains(cmd, "'seed_pin'"):
				present = true
			case strings.Contains(cmd, "'clear_lock'"):
				present = false
			case strings.Contains(cmd, "'list' 'packages'"):
				apps := "package:" + ownerPackage + "\n"
				if seed == "" || present {
					apps += "package:" + fixturePackage + "\n"
				}
				return []byte(apps), nil
			case strings.Contains(cmd, "'ls' '-1a'"):
				if present || residual || !strings.HasPrefix(seed, "done") {
					return []byte(strings.TrimPrefix(seed, "done") + ".txt"), nil
				}
				return []byte(".\n.."), nil
			case strings.Contains(cmd, "'seed_wifi'") && partial:
				return []byte("failed"), nil
			case strings.Contains(cmd, "'list-networks'"):
				if present || !strings.HasPrefix(seed, "done") {
					return []byte("SSID\n1 " + seed + " WPA_PSK"), nil
				}
				return []byte("No networks"), nil
			case cmd == lockScript && present:
				return []byte("@lock\nCredentialType: PIN\n"), nil
			}
			return original(ctx, name, args...)
		}
		device := func(action string) map[string]any {
			t.Helper()
			v, err := e.Execute(privateContext(), "p", "mobile_device", map[string]any{"session_id": s.ID, "action": action, "confirm": true})
			if err != nil {
				t.Fatal(action, err)
			}
			return v.(map[string]any)
		}
		data := device("test_seed")
		if data["complete"] == partial || seed != data["seed_id"] {
			t.Fatal(data)
		}
		if _, err := e.Execute(privateContext(), "p", "mobile_device", map[string]any{"session_id": s.ID, "action": "baseline_capture"}); err == nil {
			t.Fatal("recaptured seeded baseline")
		}
		seed = "done" + seed
		if got := device("clean"); got["clean"] != true {
			t.Fatal(got)
		}
		residual = true
		if got := device("verify_clean"); got["clean"] != false {
			t.Fatal("missed residual file", got)
		}
		residual = false
		if got := device("verify_clean"); got["clean"] != true || got["seed_verified"] == partial {
			t.Fatal(got)
		}
	}
}

func TestSimulatedDisconnectAndDrillLimits(t *testing.T) {
	e, s := maintenanceFixture(t)
	e.drivers.cfg.PresenceInterval = time.Second
	drill := func(kind string, n float64) error {
		_, err := e.Execute(privateContext(), "p", "mobile_device", map[string]any{"session_id": s.ID, "action": "drill", "confirm": true, "kind": kind, "seconds": n})
		return err
	}
	for _, n := range []float64{-1, 0, 1.5, 61} {
		if errorCode(drill("disconnect", n)) != "invalid_argument" {
			t.Fatal(n)
		}
	}
	if errorCode(drill("runner_restart", 1)) != "unsupported" {
		t.Fatal("restart without supervisor")
	}
	if err := drill("disconnect", 1); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"paused", "active"} {
		deadline := time.Now().Add(3 * time.Second)
		for {
			current, err := e.session("p", s.ID)
			if err != nil || time.Now().After(deadline) {
				t.Fatal(status, current.Status, err)
			}
			if current.Status == status {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if status == "paused" {
			if _, err := e.drivers.adb(context.Background(), "phone", "shell", "echo"); err == nil {
				t.Fatal("ADB still active")
			}
		}
	}
}

func TestSupervisedRestart(t *testing.T) {
	e, s := maintenanceFixture(t)
	l, err := net.Listen("unix", filepath.Join("/tmp", id("mobile-")))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	e.restart.supervisor = l.Addr().String()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var req struct {
			Nonce        string
			PID, Seconds int
		}
		if json.NewDecoder(c).Decode(&req) == nil && req.PID == os.Getpid() && req.Seconds == 2 {
			json.NewEncoder(c).Encode(map[string]any{"accepted": req.Nonce})
		}
	}()
	if err := e.requestRestart(context.Background(), s, 2); err != nil || !e.restart.pending {
		t.Fatal(err)
	}
	if _, err := e.open(context.Background(), "p", map[string]any{"device_id": "android:phone"}); errorCode(err) != "device_busy" {
		t.Fatal(err)
	}
}

func TestWifiTransitionsAndManagement(t *testing.T) {
	e, s := maintenanceFixture(t)
	p := &phoneState{}
	restores := 0
	original := e.drivers.command
	e.drivers.command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if strings.Contains(args[len(args)-1], "'wifi_restore'") {
			restores++
		}
		return original(ctx, name, args...)
	}
	for _, v := range []string{"connected", "disabled", "disabled", "unknown", "not connected", "enabled", "connected", "connected"} {
		e.health.wifi(context.Background(), s.Device.UDID, p, parseHealth("@wifi\nWifi is "+v+"\n"))
	}
	if restores != 2 || len(eventsOf(e, "p", "mobile.device.wifi_lost")) != 1 || len(eventsOf(e, "p", "mobile.device.wifi_restored")) != 1 {
		t.Fatal(restores)
	}
	if _, err := e.db.Exec("DELETE FROM mobile_management"); err != nil {
		t.Fatal(err)
	}
	e.health.wifi(context.Background(), "phone", p, parseHealth("@wifi\nWifi is disabled"))
	if restores != 2 {
		t.Fatal("modified unmanaged device")
	}
}

func TestStreamMeasurements(t *testing.T) {
	e, _ := fixture(t)
	s := openFixture(t, e, "p")
	st := newLiveStream(e.streams, s, streamOptions{})
	e.streams.streams[s.ID] = st
	now := time.Now()
	st.stats.started = now.Add(-3 * time.Second)
	st.stats.frame(now.Add(-2*time.Second), 1)
	st.stats.frame(now, 3)
	st.stats.frame(now, 3)
	st.picture(1200)
	st.picture(1)
	out := execute(t, e, "p", "mobile_stream", map[string]any{"mode": "stats", "session_id": s.ID}).(map[string]any)
	if out["fps"] != 2 || out["runner_first_frame_ms"] != int64(1000) || *out["first_frame_ms"].(*int) != 1200 || out["reconnect_count"] != 1 {
		t.Fatal(out)
	}
}

func TestMaintenanceSocketAndPendingSeed(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "mobile-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := maintenanceListener(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	path := l.Addr().String()
	for name, mode := range map[string]os.FileMode{path: 0600, filepath.Dir(path): 0700} {
		info, err := os.Stat(name)
		if err != nil || info.Mode().Perm() != mode {
			t.Fatal("unsafe maintenance path", err)
		}
	}
	e, s := maintenanceFixture(t)
	if _, err = e.db.Exec("INSERT INTO mobile_test_seeds(device_id,seed_id) VALUES(?,?)", s.DeviceID, "unfinished"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Execute(privateContext(), "p", "mobile_session", map[string]any{"action": "close", "session_id": s.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.open(context.Background(), "p", map[string]any{"device_id": s.DeviceID}); errorCode(err) != "device_busy" {
		t.Fatal("customer leased unverified phone", err)
	}
	if _, err = e.open(privateContext(), "p", map[string]any{"device_id": s.DeviceID}); err != nil {
		t.Fatal("operator unable to recover", err)
	}
}

func TestRestartRefusesOtherProjects(t *testing.T) {
	e, s := maintenanceFixture(t)
	e.drivers.cfg.DevicesJSON = `[{"id":"second","platform":"android","udid":"second","driver":"adb"}]`
	if _, err := e.open(context.Background(), "customer", map[string]any{"device_id": "second"}); err != nil {
		t.Fatal(err)
	}
	e.restart.supervisor = "/nonexistent"
	if err := e.requestRestart(context.Background(), s, 1); errorCode(err) != "device_busy" {
		t.Fatal("supervisor contacted while customer active", err)
	}
}

func TestWifiDrillRequiresPhoneAcknowledgement(t *testing.T) {
	e, s := maintenanceFixture(t)
	original := e.drivers.command
	ack := false
	seen := 0
	e.drivers.command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		cmd := args[len(args)-1]
		if strings.Contains(cmd, "'wifi_off'") {
			seen++
			if !strings.Contains(cmd, "'--ei' 'seconds' '5'") {
				t.Fatal("missing bounded phone timer")
			}
			if !ack {
				return []byte("failed"), nil
			}
		}
		if strings.Contains(cmd, "'svc' 'wifi'") {
			t.Fatal("runner toggled Wi-Fi")
		}
		return original(ctx, name, args...)
	}
	args := map[string]any{"action": "drill", "kind": "wifi_off", "seconds": 5, "session_id": s.ID}
	if _, err := e.Execute(privateContext(), "p", "mobile_device", args); err == nil {
		t.Fatal("missing alarm accepted")
	}
	ack = true
	if _, err := e.Execute(privateContext(), "p", "mobile_device", args); err != nil || seen != 2 {
		t.Fatal(err)
	}
}

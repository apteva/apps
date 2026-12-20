package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func TestIdlePolicy(t *testing.T) {
	defaults := idlePolicy{true, 10, true}
	if got := configuredIdlePolicy(nil); got != defaults {
		t.Fatalf("defaults: %+v", got)
	}
	cfg := sdk.Config{"auto_shutdown_enabled": "false", "idle_timeout_minutes": "2", "cleanup_idb_on_shutdown": "false"}
	m := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&m, nil, cfg, nil, nil)
	if got := configuredIdlePolicy(ctx); got != (idlePolicy{false, 2, false}) {
		t.Fatalf("overrides: %+v", got)
	}
	for _, value := range []string{"-1", "0", "1441", "bad"} {
		cfg["idle_timeout_minutes"] = value
		if configuredIdlePolicy(ctx).Minutes != 10 {
			t.Fatal("invalid timeout", value)
		}
	}
}

func TestIdleSweepResetsOnInputAndWaitsForOperations(t *testing.T) {
	fakeIDB(t)
	a := &App{}
	defer a.iosInputs.stop("")
	a.idle.policy = configuredIdlePolicy(nil)
	a.idle.booted("phone")
	a.idle.devices["phone"].last = time.Now().Add(-time.Hour)
	if err := a.handleInputMessage(&Sim{ID: "phone", Platform: "ios"}, []byte(`{"type":"input","kind":"tap","x":0.5,"y":0.2}`)); err != nil {
		t.Fatal(err)
	}
	a.expireIdle(time.Now(), func(string) error { t.Fatal("live input missed"); return nil })
	synctest.Test(t, func(t *testing.T) {
		worker := &App{}
		worker.idle.booted("phone")
		var stopped atomic.Bool
		worker.startIdle(idlePolicy{Enabled: true, Minutes: 1}, func(string) error { stopped.Store(true); return nil })
		defer worker.idle.close()
		synctest.Wait()
		release, err := worker.idle.begin("phone")
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if stopped.Load() {
			t.Fatal("expired during a long operation")
		}
		release()
		time.Sleep(59 * time.Second)
		synctest.Wait()
		if stopped.Load() {
			t.Fatal("did not provide full idle interval")
		}
		time.Sleep(6 * time.Second)
		synctest.Wait()
		if !stopped.Load() {
			t.Fatal("did not expire after operation")
		}
	})
}

func TestIdleBusyShutdownAndRetry(t *testing.T) {
	a := &App{}
	a.idle.policy = configuredIdlePolicy(nil)
	a.idle.booted("building")
	a.idle.booted("passive")
	a.idle.booted("reused")
	now := time.Now()
	for _, d := range a.idle.devices {
		d.last = now.Add(-time.Hour)
	}
	done, err := a.idle.begin("building")
	if err != nil {
		t.Fatal(err)
	}
	install, err := a.idle.begin("building")
	if err != nil {
		t.Fatal(err)
	}
	a.idle.booted("reused")
	if !a.idle.canStream("passive") {
		t.Fatal("stream unavailable")
	}
	var attempts int
	shutdown := func(id string) error {
		if id != "passive" {
			t.Fatalf("premature shutdown of %s", id)
		}
		if _, err := a.idle.begin(id); err == nil || a.idle.canStream(id) {
			t.Fatal("new activity accepted during shutdown")
		}
		attempts++
		if attempts == 1 {
			return errors.New("temporary failure")
		}
		return nil
	}
	a.expireIdle(now, shutdown)
	if !a.idle.canStream("passive") {
		t.Fatal("shutdown failure blocked retry")
	}
	done()
	a.expireIdle(now, shutdown)
	if attempts != 2 || a.idle.canStream("passive") {
		t.Fatal("did not retry")
	}
	a.idle.booted("reused")
	a.expireIdle(now.Add(9*time.Minute), shutdown)
	install()
	if !a.idle.canStream("building") {
		t.Fatal("install interrupted")
	}
	a.expireIdle(now.Add(9*time.Minute), shutdown)
	n := 0
	a.expireIdle(time.Now().Add(10*time.Minute), func(id string) error { n++; return nil })
	if n != 2 {
		t.Fatalf("expired %d", n)
	}
	a.idle.policy.Enabled = false
	a.idle.booted("disabled")
	a.expireIdle(now.Add(24*time.Hour), shutdown)
	if !a.idle.canStream("disabled") {
		t.Fatal("auto shutdown disabled")
	}
}

func TestLocalIdleShutdownStopsRunAndRevokesStream(t *testing.T) {
	db := openTestDB(t)
	a := &App{}
	m := a.Manifest()
	ctx := sdk.NewAppCtxForTest(&m, db, nil, nil, nil)
	t.Setenv("APTEVA_DATA_DIR", t.TempDir())
	if err := a.OnMount(ctx); err != nil {
		t.Fatal(err)
	}
	defer a.OnUnmount(ctx)
	sim := Sim{ID: "test-avd", Platform: "android", ProjectID: "local", Status: "booted", DeviceType: "pixel"}
	if err := dbUpsertSim(db, sim); err != nil {
		t.Fatal(err)
	}
	if _, err := dbInsertSimRun(db, SimRun{SimID: sim.ID, ProjectID: "local", Framework: "android", Status: "running", StartedAt: time.Now().UTC().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	token, err := dbMintStreamToken(db, sim.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	a.idle.booted(sim.ID)
	stream, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer a.beginStream(sim.ID, cancel)()
	a.expireIdle(time.Now().Add(11*time.Minute), a.shutdownIdleLocal)
	row, err := dbGetSim(db, sim.ID)
	if err != nil || row.Status != "shutdown" || stream.Err() == nil {
		t.Fatal(row, err)
	}
	if _, err := dbResolveStreamToken(db, token.WSToken); err == nil {
		t.Fatal("stream token still valid")
	}
	r, err := dbLatestSimRun(db, sim.ID)
	if err != nil || r.Status != "stopped" {
		t.Fatal(r, err)
	}
}

func TestIdlePolicyChangesOnRunningWorker(t *testing.T) {
	w := &workerServer{app: &App{}, cfg: workerConfig{Token: "test"}, configPath: filepath.Join(t.TempDir(), "config.json")}
	w.app.idle.policy = configuredIdlePolicy(nil)
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/health", w.auth(w.handleHealth))
	mux.HandleFunc("POST /v1/idle", w.auth(w.handleIdle))
	server := httptest.NewServer(mux)
	defer server.Close()
	c := &remoteWorkerClient{token: "test", baseURL: server.URL, http: server.Client()}
	if err := c.health(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := c.syncIdle(idlePolicy{Minutes: -1}); err == nil {
		t.Fatal("accepted negative timeout")
	}
	want := idlePolicy{false, 4, true}
	if err := c.syncIdle(want); err != nil {
		t.Fatal(err)
	}
	if err := c.health(context.Background()); err != nil || c.idle != want {
		t.Fatal("settings not applied", err)
	}
	var stored workerConfig
	data, err := os.ReadFile(w.configPath)
	if err != nil || json.Unmarshal(data, &stored) != nil || stored.Idle != want || stored.Token != w.cfg.Token {
		t.Fatal("bad persisted settings", err)
	}
}

func TestShutdownDisconnectsOnlyTargetEvenIfCompanionExited(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("CALLS", filepath.Join(dir, "calls"))
	for _, tool := range []string{"xcrun", "idb"} {
		if err := os.WriteFile(filepath.Join(dir, tool), []byte("#!/bin/sh\necho \"$*\" >> \"$CALLS\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	const id = "00000000-aaaa-bbbb-cccc-123456789012"
	a := &App{}
	a.idle.policy = configuredIdlePolicy(nil)
	if err := a.stopIOSDevice(id); err != nil {
		t.Fatal(err)
	}
	a.idle.policy.CleanupIDB = false
	if err := a.stopIOSDevice(id); err != nil {
		t.Fatal(err)
	}
	calls, err := os.ReadFile(os.Getenv("CALLS"))
	if err != nil || string(calls) != "simctl shutdown "+id+"\ndisconnect "+id+"\nsimctl shutdown "+id+"\n" {
		t.Fatal(string(calls), err)
	}
}

func TestOnlySameUserSimulatorCompanionMatches(t *testing.T) {
	const id = "00000000-aaaa-bbbb-cccc-123456789012"
	row := fmt.Sprintf("%d 123 /usr/local/bin/idb_companion --udid %s --grpc-domain-sock /tmp/idb/%s_companion.sock --only simulator", os.Geteuid(), id, id)
	if got := companionPIDs(row, strings.ToUpper(id)); len(got) != 1 || got[0] != 123 {
		t.Fatal(got)
	}
	for _, other := range []string{
		"9" + row, strings.Replace(row, "/idb_companion", "/my_idb_companion", 1),
		strings.Replace(row, id, id+"0", 1), strings.Replace(row, "/tmp/idb", "/other", 1),
		strings.Replace(row, "simulator", "device", 1), row + " --grpc-port 1234",
		strings.ReplaceAll(row, "aaaa", "dddd"),
	} {
		if got := companionPIDs(other, id); len(got) != 0 {
			t.Fatal("unsafe match", other)
		}
	}
}

// A response is written before the handler's deferred release. Run the
// sweeper there to cover both failed operations and their cleanup.
type duringResponse struct {
	*httptest.ResponseRecorder
	check func()
}

func (r duringResponse) WriteHeader(code int) {
	r.check()
	r.ResponseRecorder.WriteHeader(code)
}

func TestWorkerProtectsBuildAndInstall(t *testing.T) {
	for _, tc := range []struct{ name, path, body string }{
		{"build", "/v1/builds", `{"framework":"ios","device_id":"test","source_tgz_b64":"invalid"}`},
		{"install", "/v1/devices/test/install", `{"artifact_id":"missing.app"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &App{artifactsDir: t.TempDir()}
			w := workerServer{app: a, devices: map[string]*workerDevice{"test": {ID: "test", Platform: "ios", Status: "booted"}}}
			a.idle.policy = configuredIdlePolicy(nil)
			a.idle.booted("test")
			a.idle.devices["test"].last = time.Now().Add(-time.Hour)
			checked := false
			rec := duringResponse{httptest.NewRecorder(), func() {
				checked = true
				a.expireIdle(time.Now().Add(time.Hour), func(string) error { t.Fatal("expired during " + tc.name); return nil })
			}}
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			if tc.name == "build" {
				w.handleBuild(rec, req)
			} else {
				w.handleDevice(rec, req)
			}
			if !checked || rec.Code < 400 {
				t.Fatal("unexpected response", rec.Code)
			}
			a.expireIdle(time.Now(), func(string) error { t.Fatal("operation did not reset deadline"); return nil })
			a.expireIdle(time.Now().Add(time.Hour), func(string) error { return nil })
			if a.idle.canStream("test") {
				t.Fatal("activity reference leaked")
			}
		})
	}
}

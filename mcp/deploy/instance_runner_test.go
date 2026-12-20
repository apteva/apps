package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tk "github.com/apteva/app-sdk/testkit"
)

type testInstanceAPI struct {
	cloudBuildPlatform
	port     int
	opens    int
	token    string
	host     string
	commands []string
	start    func()
}

func (p *testInstanceAPI) CallAppResult(app, tool string, args map[string]any, out any) error {
	if app != "instances" || args["id"] != int64(8) {
		return errors.New("wrong instance")
	}
	var result any
	switch tool {
	case "instance_get":
		result = map[string]any{"instance": map[string]any{"id": 8, "provider": "external", "ssh_user": "builder", "platform": "macos", "status": "ready", "connected": true}}
	case "instance_open_tunnel":
		p.opens++
		result = map[string]any{"local_host": p.host, "local_port": p.port}
	case "instance_run_command":
		cmd := args["cmd"].(string)
		p.commands = append(p.commands, cmd)
		if strings.Contains(cmd, "nohup") {
			p.start()
		}
		result = map[string]any{"output": "Darwin\narm64\n502\n/Users/builder\n", "exit_code": 0}
	case "instance_upload_file":
		data, err := base64.StdEncoding.DecodeString(args["content_b64"].(string))
		if err != nil {
			return err
		}
		p.token = string(data)
		result = map[string]any{"bytes_written": len(data)}
	default:
		return fmt.Errorf("unexpected call %s", tool)
	}
	return json.Unmarshal([]byte(mustJSON(result)), out)
}

func TestInstanceRunnerBuildAndReconnect(t *testing.T) {
	p := &testInstanceAPI{host: "127.0.0.1"}
	old := globalCtx
	globalCtx = tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("p1"), tk.WithPlatform(p), tk.WithConfig(map[string]string{"runner_instance_grants": "p1:8"}))
	t.Cleanup(func() { globalCtx = old })
	a := &App{dataDir: writableTempDir(t), retainRollbacks: 3}
	if err := a.connectInstanceRunner(context.Background(), &cloudBuildConfig{InstanceID: 8}, "p2", "ios"); err == nil || p.opens != 0 {
		t.Fatal("unapproved project gained access")
	}
	p.host = "example.org"
	if err := a.connectInstanceRunner(context.Background(), &cloudBuildConfig{InstanceID: 8}, "p1", "ios"); err == nil || len(p.commands) != 0 {
		t.Fatal("invalid tunnel accepted")
	}
	p.host = "127.0.0.1"
	var live atomic.Pointer[capsuleRunner]
	tunnel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if worker := live.Load(); worker != nil {
			worker.ServeHTTP(w, r)
			return
		}
		panic(http.ErrAbortHandler)
	}))
	defer tunnel.Close()
	p.port = tunnel.Listener.Addr().(*net.TCPAddr).Port
	p.start = func() {
		runner, err := newCapsuleRunner(t.TempDir(), p.token, 1)
		if err != nil {
			t.Fatal(err)
		}
		live.Store(runner)
	}
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.URL.Path = r.URL.Path[strings.Index(r.URL.Path, "/source-capsules/"):]
		a.handleSourceCapsule(w, r)
	}))
	defer source.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("instance runner"), 0644); err != nil {
		t.Fatal(err)
	}
	db := globalCtx.AppDB()
	d, err := dbCreateDeployment(db, "p1", CreateDeploymentInput{Name: "instance-site", TargetKind: "service", SourceKind: "local", SourceRef: dir, Framework: "static", BuildBackend: "runner", BuildBackendJSON: mustJSON(map[string]any{"instance_id": 8, "source_base_url": source.URL})})
	if err != nil {
		t.Fatal(err)
	}
	env, err := dbEnsureProductionEnvironment(db, d)
	if err != nil {
		t.Fatal(err)
	}
	b, err := a.submitCloudBuild(context.Background(), effectiveDeploymentForEnvironment(d, env))
	if err != nil {
		t.Fatal(err)
	}
	if b.ExternalJobID == "" || len(p.token) != 64 || len(p.commands) != 3 {
		t.Fatalf("bootstrap: %s (%d commands)", b.Error, len(p.commands))
	}
	if strings.Contains(b.BuildBackendJSON, p.token) || strings.Contains(b.BuildBackendJSON, tunnel.URL) || strings.Contains(strings.Join(p.commands, ""), p.token) {
		t.Fatal("ephemeral endpoint or secret leaked")
	}
	// The old port disappears while the remote job remains active.
	next := httptest.NewServer(live.Load())
	defer next.Close()
	tunnel.Close()
	p.port = next.Listener.Addr().(*net.TCPAddr).Port
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until) && b.Status == "running"; {
		if err = a.syncCloudBuild(context.Background(), b); err != nil {
			t.Fatal(err)
		}
		b, err = dbGetBuild(db, b.ID)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if b.Status != "succeeded" || len(p.commands) != 3 {
		t.Fatalf("result %s: %s", b.Status, b.Error)
	}
	data, err := os.ReadFile(filepath.Join(b.ArtifactPath, "index.html"))
	if err != nil || string(data) != "instance runner" {
		t.Fatal("wrong artifact", err)
	}
	logs, err := os.ReadFile(b.LogPath)
	if err != nil || !strings.Contains(string(logs), "verified source capsule") {
		t.Fatal("missing runner log", err)
	}
	if _, err = probeInstanceRunner(context.Background(), cloudBuildConfig{RunnerURL: next.URL, instanceToken: "wrong"}); !errors.Is(err, errRunnerIdentity) {
		t.Fatal("accepted wrong runner identity")
	}
}
func TestInstanceRunnerPolicy(t *testing.T) {
	for _, raw := range []string{`{"instance_id":-1}`, `{"instance_id":1,"runner_url":"https://external.test"}`, `{"instance_id":8,"runner_token_env":"TOKEN"}`, `{"instance_id":8,"source_mode":"repository"}`} {
		if _, err := parseCloudBuildConfig("runner", raw); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	d := &Deployment{TargetKind: "ios", TargetConfigJSON: `{"smoke_only":true,"bundle_id":"com.example.test","build_number":"1","version_name":"1.0"}`}
	cfg, err := parseCloudBuildConfig("runner", `{"instance_id":8}`)
	if err != nil || resolvedCloudArtifactMode(cfg, d) != "bundle" {
		t.Fatal("smoke requires full simulator bundle", err)
	}
	cfg.ArtifactMode = "store_upload"
	if err := validateMobileCloudContract(d, cfg); err == nil {
		t.Fatal("smoke upload allowed")
	}
	if err := validateRunnerJobRequest(runnerJobRequest{UploadApple: true, Build: runnerBuildSpec{TargetKind: "ios", TargetConfigJSON: d.TargetConfigJSON}}); err == nil || !strings.Contains(err.Error(), "signed Apple") {
		t.Fatal("worker accepted smoke upload")
	}
	for _, osName := range []string{"linux", "darwin"} {
		for _, arch := range []string{"arm64", "amd64"} {
			if len(instanceRunnerHashes["deploy-"+osName+"-"+arch]) != 64 {
				t.Fatal("missing release pin", osName, arch)
			}
		}
	}
}

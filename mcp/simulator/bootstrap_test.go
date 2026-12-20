package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func TestReleaseTargets(t *testing.T) {
	for _, tc := range []struct{ os, arch, platform, asset string }{
		{"Darwin", "arm64", "macos", "simulator-darwin-arm64"},
		{"Darwin", "x86_64", "macos", "simulator-darwin-amd64"},
		{"Linux", "aarch64", "linux", "simulator-linux-arm64"},
		{"Linux", "x86_64", "linux", "simulator-linux-amd64"},
		{"Linux", "mips", "linux", ""},
		{"Darwin", "arm64", "linux", ""},
		{"Windows", "x86_64", "windows", ""},
	} {
		got, err := workerAsset(tc.os, tc.arch, tc.platform)
		if got != tc.asset || (err != nil) != (tc.asset == "") {
			t.Errorf("%+v => %q %v", tc, got, err)
		}
		if got != "" {
			hash, err := hex.DecodeString(workerHashes[got])
			if err != nil || len(hash) != sha256.Size {
				t.Errorf("bad release pin for %s", got)
			}
		}
	}
	if (&App{}).Manifest().Version != simulatorVersion {
		t.Fatal("worker and manifest version must match")
	}
}

type runnerPlatform struct {
	sdk.PlatformClient
	host   instanceSummary
	calls  []string
	dir    string
	tamper bool
}

func (p *runnerPlatform) CallAppResult(app, tool string, args map[string]any, out any) error {
	if app != "instances" || args["id"] != int64(8) {
		return fmt.Errorf("unexpected target")
	}
	p.calls = append(p.calls, tool)
	var result any
	switch tool {
	case "instance_get":
		result = map[string]any{"instance": p.host}
	case "instance_run_command":
		cmd := exec.Command("sh", "-c", args["cmd"].(string))
		cmd.Env = append(os.Environ(), "HOME="+p.dir)
		output, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s: %w", output, err)
		}
		result = map[string]any{"output": string(output)}
	case "instance_upload_file":
		name := args["path"].(string)
		if !strings.HasPrefix(name, p.dir+"/") {
			return fmt.Errorf("bad upload path")
		}
		decoded, err := base64.StdEncoding.DecodeString(args["content_b64"].(string))
		if err != nil {
			return err
		}
		if p.tamper {
			decoded[0] ^= 1
		}
		if err = os.WriteFile(name, decoded, 0644); err != nil {
			return err
		}
		result = map[string]any{"bytes_written": len(decoded)}
	default:
		return fmt.Errorf("unexpected call %s", tool)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func TestOverrideCannotBypassApproval(t *testing.T) {
	online := true
	p := &runnerPlatform{host: instanceSummary{ID: 8, Provider: "external", Status: "ready", Platform: "macos", Connected: &online, SSHUser: "runner"}}
	cfg := sdk.Config{"ios_host_id": "0", "allowed_external_host_ids": "18"}
	ctx := sdk.NewAppCtxForTest(nil, nil, cfg, p, nil)
	a := &App{}
	id := resolvedHostID(ctx, map[string]any{"host_id": float64(8)}, "ios")
	if _, err := a.ensureRemoteWorker(ctx, id, "ios"); err == nil || !strings.Contains(err.Error(), "approval") {
		t.Fatalf("override: %v", err)
	}
	cfg["allowed_external_host_ids"] = "8"
	p.host.Status = "provisioning"
	if _, err := a.ensureRemoteWorker(ctx, id, "ios"); err == nil || !strings.Contains(err.Error(), "provisioning") {
		t.Fatalf("readiness: %v", err)
	}
	p.host.Status = "ready"
	p.host.Platform = "linux"
	if _, err := a.ensureRemoteWorker(ctx, id, "ios"); err == nil || !strings.Contains(err.Error(), "macOS") {
		t.Fatalf("iOS platform: %v", err)
	}
	p.host.ID = 9
	if _, err := a.ensureRemoteWorker(ctx, id, "ios"); err == nil || !strings.Contains(err.Error(), "host id") {
		t.Fatalf("identity: %v", err)
	}
	for _, call := range p.calls {
		if call != "instance_get" {
			t.Fatalf("unexpected side effect %s", call)
		}
	}
}

type releaseTransport func(*http.Request) (*http.Response, error)

func (f releaseTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestVerifiedReleaseInstall(t *testing.T) {
	p := &runnerPlatform{dir: filepath.Join(t.TempDir(), "runner's files")}
	if err := os.MkdirAll(filepath.Join(p.dir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx := sdk.NewAppCtxForTest(nil, nil, nil, p, nil)
	asset := "simulator-linux-arm64"
	data := []byte("test worker")
	oldHash, oldHTTP := workerHashes[asset], workerHTTP
	t.Cleanup(func() { workerHashes[asset] = oldHash; workerHTTP = oldHTTP })
	workerHashes[asset] = fmt.Sprintf("%x", sha256.Sum256(data))
	downloads := 0
	workerHTTP = &http.Client{Transport: releaseTransport(func(r *http.Request) (*http.Response, error) {
		downloads++
		if r.URL.Host != "github.com" || r.URL.Path != "/apteva/apps/releases/download/simulator/v"+simulatorVersion+"/"+asset {
			t.Fatalf("unexpected URL %s", r.URL)
		}
		payload := data
		if downloads == 1 {
			payload = []byte("wrong worker")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(payload))}, nil
	})}
	install := func() error { return installReleaseWorker(ctx, 8, p.dir, asset) }
	if err := install(); err == nil || !strings.Contains(err.Error(), "SHA-256") || len(p.calls) != 1 {
		t.Fatalf("bad download: %v %v", err, p.calls)
	}
	bin := filepath.Join(p.dir, "bin", "simulator")
	if err := os.WriteFile(bin, []byte("existing"), 0700); err != nil {
		t.Fatal(err)
	}
	p.tamper = true
	if err := install(); err == nil {
		t.Fatal("accepted corrupt upload")
	}
	if got, _ := os.ReadFile(bin); string(got) != "existing" {
		t.Fatal("overwrote prior binary on failure")
	}
	p.tamper = false
	if err := install(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(bin); !bytes.Equal(got, data) {
		t.Fatal("wrong worker")
	}
	if st, err := os.Stat(bin); err != nil || st.Mode().Perm() != 0700 {
		t.Fatalf("worker permissions: %v %v", st, err)
	}
	if err := install(); err != nil || downloads != 3 {
		t.Fatalf("cache: %v, downloads=%d", err, downloads)
	}
}

package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

type macFake struct{ *nativeFake }

func (macFake) Probe(context.Context, *Instance, string) (nativeProbe, error) {
	return parseMacProbe("host=darwin-launchd:" + nativeHash("test-host") + "\nversion=15.1\ncores=8\nmemory=2048\ndisk=4294967296\nffmpeg=/opt/homebrew/bin/ffmpeg\nffprobe=/opt/homebrew/bin/ffprobe\n")
}

func TestNativeMacDeployment(t *testing.T) {
	b, f, req := newNativeTest(t)
	b.transport = macFake{f}
	id, _ := strconv.ParseInt(req.Target.ID, 10, 64)
	setup := InstanceSetup{Facts: HostFacts{Architecture: "arm64"}, Verified: SetupVerified{Apps: true}}
	if e := dbUpdateInstance(b.db, id, map[string]any{"platform": "macos", "ssh_user": "apteva", "setup_json": nativeJSON(setup)}); e != nil {
		t.Fatal(e)
	}
	w := httptest.NewRecorder()
	b.listNativeTargets(w, httptest.NewRequest("GET", "/targets", nil))
	if !strings.Contains(w.Body.String(), macPlatform) {
		t.Fatal(w.Body.String())
	}
	_, w = nativeCall(t, b, "inspect-target", req)
	var info nativeTargetInfo
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &info) != nil || info.Platform != macPlatform || info.Mac == nil || info.Mac.Cores != 8 || info.Mac.DiskMB != 4096 || info.Mac.FFmpeg == "" || info.Mac.Capabilities["service_manager"] != "launchd" || info.ABI != "" {
		t.Fatal(w.Body.String())
	}
	if _, _, _, _, err := b.validate(req); err == nil {
		t.Fatal("Linux artifact accepted by Mac")
	}
	a, err := b.artifact("fixture", true)
	if err != nil {
		t.Fatal(err)
	}
	a.ID = "arm-mac"
	a.Platform = macPlatform
	dir := t.TempDir()
	src := filepath.Join(dir, "fixture.go")
	if err := os.WriteFile(src, []byte("package main\nfunc main() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "app")
	cmd := exec.Command("go", "build", "-o", binary, src)
	cmd.Env = append(os.Environ(), "GOOS=darwin", "GOARCH=arm64", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	data, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	a.Files = []nativeArtifactFile{{Path: "app", SHA256: nativeHash(string(data)), Size: int64(len(data))}}
	if err = b.registerArtifact(a); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(b.artifactDir(a.ID), "app"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = b.sealArtifact(a); err != nil {
		t.Fatal(err)
	}
	a.Files = append(a.Files, nativeArtifactFile{Path: "APP", SHA256: nativeHash("")})
	if _, err = validateNativeArtifact(a); err == nil {
		t.Fatal("colliding paths allowed")
	}
	intel, dylib := append([]byte(nil), data...), append([]byte(nil), data...)
	intel[4] = 7  // CPU_TYPE_X86_64
	dylib[12] = 6 // MH_DYLIB
	for _, bad := range [][]byte{testELF(), data[:64], intel, dylib} {
		if err = os.WriteFile(binary, bad, 0600); err != nil {
			t.Fatal(err)
		}
		file, e := os.Open(binary)
		if e != nil {
			t.Fatal(e)
		}
		e = validateMacExecutable(file)
		file.Close()
		if e == nil {
			t.Fatal("accepted ELF, truncated, Intel or dylib image")
		}
	}
	req.Options["artifact_id"] = a.ID
	req.Execution = prepareNativeTest(t, b, req)
	d, err := b.record(req.DeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	script, err := macCommand(d, "inspect", "", 0)
	if err != nil || !strings.Contains(script, "launchctl") || strings.Contains(script, "systemctl") {
		t.Fatalf("invalid macOS command: %v", err)
	}
	d.ReleaseDir += "/other"
	if _, err = macCommand(d, "stop", "", 0); err == nil {
		t.Fatal("accepted a different release path")
	}
	if _, w = nativeCall(t, b, "start", startNativeRequest(req)); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if out, w := nativeCall(t, b, "inspect", req); w.Code != 200 || !out.Ready || out.State != "running" {
		t.Fatal(w.Body.String())
	}
	for _, act := range []string{"stop", "delete"} {
		if _, w = nativeCall(t, b, act, req); w.Code != 200 {
			t.Fatal(act, w.Body.String())
		}
	}
}

func TestNativeMacPlacement(t *testing.T) {
	i := &Instance{Platform: "macos", Setup: &InstanceSetup{Facts: HostFacts{Architecture: "arm64"}}}
	if macPlacement(i, nativeRequest{}, nativeOptions{}) == nil {
		t.Fatal("unverified host")
	}
	i.Setup.Verified.Apps = true
	if macPlacement(i, nativeRequest{Resources: &sdk.ResourcePolicy{Process: sdk.ProcessResources{CPUWeight: 20}}}, nativeOptions{}) == nil ||
		macPlacement(i, nativeRequest{StateTransfer: &nativeStatePolicy{}}, nativeOptions{}) == nil ||
		macPlacement(i, nativeRequest{}, nativeOptions{Firewall: &FirewallPolicy{}}) == nil ||
		macPlacement(i, nativeRequest{}, nativeOptions{Ingress: &nativeIngress{}}) == nil {
		t.Fatal("accepted unsupported policy")
	}
	if _, err := parseMacProbe("host=untested\n"); err == nil {
		t.Fatal("untrusted identity")
	}
}

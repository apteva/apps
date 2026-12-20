package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkerHealthRequiresBearerAndReportsProtocol(t *testing.T) {
	worker := &workerServer{cfg: workerConfig{Token: "secret"}}
	server := httptest.NewServer(worker.auth(worker.handleHealth))
	defer server.Close()

	resp, err := http.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthorized status=%d", resp.StatusCode)
	}
	req, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "secret")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("raw-token status=%d", resp.StatusCode)
	}

	client := &remoteWorkerClient{
		baseURL: server.URL, token: "secret",
		http: &http.Client{Timeout: time.Second},
	}
	if err := client.health(context.Background()); err != nil {
		t.Fatalf("health: %v", err)
	}
}

func TestWorkerHealthRejectsVersionMismatch(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "protocol": workerProtocolVersion, "version": "old",
		})
	})
	server := httptest.NewServer(handler)
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, token: "secret", http: server.Client()}
	err := client.health(context.Background())
	if err == nil || !strings.Contains(err.Error(), "want") {
		t.Fatalf("expected version mismatch, got %v", err)
	}
}

func TestSourceDirToTarGzB64RoundTrip(t *testing.T) {
	source := t.TempDir()
	if err := os.MkdirAll(filepath.Join(source, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "app", "main.txt"), []byte("remote source"), 0o644); err != nil {
		t.Fatal(err)
	}
	encoded, err := sourceDirToTarGzB64(source)
	if err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if _, err := extractSourceTarGz(encoded, dest); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(dest, "app", "main.txt"))
	if err != nil || string(body) != "remote source" {
		t.Fatalf("round trip body=%q err=%v", body, err)
	}
}

func TestResolvedHostIDExplicitZeroOverridesConfiguredSelection(t *testing.T) {
	args := map[string]any{"host_id": float64(0)}
	if got := resolvedHostID(nil, args, "ios"); got != 0 {
		t.Fatalf("host id=%d, want local override", got)
	}
}

func TestNegativeHostIDIsRejected(t *testing.T) {
	app := &App{}
	if _, err := app.capabilitiesForHost(nil, -1, "ios"); err == nil {
		t.Fatal("expected a negative host id to be rejected")
	}
}

func TestWorkerModuleRefValidation(t *testing.T) {
	for _, value := range []string{"simulator/v0.1.26", "main", "97035005b48e"} {
		if !validWorkerModuleRef(value) {
			t.Fatalf("expected %q to be valid", value)
		}
	}
	for _, value := range []string{"", "main;reboot", "$(id)", "tag with spaces"} {
		if validWorkerModuleRef(value) {
			t.Fatalf("expected %q to be invalid", value)
		}
	}
}

func TestRemoteInstanceDefaultPolicy(t *testing.T) {
	mac := &instanceSummary{ID: 7, Provider: "scaleway", Platform: "macos"}
	if err := validateRemoteInstance(mac, ""); err != nil {
		t.Fatalf("provider-managed Scaleway Mac rejected: %v", err)
	}
	linux := &instanceSummary{ID: 8, Provider: "hetzner", Platform: "linux"}
	if err := validateRemoteInstance(linux, ""); err != nil {
		t.Fatalf("provider-managed Linux VPS rejected: %v", err)
	}
	for _, inst := range []*instanceSummary{
		{ID: 9, Provider: "external", Platform: "macos"},
		{ID: 10, Provider: "local", Platform: "macos"},
		{ID: 11, Provider: "scaleway", Platform: "windows"},
	} {
		if err := validateRemoteInstance(inst, ""); err == nil {
			t.Fatalf("expected unmanaged/unsupported host to be rejected: %+v", inst)
		}
	}
}

func TestExternalRunnerPolicy(t *testing.T) {
	online, offline := true, false
	host := instanceSummary{ID: 8, Provider: "external", Platform: "macos", Connected: &online, SSHUser: "runner"}
	for _, platform := range []string{"macos", "linux"} {
		host.Platform = platform
		if err := validateRemoteInstance(&host, "3, 8, 11"); err != nil {
			t.Fatalf("%s: %v", platform, err)
		}
	}
	for _, raw := range []string{"", "18", "8,0", "8,-1", "8,", "8,garbage", "8.0", "*", "8,9223372036854775808"} {
		if err := validateRemoteInstance(&host, raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	for _, mutate := range []func(*instanceSummary){
		func(h *instanceSummary) { h.ID = 0 },
		func(h *instanceSummary) { h.Platform = "" },
		func(h *instanceSummary) { h.Platform = "windows" },
		func(h *instanceSummary) { h.Connected = &offline },
		func(h *instanceSummary) { h.Connected = nil },
		func(h *instanceSummary) { h.SSHUser = "root" },
		func(h *instanceSummary) { h.SSHUser = "" },
		func(h *instanceSummary) { h.Provider = "local" },
		func(h *instanceSummary) { h.Provider = "" },
	} {
		h := host
		mutate(&h)
		if err := validateRemoteInstance(&h, "8"); err == nil {
			t.Errorf("accepted %+v", h)
		}
	}
}

func TestInvalidHostCannotSelectLocalOrTruncate(t *testing.T) {
	for _, input := range []any{"eight", "8.2", 8.2, true, nil, json.Number("2.5"), "99999999999999999999999"} {
		if got := resolvedHostID(nil, map[string]any{"host_id": input}, "ios"); got >= 0 {
			t.Errorf("host_id=%v resolved to %d", input, got)
		}
	}
}

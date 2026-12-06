package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

func TestDockerEndToEnd(t *testing.T) {
	if os.Getenv("COMPUTE_DOCKER_TESTS") != "1" {
		t.Skip("set COMPUTE_DOCKER_TESTS=1 to exercise real Containers and Docker")
	}
	containers := tk.SpawnSidecar(t, "../containers", tk.WithProjectID(testProject))
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/apps/callback/apps/containers/call" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var call struct {
			Tool  string
			Input map[string]any
		}
		if json.NewDecoder(r.Body).Decode(&call) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, err := json.Marshal(toolRequest(call.Tool, call.Input))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		request, err := http.NewRequestWithContext(r.Context(), http.MethodPost, containers.URL()+"/mcp", bytes.NewReader(body))
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+containers.Token())
		setBoundHeaders(request.Header, "91", "compute")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer response.Body.Close()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(response.StatusCode)
		_, _ = io.Copy(w, response.Body)
	}))
	t.Cleanup(gateway.Close)
	sidecar := tk.SpawnSidecar(t, ".", tk.WithProjectID(testProject), tk.WithEnv("APTEVA_INSTALL_ID", "91"), tk.WithEnv("APTEVA_GATEWAY_URL", gateway.URL))
	headers := http.Header{}
	setBoundHeaders(headers, "7", "media")
	forwarded := map[string]string{}
	for key := range headers {
		forwarded[key] = headers.Get(key)
	}
	if reply := sidecar.POST("/jobs", map[string]any{"command": "printf harmless"}, nil); reply.Status < 400 {
		t.Fatalf("HTTP submitted a job: %s", reply.Body)
	}
	if reply := sidecar.POST("/mcp", toolRequest("compute_submit", map[string]any{"command": "printf harmless"}), nil); !strings.Contains(string(reply.Body), `"error"`) {
		t.Fatalf("unbound MCP submitted a job: %s", reply.Body)
	}
	for _, tc := range []struct {
		command, status string
		timeout         int
	}{
		{`test -z "${APTEVA_APP_TOKEN:-}" && test "$(id -u)" = 10000 && printf isolated`, statusOK, 10},
		{`sleep 20 & wait`, statusFailed, 2},
	} {
		rpc := toolRequest("compute_submit", map[string]any{"command": tc.command, "timeout_s": tc.timeout})
		var envelope struct {
			Result struct{ Content []struct{ Text string } }
			Error  json.RawMessage
		}
		reply := sidecar.RequestWithHeaders(http.MethodPost, "/mcp", rpc, &envelope, forwarded)
		if reply.Status != http.StatusOK || len(envelope.Error) > 0 || len(envelope.Result.Content) != 1 {
			t.Fatalf("submit: %d %s", reply.Status, reply.Body)
		}
		var created struct {
			JobID int64 `json:"job_id"`
		}
		if err := json.Unmarshal([]byte(envelope.Result.Content[0].Text), &created); err != nil || created.JobID == 0 {
			t.Fatalf("submit: %s", reply.Body)
		}
		deadline := time.Now().Add(25 * time.Second)
		for {
			var detail struct{ Job ComputeJob }
			result := sidecar.GET("/jobs/"+strconv.FormatInt(created.JobID, 10), &detail)
			if result.Status != http.StatusOK {
				t.Fatalf("detail: %d %s", result.Status, result.Body)
			}
			if detail.Job.Status == statusOK || detail.Job.Status == statusFailed || detail.Job.Status == statusCancelled {
				if detail.Job.Status != tc.status {
					t.Fatalf("job: %s", result.Body)
				}
				if tc.status == statusOK && detail.Job.Output != "isolated" {
					t.Fatalf("unexpected output: %s", result.Body)
				}
				if tc.status == statusFailed && detail.Job.Error != "Job timed out." {
					t.Fatalf("unexpected timeout: %s", result.Body)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("job did not terminate: %s", result.Body)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
}

func toolRequest(tool string, arguments map[string]any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": arguments}}
}

func setBoundHeaders(headers http.Header, id, name string) {
	headers.Set("X-Apteva-Project-ID", testProject)
	headers.Set(sdk.HeaderBoundCallerInstallID, id)
	headers.Set(sdk.HeaderBoundCallerAppName, name)
}

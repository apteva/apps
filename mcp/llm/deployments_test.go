package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestManagedModelDeployment(t *testing.T) {
	t.Setenv("APTEVA_APP_TOKEN", "test-token")
	target := "qwen-35b-chat" // public alias already registered by the fixture
	var calls []string
	var retiring, deleted bool
	var id int
	p := &modelComputePlatform{call: func(tool string, args map[string]any) (map[string]any, error) {
		calls = append(calls, tool)
		state := "ready"
		switch tool {
		case "compute_target_apply":
			spec := args["spec"].(map[string]any)
			allowed := spec["allowed_apps"].([]string)
			if spec["name"] != target || spec["zero_idle_cost"] != true || len(allowed) != 1 || allowed[0] != "llm" || spec["executor"] != "runpod" {
				t.Fatalf("unexpected Compute spec %v", spec)
			}
			if retiring && !deleted {
				return nil, errors.New("name reserved until deletion is confirmed")
			}
			if id == 0 || deleted {
				id++
			}
			retiring, deleted = false, false
		case "compute_target_delete":
			retiring = true
		case "compute_target_get":
			if retiring {
				state, deleted = "deleted", true
			}
		case "compute_submit":
			if args["target"] != target || retiring {
				t.Fatal("incorrect generation route")
			}
			return workerReply("ok"), nil
		default:
			t.Fatalf("unexpected tool %s", tool)
		}
		if tool != "compute_target_apply" && args["target"] != target {
			t.Fatal("wrong deployment target")
		}
		return map[string]any{"id": id, "name": target, "state": state, "retiring": retiring}, nil
	}}
	f := newComputeFixture(t, p)
	call := func(method, body string, operator bool, want int) map[string]any {
		t.Helper()
		r := httptest.NewRequest(method, "/deployments?target="+target, strings.NewReader(body))
		if operator {
			r.Header.Set("X-Apteva-Operator-ID", "7")
		}
		w := httptest.NewRecorder()
		f.app.handleDeployment(w, r)
		if w.Code != want {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
		}
		var out map[string]any
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	const spec = `{"executor":"runpod","mode":"direct","allowed_apps":["other"]}`
	call("PUT", spec, false, 403)
	call("PUT", `{"name":"other-target"}`, true, 400)
	call("PUT", `{}{}`, true, 400)
	if len(calls) != 0 {
		t.Fatal("invalid request reached Compute")
	}
	first := call("PUT", spec, true, 200)
	call("DELETE", "", true, 200)
	call("PUT", spec, true, 502)
	if gone := call("GET", "", true, 200); gone["state"] != "deleted" {
		t.Fatal(gone)
	}
	second := call("PUT", spec, true, 200)
	if first["id"] == second["id"] || second["state"] != "ready" {
		t.Fatal("reapply returned old target")
	}
	w := f.do(http.MethodPost, "/v1/chat/completions", computeChat)
	if w.Code != 200 || calls[len(calls)-1] != "compute_submit" {
		t.Fatalf("generation: %d %s", w.Code, w.Body.String())
	}
}

func TestDeploymentPublicationPreservesExistingAlias(t *testing.T) {
	f := newComputeFixture(t, &modelComputePlatform{})
	req := httptest.NewRequest("POST", "/public-models", strings.NewReader(`{"name":"qwen-35b","routes":[{"provider":"compute","model":"different-target"}]}`))
	req.Header.Set("If-None-Match", "*")
	w := httptest.NewRecorder()
	f.app.handlePublicModels(w, req)
	if w.Code != http.StatusPreconditionFailed {
		t.Fatalf("publish existing name: %d", w.Code)
	}
	pm, err := dbPublicModelGet(f.ctx.AppDB(), "proj-test", "qwen-35b", true)
	if err != nil || pm == nil || pm.Routes[0].Model != "compute/qwen-35b-chat" {
		t.Fatalf("existing route changed: %v %v", pm, err)
	}
}

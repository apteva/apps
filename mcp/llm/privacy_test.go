package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

const secretText = "ZQ-PRIVATE-7713"

// onDisk moves a fixture from memory to a database file set up as in
// production, and captures the app's logs.
func onDisk(t *testing.T, f *gatewayFixture) (*gatewayFixture, *bytes.Buffer) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "llm.db")
	if _, err := f.ctx.AppDB().Exec(`VACUUM INTO ?`, path); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(30000)&_pragma=foreign_keys(on)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	manifest, err := sdk.ParseManifest([]byte(manifestYAML))
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	f.ctx = sdk.NewAppCtxForTest(manifest, db, f.ctx.Config(), f.ctx.PlatformAPI(), logger)
	if f.events != nil {
		f.ctx.SetEmitter(f.events)
	}
	if err := f.app.OnMount(f.ctx); err != nil {
		t.Fatal(err)
	}
	return f, &logs
}

// textHits lists where the text appears: every column of every table, then
// the raw database and WAL files.
func textHits(t *testing.T, db *sql.DB, text string) []string {
	t.Helper()
	names := []string{}
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	rows.Close()
	var hits []string
	for _, name := range names {
		rows, err := db.Query(`SELECT * FROM "` + name + `"`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			values, ptrs := make([]any, len(cols)), make([]any, len(cols))
			for i := range values {
				ptrs[i] = &values[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			for i, v := range values {
				if strings.Contains(fmt.Sprintf("%s", v), text) {
					hits = append(hits, name+"."+cols[i])
				}
			}
		}
		rows.Close()
	}
	var seq int
	var schema, path string
	if err := db.QueryRow(`PRAGMA database_list`).Scan(&seq, &schema, &path); err != nil {
		t.Fatal(err)
	}
	if path == "" {
		t.Fatal("test database has no file to inspect")
	}
	for _, file := range []string{path, path + "-wal"} {
		b, err := os.ReadFile(file)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if n := bytes.Count(b, []byte(text)); n > 0 {
			hits = append(hits, fmt.Sprintf("file %s x%d", file[len(file)-4:], n))
		}
	}
	return hits
}

func assertNoText(t *testing.T, f *gatewayFixture, logs *bytes.Buffer) {
	t.Helper()
	if hits := textHits(t, f.ctx.AppDB(), secretText); len(hits) > 0 {
		t.Errorf("customer text stored in %v", hits)
	}
	if f.events != nil {
		for _, ev := range f.events.Events() {
			if b, _ := json.Marshal(ev.Data); bytes.Contains(b, []byte(secretText)) {
				t.Errorf("customer text in event %s: %s", ev.Topic, b)
			}
		}
	}
	if strings.Contains(logs.String(), secretText) {
		t.Errorf("customer text in logs: %s", logs)
	}
}

func TestProviderFailuresStoreOnlyCodes(t *testing.T) {
	echo := fmt.Sprintf(`{"error":{"message":"rejected prompt: %s"}}`, secretText)
	chat := func(model string, stream bool) string {
		return fmt.Sprintf(`{"model":%q,"stream":%v,"messages":[{"role":"user","content":%q}]}`, model, stream, secretText)
	}
	fail := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Request-Id", "up-123")
			w.Header().Set("Request-Id", "up-123")
			w.WriteHeader(status)
			io.WriteString(w, echo)
		}
	}
	sse := func(events ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("X-Request-Id", "up-123")
			w.Header().Set("Request-Id", "up-123")
			io.WriteString(w, strings.Join(events, ""))
		}
	}
	token := "data: {\"choices\":[{\"delta\":{\"content\":\"hello there " + secretText + "\"}}]}\n\n"
	anthropicToken := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello there\"}}\n\n"
	anthropicError := "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"" + secretText + "\"}}\n\n"

	for _, tc := range []struct {
		name, path, body string
		upstream         http.HandlerFunc
		code             string
		httpStatus       int
		status           string
		requestID        string
	}{
		{"400", "/v1/chat/completions", chat("openai/m", false), fail(400), codeInvalidRequest, 400, "failed", "up-123"},
		{"401", "/v1/chat/completions", chat("openai/m", false), fail(401), codeAuthFailed, 401, "failed", "up-123"},
		{"429", "/v1/chat/completions", chat("openai/m", false), fail(429), codeRateLimited, 429, "failed", "up-123"},
		{"500", "/v1/chat/completions", chat("openai/m", false), fail(500), codeProviderError, 500, "failed", "up-123"},
		{"503", "/v1/chat/completions", chat("openai/m", false), fail(503), codeUnavailable, 503, "failed", "up-123"},
		{"504", "/v1/chat/completions", chat("openai/m", false), fail(504), codeTimeout, 504, "failed", "up-123"},
		{"malformed reply", "/v1/chat/completions", chat("openai/m", false), func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, secretText) }, codeInvalidResponse, 0, "failed", ""},
		{"dropped connection", "/v1/chat/completions", chat("openai/m", false), func(w http.ResponseWriter, _ *http.Request) {
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
		}, codeUnavailable, 0, "failed", ""},
		{"responses", "/v1/responses", fmt.Sprintf(`{"model":"openai/m","input":%q}`, secretText), fail(500), codeProviderError, 500, "failed", "up-123"},
		{"stream refused", "/v1/chat/completions", chat("openai/m", true), fail(500), codeProviderError, 500, "failed", "up-123"},
		{"stream error before first token", "/v1/chat/completions", chat("openai/m", true), sse("data: " + echo + "\n\n"), codeProviderError, 0, "failed", "up-123"},
		{"stream error after first token", "/v1/chat/completions", chat("openai/m", true), sse(token, "data: "+echo+"\n\n"), codeProviderError, 0, "completed", "up-123"},
		{"malformed stream after first token", "/v1/chat/completions", chat("openai/m", true), sse(token, "data: "+secretText+"\n\n"), codeInvalidResponse, 0, "completed", "up-123"},
		{"anthropic 400", "/v1/chat/completions", chat("anthropic/m", false), fail(400), codeInvalidRequest, 400, "failed", "up-123"},
		{"anthropic stream before first token", "/v1/chat/completions", chat("anthropic/m", true), sse(anthropicError), codeProviderError, 0, "failed", "up-123"},
		{"anthropic stream after first token", "/v1/chat/completions", chat("anthropic/m", true), sse(anthropicToken, anthropicError), codeProviderError, 0, "completed", "up-123"},
		{"embeddings", "/v1/embeddings", fmt.Sprintf(`{"model":"openai/m","input":%q}`, secretText), fail(500), codeProviderError, 500, "failed", "up-123"},
		{"speech", "/v1/audio/speech", fmt.Sprintf(`{"model":"openai/m","voice":"a","input":%q}`, secretText), fail(500), codeProviderError, 500, "failed", "up-123"},
		{"image", "/v1/images/generations", fmt.Sprintf(`{"model":"openai/m","prompt":%q}`, secretText), fail(500), codeProviderError, 500, "failed", "up-123"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, logs := onDisk(t, newGatewayFixture(t, tc.upstream, nil))
			rec := f.do(http.MethodPost, tc.path, tc.body)
			ev := f.lastEvent()
			var details struct {
				Error      string `json:"error"`
				HTTPStatus int    `json:"http_status"`
				Attempts   []struct {
					Error      string `json:"error"`
					HTTPStatus int    `json:"http_status"`
				} `json:"attempts"`
			}
			if err := json.Unmarshal(ev.UsageDetails, &details); err != nil {
				t.Fatal(err)
			}
			if ev.Status != tc.status || len(details.Attempts) != 1 || details.Attempts[0].Error != tc.code || details.Attempts[0].HTTPStatus != tc.httpStatus {
				t.Fatalf("status=%s details=%s response=%d %s", ev.Status, ev.UsageDetails, rec.Code, rec.Body)
			}
			if ev.ProviderRequestID != tc.requestID && !(tc.status == "completed" && tc.requestID == "") {
				t.Errorf("provider_request_id = %q, want %q", ev.ProviderRequestID, tc.requestID)
			}
			if tc.status == "completed" {
				if details.Error != tc.code {
					t.Errorf("partial stream error = %q", details.Error)
				}
			} else {
				for _, topic := range []string{"llm.provider.failed", "llm.usage.recorded", "llm.request.failed"} {
					got := f.events.EventsByTopic(topic)
					if len(got) != 1 {
						t.Fatalf("%s emitted %d times", topic, len(got))
					}
					b, _ := json.Marshal(got[0].Data)
					if !strings.Contains(string(b), `"error":"`+tc.code+`"`) {
						t.Errorf("%s = %s", topic, b)
					}
				}
				for _, action := range []string{"provider.failed", "request.failed"} {
					var message string
					if err := f.ctx.AppDB().QueryRow(`SELECT message FROM audit_logs WHERE action=?`, action).Scan(&message); err != nil || message != tc.code {
						t.Errorf("%s audit message = %q (%v)", action, message, err)
					}
				}
				// Callers of a provider model still get the provider's own words.
				if strings.Contains(tc.name, "400") && !strings.Contains(rec.Body.String(), secretText) {
					t.Errorf("caller lost the provider error: %s", rec.Body)
				}
			}
			assertNoText(t, f, logs)
		})
	}

	t.Run("transcription", func(t *testing.T) {
		f, logs := onDisk(t, newGatewayFixture(t, fail(500), nil))
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		mw.WriteField("model", "openai/m")
		mw.WriteField("prompt", secretText)
		part, _ := mw.CreateFormFile("file", "a.wav")
		part.Write([]byte(secretText))
		mw.Close()
		rec := f.do(http.MethodPost, "/v1/audio/transcriptions", body.String(), "Content-Type", mw.FormDataContentType())
		if ev := f.lastEvent(); rec.Code != 500 || ev.Status != "failed" {
			t.Fatalf("response=%d %s", rec.Code, rec.Body)
		}
		assertNoText(t, f, logs)
	})

	t.Run("failover", func(t *testing.T) {
		f, logs := onDisk(t, newGatewayFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			if bytes.Contains(b, []byte(`"first"`)) {
				fail(500)(w, r)
				return
			}
			chatJSON(w, "fine", 3, 2)
		}), nil))
		if _, err := dbPublicModelUpsert(f.ctx.AppDB(), "proj-test", map[string]any{"name": "pub", "routes": []any{map[string]any{"model": "openai/first"}, map[string]any{"model": "openai/second"}}}); err != nil {
			t.Fatal(err)
		}
		rec := f.do(http.MethodPost, "/v1/chat/completions", chat("pub", false))
		ev := f.lastEvent()
		if rec.Code != 200 || ev.Status != "completed" || !strings.Contains(string(ev.UsageDetails), `"error":"provider_error"`) || !strings.Contains(string(ev.UsageDetails), `"provider_request_id":"up-123"`) {
			t.Fatalf("response=%d details=%s", rec.Code, ev.UsageDetails)
		}
		assertNoText(t, f, logs)
	})
}

type codexPlatform struct{ tk.BasePlatformClient }

func (*codexPlatform) GetConnection(id int64) (*sdk.PlatformConnection, error) {
	return &sdk.PlatformConnection{ID: id, AppSlug: "openai-codex", Status: "active", ProjectID: "proj-test"}, nil
}
func (*codexPlatform) ExecuteIntegrationTool(int64, string, map[string]any) (*sdk.ExecuteResult, error) {
	return &sdk.ExecuteResult{Success: false, Status: 400, Data: json.RawMessage(`{"id":"` + secretText + ` as an id","error":"` + secretText + `"}`)}, nil
}

func TestCodexFailureStoresOnlyCodes(t *testing.T) {
	events := tk.NewEmitRecorder()
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("proj-test"), tk.WithEmitter(events), tk.WithPlatform(&codexPlatform{}))
	app := &App{}
	if err := app.OnMount(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := dbProviderConfigUpsert(ctx.AppDB(), "proj-test", map[string]any{"provider": "openai-codex", "auth_mode": "customer_owned", "connection_id": 7}); err != nil {
		t.Fatal(err)
	}
	f, logs := onDisk(t, &gatewayFixture{t: t, ctx: ctx, app: app, events: events})
	_, err := app.executeChatContext(t.Context(), f.ctx, &TokenIdentity{ProjectID: "proj-test", SubjectType: "tenant", SubjectID: "acme"},
		map[string]any{"model": "openai-codex/m", "messages": []any{map[string]any{"role": "user", "content": secretText}}})
	if err == nil || !strings.Contains(err.Error(), secretText) || !strings.Contains(string(f.lastEvent().UsageDetails), `"error":"invalid_request"`) {
		t.Fatalf("err=%v details=%s", err, f.lastEvent().UsageDetails)
	}
	assertNoText(t, f, logs)
}

func TestComputePromptIsNeverSaved(t *testing.T) {
	body := fmt.Sprintf(`{"model":"qwen-35b","messages":[{"role":"user","content":%q}]}`, secretText)
	for _, tc := range []struct {
		name    string
		restart bool
		reply   func(call int, tool string) (map[string]any, error)
		submits int
		status  string
	}{
		{"success", false, func(int, string) (map[string]any, error) { return workerReply("ok"), nil }, 1, "completed"},
		{"failure", false, func(int, string) (map[string]any, error) { return workerReply("failed"), nil }, 1, "failed"},
		{"submit fails without a restart", false, func(call int, _ string) (map[string]any, error) {
			if call == 1 {
				return nil, errors.New("bad input " + secretText)
			}
			return workerReply("ok"), nil
		}, 2, "completed"},
		{"submit keeps failing", false, func(int, string) (map[string]any, error) { return nil, errors.New("bad input " + secretText) }, 2, "failed"},
		{"restart before job id", true, func(int, string) (map[string]any, error) { return nil, errors.New("bad input " + secretText) }, 1, "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, submits := 0, 0
			p := &modelComputePlatform{call: func(tool string, args map[string]any) (map[string]any, error) {
				calls++
				if tool == "compute_submit" {
					submits++
					if !strings.Contains(string(args["input"].(json.RawMessage)), secretText) {
						t.Error("the worker did not get the prompt")
					}
				}
				return tc.reply(calls, tool)
			}}
			f, logs := onDisk(t, newComputeFixture(t, p))
			f.do(http.MethodPost, "/v1/chat/completions", body)
			assertNoText(t, f, logs)
			app := f.app
			if tc.restart {
				app = &App{}
				if err := app.OnMount(f.ctx); err != nil {
					t.Fatal(err)
				}
			}
			recoverNow := func(shift int) {
				if _, err := f.ctx.AppDB().Exec(`UPDATE compute_requests SET next_check=0,created_at=created_at-?`, shift); err != nil {
					t.Fatal(err)
				}
				if err := app.recoverCompute(t.Context(), f.ctx); err != nil {
					t.Fatal(err)
				}
			}
			recoverNow(0)
			recoverNow(180)
			if got := f.lastEvent().Status; got != tc.status || submits != tc.submits {
				t.Errorf("status=%s submits=%d", got, submits)
			}
			held := 0
			app.computeInputs.Range(func(any, any) bool { held++; return true })
			if held != 0 {
				t.Errorf("%d prompts still in memory", held)
			}
			assertNoText(t, f, logs)
		})
	}
}

func TestAbandonedComputePromptLeavesMemory(t *testing.T) {
	f := newComputeFixture(t, &modelComputePlatform{})
	f.app.computeInputs.Store(int64(1), computeInput{created: time.Now().Add(-3 * time.Minute).Unix()})
	f.app.computeInputs.Store(int64(2), computeInput{created: time.Now().Unix()})
	if err := f.app.recoverCompute(t.Context(), f.ctx); err != nil {
		t.Fatal(err)
	}
	_, old := f.app.computeInputs.Load(int64(1))
	_, fresh := f.app.computeInputs.Load(int64(2))
	if old || !fresh {
		t.Fatalf("old=%v fresh=%v", old, fresh)
	}
}

func TestUpgradeRemovesStoredText(t *testing.T) {
	f, _ := onDisk(t, newGatewayFixture(t, http.NotFoundHandler(), nil))
	db := f.ctx.AppDB()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`DROP TABLE gateway_state`)
	long := strings.Repeat(secretText+" ", 2000)
	for i := range 120 {
		details, _ := json.Marshal(map[string]any{"error": secretText, "cached_input_tokens": 4, "units": map[string]any{"error": 2},
			"attempts": []any{map[string]any{"provider": "openai", "status": "failed", "error": long}, map[string]any{"provider": "x", "status": "completed"}}})
		exec(`INSERT INTO usage_events(project_id,request_id,usage_details_json,status) VALUES('p',?,?,'failed')`, fmt.Sprint("r", i), string(details))
		exec(`INSERT INTO audit_logs(project_id,action,message) VALUES('p',?,?)`, []string{"provider.failed", "request.failed"}[i%2], long)
	}
	exec(`INSERT INTO usage_events(project_id,request_id,usage_details_json) VALUES('p','broken',?)`, `{"error":"`+secretText)
	exec(`INSERT INTO usage_events(project_id,request_id,usage_details_json) VALUES('p','current','{"attempts":[{"error":"timeout"}]}')`)
	exec(`INSERT INTO audit_logs(project_id,action,message) VALUES('p','provider.failed','timeout'),('p','request.denied','quota reached')`)
	exec(`INSERT INTO compute_requests(usage_id,install_id,target,submit_key,input_json,created_at,next_check,prior_attempts) VALUES(9001,1,'t','k',?,0,0,?)`,
		[]byte(long), []byte(`[{"provider":"openai","error":"`+secretText+`"}]`))
	// Rows removed long before the upgrade still leave their bytes behind.
	exec(`INSERT INTO compute_requests(usage_id,install_id,target,submit_key,input_json,created_at,next_check,prior_attempts) VALUES(9002,1,'t','k',?,0,0,'[]')`, []byte(long))
	exec(`DELETE FROM compute_requests WHERE usage_id=9002`)

	for range 2 { // a second start changes nothing
		if err := (&App{httpClient: f.app.httpClient}).OnMount(f.ctx); err != nil {
			t.Fatal(err)
		}
		if err := compactStoredText(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		if hits := textHits(t, db, secretText); len(hits) > 0 {
			t.Fatalf("old text left in %v", hits)
		}
	}
	for _, want := range []struct{ query, value string }{
		{`SELECT usage_details_json FROM usage_events WHERE request_id='r7'`, `{"attempts":[{"provider":"openai","status":"failed"},{"provider":"x","status":"completed"}],"cached_input_tokens":4,"units":{"error":2}}`},
		{`SELECT usage_details_json FROM usage_events WHERE request_id='current'`, `{"attempts":[{"error":"timeout"}]}`},
		{`SELECT message FROM audit_logs WHERE action='provider.failed' ORDER BY id DESC`, `timeout`},
		{`SELECT message FROM audit_logs WHERE action='request.denied'`, `quota reached`},
		{`SELECT COUNT(*) FROM usage_events`, `122`},
		{`SELECT CAST(prior_attempts AS TEXT) FROM compute_requests`, `[{"provider":"openai"}]`},
	} {
		var got string
		if err := db.QueryRow(want.query).Scan(&got); err != nil || got != want.value {
			t.Errorf("%s = %s (%v)", want.query, got, err)
		}
	}
	// A restored pre-upgrade backup is cleaned again.
	exec(`INSERT INTO audit_logs(project_id,action,message) VALUES('p','request.failed',?)`, long)
	if err := scrubStoredText(db); err != nil {
		t.Fatal(err)
	}
	if err := compactStoredText(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if hits := textHits(t, db, secretText); len(hits) > 0 {
		t.Fatalf("restored text left in %v", hits)
	}
}

func TestStoredErrorCodes(t *testing.T) {
	for _, tc := range []struct {
		err    error
		code   string
		status int
	}{
		{context.Canceled, codeCancelled, 0},
		{errClientGone, codeCancelled, 0},
		{&url.Error{Op: "Post", URL: "http://x/" + secretText, Err: context.Canceled}, codeCancelled, 0},
		{&url.Error{Op: "Post", URL: "x", Err: context.DeadlineExceeded}, codeTimeout, 0},
		{context.DeadlineExceeded, codeTimeout, 0},
		{&url.Error{Op: "Post", URL: "x", Err: errors.New(secretText)}, codeUnavailable, 0},
		{io.ErrUnexpectedEOF, codeUnavailable, 0},
		{fmt.Errorf("wrap: %w", providerError(403, secretText)), codeAuthFailed, 403},
		{providerError(529, secretText), codeUnavailable, 529},
		{userError(secretText), codeInvalidRequest, 0},
		{errors.New(secretText), codeUnknown, 0},
	} {
		if got := storedError(tc.err); got.Code != tc.code || got.HTTPStatus != tc.status {
			t.Errorf("%v = %+v", tc.err, got)
		}
	}
	if isRetryableProviderError(invalidResponse("x")) != isRetryableProviderError(providerError(502, "x")) {
		t.Error("retry decision changed")
	}
	rec := httptest.NewRecorder()
	writeGatewayError(rec, invalidResponse("x"))
	if strings.Contains(rec.Body.String(), "code") {
		t.Errorf("stored code reached the caller: %s", rec.Body)
	}
}

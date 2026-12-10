package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

const (
	promptMarker = "PROMPT-MARKER-7f3a91"
	replyMarker  = "REPLY-MARKER-c40e28"
	privateReply = `{"choices":[{"message":{"content":"` + replyMarker + `"}}]}`
)

var privateExecutors = []string{httpExecutor, instancesExecutor, runpodExecutor, runpodDirectExecutor}

type lockedBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}
func (b *lockedBuffer) Info(msg string, kv ...any)  { fmt.Fprintln(b, msg, kv) }
func (b *lockedBuffer) Warn(msg string, kv ...any)  { fmt.Fprintln(b, msg, kv) }
func (b *lockedBuffer) Error(msg string, kv ...any) { fmt.Fprintln(b, msg, kv) }

type privateHarness struct {
	a        *App
	app      *sdk.AppCtx
	executor string
	dir      string
	logs     *lockedBuffer
	events   *tk.EmitRecorder
	mu       sync.Mutex
	mode     string // ok, fail, unknown, block, pending
	sends    int
}

func (h *privateHarness) set(mode string) { h.mu.Lock(); h.mode = mode; h.mu.Unlock() }
func (h *privateHarness) get() string     { h.mu.Lock(); defer h.mu.Unlock(); return h.mode }
func (h *privateHarness) sent() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sends++
	return h.mode
}

func newPrivateHarness(t *testing.T, executor string) *privateHarness {
	t.Helper()
	h := &privateHarness{executor: executor, dir: t.TempDir(), logs: &lockedBuffer{}, events: tk.NewEmitRecorder(), mode: "ok"}
	previous := log.Writer()
	log.SetOutput(h.logs)
	t.Cleanup(func() { log.SetOutput(previous) })
	// Providers echo the prompt in their errors, as real ones do.
	echo := `{"error":"cannot process ` + promptMarker + ` ` + replyMarker + `"}`
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte(promptMarker)) {
			t.Errorf("worker did not receive the prompt: %s", body)
		}
		switch h.sent() {
		case "block":
			<-r.Context().Done()
		case "fail":
			w.WriteHeader(400)
			_, _ = io.WriteString(w, echo)
		case "unknown":
			w.WriteHeader(500)
			_, _ = io.WriteString(w, echo)
		default:
			_, _ = io.WriteString(w, privateReply)
		}
	}))
	t.Cleanup(worker.Close)
	platform := portablePlatform{
		openTunnel: func() int { return worker.Listener.Addr().(*net.TCPAddr).Port },
		runpodTestPlatform: runpodTestPlatform{project: testProject, catalog: runpodDirectCatalog(), execute: func(ctx context.Context, _ int64, tool string, args map[string]any) (*sdk.ExecuteResult, error) {
			mode := h.get()
			if tool != "get_job_status" && tool != "cancel_job" {
				raw, _ := json.Marshal(args)
				if !bytes.Contains(raw, []byte(promptMarker)) {
					t.Errorf("RunPod did not receive the prompt: %s", raw)
				}
				mode = h.sent()
				switch mode {
				case "block":
					<-ctx.Done()
					return nil, ctx.Err()
				case "unknown":
					return runpodReply(500, echo)
				}
				if executor == runpodDirectExecutor {
					if mode == "fail" {
						return runpodReply(400, echo)
					}
					return runpodReply(200, privateReply)
				}
			}
			switch {
			case tool == "cancel_job":
				return runpodReply(200, `{"id":"up-1","status":"CANCELLED","output":`+echo+`}`)
			case mode == "fail":
				return runpodReply(200, `{"id":"up-1","status":"FAILED","output":`+echo+`}`)
			case mode == "pending":
				return runpodReply(200, `{"id":"up-1","status":"IN_QUEUE"}`)
			default:
				return runpodReply(200, `{"id":"up-1","status":"COMPLETED","output":`+privateReply+`}`)
			}
		}},
	}
	var target string
	switch executor {
	case httpExecutor:
		target = fmt.Sprintf(`"executor":"http","url":%q`, worker.URL)
	case instancesExecutor:
		target = `"executor":"instances","instance_id":91,"target_port":8090`
	case runpodExecutor:
		target = `"executor":"runpod","connection_id":41,"endpoint_id":"gpu-a"`
	case runpodDirectExecutor:
		target = `"executor":"runpod","mode":"direct","connection_id":41,"endpoint_id":"gpu-a"`
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(h.dir, "compute.db")+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(30000)&_pragma=foreign_keys(on)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	migrations, err := os.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range migrations {
		applyComputeMigration(t, db, file.Name())
	}
	manifest := (&App{}).Manifest()
	h.app = sdk.NewAppCtxForTest(&manifest, db, sdk.Config{"targets": `[{"name":"document-render",` + target + `,"allowed_apps":["media"]}]`}, platform, h.logs).WithProject(testProject)
	h.app.SetEmitter(h.events)
	h.a = mountPortableTestApp(t, h.app)
	return h
}

func privateArgs(key string) map[string]any {
	return map[string]any{"kind": "invoke", "target": portableTarget, "private": true, "idempotency_key": key, "timeout_s": 60,
		"input": map[string]any{"messages": []any{map[string]any{"role": "user", "content": promptMarker}}}}
}

// hold fills the target's only slot so the next job stays queued.
func (h *privateHarness) hold(t *testing.T) (release func()) {
	t.Helper()
	var id int64
	db := h.app.AppDB()
	if err := db.QueryRow(`INSERT INTO compute_jobs(project_id,kind,command,executor,target,status,phase) VALUES(?,'invoke','','http',?,'running','http_request_sent') RETURNING id`, testProject, portableTarget).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO compute_invocations(job_id,connection_id,endpoint_id,in_flight_limit,request_hash,queue_deadline_ms,next_check_ms) VALUES(?,0,'',1,'',0,9223372036854775807)`, id); err != nil {
		t.Fatal(err)
	}
	return func() { h.exec(t, `DELETE FROM compute_jobs WHERE id=?`, id) }
}

func (h *privateHarness) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := h.app.AppDB().Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func (h *privateHarness) fetch(t *testing.T, id int64) *ComputeJob {
	t.Helper()
	data, err := h.a.toolGet(sdk.WithCaller(t.Context(), testOwner), h.app, map[string]any{"id": id})
	if err != nil {
		t.Fatal(err)
	}
	return data.(map[string]any)["job"].(*ComputeJob)
}

func (h *privateHarness) restart(t *testing.T, clean bool) {
	t.Helper()
	if clean {
		if err := h.a.OnUnmount(h.app); err != nil {
			t.Fatal(err)
		}
	}
	h.a = mountPortableTestApp(t, h.app)
}

// found reports every place people or a disk image could read a marker.
func (h *privateHarness) found(t *testing.T, id int64) []string {
	t.Helper()
	places := map[string][]byte{}
	files, err := os.ReadDir(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if places[file.Name()], err = os.ReadFile(filepath.Join(h.dir, file.Name())); err != nil {
			t.Fatal(err)
		}
	}
	if len(places["compute.db-wal"]) == 0 {
		t.Fatal("the test is not searching a WAL")
	}
	places["events"], _ = json.Marshal(h.events.Events())
	h.logs.mu.Lock()
	places["logs"] = bytes.Clone(h.logs.Bytes())
	h.logs.mu.Unlock()
	for _, path := range []string{"/jobs", fmt.Sprintf("/jobs/%d", id), "/summary"} {
		w, r := httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil)
		switch path {
		case "/jobs":
			h.a.handleJobs(w, r)
		case "/summary":
			h.a.handleSummary(w, r)
		default:
			h.a.handleJob(w, r)
		}
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		places[path] = w.Body.Bytes()
	}
	var hits []string
	for place, data := range places {
		for _, marker := range []string{promptMarker, replyMarker} {
			if bytes.Contains(data, []byte(marker)) {
				hits = append(hits, place+":"+marker)
			}
		}
	}
	return hits
}

func TestPrivateJobsLeaveNoTrace(t *testing.T) {
	stage := func(h *privateHarness, t *testing.T) *ComputeJob {
		h.hold(t)
		return submitInvoke(t, h.a, h.app, privateArgs("job"))
	}
	scenarios := map[string]func(*privateHarness, *testing.T) (*ComputeJob, string){
		"success": func(h *privateHarness, t *testing.T) (*ComputeJob, string) {
			job := submitInvoke(t, h.a, h.app, privateArgs("job"))
			waitStatus(t, h.app, job.ID, statusOK)
			if got := h.fetch(t, job.ID); string(got.Result) != privateReply || got.ResultAvailable == nil || !*got.ResultAvailable || !got.Private {
				t.Fatalf("the owner did not get the reply: %+v", got)
			}
			args := privateArgs("job")
			args["wait_ms"] = 100
			if again := submitInvoke(t, h.a, h.app, args); again.ID != job.ID || string(again.Result) != privateReply {
				t.Fatalf("retry: %+v", again)
			}
			return job, statusOK
		},
		"failure": func(h *privateHarness, t *testing.T) (*ComputeJob, string) {
			h.set("fail")
			return submitInvoke(t, h.a, h.app, privateArgs("job")), statusFailed
		},
		"unknown": func(h *privateHarness, t *testing.T) (*ComputeJob, string) {
			h.set("unknown")
			job := submitInvoke(t, h.a, h.app, privateArgs("job"))
			if h.executor == runpodExecutor {
				return job, statusSubmissionUnknown
			}
			return job, statusOutcomeUnknown
		},
		"cancelled while queued": func(h *privateHarness, t *testing.T) (*ComputeJob, string) {
			job := stage(h, t)
			if _, err := h.a.toolCancel(sdk.WithCaller(t.Context(), testOwner), h.app, map[string]any{"id": job.ID}); err != nil {
				t.Fatal(err)
			}
			return job, statusCancelled
		},
		"queue timeout": func(h *privateHarness, t *testing.T) (*ComputeJob, string) {
			job := stage(h, t)
			h.exec(t, `UPDATE compute_invocations SET queue_deadline_ms=1 WHERE job_id=?`, job.ID)
			tickInvocations(t, h.a, h.app)
			return job, statusFailed
		},
		"execution timeout": func(h *privateHarness, t *testing.T) (*ComputeJob, string) {
			if h.executor == runpodExecutor {
				t.Skip("RunPod enforces the execution timeout")
			}
			h.set("block")
			release := h.hold(t)
			job := submitInvoke(t, h.a, h.app, privateArgs("job"))
			h.exec(t, `UPDATE compute_jobs SET timeout_s=1 WHERE id=?`, job.ID)
			release()
			tickInvocations(t, h.a, h.app)
			return job, statusOutcomeUnknown
		},
		"clean restart before sending": func(h *privateHarness, t *testing.T) (*ComputeJob, string) {
			job := stage(h, t)
			if err := h.a.OnUnmount(h.app); err != nil {
				t.Fatal(err)
			}
			waitStatus(t, h.app, job.ID, statusFailed) // an older release would find it settled
			h.restart(t, false)
			return job, statusFailed
		},
		"crash before sending": func(h *privateHarness, t *testing.T) (*ComputeJob, string) {
			job := stage(h, t)
			h.restart(t, false)
			return job, statusFailed
		},
		"crash while preparing": func(h *privateHarness, t *testing.T) (*ComputeJob, string) {
			job := stage(h, t)
			h.exec(t, `UPDATE compute_jobs SET status='running',phase=? WHERE id=?`, phasePreparing, job.ID)
			h.restart(t, false)
			return job, statusFailed
		},
		"crash while cancelling": func(h *privateHarness, t *testing.T) (*ComputeJob, string) {
			job := stage(h, t)
			h.exec(t, `UPDATE compute_jobs SET status='cancelling',phase=? WHERE id=?`, phasePreparing, job.ID)
			h.restart(t, false)
			return job, statusCancelled
		},
		"crash after sending": func(h *privateHarness, t *testing.T) (*ComputeJob, string) {
			job := stage(h, t)
			phase, want := phaseWorkerSent, statusOutcomeUnknown
			if h.executor == runpodExecutor {
				phase, want = phaseSubmitting, statusSubmissionUnknown
			}
			h.exec(t, `UPDATE compute_jobs SET status='running',phase=? WHERE id=?`, phase, job.ID)
			h.restart(t, false)
			tickInvocations(t, h.a, h.app)
			return job, want
		},
		"restart while sending": func(h *privateHarness, t *testing.T) (*ComputeJob, string) {
			h.set("block")
			job := submitInvoke(t, h.a, h.app, privateArgs("job"))
			await(t, func() (int, bool) { h.mu.Lock(); defer h.mu.Unlock(); return h.sends, h.sends == 1 })
			h.restart(t, true)
			tickInvocations(t, h.a, h.app)
			if h.sends != 1 {
				t.Fatalf("resent: %d", h.sends)
			}
			if h.executor == runpodExecutor {
				return job, statusSubmissionUnknown
			}
			return job, statusOutcomeUnknown
		},
		"result lost in restart": func(h *privateHarness, t *testing.T) (*ComputeJob, string) {
			job := submitInvoke(t, h.a, h.app, privateArgs("job"))
			waitStatus(t, h.app, job.ID, statusOK)
			h.restart(t, true)
			if got := h.fetch(t, job.ID); got.Status != statusOK || got.Result != nil || got.ResultAvailable == nil || *got.ResultAvailable {
				t.Fatalf("a missing reply must be explicit: %+v", got)
			}
			if _, err := h.a.toolSubmit(sdk.WithCaller(t.Context(), testOwner), h.app, privateArgs("job")); err == nil {
				t.Fatal("a key was reused after a restart")
			}
			return job, statusOK
		},
		"RunPod job resumed": func(h *privateHarness, t *testing.T) (*ComputeJob, string) {
			if h.executor != runpodExecutor {
				t.Skip("only RunPod queue jobs resume")
			}
			h.set("pending")
			job := submitInvoke(t, h.a, h.app, privateArgs("job"))
			await(t, func() (string, bool) {
				got, _ := loadInvocation(h.app.AppDB(), job.ID)
				return got.upstreamID, got.upstreamID != ""
			})
			if input := h.a.private.input(job.ID); input != "" {
				t.Fatal("kept the prompt after RunPod accepted it")
			}
			h.restart(t, true)
			h.set("ok")
			h.exec(t, `UPDATE compute_invocations SET next_check_ms=0`)
			tickInvocations(t, h.a, h.app)
			if got := h.fetch(t, job.ID); string(got.Result) != privateReply {
				t.Fatalf("resumed job lost its reply: %+v", got)
			}
			return job, statusOK
		},
		"RunPod job cancelled": func(h *privateHarness, t *testing.T) (*ComputeJob, string) {
			if h.executor != runpodExecutor {
				t.Skip("only RunPod queue jobs cancel after sending")
			}
			h.set("pending")
			job := submitInvoke(t, h.a, h.app, privateArgs("job"))
			await(t, func() (string, bool) {
				got, _ := loadInvocation(h.app.AppDB(), job.ID)
				return got.upstreamID, got.upstreamID != ""
			})
			if _, err := h.a.cancelJob(testProject, job.ID, 0); err != nil {
				t.Fatal(err)
			}
			tickInvocations(t, h.a, h.app)
			return job, statusCancelled
		},
	}
	for _, executor := range privateExecutors {
		for name, run := range scenarios {
			t.Run(executor+"/"+name, func(t *testing.T) {
				h := newPrivateHarness(t, executor)
				job, want := run(h, t)
				waitStatus(t, h.app, job.ID, want)
				if hits := h.found(t, job.ID); len(hits) != 0 {
					t.Fatalf("private text leaked: %v", hits)
				}
				await(t, func() (int, bool) {
					h.a.mu.Lock()
					defer h.a.mu.Unlock()
					return len(h.a.remoteRuns), len(h.a.remoteRuns) == 0
				})
				if want != statusOK && h.a.private.used != 0 {
					t.Fatalf("%d bytes still reserved", h.a.private.used)
				}
			})
		}
	}
}

// The same search must find a normal job, or the test above proves nothing.
func TestPrivateSearchFindsNormalJobs(t *testing.T) {
	for _, executor := range privateExecutors {
		h := newPrivateHarness(t, executor)
		args := privateArgs("job")
		delete(args, "private")
		job := submitInvoke(t, h.a, h.app, args)
		done := waitStatus(t, h.app, job.ID, statusOK)
		hits := strings.Join(h.found(t, job.ID), " ")
		if !strings.Contains(hits, "wal:"+promptMarker) || !strings.Contains(hits, fmt.Sprintf("/jobs/%d:%s", job.ID, replyMarker)) {
			t.Fatalf("%s: search missed a normal job: %s", executor, hits)
		}
		if done.Private || done.ResultAvailable != nil {
			t.Fatalf("a normal job gained private fields: %+v", done)
		}
	}
}

func TestPrivateArgumentsAndOwnership(t *testing.T) {
	h := newPrivateHarness(t, httpExecutor)
	ctx := sdk.WithCaller(t.Context(), testOwner)
	bad := privateArgs("bad")
	bad["private"] = "true"
	for _, args := range []map[string]any{bad, {"command": "true", "private": true}} {
		if _, err := h.a.toolSubmit(ctx, h.app, args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	job := submitInvoke(t, h.a, h.app, privateArgs("job"))
	waitStatus(t, h.app, job.ID, statusOK)
	public := privateArgs("job")
	delete(public, "private")
	changed := privateArgs("job")
	changed["input"] = map[string]any{"messages": []any{"changed"}}
	for _, args := range []map[string]any{public, changed} {
		if _, err := h.a.toolSubmit(ctx, h.app, args); err == nil {
			t.Fatal("a key was reused for a different request")
		}
	}
	other := sdk.WithCaller(t.Context(), &sdk.Caller{ProjectID: testProject, AppInstallID: 99, AppName: "media"})
	data, err := h.a.toolGet(other, h.app, map[string]any{"id": job.ID})
	if err != nil || data.(map[string]any)["found"] != false {
		t.Fatalf("another app read the job: %v %v", data, err)
	}
}

func TestInvokePrivateKind(t *testing.T) {
	for _, executor := range privateExecutors {
		h := newPrivateHarness(t, executor)
		args := privateArgs("job")
		delete(args, "private")
		args["kind"] = "invoke_private"
		data, err := h.a.toolSubmit(sdk.WithCaller(t.Context(), testOwner), h.app, args)
		if err != nil || data.(map[string]any)["accepted"] != true {
			t.Fatalf("%s: %v %v", executor, data, err)
		}
		job := data.(map[string]any)["job"].(*ComputeJob)
		waitStatus(t, h.app, job.ID, statusOK)
		if got := h.fetch(t, job.ID); !got.Private || got.Kind != "invoke" || string(got.Result) != privateReply {
			t.Fatalf("%s: %+v", executor, got)
		}
		// Both spellings are the same request.
		if again := submitInvoke(t, h.a, h.app, privateArgs("job")); again.ID != job.ID {
			t.Fatalf("%s: duplicate job %+v", executor, again)
		}
		if hits := h.found(t, job.ID); len(hits) != 0 {
			t.Fatalf("%s: private text leaked: %v", executor, hits)
		}
		for _, value := range []any{false, nil, "true"} {
			args["private"] = value
			if _, err := h.a.toolSubmit(sdk.WithCaller(t.Context(), testOwner), h.app, args); err == nil {
				t.Fatalf("%s: accepted invoke_private with private=%v", executor, value)
			}
		}
	}
}

func TestPrivateMemoryLimitAndExpiry(t *testing.T) {
	h := newPrivateHarness(t, httpExecutor)
	p := h.a.private
	job := submitInvoke(t, h.a, h.app, privateArgs("first"))
	waitStatus(t, h.app, job.ID, statusOK)
	if p.used != int64(len(privateReply)) {
		t.Fatalf("a finished job must hold only its reply: %d", p.used)
	}

	p.mu.Lock()
	p.used += privateMemoryLimit - privateReplyLimit
	p.mu.Unlock()
	data, err := h.a.toolSubmit(sdk.WithCaller(t.Context(), testOwner), h.app, privateArgs("full"))
	if err != nil || data.(map[string]any)["accepted"] != false || data.(map[string]any)["code"] != "private_memory_full" {
		t.Fatalf("a full memory must be a clear refusal: %v %v", data, err)
	}
	// A key that already has a job is never reported as refused.
	if again := submitInvoke(t, h.a, h.app, privateArgs("first")); again.ID != job.ID {
		t.Fatalf("retry of an accepted job: %+v", again)
	}
	var jobs int
	if err := h.app.AppDB().QueryRow(`SELECT COUNT(*) FROM compute_jobs`).Scan(&jobs); err != nil || jobs != 1 {
		t.Fatalf("a refused job was saved: %d %v", jobs, err)
	}
	p.mu.Lock()
	p.used -= privateMemoryLimit - privateReplyLimit
	p.jobs[job.ID].expires = time.Now()
	p.mu.Unlock()
	if got := h.fetch(t, job.ID); got.Result != nil || *got.ResultAvailable {
		t.Fatalf("an expired reply was returned: %+v", got)
	}
	tickInvocations(t, h.a, h.app)
	if p.used != 0 || len(p.jobs) != 0 {
		t.Fatalf("an expired reply kept its memory: %d", p.used)
	}
	// The refused key works once there is room.
	retry := submitInvoke(t, h.a, h.app, privateArgs("full"))
	waitStatus(t, h.app, retry.ID, statusOK)
}

func TestPrivateTextIsRefusedByTheDatabase(t *testing.T) {
	h := newPrivateHarness(t, runpodExecutor)
	h.hold(t)
	job := submitInvoke(t, h.a, h.app, privateArgs("job"))
	for _, column := range []string{"input_json", "result_json"} {
		// What an older release would run after a rollback.
		if _, err := h.app.AppDB().Exec(`UPDATE compute_invocations SET `+column+`='{}' WHERE job_id=?`, job.ID); err == nil || !strings.Contains(err.Error(), "private job text") {
			t.Fatalf("%s: %v", column, err)
		}
	}
}

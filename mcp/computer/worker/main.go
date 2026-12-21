// The private browser worker is an owned component, never an agent-facing app.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/local"
	"github.com/apteva/apps/mcp/computer/internal/browser/remote"
)

//go:embed apteva.yaml
var manifest []byte

type Worker struct {
	mu                        sync.Mutex
	state, deployment, chrome string
	generation                int64
	capacity                  int
	sessions                  map[string]*session
	calls                     sync.WaitGroup
	drained                   chan struct{}
	cancel                    context.CancelFunc
}
type session struct {
	project, profile string
	browser          *local.Computer
	busy             bool
	last             time.Time
	staged           string
	uploaded         bool
}

func main() {
	if err := isolate(); err != nil {
		log.Fatal("cannot start isolated browser worker: ", err)
	}
	sdk.Run(&Worker{})
}
func (*Worker) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest(manifest)
	if err != nil {
		panic(err)
	}
	return *m
}
func (*Worker) ComponentProtocol() string         { return remote.Protocol }
func (*Worker) Channels() []sdk.ChannelFactory    { return nil }
func (*Worker) Workers() []sdk.Worker             { return nil }
func (*Worker) EventHandlers() []sdk.EventHandler { return nil }
func (w *Worker) OnMount(app *sdk.AppCtx) error {
	w.deployment = os.Getenv("APTEVA_DEPLOYMENT_ID")
	if raw := os.Getenv("APTEVA_DEPLOYMENT_GENERATION"); raw != "" || w.deployment != "" {
		w.generation, _ = strconv.ParseInt(raw, 10, 64)
		if w.generation <= 0 || w.deployment == "" {
			return errors.New("invalid deployment identity")
		}
	}
	w.capacity = 2
	if v := app.Config().Get("max_sessions"); v != "" {
		w.capacity, _ = strconv.Atoi(v)
	}
	if w.capacity < 1 || w.capacity > 16 {
		return errors.New("max_sessions must be between 1 and 16")
	}
	w.state = "standby"
	w.sessions = make(map[string]*session)
	dir := filepath.Join(app.DataDir(), "profiles")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	os.Setenv("APTEVA_LOCAL_CONTEXT_DIR", dir)
	os.Setenv("APTEVA_HEADLESS_BROWSER", "1")
	os.Unsetenv("APTEVA_CHROME_NO_SANDBOX")
	os.Unsetenv("APTEVA_CHROME_FLAGS")
	startup, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	var err error
	w.chrome, err = resolveChrome(startup, app.DataDir(), app.Config().Get("chrome_path"))
	if err != nil {
		return err
	}
	// A binary in PATH does not prove its dependencies or sandbox work.
	probe, err := w.launch(startup, api.DisplaySize{Width: 800, Height: 600})
	if err != nil {
		return fmt.Errorf("browser startup probe: %w", err)
	}
	if err = probe.Close(); err != nil {
		return err
	}
	life, stop := context.WithCancel(context.Background())
	w.cancel = stop
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-life.Done():
				return
			case now := <-ticker.C:
				w.reap(now)
			}
		}
	}()
	return nil
}
func (w *Worker) launch(ctx context.Context, d api.DisplaySize) (*local.Computer, error) {
	return local.NewWithOptionsContext(ctx, d, local.Options{WorkerChrome: w.chrome})
}
func (w *Worker) OnUnmount(*sdk.AppCtx) error {
	if w.cancel != nil {
		w.cancel()
	}
	<-w.startDrain()
	return nil
}
func (w *Worker) MCPTools() []sdk.Tool {
	return []sdk.Tool{{Name: "browser_rpc", HandlerCtx: w.rpc, InputSchema: map[string]any{"type": "object", "properties": map[string]any{"request": map[string]any{"type": "string"}}, "required": []string{"request"}}}}
}
func (w *Worker) rpc(ctx context.Context, app *sdk.AppCtx, args map[string]any) (any, error) {
	raw, _ := args["request"].(string)
	var q remote.Request
	if len(raw) > 2<<20 || json.Unmarshal([]byte(raw), &q) != nil {
		return nil, errors.New("invalid browser request")
	}
	r := remote.Response{Protocol: remote.Protocol}
	err := w.run(ctx, app.CurrentProject(), q, &r)
	r.Failure(err)
	return &r, nil
}
func profileID(project, id string) string {
	if id == "" {
		return ""
	}
	return fmt.Sprintf("profile-%x", sha256.Sum256([]byte(project+"\x00"+id)))
}
func (w *Worker) profileBusy(profile string) bool {
	if profile != "" {
		for _, s := range w.sessions {
			if s.profile == profile {
				return true
			}
		}
	}
	return false
}
func (w *Worker) run(ctx context.Context, project string, q remote.Request, r *remote.Response) error {
	w.mu.Lock()
	if w.state != "active" {
		w.mu.Unlock()
		return errors.New("browser worker is not active")
	}
	w.calls.Add(1)
	defer w.calls.Done()
	switch q.Op {
	case "purge":
		defer w.mu.Unlock()
		id := profileID(project, q.ID)
		if w.profileBusy(id) {
			return errors.New("browser profile is in use")
		}
		var err error
		r.Done, err = local.PurgeContextProfile(id)
		return err
	case "open":
		if q.Options == nil || q.Options.SessionID != "" || q.Options.Proxy != nil && *q.Options.Proxy && q.Options.ExternalProxy == nil ||
			q.Display.Width < 1 || q.Display.Height < 1 || q.Display.Width > 8192 || q.Display.Height > 8192 || q.Display.Width*q.Display.Height > 16777216 {
			w.mu.Unlock()
			return errors.New("invalid remote browser options or viewport")
		}
		profile := profileID(project, q.Options.ContextID)
		if w.profileBusy(profile) {
			w.mu.Unlock()
			return errors.New("browser profile is in use")
		}
		if len(w.sessions) >= w.capacity {
			w.mu.Unlock()
			return errors.New("browser worker at session capacity")
		}
		token := make([]byte, 24)
		if _, err := rand.Read(token); err != nil {
			w.mu.Unlock()
			return err
		}
		id := hex.EncodeToString(token)
		s := &session{profile: profile, project: project, busy: true}
		w.sessions[id] = s
		w.mu.Unlock()
		// Keep the reservation until a failed launch is fully torn down.
		defer func() { w.finish(id, s, r.Session == "") }()
		var err error
		s.browser, err = w.launch(ctx, q.Display)
		if err != nil {
			return err
		}
		defer s.browser.BindRequest(ctx)()
		if q.Diagnostics {
			s.browser.EnablePageDiagnostics()
		}
		opts := *q.Options
		opts.ContextID = profile
		if err = s.browser.OpenSession(opts); err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		r.Active = s.browser.ActiveTabID()
		r.Session = id
		return nil
	}
	s := w.sessions[q.Session]
	if s == nil || s.project != project {
		w.mu.Unlock()
		return api.ErrSessionExpired
	}
	if s.busy {
		w.mu.Unlock()
		return api.BeforeInput(errors.New("remote browser session is busy"))
	}
	s.busy = true
	w.mu.Unlock()
	defer w.finish(q.Session, s, q.Op == "close")
	if q.Op == "close" {
		return nil
	}
	defer s.browser.BindRequest(ctx)()
	err := s.execute(ctx, q, r)
	r.Active = s.browser.ActiveTabID()
	return err
}
func (w *Worker) finish(id string, s *session, closeSession bool) {
	if closeSession {
		s.close()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if closeSession {
		delete(w.sessions, id)
		return
	}
	s.last = time.Now()
	s.busy = false
}
func (s *session) close() {
	s.cleanup()
	if s.browser != nil {
		_ = s.browser.Close()
	}
}
func (w *Worker) reap(now time.Time) {
	w.mu.Lock()
	if w.state != "active" {
		w.mu.Unlock()
		return
	}
	expired := map[string]*session{}
	for id, s := range w.sessions {
		if !s.busy && now.Sub(s.last) > 35*time.Minute {
			s.busy = true
			expired[id] = s
		}
	}
	w.calls.Add(1)
	w.mu.Unlock()
	defer w.calls.Done()
	for id, s := range expired {
		w.finish(id, s, true)
	}
}

// Once admission closes, no new Add can race Wait. Even a disconnected
// control request must leave the worker draining until Chrome has exited.
func (w *Worker) startDrain() chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.state == "draining" || w.state == "inactive" {
		return w.drained
	}
	w.state = "draining"
	done := make(chan struct{})
	w.drained = done
	go func() {
		w.calls.Wait()
		w.mu.Lock()
		sessions := w.sessions
		w.sessions = map[string]*session{}
		w.mu.Unlock()
		for _, s := range sessions {
			s.close()
		}
		w.mu.Lock()
		w.state = "inactive"
		close(done)
		w.mu.Unlock()
	}()
	return done
}
func (w *Worker) HTTPRoutes() []sdk.Route {
	const base = "/_apteva/runtime/app/"
	return []sdk.Route{
		{Method: "GET", Pattern: base + "describe", Handler: func(out http.ResponseWriter, _ *http.Request) {
			reply(out, w.Manifest().Runtime.Package.AppCapabilities)
		}},
		{Method: "GET", Pattern: base + "status", Handler: func(out http.ResponseWriter, _ *http.Request) {
			w.mu.Lock()
			defer w.mu.Unlock()
			reply(out, map[string]any{"deployment_id": w.deployment, "generation": w.generation, "state": w.state, "admitting": w.state == "active", "load": float64(len(w.sessions)) / float64(w.capacity), "sessions": len(w.sessions), "capacity": w.capacity, "browser_ready": w.chrome != ""})
		}},
		{Method: "POST", Pattern: base + "activate", Handler: w.control},
		{Method: "POST", Pattern: base + "drain", Handler: w.control},
	}
}
func reply(out http.ResponseWriter, v any) {
	out.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(out).Encode(v)
}
func (w *Worker) control(out http.ResponseWriter, r *http.Request) {
	if w.deployment != "" {
		var id struct {
			Deployment string `json:"deployment_id"`
			Generation int64  `json:"generation"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(out, r.Body, 4096))
		if dec.Decode(&id) != nil || dec.Decode(new(any)) != io.EOF || id.Deployment != w.deployment || id.Generation != w.generation {
			http.Error(out, "deployment identity mismatch", 409)
			return
		}
	}
	if r.URL.Path == "/_apteva/runtime/app/activate" {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.state == "draining" {
			http.Error(out, "draining", 409)
			return
		}
		w.state = "active"
		reply(out, map[string]bool{"active": true})
		return
	}
	select {
	case <-w.startDrain():
		reply(out, map[string]bool{"drained": true})
	case <-r.Context().Done():
		http.Error(out, "drain incomplete", 409)
	}
}

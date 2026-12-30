package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const protocol = "apteva.mobile/v1"

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type remote struct {
	base   string
	token  string
	client *http.Client
}

func newRemote(raw, token string) (*remote, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname()))) {
		return nil, errors.New("runner_url requires HTTPS or loopback HTTP, without embedded credentials, query or fragment")
	}
	if len(token) < 32 {
		return nil, errors.New("runner_token must contain at least 32 characters")
	}
	return &remote{base: strings.TrimRight(raw, "/"), token: token, client: &http.Client{Timeout: 150 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func (r *remote) request(ctx context.Context, method, path string, body any) ([]byte, error) {
	return r.requestWithin(ctx, r.client.Timeout, method, path, body)
}

func (r *remote) requestWithin(ctx context.Context, limit time.Duration, method, path string, body any) ([]byte, error) {
	var data io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		data = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.base+path, data)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	req.Header.Set("Content-Type", "application/json")
	client := *r.client
	client.Timeout = limit
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, problem("infrastructure_error", "Mobile runner is unreachable")
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 18<<20+1))
	if err != nil {
		return nil, err
	}
	if len(b) > 18<<20 {
		return nil, errors.New("runner response exceeds limit")
	}
	if res.StatusCode >= 300 {
		var failure apiError
		if json.Unmarshal(b, &failure) == nil && failure.Code != "" {
			return nil, &failure
		}
		return nil, problem("infrastructure_error", "Mobile runner rejected request")
	}
	if res.Header.Get("X-Mobile-Protocol") != protocol {
		return nil, problem("infrastructure_error", "Mobile runner protocol mismatch")
	}
	return b, nil
}
func (r *remote) Execute(ctx context.Context, pid, tool string, args map[string]any) (any, error) {
	body := map[string]any{"protocol": protocol, "project_id": pid, "tool": tool, "args": args}
	// Only a shared install sends the phone allow-list. A runner older than
	// 0.13.0 rejects the unknown field, so a shared install fails closed
	// instead of letting the old runner ignore the restriction.
	access := deviceAccessFrom(ctx)
	if access != nil {
		body["allowed_devices"] = access.list()
	}
	limit := r.client.Timeout
	if longLifecycle(tool, args) {
		limit = lifecycleTimeout + time.Minute
	}
	if isFileInstall(tool, args) {
		limit = installLimit + time.Minute
	}
	b, err := r.requestWithin(ctx, limit, "POST", "/v1/call", body)
	if err != nil {
		if access != nil && errorCode(err) == "invalid_argument" && strings.Contains(err.Error(), "invalid runner request") {
			return nil, problem("invalid_configuration", "the Mobile runner is too old for a shared Mobile install; upgrade the runner to Mobile 0.13.0 or later")
		}
		return nil, err
	}
	var v any
	err = json.Unmarshal(b, &v)
	return v, err
}
func (r *remote) Evidence(ctx context.Context, pid, aid string) ([]byte, error) {
	return r.request(ctx, "GET", "/v1/artifacts/"+url.PathEscape(aid)+"?project_id="+url.QueryEscape(pid), nil)
}

// stream fetches a recording from the runner without buffering it.
func (r *remote) stream(ctx context.Context, pid, rid, rangeHeader string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", r.base+"/v1/recordings/"+url.PathEscape(rid)+"/file?project_id="+url.QueryEscape(pid), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	client := *r.client
	client.Timeout = 0 // large videos are bounded by ctx instead
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, problem("infrastructure_error", "Mobile runner is unreachable")
	}
	if res.StatusCode >= 300 {
		defer res.Body.Close()
		var failure apiError
		if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&failure) == nil && failure.Code != "" {
			return nil, &failure
		}
		return nil, problem("infrastructure_error", "Mobile runner rejected the recording request")
	}
	if res.Header.Get("X-Mobile-Protocol") != protocol {
		res.Body.Close()
		return nil, problem("infrastructure_error", "Mobile runner protocol mismatch")
	}
	return res, nil
}
func (e *engine) Evidence(_ context.Context, pid, aid string) ([]byte, error) {
	return e.evidence(pid, aid)
}

func runnerHandler(e *engine, token string) http.Handler {
	mux := http.NewServeMux()
	// /health stays minimal: it is the only route served without the token.
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"status": "ok", "protocol": protocol})
	})
	mux.HandleFunc("/v1/health", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			http.Error(w, "GET required", 405)
			return
		}
		writeJSON(w, e.healthReport(r.Context()))
	})
	mux.HandleFunc("/v1/call", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "POST required", 405)
			return
		}
		var req struct {
			Protocol  string         `json:"protocol"`
			ProjectID string         `json:"project_id"`
			Tool      string         `json:"tool"`
			Args      map[string]any `json:"args"`
			// Sent only by a shared (global) install; absent means unrestricted.
			AllowedDevices *[]string `json:"allowed_devices,omitempty"`
		}
		if readJSON(w, r, &req) != nil {
			writeFailure(w, problem("invalid_argument", "invalid runner request"))
			return
		}
		if req.Protocol != protocol {
			writeFailure(w, problem("invalid_argument", "unsupported protocol"))
			return
		}
		ctx := r.Context()
		if req.AllowedDevices != nil {
			ctx = withDeviceAccess(ctx, accessFromList(*req.AllowedDevices))
		}
		if longLifecycle(req.Tool, req.Args) || isFileInstall(req.Tool, req.Args) {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(installLimit + 30*time.Second))
		}
		v, err := e.Execute(ctx, req.ProjectID, req.Tool, req.Args)
		if err != nil {
			writeFailure(w, err)
			return
		}
		writeJSON(w, v)
	})
	mux.HandleFunc("/v1/stream/", func(w http.ResponseWriter, r *http.Request) {
		sid := strings.TrimPrefix(r.URL.Path, "/v1/stream/")
		// The sidecar forwards the viewer's platform identity; the runner is
		// reachable only with the runner token.
		e.streams.serveViewer(w, r, r.URL.Query().Get("project_id"), sid, r.URL.Query().Get("token"), r.URL.Query().Get("viewer"))
	})
	mux.HandleFunc("/v1/artifacts/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			http.Error(w, "GET required", 405)
			return
		}
		b, err := e.evidence(r.URL.Query().Get("project_id"), strings.TrimPrefix(r.URL.Path, "/v1/artifacts/"))
		if err != nil {
			writeFailure(w, err)
			return
		}
		writePNG(w, b)
	})
	mux.HandleFunc("/v1/recordings/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			http.Error(w, "GET required", 405)
			return
		}
		rid, tail, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v1/recordings/"), "/")
		if tail != "file" {
			writeFailure(w, problem("not_found", "unknown recording path"))
			return
		}
		p, rec, err := e.RecordingFile(r.URL.Query().Get("project_id"), rid)
		if err != nil {
			writeFailure(w, err)
			return
		}
		f, err := os.Open(p)
		if err != nil {
			writeFailure(w, err)
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			writeFailure(w, err)
			return
		}
		w.Header().Set("Content-Type", rec.ContentType)
		w.Header().Set("X-Recording-Name", rec.FileName)
		http.ServeContent(&steadyWriter{ResponseWriter: w, idle: downloadIdle}, r, rec.FileName, info.ModTime(), f)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Mobile-Protocol", protocol)
		if r.URL.Path != "/health" {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
				http.Error(w, "unauthorized", 401)
				return
			}
			if !sameOrigin(r) {
				http.Error(w, "cross-origin requests are not allowed", 403)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

// downloadIdle ends a recording download only when its reader stops reading,
// however long the whole file takes.
var downloadIdle = 60 * time.Second

// steadyWriter moves the server's write deadline forward with every chunk.
type steadyWriter struct {
	http.ResponseWriter
	idle time.Duration
}

func (w *steadyWriter) Write(b []byte) (int, error) {
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(w.idle))
	return w.ResponseWriter.Write(b)
}

func runnerServer(listen string, h http.Handler) *http.Server {
	return &http.Server{Addr: listen, Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 165 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
}

func runRunner(args []string) error {
	flags := flag.NewFlagSet("mobile --runner", flag.ContinueOnError)
	maintenance := flags.Bool("maintenance", false, "enable private local maintenance socket")
	supervisor := flags.String("restart-supervisor", "", "trusted Unix socket for supervised restart drills")
	listen := flags.String("listen", "127.0.0.1:9086", "loopback listen address; expose through an HTTPS reverse proxy or SSH tunnel")
	data := flags.String("data-dir", "", "persistent runner directory (required)")
	appium := flags.String("appium-url", "", "trusted Appium server URL")
	devicesFile := flags.String("devices-file", "", "JSON device inventory file")
	android := flags.String("android-driver", "adb", "adb or appium")
	iosDriver := flags.String("ios-driver", "native", "native (Xcode on this Mac) or appium")
	iosTeam := flags.String("ios-team-id", "", "Apple team ID that signs the native iOS runner (default: from the keychain)")
	artifacts := flags.String("artifact-dir", "", "directory of installable APK/IPA files")
	locks := flags.String("lock-dir", "", "shared hardware lock directory")
	grace := flags.String("offline-grace-seconds", "", "how long a paused session waits for its phone (default 300)")
	viewers := flags.String("max-stream-viewers", "", "live-video viewers per session (default 4)")
	blocked := flags.String("blocked-keycodes", "", "comma-separated Android keycodes refused by key actions (default 26,223,276)")
	cleanSystem := flags.String("clean-system-apps", "", "comma-separated system apps whose data clean may clear when named in clear_data")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if len(flags.Args()) != 0 {
		return errors.New("unexpected runner arguments")
	}
	host, _, err := net.SplitHostPort(*listen)
	if err != nil || !isLoopback(host) {
		return errors.New("runner must listen on loopback; use an authenticated HTTPS reverse proxy or SSH tunnel for remote access")
	}
	token := os.Getenv("APTEVA_MOBILE_RUNNER_TOKEN")
	if len(token) < 32 {
		return errors.New("set APTEVA_MOBILE_RUNNER_TOKEN to at least 32 random characters")
	}
	if *data == "" {
		return errors.New("--data-dir is required")
	}
	if err = os.MkdirAll(*data, 0700); err != nil {
		return err
	}
	var inventory string
	if *devicesFile != "" {
		b, err := os.ReadFile(*devicesFile)
		if err != nil {
			return err
		}
		inventory = string(b)
	}
	db, err := sql.Open("sqlite", filepath.Join(*data, "mobile.db"))
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000;` + migrationSQL); err != nil {
		return err
	}
	rc := runnerConfig{AppiumURL: *appium, DevicesJSON: inventory, AndroidDriver: *android, IOSDriver: *iosDriver, IOSTeamID: *iosTeam, ArtifactDir: *artifacts, LockDir: *locks}
	settings := map[string]string{"offline_grace_seconds": *grace, "max_stream_viewers": *viewers, "blocked_keycodes": *blocked, "clean_system_apps": *cleanSystem}
	if err = operatorSettings(&rc, func(k string) string { return settings[k] }); err != nil {
		return err
	}
	e, err := newEngine(db, *data, newDrivers(rc))
	if err != nil {
		return err
	}
	defer e.Shutdown()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	handler := runnerHandler(e, token)
	if *maintenance {
		l, err := maintenanceListener(*data)
		if err != nil {
			return err
		}
		defer os.Remove(filepath.Dir(l.Addr().String()))
		e.restart.supervisor = *supervisor
		local := runnerServer("", privateHandler(handler))
		defer local.Close()
		log.Printf("Mobile maintenance socket %s", l.Addr())
		go func() {
			if err := local.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("maintenance socket stopped: %v", err)
			}
		}()
	}
	server := runnerServer(*listen, handler)
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(c)
	}()
	err = server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

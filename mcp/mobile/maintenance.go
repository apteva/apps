package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Only the runner's private Unix listener may mark a request. Neither tool
// arguments, project grants, caller_ref nor forwarded headers convey authority.
type maintenanceKey struct{}

func operator(ctx context.Context) bool { return ctx.Value(maintenanceKey{}) == true }
func maintenanceID(sid string) bool     { return strings.HasPrefix(sid, "ses_maint_") }
func diagnostic(tool string, args map[string]any) bool {
	return tool == "mobile_device" && (str(args, "action") == "test_seed" || str(args, "action") == "drill")
}
func privateHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/call" {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), maintenanceKey{}, true)))
	})
}

func maintenanceListener(dir string) (net.Listener, error) {
	// A new 0700 directory also prevents following a stale socket after a crash.
	root, err := os.MkdirTemp(dir, "maintenance-")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(root, "runner.sock")
	l, err := net.Listen("unix", path)
	if err == nil {
		err = os.Chmod(path, 0600)
	}
	if err != nil {
		if l != nil {
			l.Close()
		}
		os.Remove(root)
		return nil, err
	}
	return l, nil
}

type restartControl struct {
	mu         sync.RWMutex // exclude lease creation from the idle check and handoff
	pending    bool
	supervisor string
}

// A trusted external supervisor owns both stopping and restarting the runner.
// Mobile never kills itself or executes a caller-provided command.
func (e *engine) requestRestart(ctx context.Context, s Session, seconds int) error {
	r := &e.restart
	if r.supervisor == "" {
		return problem("unsupported", "no restart supervisor configured")
	}
	if !r.mu.TryLock() {
		return problem("device_busy", "runner is opening another session")
	}
	defer r.mu.Unlock()
	sessions, err := e.allActive()
	if err != nil {
		return err
	}
	if r.pending || len(sessions) != 1 || sessions[0].ID != s.ID {
		return problem("device_busy", "restart requires an exclusive idle runner")
	}
	c, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", r.supervisor)
	if err != nil {
		return problem("unsupported", "restart supervisor unavailable")
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	nonce := id("restart_")
	var ack struct{ Accepted string }
	if json.NewEncoder(c).Encode(map[string]any{"action": "restart", "pid": os.Getpid(), "seconds": seconds, "nonce": nonce}) != nil || json.NewDecoder(c).Decode(&ack) != nil || ack.Accepted != nonce {
		return problem("unsupported", "restart not acknowledged")
	}
	r.pending = true
	return nil
}

func (a androidLifecycle) drill(ctx context.Context, s Session, args map[string]any) (any, error) {
	n, ok := number(args["seconds"])
	if !ok || n < 1 || n > 60 || n != float64(int(n)) {
		return nil, problem("invalid_argument", "seconds must be an integer from 1 to 60")
	}
	seconds := int(n)
	if s.ExpiresAt <= time.Now().Unix()+int64(seconds)+5 {
		return nil, problem("invalid_argument", "renew the maintenance lease before the drill")
	}
	serial, kind := s.Device.UDID, str(args, "kind")
	switch kind {
	case "wifi_off":
		// Capture both edges even for drills shorter than the regular health interval.
		a.health.read(serial)
		if err := a.drivers.ownerOp(ctx, serial, "wifi_off", "ok", seconds, ""); err != nil {
			return nil, err
		}
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			start := time.Now()
			for _, delay := range []time.Duration{350 * time.Millisecond, time.Duration(seconds)*time.Second + 2*time.Second} {
				if sleepCtx(a.ctx, time.Until(start.Add(delay))) != nil {
					return
				}
				a.health.read(serial)
			}
		}()
	case "disconnect":
		d := a.drivers
		if d.cfg.PresenceInterval <= 0 || d.cfg.OfflineGrace > 0 && d.cfg.OfflineGrace <= time.Duration(seconds+1)*time.Second {
			return nil, problem("unsupported", "requires presence monitoring and a longer offline grace period")
		}
		if a.health.refresh(ctx)[serial].state != "device" {
			return nil, problem("device_unavailable", "phone must be online before simulation")
		}
		if _, loaded := d.ignored.LoadOrStore(serial, true); loaded {
			return nil, problem("device_busy", "disconnect already active")
		}
		// Do not tie restoration to the action context, which offline cancels.
		until := time.Now().Add(time.Duration(seconds) * time.Second)
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			a.health.scan()
			sleepCtx(a.ctx, time.Until(until))
			d.ignored.Delete(serial)
			if a.ctx.Err() == nil {
				a.health.scan()
			}
		}()
	case "runner_restart":
		if err := a.requestRestart(ctx, s, seconds); err != nil {
			return nil, err
		}
	default:
		return nil, problem("invalid_argument", "unknown drill")
	}
	return map[string]any{"kind": kind, "seconds": seconds, "scheduled": true, "simulated": kind == "disconnect"}, nil
}

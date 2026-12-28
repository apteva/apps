package main

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Run the actual presence monitor and session API against scripted ADB responses.
func TestMonitoredReboot(t *testing.T) {
	for _, scenario := range []string{"resume", "late transport", "timeout", "stop", "close", "PIN", "ordinary drop", "clean reboot", "clean drop"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			e, s, backend, state := preparedFixture(t)
			args := map[string]any{"action": "reboot", "session_id": s.ID}
			tool := "mobile_device"
			if strings.HasPrefix(scenario, "clean") {
				args["action"] = "clean"
				args["confirm"] = true
				args["policy"] = map[string]any{"reboot_after_clean": true}
			} else if scenario == "ordinary drop" {
				tool = "mobile_action"
				args["action"] = "tap"
				args["x"], args["y"] = 0.5, 0.5
			} else if state.call("clean", false)["clean"] != true {
				t.Fatal("fixture not clean")
			}
			const (
				initial = iota
				missing
				returned
				stale
			)
			var phase atomic.Int32
			var rebooted atomic.Bool
			disconnect := func(ctx context.Context) error {
				phase.Store(missing)
				<-ctx.Done()
				return ctx.Err()
			}
			backend.action = disconnect
			command := e.drivers.command
			e.drivers.command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
				cmd := args[len(args)-1]
				switch {
				case args[0] == "devices":
					switch phase.Load() {
					case missing:
						return []byte("List of devices attached\n"), nil
					case stale:
						phase.CompareAndSwap(stale, returned)
					case returned:
						return []byte("phone device transport_id:2\n"), nil
					}
					return []byte("phone device transport_id:1\n"), nil
				case cmd == healthScript:
					return []byte(samsungHealth), nil
				case scenario == "clean drop" && strings.Contains(cmd, "'pm' 'clear'"):
					return nil, disconnect(ctx)
				case cmd == "reboot":
					rebooted.Store(true)
					if scenario == "late transport" {
						phase.Store(stale)
					} else {
						phase.Store(missing)
					}
				case phase.Load() == missing:
					return nil, context.Canceled
				case scenario == "PIN" && phase.Load() == returned:
					switch {
					case strings.Contains(cmd, "get-started-user-state"):
						return []byte("RUNNING_LOCKED"), nil
					case strings.Contains(cmd, "echo @lock"):
						return []byte("@lock\nCredentialType: PIN\ndisabled=false\nisKeyguardShowing=true\nmWakefulness=Awake\n"), nil
					}
				}
				return command(ctx, name, args...)
			}
			e.drivers.cfg.PresenceInterval = 15 * time.Millisecond
			if scenario == "late transport" {
				e.drivers.cfg.PresenceInterval = time.Minute
			}
			e.health.scan()
			e.health.start()
			limit := 8 * time.Second
			if scenario == "timeout" {
				limit = 500 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), limit)
			defer cancel()
			type result struct {
				out any
				err error
			}
			done := make(chan result, 1)
			go func() { out, err := e.Execute(ctx, "p", tool, args); done <- result{out, err} }()
			if scenario != "late transport" {
				for {
					current, err := e.session("p", s.ID)
					if err != nil {
						t.Fatal(err)
					}
					if current.Status == "paused" {
						break
					}
					if ctx.Err() != nil {
						t.Fatal("never paused")
					}
					time.Sleep(5 * time.Millisecond)
				}
			}
			started := time.Now()
			switch scenario {
			case "stop", "close":
				execute(t, e, "p", "mobile_session", map[string]any{"action": scenario, "session_id": s.ID})
			case "resume", "clean reboot", "PIN":
				phase.Store(returned)
			}
			r := <-done
			e.ops.mu.Lock()
			op := e.ops.ops[s.ID]
			e.ops.mu.Unlock()
			if op != nil {
				t.Fatal("action still registered")
			}
			switch scenario {
			case "timeout":
				if ctx.Err() != context.DeadlineExceeded || errorCode(r.err) != "device_unavailable" || !strings.Contains(r.err.Error(), "did not reconnect after reboot") {
					t.Fatal(r.err)
				}
			case "stop", "close":
				if errorCode(r.err) != "session_stopped" || time.Since(started) > time.Second {
					t.Fatal(r.err)
				}
			case "PIN":
				if errorCode(r.err) != "device_locked" || ctx.Err() != nil {
					t.Fatal(r.err)
				}
			case "ordinary drop", "clean drop":
				if r.err == nil || ctx.Err() != nil || rebooted.Load() {
					t.Fatal("drop did not interrupt action", r)
				}
			default:
				if r.err != nil || !rebooted.Load() {
					t.Fatal(r)
				}
				out := r.out.(map[string]any)
				if scenario == "clean reboot" {
					if out["clean"] != true {
						t.Fatal(out)
					}
				} else if out["ready"] != true || out["session_id"] != s.ID {
					t.Fatal(out)
				}
				current, err := e.session("p", s.ID)
				if err != nil || current.Status != "active" || len(eventsOf(e, "p", "mobile.device.online")) == 0 {
					t.Fatal("returned before monitor resumed session", err)
				}
				if state.call("verify_clean", false)["clean"] != true {
					t.Fatal("not clean after reboot")
				}
			}
		})
	}
}

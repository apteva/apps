package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestManagedDirectBoot(t *testing.T) {
	for _, scenario := range []string{"unlock", "still locked", "clear refused", "missing policy", "disabled USB", "invalid request", "verify locked"} {
		t.Run(scenario, func(t *testing.T) {
			e, s, _, _ := preparedFixture(t)
			original := e.drivers.command
			cleared, unlocked, removed := false, false, false
			polls := 0
			e.drivers.command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
				cmd := args[len(args)-1]
				switch {
				case strings.Contains(cmd, "'status'") && scenario == "missing policy":
					return []byte(`data="mobile_v1_policy_missing"`), nil
				case strings.Contains(cmd, "'clear_lock'"):
					if scenario == "invalid request" || scenario == "verify locked" || scenario == "missing policy" {
						t.Fatal("unauthorized reset")
					}
					if scenario == "clear refused" {
						return []byte(`data="mobile_v1_locked"`), nil
					}
					cleared = true
				case strings.Contains(cmd, "get-started-user-state"):
					polls++
					if !cleared || scenario == "still locked" || polls == 1 {
						return []byte("RUNNING_LOCKED"), nil
					}
					unlocked = true
					return []byte("RUNNING_UNLOCKED"), nil
				case strings.Contains(cmd, "is-user-unlocked"):
					return []byte("false"), nil
				case strings.Contains(cmd, "'account'"):
					if !unlocked {
						t.Fatal("account query before unlock")
					}
					if !removed {
						return []byte("Accounts: 1\nAccount {name=fixture, type=com.google}"), nil
					}
				case strings.Contains(cmd, "'remove_accounts'"):
					if !unlocked {
						t.Fatal("removed accounts before unlock")
					}
					removed = true
				case strings.Contains(cmd, "echo @time"), strings.Contains(cmd, "/sdcard/"), strings.Contains(cmd, "'pm' 'clear'"):
					if !removed {
						t.Fatal("accessed apps or shared storage before account removal")
					}
					if scenario == "disabled USB" {
						out, err := original(ctx, name, args...)
						return []byte(strings.ReplaceAll(string(out), "global adb_enabled=1", "global adb_enabled=0")), err
					}
				}
				return original(ctx, name, args...)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			args := map[string]any{"action": "clean", "session_id": s.ID, "confirm": true}
			if scenario == "invalid request" {
				args["clear_data"] = []any{ownerPackage}
			}
			if scenario == "verify locked" {
				args["action"] = "verify_clean"
			}
			if scenario == "still locked" {
				short, stop := context.WithTimeout(ctx, 150*time.Millisecond)
				defer stop()
				ctx = short
			}
			out, err := e.Execute(ctx, "p", "mobile_device", args)
			if scenario == "unlock" {
				if err != nil || !removed || polls < 2 || out.(map[string]any)["clean"] != true {
					t.Fatal(out, err)
				}
			} else if err == nil {
				t.Fatal("unsafe cleanup accepted", out)
			}
			if scenario == "still locked" && (ctx.Err() == nil || !cleared) {
				t.Fatal("did not wait for unlock")
			}
			if scenario == "clear refused" || scenario == "verify locked" {
				if errorCode(err) != "device_locked" {
					t.Fatal(err)
				}
			}
		})
	}
}

package main

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// phoneRun is the machine's latest reset. Runs share a second: order by rowid.
func phoneRun(t *testing.T, db *sql.DB, machineID int64) *Operation {
	t.Helper()
	op, err := scanOperation(db.QueryRow(operationSelect+` WHERE machine_id=? AND steps_json LIKE '%"device_clean"%' ORDER BY rowid DESC LIMIT 1`, machineID))
	if err != nil {
		t.Fatalf("reset of machine %d: %v", machineID, err)
	}
	return op
}

func releasePhone(t *testing.T, a *App, ctx *sdk.AppCtx, ref string) string {
	t.Helper()
	id := createPhoneTenant(t, a, ctx, ref)
	call(t, a.toolTenantRelease, ctx, map[string]any{"tenant_id": id, "confirm": id})
	return id
}

// resetActions drops what inspect and handover did before the reset.
func resetActions(fm *fakeMobile) string {
	var out []string
	for i, a := range fm.actions {
		if strings.HasPrefix(a, "clean ") {
			for _, x := range fm.actions[i:] {
				if !strings.HasPrefix(x, "baseline_get ") {
					out = append(out, x)
				}
			}
			break
		}
	}
	return strings.Join(out, ",")
}

func TestPhoneResetRebootsInTheSameSession(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	ids := setupPhonePool(t, a, ctx, stub, "android:p1")
	fm := stub.mobile
	if len(fm.reboots) != 0 {
		t.Fatal("inspect must not reboot")
	}
	releasePhone(t, a, ctx, "acct-1")
	m, op := machine(t, db, ids[0]), phoneRun(t, db, ids[0])
	if m.State != MachineAvailable || op.AutoRetries != 0 {
		t.Fatalf("after release = %s (%s), retries %d", m.State, m.StateReason, op.AutoRetries)
	}
	sess := fm.order[len(fm.order)-1]
	if got := resetActions(fm); got != "clean "+sess+",reboot "+sess+",verify_clean "+sess {
		t.Fatalf("reset = %s", got)
	}
	if !fm.sessions[sess].Ended {
		t.Fatal("the reset must close its session")
	}
}

func TestPhoneResetRetriesOnce(t *testing.T) {
	gone := errors.New("did not reconnect after reboot")
	for name, tc := range map[string]struct {
		setup   func(*fakeMobile)
		reboots int
		ok      bool
		reason  string
	}{
		"reboot fails once":  {func(f *fakeMobile) { f.rebootErr = []error{gone} }, 2, true, ""},
		"reboot fails twice": {func(f *fakeMobile) { f.rebootErr = []error{gone, gone} }, 2, false, "did not reconnect"},
		"clean fails once": {func(f *fakeMobile) {
			f.uncleared["com.whatsapp"] = true
			f.onStop = func() { delete(f.uncleared, "com.whatsapp") }
		}, 1, true, ""},
		"clean fails twice": {func(f *fakeMobile) { f.uncleared["com.whatsapp"] = true }, 0, false, "com.whatsapp"},
		"dirty after the first reboot": {func(f *fakeMobile) {
			n := 0
			f.onReboot = func(d string) {
				if n++; n == 1 {
					f.installed[d] = []string{"com.example.back"}
				}
			}
		}, 2, true, ""},
		"dirty after every reboot": {func(f *fakeMobile) {
			f.onReboot = func(d string) { f.installed[d] = []string{"com.example.back"} }
		}, 2, false, "com.example.back"},
	} {
		t.Run(name, func(t *testing.T) {
			stub := newStub()
			a, ctx, db := newTestCtx(t, stub)
			ids := setupPhonePool(t, a, ctx, stub, "android:p1")
			id := createPhoneTenant(t, a, ctx, "acct-1")
			ev := recordEvents(ctx)
			fm := stub.mobile
			before := len(fm.order)
			tc.setup(fm)
			if fm.onStop != nil {
				// The first stop ends the renter's session; heal at the next.
				heal, n := fm.onStop, 0
				fm.onStop = func() {
					if n++; n == 2 {
						heal()
					}
				}
			}
			call(t, a.toolTenantRelease, ctx, map[string]any{"tenant_id": id, "confirm": id})
			m, op := machine(t, db, ids[0]), phoneRun(t, db, ids[0])
			if op.AutoRetries != 1 || len(fm.reboots) != tc.reboots || len(fm.order)-before != 2 {
				t.Fatalf("retries %d, reboots %d, sessions %d; log %+v", op.AutoRetries, len(fm.reboots), len(fm.order)-before, op.Log)
			}
			retrying := 0
			for _, l := range op.Log {
				if l.Result == "retrying" {
					retrying++
				}
			}
			alerts, failed := ev.take("hosting.machine.quarantined"), ev.take("hosting.operation.failed")
			if tc.ok {
				if m.State != MachineAvailable || op.Status != OpSucceeded || rented(t, db, id).Status != TenantReleased || len(alerts)+len(failed) != 0 {
					t.Fatalf("healed reset = %s (%s) run %s, alerts %v %v", m.State, m.StateReason, op.Status, alerts, failed)
				}
			} else if m.State != MachineQuarantined || !strings.Contains(m.StateReason, tc.reason) || op.Status != OpFailed || len(alerts) != 1 || len(failed) != 1 {
				t.Fatalf("failed reset = %s (%s) run %s, alerts %v", m.State, m.StateReason, op.Status, alerts)
			}
			if retrying != 1 {
				t.Fatalf("log = %+v", op.Log)
			}
		})
	}
}

func TestPhoneResetDoesNotRetryWhatCannotHeal(t *testing.T) {
	for name, tc := range map[string]struct {
		setup  func(*fakeMobile)
		reason string
	}{
		"PIN after reboot": {func(f *fakeMobile) {
			f.rebootErr = []error{errors.New("device requires a PIN, pattern or password after reboot")}
		}, "remove it by hand"},
		"session stopped": {func(f *fakeMobile) {
			f.rebootErr = []error{errors.New("the session was stopped while this action ran")}
		}, "someone ended the session"},
		"old Mobile": {func(f *fakeMobile) {
			f.rebootErr = []error{errors.New("device lifecycle action unavailable for this driver or build")}
		}, "0.17.2"},
		"old runner": {func(f *fakeMobile) {
			f.rebootErr = []error{errors.New("action must be baseline_capture, baseline_get, clean, verify_clean or wake")}
		}, "0.17.2"},
		"renter's PIN":      {func(f *fakeMobile) { f.lock["android:p1"] = "secure" }, "lock_changed"},
		"Bluetooth pairing": {func(f *fakeMobile) { f.notUndone["android:p1"] = []string{"bluetooth_bonds_added"} }, "bluetooth_bonds_added"},
	} {
		t.Run(name, func(t *testing.T) {
			stub := newStub()
			a, ctx, db := newTestCtx(t, stub)
			ids := setupPhonePool(t, a, ctx, stub, "android:p1")
			id := createPhoneTenant(t, a, ctx, "acct-1")
			ev := recordEvents(ctx)
			tc.setup(stub.mobile)
			call(t, a.toolTenantRelease, ctx, map[string]any{"tenant_id": id, "confirm": id})
			m, op := machine(t, db, ids[0]), phoneRun(t, db, ids[0])
			if m.State != MachineQuarantined || !strings.Contains(m.StateReason, tc.reason) || op.AutoRetries != 0 || len(ev.take("hosting.machine.quarantined")) != 1 {
				t.Fatalf("%s (%s), retries %d", m.State, m.StateReason, op.AutoRetries)
			}
		})
	}
	// An app Mobile does not allow is a setting to fix, not a dirty phone.
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	ids := setupPhonePool(t, a, ctx, stub, "android:p1")
	phoneProfile(t, a, ctx, map[string]any{"clear_system_apps": []any{"com.android.chrome"}})
	releasePhone(t, a, ctx, "acct-1")
	if op := phoneRun(t, db, ids[0]); op.Status != OpFailed || op.AutoRetries != 0 || !strings.Contains(op.Error, "clean_system_apps") {
		t.Fatalf("refused app: %+v", op)
	}
}

// Hosting restarted mid-reboot finds the session paused: it waits, and the
// wait uses no retry. A phone that never comes back uses its retry, then
// fails.
func TestPhoneResetWaitsWhileTheSessionIsPaused(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	ids := setupPhonePool(t, a, ctx, stub, "android:p1")
	fm := stub.mobile
	paused := errors.New("the phone is offline; the session is paused until it reconnects")
	fm.rebootErr = []error{paused}
	releasePhone(t, a, ctx, "acct-1")
	if op := phoneRun(t, db, ids[0]); op.Status != OpWaiting || op.Current != "device_reboot" || op.AutoRetries != 0 {
		t.Fatalf("paused: %+v", op)
	}
	advanceClock(t, time.Minute)
	_ = a.tick(ctx)
	if m, op := machine(t, db, ids[0]), phoneRun(t, db, ids[0]); m.State != MachineAvailable || op.AutoRetries != 0 {
		t.Fatalf("resumed: %s (%s) retries %d", m.State, m.StateReason, op.AutoRetries)
	}

	for i := 0; i < 100; i++ {
		fm.rebootErr = append(fm.rebootErr, paused)
	}
	releasePhone(t, a, ctx, "acct-2")
	for i := 0; i < 4 && phoneRun(t, db, ids[0]).Status == OpWaiting; i++ {
		advanceClock(t, 16*time.Minute)
		_ = a.tick(ctx)
	}
	if m, op := machine(t, db, ids[0]), phoneRun(t, db, ids[0]); m.State != MachineQuarantined || op.Status != OpFailed || op.AutoRetries != 1 {
		t.Fatalf("never back: %s, run %s retries %d (%s)", m.State, op.Status, op.AutoRetries, op.Error)
	}
}

// A reviewed retry repeats the whole reset with today's steps, also for a run
// that failed before the reboot existed, and may again retry itself once.
func TestReviewedRetryRepeatsTheWholeReset(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	ids := setupPhonePool(t, a, ctx, stub, "android:p1")
	fm := stub.mobile
	fm.stuck["android:p1"] = true
	id := createPhoneTenant(t, a, ctx, "acct-1")
	fm.installed["android:p1"] = []string{"com.example.stubborn"}
	call(t, a.toolTenantRelease, ctx, map[string]any{"tenant_id": id, "confirm": id})
	op := phoneRun(t, db, ids[0])
	if op.Status != OpFailed || op.AutoRetries != 1 {
		t.Fatalf("first: %+v", op)
	}
	if _, err := db.Exec(`UPDATE hosting_operations SET steps_json='["device_stop","device_check","device_open","device_clean","device_verify_clean","device_close"]', step=4 WHERE id=?`, op.ID); err != nil {
		t.Fatal(err)
	}
	for _, s := range fm.sessions { // hours later: Mobile's session expired
		fm.end(s.ID, "expired")
	}
	delete(fm.stuck, "android:p1")
	cleans, reboots := len(fm.cleans), len(fm.reboots)
	call(t, a.toolOperationRetry, ctx, map[string]any{"operation_id": op.ID, "reviewed": true})
	op = phoneRun(t, db, ids[0])
	if m := machine(t, db, ids[0]); m.State != MachineAvailable || op.Status != OpSucceeded || op.AutoRetries != 0 || op.Attempts != 1 ||
		len(fm.cleans) != cleans+1 || len(fm.reboots) != reboots+1 {
		t.Fatalf("after retry: %s (%s) run %+v", m.State, m.StateReason, op)
	}
}

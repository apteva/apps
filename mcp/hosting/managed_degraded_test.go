package main

import (
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	evDegraded  = "hosting.tenant.degraded"
	evRecovered = "hosting.tenant.recovered"
)

type degradedRig struct {
	t    *testing.T
	a    *App
	ctx  *sdk.AppCtx
	db   *sql.DB
	stub *platformStub
	fm   *fakeMobile
	ev   *eventRecorder
	id   string
}

func newDegradedRig(t *testing.T) *degradedRig {
	t.Helper()
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	setupPhonePool(t, a, ctx, stub, "android:p1")
	r := &degradedRig{t: t, a: a, ctx: ctx, db: db, stub: stub, fm: stub.mobile, id: createPhoneTenant(t, a, ctx, "acct-1")}
	r.ev = recordEvents(ctx)
	r.after(0, TenantActive, 0, 0)
	return r
}

// after lets d pass, runs a sweep, and checks the status and new events.
func (r *degradedRig) after(d time.Duration, status string, degraded, recovered int) {
	r.t.Helper()
	advanceClock(r.t, d)
	_ = r.a.tick(r.ctx)
	tn := tenant(r.t, r.db, r.id)
	if tn.Status != status || (tn.DegradedSince != "") != (status == TenantDegraded) {
		r.t.Fatalf("status = %s since %q (%s), want %s", tn.Status, tn.DegradedSince, tn.LastError, status)
	}
	if d, rec := len(r.ev.take(evDegraded)), len(r.ev.take(evRecovered)); d != degraded || rec != recovered {
		r.t.Fatalf("events: %d degraded, %d recovered; want %d, %d", d, rec, degraded, recovered)
	}
}

// Each way a phone can be out of reach: not billable from the first check, one
// event after five minutes, and one when it is over.
func TestDegradedFromTheFirstFailedCheck(t *testing.T) {
	refused := errors.New("Mobile runner is unreachable")
	for name, c := range map[string]struct {
		breakIt, fix func(*degradedRig)
		reason       string
	}{
		"Mobile down":                 {func(r *degradedRig) { r.fm.down = true }, func(r *degradedRig) { r.fm.down = false }, "Mobile cannot be reached"},
		"phone offline":               {func(r *degradedRig) { r.fm.setOnline("android:p1", false) }, func(r *degradedRig) { r.fm.setOnline("android:p1", true) }, "phone offline"},
		"listed as busy while paused": {func(r *degradedRig) { r.fm.liveOn("android:p1").Status = "paused" }, func(r *degradedRig) { r.fm.liveOn("android:p1").Status = "active" }, "paused"},
		"session check unknown":       {func(r *degradedRig) { r.fm.sessionErr = map[string]error{"get": refused} }, func(r *degradedRig) { r.fm.sessionErr = nil }, "could not check"},
		"renew fails":                 {func(r *degradedRig) { r.fm.sessionErr = map[string]error{"renew": refused} }, func(r *degradedRig) { r.fm.sessionErr = nil }, "could not check"},
		"no new session": {func(r *degradedRig) {
			r.fm.end(r.fm.liveOn("android:p1").ID, "expired")
			r.fm.sessionErr = map[string]error{"open": refused}
		}, func(r *degradedRig) { r.fm.sessionErr = nil }, "cannot open a session"},
		"Mobile hangs": {func(r *degradedRig) { r.stub.hangs = map[string]bool{"mobile_devices": true} }, func(r *degradedRig) { r.stub.hangs = nil }, "Mobile cannot be reached"},
	} {
		t.Run(name, func(t *testing.T) {
			old := sweepTimeout
			sweepTimeout = 20 * time.Millisecond
			t.Cleanup(func() { sweepTimeout = old })
			r := newDegradedRig(t)

			// One minute: degraded and back, nobody is told.
			c.breakIt(r)
			r.after(time.Minute, TenantDegraded, 0, 0)
			c.fix(r)
			r.after(time.Minute, TenantActive, 0, 0)

			// Ten minutes: one event, counted from this outage only.
			c.breakIt(r)
			r.after(time.Minute, TenantDegraded, 0, 0)
			r.after(4*time.Minute, TenantDegraded, 0, 0)
			advanceClock(t, 2*time.Minute)
			_ = r.a.tick(r.ctx)
			got := r.ev.take(evDegraded)
			if len(got) != 1 || !strings.Contains(strFromAny(got[0]["reason"]), c.reason) || strFromAny(got[0]["degraded_since"]) == "" {
				t.Fatalf("degraded events = %v", got)
			}
			r.after(4*time.Minute, TenantDegraded, 0, 0)
			c.fix(r)
			r.after(time.Minute, TenantActive, 0, 1)
			r.after(time.Minute, TenantActive, 0, 0)
		})
	}
}

// Unknown after bad is not a recovery, and the delay runs on.
func TestUnknownNeverRecoversATenant(t *testing.T) {
	r := newDegradedRig(t)
	r.fm.setOnline("android:p1", false)
	r.after(time.Minute, TenantDegraded, 0, 0)
	r.fm.setOnline("android:p1", true)
	r.fm.sessionErr = map[string]error{"get": errors.New("connection refused")}
	r.after(3*time.Minute, TenantDegraded, 0, 0)
	r.fm.down = true
	r.after(3*time.Minute, TenantDegraded, 1, 0)
}

// A session of an earlier run gives the customer nothing to use.
func TestDegradedWhileAnEarlierRunHoldsThePhone(t *testing.T) {
	r := newDegradedRig(t)
	if _, err := r.db.Exec(`UPDATE hosting_machines SET device_session_owner=''`); err != nil {
		t.Fatal(err)
	}
	r.after(time.Minute, TenantDegraded, 0, 0)
}

// The outage and its alert survive a Hosting restart, and a suspend in
// between starts a new count.
func TestDegradedStateIsStored(t *testing.T) {
	r := newDegradedRig(t)
	r.fm.setOnline("android:p1", false)
	r.after(time.Minute, TenantDegraded, 0, 0)
	r.a = &App{}
	r.after(6*time.Minute, TenantDegraded, 1, 0)
	r.a = &App{}
	r.after(6*time.Minute, TenantDegraded, 0, 0)
	r.fm.setOnline("android:p1", true)
	call(t, r.a.toolTenantSuspend, r.ctx, map[string]any{"tenant_id": r.id})
	call(t, r.a.toolTenantResume, r.ctx, map[string]any{"tenant_id": r.id})
	r.after(time.Minute, TenantActive, 0, 0)
	r.fm.setOnline("android:p1", false)
	r.after(time.Minute, TenantDegraded, 0, 0)
	r.fm.setOnline("android:p1", true)
	r.after(time.Minute, TenantActive, 0, 0)
}

// A release requested during an outage, or while the sweep waits for Mobile's
// failing answer, is never undone by the sweep.
func TestReleaseDuringAnOutage(t *testing.T) {
	for _, during := range []bool{false, true} {
		r := newDegradedRig(t)
		orig := kickOperation
		t.Cleanup(func() { kickOperation = orig })
		release := func() {
			kickOperation = func(*App, *sdk.AppCtx, string) {}
			if _, _, err := r.a.releaseTenant(r.ctx, map[string]any{"tenant_id": r.id, "confirm": r.id}); err != nil {
				t.Errorf("release: %v", err)
			}
		}
		r.fm.down = true
		if during {
			r.stub.onCall = map[string]func(){"mobile_devices": func() { r.stub.onCall = nil; release() }}
		} else {
			r.after(time.Minute, TenantDegraded, 0, 0)
			release()
		}
		r.after(6*time.Minute, TenantReleasing, 0, 0)
		r.fm.down = false
		kickOperation = orig
		r.after(time.Minute, TenantReleased, 0, 0)
		if m := machine(t, r.db, 1); m.State != MachineAvailable {
			t.Fatalf("phone after release = %s (%s)", m.State, m.StateReason)
		}
	}
}

// Another session on the phone does not end by itself: alert without waiting.
func TestDegradedAlertsAtOnceWhenAnotherSessionHoldsThePhone(t *testing.T) {
	r := newDegradedRig(t)
	r.fm.end(r.fm.liveOn("android:p1").ID, "expired")
	other, err := r.fm.open("android:p1", "someone-else")
	if err != nil {
		t.Fatal(err)
	}
	r.after(time.Minute, TenantDegraded, 1, 0)
	r.fm.end(other.ID, "closed")
	r.after(time.Minute, TenantActive, 0, 1)
}

// A run requested while the sweep waits for Mobile owns the tenant, also
// before it has changed the tenant's status.
func TestDegradedSweepYieldsToAnyRunStartedMeanwhile(t *testing.T) {
	r := newDegradedRig(t)
	r.fm.sessionErr = map[string]error{"get": errors.New("connection refused")}
	r.stub.onCall = map[string]func(){"mobile_session": func() {
		if _, err := r.db.Exec(`INSERT INTO hosting_operations (id, kind, tenant_id, machine_id, status, not_before) VALUES ('op_x', 'suspend', ?, 1, 'waiting', '2999-01-01 00:00:00')`, r.id); err != nil {
			t.Error(err)
		}
	}}
	r.a.refreshDevices(r.ctx)
	if tn := tenant(t, r.db, r.id); tn.Status != TenantActive {
		t.Fatalf("status = %s, the sweep wrote during a run", tn.Status)
	}
}

func TestMigration014KeepsSentAlerts(t *testing.T) {
	db := openTestDB(t)
	applyMigrations(t, db, "013_phone_reset_retry.sql")
	if _, err := db.Exec(`PRAGMA foreign_keys=OFF; INSERT INTO hosting_tenants (id, external_ref, profile_key, backend, slug, owner_email, status) VALUES
		('a', 'a', 'x', 'machine_pool', 'a', 'a@example.com', 'active'), ('d', 'd', 'x', 'machine_pool', 'd', 'd@example.com', 'degraded')`); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("migrations/014_phone_degraded.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(raw)); err != nil {
		t.Fatal(err)
	}
	if a, d := tenant(t, db, "a"), tenant(t, db, "d"); a.degradedAlerted || a.DegradedSince != "" || !d.degradedAlerted || d.DegradedSince == "" {
		t.Fatalf("active %+v degraded %+v", a, d)
	}
}

package main

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// ─── Fake Mobile (as of Mobile 0.17.2, unchanged by Hosting) ─────────────

type fakeSession struct {
	ID, Device, Status, CallerRef, EndReason string
	Ended                                    bool
}

type fakeMobile struct {
	devices    map[string]*mobileDeviceInfo
	sessions   map[string]*fakeSession
	order      []string
	next       int
	baselines  map[string][]string // device → third-party apps at capture
	installed  map[string][]string // device → apps added since
	stuck      map[string]bool     // clean leaves the phone dirty
	uncleared  map[string]bool     // apps whose data clean fails to clear
	apps       []string            // third-party apps a baseline records
	cleans     []map[string]any
	down       bool
	lock       map[string]string   // device → keyguard now: none, swipe, secure, unknown
	baseLock   map[string]string   // device → lock recorded at capture
	users      map[string]int      // device → users on the phone (default 1)
	coverage   int                 // baseline coverage recorded (default 2)
	notUndone  map[string][]string // device → what clean reports it cannot undo
	system     map[string]bool     // Mobile's clean_system_apps
	wakes      []string            // devices woken
	actions    []string            // mobile_device actions, in order
	reboots    []string            // devices rebooted
	rebootErr  []error             // what the next reboots return (nil: fine)
	onReboot   func(device string) // the phone after its restart
	prepared   map[string]bool     // device → enrolled with prepare
	managed    map[string]bool     // device → baseline captured while prepared
	cleanedIn  map[string]string   // device → session of its last clean (prepared phones)
	sessionErr map[string]error    // mobile_session action → what it returns
	helperErr  error               // the management helper stopped working
	onStop     func()              // each mobile_session stop
}

func newFakeMobile(ids ...string) *fakeMobile {
	f := &fakeMobile{devices: map[string]*mobileDeviceInfo{}, sessions: map[string]*fakeSession{}, baselines: map[string][]string{},
		installed: map[string][]string{}, stuck: map[string]bool{}, uncleared: map[string]bool{}, lock: map[string]string{}, baseLock: map[string]string{},
		users: map[string]int{}, coverage: 2, notUndone: map[string][]string{}, system: map[string]bool{},
		prepared: map[string]bool{}, managed: map[string]bool{}, cleanedIn: map[string]string{}}
	for _, id := range ids {
		f.devices[id] = &mobileDeviceInfo{ID: id, Name: "Pixel " + id, Platform: "android", Driver: "adb", State: "ready"}
	}
	return f
}

func (f *fakeMobile) liveOn(device string) *fakeSession {
	for _, id := range f.order {
		if s := f.sessions[id]; s.Device == device && !s.Ended {
			return s
		}
	}
	return nil
}

func (f *fakeMobile) open(device, ref string) (*fakeSession, error) {
	d := f.devices[device]
	if d == nil || !d.online() {
		return nil, errors.New("device_unavailable: no matching device; inspect mobile_devices for setup diagnostics")
	}
	if f.liveOn(device) != nil {
		return nil, errors.New("device_unavailable: device already has an exclusive session")
	}
	f.next++
	s := &fakeSession{ID: fmt.Sprintf("ses_%d", f.next), Device: device, Status: "active", CallerRef: ref}
	f.sessions[s.ID] = s
	f.order = append(f.order, s.ID)
	return s, nil
}

func (f *fakeMobile) end(id, status string) {
	if s := f.sessions[id]; s != nil && !s.Ended {
		s.Ended, s.Status, s.EndReason = true, status, status
	}
}

func (f *fakeMobile) setOnline(device string, online bool) {
	d := f.devices[device]
	d.State = map[bool]string{true: "ready", false: "offline"}[online]
	if s := f.liveOn(device); s != nil {
		s.Status = map[bool]string{true: "active", false: "paused"}[online]
	}
}

func (f *fakeMobile) view(s *fakeSession) map[string]any {
	v := map[string]any{"id": s.ID, "device_id": s.Device, "status": s.Status, "caller_ref": s.CallerRef, "mode": "screen"}
	if s.Ended {
		v["ended_at"] = 1
		v["end_reason"] = s.EndReason
	}
	return v
}

func (f *fakeMobile) handle(tool string, in map[string]any) (any, error) {
	if f.down {
		return nil, errors.New("dial tcp 127.0.0.1:42000: connection refused")
	}
	switch tool {
	case "mobile_devices":
		var list []mobileDeviceInfo
		for _, d := range f.devices {
			list = append(list, *d)
		}
		return map[string]any{"devices": list}, nil
	case "mobile_session":
		sid := strFromAny(in["session_id"])
		s := f.sessions[sid]
		if err := f.sessionErr[strFromAny(in["action"])]; err != nil {
			return nil, err
		}
		switch strFromAny(in["action"]) {
		case "open":
			ns, err := f.open(strFromAny(in["device_id"]), strFromAny(in["caller_ref"]))
			if err != nil {
				return nil, err
			}
			return map[string]any{"session": f.view(ns)}, nil
		case "get":
			if s == nil {
				return nil, errors.New("not_found: session not found")
			}
			return map[string]any{"session": f.view(s)}, nil
		case "renew":
			if s == nil || s.Ended {
				return nil, errors.New("session_inactive: session is closed")
			}
			if s.Status == "paused" {
				return nil, errors.New("device_unavailable: the phone is offline; the session is paused until it reconnects")
			}
			return map[string]any{"session": f.view(s)}, nil
		case "close", "stop":
			if s == nil {
				return nil, errors.New("not_found: session not found")
			}
			f.end(sid, map[string]string{"close": "closed", "stop": "stopped"}[strFromAny(in["action"])])
			if in["action"] == "stop" {
				if f.onStop != nil {
					f.onStop()
				}
				return map[string]any{"stopped": []string{sid}, "count": 1}, nil
			}
			return map[string]any{"session": f.view(s)}, nil
		}
	case "mobile_device":
		s := f.sessions[strFromAny(in["session_id"])]
		if s == nil || s.Ended || s.Status != "active" {
			return nil, errors.New("session_inactive: session is not active")
		}
		dev := s.Device
		f.actions = append(f.actions, strFromAny(in["action"])+" "+s.ID)
		switch strFromAny(in["action"]) {
		case "reboot":
			f.reboots = append(f.reboots, dev)
			if len(f.rebootErr) > 0 {
				err := f.rebootErr[0]
				f.rebootErr = f.rebootErr[1:]
				if err != nil {
					return nil, err
				}
			}
			if f.onReboot != nil {
				f.onReboot(dev)
			}
			return map[string]any{"ready": true, "session_id": s.ID}, nil
		case "baseline_capture":
			f.baselines[dev] = []string{"com.whatsapp", "org.mozilla.firefox"}
			if f.apps != nil {
				f.baselines[dev] = f.apps
			}
			f.managed[dev] = f.prepared[dev]
			delete(f.cleanedIn, dev)
			f.installed[dev] = nil
			f.baseLock[dev] = firstNonEmpty(f.lock[dev], "none")
			return map[string]any{"baseline": f.baselineView(dev)}, nil
		case "baseline_get":
			if _, ok := f.baselines[dev]; !ok {
				return nil, errors.New("not_found: no baseline for this phone; run baseline_capture first")
			}
			return map[string]any{"baseline": f.baselineView(dev)}, nil
		case "wake":
			f.wakes = append(f.wakes, dev)
			switch f.lock[dev] {
			case "secure":
				return nil, errors.New("the phone is locked with a PIN, pattern or password; a person must unlock it")
			case "unknown":
				return nil, errors.New("could not tell whether this phone has a PIN; wake refused")
			}
			return map[string]any{"ok": true, "screen_on": true, "keyguard": firstNonEmpty(f.lock[dev], "none"), "locked": false}, nil
		case "clean":
			if in["confirm"] != true {
				return nil, errors.New("invalid_argument: pass confirm=true")
			}
			f.cleans = append(f.cleans, in)
			if !f.stuck[dev] {
				f.installed[dev] = nil
			}
			cleared := []string{}
			list, _ := in["clear_data"].([]string)
			if len(list) > 50 {
				return nil, errors.New("invalid_argument: clear_data takes at most 50 apps")
			}
			inBaseline := map[string]bool{}
			for _, a := range f.baselines[dev] {
				inBaseline[a] = true
			}
			for _, a := range list {
				if !inBaseline[a] && !f.system[a] {
					return nil, fmt.Errorf("%s is neither a third-party app in the baseline nor in clean_system_apps", a)
				}
			}
			for _, a := range list {
				if !f.uncleared[a] {
					cleared = append(cleared, a)
				}
			}
			if f.managed[dev] {
				f.cleanedIn[dev] = s.ID
			}
			left := f.notUndone[dev]
			if left == nil {
				left = []string{}
			}
			return map[string]any{"uninstalled": []string{}, "data_cleared": cleared, "clean": len(left) == 0, "not_undone": left}, nil
		case "verify_clean":
			var diff []map[string]any
			if f.managed[dev] && f.helperErr != nil {
				return nil, f.helperErr
			}
			if f.managed[dev] && f.cleanedIn[dev] != s.ID {
				diff = append(diff, map[string]any{"kind": "app_data_unverified"})
			}
			for _, a := range f.installed[dev] {
				diff = append(diff, map[string]any{"kind": "app_added", "value": a})
			}
			if now := firstNonEmpty(f.lock[dev], "none"); now != f.baseLock[dev] {
				diff = append(diff, map[string]any{"kind": "lock_changed", "value": now})
			}
			return map[string]any{"clean": len(diff) == 0, "differences": diff}, nil
		}
	}
	return nil, fmt.Errorf("unexpected mobile call %s %v", tool, in)
}

func (f *fakeMobile) baselineView(dev string) map[string]any {
	users := f.users[dev]
	if users == 0 {
		users = 1
	}
	return map[string]any{"apps": f.baselines[dev], "coverage": f.coverage, "lock": f.baseLock[dev], "users": users, "managed": f.managed[dev]}
}

// ─── Helpers ─────────────────────────────────────────────────────────────

// rented reads a tenant the way hosting_tenant_get shows it (with the
// phone's session id when it is the tenant's own).
func rented(t *testing.T, db *sql.DB, id string) *Tenant {
	t.Helper()
	tn := tenant(t, db, id)
	tn.revealSession()
	return tn
}

// setupPhonePool makes a validated, inspected phone pool "phones" with a
// profile "phone" and returns the machine ids.
func setupPhonePool(t *testing.T, a *App, ctx *sdk.AppCtx, stub *platformStub, devices ...string) []int64 {
	t.Helper()
	if stub.mobile == nil {
		stub.mobile = newFakeMobile(devices...)
	}
	call(t, a.toolPoolUpsert, ctx, map[string]any{"key": "phones", "name": "Phones", "managed_by": "mobile"})
	call(t, a.toolPoolSetExecution, ctx, map[string]any{"key": "phones", "enabled": true})
	call(t, a.toolProfileUpsert, ctx, map[string]any{"key": "phone", "backend": "machine_pool", "product_key": "ssh-access", "pool_key": "phones"})
	var ids []int64
	for _, d := range devices {
		id := int64Arg(mapFromAny(call(t, a.toolMachineAdd, ctx, map[string]any{"pool_key": "phones", "device_ref": d})["machine"]), "id")
		call(t, a.toolMachineUpdate, ctx, map[string]any{"machine_id": id, "validated": true, "confirm": fmt.Sprint(id)})
		call(t, a.toolMachineInspect, ctx, map[string]any{"machine_id": id})
		if m := machine(t, ctx.AppDB(), id); m.State != MachineAvailable || m.DeviceSession != "" {
			t.Fatalf("phone %d after inspect = %s (%s), session %q", id, m.State, m.StateReason, m.DeviceSession)
		}
		ids = append(ids, id)
	}
	return ids
}

func lastMobile(stub *platformStub, action string) map[string]any {
	stub.mu.Lock()
	defer stub.mu.Unlock()
	for i := len(stub.calls) - 1; i >= 0; i-- {
		if c := stub.calls[i]; c.App == "mobile" && strFromAny(c.Input["action"]) == action {
			return c.Input
		}
	}
	return nil
}

// ─── Tests ───────────────────────────────────────────────────────────────

func TestPhonePoolEndToEnd(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	ids := setupPhonePool(t, a, ctx, stub, "android:p1", "android:p2")
	fm := stub.mobile
	if len(fm.baselines["android:p1"]) == 0 || fm.liveOn("android:p1") != nil {
		t.Fatalf("inspect must record a baseline and close its session: %v", fm.sessions)
	}
	ev := recordEvents(ctx)

	// Rent: Hosting holds an exclusive session for the customer.
	out := call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "acct-p", "profile": "phone", "owner_email": "p@example.com", "ssh_keys": []any{testKey}})
	id := strArg(mapFromAny(out["tenant"]), "id")
	tn := rented(t, db, id)
	if tn.Status != TenantActive || tn.MachineID != ids[0] || tn.Device == nil || tn.Device.SessionID == "" || tn.Access != nil || tn.SSHUser != "" {
		t.Fatalf("rented phone tenant = %+v device %+v", tn, tn.Device)
	}
	sess := tn.Device.SessionID
	if s := fm.sessions[sess]; s == nil || s.CallerRef != "hosting-tenant:"+id || s.Ended {
		t.Fatalf("session = %+v", s)
	}
	if got := ev.take("hosting.tenant.active"); len(got) != 1 || got[0]["device_ref"] != "android:p1" || got[0]["managed_by"] != "mobile" {
		t.Fatalf("active events = %v", got)
	}
	if _, err := fm.open("android:p1", "someone-else"); err == nil || !strings.Contains(err.Error(), "exclusive") {
		t.Fatalf("another caller opened the rented phone: %v", err)
	}
	if m := machine(t, db, ids[0]); m.State != MachineAssigned || m.DeviceSession != sess {
		t.Fatalf("machine = %s session %q", m.State, m.DeviceSession)
	}

	// Each minute the session is renewed.
	_ = a.tick(ctx)
	if r := lastMobile(stub, "renew"); r == nil || r["session_id"] != sess || r["ttl_seconds"] != float64(deviceSessionTTL) && r["ttl_seconds"] != deviceSessionTTL {
		t.Fatalf("renew = %v", r)
	}

	// Offline: degraded (not billable) at once, the event only after 5 minutes.
	fm.setOnline("android:p1", false)
	_ = a.tick(ctx)
	if got := ev.take("hosting.machine.offline"); len(got) != 1 {
		t.Fatalf("offline events = %v", got)
	}
	if rented(t, db, id).Status != TenantDegraded || len(ev.take("hosting.tenant.degraded")) != 0 {
		t.Fatal("a short drop must degrade the tenant without an event")
	}
	advanceClock(t, 6*time.Minute)
	_ = a.tick(ctx)
	if tn := rented(t, db, id); tn.Status != TenantDegraded || tn.Device.SessionID != sess {
		t.Fatalf("after 6 min offline: %s session %q", tn.Status, tn.Device.SessionID)
	}
	if got := ev.take("hosting.tenant.degraded"); len(got) != 1 || got[0]["reason"] != "phone offline" {
		t.Fatalf("degraded events = %v", got)
	}
	_ = a.tick(ctx)
	if got := ev.take("hosting.tenant.degraded"); len(got) != 0 {
		t.Fatalf("degraded must fire once: %v", got)
	}
	// Suspend works from degraded? Not here: it comes back first.
	fm.setOnline("android:p1", true)
	_ = a.tick(ctx)
	if tn := rented(t, db, id); tn.Status != TenantActive || tn.Device.SessionID != sess {
		t.Fatalf("back online: %s session %q", tn.Status, tn.Device.SessionID)
	}
	if got := ev.take("hosting.tenant.recovered"); len(got) != 1 {
		t.Fatalf("recovered events = %v", got)
	}

	// Mobile ended the session (device_lost): Hosting opens a new one.
	fm.end(sess, "device_lost")
	_ = a.tick(ctx)
	tn = rented(t, db, id)
	if tn.Status != TenantActive || tn.Device.SessionID == "" || tn.Device.SessionID == sess {
		t.Fatalf("after device_lost: %s session %q", tn.Status, tn.Device.SessionID)
	}
	if got := ev.take("hosting.tenant.access_updated"); len(got) != 1 || got[0]["reason"] != "session_reopened" {
		t.Fatalf("access_updated events = %v", got)
	}
	sess = tn.Device.SessionID

	// Someone else took the phone while the session was gone: degraded at once.
	fm.end(sess, "expired")
	foreign, err := fm.open("android:p1", "someone-else")
	if err != nil {
		t.Fatal(err)
	}
	_ = a.tick(ctx)
	if tn := rented(t, db, id); tn.Status != TenantDegraded || !strings.Contains(tn.LastError, "another session") {
		t.Fatalf("phone taken: %s (%s)", tn.Status, tn.LastError)
	}

	// Swap to the other phone; the old one is quarantined.
	callErr(t, a.toolTenantSwap, ctx, map[string]any{"tenant_id": id, "confirm": "nope"}, "confirm must be the tenant id")
	call(t, a.toolTenantSwap, ctx, map[string]any{"tenant_id": id, "confirm": id, "reason": "phone taken"})
	tn = rented(t, db, id)
	if tn.Status != TenantActive || tn.MachineID != ids[1] || tn.Device.DeviceRef != "android:p2" || tn.Device.SessionID == "" {
		t.Fatalf("after swap: %+v device %+v", tn, tn.Device)
	}
	if m := machine(t, db, ids[0]); m.State != MachineQuarantined || m.TenantID != "" {
		t.Fatalf("old phone = %s tenant %q", m.State, m.TenantID)
	}
	if got := ev.take("hosting.tenant.swapped"); len(got) != 1 || got[0]["from_device_ref"] != "android:p1" || got[0]["device_ref"] != "android:p2" {
		t.Fatalf("swapped events = %v", got)
	}
	if got := ev.take("hosting.machine.quarantined"); len(got) != 1 || got[0]["machine_id"] != float64(ids[0]) {
		t.Fatalf("quarantined events = %v", got)
	}

	// Release: the renter installed an app; it is cleaned and verified.
	fm.installed["android:p2"] = []string{"com.example.renter"}
	call(t, a.toolTenantRelease, ctx, map[string]any{"tenant_id": id, "confirm": id})
	if tn := rented(t, db, id); tn.Status != TenantReleased || tn.Device == nil || tn.Device.SessionID != "" {
		t.Fatalf("released tenant = %s device %+v", tn.Status, tn.Device)
	}
	if m := machine(t, db, ids[1]); m.State != MachineAvailable || m.TenantID != "" || m.DeviceSession != "" {
		t.Fatalf("released phone = %s (%s) session %q", m.State, m.StateReason, m.DeviceSession)
	}
	if len(fm.cleans) != 1 || fmt.Sprint(fm.cleans[0]["clear_data"]) != "[com.whatsapp org.mozilla.firefox]" {
		t.Fatalf("clean calls = %v", fm.cleans)
	}
	if fm.liveOn("android:p2") != nil {
		t.Fatal("release must close Hosting's session")
	}

	// The old phone comes back after the other user leaves and a clean.
	fm.end(foreign.ID, "closed")
	call(t, a.toolMachineClean, ctx, map[string]any{"machine_id": ids[0], "confirm": fmt.Sprint(ids[0])})
	if m := machine(t, db, ids[0]); m.State != MachineAvailable {
		t.Fatalf("cleaned phone = %s (%s)", m.State, m.StateReason)
	}
	av := mapFromAny(call(t, a.toolAvailability, ctx, map[string]any{"profile": "phone"})["availability"])
	if av["machines"] != float64(2) {
		t.Fatalf("availability = %v", av)
	}
}

func TestPhoneReleaseLeftDirtyIsQuarantined(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	ids := setupPhonePool(t, a, ctx, stub, "android:p1")
	fm := stub.mobile
	id := strArg(mapFromAny(call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "acct-d", "profile": "phone", "owner_email": "d@example.com"})["tenant"]), "id")
	ev := recordEvents(ctx)
	fm.installed["android:p1"] = []string{"com.example.stubborn"}
	fm.stuck["android:p1"] = true
	call(t, a.toolTenantRelease, ctx, map[string]any{"tenant_id": id, "confirm": id})
	m := machine(t, db, ids[0])
	if m.State != MachineQuarantined || !strings.Contains(m.StateReason, "differs from its baseline") || !strings.Contains(m.StateReason, "com.example.stubborn") {
		t.Fatalf("dirty phone = %s (%s)", m.State, m.StateReason)
	}
	if got := ev.take("hosting.machine.quarantined"); len(got) != 1 {
		t.Fatalf("quarantined events = %v", got)
	}
	if got := ev.take("hosting.operation.failed"); len(got) != 1 || got[0]["step"] != "device_verify_clean" {
		t.Fatalf("failed events = %v", got)
	}
	if av := mapFromAny(call(t, a.toolAvailability, ctx, map[string]any{"profile": "phone"})["availability"]); av["machines"] != float64(0) {
		t.Fatalf("a dirty phone must not be sold: %v", av)
	}
}

func TestPhoneSuspendResumeAndWaitingLine(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	ids := setupPhonePool(t, a, ctx, stub, "android:p1")
	fm := stub.mobile
	first := strArg(mapFromAny(call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "acct-1", "profile": "phone", "owner_email": "1@example.com"})["tenant"]), "id")
	second := strArg(mapFromAny(call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "acct-2", "profile": "phone", "owner_email": "2@example.com"})["tenant"]), "id")
	if rented(t, db, second).Status != TenantWaitingForMachine {
		t.Fatal("second renter must wait for the only phone")
	}
	sess := rented(t, db, first).Device.SessionID
	call(t, a.toolTenantSuspend, ctx, map[string]any{"tenant_id": first})
	if tn := rented(t, db, first); tn.Status != TenantSuspended || tn.Device.SessionID != "" || !fm.sessions[sess].Ended || fm.sessions[sess].Status != "stopped" {
		t.Fatalf("suspended: %s session %q mobile %+v", tn.Status, tn.Device.SessionID, fm.sessions[sess])
	}
	_ = a.tick(ctx)
	if fm.liveOn("android:p1") != nil {
		t.Fatal("the sweep must not hold a suspended tenant's phone")
	}
	call(t, a.toolTenantResume, ctx, map[string]any{"tenant_id": first})
	if tn := rented(t, db, first); tn.Status != TenantActive || tn.Device.SessionID == "" || tn.Device.SessionID == sess {
		t.Fatalf("resumed: %s session %q", tn.Status, tn.Device.SessionID)
	}
	call(t, a.toolTenantRelease, ctx, map[string]any{"tenant_id": first, "confirm": first})
	if tn := rented(t, db, second); tn.Status != TenantActive || tn.MachineID != ids[0] {
		t.Fatalf("waiting renter after release: %s machine %d", tn.Status, tn.MachineID)
	}
}

func TestPhoneBusyAtProvisionWaits(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	setupPhonePool(t, a, ctx, stub, "android:p1")
	fm := stub.mobile
	other, _ := fm.open("android:p1", "tester")
	id := strArg(mapFromAny(call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "acct-b", "profile": "phone", "owner_email": "b@example.com"})["tenant"]), "id")
	if tn := rented(t, db, id); tn.Status != TenantProvisioning {
		t.Fatalf("busy phone: %s", tn.Status)
	}
	fm.end(other.ID, "closed")
	advanceClock(t, time.Minute)
	_ = a.tick(ctx)
	if tn := rented(t, db, id); tn.Status != TenantActive {
		t.Fatalf("after the other session closed: %s (%s)", tn.Status, tn.LastError)
	}
}

func TestPhonePoolRefusals(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	callErr(t, a.toolPoolUpsert, ctx, map[string]any{"key": "droids", "platform": "android"}, "managed_by=mobile")
	callErr(t, a.toolPoolUpsert, ctx, map[string]any{"key": "droids", "managed_by": "mobile", "platform": "macos"}, "platform android")
	callErr(t, a.toolPoolUpsert, ctx, map[string]any{"key": "droids", "managed_by": "robots"}, "managed_by must be")
	ids := setupPhonePool(t, a, ctx, stub, "android:p1")
	stub.mobile.devices["ios:x"] = &mobileDeviceInfo{ID: "ios:x", Platform: "ios", Driver: "xctest", State: "ready"}
	callErr(t, a.toolMachineAdd, ctx, map[string]any{"pool_key": "phones", "device_ref": "android:nope"}, "does not list device")
	callErr(t, a.toolMachineAdd, ctx, map[string]any{"pool_key": "phones", "device_ref": "ios:x"}, "ADB driver only")
	callErr(t, a.toolMachineAdd, ctx, map[string]any{"pool_key": "phones", "device_ref": "android:p1"}, "already a machine")
	callErr(t, a.toolMachineAdd, ctx, map[string]any{"pool_key": "phones"}, "device_ref required")
	callErr(t, a.toolPoolUpsert, ctx, map[string]any{"key": "phones", "platform": "linux"}, "cannot change")
	callErr(t, a.toolMachineUpdate, ctx, map[string]any{"machine_id": ids[0], "public_host": "x.example.com"}, "no SSH endpoint")

	id := strArg(mapFromAny(call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "acct-r", "profile": "phone", "owner_email": "r@example.com"})["tenant"]), "id")
	callErr(t, a.toolTenantRestart, ctx, map[string]any{"tenant_id": id}, "not available for phones")
	callErr(t, a.toolTenantReinstall, ctx, map[string]any{"tenant_id": id, "confirm": id}, "not available for phones")
	callErr(t, a.toolTenantAccessKeysSet, ctx, map[string]any{"tenant_id": id, "ssh_keys": []any{testKey}}, "not available for phones")
	callErr(t, a.toolTenantSwap, ctx, map[string]any{"tenant_id": id, "confirm": id}, "no free phone")

	// Mobile unreachable: phones go off sale without alerts.
	ev := recordEvents(ctx)
	stub.mobile.down = true
	_ = a.tick(ctx)
	if m := machine(t, db, ids[0]); m.Online {
		t.Fatal("phone must be marked offline when Mobile cannot be reached")
	}
	if got := ev.take("hosting.machine.offline"); len(got) != 0 {
		t.Fatalf("no alert when Mobile is down: %v", got)
	}
	stub.mobile.down = false
	_ = a.tick(ctx)
	if got := ev.take("hosting.machine.online"); len(got) != 0 {
		t.Fatalf("no alert when Mobile is back: %v", got)
	}
	if !machine(t, db, ids[0]).Online {
		t.Fatal("phone back online")
	}
}

func TestPhoneHealthAndTenantView(t *testing.T) {
	stub := newStub()
	a, ctx, _ := newTestCtx(t, stub)
	setupPhonePool(t, a, ctx, stub, "android:p1")
	id := strArg(mapFromAny(call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "acct-h", "profile": "phone", "owner_email": "h@example.com"})["tenant"]), "id")
	out := call(t, a.toolTenantHealth, ctx, map[string]any{"tenant_id": id})
	if mapFromAny(out["tenant"])["last_health_status"] != "ok" || mapFromAny(out["device"])["id"] != "android:p1" {
		t.Fatalf("health = %v", out)
	}
	got := mapFromAny(mapFromAny(call(t, a.toolTenantGet, ctx, map[string]any{"tenant_id": id})["tenant"])["device"])
	if got["managed_by"] != "mobile" || got["device_ref"] != "android:p1" || got["session_id"] == "" || got["online"] != true {
		t.Fatalf("tenant device = %v", got)
	}
}

func TestMigration009KeepsMachines(t *testing.T) {
	db := openTestDB(t)
	applyMigrations(t, db, "008_alerts.sql")
	for _, q := range []string{
		`INSERT INTO hosting_pools (key, name, platform, execution_enabled) VALUES ('macs', 'Macs', 'macos', 1)`,
		`INSERT INTO hosting_machines (pool_key, instance_id, name, state, online, validated, public_host, connect_mode) VALUES ('macs', 7, 'm7', 'assigned', 1, 1, 'mac.example.com', 'direct')`,
		`INSERT INTO hosting_products (key, name, runtime_kind) VALUES ('ssh-access', 'SSH', 'ssh_access')`,
		`INSERT INTO hosting_profiles (key, name, backend, product_key, pool_key) VALUES ('mac', 'Mac', 'machine_pool', 'ssh-access', 'macs')`,
		`INSERT INTO hosting_tenants (id, external_ref, profile_key, backend, machine_id, slug, owner_email, status) VALUES ('htn_1', 'a', 'mac', 'machine_pool', 1, 's1', 'a@example.com', 'active')`,
		`UPDATE hosting_machines SET tenant_id='htn_1'`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, f := range []string{"migrations/009_app_managed.sql", "migrations/010_device_session_owner.sql", "migrations/012_admin_access.sql", "migrations/013_phone_reset_retry.sql", "migrations/014_phone_degraded.sql"} {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(raw)); err != nil {
			t.Fatalf("apply %s: %v", f, err)
		}
	}
	m, err := dbMachineGet(db, 1)
	if err != nil || m == nil || m.InstanceID != 7 || m.State != MachineAssigned || m.PublicHost != "mac.example.com" || m.TenantID != "htn_1" || m.ConnectMode != "direct" || m.managed() {
		t.Fatalf("machine after 009 = %+v, %v", m, err)
	}
	p, err := dbPoolGet(db, "macs")
	if err != nil || p == nil || p.ManagedBy != "" || !p.ExecutionEnabled {
		t.Fatalf("pool after 009 = %+v, %v", p, err)
	}
	if tn, _ := dbTenantGet(db, "htn_1"); tn == nil || tn.MachineID != 1 || tn.Device != nil {
		t.Fatalf("tenant after 009 = %+v", tn)
	}
	var fkErrors int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&fkErrors); err != nil || fkErrors != 0 {
		t.Fatalf("foreign key check: %d %v", fkErrors, err)
	}
	if _, err := db.Exec(`INSERT INTO hosting_machines (pool_key, name) VALUES ('macs', 'nothing')`); err == nil {
		t.Fatal("a machine needs an instance or a device")
	}
}

// ─── 2.5.1 review fixes ──────────────────────────────────────────────────

func TestPhoneReleaseClearsEveryBaselineApp(t *testing.T) {
	stub := newStub()
	stub.mobile = newFakeMobile("android:p1")
	for i := 0; i < 120; i++ {
		stub.mobile.apps = append(stub.mobile.apps, fmt.Sprintf("com.example.app%03d", i))
	}
	a, ctx, db := newTestCtx(t, stub)
	ids := setupPhonePool(t, a, ctx, stub, "android:p1")
	fm := stub.mobile
	id := strArg(mapFromAny(call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "acct-c", "profile": "phone", "owner_email": "c@example.com"})["tenant"]), "id")
	call(t, a.toolTenantRelease, ctx, map[string]any{"tenant_id": id, "confirm": id})
	if m := machine(t, db, ids[0]); m.State != MachineAvailable {
		t.Fatalf("phone = %s (%s)", m.State, m.StateReason)
	}
	seen := map[string]bool{}
	var sizes []int
	for _, c := range fm.cleans {
		list := c["clear_data"].([]string)
		sizes = append(sizes, len(list))
		for _, a := range list {
			seen[a] = true
		}
	}
	if fmt.Sprint(sizes) != "[50 50 20]" || len(seen) != 120 {
		t.Fatalf("clean batches = %v, apps cleared %d", sizes, len(seen))
	}

	// An app whose data Mobile does not clear stops the phone from being sold.
	id = strArg(mapFromAny(call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "acct-c2", "profile": "phone", "owner_email": "c@example.com"})["tenant"]), "id")
	fm.uncleared["com.example.app077"] = true
	call(t, a.toolTenantRelease, ctx, map[string]any{"tenant_id": id, "confirm": id})
	if m := machine(t, db, ids[0]); m.State != MachineQuarantined || !strings.Contains(m.StateReason, "com.example.app077") {
		t.Fatalf("phone with data left = %s (%s)", m.State, m.StateReason)
	}
}

func TestPhoneSweepYieldsToReleaseStartedMeanwhile(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	ids := setupPhonePool(t, a, ctx, stub, "android:p1")
	fm := stub.mobile
	id := strArg(mapFromAny(call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "acct-s", "profile": "phone", "owner_email": "s@example.com"})["tenant"]), "id")
	// Degraded, and Mobile has ended Hosting's session: the sweep would
	// recover the tenant and open a new session.
	fm.setOnline("android:p1", false)
	_ = a.tick(ctx)
	advanceClock(t, 6*time.Minute)
	_ = a.tick(ctx)
	if rented(t, db, id).Status != TenantDegraded {
		t.Fatal("setup: tenant should be degraded")
	}
	fm.end(rented(t, db, id).Device.SessionID, "device_lost")
	fm.setOnline("android:p1", true)
	ev := recordEvents(ctx)

	// The release is requested while the sweep waits on Mobile.
	orig := kickOperation
	t.Cleanup(func() { kickOperation = orig })
	fired := false
	stub.onCall = map[string]func(){"mobile_session": func() {
		if fired {
			return
		}
		fired = true
		kickOperation = func(*App, *sdk.AppCtx, string) {}
		if _, _, err := a.releaseTenant(ctx, map[string]any{"tenant_id": id, "confirm": id}); err != nil {
			t.Errorf("release: %v", err)
		}
	}}
	_ = a.tick(ctx)
	stub.onCall = nil
	if !fired {
		t.Fatal("the sweep did not call Mobile")
	}
	if tn := rented(t, db, id); tn.Status != TenantReleasing || tn.Device.SessionID != "" {
		t.Fatalf("tenant after sweep = %s session %q (want releasing, no session)", tn.Status, tn.Device.SessionID)
	}
	if got := ev.take("hosting.tenant.recovered"); len(got) != 0 {
		t.Fatalf("recovered a releasing tenant: %v", got)
	}
	if got := ev.take("hosting.tenant.access_updated"); len(got) != 0 {
		t.Fatalf("handed out a session mid-release: %v", got)
	}
	if s := fm.liveOn("android:p1"); s != nil {
		t.Fatalf("sweep left a session open mid-release: %+v", s)
	}
	if m := machine(t, db, ids[0]); m.DeviceSession != "" && !fm.sessions[m.DeviceSession].Ended {
		t.Fatalf("machine holds a live session mid-release: %q", m.DeviceSession)
	}

	// The release then runs normally.
	kickOperation = orig
	_ = a.tick(ctx)
	if tn := rented(t, db, id); tn.Status != TenantReleased {
		t.Fatalf("release: %s (%s)", tn.Status, tn.LastError)
	}
	if m := machine(t, db, ids[0]); m.State != MachineAvailable {
		t.Fatalf("phone after release = %s (%s)", m.State, m.StateReason)
	}
}

func TestPhoneSwapStopsOldSessionAndYieldsToRuns(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	ids := setupPhonePool(t, a, ctx, stub, "android:p1", "android:p2")
	fm := stub.mobile
	id := strArg(mapFromAny(call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "acct-w", "profile": "phone", "owner_email": "w@example.com"})["tenant"]), "id")
	oldSess := rented(t, db, id).Device.SessionID

	// A run already queued for the tenant: swap refuses.
	orig := kickOperation
	kickOperation = func(*App, *sdk.AppCtx, string) {}
	call(t, a.toolTenantSuspend, ctx, map[string]any{"tenant_id": id})
	kickOperation = orig
	callErr(t, a.toolTenantSwap, ctx, map[string]any{"tenant_id": id, "confirm": id}, "while it is suspending")
	_ = a.tick(ctx)
	call(t, a.toolTenantResume, ctx, map[string]any{"tenant_id": id})
	oldSess = rented(t, db, id).Device.SessionID

	// Mobile is unreachable when the swap happens: the old session is
	// stopped by a run as soon as Mobile answers, not left to expire.
	fm.down = true
	call(t, a.toolTenantSwap, ctx, map[string]any{"tenant_id": id, "confirm": id})
	if fm.sessions[oldSess].Ended {
		t.Fatal("setup: Mobile was down")
	}
	fm.down = false
	advanceClock(t, time.Minute)
	_ = a.tick(ctx)
	if s := fm.sessions[oldSess]; !s.Ended || s.Status != "stopped" {
		t.Fatalf("old session = %+v", s)
	}
	if m := machine(t, db, ids[0]); m.State != MachineQuarantined || m.DeviceSession != "" {
		t.Fatalf("old phone = %s session %q", m.State, m.DeviceSession)
	}
	if tn := rented(t, db, id); tn.Status != TenantActive || tn.MachineID != ids[1] || tn.Device.SessionID == "" {
		t.Fatalf("tenant after swap = %s machine %d session %q", tn.Status, tn.MachineID, tn.Device.SessionID)
	}
}

func TestStaleTenantRequestStartsNothing(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	setupPhonePool(t, a, ctx, stub, "android:p1", "android:p2")
	id := strArg(mapFromAny(call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "acct-x", "profile": "phone", "owner_email": "x@example.com"})["tenant"]), "id")
	stale := tenant(t, db, id)
	call(t, a.toolTenantSwap, ctx, map[string]any{"tenant_id": id, "confirm": id})
	// A release planned on the tenant as read before the swap.
	if _, err := a.enqueueTenantOp(ctx, stale, OpRelease, TenantReleasing, "test"); err == nil || !strings.Contains(err.Error(), "changed while") {
		t.Fatalf("stale release = %v", err)
	}
	if tn := tenant(t, db, id); tn.Status != TenantActive {
		t.Fatalf("tenant = %s", tn.Status)
	}
}

func TestPhoneSessionIDShownOnlyByTenantGet(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	ids := setupPhonePool(t, a, ctx, stub, "android:p1")
	id := strArg(mapFromAny(call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "acct-l", "profile": "phone", "owner_email": "l@example.com"})["tenant"]), "id")
	sess := rented(t, db, id).Device.SessionID
	if sess == "" {
		t.Fatal("setup: no session")
	}
	_ = a.tick(ctx)
	got := call(t, a.toolTenantGet, ctx, map[string]any{"tenant_id": id})
	if mapFromAny(mapFromAny(got["tenant"])["device"])["session_id"] != sess {
		t.Fatalf("tenant_get = %v", got["tenant"])
	}
	for name, out := range map[string]map[string]any{
		"machine_get":  call(t, a.toolMachineGet, ctx, map[string]any{"machine_id": ids[0]}),
		"machine_list": call(t, a.toolMachineList, ctx, map[string]any{}),
		"tenant_list":  call(t, a.toolTenantList, ctx, map[string]any{}),
		"pool_list":    call(t, a.toolPoolList, ctx, map[string]any{}),
		"create_again": call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "acct-l", "profile": "phone", "owner_email": "l@example.com"}),
	} {
		if raw := fmt.Sprint(out); strings.Contains(raw, sess) {
			t.Fatalf("%s leaks the session id: %s", name, raw)
		}
	}
	if raw := fmt.Sprint(got["events"]); strings.Contains(raw, sess) {
		t.Fatalf("events leak the session id: %s", raw)
	}
	// A session Hosting opened for itself (inspect, clean) is never shown.
	if _, err := db.Exec(`UPDATE hosting_machines SET device_session='ses_cleaning', device_session_owner='' WHERE id=?`, ids[0]); err != nil {
		t.Fatal(err)
	}
	got = call(t, a.toolTenantGet, ctx, map[string]any{"tenant_id": id})
	if dev := mapFromAny(mapFromAny(got["tenant"])["device"]); dev["session_id"] != nil || dev["session_held"] != false {
		t.Fatalf("tenant_get shows a session that is not the tenant's: %v", dev)
	}
}

func TestMigration010RecordsRentedPhoneOwner(t *testing.T) {
	db := openTestDB(t)
	applyMigrations(t, db, "009_app_managed.sql")
	for _, q := range []string{
		`INSERT INTO hosting_pools (key, name, platform, managed_by, execution_enabled) VALUES ('phones', 'Phones', 'android', 'mobile', 1)`,
		`INSERT INTO hosting_machines (pool_key, device_ref, device_session, state, tenant_id) VALUES ('phones', 'android:a', 'ses_rented', 'assigned', 'htn_a')`,
		`INSERT INTO hosting_machines (pool_key, device_ref, device_session, state) VALUES ('phones', 'android:b', 'ses_clean', 'cleaning')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, f := range []string{"migrations/010_device_session_owner.sql", "migrations/012_admin_access.sql", "migrations/013_phone_reset_retry.sql", "migrations/014_phone_degraded.sql"} {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := dbMachineGet(db, 1)
	b, _ := dbMachineGet(db, 2)
	if a.DeviceSessionOwner != "htn_a" || b.DeviceSessionOwner != "" {
		t.Fatalf("owners = %q, %q", a.DeviceSessionOwner, b.DeviceSessionOwner)
	}
}

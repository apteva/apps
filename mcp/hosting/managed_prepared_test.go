package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func inspectPhone(t *testing.T, a *App, ctx *sdk.AppCtx, id int64, capture bool) {
	t.Helper()
	call(t, a.toolMachineInspect, ctx, map[string]any{"machine_id": id, "capture_baseline": capture})
}

func TestPreparedPhonePassesInspectAndRents(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	ids := setupPhonePool(t, a, ctx, stub, "android:p1")
	fm := stub.mobile
	if len(fm.cleans) != 0 {
		t.Fatal("inspect must not clean an unprepared phone")
	}
	phoneProfile(t, a, ctx, map[string]any{"require_managed": true})
	fm.prepared["android:p1"] = true
	for _, capture := range []bool{true, false} {
		inspectPhone(t, a, ctx, ids[0], capture)
		if m := machine(t, db, ids[0]); m.State != MachineAvailable {
			t.Fatalf("inspect capture=%t: %s (%s)", capture, m.State, m.StateReason)
		}
	}
	id := createPhoneTenant(t, a, ctx, "acct-1")
	if tn := rented(t, db, id); tn.Status != TenantActive {
		t.Fatalf("rental = %s (%s)", tn.Status, tn.LastError)
	}
	call(t, a.toolTenantSuspend, ctx, map[string]any{"tenant_id": id})
	fm.helperErr = errors.New("managed baseline incomplete, locked or contains accounts") // the renter's own account
	call(t, a.toolTenantResume, ctx, map[string]any{"tenant_id": id})
	if tn := rented(t, db, id); tn.Status != TenantActive {
		t.Fatalf("resume = %s (%s)", tn.Status, tn.LastError)
	}
	fm.helperErr = nil
	call(t, a.toolTenantRelease, ctx, map[string]any{"tenant_id": id, "confirm": id})
	if m := machine(t, db, ids[0]); m.State != MachineAvailable {
		t.Fatalf("release = %s (%s)", m.State, m.StateReason)
	}
}

// Inspect, clean and release are the ways onto the shelf: none may sell an
// unprepared phone, whichever active profile of the pool asks for it.
func TestUnpreparedPhoneIsNeverPutOnSale(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	ids := setupPhonePool(t, a, ctx, stub, "android:p1")
	fm := stub.mobile
	refused := func(what string) {
		t.Helper()
		if m := machine(t, db, ids[0]); m.State != MachineQuarantined || !strings.Contains(m.StateReason, "not prepared") {
			t.Fatalf("%s = %s (%s)", what, m.State, m.StateReason)
		}
	}
	id := createPhoneTenant(t, a, ctx, "acct-1")
	call(t, a.toolProfileUpsert, ctx, map[string]any{"key": "phone-other", "backend": "machine_pool", "product_key": "ssh-access", "pool_key": "phones", "settings": map[string]any{"require_managed": true}})
	ev := recordEvents(ctx)
	call(t, a.toolTenantRelease, ctx, map[string]any{"tenant_id": id, "confirm": id})
	refused("release")
	if tn := rented(t, db, id); tn.Status != TenantReleased || machine(t, db, ids[0]).TenantID != "" {
		t.Fatalf("the renter's release must complete: %s", tn.Status)
	}
	if len(ev.take("hosting.machine.quarantined")) != 1 || len(ev.take("hosting.tenant.released")) != 1 {
		t.Fatal("release must report both the release and the quarantine")
	}
	if len(fm.cleans) != 1 {
		t.Fatalf("the returned phone must be cleaned once before it is refused: %d", len(fm.cleans))
	}
	inspectPhone(t, a, ctx, ids[0], false)
	refused("inspect")
	inspectPhone(t, a, ctx, ids[0], true)
	refused("inspect with capture")
	call(t, a.toolMachineClean, ctx, map[string]any{"machine_id": ids[0], "confirm": fmt.Sprint(ids[0])})
	refused("clean")

	fm.prepared["android:p1"] = true
	inspectPhone(t, a, ctx, ids[0], true)
	if m := machine(t, db, ids[0]); m.State != MachineAvailable {
		t.Fatalf("after prepare = %s (%s)", m.State, m.StateReason)
	}
}

// Phones on sale before the setting, or whose helper broke since, are caught
// when somebody rents one.
func TestRentalChecksThatThePhoneIsPrepared(t *testing.T) {
	for name, breakIt := range map[string]func(*fakeMobile){
		"never prepared": func(f *fakeMobile) { delete(f.managed, "android:p1") },
		"helper gone":    func(f *fakeMobile) { f.helperErr = errors.New("managed helper missing or unavailable") },
	} {
		for _, unlocked := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s lock check %t", name, unlocked), func(t *testing.T) {
				stub := newStub()
				stub.mobile = newFakeMobile("android:p1")
				stub.mobile.prepared["android:p1"] = true
				a, ctx, db := newTestCtx(t, stub)
				ids := setupPhonePool(t, a, ctx, stub, "android:p1")
				phoneProfile(t, a, ctx, map[string]any{"require_managed": true, "require_unlocked_handover": unlocked})
				ev := recordEvents(ctx)
				breakIt(stub.mobile)
				id := createPhoneTenant(t, a, ctx, "acct-1")
				if tn := rented(t, db, id); tn.Status != TenantFailed || !strings.Contains(tn.LastError, "phone_not_prepared") {
					t.Fatalf("tenant = %s (%s)", tn.Status, tn.LastError)
				}
				if m := machine(t, db, ids[0]); m.State != MachineQuarantined || stub.mobile.liveOn("android:p1") != nil {
					t.Fatalf("phone = %s, session %v", m.State, stub.mobile.liveOn("android:p1"))
				}
				if got := ev.take("hosting.tenant.handover_failed"); len(got) != 1 || got[0]["reason"] != "phone_not_prepared" {
					t.Fatalf("handover_failed = %v", got)
				}
				if got := ev.take("hosting.machine.quarantined"); len(got) != 1 {
					t.Fatalf("quarantined = %v", got)
				}
			})
		}
	}
}

func TestUnpreparedPhoneMovesRenterToPreparedOne(t *testing.T) {
	stub := newStub()
	stub.mobile = newFakeMobile("android:p1", "android:p2")
	stub.mobile.prepared["android:p2"] = true
	a, ctx, db := newTestCtx(t, stub)
	ids := setupPhonePool(t, a, ctx, stub, "android:p1", "android:p2")
	phoneProfile(t, a, ctx, map[string]any{"require_managed": true})
	id := createPhoneTenant(t, a, ctx, "acct-1")
	if tn := rented(t, db, id); tn.Status != TenantActive || tn.MachineID != ids[1] {
		t.Fatalf("tenant = %s on %d (%s)", tn.Status, tn.MachineID, tn.LastError)
	}
	if m := machine(t, db, ids[0]); m.State != MachineQuarantined {
		t.Fatalf("unprepared phone = %s", m.State)
	}
}

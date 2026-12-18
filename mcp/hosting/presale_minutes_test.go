package main

import (
	"fmt"
	"regexp"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

var isoUTC = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$`)

// addMac brings one more Mac online in pool macs (validated and inspected),
// which serves the oldest waiting tenant.
func addMac(t *testing.T, a *App, ctx *sdk.AppCtx, stub *platformStub, i int) int64 {
	t.Helper()
	instID := int64(100 + i)
	stub.addInstance(instID, "macos", "ready")
	out := call(t, a.toolMachineAdd, ctx, map[string]any{"pool_key": "macs", "instance_id": instID, "serial": fmt.Sprintf("SER%d", i), "management_user": "admin"})
	id := int64Arg(mapFromAny(out["machine"]), "id")
	call(t, a.toolMachineUpdate, ctx, map[string]any{"machine_id": id, "validated": true, "confirm": fmt.Sprint(id)})
	call(t, a.toolMachineInspect, ctx, map[string]any{"machine_id": id})
	return id
}

func macProfile(extra map[string]any) map[string]any {
	out := map[string]any{"key": "mac-m4", "backend": "machine_pool", "product_key": "ssh-access", "pool_key": "macs"}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func orderMac(t *testing.T, a *App, ctx *sdk.AppCtx, ref string) string {
	t.Helper()
	return strArg(mapFromAny(call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": ref, "profile": "mac-m4", "owner_email": ref + "@example.com", "ssh_keys": testKey})["tenant"]), "id")
}

func TestPresaleMinutesDueDateAndTimelyAlert(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	setupMacPool(t, a, ctx, stub, 0)
	call(t, a.toolProfileUpsert, ctx, macProfile(map[string]any{"presale_ready_minutes": float64(120)}))
	ev := recordEvents(ctx)
	ordered := now()
	id := orderMac(t, a, ctx, "acct-m")

	got := mapFromAny(call(t, a.toolTenantGet, ctx, map[string]any{"tenant_id": id})["tenant"])
	due := strFromAny(got["due_at"])
	if !isoUTC.MatchString(due) {
		t.Fatalf("due_at = %q, want ISO 8601 UTC", due)
	}
	if d, _ := time.Parse(time.RFC3339, due); d.Sub(ordered) < 119*time.Minute || d.Sub(ordered) > 121*time.Minute {
		t.Fatalf("due_at = %s, ordered %s", due, ordered.UTC().Format(time.RFC3339))
	}

	advanceClock(t, 119*time.Minute)
	_ = a.tick(ctx)
	if got := ev.take("hosting.tenant.stuck"); len(got) != 0 {
		t.Fatalf("stuck before due_at: %v", got)
	}
	advanceClock(t, 2*time.Minute) // one tick after due_at
	_ = a.tick(ctx)
	_ = a.tick(ctx)
	stuck := ev.take("hosting.tenant.stuck")
	if len(stuck) != 1 || stuck[0]["reason"] != "presale_due" || stuck[0]["due_at"] != due {
		t.Fatalf("stuck events = %v (due %s)", stuck, due)
	}

	// The tenant list shows the same ISO time.
	list := call(t, a.toolTenantList, ctx, map[string]any{})["tenants"].([]any)
	if len(list) != 1 || strFromAny(mapFromAny(list[0])["due_at"]) != due {
		t.Fatalf("tenant list = %v", list)
	}
	if tenant(t, db, id).Status != TenantWaitingForMachine {
		t.Fatal("tenant must still wait")
	}
}

func TestPresaleDaysOnlyUnchanged(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	setupMacPool(t, a, ctx, stub, 0)
	call(t, a.toolProfileUpsert, ctx, macProfile(map[string]any{"presale_ready_days": float64(10)}))
	if av := avail(t, a, ctx); av["presale_ready_days"] != float64(10) || av["ready_within_minutes"] != float64(14400) || av["presale_ready_minutes"] != nil {
		t.Fatalf("availability = %v", av)
	}
	ordered := now()
	id := orderMac(t, a, ctx, "acct-d")
	due, ok := parseSQLTime(tenant(t, db, id).DueAt)
	if !ok || due.Sub(ordered) < 240*time.Hour-time.Minute || due.Sub(ordered) > 240*time.Hour+time.Minute {
		t.Fatalf("due_at = %v", due)
	}
}

func TestPresaleMinutesWinOverDays(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	setupMacPool(t, a, ctx, stub, 0)
	call(t, a.toolProfileUpsert, ctx, macProfile(map[string]any{"presale_ready_days": float64(10), "presale_ready_minutes": float64(120)}))
	if av := avail(t, a, ctx); av["ready_within_minutes"] != float64(120) || av["presale_ready_minutes"] != float64(120) || av["presale_ready_days"] != float64(10) {
		t.Fatalf("availability = %v", av)
	}
	ordered := now()
	id := orderMac(t, a, ctx, "acct-b")
	due, _ := parseSQLTime(tenant(t, db, id).DueAt)
	if due.Sub(ordered) > 121*time.Minute {
		t.Fatalf("due_at %v: minutes must win over days", due)
	}

	// null removes the minutes: the days promise applies again.
	call(t, a.toolProfileUpsert, ctx, macProfile(map[string]any{"presale_ready_minutes": nil}))
	if av := avail(t, a, ctx); av["ready_within_minutes"] != float64(14400) {
		t.Fatalf("after removing minutes: %v", av)
	}

	callErr(t, a.toolProfileUpsert, ctx, macProfile(map[string]any{"presale_ready_minutes": float64(0)}), "1 or more")
	callErr(t, a.toolProfileUpsert, ctx, macProfile(map[string]any{"presale_ready_minutes": float64(-5)}), "1 or more")
	callErr(t, a.toolProfileUpsert, ctx, macProfile(map[string]any{"presale_ready_minutes": 1.5}), "whole number")
	callErr(t, a.toolProfileUpsert, ctx, map[string]any{"key": "web", "backend": "container", "product_key": "ssh-access", "presale_ready_minutes": float64(60)}, "only for machine_pool")
}

func TestFreeMachineNoDueDateNoWaitingEvent(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	setupMacPool(t, a, ctx, stub, 1)
	call(t, a.toolProfileUpsert, ctx, macProfile(map[string]any{"presale_ready_minutes": float64(120)}))
	ev := recordEvents(ctx)
	id := orderMac(t, a, ctx, "acct-f")
	if tn := tenant(t, db, id); tn.DueAt != "" || tn.Status != TenantActive {
		t.Fatalf("served at once: %s due %q", tn.Status, tn.DueAt)
	}
	if got := ev.take("hosting.tenant.waiting"); len(got) != 0 {
		t.Fatalf("waiting events = %v", got)
	}
	if got := ev.take("hosting.tenant.assigned"); len(got) != 0 {
		t.Fatalf("assigned events = %v", got)
	}
	if got := ev.take("hosting.tenant.active"); len(got) != 1 || got[0]["waited_minutes"] != nil {
		t.Fatalf("active events = %v", got)
	}
	advanceClock(t, 3*time.Hour)
	_ = a.tick(ctx)
	if got := ev.take("hosting.tenant.stuck"); len(got) != 0 {
		t.Fatalf("stuck events = %v", got)
	}
}

func TestWaitingEventThenServedWithWaitedMinutes(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	setupMacPool(t, a, ctx, stub, 0)
	call(t, a.toolProfileUpsert, ctx, macProfile(map[string]any{"presale_ready_minutes": float64(120)}))
	ev := recordEvents(ctx)
	id := orderMac(t, a, ctx, "acct-w")

	waiting := ev.take("hosting.tenant.waiting")
	if len(waiting) != 1 || waiting[0]["tenant_id"] != id || waiting[0]["external_ref"] != "acct-w" || waiting[0]["profile"] != "mac-m4" ||
		waiting[0]["owner_email"] != "acct-w@example.com" || !isoUTC.MatchString(strFromAny(waiting[0]["due_at"])) || waiting[0]["ready_within_minutes"] != float64(120) {
		t.Fatalf("waiting events = %v", waiting)
	}
	// Repeating the order (same external_ref) and the minute sweep send nothing more.
	orderMac(t, a, ctx, "acct-w")
	_ = a.tick(ctx)
	if got := ev.take("hosting.tenant.waiting"); len(got) != 0 {
		t.Fatalf("waiting must fire once: %v", got)
	}

	advanceClock(t, 45*time.Minute)
	addMac(t, a, ctx, stub, 0)
	assigned := ev.take("hosting.tenant.assigned")
	if len(assigned) != 1 || assigned[0]["tenant_id"] != id || assigned[0]["waited_minutes"] != float64(45) || assigned[0]["due_at"] != waiting[0]["due_at"] {
		t.Fatalf("assigned events = %v", assigned)
	}
	active := ev.take("hosting.tenant.active")
	if len(active) != 1 || active[0]["tenant_id"] != id || active[0]["waited_minutes"] != float64(45) {
		t.Fatalf("active events = %v", active)
	}
	if tn := tenant(t, db, id); tn.Status != TenantActive {
		t.Fatalf("served tenant = %s (%s)", tn.Status, tn.LastError)
	}

	// Served: no overdue alert later, and the wait is recorded on the tenant.
	if md := mapFromAny(tenant(t, db, id).Metadata); md["waited"] != false || md["waited_minutes"] != float64(45) {
		t.Fatalf("tenant metadata = %v", md)
	}
	advanceClock(t, 3*time.Hour)
	_ = a.tick(ctx)
	if got := ev.take("hosting.tenant.stuck"); len(got) != 0 {
		t.Fatalf("a served tenant must not be reported overdue: %v", got)
	}
}

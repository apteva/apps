package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// adminSetup is a pool that allows administrators, with n tunnel Macs on sale
// (instances 800, 801, …) and the profile "mac-admin" (admin, Screen Sharing).
func adminSetup(t *testing.T, n int) (*platformStub, *App, *sdk.AppCtx, *sql.DB, []int64) {
	t.Helper()
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	call(t, a.toolPoolUpsert, ctx, map[string]any{"key": "admin-macs", "platform": "macos", "admin_access": true})
	call(t, a.toolPoolSetExecution, ctx, map[string]any{"key": "admin-macs", "enabled": true})
	call(t, a.toolProfileUpsert, ctx, map[string]any{"key": "mac-admin", "backend": "machine_pool", "product_key": "ssh-access", "pool_key": "admin-macs",
		"settings": map[string]any{"customer_role": "admin", "screen_sharing": true}})
	var ids []int64
	for i := 0; i < n; i++ {
		id := int64(800 + i)
		stub.addTunnelInstance(id, &publicSSHInfo{Enabled: true, Host: "gw.example.com", Port: 41000 + i})
		mid := int64Arg(mapFromAny(call(t, a.toolMachineAdd, ctx, map[string]any{"pool_key": "admin-macs", "instance_id": id, "serial": fmt.Sprintf("ADM%d", i), "management_user": "admin"})["machine"]), "id")
		call(t, a.toolMachineUpdate, ctx, map[string]any{"machine_id": mid, "validated": true, "confirm": fmt.Sprint(mid)})
		call(t, a.toolMachineInspect, ctx, map[string]any{"machine_id": mid})
		if m := machine(t, db, mid); m.State != MachineAvailable {
			t.Fatalf("machine after inspect = %s (%s)", m.State, m.StateReason)
		}
		ids = append(ids, mid)
	}
	return stub, a, ctx, db, ids
}

func adminTenant(t *testing.T, a *App, ctx *sdk.AppCtx, ref string) *Tenant {
	t.Helper()
	out := call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": ref, "profile": "mac-admin", "owner_email": "r@example.com", "ssh_keys": testKey})
	tn := tenant(t, ctx.AppDB(), strArg(mapFromAny(out["tenant"]), "id"))
	if tn.Status != TenantActive {
		t.Fatalf("tenant = %s: %s", tn.Status, tn.LastError)
	}
	return tn
}

func lastRun(t *testing.T, db *sql.DB, tenantID, kind string) *Operation {
	t.Helper()
	ops, err := dbOperationList(db, map[string]any{"tenant_id": tenantID})
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range ops {
		if op.Kind == kind {
			return op
		}
	}
	t.Fatalf("no %s run", kind)
	return nil
}

func release(t *testing.T, a *App, ctx *sdk.AppCtx, id string) {
	t.Helper()
	call(t, a.toolTenantRelease, ctx, map[string]any{"tenant_id": id, "confirm": id})
}

func setPassword(a *App, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return a.toolTenantPasswordSet(context.Background(), ctx, args)
}

func TestAccessSettingsValidation(t *testing.T) {
	_, a, ctx, _, _ := adminSetup(t, 0)
	call(t, a.toolPoolUpsert, ctx, map[string]any{"key": "plain", "platform": "macos"})
	call(t, a.toolPoolUpsert, ctx, map[string]any{"key": "lin", "platform": "linux"})
	call(t, a.toolPoolUpsert, ctx, map[string]any{"key": "phones", "managed_by": "mobile"})
	pool := func(pool string, settings map[string]any) map[string]any {
		return map[string]any{"key": "p", "backend": "machine_pool", "product_key": "ssh-access", "pool_key": pool, "settings": settings}
	}
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{pool("plain", map[string]any{"customer_role": "admin"}), "does not allow administrator access"},
		{pool("admin-macs", map[string]any{"customer_role": "root"}), "standard or admin"},
		{pool("admin-macs", map[string]any{"customer_role": true}), "standard or admin"},
		{pool("plain", map[string]any{"screen_sharing": "yes"}), "true or false"},
		{pool("lin", map[string]any{"screen_sharing": true}), "macOS pool"},
		{pool("lin", map[string]any{"customer_role": "standard"}), "macOS pool"},
		{pool("phones", map[string]any{"customer_role": "admin"}), "macOS pool"},
		{pool("phones", map[string]any{"offline_alert_minutes": 5}), "Instances hosts"},
		{pool("plain", map[string]any{"offline_alert_minutes": 2.5}), "whole number"},
		{pool("plain", map[string]any{"offline_alert_minutes": "5"}), "whole number"},
		{map[string]any{"key": "p", "backend": "container", "product_key": "apteva", "settings": map[string]any{"screen_sharing": true}}, "macOS pool"},
		{map[string]any{"key": "p", "backend": "machine_on_demand", "product_key": "ssh-access", "settings": map[string]any{"provider": "x", "server_type": "y", "platform": "macos", "customer_role": "admin"}}, "macOS pool"},
	} {
		callErr(t, a.toolProfileUpsert, ctx, c.args, c.want)
	}
	call(t, a.toolProfileUpsert, ctx, pool("plain", map[string]any{"screen_sharing": true, "offline_alert_minutes": 0}))
	callErr(t, a.toolPoolUpsert, ctx, map[string]any{"key": "lin2", "platform": "linux", "admin_access": true}, "only for macOS")
	callErr(t, a.toolPoolUpsert, ctx, map[string]any{"key": "admin-macs", "platform": "macos", "admin_access": false}, "mac-admin")
	// Leaving admin_access out keeps it.
	if p := mapFromAny(call(t, a.toolPoolUpsert, ctx, map[string]any{"key": "admin-macs", "platform": "macos", "name": "Admin"})["pool"]); p["admin_access"] != true {
		t.Fatalf("pool = %v", p)
	}
}

func TestAdminPoolMachineRules(t *testing.T) {
	stub, a, ctx, _, ids := adminSetup(t, 1)
	stub.addInstance(810, "macos", "ready")
	callErr(t, a.toolMachineAdd, ctx, map[string]any{"pool_key": "admin-macs", "instance_id": 810, "serial": "X"}, "reverse tunnel")
	stub.addTunnelInstance(811, &publicSSHInfo{Enabled: true, Host: "gw.example.com", Port: 1})
	callErr(t, a.toolMachineAdd, ctx, map[string]any{"pool_key": "admin-macs", "instance_id": 811}, "serial number")
	callErr(t, a.toolMachineAdd, ctx, map[string]any{"pool_key": "admin-macs", "instance_id": 811, "serial": "X", "public_host": "me.example.com"}, "set by hand")
	callErr(t, a.toolMachineUpdate, ctx, map[string]any{"machine_id": ids[0], "public_host": "me.example.com"}, "set by hand")
	callErr(t, a.toolMachineUpdate, ctx, map[string]any{"machine_id": ids[0], "serial": ""}, "serial number")
	// A pool with ordinary machines cannot be switched over.
	setupMacPool(t, a, ctx, stub, 1)
	callErr(t, a.toolPoolUpsert, ctx, map[string]any{"key": "macs", "platform": "macos", "admin_access": true}, "reverse tunnel")
	// Inspect never installs reset helpers here, and refuses leftovers.
	for _, cmd := range stub.commands {
		if strings.Contains(cmd, "ADM0") && strings.Contains(cmd, resetScriptDir) {
			t.Fatalf("reset helper on an admin pool: %s", cmd)
		}
	}
	stub.failStep = "check_secrets"
	call(t, a.toolMachineInspect, ctx, map[string]any{"machine_id": ids[0]})
	if m := machine(t, ctx.AppDB(), ids[0]); m.State != MachineQuarantined || !strings.Contains(m.StateReason, "check_secrets") {
		t.Fatalf("machine with leftovers = %s (%s)", m.State, m.StateReason)
	}
}

func TestAdminTenantProvision(t *testing.T) {
	stub, a, ctx, db, ids := adminSetup(t, 1)
	stub.instances[800].PublicSSH.Paused = false
	tn := adminTenant(t, a, ctx, "acct-1")
	want := []string{"prepare_ssh", "preflight", "check_os", "check_secrets", "grant", "verify_access", "open_public_ssh"}
	if op := lastRun(t, db, tn.ID, OpProvision); !reflect.DeepEqual(op.Steps, want) {
		t.Fatalf("steps = %v", op.Steps)
	}
	m := machine(t, db, ids[0])
	if !m.WipeRequired || m.WipeTenantID != tn.ID || m.WipeAfter != "" || m.State != MachineAssigned {
		t.Fatalf("machine = %+v", m)
	}
	acc := tn.Access
	if acc == nil || !acc.Admin || !acc.ScreenSharing || acc.PasswordSet || acc.Issue != "" ||
		acc.ScreenSharingCommand != fmt.Sprintf("ssh -L 5901:localhost:5900 %s@gw.example.com -p 41000", tn.SSHUser) || acc.ScreenSharingURL != "vnc://localhost:5901" {
		t.Fatalf("access = %+v", acc)
	}
	granted := false
	for _, cmd := range stub.commands {
		if strings.Contains(cmd, `'\''grant'\''`) {
			granted = strings.Contains(cmd, `'\''admin,screen'\''`)
		}
	}
	if !granted {
		t.Fatal("grant did not ask for admin and Screen Sharing")
	}
	// The tenant keeps what it was created with.
	call(t, a.toolProfileUpsert, ctx, map[string]any{"key": "mac-admin", "backend": "machine_pool", "product_key": "ssh-access", "pool_key": "admin-macs", "settings": map[string]any{}})
	if got := tenant(t, db, tn.ID); !got.admin() || !got.ScreenSharing {
		t.Fatalf("role changed with the profile: %+v", got)
	}
	callErr(t, a.toolPoolUpsert, ctx, map[string]any{"key": "admin-macs", "platform": "macos", "admin_access": false}, "administrator tenant")
}

func TestWaitingAdminTenantIsMarkedWhenAssigned(t *testing.T) {
	stub, a, ctx, db, _ := adminSetup(t, 0)
	out := call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "w", "profile": "mac-admin", "owner_email": "r@example.com", "ssh_keys": testKey})
	id := strArg(mapFromAny(out["tenant"]), "id")
	stub.addTunnelInstance(800, &publicSSHInfo{Enabled: true, Host: "gw.example.com", Port: 41000})
	mid := int64Arg(mapFromAny(call(t, a.toolMachineAdd, ctx, map[string]any{"pool_key": "admin-macs", "instance_id": 800, "serial": "ADM"})["machine"]), "id")
	call(t, a.toolMachineUpdate, ctx, map[string]any{"machine_id": mid, "validated": true, "confirm": fmt.Sprint(mid)})
	call(t, a.toolMachineInspect, ctx, map[string]any{"machine_id": mid})
	if tn := tenant(t, db, id); tn.Status != TenantActive || !machine(t, db, mid).WipeRequired {
		t.Fatalf("tenant %s, machine %+v", tn.Status, machine(t, db, mid))
	}
}

func TestAdminProvisionNeedsPauseSupport(t *testing.T) {
	stub, a, ctx, db, _ := adminSetup(t, 1)
	stub.pauseErr = errors.New("tool not found: instance_public_ssh_pause")
	out := call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "x", "profile": "mac-admin", "owner_email": "r@example.com", "ssh_keys": testKey})
	tn := tenant(t, db, strArg(mapFromAny(out["tenant"]), "id"))
	if tn.Status != TenantFailed || !strings.Contains(tn.LastError, "0.24.0") {
		t.Fatalf("tenant = %s: %s", tn.Status, tn.LastError)
	}
}

func TestAdminSuspendAndReleaseWithoutTheMac(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(*platformStub, *App, *sdk.AppCtx, int64)
	}{
		{"unreachable", func(s *platformStub, _ *App, _ *sdk.AppCtx, _ int64) {
			s.commandErr = errors.New("ssh: handshake failed")
		}},
		{"revoke refused", func(s *platformStub, _ *App, _ *sdk.AppCtx, _ int64) { s.failStep = "revoke" }},
		{"quarantined", func(_ *platformStub, a *App, ctx *sdk.AppCtx, mid int64) {
			_, _ = a.toolMachineQuarantine(ctx, map[string]any{"machine_id": mid})
		}},
		{"execution off", func(_ *platformStub, a *App, ctx *sdk.AppCtx, _ int64) {
			_, _ = a.toolPoolSetExecution(ctx, map[string]any{"key": "admin-macs", "enabled": false})
		}},
	} {
		for _, kind := range []string{OpSuspend, OpRelease} {
			t.Run(c.name+" "+kind, func(t *testing.T) {
				stub, a, ctx, db, ids := adminSetup(t, 1)
				tn := adminTenant(t, a, ctx, "acct")
				c.setup(stub, a, ctx, ids[0])
				want := TenantSuspended
				if kind == OpSuspend {
					call(t, a.toolTenantSuspend, ctx, map[string]any{"tenant_id": tn.ID})
				} else {
					want = TenantReleased
					release(t, a, ctx, tn.ID)
				}
				if got := tenant(t, db, tn.ID); got.Status != want || !stub.instances[800].PublicSSH.Paused {
					t.Fatalf("tenant %s (%s), paused %v", got.Status, got.LastError, stub.instances[800].PublicSSH.Paused)
				}
				if stub.called("instance_destroy") != 0 {
					t.Fatal("instance destroyed")
				}
				m := machine(t, db, ids[0])
				if !m.WipeRequired {
					t.Fatal("wipe mark lost")
				}
				if kind == OpRelease && (m.State != MachineQuarantined || m.TenantID != "" || m.WipeAfter == "") {
					t.Fatalf("machine after release = %+v", m)
				}
				if c.name == "quarantined" && m.State != MachineQuarantined {
					t.Fatalf("quarantine lifted: %s", m.State)
				}
				if c.name == "unreachable" {
					op := lastRun(t, db, tn.ID, kind)
					if l := op.Log[len(op.Log)-1]; l.Result != "skipped" || !strings.Contains(l.Detail, "handshake failed") {
						t.Fatalf("log = %+v", op.Log)
					}
				}
			})
		}
	}
}

func TestAdminCloseIsRetriedNeverAssumed(t *testing.T) {
	stub, a, ctx, db, _ := adminSetup(t, 1)
	tn := adminTenant(t, a, ctx, "acct")
	ev := recordEvents(ctx)
	stub.pauseErr = errors.New("connection refused")
	release(t, a, ctx, tn.ID)
	for i := 0; i < 5; i++ {
		advanceClock(t, time.Hour)
		_ = a.tick(ctx)
	}
	if got := tenant(t, db, tn.ID); got.Status != TenantReleasing {
		t.Fatalf("released although public SSH is open: %s", got.Status)
	}
	if len(ev.take("hosting.tenant.released")) != 0 || len(ev.take("hosting.operation.failed")) != 0 {
		t.Fatal("a failed close must neither finish nor fail the run")
	}
	stub.pauseErr = nil
	advanceClock(t, time.Minute)
	_ = a.tick(ctx)
	if got := tenant(t, db, tn.ID); got.Status != TenantReleased || !stub.instances[800].PublicSSH.Paused {
		t.Fatalf("after recovery: %s", got.Status)
	}
	if got := ev.take("hosting.tenant.released"); len(got) != 1 || got[0]["wipe_required"] != true {
		t.Fatalf("released event = %v", got)
	}
}

func TestAdminCloseCountsGoneOrOffAsClosed(t *testing.T) {
	for name, set := range map[string]func(*platformStub){
		"off":  func(s *platformStub) { s.instances[800].PublicSSH.Enabled = false },
		"gone": func(s *platformStub) { delete(s.instances, 800) },
	} {
		t.Run(name, func(t *testing.T) {
			stub, a, ctx, db, _ := adminSetup(t, 1)
			tn := adminTenant(t, a, ctx, "acct")
			set(stub)
			release(t, a, ctx, tn.ID)
			if got := tenant(t, db, tn.ID); got.Status != TenantReleased {
				t.Fatalf("tenant = %s", got.Status)
			}
		})
	}
	// "not found" from an Instances version without the tool is not closed.
	stub, a, ctx, db, _ := adminSetup(t, 1)
	tn := adminTenant(t, a, ctx, "acct")
	stub.pauseErr = errors.New("tool not found")
	release(t, a, ctx, tn.ID)
	if got := tenant(t, db, tn.ID); got.Status != TenantReleasing {
		t.Fatalf("tenant = %s", got.Status)
	}
}

func TestAdminSuspendDuringRestartClosesAtOnce(t *testing.T) {
	stub, a, ctx, db, _ := adminSetup(t, 1)
	tn := adminTenant(t, a, ctx, "acct")
	stub.failStep = "verify_access" // the Mac is still coming back
	call(t, a.toolTenantRestart, ctx, map[string]any{"tenant_id": tn.ID})
	if op := lastRun(t, db, tn.ID, OpRestart); op.Status != OpWaiting {
		t.Fatalf("restart = %s", op.Status)
	}
	call(t, a.toolTenantSuspend, ctx, map[string]any{"tenant_id": tn.ID})
	if op := lastRun(t, db, tn.ID, OpSuspend); op.Status != OpQueued || !stub.instances[800].PublicSSH.Paused {
		t.Fatalf("suspend = %s, paused = %v", op.Status, stub.instances[800].PublicSSH.Paused)
	}
	// Someone opens it by hand meanwhile: the sweep closes it again.
	stub.instances[800].PublicSSH.Paused = false
	_ = a.tick(ctx)
	if !stub.instances[800].PublicSSH.Paused {
		t.Fatal("sweep did not close public SSH")
	}
	stub.failStep = ""
	advanceClock(t, time.Minute)
	_ = a.tick(ctx)
	if got := tenant(t, db, tn.ID); got.Status != TenantSuspended {
		t.Fatalf("tenant = %s", got.Status)
	}
}

func TestAdminSuspendDuringResumeStaysClosed(t *testing.T) {
	stub, a, ctx, db, _ := adminSetup(t, 1)
	tn := adminTenant(t, a, ctx, "acct")
	call(t, a.toolTenantSuspend, ctx, map[string]any{"tenant_id": tn.ID})
	ev := recordEvents(ctx)
	// The suspend arrives exactly while the resume opens public SSH.
	fired := false
	stub.onCall = map[string]func(){"instance_public_ssh_pause": func() {
		if !fired {
			fired = true
			call(t, a.toolTenantSuspend, ctx, map[string]any{"tenant_id": tn.ID})
		}
	}}
	call(t, a.toolTenantResume, ctx, map[string]any{"tenant_id": tn.ID})
	advanceClock(t, time.Minute)
	_ = a.tick(ctx)
	if got := tenant(t, db, tn.ID); got.Status != TenantSuspended || !stub.instances[800].PublicSSH.Paused {
		t.Fatalf("tenant %s, paused %v", got.Status, stub.instances[800].PublicSSH.Paused)
	}
	if got := ev.take("hosting.tenant.resumed"); len(got) != 0 {
		t.Fatalf("resumed event for a suspended tenant: %v", got)
	}
	// A later resume opens it again, last, after the account was verified.
	call(t, a.toolTenantResume, ctx, map[string]any{"tenant_id": tn.ID})
	if op := lastRun(t, db, tn.ID, OpResume); !reflect.DeepEqual(op.Steps, []string{"preflight", "grant", "verify_access", "open_public_ssh"}) {
		t.Fatalf("resume steps = %v", op.Steps)
	}
	if got := tenant(t, db, tn.ID); got.Status != TenantActive || stub.instances[800].PublicSSH.Paused {
		t.Fatalf("tenant %s, paused %v", got.Status, stub.instances[800].PublicSSH.Paused)
	}
}

func TestAdminResumeFailureLeavesSSHClosed(t *testing.T) {
	stub, a, ctx, db, _ := adminSetup(t, 1)
	tn := adminTenant(t, a, ctx, "acct")
	call(t, a.toolTenantSuspend, ctx, map[string]any{"tenant_id": tn.ID})
	stub.failStep = "verify_access"
	call(t, a.toolTenantResume, ctx, map[string]any{"tenant_id": tn.ID})
	if !stub.instances[800].PublicSSH.Paused || tenant(t, db, tn.ID).Status == TenantActive {
		t.Fatal("public SSH opened although the account was not verified")
	}
}

func TestAdminKeyAndRestartFailuresDoNotQuarantine(t *testing.T) {
	stub, a, ctx, db, ids := adminSetup(t, 1)
	tn := adminTenant(t, a, ctx, "acct")
	stub.failStep = "grant"
	call(t, a.toolTenantAccessKeysSet, ctx, map[string]any{"tenant_id": tn.ID, "ssh_keys": []any{testKey}})
	if op := lastRun(t, db, tn.ID, OpAccessKeys); op.Status != OpFailed {
		t.Fatalf("key change = %s", op.Status)
	}
	stub.failStep = "verify_access"
	call(t, a.toolTenantRestart, ctx, map[string]any{"tenant_id": tn.ID})
	advanceClock(t, 16*time.Minute)
	_ = a.tick(ctx)
	if op := lastRun(t, db, tn.ID, OpRestart); op.Status != OpFailed {
		t.Fatalf("restart = %s", op.Status)
	}
	if m := machine(t, db, ids[0]); m.State != MachineAssigned {
		t.Fatalf("machine = %s", m.State)
	}
	// A standard tenant's Mac is still quarantined.
	std := setupMacPool(t, a, ctx, stub, 1)
	stub.failStep = ""
	out := call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "s", "profile": "mac-m4", "owner_email": "s@example.com", "ssh_keys": testKey})
	stub.failStep = "grant"
	call(t, a.toolTenantAccessKeysSet, ctx, map[string]any{"tenant_id": strArg(mapFromAny(out["tenant"]), "id"), "ssh_keys": []any{testKey}})
	if m := machine(t, db, std[0]); m.State != MachineQuarantined {
		t.Fatalf("standard machine = %s", m.State)
	}
}

// ─── Never resold without a wipe ─────────────────────────────────────────

func TestMarkedMacIsNeverSoldBeforeWipe(t *testing.T) {
	stub, a, ctx, db, ids := adminSetup(t, 1)
	mid := ids[0]
	tn := adminTenant(t, a, ctx, "acct")
	release(t, a, ctx, tn.ID)
	c := map[string]any{"machine_id": mid, "confirm": fmt.Sprint(mid)}
	callErr(t, a.toolMachineInspect, ctx, c, "wipe_confirm")
	callErr(t, a.toolMachineClean, ctx, c, "clean refused")
	callErr(t, a.toolMachineRemove, ctx, c, "remove refused")
	callErr(t, a.toolMachineUpdate, ctx, map[string]any{"machine_id": mid, "serial": "OTHER"}, "cannot change")
	call(t, a.toolMachineUpdate, ctx, map[string]any{"machine_id": mid, "validated": true, "confirm": fmt.Sprint(mid)})
	_ = dbMachineSetState(db, mid, MachineMaintenance, "")
	callErr(t, a.toolMachineSetMaintenance, ctx, map[string]any{"machine_id": mid, "maintenance": false}, "wipe_confirm")
	// Even a write that asks for available does not make it so.
	_ = dbMachineSetState(db, mid, MachineAvailable, "oops")
	if m := machine(t, db, mid); m.State != MachineQuarantined {
		t.Fatalf("state = %s", m.State)
	}
	// The same Mac cannot come back as a new machine, in any pool.
	stub.addTunnelInstance(900, &publicSSHInfo{Enabled: true, Host: "gw.example.com", Port: 9})
	call(t, a.toolPoolUpsert, ctx, map[string]any{"key": "plain", "platform": "macos"})
	callErr(t, a.toolMachineAdd, ctx, map[string]any{"pool_key": "plain", "instance_id": 900, "serial": " adm0 "}, "waiting for a full wipe")
	callErr(t, a.toolMachineAdd, ctx, map[string]any{"pool_key": "plain", "instance_id": 900}, "serial required")
	// Forced to available behind Hosting's back: still not sold, held or given.
	if _, err := db.Exec(`UPDATE hosting_machines SET state='available', public_ssh='open' WHERE id=?`, mid); err != nil {
		t.Fatal(err)
	}
	stub.instances[800].PublicSSH.Paused = false
	if av := mapFromAny(call(t, a.toolAvailability, ctx, map[string]any{"profile": "mac-admin"})["availability"]); av["for_sale"] != false {
		t.Fatalf("availability = %v", av)
	}
	callErr(t, a.toolReservationCreate, ctx, map[string]any{"profile": "mac-admin", "external_ref": "z"}, "no machine")
	if v := mapFromAny(call(t, a.toolMachineList, ctx, map[string]any{})["machines"].([]any)[0]); v["not_for_sale"] != "full wipe required" {
		t.Fatalf("view = %v", v["not_for_sale"])
	}
	// The sweep keeps an unwiped Mac closed.
	_ = a.tick(ctx)
	if !stub.instances[800].PublicSSH.Paused {
		t.Fatal("public SSH of an unwiped Mac stayed open")
	}
}

func TestReservedMachineLosesHoldWhenPausedOrMarked(t *testing.T) {
	for _, col := range []string{"public_ssh='paused'", "wipe_required=1"} {
		_, a, ctx, db, ids := adminSetup(t, 1)
		call(t, a.toolReservationCreate, ctx, map[string]any{"profile": "mac-admin", "external_ref": "held"})
		if machine(t, db, ids[0]).State != MachineReserved {
			t.Fatal("not reserved")
		}
		if _, err := db.Exec(`UPDATE hosting_machines SET ` + col); err != nil {
			t.Fatal(err)
		}
		out := call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "held", "profile": "mac-admin", "owner_email": "r@example.com", "ssh_keys": testKey})
		if s := mapFromAny(out["tenant"])["status"]; s != TenantWaitingForMachine {
			t.Fatalf("%s: tenant = %v", col, s)
		}
	}
}

func TestPausedMachineKeepsAddressButIsNotSold(t *testing.T) {
	stub, a, ctx, db, ids := adminSetup(t, 1)
	stub.instances[800].PublicSSH.Paused = true
	_ = a.tick(ctx)
	m := machine(t, db, ids[0])
	if m.PublicHost != "gw.example.com" || m.PublicSSH != PublicSSHPaused {
		t.Fatalf("machine = %+v", m)
	}
	if v := mapFromAny(call(t, a.toolMachineGet, ctx, map[string]any{"machine_id": ids[0]})["machine"]); v["not_for_sale"] != "public SSH paused" {
		t.Fatalf("not_for_sale = %v", v["not_for_sale"])
	}
	callErr(t, a.toolReservationCreate, ctx, map[string]any{"profile": "mac-admin", "external_ref": "z"}, "no machine")
}

func TestWipeConfirm(t *testing.T) {
	stub, a, ctx, db, ids := adminSetup(t, 1)
	mid := ids[0]
	tn := adminTenant(t, a, ctx, "acct")
	before := now()
	all := map[string]any{"activation_lock_off": true, "disk_erased_and_macos_reinstalled": true, "disk_encryption_checked": true, "management_password_replaced": true}
	args := func(over map[string]any) map[string]any {
		return mergeMaps(map[string]any{"machine_id": mid, "instance_id": 900, "actor": "sam", "confirm": fmt.Sprint(mid), "confirmations": all}, over)
	}
	callErr(t, a.toolMachineWipeConfirm, ctx, args(nil), "release it first")
	advanceClock(t, time.Hour)
	release(t, a, ctx, tn.ID)
	stub.addTunnelInstance(900, &publicSSHInfo{Enabled: true, Host: "gw.example.com", Port: 42000})
	stub.instances[900].CreatedAt = before.Format(time.RFC3339)
	callErr(t, a.toolMachineWipeConfirm, ctx, args(map[string]any{"confirm": "x"}), "confirm must be")
	callErr(t, a.toolMachineWipeConfirm, ctx, args(map[string]any{"actor": ""}), "actor required")
	callErr(t, a.toolMachineWipeConfirm, ctx, args(map[string]any{"confirmations": map[string]any{"activation_lock_off": true, "disk_erased_and_macos_reinstalled": "true"}}), "disk_erased_and_macos_reinstalled")
	callErr(t, a.toolMachineWipeConfirm, ctx, args(map[string]any{"instance_id": 800}), "new instance")
	callErr(t, a.toolMachineWipeConfirm, ctx, args(nil), "still in Instances")
	delete(stub.instances, 800)
	callErr(t, a.toolMachineWipeConfirm, ctx, args(nil), "does not prove a reinstall")
	advanceClock(t, time.Hour)
	stub.instances[900].CreatedAt = now().Format(time.RFC3339)
	ev := recordEvents(ctx)
	call(t, a.toolMachineWipeConfirm, ctx, args(nil))
	m := machine(t, db, mid)
	if m.WipeRequired || m.InstanceID != 900 || m.State != MachineQuarantined || m.PublicPort != 42000 || !strings.Contains(string(m.WipeLog), `"actor":"sam"`) || !strings.Contains(string(m.WipeLog), tn.ID) {
		t.Fatalf("machine = %+v log %s", m, m.WipeLog)
	}
	if len(ev.take("hosting.machine.wipe_confirmed")) != 1 {
		t.Fatal("no wipe_confirmed event")
	}
	callErr(t, a.toolReservationCreate, ctx, map[string]any{"profile": "mac-admin", "external_ref": "z"}, "no machine")
	call(t, a.toolMachineInspect, ctx, map[string]any{"machine_id": mid})
	if m := machine(t, db, mid); m.State != MachineAvailable {
		t.Fatalf("after inspect = %s (%s)", m.State, m.StateReason)
	}
	// The next renter gets the reinstalled Mac.
	if next := adminTenant(t, a, ctx, "acct"); next.ID == tn.ID || next.MachineID != mid {
		t.Fatalf("next = %+v", next)
	}
}

func TestAdminReinstallIsManual(t *testing.T) {
	stub, a, ctx, db, _ := adminSetup(t, 1)
	tn := adminTenant(t, a, ctx, "acct")
	ev := recordEvents(ctx)
	callErr(t, a.toolTenantReinstall, ctx, map[string]any{"tenant_id": tn.ID}, "confirm must be")
	n := len(stub.commands)
	for i := 0; i < 2; i++ {
		out := call(t, a.toolTenantReinstall, ctx, map[string]any{"tenant_id": tn.ID, "confirm": tn.ID})
		if out["manual_required"] != true {
			t.Fatalf("out = %v", out)
		}
	}
	if len(stub.commands) != n {
		t.Fatal("reinstall ran something on the Mac")
	}
	if got := ev.take("hosting.tenant.reinstall_requested"); len(got) != 1 || got[0]["external_ref"] != "acct" {
		t.Fatalf("events = %v", got)
	}
	if got := tenant(t, db, tn.ID); got.Status != TenantActive || got.ReinstallRequestedAt == "" {
		t.Fatalf("tenant = %+v", got)
	}
}

// ─── Password ────────────────────────────────────────────────────────────

func TestPasswordGoesToTheMachineAndNowhereElse(t *testing.T) {
	const pw = `S3cret "pass" $HOME 'x' é`
	stub, a, ctx, db, _ := adminSetup(t, 1)
	tn := adminTenant(t, a, ctx, "acct")
	ev := recordEvents(ctx)
	out, err := setPassword(a, ctx, map[string]any{"external_ref": "acct", "password": pw})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	sent := 0
	for _, c := range stub.calls {
		if c.Input["stdin"] == pw {
			sent++
			c = callAppCall{App: c.App, Tool: c.Tool, Input: mergeMaps(c.Input, map[string]any{"stdin": ""})}
		}
		if strings.Contains(fmt.Sprint(c.Input), "S3cret") {
			t.Fatalf("password in %s: %v", c.Tool, c.Input)
		}
	}
	if sent != 1 {
		t.Fatalf("sent %d times", sent)
	}
	if !tenant(t, db, tn.ID).Access.PasswordSet {
		t.Fatal("password_set missing")
	}
	// And after a failure whose text repeats it.
	advanceClock(t, time.Second)
	stub.commandErr = errors.New("bad input " + pw)
	_, err = setPassword(a, ctx, map[string]any{"tenant_id": tn.ID, "password": pw})
	if err == nil {
		t.Fatal("failure not reported")
	}
	events, _ := json.Marshal(ev.events)
	for where, text := range map[string]string{"reply": string(raw), "error": err.Error(), "events": string(events), "database": dumpDB(t, db)} {
		if strings.Contains(text, "S3cret") {
			t.Fatalf("password in %s: %s", where, text)
		}
	}
	op := lastRun(t, db, tn.ID, OpPassword)
	if op.Status != OpFailed || machine(t, db, tn.MachineID).State != MachineAssigned {
		t.Fatalf("run %s, machine %s", op.Status, machine(t, db, tn.MachineID).State)
	}
	callErr(t, a.toolOperationRetry, ctx, map[string]any{"operation_id": op.ID, "reviewed": true}, "send it again")
}

func dumpDB(t *testing.T, db *sql.DB) string {
	t.Helper()
	var b strings.Builder
	var tables []string
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		tables = append(tables, n)
	}
	rows.Close()
	for _, n := range tables {
		rows, err := db.Query(`SELECT * FROM "` + n + `"`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			for i := range vals {
				vals[i] = new(sql.NullString)
			}
			if err := rows.Scan(vals...); err != nil {
				t.Fatal(err)
			}
			for _, v := range vals {
				b.WriteString(v.(*sql.NullString).String + "\n")
			}
		}
		rows.Close()
	}
	return b.String()
}

func TestPasswordRefusals(t *testing.T) {
	stub, a, ctx, _, _ := adminSetup(t, 1)
	tn := adminTenant(t, a, ctx, "acct")
	good := map[string]any{"tenant_id": tn.ID, "password": "long enough"}
	agent := sdk.WithCaller(context.Background(), &sdk.Caller{AgentID: 4})
	if _, err := a.toolTenantPasswordSet(agent, ctx, good); err == nil || !strings.Contains(err.Error(), "agents cannot") {
		t.Fatalf("agent: %v", err)
	}
	for pw, want := range map[any]string{"short": "8 to 128", "line\nbreak1": "line breaks", "nul\x00byte12": "line breaks", "": "required", 12345678: "required", strings.Repeat("x", 129): "8 to 128"} {
		if _, err := setPassword(a, ctx, map[string]any{"tenant_id": tn.ID, "password": pw}); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q: %v", pw, err)
		}
	}
	// Busy machine: refused, not queued with the password.
	stub.failStep = "verify_access"
	call(t, a.toolTenantRestart, ctx, map[string]any{"tenant_id": tn.ID})
	if _, err := setPassword(a, ctx, good); err == nil || !strings.Contains(err.Error(), "busy with a restart") {
		t.Fatalf("busy: %v", err)
	}
	stub.failStep = ""
	advanceClock(t, time.Minute)
	_ = a.tick(ctx)
	call(t, a.toolTenantSuspend, ctx, map[string]any{"tenant_id": tn.ID})
	if _, err := setPassword(a, ctx, good); err == nil || !strings.Contains(err.Error(), "suspended") {
		t.Fatalf("suspended: %v", err)
	}
	setupMacPool(t, a, ctx, stub, 1)
	out := call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "s", "profile": "mac-m4", "owner_email": "s@example.com", "ssh_keys": testKey})
	if _, err := setPassword(a, ctx, map[string]any{"tenant_id": strArg(mapFromAny(out["tenant"]), "id"), "password": "long enough"}); err == nil || !strings.Contains(err.Error(), "SSH keys only") {
		t.Fatalf("standard: %v", err)
	}
	for _, tool := range a.MCPTools() {
		if tool.Name == "hosting_tenant_password_set" {
			p := mapFromAny(mapFromAny(tool.InputSchema["properties"])["password"])
			if p["writeOnly"] != true || p["format"] != "password" {
				t.Fatalf("schema = %v", p)
			}
		}
	}
}

func TestInterruptedPasswordRunFailsCleanly(t *testing.T) {
	_, a, ctx, db, _ := adminSetup(t, 1)
	tn := adminTenant(t, a, ctx, "acct")
	op, _, err := startPasswordRun(db, tn, machine(t, db, tn.MachineID), "x")
	if err != nil {
		t.Fatal(err)
	}
	advanceClock(t, leaseDuration+time.Minute)
	_ = a.tick(ctx)
	got, _ := dbOperationGet(db, op.ID)
	if got.Status != OpFailed || !strings.Contains(got.Error, "send it again") || machine(t, db, tn.MachineID).State != MachineAssigned || tenant(t, db, tn.ID).PasswordSet {
		t.Fatalf("run = %+v", got)
	}
}

// ─── Health ──────────────────────────────────────────────────────────────

func sweep(t *testing.T, a *App, ctx *sdk.AppCtx, minutes int) {
	t.Helper()
	for i := 0; i < minutes; i++ {
		advanceClock(t, time.Minute)
		_ = a.tick(ctx)
	}
}

func TestUnreachableOnceAndRecovered(t *testing.T) {
	stub, a, ctx, _, ids := adminSetup(t, 2)
	tn := adminTenant(t, a, ctx, "acct")
	ev := recordEvents(ctx)
	off := false
	stub.instances[800].Connected, stub.instances[801].Connected = &off, &off
	sweep(t, a, ctx, 10)
	// Instances away for a while: that time does not count.
	stub.instancesDown = true
	sweep(t, a, ctx, 20)
	stub.instancesDown = false
	sweep(t, a, ctx, 4)
	if got := ev.take("hosting.machine.unreachable"); len(got) != 0 {
		t.Fatalf("too early: %v", got)
	}
	sweep(t, a, ctx, 20)
	got := ev.take("hosting.machine.unreachable")
	if len(got) != 1 || got[0]["machine_id"] != float64(ids[0]) || got[0]["tenant_id"] != tn.ID || got[0]["external_ref"] != "acct" || got[0]["profile"] != "mac-admin" || got[0]["since"] == "" {
		t.Fatalf("unreachable = %v", got)
	}
	on := true
	stub.instances[800].Connected = &on
	sweep(t, a, ctx, 3)
	if got := ev.take("hosting.machine.recovered"); len(got) != 1 || got[0]["tenant_id"] != tn.ID {
		t.Fatalf("recovered = %v", got)
	}
	// A normal restart: a few minutes away.
	stub.instances[800].Connected = &off
	sweep(t, a, ctx, 5)
	stub.instances[800].Connected = &on
	sweep(t, a, ctx, 3)
	if n := len(ev.take("hosting.machine.unreachable")) + len(ev.take("hosting.machine.recovered")); n != 0 {
		t.Fatalf("%d events for a restart", n)
	}
}

func TestOfflineAlertIsOffForExistingProfiles(t *testing.T) {
	stub := newStub()
	a, ctx, _ := newTestCtx(t, stub)
	setupMacPool(t, a, ctx, stub, 1)
	call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "s", "profile": "mac-m4", "owner_email": "s@example.com", "ssh_keys": testKey})
	ev := recordEvents(ctx)
	stub.instances[100].Status = "stopped"
	sweep(t, a, ctx, 30)
	if got := ev.take("hosting.machine.unreachable"); len(got) != 0 {
		t.Fatalf("events = %v", got)
	}
	call(t, a.toolProfileUpsert, ctx, map[string]any{"key": "mac-m4", "backend": "machine_pool", "product_key": "ssh-access", "pool_key": "macs", "settings": map[string]any{"offline_alert_minutes": 5}})
	sweep(t, a, ctx, 2)
	if got := ev.take("hosting.machine.unreachable"); len(got) != 1 {
		t.Fatalf("events = %v", got)
	}
	for _, cmd := range stub.commands {
		if strings.Contains(cmd, marker("health", "management")) {
			t.Fatal("management check on a standard tenant's Mac")
		}
	}
}

func TestManagementLostAfterThreeFailures(t *testing.T) {
	stub, a, ctx, db, ids := adminSetup(t, 1)
	tn := adminTenant(t, a, ctx, "acct")
	ev := recordEvents(ctx)
	stub.mgmtBroken = true
	sweep(t, a, ctx, 15)
	if got := ev.take("hosting.machine.management_lost"); len(got) != 0 {
		t.Fatalf("too early: %v", got)
	}
	sweep(t, a, ctx, 40)
	if got := ev.take("hosting.machine.management_lost"); len(got) != 1 || got[0]["tenant_id"] != tn.ID || got[0]["since"] == "" {
		t.Fatalf("lost = %v", got)
	}
	if machine(t, db, ids[0]).ManagementLostSince == "" || machine(t, db, ids[0]).State != MachineAssigned {
		t.Fatalf("machine = %+v", machine(t, db, ids[0]))
	}
	stub.mgmtBroken = false
	sweep(t, a, ctx, 25)
	if got := ev.take("hosting.machine.management_restored"); len(got) != 1 {
		t.Fatalf("restored = %v", got)
	}
	// Offline is not a management failure.
	off := false
	stub.instances[800].Connected = &off
	stub.mgmtBroken = true
	sweep(t, a, ctx, 60)
	if got := ev.take("hosting.machine.management_lost"); len(got) != 0 {
		t.Fatalf("offline Mac reported as lost: %v", got)
	}
}

// ─── Nothing changes for standard tenants ────────────────────────────────

func TestStandardTunnelTenantRunsAsBefore(t *testing.T) {
	stub := newStub()
	a, ctx, db := newTestCtx(t, stub)
	setupMacPool(t, a, ctx, stub, 0)
	stub.addTunnelInstance(700, &publicSSHInfo{Enabled: true, Host: "gw.example.com", Port: 40001})
	mid := addValidatedMachine(t, a, ctx, 700, nil)
	call(t, a.toolMachineInspect, ctx, map[string]any{"machine_id": mid})
	out := call(t, a.toolTenantCreate, ctx, map[string]any{"external_ref": "s", "profile": "mac-m4", "owner_email": "s@example.com", "ssh_keys": testKey})
	id := strArg(mapFromAny(out["tenant"]), "id")
	call(t, a.toolTenantSuspend, ctx, map[string]any{"tenant_id": id})
	call(t, a.toolTenantResume, ctx, map[string]any{"tenant_id": id})
	call(t, a.toolTenantRestart, ctx, map[string]any{"tenant_id": id})
	got := call(t, a.toolTenantGet, ctx, map[string]any{"tenant_id": id})
	for _, k := range []string{"customer_role", "screen_sharing", "reinstall_requested_at"} {
		if _, ok := mapFromAny(got["tenant"])[k]; ok {
			t.Fatalf("standard tenant shows %s", k)
		}
	}
	callErr(t, a.toolTenantReinstall, ctx, map[string]any{"tenant_id": id, "confirm": id}, "reinstall refused")
	release(t, a, ctx, id)
	for kind, want := range map[string][]string{
		OpProvision: {"prepare_ssh", "preflight", "check_os", "grant", "verify_access"},
		OpSuspend:   {"revoke", "verify_revoked"},
		OpResume:    {"preflight", "grant", "verify_access"},
		OpRestart:   {"reboot", "wait_access"},
		OpRelease:   {"revoke", "verify_revoked"},
	} {
		if op := lastRun(t, db, id, kind); !reflect.DeepEqual(op.Steps, want) || op.Status != OpSucceeded {
			t.Fatalf("%s = %v (%s)", kind, op.Steps, op.Status)
		}
	}
	if stub.called("instance_public_ssh_pause") != 0 {
		t.Fatal("a standard tenant's public SSH was touched")
	}
	m := machine(t, db, mid)
	if m.WipeRequired || m.State != MachineQuarantined {
		t.Fatalf("machine = %+v", m)
	}
	// Cleaned by hand, then inspected: on sale as before.
	call(t, a.toolMachineInspect, ctx, map[string]any{"machine_id": mid})
	if m := machine(t, db, mid); m.State != MachineAvailable {
		t.Fatalf("after inspect = %s", m.State)
	}
}

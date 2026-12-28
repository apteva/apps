package main

import (
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Health of rented machines: a machine offline for too long, and Hosting's
// own login or sudo broken on a machine whose renter is an administrator.

const (
	mgmtCheckEvery    = 10 * time.Minute
	mgmtFailuresAlert = 3
	// A longer gap between two sweeps means Hosting itself was not running:
	// that time is not counted against the machine.
	maxOfflineGap = 5 * time.Minute
)

// isRented: the customer has the machine (not while it is being set up or
// erased, when dropping off is expected).
func isRented(m *Machine) bool {
	return m.TenantID != "" && !m.managed() && m.State != MachinePreparing && m.State != MachineCleaning
}

func healthPayload(m *Machine, t *Tenant, since time.Time) map[string]any {
	return map[string]any{"machine_id": m.ID, "machine_name": m.Name, "pool_key": m.PoolKey, "instance_id": m.InstanceID,
		"tenant_id": t.ID, "external_ref": t.ExternalRef, "profile": t.ProfileKey, "since": since.UTC().Format(time.RFC3339)}
}

// trackOffline counts how long a rented machine has been offline and tells
// operators once. known is false when Instances could not be asked: that time
// does not count.
func (a *App) trackOffline(ctx *sdk.AppCtx, m *Machine, online, known bool) {
	db := ctx.AppDB()
	var sinceS, checkedS string
	var seconds int64
	var alerted int
	if err := db.QueryRow(`SELECT offline_since, offline_checked_at, offline_seconds, offline_alerted FROM hosting_machines WHERE id=?`, m.ID).Scan(&sinceS, &checkedS, &seconds, &alerted); err != nil {
		return
	}
	if !known {
		if checkedS != "" {
			_, _ = db.Exec(`UPDATE hosting_machines SET offline_checked_at='' WHERE id=?`, m.ID)
		}
		return
	}
	since, _ := parseSQLTime(sinceS)
	if online || !isRented(m) {
		if sinceS == "" && alerted == 0 {
			return
		}
		if _, err := db.Exec(`UPDATE hosting_machines SET offline_since='', offline_checked_at='', offline_seconds=0, offline_alerted=0 WHERE id=?`, m.ID); err != nil {
			return
		}
		if online && alerted == 1 && m.TenantID != "" {
			if t, _ := dbTenantGet(db, m.TenantID); t != nil {
				ctx.Emit("hosting.machine.recovered", healthPayload(m, t, since))
			}
		}
		return
	}
	at := now()
	if sinceS == "" {
		_, _ = db.Exec(`UPDATE hosting_machines SET offline_since=?, offline_checked_at=?, offline_seconds=0 WHERE id=?`, sqlTime(at), sqlTime(at), m.ID)
		return
	}
	if checked, ok := parseSQLTime(checkedS); ok {
		seconds += int64(min(max(at.Sub(checked), 0), maxOfflineGap) / time.Second)
	}
	_, _ = db.Exec(`UPDATE hosting_machines SET offline_checked_at=?, offline_seconds=? WHERE id=?`, sqlTime(at), seconds, m.ID)
	if alerted == 1 {
		return
	}
	t, _ := dbTenantGet(db, m.TenantID)
	if t == nil {
		return
	}
	profile, _ := dbProfileGet(db, t.ProfileKey)
	limit := offlineAlertAfter(profile, t)
	if limit <= 0 || time.Duration(seconds)*time.Second < limit {
		return
	}
	res, err := db.Exec(`UPDATE hosting_machines SET offline_alerted=1 WHERE id=? AND offline_alerted=0`, m.ID)
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n == 1 {
		payload := healthPayload(m, t, since)
		payload["offline_minutes"] = seconds / 60
		ctx.Emit("hosting.machine.unreachable", payload)
	}
}

// runManagementCheck runs one check in the background so a slow Mac never
// holds up the sweep. Tests swap it for a synchronous call.
var runManagementCheck = func(fn func()) { go fn() }

// checkManagement signs in to every rented Mac whose renter is an
// administrator and runs a harmless command as root. Three failures in a row
// while the Mac is online mean the renter, or a change on the Mac, broke
// Hosting's access.
func (a *App) checkManagement(ctx *sdk.AppCtx) {
	db := ctx.AppDB()
	rows, err := db.Query(machineSelect+` WHERE online=1 AND state IN ('assigned','suspended') AND (mgmt_checked_at='' OR mgmt_checked_at<=?)
		AND EXISTS (SELECT 1 FROM hosting_tenants t WHERE t.id=hosting_machines.tenant_id AND t.customer_role='admin')
		AND EXISTS (SELECT 1 FROM hosting_pools p WHERE p.key=hosting_machines.pool_key AND p.execution_enabled=1)
		ORDER BY id`, sqlTime(now().Add(-mgmtCheckEvery)))
	if err != nil {
		return
	}
	var list []*Machine
	for rows.Next() {
		if m, err := scanMachine(rows); err == nil {
			list = append(list, m)
		}
	}
	rows.Close()
	for _, m := range list {
		if op, err := activeOperationFor(db, m.TenantID, m.ID); err != nil || op != nil {
			continue // a restart or key change is in progress
		}
		// Taking the check moves its time, so a check never runs twice.
		started := sqlTime(now())
		res, err := db.Exec(`UPDATE hosting_machines SET mgmt_checked_at=? WHERE id=? AND (mgmt_checked_at='' OR mgmt_checked_at<=?)`, started, m.ID, sqlTime(now().Add(-mgmtCheckEvery)))
		if err != nil {
			continue
		}
		if n, _ := res.RowsAffected(); n == 1 {
			runManagementCheck(func() { a.checkManagementOf(ctx, m, started) })
		}
	}
}

func (a *App) checkManagementOf(ctx *sdk.AppCtx, m *Machine, started string) {
	db := ctx.AppDB()
	want := marker("health", "management")
	env := &stepEnv{instance: m.InstanceID, projectID: ctx.CurrentProject()}
	res, err := runCommand(ctx, env, asRoot(`printf '`+want+`\n'`), 30)
	ok := err == nil && res.ExitCode == 0 && strings.Contains(res.Output, want)
	if !ok {
		// Only a Mac that Instances sees online and that nothing else touched
		// meanwhile counts as a failure.
		inst, getErr := instanceGet(ctx, ctx.CurrentProject(), m.InstanceID)
		if getErr != nil || !inst.online() {
			return
		}
		var runs int
		if db.QueryRow(`SELECT COUNT(*) FROM hosting_operations WHERE machine_id=? AND (status IN ('queued','running','waiting') OR finished_at>=?)`, m.ID, started).Scan(&runs) != nil || runs > 0 {
			return
		}
	}
	fresh, _ := dbMachineGet(db, m.ID)
	if fresh == nil || fresh.TenantID != m.TenantID || fresh.InstanceID != m.InstanceID {
		return
	}
	t, _ := dbTenantGet(db, m.TenantID)
	if t == nil {
		return
	}
	var failures, alerted int
	var sinceS string
	if db.QueryRow(`SELECT mgmt_failures, mgmt_since, mgmt_alerted FROM hosting_machines WHERE id=?`, m.ID).Scan(&failures, &sinceS, &alerted) != nil {
		return
	}
	if ok {
		_, _ = db.Exec(`UPDATE hosting_machines SET mgmt_failures=0, mgmt_since='', mgmt_alerted=0 WHERE id=?`, m.ID)
		if alerted == 1 {
			since, _ := parseSQLTime(sinceS)
			ctx.Emit("hosting.machine.management_restored", healthPayload(m, t, since))
		}
		return
	}
	failures++
	if sinceS == "" {
		sinceS = started
	}
	lost := failures >= mgmtFailuresAlert && alerted == 0
	_, _ = db.Exec(`UPDATE hosting_machines SET mgmt_failures=?, mgmt_since=?, mgmt_alerted=? WHERE id=?`, failures, sinceS, boolToInt(lost || alerted == 1), m.ID)
	if lost {
		since, _ := parseSQLTime(sinceS)
		ctx.Logger().Warn("hosting lost its management access", "machine_id", m.ID, "tenant_id", t.ID)
		ctx.Emit("hosting.machine.management_lost", healthPayload(m, t, since))
	}
}

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	sdk "github.com/apteva/app-sdk"
)

// Administrator access and Screen Sharing on dedicated Macs.
//
// Once a customer has had administrator rights, nothing that runs on the Mac
// or is reported by it can be trusted until it was wiped from outside. So:
// nothing valuable is kept on the machine, ending or suspending a tenant
// never depends on it (Instances closes the public SSH port on the server
// side), and the machine is not sold again before an operator confirms a full
// wipe.

const (
	RoleStandard = "standard"
	RoleAdmin    = "admin"
)

// Instances' public SSH for a reverse-tunnel machine, as Hosting last saw it.
const (
	PublicSSHOpen   = "open"
	PublicSSHPaused = "paused"
	PublicSSHOff    = "off"
)

const wipeRequiredReason = "a renter had administrator rights: erase this Mac from outside, reinstall it, then run hosting_machine_wipe_confirm"

func (t *Tenant) admin() bool { return t != nil && t.CustomerRole == RoleAdmin }

// accessArg is the last argument of the macOS access script. Empty for a
// standard account, whose commands stay exactly as before.
func (t *Tenant) accessArg() string {
	if t == nil {
		return ""
	}
	var parts []string
	if t.admin() {
		parts = append(parts, "admin")
	}
	if t.ScreenSharing {
		parts = append(parts, "screen")
	}
	return strings.Join(parts, ",")
}

// ─── Profile settings ────────────────────────────────────────────────────

// AccessSettings is the dedicated-machine part of a profile's settings.
type AccessSettings struct {
	CustomerRole  string `json:"customer_role,omitempty"`
	ScreenSharing bool   `json:"screen_sharing,omitempty"`
	// OfflineAlertMinutes: how long a rented machine may be offline before
	// hosting.machine.unreachable. 0 turns it off.
	OfflineAlertMinutes *int64 `json:"offline_alert_minutes,omitempty"`
}

func (p *Profile) access() AccessSettings {
	var s AccessSettings
	if p != nil {
		_ = json.Unmarshal(p.Settings, &s)
	}
	return s
}

const defaultAdminOfflineMinutes = 15

// offlineAlertAfter is the profile's offline_alert_minutes. Unset, it is 15
// minutes for administrator tenants and off for everyone else.
func offlineAlertAfter(p *Profile, t *Tenant) time.Duration {
	if m := p.access().OfflineAlertMinutes; m != nil {
		return time.Duration(*m) * time.Minute
	}
	if t.admin() {
		return defaultAdminOfflineMinutes * time.Minute
	}
	return 0
}

// validateAccessSettings checks the dedicated-machine settings; pool is nil
// for a backend without a pool.
func validateAccessSettings(p *Profile, pool *Pool, product *Product) error {
	var raw map[string]any
	_ = json.Unmarshal(p.Settings, &raw)
	hosts := pool != nil && pool.ManagedBy == ""
	if v, ok := raw["offline_alert_minutes"]; ok {
		n, isNum := v.(float64)
		if !isNum || n < 0 || n > 7*24*60 || n != math.Trunc(n) {
			return errors.New("offline_alert_minutes must be a whole number of minutes from 0 (off) to 10080")
		}
		if !hosts {
			return errors.New("offline_alert_minutes is only for machine_pool profiles on Instances hosts")
		}
	}
	role, hasRole := raw["customer_role"]
	if hasRole && role != RoleStandard && role != RoleAdmin {
		return errors.New("customer_role must be standard or admin")
	}
	screen, hasScreen := raw["screen_sharing"]
	if _, isBool := screen.(bool); hasScreen && !isBool {
		return errors.New("screen_sharing must be true or false")
	}
	if (hasRole || hasScreen) && !(hosts && pool.Platform == "macos") {
		return errors.New("customer_role and screen_sharing are only for machine_pool profiles on a macOS pool")
	}
	if role == RoleAdmin {
		if !pool.AdminAccess {
			return fmt.Errorf("pool %s does not allow administrator access; set admin_access=true on a pool kept for it with hosting_pool_upsert", pool.Key)
		}
		if product != nil && product.runsContainer() {
			return errors.New("customer_role admin needs a product that gives the bare machine, such as ssh-access")
		}
	}
	return nil
}

// ─── Pools that allow administrator access ───────────────────────────────

// adminMachineIssue says why a machine cannot be in an admin_access pool.
func adminMachineIssue(connectMode, serial, endpointSource string) string {
	switch {
	case connectMode != "reverse_tunnel":
		return "an admin_access pool only takes Macs connected through a reverse tunnel, because that is the only connection Hosting can close without the Mac"
	case strings.TrimSpace(serial) == "":
		return "an admin_access pool needs the Mac's serial number"
	case endpointSource == "manual":
		return "an admin_access pool cannot use a public_host set by hand: Hosting could not close it"
	}
	return ""
}

// checkPoolAdminChange guards switching admin_access on a pool.
func checkPoolAdminChange(db *sql.DB, key string, was, want bool) error {
	if was == want {
		return nil
	}
	if want {
		machines, err := dbMachineList(db, key, "")
		if err != nil {
			return err
		}
		for _, m := range machines {
			if issue := adminMachineIssue(m.ConnectMode, m.Serial, m.EndpointSource); issue != "" {
				return fmt.Errorf("machine %d: %s", m.ID, issue)
			}
			if m.State == MachineAvailable || m.State == MachineReserved {
				return fmt.Errorf("machine %d is %s; quarantine it before switching admin_access on, so inspect checks it for recovery files first", m.ID, m.State)
			}
		}
		return nil
	}
	profiles, err := dbProfileList(db, false)
	if err != nil {
		return err
	}
	for _, p := range profiles {
		if p.PoolKey == key && p.access().CustomerRole == RoleAdmin {
			return fmt.Errorf("profile %s gives administrator access on this pool; change it first", p.Key)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM hosting_tenants t LEFT JOIN hosting_profiles p ON p.key=t.profile_key LEFT JOIN hosting_machines m ON m.id=t.machine_id
		WHERE t.customer_role='admin' AND t.status!='released' AND (m.pool_key=? OR (m.id IS NULL AND p.pool_key=?))`, key, key).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("%d administrator tenant(s) still use this pool", n)
	}
	return nil
}

// checkSerialNotMarked refuses to bring a Mac that waits for a full wipe back
// under a new machine row. self is the row being edited (0 when adding).
func checkSerialNotMarked(db querier, serial, platform string, self int64) error {
	serial = strings.TrimSpace(serial)
	if platform != "macos" {
		return nil
	}
	var id sql.NullInt64
	if serial == "" {
		if err := db.QueryRow(`SELECT MIN(id) FROM hosting_machines WHERE wipe_required=1 AND id!=?`, self).Scan(&id); err != nil {
			return err
		}
		if id.Valid {
			return fmt.Errorf("serial required: machine %d is waiting for a full wipe, and Hosting must be able to tell this is another Mac", id.Int64)
		}
		return nil
	}
	if err := db.QueryRow(`SELECT MIN(id) FROM hosting_machines WHERE wipe_required=1 AND id!=? AND UPPER(TRIM(serial))=UPPER(?)`, self, serial).Scan(&id); err != nil {
		return err
	}
	if id.Valid {
		return fmt.Errorf("this Mac is machine %d and is waiting for a full wipe; wipe it, then use hosting_machine_wipe_confirm on machine %d", id.Int64, id.Int64)
	}
	return nil
}

// assignMachineTx gives a free machine to a tenant. A Mac that goes to an
// administrator is marked for a full wipe in the same statement, before the
// customer can reach it.
func assignMachineTx(tx *sql.Tx, t *Tenant, machineID int64) (bool, error) {
	res, err := tx.Exec(`UPDATE hosting_machines SET state='preparing', state_reason='', tenant_id=?,
		wipe_required=CASE WHEN ? THEN 1 ELSE wipe_required END, wipe_tenant_id=CASE WHEN ? THEN ? ELSE wipe_tenant_id END,
		wipe_after=CASE WHEN ? THEN '' ELSE wipe_after END, updated_at=CURRENT_TIMESTAMP
		WHERE id=? AND tenant_id IS NULL AND wipe_required=0 AND state IN ('available','reserved')`,
		t.ID, t.admin(), t.admin(), t.ID, t.admin(), machineID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// ─── Public SSH: closing and reopening ───────────────────────────────────

func pausePublicSSH(ctx *sdk.AppCtx, instanceID int64, paused bool) error {
	var out map[string]any
	return ctx.PlatformAPI().CallAppResult("instances", "instance_public_ssh_pause",
		withProject(ctx.CurrentProject(), map[string]any{"id": instanceID, "paused": paused}), &out)
}

func setPublicSSHState(db querier, machineID int64, state string) error {
	_, err := db.Exec(`UPDATE hosting_machines SET public_ssh=?, updated_at=CURRENT_TIMESTAMP WHERE id=?`, state, machineID)
	return err
}

// closePublicSSH cuts customers off on the server side, without the machine.
// It succeeds only when customers certainly have no way in.
func closePublicSSH(ctx *sdk.AppCtx, m *Machine) error {
	err := pausePublicSSH(ctx, m.InstanceID, true)
	if err == nil {
		return setPublicSSHState(ctx.AppDB(), m.ID, PublicSSHPaused)
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "public ssh is off") {
		return setPublicSSHState(ctx.AppDB(), m.ID, PublicSSHOff)
	}
	if strings.Contains(msg, "no reverse tunnel") || strings.Contains(msg, "not found") {
		// The tunnel or the instance may be gone, which closes the port too;
		// but "not found" could also mean an Instances version without the
		// tool. Ask Instances how the machine is reached now.
		inst, getErr := instanceGet(ctx, ctx.CurrentProject(), m.InstanceID)
		if instanceMissing(getErr) {
			return setPublicSSHState(ctx.AppDB(), m.ID, PublicSSHOff)
		}
		if getErr != nil {
			return getErr
		}
		host, port, _ := customerEndpoint(inst)
		if host == "" {
			return setPublicSSHState(ctx.AppDB(), m.ID, PublicSSHOff)
		}
		return fmt.Errorf("the machine still answers at %s:%d and Instances could not close it (needs Instances 0.24.0 or later): %w", host, port, err)
	}
	return err
}

// closeWanted: the last thing asked for this tenant is a suspend or a
// release, so customers must stay out whatever run is still in flight.
func closeWanted(db querier, tenantID string) (bool, error) {
	var kind string
	err := db.QueryRow(`SELECT kind FROM hosting_operations WHERE tenant_id=? AND kind IN ('provision','reinstall','resume','suspend','release') ORDER BY rowid DESC LIMIT 1`, tenantID).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return kind == OpSuspend || kind == OpRelease, err
}

func (a *App) stepClosePublicSSH(ctx *sdk.AppCtx, env *stepEnv) error {
	if env.machine == nil {
		return nil
	}
	if err := closePublicSSH(ctx, env.machine); err != nil {
		// Never a success: the customer may still be connected.
		return pending("public SSH is not closed yet: " + err.Error())
	}
	if env.op.Kind == OpRelease {
		_, err := ctx.AppDB().Exec(`UPDATE hosting_machines SET wipe_after=? WHERE id=? AND wipe_required=1 AND wipe_after=''`, sqlTime(now()), env.machine.ID)
		return err
	}
	return nil
}

// stepOpenPublicSSH lets the customer in, after the account was set up and
// verified over the management tunnel.
func (a *App) stepOpenPublicSSH(ctx *sdk.AppCtx, env *stepEnv) error {
	db := ctx.AppDB()
	const closing = "a suspend or release was requested; public SSH stays closed"
	if closed, err := closeWanted(db, env.tenant.ID); err != nil {
		return err
	} else if closed {
		return skipped(closing)
	}
	inst, err := instanceGet(ctx, env.projectID, env.instance)
	if err != nil {
		return pending(err.Error())
	}
	if inst.ConnectMode != "reverse_tunnel" {
		return fmt.Errorf("instance %d is no longer reached through a reverse tunnel; administrator access needs one", inst.ID)
	}
	if _, _, issue := customerEndpoint(inst); issue != "" {
		return errors.New(issue)
	}
	if err := pausePublicSSH(ctx, env.instance, false); err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "not found") || strings.Contains(msg, "unknown tool") {
			return fmt.Errorf("instance_public_ssh_pause failed (administrator access needs Instances 0.24.0 or later): %w", err)
		}
		return pending("public SSH could not be opened (needs Instances 0.24.0 or later): " + err.Error())
	}
	// A suspend or release may have come in between.
	closed, err := closeWanted(db, env.tenant.ID)
	if err != nil || closed {
		if closeErr := closePublicSSH(ctx, env.machine); closeErr != nil {
			return pending("public SSH is not closed yet: " + closeErr.Error())
		}
		if err != nil {
			return err
		}
		return skipped(closing)
	}
	if err := a.refreshMachine(ctx, env.machine); err != nil {
		return pending(err.Error())
	}
	m, err := requireMachine(db, env.machine.ID)
	if err != nil {
		return err
	}
	if m.PublicSSH != PublicSSHOpen {
		return pending("Instances reports public SSH as " + firstNonEmpty(m.PublicSSH, "missing"))
	}
	_, err = db.Exec(`UPDATE hosting_machines SET wipe_after='' WHERE id=?`, m.ID)
	return err
}

// stepRevokeTry removes the account when the Mac still obeys. The tenancy
// ends either way: public SSH is already closed.
func (a *App) stepRevokeTry(ctx *sdk.AppCtx, env *stepEnv) error {
	why := ""
	if env.pool != nil && !env.pool.ExecutionEnabled {
		why = "execution is switched off for pool " + env.pool.Key
	} else {
		for _, step := range []string{"revoke", "verify_revoked"} {
			if err := a.runAccessStep(ctx, env, step); err != nil {
				why = err.Error()
				break
			}
		}
	}
	if why == "" {
		return nil
	}
	_ = recordEvent(ctx.AppDB(), env.tenant.ID, "access.revoke_failed", "hosting", map[string]any{"operation_id": env.op.ID, "machine_id": env.machine.ID, "error": why})
	return skipped("the Mac did not confirm that the account was disabled; public SSH is closed: " + why)
}

// enforceClosed closes public SSH again on every Mac that must be closed: an
// administrator tenant whose last request is a suspend or release (its run
// may be waiting behind another one), or a Mac waiting for a full wipe.
func (a *App) enforceClosed(ctx *sdk.AppCtx) {
	db := ctx.AppDB()
	rows, err := db.Query(machineSelect + ` WHERE wipe_required=1 AND public_ssh='open' ORDER BY id`)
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
		if m.TenantID != "" {
			if closed, err := closeWanted(db, m.TenantID); err != nil || !closed {
				continue
			}
		}
		if err := closePublicSSH(ctx, m); err != nil {
			ctx.Logger().Warn("hosting public SSH not closed yet", "machine_id", m.ID, "tenant_id", m.TenantID, "err", err)
		}
	}
}

// ─── Password ────────────────────────────────────────────────────────────

const (
	minPasswordLength = 8
	maxPasswordLength = 128
)

var errPasswordAgain = errors.New("the password was not set; send it again (Hosting does not keep it)")

func passwordArg(args map[string]any) (string, error) {
	pw, ok := args["password"].(string)
	if !ok || pw == "" {
		return "", errors.New("password required")
	}
	if !utf8.ValidString(pw) || strings.ContainsFunc(pw, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", errors.New("the password must not contain line breaks or control characters")
	}
	if n := utf8.RuneCountInString(pw); n < minPasswordLength || n > maxPasswordLength {
		return "", fmt.Errorf("the password must have %d to %d characters", minPasswordLength, maxPasswordLength)
	}
	return pw, nil
}

// toolTenantPasswordSet sets the customer's account password on the Mac, for
// sudo and Screen Sharing. The password goes to the machine on standard input
// and nowhere else: it is not stored, logged, returned or put in an event.
func (a *App) toolTenantPasswordSet(callCtx context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	if c := sdk.CallerFrom(callCtx); c != nil && c.AgentID > 0 && c.AppInstallID == 0 {
		// An agent's tool calls stay in its conversation, password included.
		return nil, errors.New("agents cannot set a password: it would stay in the conversation; the customer sets it through your site")
	}
	pw, err := passwordArg(args)
	if err != nil {
		return nil, err
	}
	db := ctx.AppDB()
	t, err := resolveTenant(db, args)
	if err != nil {
		return nil, err
	}
	if !t.admin() && !t.ScreenSharing {
		return nil, errors.New("this tenant signs in with SSH keys only; passwords are for profiles with customer_role admin or screen_sharing")
	}
	if t.Status != TenantActive || t.MachineID == 0 {
		return nil, fmt.Errorf("cannot set a password for tenant %s while it is %s", t.ID, t.Status)
	}
	if len(t.AccessKeys) == 0 {
		return nil, errors.New("add an SSH key first; the account is created with it")
	}
	m, err := requireMachine(db, t.MachineID)
	if err != nil {
		return nil, err
	}
	pool, err := requirePool(db, m.PoolKey)
	if err != nil {
		return nil, err
	}
	if !pool.ExecutionEnabled {
		return nil, errors.New("execution is switched off for pool " + pool.Key)
	}
	op, token, err := startPasswordRun(db, t, m, firstNonEmpty(actor(args), "tool"))
	if err != nil {
		return nil, err
	}
	stop := keepLease(db, op.ID, token)
	env, err := a.loadStepEnv(ctx, op)
	if err == nil {
		env.stdin = pw
		err = a.runAccessStep(ctx, env, "set_password")
	}
	stop()
	if err != nil {
		// Whatever answered, never pass the password on.
		err = errors.New(strings.ReplaceAll(err.Error(), pw, "[password]"))
		a.failOperation(ctx, op, token, "set_password", err)
		return nil, err
	}
	if !advanceOperation(db, op, token, "set_password", "ok", "") {
		return nil, errPasswordAgain
	}
	a.finishOperation(ctx, op, token)
	t, err = dbTenantGet(db, t.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"tenant": t, "password_set": true}, nil
}

// startPasswordRun takes the machine's run slot with a row that says nothing
// about the password. It is created running, so the worker never picks it up
// unless this process dies; then it fails and the caller sends it again.
func startPasswordRun(db *sql.DB, t *Tenant, m *Machine, actorName string) (*Operation, string, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()
	if active, err := activeOperationFor(tx, t.ID, m.ID); err != nil {
		return nil, "", err
	} else if active != nil {
		return nil, "", fmt.Errorf("the machine is busy with a %s run; try again in a moment", active.Kind)
	}
	id, token := newOperationID(), newLeaseToken()
	at := sqlTime(now())
	if _, err := tx.Exec(`INSERT INTO hosting_operations (id, kind, tenant_id, machine_id, instance_id, steps_json, status, actor, lease_token, lease_until, step_started_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, '["set_password"]', 'running', ?, ?, ?, ?, ?, ?)`,
		id, OpPassword, t.ID, m.ID, nullInt(m.InstanceID), actorName, token, sqlTime(now().Add(leaseDuration)), at, at, at); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, "", errors.New("the machine is busy with another run; try again in a moment")
		}
		return nil, "", err
	}
	op, err := dbOperationGet(tx, id)
	if err != nil {
		return nil, "", err
	}
	return op, token, tx.Commit()
}

// ─── Reinstall by support ────────────────────────────────────────────────

const manualReinstallMessage = "This Mac must be erased and reinstalled by support. Nothing was changed on it. When it is ready, support releases this tenant and creates a new one with the same external_ref."

// requestManualReinstall records that an administrator tenant wants its Mac
// reinstalled. Hosting cannot erase such a Mac: anything it would run there
// could have been changed by the renter.
func (a *App) requestManualReinstall(ctx *sdk.AppCtx, t *Tenant, actorName string) (*Tenant, error) {
	switch t.Status {
	case TenantActive, TenantSuspended:
	default:
		return nil, fmt.Errorf("cannot reinstall tenant %s while it is %s", t.ID, t.Status)
	}
	db := ctx.AppDB()
	at := now()
	res, err := db.Exec(`UPDATE hosting_tenants SET reinstall_requested_at=?, updated_at=CURRENT_TIMESTAMP WHERE id=? AND reinstall_requested_at=''`, sqlTime(at), t.ID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		_ = recordEvent(db, t.ID, "reinstall.requested", firstNonEmpty(actorName, "tool"), map[string]any{"machine_id": t.MachineID, "manual_required": true})
		ctx.Emit("hosting.tenant.reinstall_requested", map[string]any{"tenant_id": t.ID, "external_ref": t.ExternalRef, "profile": t.ProfileKey,
			"machine_id": t.MachineID, "requested_at": at.UTC().Format(time.RFC3339), "manual_required": true})
	}
	return dbTenantGet(db, t.ID)
}

// ─── Wipe confirmation ───────────────────────────────────────────────────

// wipeConfirmations are what the operator checked by hand. All must be true.
var wipeConfirmations = []struct{ key, text string }{
	{"activation_lock_off", "Activation Lock is off"},
	{"disk_erased_and_macos_reinstalled", "the disk was erased and macOS reinstalled from outside the running system"},
	{"disk_encryption_checked", "disk encryption is set as this pool expects"},
	{"management_password_replaced", "the management account has a new password"},
}

// toolMachineWipeConfirm lifts wipe_required. Hosting cannot see a wipe from
// the Mac itself, so it relies on the operator's word plus what the server
// side shows: the old instance is gone and the new one was created after the
// customer was cut off.
func (a *App) toolMachineWipeConfirm(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	db := ctx.AppDB()
	m, err := requireMachine(db, int64Arg(args, "machine_id"))
	if err != nil {
		return nil, err
	}
	if !m.WipeRequired {
		return nil, fmt.Errorf("machine %d is not waiting for a wipe", m.ID)
	}
	if m.TenantID != "" {
		return nil, fmt.Errorf("machine %d has tenant %s; release it first", m.ID, m.TenantID)
	}
	if err := confirmMachine(args, m); err != nil {
		return nil, err
	}
	who := strArg(args, "actor")
	if who == "" {
		return nil, errors.New("actor required: who checked the wipe")
	}
	given := mapArg(args, "confirmations")
	var missing []string
	for _, c := range wipeConfirmations {
		if ok, isBool := given[c.key].(bool); !isBool || !ok {
			missing = append(missing, c.key+" ("+c.text+")")
		}
	}
	if len(missing) > 0 {
		return nil, errors.New("confirmations missing: " + strings.Join(missing, "; "))
	}
	if active, err := activeOperationFor(db, "", m.ID); err != nil {
		return nil, err
	} else if active != nil {
		return nil, fmt.Errorf("machine %d is busy with %s run %s", m.ID, active.Kind, active.ID)
	}
	cutOff, ok := parseSQLTime(m.WipeAfter)
	if !ok {
		return nil, fmt.Errorf("machine %d has no record of when its last renter was cut off; check its release run first", m.ID)
	}
	newID := int64Arg(args, "instance_id")
	if newID <= 0 {
		return nil, errors.New("instance_id required: add the reinstalled Mac to Instances first and give its new id")
	}
	if newID == m.InstanceID {
		return nil, fmt.Errorf("instance %d is the one the renter had; the reinstalled Mac needs a new instance", newID)
	}
	project := ctx.CurrentProject()
	switch old, err := instanceGet(ctx, project, m.InstanceID); {
	case instanceMissing(err):
	case err != nil:
		return nil, fmt.Errorf("instances: %w", err)
	case old.Status != "destroyed":
		return nil, fmt.Errorf("old instance %d is still in Instances (%s); remove it first so its keys and tunnel stop working", m.InstanceID, old.Status)
	}
	inst, err := instanceGet(ctx, project, newID)
	if err != nil {
		return nil, fmt.Errorf("instances: %w", err)
	}
	created, ok := parseSQLTime(inst.CreatedAt)
	if !ok || created.Before(cutOff) {
		return nil, fmt.Errorf("instance %d was not created after the last renter was cut off (%s), so it does not prove a reinstall", newID, m.WipeAfter)
	}
	pool, err := requirePool(db, m.PoolKey)
	if err != nil {
		return nil, err
	}
	if inst.Platform != "" && inst.Platform != pool.Platform {
		return nil, fmt.Errorf("instance %d is %s but pool %s is %s", newID, inst.Platform, pool.Key, pool.Platform)
	}
	if pool.AdminAccess {
		if issue := adminMachineIssue(inst.ConnectMode, m.Serial, "instances"); issue != "" {
			return nil, errors.New(issue)
		}
	}
	var history []any
	_ = json.Unmarshal(m.WipeLog, &history)
	entry := map[string]any{"at": now().UTC().Format(time.RFC3339), "actor": who, "tenant_id": m.WipeTenantID, "old_instance_id": m.InstanceID, "new_instance_id": newID}
	for _, c := range wipeConfirmations {
		entry[c.key] = true
	}
	history = append(history, entry)
	host, port, issue := customerEndpoint(inst)
	res, err := db.Exec(`UPDATE hosting_machines SET instance_id=?, wipe_required=0, wipe_tenant_id='', wipe_after='', wipe_log_json=?,
		state='quarantined', state_reason='wipe confirmed; run inspect', script_hashes_json='{}',
		management_user=CASE WHEN ?!='' THEN ? ELSE management_user END,
		online=?, connect_mode=?, public_ssh=?, public_host=?, public_port=?, endpoint_issue=?, endpoint_source='instances',
		offline_since='', offline_checked_at='', offline_seconds=0, offline_alerted=0, mgmt_checked_at='', mgmt_failures=0, mgmt_since='', mgmt_alerted=0,
		updated_at=CURRENT_TIMESTAMP
		WHERE id=? AND instance_id=? AND wipe_required=1 AND tenant_id IS NULL`,
		newID, jsonOrEmpty(history, "[]"), strArg(args, "management_user"), strArg(args, "management_user"),
		boolToInt(inst.online()), inst.ConnectMode, inst.publicSSHState(), host, port, issue, m.ID, m.InstanceID)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, fmt.Errorf("instance %d is already a machine in a pool", newID)
		}
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, errors.New("the machine changed while the request was being made; check it and try again")
	}
	if m.WipeTenantID != "" {
		_ = recordEvent(db, m.WipeTenantID, "machine.wipe_confirmed", who, entry)
	}
	ctx.Logger().Info("hosting machine wipe confirmed", "machine_id", m.ID, "old_instance_id", m.InstanceID, "instance_id", newID, "actor", who)
	ctx.Emit("hosting.machine.wipe_confirmed", map[string]any{"machine_id": m.ID, "pool_key": m.PoolKey, "instance_id": newID, "old_instance_id": m.InstanceID, "actor": who})
	m, err = dbMachineGet(db, m.ID)
	return map[string]any{"machine": m, "next": "run hosting_machine_inspect; the Mac is not for sale before it passes"}, err
}

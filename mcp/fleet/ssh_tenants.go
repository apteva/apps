package main

// Tools and storage for remote tenants reached through Fleet's own SSH
// tunnel (transport=ssh_tunnel), plus the management labels every tenant
// carries. Fleet never manages these servers' processes, data or domains:
// it forwards one loopback port and nothing else.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const sshRegistrationTTL = 7 * 24 * time.Hour

type sshRegistration struct {
	ID         string
	Host       string
	Port       int
	User       string
	RemotePort int
	KeyEnc     []byte
	PublicKey  string
	CreatedAt  time.Time
}

func validManagement(m string) bool {
	switch m {
	case ManagementFleet, ManagementClientServerUs, ManagementClient:
		return true
	}
	return false
}

// -- store ------------------------------------------------------------------

func (s *store) insertSSHRegistration(r *sshRegistration, actor string) error {
	_, err := s.db.Exec(`INSERT INTO fleet_ssh_registrations(id,ssh_host,ssh_port,ssh_user,remote_port,key_enc,public_key,created_by,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, r.ID, r.Host, r.Port, r.User, r.RemotePort, r.KeyEnc, r.PublicKey, actor, r.CreatedAt)
	return err
}

func (s *store) sshRegistration(id string) (*sshRegistration, error) {
	r := &sshRegistration{}
	err := s.db.QueryRow(`SELECT id,ssh_host,ssh_port,ssh_user,remote_port,key_enc,public_key,created_at
		FROM fleet_ssh_registrations WHERE id=?`, id).Scan(&r.ID, &r.Host, &r.Port, &r.User, &r.RemotePort, &r.KeyEnc, &r.PublicKey, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("unknown ssh_registration_id; run tenant_ssh_prepare first")
	}
	if err != nil {
		return nil, err
	}
	if time.Since(r.CreatedAt) > sshRegistrationTTL {
		_, _ = s.db.Exec(`DELETE FROM fleet_ssh_registrations WHERE id=?`, id)
		return nil, errors.New("ssh_registration_id expired; run tenant_ssh_prepare again")
	}
	return r, nil
}

func (s *store) deleteSSHRegistration(id string) {
	_, _ = s.db.Exec(`DELETE FROM fleet_ssh_registrations WHERE id=?`, id)
}

func (s *store) sshKeys(tenantID string) (current, pending []byte, err error) {
	err = s.db.QueryRow(`SELECT ssh_key_enc, ssh_pending_key_enc FROM fleet_tenants WHERE id=?`, tenantID).Scan(&current, &pending)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	return current, pending, err
}

func (s *store) setSSHKey(tenantID string, enc []byte) error {
	_, err := s.db.Exec(`UPDATE fleet_tenants SET ssh_key_enc=?, updated_at=? WHERE id=?`, enc, time.Now().UTC(), tenantID)
	return err
}

func (s *store) setSSHPendingKey(tenantID string, enc []byte) error {
	_, err := s.db.Exec(`UPDATE fleet_tenants SET ssh_pending_key_enc=?, updated_at=? WHERE id=?`, enc, time.Now().UTC(), tenantID)
	return err
}

func (s *store) promoteSSHPendingKey(tenantID string) error {
	_, err := s.db.Exec(`UPDATE fleet_tenants SET ssh_key_enc=ssh_pending_key_enc, ssh_pending_key_enc=NULL, updated_at=?
		WHERE id=? AND ssh_pending_key_enc IS NOT NULL`, time.Now().UTC(), tenantID)
	return err
}

func (s *store) updateSSHTarget(t *Tenant) error {
	_, err := s.db.Exec(`UPDATE fleet_tenants SET ssh_host=?, ssh_port=?, ssh_host_key=?, updated_at=? WHERE id=?`,
		t.SSHHost, t.SSHPort, t.SSHHostKey, time.Now().UTC(), t.ID)
	return err
}

func (s *store) setManagement(tenantID, management, clientRef string) error {
	_, err := s.db.Exec(`UPDATE fleet_tenants SET management=?, client_ref=?, updated_at=? WHERE id=?`,
		management, clientRef, time.Now().UTC(), tenantID)
	return err
}

// -- tunnel plumbing ----------------------------------------------------------

func (a *App) sshConfig(t *Tenant, keyEnc []byte) (sshTunnelConfig, error) {
	if !t.UsesSSHTunnel() {
		return sshTunnelConfig{}, errors.New("tenant is not reached through an SSH tunnel")
	}
	pins, err := parseHostKeyPins(t.SSHHostKey)
	if err != nil {
		return sshTunnelConfig{}, fmt.Errorf("tenant %s has no valid pinned host key: %w", t.ID, err)
	}
	if len(keyEnc) == 0 {
		return sshTunnelConfig{}, fmt.Errorf("tenant %s has no SSH key", t.ID)
	}
	key, err := a.keys.open(keyEnc)
	if err != nil {
		return sshTunnelConfig{}, fmt.Errorf("decrypt tenant SSH key: %w", err)
	}
	return sshTunnelConfig{
		TenantID: t.ID, Host: t.SSHHost, Port: t.SSHPort, User: t.SSHUser,
		Pins: pins, RemotePort: t.RemotePort, PrivateKey: key,
	}, nil
}

func (a *App) sshTunnelBaseURL(t *Tenant) (string, error) {
	current, _, err := a.store.sshKeys(t.ID)
	if err != nil {
		return "", err
	}
	cfg, err := a.sshConfig(t, current)
	if err != nil {
		return "", err
	}
	return a.tunnels().baseURL(cfg)
}

func (a *App) tunnels() *sshTunnels {
	a.sshTunnelOnce.Do(func() {
		if a.sshTunnelSet == nil {
			a.sshTunnelSet = newSSHTunnels()
		}
	})
	return a.sshTunnelSet
}

// refuseForSSHTenant is the guard for every tool that manages a server's
// processes, data or domains. Those tools already refuse kind=remote; the
// explicit check keeps the message clear and survives future refactors.
func refuseForSSHTenant(t *Tenant, action string) error {
	if t.UsesSSHTunnel() {
		return fmt.Errorf("tenant %s is a connected server reached over SSH; Fleet does not %s it", t.ID, action)
	}
	return nil
}

func refuseForClientManaged(t *Tenant, action string) error {
	if t != nil && t.Management == ManagementClient {
		return fmt.Errorf("tenant %s is client_managed; Fleet does not %s it (change the label with tenant_set_management if we manage it)", t.ID, action)
	}
	return nil
}

func newSSHRegistrationID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	return "sshreg_" + hex.EncodeToString(b)
}

// -- tenant_ssh_prepare -------------------------------------------------------

func (a *App) toolSSHPrepare(_ *sdk.AppCtx, args map[string]any) (any, error) {
	host := strings.TrimSpace(getStr(args, "ssh_host"))
	port := intArg(args, "ssh_port", defaultSSHPort)
	user := strings.TrimSpace(getStr(args, "ssh_user"))
	if user == "" {
		user = defaultSSHUser
	}
	remotePort := intArg(args, "remote_port", defaultRemotePort)
	if err := validateSSHTarget(host, port, user, remotePort); err != nil {
		return nil, err
	}
	priv, pub, err := newSSHKey()
	if err != nil {
		return nil, err
	}
	enc, err := a.keys.seal(priv)
	if err != nil {
		return nil, err
	}
	reg := &sshRegistration{
		ID: newSSHRegistrationID(), Host: host, Port: port, User: user, RemotePort: remotePort,
		KeyEnc: enc, PublicKey: pub, CreatedAt: time.Now().UTC(),
	}
	if err := a.store.insertSSHRegistration(reg, actorOf(args)); err != nil {
		return nil, err
	}
	line := authorizedKeysLine(pub, remotePort, "fleet-"+reg.ID)
	return map[string]any{
		"ssh_registration_id":  reg.ID,
		"ssh_host":             host,
		"ssh_port":             port,
		"ssh_user":             user,
		"remote_port":          remotePort,
		"authorized_keys_line": line,
		"setup_commands":       sshSetupCommands(user, line),
		"host_key_command":     "ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub",
		"expires_at":           reg.CreatedAt.Add(sshRegistrationTTL),
		"next":                 "Run setup_commands on the server as root, then call tenant_connect with ssh_registration_id, expected_host_key (the host_key_command output), api_key and owner_email.",
	}, nil
}

func sshSetupCommands(user, line string) []string {
	home := "/home/" + user
	return []string{
		fmt.Sprintf("id %s >/dev/null 2>&1 || useradd --system --create-home --home-dir %s --shell /usr/sbin/nologin %s", user, home, user),
		fmt.Sprintf("install -d -m 0700 -o %s -g %s %s/.ssh", user, user, home),
		fmt.Sprintf("printf '%%s\\n' '%s' >> %s/.ssh/authorized_keys", line, home),
		fmt.Sprintf("chown %s:%s %s/.ssh/authorized_keys && chmod 0600 %s/.ssh/authorized_keys", user, user, home, home),
	}
}

// sshRemoveKeyCommand removes every authorized_keys line carrying this
// public key, whatever options or comment precede or follow it.
func sshRemoveKeyCommand(user, publicKey string) string {
	keys := "/home/" + user + "/.ssh/authorized_keys"
	return fmt.Sprintf("grep -vF -- '%s' %s > %s.new; cat %s.new > %s; rm -f %s.new", publicKey, keys, keys, keys, keys, keys)
}

// connectViaSSH is tenant_connect's SSH branch: it proves the tunnel and
// the API key, then stores the tenant with the registration's key.
func (a *App) connectViaSSH(args map[string]any, apiKey, owner, slug, management, clientRef string) (any, error) {
	reg, err := a.store.sshRegistration(strings.TrimSpace(getStr(args, "ssh_registration_id")))
	if err != nil {
		return nil, err
	}
	pins, err := parseHostKeyPins(getStr(args, "expected_host_key"))
	if err != nil {
		return nil, err
	}
	if slug == "" {
		slug = deriveSlug("ssh://" + reg.Host)
	}
	slug, err = validatedTenantSlug(slug)
	if err != nil {
		return nil, err
	}
	if _, _, err := a.store.getBySlug(slug); err == nil {
		return nil, fmt.Errorf("slug %q already in use", slug)
	}
	key, err := a.keys.open(reg.KeyEnc)
	if err != nil {
		return nil, fmt.Errorf("decrypt registration key: %w", err)
	}
	t := &Tenant{
		ID: newID(), Slug: slug, Kind: KindRemote, OwnerEmail: owner, Status: StatusActive,
		Transport: TransportSSHTunnel, SSHHost: reg.Host, SSHPort: reg.Port, SSHUser: reg.User,
		SSHHostKey: strings.Join(pins, ","), RemotePort: reg.RemotePort,
		Management: management, ClientRef: clientRef,
	}
	cfg := sshTunnelConfig{TenantID: t.ID, Host: reg.Host, Port: reg.Port, User: reg.User, Pins: pins, RemotePort: reg.RemotePort, PrivateKey: key}
	if err := probeSSHTunnel(cfg); err != nil {
		return nil, fmt.Errorf("%w (check the authorized_keys line, the account and expected_host_key)", err)
	}
	base, err := a.tunnels().baseURL(cfg)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := verifyAPIKey(ctx, base, apiKey); err != nil {
		a.tunnels().close(t.ID)
		return nil, err
	}
	ok, version, body, err := probeHealth(ctx, base, apiKey)
	if err != nil || !ok {
		a.tunnels().close(t.ID)
		if err == nil {
			err = errors.New("/api/health returned non-OK")
		}
		return nil, fmt.Errorf("health probe through the tunnel failed: %w", err)
	}
	t.CurrentVersion = version
	enc, err := a.keys.seal([]byte(apiKey))
	if err != nil {
		return nil, err
	}
	if err := a.store.insert(t, enc, nil); err != nil {
		a.tunnels().close(t.ID)
		return nil, err
	}
	if err := a.store.setSSHKey(t.ID, reg.KeyEnc); err != nil {
		a.tunnels().close(t.ID)
		_ = a.store.hardDelete(t.ID)
		return nil, err
	}
	a.store.deleteSSHRegistration(reg.ID)
	_ = a.store.updateHealth(t.ID, true, version, body)
	_ = a.store.recordEvent(t.ID, "connected", actorOf(args), map[string]any{
		"slug": slug, "transport": TransportSSHTunnel, "ssh_host": reg.Host, "ssh_user": reg.User,
		"remote_port": reg.RemotePort, "management": management, "client_ref": clientRef,
	})
	return map[string]any{
		"tenant_id": t.ID, "slug": t.Slug, "status": t.Status, "transport": TransportSSHTunnel,
		"current_version": version, "management": management, "client_ref": clientRef,
	}, nil
}

// -- tenant_ssh_update ----------------------------------------------------------

// toolSSHUpdate changes the pinned host key (after a legitimate rebuild) or
// the SSH address. The new settings must work before they are saved; this
// is the only way to clear a host-key mismatch.
func (a *App) toolSSHUpdate(_ *sdk.AppCtx, args map[string]any) (any, error) {
	t, _, err := a.store.get(getStr(args, "tenant_id"))
	if err != nil {
		return nil, err
	}
	if !t.UsesSSHTunnel() {
		return nil, errors.New("tenant_ssh_update is for tenants connected over SSH")
	}
	before := map[string]any{"ssh_host": t.SSHHost, "ssh_port": t.SSHPort, "ssh_host_key": t.SSHHostKey}
	next := *t
	if v := strings.TrimSpace(getStr(args, "ssh_host")); v != "" {
		next.SSHHost = v
	}
	if _, ok := args["ssh_port"]; ok {
		next.SSHPort = intArg(args, "ssh_port", t.SSHPort)
	}
	if v := getStr(args, "expected_host_key"); v != "" {
		pins, err := parseHostKeyPins(v)
		if err != nil {
			return nil, err
		}
		next.SSHHostKey = strings.Join(pins, ",")
	}
	if err := validateSSHTarget(next.SSHHost, next.SSHPort, next.SSHUser, next.RemotePort); err != nil {
		return nil, err
	}
	current, _, err := a.store.sshKeys(t.ID)
	if err != nil {
		return nil, err
	}
	cfg, err := a.sshConfig(&next, current)
	if err != nil {
		return nil, err
	}
	if err := probeSSHTunnel(cfg); err != nil {
		return nil, err
	}
	if err := a.store.updateSSHTarget(&next); err != nil {
		return nil, err
	}
	a.tunnels().close(t.ID)
	_ = a.store.recordEvent(t.ID, "ssh_target_updated", actorOf(args), map[string]any{
		"before": before, "after": map[string]any{"ssh_host": next.SSHHost, "ssh_port": next.SSHPort, "ssh_host_key": next.SSHHostKey},
	})
	return map[string]any{"tenant_id": t.ID, "ssh_host": next.SSHHost, "ssh_port": next.SSHPort, "ssh_host_key": next.SSHHostKey}, nil
}

// -- tenant_ssh_rotate_key --------------------------------------------------------

// toolSSHRotateKey replaces Fleet's SSH key in two steps. Without confirm it
// mints a pending key and returns its line; once the operator installs it,
// confirm=true proves the pending key works, swaps it in and returns the
// command that removes the old line.
func (a *App) toolSSHRotateKey(_ *sdk.AppCtx, args map[string]any) (any, error) {
	t, _, err := a.store.get(getStr(args, "tenant_id"))
	if err != nil {
		return nil, err
	}
	if !t.UsesSSHTunnel() {
		return nil, errors.New("tenant_ssh_rotate_key is for tenants connected over SSH")
	}
	current, pending, err := a.store.sshKeys(t.ID)
	if err != nil {
		return nil, err
	}
	if !boolArg(args, "confirm") {
		priv, pub, err := newSSHKey()
		if err != nil {
			return nil, err
		}
		enc, err := a.keys.seal(priv)
		if err != nil {
			return nil, err
		}
		if err := a.store.setSSHPendingKey(t.ID, enc); err != nil {
			return nil, err
		}
		line := authorizedKeysLine(pub, t.RemotePort, "fleet-"+t.ID)
		_ = a.store.recordEvent(t.ID, "ssh_key_rotation_started", actorOf(args), nil)
		return map[string]any{
			"tenant_id":            t.ID,
			"status":               "pending",
			"authorized_keys_line": line,
			"install_command":      fmt.Sprintf("printf '%%s\\n' '%s' >> /home/%s/.ssh/authorized_keys", line, t.SSHUser),
			"next":                 "Install the line on the server, then call tenant_ssh_rotate_key again with confirm=true.",
		}, nil
	}
	if len(pending) == 0 {
		return nil, errors.New("no pending SSH key; call tenant_ssh_rotate_key without confirm first")
	}
	cfg, err := a.sshConfig(t, pending)
	if err != nil {
		return nil, err
	}
	if err := probeSSHTunnel(cfg); err != nil {
		return nil, fmt.Errorf("the pending key does not work yet: %w", err)
	}
	oldLine := ""
	if len(current) > 0 {
		if priv, err := a.keys.open(current); err == nil {
			if pub, err := publicKeyFromPrivate(priv); err == nil {
				oldLine = pub
			}
		}
	}
	if err := a.store.promoteSSHPendingKey(t.ID); err != nil {
		return nil, err
	}
	a.tunnels().close(t.ID)
	_ = a.store.recordEvent(t.ID, "ssh_key_rotated", actorOf(args), nil)
	out := map[string]any{"tenant_id": t.ID, "status": "rotated"}
	if oldLine != "" {
		out["remove_old_key_command"] = sshRemoveKeyCommand(t.SSHUser, oldLine)
	}
	return out, nil
}

// -- tenant_set_management ----------------------------------------------------------

func (a *App) toolSetManagement(_ *sdk.AppCtx, args map[string]any) (any, error) {
	t, _, err := a.store.get(getStr(args, "tenant_id"))
	if err != nil {
		return nil, err
	}
	management := strings.TrimSpace(getStr(args, "management"))
	if !validManagement(management) {
		return nil, errors.New("management must be fleet_managed, client_server_managed_by_us or client_managed")
	}
	if t.Kind == KindLocal && management != ManagementFleet {
		return nil, errors.New("tenants Fleet runs are always fleet_managed")
	}
	if t.Kind == KindRemote && management == ManagementFleet {
		return nil, errors.New("Fleet does not run connected servers; use client_server_managed_by_us or client_managed")
	}
	clientRef := t.ClientRef
	if _, ok := args["client_ref"]; ok {
		clientRef = strings.TrimSpace(getStr(args, "client_ref"))
	}
	if len(clientRef) > 200 {
		return nil, errors.New("client_ref is limited to 200 characters")
	}
	if err := a.store.setManagement(t.ID, management, clientRef); err != nil {
		return nil, err
	}
	_ = a.store.recordEvent(t.ID, "management_changed", actorOf(args), map[string]any{
		"before": map[string]any{"management": t.Management, "client_ref": t.ClientRef},
		"after":  map[string]any{"management": management, "client_ref": clientRef},
	})
	return map[string]any{"tenant_id": t.ID, "management": management, "client_ref": clientRef}, nil
}

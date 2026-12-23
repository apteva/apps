package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// These fields come only from the authenticated gateway. Subject IDs are never
// globally unique: two auth installations may both have a user named "1".
type phoneIdentity struct {
	IssuerApp       string `json:"issuer_app"`
	IssuerInstallID string `json:"issuer_install_id"`
	SubjectType     string `json:"subject_type"`
	SubjectID       string `json:"subject_id"`
	OrganizationID  string `json:"organization_id"`
}

func (p phoneIdentity) key() string { b, _ := json.Marshal(p); return string(b) }
func (p phoneIdentity) valid() bool {
	return p.IssuerApp != "" && p.IssuerInstallID != "" && p.SubjectType == "user" && p.SubjectID != ""
}

type phoneGrant struct {
	Coach           bool     `json:"coach,omitempty"`  // separate private coaching grant
	Listen          bool     `json:"listen,omitempty"` // explicit passive listening grant; visibility alone is insufficient
	Role            string   `json:"role"`             // user or supervisor; supervisors still have resource bounds
	Destinations    []string `json:"destinations"`
	OutboundNumbers []string `json:"outbound_numbers"`
	// TransferTargets are the browser destinations and ring groups the user
	// may transfer a call to (call.transfer).
	TransferTargets []string `json:"transfer_targets,omitempty"`
}
type phoneUser struct {
	Identity phoneIdentity `json:"identity"`
	Enabled  bool          `json:"enabled"`
	Groups   []string      `json:"groups"`
	phoneGrant
}
type phoneGroup struct {
	ID string `json:"id"`
	phoneGrant
}
type phonePolicy struct {
	Delegations    []phoneDelegation `json:"delegations"`
	resourceGrants []phoneResourceGrant

	Providers []phoneAuthProvider `json:"providers,omitempty"`
	Revision  int64               `json:"revision"`
	Users     []phoneUser         `json:"users"`
	Groups    []phoneGroup        `json:"groups"`
}
type phonePrincipal struct {
	supervision        []phoneResourceGrant
	resourceActions    map[string]map[string]bool
	legacyDestinations map[string]bool
	legacyNumbers      map[string]bool

	readPermissions *phoneReadPermissions // only attached to read requests; never answer/control requests
	Identity        phoneIdentity
	Project         string
	Revision        int64
	Listen          bool
	ListenScope     bool
	Coach           bool
	CoachScope      bool
	RecordingScope  bool // the login may pause and resume recordings
	AuthProvider    *phoneAuthProvider
	Supervisor      bool
	Destinations    map[string]bool
	Numbers         map[string]bool
	TransferTargets map[string]bool
}
type phonePrincipalKey struct{}

var errPhoneAccessDenied = errors.New("application user has no Telephony access")

func phoneUserFrom(r *http.Request) *phonePrincipal {
	p, _ := r.Context().Value(phonePrincipalKey{}).(*phonePrincipal)
	return p
}
func phoneHash(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func (a *App) phonePolicy(project string) (phonePolicy, error) {
	var p phonePolicy
	var raw string
	err := a.db().db.QueryRow(`SELECT revision,policy_json FROM telephony_access_policies WHERE project_id=?`, project).Scan(&p.Revision, &raw)
	if err == sql.ErrNoRows {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	revision := p.Revision
	err = json.Unmarshal([]byte(raw), &p)
	p.Revision = revision
	return p, err
}
func (a *App) phonePrincipal(project string, identity phoneIdentity) (*phonePrincipal, error) {
	policy, err := a.cachedPhonePolicy(project)
	if err != nil {
		return nil, err
	}
	return phonePrincipalFromPolicy(project, identity, *policy)
}
func phonePrincipalFromPolicy(project string, identity phoneIdentity, policy phonePolicy) (*phonePrincipal, error) {
	p := &phonePrincipal{Identity: identity, Project: project, Revision: policy.Revision, Destinations: map[string]bool{}, Numbers: map[string]bool{}, TransferTargets: map[string]bool{}}
	add := func(g phoneGrant) {
		p.Supervisor = p.Supervisor || g.Role == "supervisor"
		p.Listen = p.Listen || g.Listen
		p.Coach = p.Coach || g.Coach
		for _, v := range g.Destinations {
			p.Destinations[v] = true
		}
		for _, v := range g.OutboundNumbers {
			p.Numbers[v] = true
		}
		for _, v := range g.TransferTargets {
			p.TransferTargets[v] = true
		}
	}
	legacy := false
	for _, u := range policy.Users {
		if u.Identity != identity {
			continue
		}
		// An explicit operator disable overrides every independently managed grant.
		if !u.Enabled {
			return nil, errPhoneAccessDenied
		}
		legacy = true
		add(u.phoneGrant)
		for _, id := range u.Groups {
			for _, g := range policy.Groups {
				if g.ID == id {
					add(g.phoneGrant)
				}
			}
		}
	}
	p.legacyDestinations = p.Destinations
	p.legacyNumbers = make(map[string]bool, len(p.Numbers))
	for number, allowed := range p.Numbers {
		p.legacyNumbers[number] = allowed
	}
	p.resourceActions = map[string]map[string]bool{}
	found := false
	for _, g := range policy.resourceGrants {
		if g.Principal != identity || !g.Enabled || g.Deleted {
			continue
		}
		if g.supervision() {
			if delegatedSupervision(policy, g) {
				p.supervision = append(p.supervision, g)
				found = true
			}
			continue
		}
		found = true
		if g.Resource.Kind == "outbound_number" {
			p.Numbers[g.Resource.ID] = true
			continue
		}
		for _, action := range g.Actions {
			if p.resourceActions[action] == nil {
				p.resourceActions[action] = map[string]bool{}
			}
			p.resourceActions[action][g.Resource.ID] = true
		}
	}
	if !legacy && !found {
		return nil, errPhoneAccessDenied
	}
	return p.forAction("call.read"), nil
}

func phoneRequestIdentity(r *http.Request) (phoneIdentity, bool) {
	p := phoneIdentity{r.Header.Get("X-Apteva-Issuer-App"), r.Header.Get("X-Apteva-Issuer-Install-ID"), r.Header.Get("X-Apteva-Subject-Type"), r.Header.Get("X-Apteva-Subject-ID"), r.Header.Get("X-Apteva-Organization-ID")}
	return p, p != (phoneIdentity{}) || r.Header.Get("X-Apteva-Scopes") != ""
}
func phoneAction(r *http.Request) string {
	if strings.HasPrefix(r.URL.Path, "/softphone/auto-answer-") && (r.Method == "GET" || r.Method == "POST") {
		return "call.answer"
	}
	path := r.URL.Path
	if (path == "/softphone/telemetry" && r.Method == "POST") || (strings.HasPrefix(path, "/softphone/offer-telemetry/") && r.Method == "GET") {
		return "call.read"
	}
	if (path == "/softphone/turn-policy" || path == "/softphone/network-policy" || path == "/softphone/network-check") && (r.Method == "GET" || r.Method == "POST") {
		return "call.read"
	}
	if r.Method == "GET" && (path == "/calls" || path == "/calls/events") {
		return "call.read"
	}
	if r.Method == "GET" && strings.HasPrefix(path, "/softphone/listen-audit/") {
		return "call.listen"
	}
	if r.Method == "GET" && (path == "/softphone/access" || path == "/softphone/numbers") {
		return "call.read"
	}
	if r.Method == "GET" && path == "/softphone/transfer-targets" {
		return "call.transfer"
	}
	if r.Method == "GET" && strings.HasPrefix(path, "/calls/") && strings.Count(strings.Trim(path, "/"), "/") == 1 && path != "/calls/events" {
		return "call.read"
	}
	if r.Method != "POST" {
		return ""
	}
	switch {
	case strings.HasPrefix(path, "/softphone/coach/"), strings.HasPrefix(path, "/softphone/coach-renew/"), strings.HasPrefix(path, "/softphone/coach-stop/"):
		return "call.coach"
	case strings.HasPrefix(path, "/softphone/listen/"), strings.HasPrefix(path, "/softphone/listen-renew/"), strings.HasPrefix(path, "/softphone/listen-stop/"):
		return "call.listen"
	case path == "/softphone/place":
		return "call.dial"
	case strings.HasPrefix(path, "/softphone/answer/"), strings.HasPrefix(path, "/softphone/standby/"):
		return "call.answer"
	case strings.HasPrefix(path, "/softphone/offer/ack/"), strings.HasPrefix(path, "/softphone/recovery/"):
		return "call.read"
	case strings.HasPrefix(path, "/softphone/offer/decline/"):
		return "call.answer"
	case strings.HasPrefix(path, "/softphone/attach/"), strings.HasPrefix(path, "/softphone/renew/"):
		return "call.attach"
	case strings.HasPrefix(path, "/softphone/takeover/"):
		return "call.takeover"
	case strings.HasPrefix(path, "/softphone/transfer/"), strings.HasPrefix(path, "/softphone/transfer-cancel/"):
		return "call.transfer"
	case strings.HasPrefix(path, "/softphone/release/"):
		return "call.answer"
	case strings.HasPrefix(path, "/calls/") && strings.HasSuffix(path, "/hangup"):
		return "call.hangup"
	case strings.HasPrefix(path, "/calls/") && (strings.HasSuffix(path, "/hold") || strings.HasSuffix(path, "/resume")):
		return "call.hold"
	case strings.HasPrefix(path, "/calls/") && (strings.HasSuffix(path, "/pause-recording") || strings.HasSuffix(path, "/resume-recording")):
		return "call.recording.control"
	}
	return ""
}
func (a *App) applicationUserHTTP(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		identity, delegated := phoneRequestIdentity(r)
		if !delegated {
			next(w, r)
			return
		}
		if !identity.valid() || r.Header.Get("X-Apteva-Project-ID") == "" {
			http.Error(w, "incomplete application-user identity", 401)
			return
		}
		project, err := a.panelProject(r)
		if err != nil {
			http.Error(w, "project not allowed", 403)
			return
		}
		action := phoneAction(r)
		var scopes []struct {
			Type    string   `json:"type"`
			App     string   `json:"app"`
			Actions []string `json:"actions"`
		}
		allowed := false
		if json.Unmarshal([]byte(r.Header.Get("X-Apteva-Scopes")), &scopes) == nil && action != "" {
			for _, s := range scopes {
				if s.Type == "app_user" && s.App == "telephony" {
					for _, v := range s.Actions {
						if v == action {
							allowed = true
						}
					}
				}
			}
		}
		if !allowed {
			http.Error(w, "application-user action not allowed", 403)
			return
		}
		p, err := a.phonePrincipal(project, identity)
		if err != nil {
			if !errors.Is(err, errPhoneAccessDenied) {
				writeJSONStatus(w, 503, map[string]any{"code": "policy_lookup_failed"})
				return
			}
			http.Error(w, "Telephony access denied", 403)
			return
		}
		p = p.forAction(action)
		for _, scope := range scopes {
			if scope.Type == "app_user" && scope.App == "telephony" {
				for _, v := range scope.Actions {
					p.ListenScope = p.ListenScope || v == "call.listen"
					p.CoachScope = p.CoachScope || v == "call.coach"
					p.RecordingScope = p.RecordingScope || v == "call.recording.control"
				}
			}
		}
		if (action == "call.takeover" || action == "call.listen" || action == "call.coach") && !p.maySupervise(action) {
			http.Error(w, "supervisor permission required", 403)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), phonePrincipalKey{}, p)))
	}
}

// Legacy MCP tools are operator/agent APIs. App-user HTTP scopes must not allow
// bypassing ownership via tools/call, even if a token has overly broad MCP scopes.
func operatorPhoneTool(next func(context.Context, *sdk.AppCtx, map[string]any) (any, error)) func(context.Context, *sdk.AppCtx, map[string]any) (any, error) {
	return func(c context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
		if p := sdk.CallerFrom(c); p != nil && (p.SubjectID != "" || p.SubjectType != "") {
			return nil, errors.New("application users must use the authorized softphone API")
		}
		return next(c, ctx, args)
	}
}
func (a *App) phoneOwner(call string) (string, string, error) {
	var owner, dest string
	err := a.db().db.QueryRow(`SELECT principal,destination_id FROM telephony_call_owners WHERE call_id=?`, call).Scan(&owner, &dest)
	if err == sql.ErrNoRows {
		return "", "", nil
	}
	return owner, dest, err
}
func (a *App) setPhoneOwner(row *callRow, p *phonePrincipal, dest string) error {
	capacity, err := a.capacityForIdentity(row.ProjectID, p.Identity)
	if err != nil {
		return err
	}
	if dest != "" && !p.Supervisor && !a.destinationAllowsIdentity(row.ProjectID, dest, p.Identity) {
		return errors.New("destination is assigned to another identity")
	}
	tx, err := a.db().db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = setPhoneOwnerTx(tx, row, p, dest, capacity); err != nil {
		return err
	}
	if h := a.softphones.lookup(row.ID); h != nil {
		h.invalidateCoaching()
	}
	return a.db().commitCall(tx, row.ID)
}

// setPhoneOwnerTx reserves capacity and records p as the call's owner inside
// tx without committing. capacity is p's own limit, read before tx.
func setPhoneOwnerTx(tx *sql.Tx, row *callRow, p *phonePrincipal, dest string, capacity destinationCapacity) error {
	if err := reserveCapacityTx(tx, row.ID, row.ProjectID, dest, capacity, ""); err != nil {
		return err
	}
	// A supervisor may take over, but the reserved personal destination remains
	// occupied. The actor's own usage is also counted through call ownership.
	resourcePrincipal := ""
	if dest != "" {
		var raw string
		e := tx.QueryRow(`SELECT config_json FROM routing_destinations WHERE id=? AND project_id=?`, dest, row.ProjectID).Scan(&raw)
		if e != nil {
			return e
		}
		resource, e := readDestinationCapacity(raw)
		if e != nil {
			return e
		}
		if resource.Limit > 0 {
			resourcePrincipal = resource.Identity.key()
			if e = reserveCapacityTx(tx, row.ID, row.ProjectID, dest, resource, ""); e != nil {
				return e
			}
		}
	}
	if _, err := tx.Exec(`DELETE FROM phone_capacity WHERE call_id=? AND principal<>? AND principal<>?`, row.ID, p.Identity.key(), resourcePrincipal); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO telephony_call_owners(call_id,project_id,principal,destination_id) VALUES(?,?,?,?) ON CONFLICT(call_id) DO UPDATE SET principal=excluded.principal,destination_id=excluded.destination_id`, row.ID, row.ProjectID, p.Identity.key(), dest)
	return err
}
func (a *App) phoneCallAllowed(p *phonePrincipal, row *callRow, shared bool) bool {
	if p == nil {
		return true
	}
	if row.ProjectID != p.Project {
		return false
	}
	owner, dest, err := a.phoneReadOwner(p, row)
	if err != nil {
		return false
	}
	if owner == p.Identity.key() {
		if row.Direction == "outbound" {
			return p.Numbers[row.FromNumber] && ((dest == "" && p.legacyNumbers[row.FromNumber]) || (dest != "" && p.Destinations[dest]))
		}
		return p.Destinations[dest]
	}
	if shared && p.Supervisor {
		if row.Direction == "outbound" {
			return p.Numbers[row.FromNumber]
		}
		return p.Destinations[row.RoutingDestinationID] || p.Destinations[dest]
	}
	return false
}
func (a *App) phoneOfferDestination(p *phonePrincipal, row *callRow, requested string) string {
	if row.Status != "pending" || row.Direction != "inbound" || isSuppressedHandlingReason(row.HandlingReason) {
		return ""
	}
	offers, ringRuns, err := a.phoneReadOffers(p, row)
	if err != nil {
		return ""
	}
	for _, offer := range offers {
		if offer.Kind == "browser" && p.Destinations[offer.DestinationID] && a.phoneReadDestination(p, row.ProjectID, offer.DestinationID) && (requested == "" || requested == offer.DestinationID) {
			return offer.DestinationID
		}
	}
	// A ring-group offer can expire while the call remains pending. Only a
	// direct destination may use the fallback when no offer is active.
	if len(offers) == 0 && ringRuns == 0 && row.PeerKind == peerKindHuman && p.Destinations[row.RoutingDestinationID] && a.phoneReadDestination(p, row.ProjectID, row.RoutingDestinationID) && (requested == "" || requested == row.RoutingDestinationID) {
		return row.RoutingDestinationID
	}
	return ""
}

// An expired offer is disclosed only to a caller who still has access to a
// destination that was actually offered. The offer record is destination
// scoped, just like the live claim; it does not identify a browser session.
func (a *App) phoneHadOfferedDestination(p *phonePrincipal, row *callRow, requested string) bool {
	if p == nil || row.ProjectID != p.Project || row.Direction != "inbound" {
		return false
	}
	rows, err := a.db().db.Query(`SELECT destination_id FROM call_offers WHERE call_id=? AND project_id=? AND kind='browser' AND offered_at<>''`, row.ID, row.ProjectID)
	if err != nil {
		return false
	}
	candidates := make([]string, 0, 1)
	for rows.Next() {
		var destination string
		if rows.Scan(&destination) != nil {
			_ = rows.Close()
			return false
		}
		if p.Destinations[destination] && (requested == "" || requested == destination) {
			candidates = append(candidates, destination)
		}
	}
	if rows.Err() != nil || rows.Close() != nil {
		return false
	}
	for _, destination := range candidates {
		if a.destinationAllowsIdentity(row.ProjectID, destination, p.Identity) {
			return true
		}
	}
	return false
}

// A carrier cancellation can settle active offers before a browser's Answer
// request acquires the call lock. Offers belong to destinations rather than
// individual browser sessions, so any user who is still authorized for the
// historically offered destination may receive the terminal outcome. Users
// without current destination access must not learn it.
func (a *App) phoneCanAccessSettledOffer(p *phonePrincipal, row *callRow, requested string) bool {
	if p == nil || row.ProjectID != p.Project || row.Direction != "inbound" {
		return false
	}
	rows, err := a.db().db.Query(`SELECT destination_id,kind,offered_at FROM call_offers WHERE call_id=? AND project_id=?`, row.ID, row.ProjectID)
	if err != nil {
		return false
	}
	hasOffers := false
	candidates := make([]string, 0, 1)
	for rows.Next() {
		hasOffers = true
		var destination, kind, offeredAt string
		if rows.Scan(&destination, &kind, &offeredAt) != nil {
			_ = rows.Close()
			return false
		}
		if kind == "browser" && offeredAt != "" && p.Destinations[destination] &&
			(requested == "" || requested == destination) {
			candidates = append(candidates, destination)
		}
	}
	if rows.Err() != nil || rows.Close() != nil {
		return false
	}
	// destinationAllowsIdentity performs its own query. Do not run it while
	// the historical-offer rows are open: Telephony deliberately uses a
	// single SQLite connection, so a nested query would deadlock.
	for _, destination := range candidates {
		if a.destinationAllowsIdentity(row.ProjectID, destination, p.Identity) {
			return true
		}
	}
	if hasOffers || row.PeerKind != peerKindHuman {
		return false
	}
	destination := row.RoutingDestinationID
	return destination != "" && p.Destinations[destination] &&
		a.destinationAllowsIdentity(row.ProjectID, destination, p.Identity) &&
		(requested == "" || requested == destination)
}
func (a *App) filterPhoneCalls(r *http.Request, rows []callRow) []callRow {
	p := phoneUserFrom(r)
	if p == nil {
		return rows
	}
	out := make([]callRow, 0, len(rows))
	for _, row := range rows {
		if !a.phoneCallAllowed(p, &row, true) && !(p.ListenScope && a.delegatedListen(p, &row, "call.listen")) && a.phoneOfferDestination(p, &row, "") == "" && a.transferDestinationFor(p, row.Transfer, "") == "" {
			continue
		}
		offers := make([]ringOffer, 0)
		for _, offer := range row.RingOffers {
			if offer.Kind == "browser" && p.Destinations[offer.DestinationID] {
				// A transfer is offered only where this user can answer it.
				if row.Transfer != nil && offer.ID == row.Transfer.ID && a.transferDestinationFor(p, row.Transfer, offer.DestinationID) == "" {
					continue
				}
				offers = append(offers, offer)
			}
		}
		row.RingOffers = offers
		out = append(out, row)
	}
	return out
}

// Browser grants are distinct from the durable carrier peer secret. One current
// grant per call prevents stale tabs and explicit takeovers replaying old URLs.
const phoneLeaseSeconds = 60

func (a *App) issuePhoneSession(row *callRow, p *phonePrincipal, diagnostic ...audioSessionCorrelation) (*softphoneSession, error) {
	return a.issuePhoneSessionConditional(row, p, nil, diagnostic...)
}
func (a *App) issuePhoneSessionConditional(row *callRow, p *phonePrincipal, guard *phoneAttachmentGuard, diagnostic ...audioSessionCorrelation) (*softphoneSession, error) {
	principal := ""
	revision := int64(0)
	if p != nil {
		fresh, err := a.phonePrincipal(row.ProjectID, p.Identity)
		if err != nil {
			return nil, err
		}
		if _, _, err = a.phoneOwner(row.ID); err != nil {
			return nil, err
		}
		fresh = fresh.forAction("call.attach")
		if !a.phoneCallAllowed(fresh, row, false) {
			return nil, fmt.Errorf("call not owned by user: %w", errPhoneAccessDenied)
		}
		principal = p.Identity.key()
		revision = fresh.Revision
	}
	s := audioSessionCorrelation{}
	if len(diagnostic) > 0 {
		s = diagnostic[0]
	}
	token, query, args, s := phoneMediaSessionInsert(row, principal, revision, s)
	var saved string
	if guard != nil {
		query = strings.Replace(query, `VALUES(?,?,?,?,?,?,?)`, `SELECT ?,?,?,?,?,?,? WHERE ?='' OR EXISTS(SELECT 1 FROM telephony_media_sessions WHERE call_id=? AND project_id=?)`, 1)
		args = append(args, guard.Expected, row.ID, row.ProjectID)
		query += ` WHERE COALESCE(json_extract(CASE WHEN json_valid(telephony_media_sessions.diagnostic_json) THEN telephony_media_sessions.diagnostic_json ELSE '{}' END,'$.session_id'),'')=?`
		args = append(args, guard.Expected)
	}
	query += ` RETURNING diagnostic_json`
	err := a.db().db.QueryRow(query, args...).Scan(&saved)
	if guard != nil && errors.Is(err, sql.ErrNoRows) {
		return nil, errPhoneSessionChanged
	}
	_ = json.Unmarshal([]byte(saved), &s)
	if err != nil {
		return nil, err
	}
	return a.phoneSessionIssued(row, p, token, s), nil
}

// phoneMediaSessionInsert builds the statement that makes a new browser media
// grant the call's current one.
func phoneMediaSessionInsert(row *callRow, principal string, revision int64, s audioSessionCorrelation) (token, query string, args []any, issued audioSessionCorrelation) {
	s = normalizeAudioSessionCorrelation(s)
	s.SessionID = newAudioSessionID()
	s.PreviousSessionID = ""
	s.IssuedAt = time.Now().UTC().Format(time.RFC3339Nano)
	raw, _ := json.Marshal(s)
	token = newSecret()
	query = `INSERT INTO telephony_media_sessions(call_id,project_id,token_hash,principal,policy_revision,expires_at,diagnostic_json) VALUES(?,?,?,?,?,?,?) ON CONFLICT(call_id) DO UPDATE SET token_hash=excluded.token_hash,principal=excluded.principal,policy_revision=excluded.policy_revision,expires_at=excluded.expires_at,pending_token_hash='',pending_expires_at=0,pending_diagnostic_json='{}',diagnostic_json=json_set(excluded.diagnostic_json,'$.previous_session_id',json_extract(CASE WHEN json_valid(telephony_media_sessions.diagnostic_json) THEN telephony_media_sessions.diagnostic_json ELSE '{}' END,'$.session_id')) `
	args = []any{row.ID, row.ProjectID, phoneHash(token), principal, revision, time.Now().Unix() + phoneLeaseSeconds, string(raw)}
	return token, query, args, s
}

// phoneSessionIssued records a committed media grant and returns it.
func (a *App) phoneSessionIssued(row *callRow, p *phonePrincipal, token string, s audioSessionCorrelation) *softphoneSession {
	if h := a.softphones.lookup(row.ID); h != nil {
		h.invalidateCoaching()
		identity := phoneIdentity{}
		if p != nil {
			identity = p.Identity
		}
		h.telemetry.sessionIssued(row, s, identity, a.audioNetworks.enqueue)
	} else {
		network := audioNetworkEvent{CallID: row.ID, ProjectID: row.ProjectID, Retention: 7 * 24 * time.Hour}
		if p != nil {
			network.AdviserIdentity = p.Identity
			network.SessionIssuerIdentity = &p.Identity
			network.IdentitySource = "authorized_http_session"
		}
		enqueueAudioSessionIssued(network, s, a.audioNetworks.enqueue)
	}
	return &softphoneSession{CallID: row.ID, MediaURL: a.softphoneMediaURL(row.ID, token), SessionToken: token, SessionGeneration: s.SessionID, To: row.ToNumber, From: row.FromNumber, LeaseSeconds: phoneLeaseSeconds, AttachmentGuardVersion: 1}
}
func (a *App) validPhoneMedia(row *callRow, token string) bool {
	return a.phoneMediaDenialReason(row, token) == ""
}

// The project policy revision is an audit marker, not a media revocation
// epoch. Recheck the current user's call grant so edits to other users do not
// disconnect an unrelated live call while an actual revocation still does.
// Lookup failures are temporary. An established socket may retain only its
// last verified lease deadline; neither HTTP nor a new socket bypasses checks.
func temporaryMediaFailure(reason string) bool {
	return reason == "media_session_lookup_failed" || reason == "policy_lookup_failed" || reason == "owner_lookup_failed"
}

// Applies only to an established socket. An outage cannot create or extend a lease.
func establishedMediaLeaseReason(reason string, verifiedExpiry, now int64) string {
	if temporaryMediaFailure(reason) && verifiedExpiry <= now {
		return "media_lease_expired"
	}
	return reason
}
func (a *App) phoneMediaDenialReason(row *callRow, token string) string {
	reason, _ := a.phoneMediaCheck(row, token)
	return reason
}
func (a *App) phoneMediaCheck(row *callRow, token string) (string, int64) {
	reason, expiry, _ := a.phoneMediaCheckDetails(row, token)
	return reason, expiry
}
func (a *App) phoneMediaCheckDetails(row *callRow, token string) (string, int64, phoneIdentity) {
	reason, expiry, identity, _ := a.phoneMediaCheckState(row, token)
	return reason, expiry, identity
}
func (a *App) phoneMediaCheckState(row *callRow, token string, includeCorrelation ...bool) (string, int64, phoneIdentity, audioSessionCorrelation) {
	var hash, principal, raw string
	var session audioSessionCorrelation
	var revision, expires int64
	var err error
	if len(includeCorrelation) > 0 && includeCorrelation[0] {
		err = a.db().db.QueryRow(`SELECT token_hash,principal,policy_revision,expires_at,diagnostic_json FROM telephony_media_sessions WHERE call_id=? AND project_id=?`, row.ID, row.ProjectID).Scan(&hash, &principal, &revision, &expires, &raw)
		_ = json.Unmarshal([]byte(raw), &session)
	} else {
		// Lease watchdogs retain their existing compact query; generation decoding
		// is needed only at an attachment boundary, never on each media tick.
		err = a.db().db.QueryRow(`SELECT token_hash,principal,policy_revision,expires_at FROM telephony_media_sessions WHERE call_id=? AND project_id=?`, row.ID, row.ProjectID).Scan(&hash, &principal, &revision, &expires)
	}
	if err == sql.ErrNoRows {
		owner, _, e := a.phoneOwner(row.ID)
		if e != nil {
			return "owner_lookup_failed", expires, phoneIdentity{}, session
		}
		if owner == "" && row.PeerToken != "" && secureEqual(token, row.PeerToken) {
			return "", expires, phoneIdentity{}, session
		}
		return "media_session_missing", expires, phoneIdentity{}, session
	}
	if err != nil {
		return "media_session_lookup_failed", expires, phoneIdentity{}, session
	}
	if expires <= time.Now().Unix() {
		return "media_lease_expired", expires, phoneIdentity{}, session
	}
	if !secureEqual(phoneHash(token), hash) {
		return "media_token_replaced", expires, phoneIdentity{}, session
	}
	reason, identity := a.phoneMediaPrincipalReason(row, principal)
	return reason, expires, identity, session
}
func (a *App) phoneMediaPrincipalReason(row *callRow, principal string) (string, phoneIdentity) {
	if principal == "" {
		return "", phoneIdentity{}
	}
	var identity phoneIdentity
	if json.Unmarshal([]byte(principal), &identity) != nil || !identity.valid() {
		return "media_principal_invalid", phoneIdentity{}
	}
	p, err := a.phonePrincipal(row.ProjectID, identity)
	if err != nil {
		if errors.Is(err, errPhoneAccessDenied) {
			return "user_access_revoked", phoneIdentity{}
		}
		return "policy_lookup_failed", phoneIdentity{}
	}
	p = p.forAction("call.attach")
	if !a.phoneCallAllowed(p, row, false) {
		owner, _, ownerErr := a.phoneOwner(row.ID)
		if ownerErr != nil {
			return "owner_lookup_failed", phoneIdentity{}
		}
		if owner != identity.key() {
			return "call_ownership_changed", phoneIdentity{}
		}
		return "call_permission_revoked", phoneIdentity{}
	}
	return "", identity
}
func (a *App) handlePhoneSession(w http.ResponseWriter, r *http.Request, project, action, id string) {
	// Optional HTTP metadata may await request bytes. Never hold the media claim
	// while reading it; authorization and issuance remain authoritative below.
	var diagnostic audioSessionCorrelation
	var guard *phoneAttachmentGuard
	if action != "renew" {
		var err error
		diagnostic, guard, err = audioAttachmentRequest(r, action)
		if err != nil {
			writeJSONStatus(w, 400, map[string]any{"code": "invalid_attachment_guard"})
			return
		}
		if action != "attach" && guard != nil {
			writeJSONStatus(w, 400, map[string]any{"code": "invalid_attachment_guard"})
			return
		}
	}
	unlock := a.softphones.lockClaim(id)
	defer unlock()
	row, err := a.db().findCall(id)
	if err != nil {
		writeJSONStatus(w, 503, map[string]any{"code": "call_lookup_failed"})
		return
	}
	if row == nil || row.ProjectID != project {
		http.Error(w, "call not found", 404)
		return
	}
	if isTerminalStatus(row.Status) || row.PeerKind != peerKindHuman || row.PeerToken == "" || row.Status == "pending" {
		code := "call_not_attachable"
		if isTerminalStatus(row.Status) {
			code = "call_ended"
		}
		writeJSONStatus(w, 409, map[string]any{"code": code})
		return
	}
	p := phoneUserFrom(r)
	if p != nil && action != "takeover" {
		if _, _, e := a.phoneOwner(id); e != nil {
			writeJSONStatus(w, 503, map[string]any{"code": "owner_lookup_failed"})
			return
		}
	}
	if action == "takeover" {
		if p != nil {
			if !p.Supervisor || !a.phoneCallAllowed(p, row, true) {
				http.Error(w, "takeover denied", 403)
				return
			}
			_, dest, e := a.phoneOwner(id)
			if e != nil {
				http.Error(w, "ownership unavailable", 500)
				return
			}
			if dest == "" {
				dest = row.RoutingDestinationID
			}
			if e = a.setPhoneOwner(row, p, dest); e != nil {
				http.Error(w, "ownership unavailable", 500)
				return
			}
		}
	} else if !a.phoneCallAllowed(p, row, false) {
		http.Error(w, "call not found", 404)
		return
	}
	if action == "renew" {
		var body struct {
			SessionToken string `json:"session_token"`
		}
		if decodeJSONBody(r, &body) != nil || body.SessionToken == "" {
			http.Error(w, "session credential required", 400)
			return
		}
		if reason := a.phoneMediaDenialReason(row, body.SessionToken); reason != "" {
			status := http.StatusForbidden
			if temporaryMediaFailure(reason) {
				status = http.StatusServiceUnavailable
			}
			writeJSONStatus(w, status, map[string]any{"code": reason})
			return
		}
		// Renew only your own lease, not an administrative bearer grant.
		principal := ""
		if p != nil {
			principal = p.Identity.key()
		}
		res, e := a.db().db.Exec(`UPDATE telephony_media_sessions SET expires_at=? WHERE call_id=? AND token_hash=? AND principal=?`, time.Now().Unix()+phoneLeaseSeconds, id, phoneHash(body.SessionToken), principal)
		if e != nil {
			http.Error(w, "session unavailable", 500)
			return
		}
		n, _ := res.RowsAffected()
		if n != 1 {
			http.Error(w, "session not owned", 403)
			return
		}
		writeJSON(w, map[string]any{"lease_seconds": phoneLeaseSeconds})
		return
	}
	var session *softphoneSession
	if guard != nil && guard.Handover {
		if !softphoneHandoverEnabled(row.ProjectID) {
			writeJSONStatus(w, 409, map[string]any{"code": "handover_unavailable"})
			return
		}
		session, err = a.issuePendingPhoneSession(r.Context(), row, p, diagnostic, guard)
	} else {
		session, err = a.issueGuardedPhoneSession(r.Context(), row, p, diagnostic, guard)
	}
	if err != nil {
		if errors.Is(err, errPhoneSessionChanged) {
			result := map[string]any{"code": "media_session_changed"}
			var raw string
			if a.db().db.QueryRow(`SELECT diagnostic_json FROM telephony_media_sessions WHERE call_id=? AND project_id=?`, row.ID, row.ProjectID).Scan(&raw) == nil {
				var state audioSessionCorrelation
				if json.Unmarshal([]byte(raw), &state) == nil {
					result["current_generation"] = safeAudioDiagnosticID(state.SessionID)
				}
			}
			writeJSONStatus(w, 409, result)
			return
		}
		status := http.StatusServiceUnavailable
		if errors.Is(err, errPhoneAccessDenied) {
			status = http.StatusForbidden
		}
		identity := phoneIdentity{}
		if p != nil {
			identity = p.Identity
		}
		network := audioNetworkEvent{CallID: row.ID, ProjectID: row.ProjectID, AdviserIdentity: identity, IdentitySource: "authorized_http_session", Session: diagnostic, Retention: 7 * 24 * time.Hour}
		enqueueAudioAttachmentFailure(network, "softphone.media.session_issue_failed", status, "media_session_unavailable", nil, a.audioNetworks.enqueue)
		writePhoneSessionFailure(w, err)
		return
	}
	writeJSON(w, session)
}

func (a *App) validatePhonePolicy(project string, p phonePolicy) error {
	if err := validatePhoneDelegations(p); err != nil {
		return err
	}

	if len(p.Users) > 10000 || len(p.Groups) > 1000 {
		return errors.New("policy too large")
	}
	validateGrant := func(g phoneGrant) error {
		if g.Role != "user" && g.Role != "supervisor" {
			return errors.New("role must be user or supervisor")
		}
		for _, id := range g.Destinations {
			d, e := a.findRoutingDestination(project, id)
			if e != nil || d == nil || (d.Kind != "browser" && g.Role != "supervisor") || !d.Enabled {
				return errors.New("grant requires an enabled destination in this project; users require browser destinations")
			}
		}
		for _, n := range g.OutboundNumbers {
			if !validE164(n) {
				return errors.New("outbound number must be E.164")
			}
		}
		if len(g.TransferTargets) > 200 {
			return errors.New("too many transfer targets")
		}
		for _, id := range g.TransferTargets {
			if e := a.validTransferTargetID(project, id); e != nil {
				return e
			}
		}
		return nil
	}
	// Provider IDs are unique. Several IDs may share one issuer only as aliases
	// of the exact same identity endpoint (same URL and format), each with its
	// own actions; a second endpoint for an issuer is a conflicting authority.
	providers := map[string]bool{}
	issuers := map[string]string{}
	for _, provider := range p.Providers {
		issuer := provider.IssuerApp + "\x00" + provider.IssuerInstallID
		authority := provider.URL + "\x00" + provider.Format
		if existing, seen := issuers[issuer]; !validPhoneProvider(provider) || providers[provider.ID] || seen && existing != authority {
			return errors.New("invalid or duplicate online identity provider")
		}
		providers[provider.ID] = true
		issuers[issuer] = authority
	}
	groups := map[string]bool{}
	users := map[string]bool{}
	for _, g := range p.Groups {
		if g.ID == "" || groups[g.ID] {
			return errors.New("group IDs must be unique and nonempty")
		}
		groups[g.ID] = true
		if e := validateGrant(g.phoneGrant); e != nil {
			return e
		}
	}
	for _, u := range p.Users {
		if !u.Identity.valid() || users[u.Identity.key()] {
			return errors.New("users need unique complete verified identities")
		}
		users[u.Identity.key()] = true
		if e := validateGrant(u.phoneGrant); e != nil {
			return e
		}
		for _, g := range u.Groups {
			if !groups[g] {
				return errors.New("unknown access group")
			}
		}
	}
	return nil
}

// Administrative policy writes use optimistic revision checking, so concurrent
// changes cannot silently restore removed membership. No application-user route
// maps to this endpoint, including supervisor sessions.
func (a *App) handlePhoneAccess(w http.ResponseWriter, r *http.Request) {
	if boundServiceHTTP(r) {
		http.Error(w, "operator setup credentials required", 403)
		return
	}

	if _, delegated := phoneRequestIdentity(r); delegated {
		http.Error(w, "operator credentials required", 403)
		return
	}
	project, err := a.panelProject(r)
	if err != nil {
		http.Error(w, "project not allowed", 403)
		return
	}
	if r.URL.Path == "/access/policy" {
		if r.Method == "GET" {
			p, e := a.phonePolicy(project)
			if e != nil {
				http.Error(w, "policy unavailable", 500)
				return
			}
			writeJSON(w, p)
			return
		}
		if r.Method != "PUT" {
			http.Error(w, "method not allowed", 405)
			return
		}
		var p phonePolicy
		if decodeJSONBody(r, &p) != nil {
			http.Error(w, "invalid policy", 400)
			return
		}
		saved, e := a.writePhonePolicy(project, p)
		var refused *policyWriteError
		if errors.As(e, &refused) {
			http.Error(w, refused.message, refused.status)
			return
		}
		writeJSON(w, saved)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/access/assign/") && r.Method == "POST" {
		id := strings.TrimPrefix(r.URL.Path, "/access/assign/")
		unlock := a.softphones.lockClaim(id)
		defer unlock()
		var identity phoneIdentity
		if decodeJSONBody(r, &identity) != nil || !identity.valid() {
			http.Error(w, "complete assignee identity required", 400)
			return
		}
		row, e := a.db().findCall(id)
		if e != nil || row == nil || row.ProjectID != project {
			http.Error(w, "call not found", 404)
			return
		}
		if isTerminalStatus(row.Status) || row.PeerKind != peerKindHuman {
			http.Error(w, "active human call required", 409)
			return
		}
		// Assignment is for a backend-prepared leg. It cannot displace a live operator.
		owner, _, e := a.phoneOwner(id)
		if e != nil || owner != "" {
			http.Error(w, "call already assigned", 409)
			return
		}
		if hub := a.softphones.hubFor(id); hub.browserWriter() != nil {
			http.Error(w, "call already has browser audio", 409)
			return
		}
		p, e := a.phonePrincipal(project, identity)
		if e != nil || (row.Direction == "outbound" && !p.Numbers[row.FromNumber]) || (row.Direction == "inbound" && !p.Destinations[row.RoutingDestinationID]) {
			http.Error(w, "assignee lacks call permissions", 403)
			return
		}
		if e = a.setPhoneOwner(row, p, row.RoutingDestinationID); e != nil {
			http.Error(w, "assignment unavailable", 500)
			return
		}
		_, e = a.db().db.Exec(`DELETE FROM telephony_media_sessions WHERE call_id=?`, id)
		if e != nil {
			http.Error(w, "session invalidation failed", 500)
			return
		}
		writeJSON(w, map[string]any{"call_id": id, "assigned": true})
		return
	}
	http.NotFound(w, r)
}

func phoneGrantKeys(grants map[string]bool) []string {
	keys := make([]string, 0, len(grants))
	for key, allowed := range grants {
		if allowed {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

func phonePlaceholders(count int) string {
	return strings.TrimSuffix(strings.Repeat("?,", count), ",")
}

// phoneCallSource is one way a call can be a candidate for a user: a query for
// call IDs.
type phoneCallSource struct {
	query string
	args  []any
	// history names the ID column of a source that grows with the project's
	// past calls. The others only ever hold calls that are going on now.
	history string
}

// Select only calls with an indexed path to this principal. The permission
// checks below remain authoritative: a historical offer or a destination
// grant alone does not make a call visible or answerable.
func phoneCallSources(p *phonePrincipal, project string) []phoneCallSource {
	sources := []phoneCallSource{{`SELECT call_id FROM telephony_call_owners WHERE project_id=? AND principal=?`, []any{project, p.Identity.key()}, "call_id"}}
	add := func(history, query string, values []string, rest ...any) {
		args := []any{project}
		for _, value := range values {
			args = append(args, value)
		}
		sources = append(sources, phoneCallSource{query, append(args, rest...), history})
	}
	destinations := phoneGrantKeys(p.Destinations)
	if len(destinations) > 0 {
		placeholders := phonePlaceholders(len(destinations))
		add("", `SELECT o.call_id FROM call_offers o JOIN call_ring_runs r ON r.id=o.run_id
			WHERE o.project_id=? AND o.destination_id IN (`+placeholders+`)
			AND o.kind='browser' AND o.status='offered' AND o.expires_at>?
			AND r.status='ringing'`, destinations, ringTime(time.Now()))
		// A ringing transfer offers a connected call to its destinations.
		add("", `SELECT t.call_id FROM call_transfers t WHERE t.status='ringing' AND t.project_id=?
			AND EXISTS (SELECT 1 FROM json_each(t.destinations_json) d WHERE d.value IN (`+placeholders+`))`, destinations)
		// A direct browser destination can be answerable without a ring run.
		// Pending calls are the only such calls not covered by ownership.
		add("", `SELECT id FROM calls WHERE project_id=? AND direction='inbound'
			AND status='pending' AND peer_kind='human' AND routing_destination_id IN (`+placeholders+`)`, destinations)
		if p.Supervisor {
			add("id", `SELECT id FROM calls WHERE project_id=? AND direction='inbound'
				AND routing_destination_id IN (`+placeholders+`)`, destinations)
			add("call_id", `SELECT call_id FROM telephony_call_owners
				WHERE project_id=? AND destination_id IN (`+placeholders+`)`, destinations)
		}
	}
	if p.Supervisor {
		if numbers := phoneGrantKeys(p.Numbers); len(numbers) > 0 {
			add("id", `SELECT id FROM calls WHERE project_id=? AND direction='outbound'
				AND from_number IN (`+phonePlaceholders(len(numbers))+`)`, numbers)
		}
	}
	if len(p.supervision) > 0 && p.ListenScope {
		// Only active calls are candidates. filterPhoneCalls verifies owner,
		// organization and the exact grant before returning any row.
		add("", `SELECT id FROM calls WHERE project_id=? AND status IN ('answered','in-progress')`, nil)
	}
	return sources
}

func phoneCallCandidates(p *phonePrincipal, project string) (string, []any) {
	var queries []string
	var args []any
	for _, source := range phoneCallSources(p, project) {
		queries = append(queries, source.query)
		args = append(args, source.args...)
	}
	return strings.Join(queries, " UNION "), args
}

// phoneCallCandidateTest is the same choice as phoneCallCandidates, asked about
// one call at a time: walked.id. Collecting a supervisor's candidates reads
// every past call they may see, while a page needs only the newest of them.
func phoneCallCandidateTest(p *phonePrincipal, project string) (string, []any) {
	var current, tests []string
	var currentArgs, args []any
	for _, source := range phoneCallSources(p, project) {
		if source.history != "" {
			tests = append(tests, `EXISTS(`+source.query+` AND `+source.history+`=walked.id)`)
			args = append(args, source.args...)
		} else {
			current = append(current, source.query)
			currentArgs = append(currentArgs, source.args...)
		}
	}
	if len(current) > 0 {
		tests = append(tests, `walked.id IN (`+strings.Join(current, " UNION ")+`)`)
		args = append(args, currentArgs...)
	}
	return `(` + strings.Join(tests, " OR ") + `)`, args
}

// Apply visibility before the result limit. Paging here traverses only calls
// with an indexed ownership, offer, or destination candidate for this user.
func (a *App) recentPhoneCalls(r *http.Request, project string, limit int) ([]callRow, error) {
	model, _, err := a.phoneCallRead(r, project, limit, false)
	return model.rows, err
}

func writePhoneSessionFailure(w http.ResponseWriter, err error) {
	if errors.Is(err, errPhoneAccessDenied) {
		http.Error(w, "call not owned by user", http.StatusForbidden)
		return
	}
	writeJSONStatus(w, http.StatusServiceUnavailable, map[string]any{"code": "media_session_unavailable"})
}

type phonePolicyCache struct {
	mu       sync.Mutex
	projects map[string]cachedPhonePolicy
}

type cachedPhonePolicy struct {
	epoch  int64
	policy *phonePolicy
}

func (a *App) cachedPhonePolicy(project string) (*phonePolicy, error) {
	var revision, epoch int64
	err := a.db().db.QueryRow(`SELECT p.revision,v.revision FROM telephony_access_policies p JOIN telephony_policy_versions v ON v.project_id=p.project_id WHERE p.project_id=?`, project).Scan(&revision, &epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return &phonePolicy{}, nil
	}
	if err != nil {
		return nil, err
	}
	a.policyReads.mu.Lock()
	defer a.policyReads.mu.Unlock()
	if saved := a.policyReads.projects[project]; saved.policy != nil && saved.policy.Revision == revision && saved.epoch == epoch {
		return saved.policy, nil
	}
	fresh, err := a.phonePolicy(project)
	if err != nil {
		return nil, err
	}
	fresh.resourceGrants, err = loadPhoneResourceGrants(a.db().db, project)
	if err != nil {
		return nil, err
	}
	if a.policyReads.projects == nil || len(a.policyReads.projects) >= 256 {
		a.policyReads.projects = make(map[string]cachedPhonePolicy)
	}
	a.policyReads.projects[project] = cachedPhonePolicy{epoch, &fresh}
	return &fresh, nil
}

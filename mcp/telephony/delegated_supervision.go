package main

import (
	"encoding/json"
	"strings"
)

const supervisionWrite = "telephony.supervision.write"

func supervisionAction(s string) bool { return s == "call.listen" || s == "call.coach" }
func (g phoneResourceGrant) supervision() bool {
	for _, s := range g.Actions {
		if supervisionAction(s) {
			return true
		}
	}
	return false
}
func (d phoneDelegation) supervises(r phoneResource) bool {
	if !containsString(d.Permissions, supervisionWrite) {
		return false
	}
	switch r.Kind {
	case "destination":
		return matchesLinePrefix(d.DestinationPrefixes, r.ID)
	case "destination_prefix":
		if !validLinePrefix(r.ID) {
			return false
		}
		for _, prefix := range d.DestinationPrefixes {
			if validLinePrefix(prefix) && strings.HasPrefix(r.ID, prefix) {
				return true
			}
		}
	}
	return false
}
func samePhoneAuthority(a, b phoneIdentity) bool {
	return a.valid() && b.valid() && a.OrganizationID != "" && a.OrganizationID == b.OrganizationID && a.IssuerApp == b.IssuerApp && a.IssuerInstallID == b.IssuerInstallID
}

// A supervision grant follows its operator delegation. Losing that delegation
// or its authority invalidates even an otherwise-current listener lease.
func delegatedSupervision(policy phonePolicy, g phoneResourceGrant) bool {
	for _, d := range policy.Delegations {
		if d.AppInstallID == g.Administrator && d.grant(g, false, g.Administrator) {
			return true
		}
	}
	return false
}

func (p *phonePrincipal) maySupervise(action string) bool {
	if p.Supervisor {
		return true
	}
	if !supervisionAction(action) {
		return false
	}
	for _, g := range p.supervision {
		if containsString(g.Actions, action) {
			return true
		}
	}
	return false
}

// Never turn a scoped listener into a supervisor for unrelated ordinary
// lines. Authorize the current answering line, including after a transfer.
func (a *App) delegatedListen(p *phonePrincipal, row *callRow, action string) bool {
	if p == nil || len(p.supervision) == 0 || row == nil || row.ProjectID != p.Project || isTerminalStatus(row.Status) {
		return false
	}
	owner, line, err := a.phoneReadOwner(p, row)
	var identity phoneIdentity
	if err != nil || line == "" || json.Unmarshal([]byte(owner), &identity) != nil || !samePhoneAuthority(identity, p.Identity) {
		return false
	}
	for _, g := range p.supervision {
		if !containsString(g.Actions, action) {
			continue
		}
		r := g.Resource
		if r.Kind == "destination" && r.ID == line || r.Kind == "destination_prefix" && len(line) > len(r.ID) && strings.HasPrefix(line, r.ID) {
			return true
		}
	}
	return false
}
func (a *App) coachAuthorized(p *phonePrincipal, row *callRow) bool {
	return p == nil || p.Supervisor && p.Listen && p.Coach && a.phoneCallAllowed(p, row, true) || a.delegatedListen(p, row, "call.coach")
}

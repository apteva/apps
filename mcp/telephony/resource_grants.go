package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
)

type phoneGrantReader interface {
	Query(string, ...any) (*sql.Rows, error)
}

func loadPhoneResourceGrants(q phoneGrantReader, project string) ([]phoneResourceGrant, error) {
	return loadPhoneResourceGrantsFor(q, project, nil)
}

// The reservation transaction checks one identity using resource_grants_principal.
func loadPhoneResourceGrantsFor(q phoneGrantReader, project string, identity *phoneIdentity) ([]phoneResourceGrant, error) {
	query := `SELECT id,principal_json,resource_kind,resource_id,actions_json,administrator_install_id FROM telephony_resource_grants WHERE project_id=? AND enabled=1 AND deleted=0`
	args := []any{project}
	if identity != nil {
		query += " AND principal_json=?"
		args = append(args, identity.key())
	}
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var grants []phoneResourceGrant
	for rows.Next() {
		var g phoneResourceGrant
		var principal, actions string
		if err = rows.Scan(&g.ID, &principal, &g.Resource.Kind, &g.Resource.ID, &actions, &g.Administrator); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(principal), &g.Principal); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(actions), &g.Actions); err != nil {
			return nil, err
		}
		g.Enabled = true
		grants = append(grants, g)
	}
	return grants, rows.Err()
}

// Legacy policy remains additive, except that an explicit disabled user is
// rejected before independent grants are considered. Supervision grants are
// checked separately and never enter ordinary destination scopes.
func (p *phonePrincipal) forAction(action string) *phonePrincipal {
	if p == nil {
		return nil
	}
	copy := *p
	if p.resourceActions == nil {
		return &copy
	}
	copy.Destinations = make(map[string]bool, len(p.legacyDestinations)+len(p.resourceActions[action]))
	for id, allowed := range p.legacyDestinations {
		copy.Destinations[id] = allowed
	}
	for id, allowed := range p.resourceActions[action] {
		copy.Destinations[id] = allowed
	}
	return &copy
}
func (p *phonePrincipal) outboundDestination(requested, from string) (string, error) {
	if p == nil {
		return "", nil
	}
	if requested == "" && p.legacyNumbers[from] {
		return "", nil
	}
	allowed := p.forAction("call.dial").Destinations
	if requested != "" {
		if !allowed[requested] {
			return "", errors.New("outbound destination not permitted")
		}
		return requested, nil
	}
	var ids []string
	for id, ok := range allowed {
		if ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	if len(ids) != 1 {
		return "", errors.New("select one permitted outbound destination")
	}
	return ids[0], nil
}

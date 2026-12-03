package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// keyLimits narrows where and how an API key may be used (0.17.0). Every
// field is optional; an empty value places no limit. All limits are checked
// in the gateway after the route matched and before the route's scopes.
type keyLimits struct {
	// AllowedRoutes holds "METHOD /pattern" or "/pattern" entries matched
	// against the public request path (not route ids, so one wildcard route
	// such as ANY /v1/* can still be narrowed per path).
	AllowedRoutes  []string `json:"allowed_routes,omitempty"`
	AllowedMethods []string `json:"allowed_methods,omitempty"`
	// AllowedCIDRs is checked against the client address the platform
	// resolved and signed for this install; forwarded headers are ignored.
	AllowedCIDRs []string `json:"allowed_cidrs,omitempty"`
	// AllowedStages lists stage names. With it set, requests not served by
	// one of those stages (including the stage-less API path) are refused.
	AllowedStages []string `json:"allowed_stages,omitempty"`
	// ReadOnly allows GET, HEAD and OPTIONS only, whatever the scopes say.
	ReadOnly bool `json:"read_only,omitempty"`
}

const maxKeyLimitEntries = 64

var keyLimitFields = []string{"allowed_routes", "allowed_methods", "allowed_cidrs", "allowed_stages", "read_only"}

func (l keyLimits) empty() bool {
	return len(l.AllowedRoutes) == 0 && len(l.AllowedMethods) == 0 && len(l.AllowedCIDRs) == 0 && len(l.AllowedStages) == 0 && !l.ReadOnly
}

func (l keyLimits) json() string {
	raw, _ := json.Marshal(l)
	return string(raw)
}

func parseKeyLimits(raw string) (keyLimits, error) {
	var l keyLimits
	if strings.TrimSpace(raw) == "" {
		return l, nil
	}
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		return l, errors.New("invalid stored API key limits")
	}
	return l, nil
}

// hasKeyLimitArgs reports whether args set any limit field.
func hasKeyLimitArgs(args map[string]any) bool {
	for _, f := range keyLimitFields {
		if _, ok := args[f]; ok {
			return true
		}
	}
	if _, ok := args["limits"]; ok {
		return true
	}
	return false
}

// normalizeKeyLimitArgs applies the limit fields present in args over base.
// Fields may be given at the top level or inside a "limits" object; a field
// that is present replaces the base value, and null clears it.
func normalizeKeyLimitArgs(args map[string]any, base keyLimits) (keyLimits, error) {
	fields := map[string]any{}
	if nested, ok := args["limits"]; ok && nested != nil {
		obj, ok := nested.(map[string]any)
		if !ok {
			return base, errors.New("limits must be an object")
		}
		for name, value := range obj {
			known := false
			for _, f := range keyLimitFields {
				if f == name {
					known = true
				}
			}
			if !known {
				return base, errors.New("unsupported limits field: " + name)
			}
			fields[name] = value
		}
	}
	for _, f := range keyLimitFields {
		if v, ok := args[f]; ok {
			fields[f] = v
		}
	}
	out := base
	var err error
	if v, ok := fields["allowed_routes"]; ok {
		if out.AllowedRoutes, err = normalizeAllowedRoutes(v); err != nil {
			return base, err
		}
	}
	if v, ok := fields["allowed_methods"]; ok {
		if out.AllowedMethods, err = normalizeAllowedMethods(v); err != nil {
			return base, err
		}
	}
	if v, ok := fields["allowed_cidrs"]; ok {
		if out.AllowedCIDRs, err = normalizeAllowedCIDRs(v); err != nil {
			return base, err
		}
	}
	if v, ok := fields["allowed_stages"]; ok {
		if out.AllowedStages, err = normalizeAllowedStages(v); err != nil {
			return base, err
		}
	}
	if v, ok := fields["read_only"]; ok {
		switch b := v.(type) {
		case nil:
			out.ReadOnly = false
		case bool:
			out.ReadOnly = b
		default:
			return base, errors.New("read_only must be a boolean")
		}
	}
	return out, nil
}

func stringList(v any, field string) ([]string, error) {
	if v == nil {
		return nil, nil
	}
	var raw []any
	switch t := v.(type) {
	case []any:
		raw = t
	case []string:
		for _, s := range t {
			raw = append(raw, s)
		}
	default:
		return nil, errors.New(field + " must be an array of strings")
	}
	if len(raw) > maxKeyLimitEntries {
		return nil, fmt.Errorf("%s accepts at most %d entries", field, maxKeyLimitEntries)
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s, ok := item.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return nil, errors.New(field + " must be an array of non-empty strings")
		}
		out = append(out, strings.TrimSpace(s))
	}
	return out, nil
}

func uniqueSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func normalizeAllowedRoutes(v any) ([]string, error) {
	items, err := stringList(v, "allowed_routes")
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		method, pattern := "", item
		if fields := strings.Fields(item); len(fields) == 2 {
			method, pattern = fields[0], fields[1]
		} else if len(fields) != 1 {
			return nil, errors.New("allowed_routes entries look like \"GET /v1/orders/*\" or \"/v1/*\"")
		}
		if method != "" {
			if method, err = normalizeMethod(method); err != nil {
				return nil, errors.New("allowed_routes: " + err.Error())
			}
		}
		if pattern, err = normalizePathPattern(pattern); err != nil {
			return nil, errors.New("allowed_routes: " + err.Error())
		}
		if method == "" || method == "ANY" {
			out = append(out, pattern)
		} else {
			out = append(out, method+" "+pattern)
		}
	}
	return uniqueSorted(out), nil
}

func normalizeAllowedMethods(v any) ([]string, error) {
	items, err := stringList(v, "allowed_methods")
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		m, err := normalizeMethod(item)
		if err != nil || m == "ANY" {
			return nil, errors.New("allowed_methods entries must be GET, POST, PUT, PATCH, DELETE, HEAD or OPTIONS")
		}
		out = append(out, m)
	}
	return uniqueSorted(out), nil
}

func normalizeAllowedCIDRs(v any) ([]string, error) {
	items, err := stringList(v, "allowed_cidrs")
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		var prefix netip.Prefix
		if strings.Contains(item, "/") {
			prefix, err = netip.ParsePrefix(item)
		} else {
			var addr netip.Addr
			addr, err = netip.ParseAddr(item)
			if err == nil {
				addr = addr.Unmap()
				prefix = netip.PrefixFrom(addr, addr.BitLen())
			}
		}
		if err != nil {
			return nil, errors.New("allowed_cidrs: invalid address or CIDR " + item)
		}
		prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits())
		if !prefix.IsValid() {
			return nil, errors.New("allowed_cidrs: invalid CIDR " + item)
		}
		out = append(out, prefix.Masked().String())
	}
	return uniqueSorted(out), nil
}

func normalizeAllowedStages(v any) ([]string, error) {
	items, err := stringList(v, "allowed_stages")
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if len(item) > 64 || strings.ContainsAny(item, " \t\r\n") {
			return nil, errors.New("allowed_stages entries must be stage names")
		}
	}
	return uniqueSorted(items), nil
}

// readOnlyMethods are allowed for read_only keys. A WebSocket upgrade is a
// GET and therefore allowed; the route decides whether it accepts upgrades.
var readOnlyMethods = map[string]bool{"GET": true, "HEAD": true, "OPTIONS": true}

// checkKeyLimits enforces a key's limits for one request. checkRoute is false
// for the OpenAPI document, where only the stage and address limits apply.
func checkKeyLimits(r *http.Request, api *API, l keyLimits, method, path string, checkRoute bool) error {
	if l.empty() {
		return nil
	}
	if len(l.AllowedStages) > 0 {
		allowed := false
		for _, s := range l.AllowedStages {
			if api.StageName != "" && s == api.StageName {
				allowed = true
			}
		}
		if !allowed {
			return authFailureCode(http.StatusForbidden, "stage_not_allowed", "api key is not allowed on this stage", nil)
		}
	}
	if len(l.AllowedCIDRs) > 0 {
		ip, err := sdk.ClientIPFromRequest(r)
		if err != nil || ip == "" {
			return authFailureCode(http.StatusForbidden, "ip_not_allowed", "client address unavailable for an address-restricted api key", err)
		}
		addr, err := netip.ParseAddr(ip)
		if err != nil {
			return authFailureCode(http.StatusForbidden, "ip_not_allowed", "client address unavailable for an address-restricted api key", err)
		}
		addr = addr.Unmap()
		allowed := false
		for _, c := range l.AllowedCIDRs {
			if p, err := netip.ParsePrefix(c); err == nil && p.Contains(addr) {
				allowed = true
				break
			}
		}
		if !allowed {
			return authFailureCode(http.StatusForbidden, "ip_not_allowed", "api key is not allowed from this address", nil)
		}
	}
	if !checkRoute {
		return nil
	}
	method = strings.ToUpper(method)
	if l.ReadOnly && !readOnlyMethods[method] {
		return authFailureCode(http.StatusForbidden, "method_not_allowed", "api key is read-only", nil)
	}
	if len(l.AllowedMethods) > 0 {
		allowed := false
		for _, m := range l.AllowedMethods {
			if m == method {
				allowed = true
			}
		}
		if !allowed {
			return authFailureCode(http.StatusForbidden, "method_not_allowed", "api key is not allowed to use this method", nil)
		}
	}
	if len(l.AllowedRoutes) > 0 {
		allowed := false
		for _, entry := range l.AllowedRoutes {
			m, pattern := "", entry
			if i := strings.IndexByte(entry, ' '); i > 0 {
				m, pattern = entry[:i], entry[i+1:]
			}
			if m != "" && m != method {
				continue
			}
			if _, ok := matchPath(pattern, path); ok {
				allowed = true
				break
			}
		}
		if !allowed {
			return authFailureCode(http.StatusForbidden, "route_not_allowed", "api key is not allowed on this route", nil)
		}
	}
	return nil
}

// --- templates ----------------------------------------------------------

type keyTemplate struct {
	ID          int64          `json:"id"`
	ProjectID   string         `json:"project_id,omitempty"`
	APIID       int64          `json:"api_id"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Scopes      []string       `json:"scopes"`
	Claims      map[string]any `json:"claims"`
	Limits      keyLimits      `json:"limits"`
	TTLSeconds  int64          `json:"ttl_seconds,omitempty"`
	UsagePlanID int64          `json:"usage_plan_id,omitempty"`
	CreatedAt   string         `json:"created_at,omitempty"`
	UpdatedAt   string         `json:"updated_at,omitempty"`
	scopesJSON  string
	claimsJSON  string
}

const keyTemplateCols = `id, project_id, api_id, name, description, scopes_json, claims_json, limits_json, ttl_seconds, usage_plan_id, created_at, updated_at`

func scanKeyTemplate(row interface{ Scan(...any) error }) (*keyTemplate, error) {
	var t keyTemplate
	var limitsJSON string
	if err := row.Scan(&t.ID, &t.ProjectID, &t.APIID, &t.Name, &t.Description, &t.scopesJSON, &t.claimsJSON, &limitsJSON, &t.TTLSeconds, &t.UsagePlanID, &t.CreatedAt, &t.UpdatedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(t.scopesJSON), &t.Scopes); err != nil {
		return nil, errors.New("invalid stored template scopes")
	}
	decoder := json.NewDecoder(strings.NewReader(t.claimsJSON))
	decoder.UseNumber()
	if err := decoder.Decode(&t.Claims); err != nil {
		return nil, errors.New("invalid stored template claims")
	}
	var err error
	if t.Limits, err = parseKeyLimits(limitsJSON); err != nil {
		return nil, err
	}
	if t.Scopes == nil {
		t.Scopes = []string{}
	}
	if t.Claims == nil {
		t.Claims = map[string]any{}
	}
	return &t, nil
}

func dbGetKeyTemplate(db *sql.DB, pid string, apiID int64, id int64, name string) (*keyTemplate, error) {
	var row *sql.Row
	if id != 0 {
		row = db.QueryRow(`SELECT `+keyTemplateCols+` FROM api_key_templates WHERE project_id=? AND api_id=? AND id=?`, pid, apiID, id)
	} else {
		row = db.QueryRow(`SELECT `+keyTemplateCols+` FROM api_key_templates WHERE project_id=? AND api_id=? AND name=?`, pid, apiID, name)
	}
	t, err := scanKeyTemplate(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return t, err
}

func dbListKeyTemplates(db *sql.DB, pid string, apiID int64) ([]*keyTemplate, error) {
	rows, err := db.Query(`SELECT `+keyTemplateCols+` FROM api_key_templates WHERE project_id=? AND api_id=? ORDER BY name`, pid, apiID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*keyTemplate{}
	for rows.Next() {
		t, err := scanKeyTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// templateArg resolves the template named by args["template"] (a name or an
// id). It returns nil when no template was asked for.
func templateArg(db *sql.DB, pid string, apiID int64, args map[string]any) (*keyTemplate, error) {
	v, ok := args["template"]
	if !ok || v == nil {
		if id := intArg(args, "template_id", 0); id != 0 {
			v = float64(id)
		} else {
			return nil, nil
		}
	}
	var t *keyTemplate
	var err error
	switch x := v.(type) {
	case string:
		if strings.TrimSpace(x) == "" {
			return nil, nil
		}
		t, err = dbGetKeyTemplate(db, pid, apiID, 0, strings.TrimSpace(x))
	case float64:
		t, err = dbGetKeyTemplate(db, pid, apiID, int64(x), "")
	case int:
		t, err = dbGetKeyTemplate(db, pid, apiID, int64(x), "")
	case int64:
		t, err = dbGetKeyTemplate(db, pid, apiID, x, "")
	case json.Number:
		n, convErr := x.Int64()
		if convErr != nil {
			return nil, errors.New("template must be a template name or id")
		}
		t, err = dbGetKeyTemplate(db, pid, apiID, n, "")
	default:
		return nil, errors.New("template must be a template name or id")
	}
	if err != nil {
		return nil, err
	}
	if t == nil {
		return nil, errors.New("unknown key template")
	}
	return t, nil
}

func (a *App) toolKeyTemplateSave(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return nil, err
	}
	name := strings.TrimSpace(stringArg(args, "name", ""))
	if !slugRe.MatchString(name) || strings.HasSuffix(name, "-") {
		return nil, errors.New("name must be lowercase letters, digits, and internal dashes")
	}
	description := strings.TrimSpace(stringArg(args, "description", ""))
	if len(description) > 1000 {
		return nil, errors.New("description exceeds 1000 characters")
	}
	scopes, err := normalizedScopes(args["scopes"])
	if err != nil {
		return nil, err
	}
	claims, err := normalizedCredentialClaims(args["claims"])
	if err != nil {
		return nil, err
	}
	limits, err := normalizeKeyLimitArgs(args, keyLimits{})
	if err != nil {
		return nil, err
	}
	ttl := int64(intArg(args, "ttl_seconds", 0))
	if ttl < 0 || ttl > 10*365*24*3600 {
		return nil, errors.New("ttl_seconds must be between 0 and 10 years")
	}
	planID := int64(intArg(args, "usage_plan_id", 0))
	if planID != 0 {
		var planAPI int64
		if err := ctx.AppDB().QueryRow(`SELECT api_id FROM api_usage_plans WHERE project_id=? AND id=?`, api.ProjectID, planID).Scan(&planAPI); err != nil || planAPI != api.ID {
			return nil, errors.New("usage plan not found for this api")
		}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	existing, err := dbGetKeyTemplate(ctx.AppDB(), api.ProjectID, api.ID, 0, name)
	if err != nil {
		return nil, err
	}
	action := "created"
	if existing != nil {
		action = "updated"
	}
	_, err = ctx.AppDB().Exec(`INSERT INTO api_key_templates(project_id,api_id,name,description,scopes_json,claims_json,limits_json,ttl_seconds,usage_plan_id,created_at,updated_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(project_id,api_id,name) DO UPDATE SET description=excluded.description,scopes_json=excluded.scopes_json,
 claims_json=excluded.claims_json,limits_json=excluded.limits_json,ttl_seconds=excluded.ttl_seconds,
 usage_plan_id=excluded.usage_plan_id,updated_at=excluded.updated_at`,
		api.ProjectID, api.ID, name, description, string(scopes), string(claims), limits.json(), ttl, planID, now, now)
	if err != nil {
		return nil, err
	}
	t, err := dbGetKeyTemplate(ctx.AppDB(), api.ProjectID, api.ID, 0, name)
	// Templates are presets: changing one never touches keys made from it.
	return map[string]any{"template": t, "action": action}, err
}

func (a *App) toolKeyTemplateList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return nil, err
	}
	rows, err := dbListKeyTemplates(ctx.AppDB(), api.ProjectID, api.ID)
	return map[string]any{"templates": rows, "count": len(rows)}, err
}

func (a *App) toolKeyTemplateDelete(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return nil, err
	}
	t, err := templateArg(ctx.AppDB(), api.ProjectID, api.ID, args)
	if err != nil {
		return nil, err
	}
	if t == nil {
		return nil, errors.New("template required")
	}
	res, err := ctx.AppDB().Exec(`DELETE FROM api_key_templates WHERE project_id=? AND api_id=? AND id=?`, api.ProjectID, api.ID, t.ID)
	if err != nil {
		return nil, err
	}
	n, _ := res.RowsAffected()
	// Keys made from it keep their own copy of the values and its id.
	return map[string]any{"deleted": n > 0}, nil
}

// toolKeyUpdate changes an active key's name, scopes, claims, expiry,
// metadata, limits or template. Open WebSockets and event streams of the key
// are closed (code 4005) and its unused tickets dropped, so every connection
// is re-checked against the new values.
func (a *App) toolKeyUpdate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	pid, err := projectFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	id := int64(intArg(args, "id", 0))
	key, err := dbGetAPIKey(ctx.AppDB(), pid, id)
	if err != nil {
		return nil, err
	}
	if key == nil {
		return nil, errors.New("api key not found")
	}
	if key.Status != "active" {
		return nil, errors.New("only active api keys can be updated")
	}
	var changed []string
	name, scopesJSON, claimsJSON, metadataJSON, expiresAt := key.Name, mustJSON(key.Scopes, "[]"), mustJSON(key.Claims, "{}"), mustJSON(key.Metadata, "{}"), key.ExpiresAt
	limits, templateID := key.Limits, key.TemplateID
	planID := int64(-1)
	tmpl, err := templateArg(ctx.AppDB(), pid, key.APIID, args)
	if err != nil {
		return nil, err
	}
	if tmpl != nil {
		// Applying a template copies its current values over the key; fields
		// given explicitly in this call still win below.
		scopesJSON, claimsJSON, limits, templateID = tmpl.scopesJSON, tmpl.claimsJSON, tmpl.Limits, tmpl.ID
		if tmpl.TTLSeconds > 0 {
			expiresAt = time.Now().Add(time.Duration(tmpl.TTLSeconds) * time.Second).UTC().Format(time.RFC3339)
		}
		if tmpl.UsagePlanID != 0 {
			planID = tmpl.UsagePlanID
		}
		changed = append(changed, "template")
	}
	if _, ok := args["name"]; ok {
		name = strings.TrimSpace(stringArg(args, "name", ""))
		if name == "" || len(name) > 200 || strings.ContainsAny(name, "\r\n\x00") {
			return nil, errors.New("name must be 1-200 characters without control lines")
		}
		changed = append(changed, "name")
	}
	if v, ok := args["scopes"]; ok {
		raw, err := normalizedScopes(v)
		if err != nil {
			return nil, err
		}
		scopesJSON = string(raw)
		changed = append(changed, "scopes")
	}
	if v, ok := args["claims"]; ok {
		raw, err := normalizedCredentialClaims(v)
		if err != nil {
			return nil, err
		}
		claimsJSON = string(raw)
		changed = append(changed, "claims")
	}
	if v, ok := args["metadata"]; ok {
		raw, err := normalizedMetadata(v)
		if err != nil {
			return nil, err
		}
		metadataJSON = string(raw)
		changed = append(changed, "metadata")
	}
	if v, ok := args["expires_at"]; ok {
		s, isString := v.(string)
		if v != nil && !isString {
			return nil, errors.New("expires_at must be an RFC3339 timestamp, or empty to remove the expiry")
		}
		expiresAt = ""
		if strings.TrimSpace(s) != "" {
			t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
			if err != nil {
				return nil, errors.New("expires_at must be an RFC3339 timestamp")
			}
			expiresAt = t.UTC().Format(time.RFC3339)
		}
		changed = append(changed, "expires_at")
	}
	if hasKeyLimitArgs(args) {
		if limits, err = normalizeKeyLimitArgs(args, limits); err != nil {
			return nil, err
		}
		changed = append(changed, "limits")
	}
	if len(changed) == 0 {
		return nil, errors.New("nothing to update: pass name, scopes, claims, metadata, expires_at, template or a limit field")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE api_keys SET name=?, scopes_json=?, claims_json=?, metadata_json=?, expires_at=NULLIF(?,''),
		limits_json=?, template_id=?, updated_at=? WHERE project_id=? AND id=? AND status='active'`,
		name, scopesJSON, claimsJSON, metadataJSON, expiresAt, limits.json(), templateID, now, pid, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, errors.New("api key is no longer active")
	}
	if planID > 0 {
		if _, err := tx.Exec(`INSERT INTO api_key_usage_plans(project_id,api_key_id,usage_plan_id,created_at) VALUES(?,?,?,?)
		ON CONFLICT(api_key_id) DO UPDATE SET project_id=excluded.project_id,usage_plan_id=excluded.usage_plan_id,created_at=excluded.created_at`, pid, id, planID, now); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	a.streams.cancelMatchingCause(pid, 0, 0, id, errStreamCredentialChanged)
	a.wsTickets.revokeKey(pid, id)
	a.forgetThrottle(id)
	actor := strings.TrimSpace(stringArg(args, "actor", ""))
	if len(actor) > 200 {
		actor = actor[:200]
	}
	if a.ctx != nil {
		a.ctx.Logger().Info("api key updated", "project_id", pid, "api_id", key.APIID, "key_id", id, "fields", strings.Join(changed, ","), "actor", actor)
	}
	updated, err := dbGetAPIKey(ctx.AppDB(), pid, id)
	return map[string]any{"key": updated, "updated": changed}, err
}

func mustJSON(v any, def string) string {
	raw, err := json.Marshal(v)
	if err != nil || string(raw) == "null" {
		return def
	}
	return string(raw)
}

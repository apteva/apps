package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// OpenAPI per API (0.17.0). The settings and an optional owner-supplied
// document live on the API row and are copied into each immutable
// configuration, so promote and rollback move the spec with the routes.

const (
	openAPIModeOff       = "off"
	openAPIModeGenerated = "generated"
	openAPIModeDocument  = "document"

	openAPIPublic        = "public"
	openAPIAuthenticated = "authenticated"

	defaultOpenAPIPath     = "/openapi.json"
	maxOpenAPIDocumentSize = 2 << 20
	maxRouteOpenAPISize    = 256 << 10
)

type openAPISettings struct {
	Mode        string `json:"mode,omitempty"`
	Visibility  string `json:"visibility,omitempty"`
	Path        string `json:"path,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	// BasePath is appended to the server URL, e.g. "/v1"; document paths
	// are relative to it, and generated paths have it removed.
	BasePath string `json:"base_path,omitempty"`
}

func (s openAPISettings) enabled() bool {
	return s.Mode == openAPIModeGenerated || s.Mode == openAPIModeDocument
}

func parseOpenAPISettings(raw string) openAPISettings {
	var s openAPISettings
	_ = json.Unmarshal([]byte(defaultJSON(raw)), &s)
	if s.Mode == "" {
		s.Mode = openAPIModeOff
	}
	if s.Visibility == "" {
		s.Visibility = openAPIPublic
	}
	if s.Path == "" {
		s.Path = defaultOpenAPIPath
	}
	return s
}

// normalizeOpenAPISettings validates the openapi argument of api_update and
// api_config_create. null or {} switches the spec off.
func normalizeOpenAPISettings(v any) (string, error) {
	if v == nil {
		return "{}", nil
	}
	obj, ok := v.(map[string]any)
	if !ok {
		if raw, isString := v.(string); isString {
			if err := json.Unmarshal([]byte(raw), &obj); err != nil {
				return "", errors.New("openapi must be an object")
			}
		} else {
			return "", errors.New("openapi must be an object")
		}
	}
	raw, _ := json.Marshal(obj)
	var s openAPISettings
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&s); err != nil {
		return "", errors.New("invalid openapi settings: " + err.Error())
	}
	switch s.Mode {
	case "", openAPIModeOff, openAPIModeGenerated, openAPIModeDocument:
	default:
		return "", errors.New("openapi.mode must be off, generated or document")
	}
	switch s.Visibility {
	case "", openAPIPublic, openAPIAuthenticated:
	default:
		return "", errors.New("openapi.visibility must be public or authenticated")
	}
	if s.Path != "" {
		p, err := normalizePathPattern(s.Path)
		if err != nil || strings.ContainsAny(p, ":*") || p == "/" {
			return "", errors.New("openapi.path must be a fixed path such as /openapi.json")
		}
		s.Path = p
	}
	if s.BasePath != "" {
		p, err := normalizePathPattern(s.BasePath)
		if err != nil || strings.ContainsAny(p, ":*") {
			return "", errors.New("openapi.base_path must be a fixed path such as /v1")
		}
		if p == "/" {
			p = ""
		}
		s.BasePath = p
	}
	for name, v := range map[string]string{"title": s.Title, "version": s.Version} {
		if len(v) > 200 || strings.ContainsAny(v, "\r\n") {
			return "", errors.New("openapi." + name + " must be one line of at most 200 characters")
		}
	}
	if len(s.Description) > 20000 {
		return "", errors.New("openapi.description exceeds 20000 characters")
	}
	if s.Mode == openAPIModeOff || s.Mode == "" {
		s = openAPISettings{}
	}
	out, _ := json.Marshal(s)
	return string(out), nil
}

var openAPIMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

// normalizeOpenAPIDocument checks an owner-supplied document's shape (an
// OpenAPI 3.1 object with info and paths) and returns compact JSON. It is a
// structural check, not full schema validation. nil or "" removes it.
func normalizeOpenAPIDocument(v any) (string, error) {
	var raw []byte
	switch t := v.(type) {
	case nil:
		return "", nil
	case string:
		if strings.TrimSpace(t) == "" {
			return "", nil
		}
		raw = []byte(t)
	case map[string]any:
		raw, _ = json.Marshal(t)
	default:
		return "", errors.New("openapi_document must be a JSON object or a JSON string")
	}
	if len(raw) > maxOpenAPIDocumentSize {
		return "", fmt.Errorf("openapi_document exceeds %d bytes", maxOpenAPIDocumentSize)
	}
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&doc); err != nil || doc == nil {
		return "", errors.New("openapi_document must be a JSON object")
	}
	version, _ := doc["openapi"].(string)
	if !strings.HasPrefix(version, "3.1.") {
		return "", errors.New("openapi_document must be OpenAPI 3.1 (openapi: \"3.1.x\")")
	}
	info, ok := doc["info"].(map[string]any)
	if !ok {
		return "", errors.New("openapi_document.info must be an object")
	}
	if title, _ := info["title"].(string); strings.TrimSpace(title) == "" {
		return "", errors.New("openapi_document.info.title is required")
	}
	if v, present := info["version"]; present {
		if _, isString := v.(string); !isString {
			return "", errors.New("openapi_document.info.version must be a string")
		}
	}
	paths, present := doc["paths"]
	if !present {
		if _, hasComponents := doc["components"]; !hasComponents {
			if _, hasWebhooks := doc["webhooks"]; !hasWebhooks {
				return "", errors.New("openapi_document needs paths, components or webhooks")
			}
		}
	} else {
		pathMap, ok := paths.(map[string]any)
		if !ok {
			return "", errors.New("openapi_document.paths must be an object")
		}
		for p, item := range pathMap {
			if !strings.HasPrefix(p, "/") {
				return "", fmt.Errorf("openapi_document path %q must start with /", p)
			}
			itemMap, ok := item.(map[string]any)
			if !ok {
				return "", fmt.Errorf("openapi_document path %q must be an object", p)
			}
			for _, m := range openAPIMethods {
				if op, present := itemMap[m]; present {
					if _, ok := op.(map[string]any); !ok {
						return "", fmt.Errorf("openapi_document %s %s must be an object", strings.ToUpper(m), p)
					}
				}
			}
		}
	}
	if servers, present := doc["servers"]; present {
		if _, ok := servers.([]any); !ok {
			return "", errors.New("openapi_document.servers must be an array")
		}
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// routeOpenAPI is the optional per-route documentation for generated mode.
type routeOpenAPI struct {
	Summary        string         `json:"summary,omitempty"`
	Description    string         `json:"description,omitempty"`
	Tags           []string       `json:"tags,omitempty"`
	OperationID    string         `json:"operation_id,omitempty"`
	Deprecated     bool           `json:"deprecated,omitempty"`
	RequestSchema  map[string]any `json:"request_schema,omitempty"`
	ResponseSchema map[string]any `json:"response_schema,omitempty"`
}

var routeOpenAPIFields = []string{"summary", "description", "tags", "operation_id", "deprecated", "request_schema", "response_schema"}
var operationIDRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

// routeOpenAPIArg reads the route documentation fields of api_route_add,
// given at the top level or in an "openapi" object.
func routeOpenAPIArg(args map[string]any) (string, error) {
	fields := map[string]any{}
	if nested, ok := args["openapi"]; ok && nested != nil {
		obj, ok := nested.(map[string]any)
		if !ok {
			return "", errors.New("openapi must be an object")
		}
		for k, v := range obj {
			fields[k] = v
		}
	}
	for _, f := range routeOpenAPIFields {
		if v, ok := args[f]; ok {
			fields[f] = v
		}
	}
	if len(fields) == 0 {
		return "{}", nil
	}
	raw, _ := json.Marshal(fields)
	if len(raw) > maxRouteOpenAPISize {
		return "", fmt.Errorf("route openapi fields exceed %d bytes", maxRouteOpenAPISize)
	}
	var doc routeOpenAPI
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&doc); err != nil {
		return "", errors.New("invalid route openapi fields: " + err.Error())
	}
	if doc.OperationID != "" && !operationIDRe.MatchString(doc.OperationID) {
		return "", errors.New("operation_id must be 1-128 letters, digits, _ . or -")
	}
	if len(doc.Tags) > 20 {
		return "", errors.New("tags accepts at most 20 entries")
	}
	out, _ := json.Marshal(doc)
	return string(out), nil
}

// --- rendering ----------------------------------------------------------

type openAPISource struct {
	api      *API
	settings openAPISettings
	routes   []*APIRoute
	document string
	// configurationID is 0 for the live (stage-less) API.
	configurationID int64
	serverURL       string
}

const (
	schemeAPIKey = "ApiKeyAuth"
	schemeBearer = "BearerAuth"
)

type routeSecurity struct {
	public  bool
	apiKey  bool
	bearer  bool
	scopes  []string
	invalid bool
}

func securityForRoute(api *API, route *APIRoute) routeSecurity {
	policy, err := effectiveAuthPolicy(api.AuthJSON, route.AuthJSON)
	if err != nil {
		return routeSecurity{invalid: true}
	}
	var out routeSecurity
	add := func(p authorizerPolicy) {
		switch p.Kind {
		case "", "public":
			out.public = true
		case "api_key":
			out.apiKey = true
			out.scopes = append(out.scopes, p.RequiredScopes...)
		default:
			out.bearer = true
		}
	}
	if policy.Kind == "any_of" {
		for _, raw := range policy.Methods {
			if m, err := parseAuthPolicy(string(raw)); err == nil {
				add(m)
			}
		}
	} else {
		add(policy)
	}
	out.scopes = uniqueSorted(out.scopes)
	return out
}

func (s routeSecurity) requirements() []any {
	if s.public && !s.apiKey && !s.bearer {
		return []any{}
	}
	var reqs []any
	if s.apiKey {
		reqs = append(reqs, map[string]any{schemeAPIKey: []any{}})
	}
	if s.bearer {
		reqs = append(reqs, map[string]any{schemeBearer: []any{}})
	}
	return reqs
}

func openAPIPathForPattern(pattern, basePath string) (string, []map[string]any, bool) {
	if basePath != "" {
		if pattern != basePath && !strings.HasPrefix(pattern, basePath+"/") {
			return "", nil, false
		}
		pattern = strings.TrimPrefix(pattern, basePath)
		if pattern == "" {
			pattern = "/"
		}
	}
	var params []map[string]any
	parts := splitPath(pattern)
	for i, part := range parts {
		switch {
		case strings.HasPrefix(part, ":"):
			parts[i] = "{" + part[1:] + "}"
			params = append(params, map[string]any{"name": part[1:], "in": "path", "required": true, "schema": map[string]any{"type": "string"}})
		case part == "*":
			parts[i] = "{path}"
			params = append(params, map[string]any{"name": "path", "in": "path", "required": true, "description": "The rest of the path (wildcard route).", "schema": map[string]any{"type": "string"}})
		}
	}
	return "/" + strings.Join(parts, "/"), params, true
}

var nonIdentRe = regexp.MustCompile(`[^A-Za-z0-9]+`)

func renderOpenAPI(src openAPISource) (map[string]any, []string, error) {
	var warnings []string
	usesKey, usesBearer := false, false
	for _, r := range src.routes {
		if !r.Enabled {
			continue
		}
		sec := securityForRoute(src.api, r)
		usesKey = usesKey || sec.apiKey
		usesBearer = usesBearer || sec.bearer
	}
	var doc map[string]any
	if src.settings.Mode == openAPIModeDocument {
		if strings.TrimSpace(src.document) == "" {
			return nil, nil, errors.New("openapi mode is document but no openapi_document is stored")
		}
		decoder := json.NewDecoder(strings.NewReader(src.document))
		decoder.UseNumber()
		if err := decoder.Decode(&doc); err != nil {
			return nil, nil, errors.New("stored openapi_document is invalid")
		}
		warnings = append(warnings, fillDocumentFromRoutes(doc, src)...)
	} else {
		doc = map[string]any{"openapi": "3.1.0", "paths": generatedPaths(src, &warnings)}
	}
	info, _ := doc["info"].(map[string]any)
	if info == nil {
		info = map[string]any{}
		doc["info"] = info
	}
	if t, _ := info["title"].(string); t == "" || src.settings.Mode == openAPIModeGenerated {
		title := src.settings.Title
		if title == "" {
			title = src.api.Name
		}
		if title == "" {
			title = src.api.Slug
		}
		info["title"] = title
	}
	if src.settings.Description != "" && (src.settings.Mode == openAPIModeGenerated || info["description"] == nil) {
		info["description"] = src.settings.Description
	}
	if v, _ := info["version"].(string); v == "" {
		switch {
		case src.settings.Version != "":
			info["version"] = src.settings.Version
		case src.configurationID != 0:
			info["version"] = "config-" + strconv.FormatInt(src.configurationID, 10)
		default:
			info["version"] = "live"
		}
	}
	if src.configurationID != 0 {
		info["x-apteva-configuration-id"] = src.configurationID
	}
	if src.api.StageName != "" {
		info["x-apteva-stage"] = src.api.StageName
	}
	doc["servers"] = []any{map[string]any{"url": src.serverURL}}
	if usesKey || usesBearer {
		components, _ := doc["components"].(map[string]any)
		if components == nil {
			components = map[string]any{}
			doc["components"] = components
		}
		schemes, _ := components["securitySchemes"].(map[string]any)
		if schemes == nil {
			schemes = map[string]any{}
			components["securitySchemes"] = schemes
		}
		if _, ok := schemes[schemeAPIKey]; usesKey && !ok {
			schemes[schemeAPIKey] = map[string]any{"type": "apiKey", "in": "header", "name": "X-API-Key",
				"description": "API key. Also accepted as Authorization: Bearer <key>."}
		}
		if _, ok := schemes[schemeBearer]; usesBearer && !ok {
			schemes[schemeBearer] = map[string]any{"type": "http", "scheme": "bearer"}
		}
	}
	sort.Strings(warnings)
	return doc, warnings, nil
}

func generatedPaths(src openAPISource, warnings *[]string) map[string]any {
	paths := map[string]any{}
	for _, r := range src.routes {
		if !r.Enabled {
			continue
		}
		p, params, ok := openAPIPathForPattern(r.PathPattern, src.settings.BasePath)
		if !ok {
			*warnings = append(*warnings, fmt.Sprintf("route %s %s is outside base_path %s and is left out", r.Method, r.PathPattern, src.settings.BasePath))
			continue
		}
		var meta routeOpenAPI
		_ = json.Unmarshal([]byte(defaultJSON(r.OpenAPIJSON)), &meta)
		methods := []string{strings.ToLower(r.Method)}
		if r.Method == "ANY" {
			methods = []string{"get", "post", "put", "patch", "delete"}
		}
		item, _ := paths[p].(map[string]any)
		if item == nil {
			item = map[string]any{}
			paths[p] = item
		}
		sec := securityForRoute(src.api, r)
		for _, m := range methods {
			if _, exists := item[m]; exists {
				continue // a higher-priority route already documents it
			}
			op := map[string]any{}
			id := meta.OperationID
			if id == "" {
				id = strings.Trim(nonIdentRe.ReplaceAllString(m+"_"+p, "_"), "_")
			} else if len(methods) > 1 {
				id += "_" + m
			}
			op["operationId"] = id
			if meta.Summary != "" {
				op["summary"] = meta.Summary
			}
			if meta.Description != "" {
				op["description"] = meta.Description
			}
			if len(meta.Tags) > 0 {
				op["tags"] = meta.Tags
			}
			if meta.Deprecated {
				op["deprecated"] = true
			}
			if len(params) > 0 {
				op["parameters"] = params
			}
			if meta.RequestSchema != nil && m != "get" && m != "head" && m != "delete" {
				op["requestBody"] = map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": meta.RequestSchema}}}
			}
			ok := map[string]any{"description": "Success"}
			switch {
			case r.TargetKind == "app_events":
				ok["content"] = map[string]any{"text/event-stream": map[string]any{"schema": map[string]any{"type": "string"}}}
			case meta.ResponseSchema != nil:
				ok["content"] = map[string]any{"application/json": map[string]any{"schema": meta.ResponseSchema}}
			}
			responses := map[string]any{"200": ok}
			applySecurity(op, responses, sec)
			op["responses"] = responses
			item[m] = op
		}
	}
	return paths
}

func applySecurity(op, responses map[string]any, sec routeSecurity) {
	op["security"] = sec.requirements()
	if len(sec.scopes) > 0 {
		op["x-required-scopes"] = sec.scopes
		note := "Requires API key scopes: " + strings.Join(sec.scopes, ", ") + "."
		if d, _ := op["description"].(string); d != "" {
			op["description"] = d + "\n\n" + note
		} else {
			op["description"] = note
		}
	}
	if responses != nil && (sec.apiKey || sec.bearer) {
		if _, ok := responses["401"]; !ok {
			responses["401"] = map[string]any{"description": "Missing or invalid credential"}
		}
		if _, ok := responses["403"]; !ok {
			responses["403"] = map[string]any{"description": "Credential not allowed for this operation"}
		}
	}
}

var docParamRe = regexp.MustCompile(`\{([^{}/]+)\}`)

// fillDocumentFromRoutes completes an owner document from the routes that
// serve it: an operation without its own security gets its route's, and
// coverage warnings are collected. The owner's own security and
// x-required-scopes are kept, since one wildcard route can serve many
// operations that the app behind it authorizes differently.
func fillDocumentFromRoutes(doc map[string]any, src openAPISource) []string {
	var warnings []string
	paths, _ := doc["paths"].(map[string]any)
	covered := map[int64]bool{}
	pathKeys := make([]string, 0, len(paths))
	for p := range paths {
		pathKeys = append(pathKeys, p)
	}
	sort.Strings(pathKeys)
	for _, p := range pathKeys {
		item, _ := paths[p].(map[string]any)
		if item == nil {
			continue
		}
		full := src.settings.BasePath + p
		if full == "" {
			full = "/"
		}
		sample := docParamRe.ReplaceAllString(full, "x")
		for _, m := range openAPIMethods {
			op, ok := item[m].(map[string]any)
			if !ok {
				continue
			}
			method := strings.ToUpper(m)
			route := matchRouteForDoc(src.routes, method, sample)
			if route == nil {
				warnings = append(warnings, fmt.Sprintf("spec operation %s %s has no route", method, p))
				continue
			}
			covered[route.ID] = true
			sec := securityForRoute(src.api, route)
			if _, has := op["security"]; !has {
				op["security"] = sec.requirements()
			}
			declared := stringSlice(op["x-required-scopes"])
			if declared == nil && len(sec.scopes) > 0 {
				op["x-required-scopes"] = sec.scopes
			} else if declared != nil && len(sec.scopes) > 0 && strings.Join(uniqueSorted(declared), ",") != strings.Join(sec.scopes, ",") {
				warnings = append(warnings, fmt.Sprintf("spec operation %s %s documents scopes %v but its route requires %v", method, p, uniqueSorted(declared), sec.scopes))
			}
		}
	}
	for _, r := range src.routes {
		if !r.Enabled || r.TargetKind == "ws_ticket" || covered[r.ID] {
			continue
		}
		if !routeCoveredByDoc(r, pathKeys, paths, src.settings.BasePath) {
			warnings = append(warnings, fmt.Sprintf("route %s %s has no spec operation", r.Method, r.PathPattern))
		}
	}
	return warnings
}

func matchRouteForDoc(routes []*APIRoute, method, path string) *APIRoute {
	segments := splitPath(path)
	sorted := append([]*APIRoute(nil), routes...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Priority < sorted[j].Priority })
	for _, r := range sorted {
		if !r.Enabled || (r.Method != "ANY" && r.Method != method) {
			continue
		}
		if _, ok := matchSegments(splitPath(r.PathPattern), segments); ok {
			return r
		}
	}
	return nil
}

func routeCoveredByDoc(r *APIRoute, pathKeys []string, paths map[string]any, basePath string) bool {
	for _, p := range pathKeys {
		item, _ := paths[p].(map[string]any)
		sample := docParamRe.ReplaceAllString(basePath+p, "x")
		if _, ok := matchSegments(splitPath(r.PathPattern), splitPath(sample)); !ok {
			continue
		}
		for _, m := range openAPIMethods {
			if _, ok := item[m]; ok && (r.Method == "ANY" || strings.ToLower(r.Method) == m) {
				return true
			}
		}
	}
	return false
}

func stringSlice(v any) []string {
	items, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// --- loading ------------------------------------------------------------

func dbOpenAPIDocument(db *sql.DB, pid string, apiID, configurationID int64) (string, error) {
	var doc string
	var err error
	if configurationID != 0 {
		err = db.QueryRow(`SELECT openapi_document FROM api_configurations WHERE project_id=? AND id=?`, pid, configurationID).Scan(&doc)
	} else {
		err = db.QueryRow(`SELECT openapi_document FROM apis WHERE project_id=? AND id=?`, pid, apiID).Scan(&doc)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return doc, err
}

func openAPIServerURL(api *API, settings openAPISettings) string {
	if api.Hostname != "" {
		return "https://" + api.Hostname + settings.BasePath
	}
	// Without a hostname the API is reached through the platform's app
	// proxy; a relative URL resolves against where the document was read.
	return "/api/apps/api/gw/" + api.Slug + settings.BasePath
}

func (a *App) loadOpenAPISource(db *sql.DB, api *API) (openAPISource, error) {
	settings := parseOpenAPISettings(api.OpenAPIJSON)
	src := openAPISource{api: api, settings: settings, configurationID: api.ConfigurationID, serverURL: openAPIServerURL(api, settings)}
	var err error
	if api.ConfigurationID != 0 {
		src.routes, err = dbListConfigurationRoutes(db, api.ProjectID, api.ConfigurationID)
	} else {
		src.routes, err = dbListRoutes(db, api.ProjectID, api.ID)
	}
	if err != nil {
		return src, err
	}
	if settings.Mode == openAPIModeDocument {
		src.document, err = dbOpenAPIDocument(db, api.ProjectID, api.ID, api.ConfigurationID)
	}
	return src, err
}

// --- serving ------------------------------------------------------------

// serveOpenAPI answers GET/HEAD (and CORS preflight) for the spec path of an
// API whose openapi mode is on. It is logged under target kind "openapi".
func (a *App) serveOpenAPI(w http.ResponseWriter, r *http.Request, api *API, settings openAPISettings, preflight bool, logRow *RequestLog, start time.Time) {
	logRow.TargetKind = "openapi"
	if !preflight && r.Method != http.MethodGet && r.Method != http.MethodHead {
		logRow.StatusCode = http.StatusMethodNotAllowed
		w.Header().Set("Allow", "GET, HEAD")
		httpErr(w, http.StatusMethodNotAllowed, "GET or HEAD")
		return
	}
	specRoute := &APIRoute{Method: "GET", PathPattern: settings.Path, AuthJSON: "{}", CORSJSON: "{}", Enabled: true}
	corsWriter, handled, err := prepareGatewayCORS(w, r, api, specRoute, http.MethodGet, preflight)
	if err != nil {
		logRow.StatusCode = http.StatusForbidden
		logRow.Error = safeUpstreamError(err)
		httpErr(w, http.StatusForbidden, err.Error())
		return
	}
	if handled {
		logRow.StatusCode = http.StatusNoContent
		return
	}
	w = corsWriter
	if settings.Visibility == openAPIAuthenticated {
		authCtx, err := a.authorizeOpenAPI(r, api)
		logRow.AuthKind, logRow.Subject = authCtx.Kind, authCtx.Subject
		if err != nil {
			a.writeAuthorizationError(w, r, err, logRow, start)
			return
		}
	} else {
		logRow.AuthKind = "public"
	}
	src, err := a.loadOpenAPISource(a.ctx.AppReadDB(), api)
	if err != nil {
		logRow.StatusCode = http.StatusInternalServerError
		logRow.Error = safeUpstreamError(err)
		httpErr(w, http.StatusInternalServerError, "openapi document unavailable")
		return
	}
	doc, _, err := renderOpenAPI(src)
	if err != nil {
		logRow.StatusCode = http.StatusServiceUnavailable
		logRow.Error = err.Error()
		httpErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	body, err := json.Marshal(doc)
	if err != nil {
		logRow.StatusCode = http.StatusInternalServerError
		httpErr(w, http.StatusInternalServerError, "openapi document unavailable")
		return
	}
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`
	w.Header().Set("ETag", etag)
	if settings.Visibility == openAPIAuthenticated {
		w.Header().Set("Cache-Control", "private, max-age=60")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=60")
	}
	w.Header().Set("Vary", "Origin")
	if match := r.Header.Get("If-None-Match"); match != "" && (match == etag || match == "*") {
		logRow.StatusCode = http.StatusNotModified
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	logRow.StatusCode = http.StatusOK
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// authorizeOpenAPI accepts, for visibility "authenticated": an API key of
// this API (any scopes; the key's stage and address limits apply), or a
// credential accepted by the API's (or stage's) default auth policy.
func (a *App) authorizeOpenAPI(r *http.Request, api *API) (authContext, error) {
	key := strings.TrimSpace(r.Header.Get("X-API-Key"))
	if key == "" {
		if bearer := bearerToken(r.Header.Get("Authorization")); strings.HasPrefix(bearer, apiKeyPlaintextPrefix) {
			key = bearer
		}
	}
	if key != "" {
		credential, ok, err := validateAPIKey(a.ctx.AppDB(), api.ProjectID, api.ID, key)
		if err != nil {
			return authContext{Kind: "api_key"}, authFailure(503, "authentication service unavailable", err)
		}
		if !ok {
			return authContext{Kind: "api_key"}, authFailure(401, "invalid api key", nil)
		}
		subject := "api_key:" + strconv.FormatInt(credential.ID, 10)
		if err := checkKeyLimits(r, api, credential.Limits, http.MethodGet, gatewayPath(r), false); err != nil {
			return authContext{Kind: "api_key", Subject: subject, KeyID: credential.ID}, err
		}
		return authContext{Kind: "api_key", Subject: subject, KeyID: credential.ID}, nil
	}
	policy, err := parseAuthPolicy(api.AuthJSON)
	if err != nil || policy.Kind == "" || policy.Kind == "public" {
		return authContext{Kind: "public"}, authFailure(401, "missing authentication credential", nil)
	}
	return a.authorizeRequest(r, api, &APIRoute{Method: "GET", AuthJSON: "{}", CORSJSON: "{}", Enabled: true})
}

// --- tool ---------------------------------------------------------------

func (a *App) toolOpenAPIGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return nil, err
	}
	view := *api
	if stageID := int64(intArg(args, "stage_id", 0)); stageID != 0 {
		stage, err := dbGetStage(ctx.AppDB(), api.ProjectID, stageID)
		if err != nil {
			return nil, err
		}
		if stage == nil || stage.APIID != api.ID {
			return nil, errors.New("stage not found for this api")
		}
		view.StageID, view.StageName, view.ConfigurationID = stage.ID, stage.Name, stage.ConfigurationID
		if stage.Hostname != "" {
			view.Hostname = stage.Hostname
		}
	} else if configID := int64(intArg(args, "configuration_id", 0)); configID != 0 {
		view.ConfigurationID = configID
	}
	if view.ConfigurationID != 0 {
		c, err := dbGetConfiguration(ctx.AppDB(), api.ProjectID, view.ConfigurationID)
		if err != nil {
			return nil, err
		}
		if c == nil || c.APIID != api.ID {
			return nil, errors.New("configuration not found for this api")
		}
		view.OpenAPIJSON, view.AuthJSON = c.OpenAPIJSON, c.AuthJSON
		if view.StageID != 0 {
			if stage, _ := dbGetStage(ctx.AppDB(), api.ProjectID, view.StageID); stage != nil && strings.TrimSpace(stage.AuthJSON) != "" {
				view.AuthJSON = stage.AuthJSON
			}
		}
	}
	settings := parseOpenAPISettings(view.OpenAPIJSON)
	out := map[string]any{"settings": settings, "configuration_id": view.ConfigurationID}
	if !settings.enabled() {
		out["enabled"] = false
		return out, nil
	}
	src, err := a.loadOpenAPISource(ctx.AppDB(), &view)
	if err != nil {
		return nil, err
	}
	doc, warnings, err := renderOpenAPI(src)
	if err != nil {
		return nil, err
	}
	out["enabled"] = true
	out["document"] = doc
	out["warnings"] = nonNilStrings(warnings)
	out["url"] = strings.TrimSuffix(openAPIServerURL(&view, openAPISettings{}), "/") + settings.Path
	return out, nil
}

// openAPIWarningsForConfiguration renders a configuration's spec to report
// coverage warnings when it is saved. It never blocks the save.
func (a *App) openAPIWarningsForConfiguration(db *sql.DB, api *API, c *APIConfiguration) []string {
	settings := parseOpenAPISettings(c.OpenAPIJSON)
	if !settings.enabled() {
		return nil
	}
	view := *api
	view.ConfigurationID, view.OpenAPIJSON, view.AuthJSON = c.ID, c.OpenAPIJSON, c.AuthJSON
	src, err := a.loadOpenAPISource(db, &view)
	if err != nil {
		return []string{"openapi could not be checked: " + err.Error()}
	}
	_, warnings, err := renderOpenAPI(src)
	if err != nil {
		return []string{err.Error()}
	}
	return nonNilStrings(warnings)
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

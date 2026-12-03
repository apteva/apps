package main

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func (a *App) MCPTools() []sdk.Tool {
	return []sdk.Tool{
		{
			Name:        "api_create",
			Description: "Create an API and optionally expose a hostname. Args: slug, name?, description?, hostname?, dns_mode? (manual|domains|skipped), allow_http?, cors?, auth?, openapi?, openapi_document?.",
			InputSchema: schemaObject(map[string]any{
				"project_id":       map[string]any{"type": "string"},
				"slug":             map[string]any{"type": "string"},
				"name":             map[string]any{"type": "string"},
				"description":      map[string]any{"type": "string"},
				"hostname":         map[string]any{"type": "string"},
				"dns_mode":         map[string]any{"type": "string"},
				"allow_http":       map[string]any{"type": "boolean"},
				"cors":             corsPolicySchema(),
				"auth":             authPolicySchema(),
				"openapi":          openAPISettingsSchema(),
				"openapi_document": openAPIDocumentSchema(),
			}, []string{"slug"}),
			Handler: a.toolAPICreate,
		},
		{Name: "api_get", Description: "Fetch one API by id or slug.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"},
			"id":         map[string]any{"type": "integer"},
			"slug":       map[string]any{"type": "string"},
		}, nil), Handler: a.toolAPIGet},
		{Name: "api_list", Description: "List APIs in this project.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"},
		}, nil), Handler: a.toolAPIList},
		{Name: "api_update", Description: "Update an API. Args: id or slug plus name?, description?, status?, hostname?, dns_mode?, allow_http?, cors?, auth?, openapi?, openapi_document?. openapi settings and document are copied into configurations created afterwards; stages serve the copy in their configuration.", InputSchema: schemaObject(map[string]any{
			"openapi":          openAPISettingsSchema(),
			"openapi_document": openAPIDocumentSchema(),
			"project_id":       map[string]any{"type": "string"},
			"id":               map[string]any{"type": "integer"},
			"slug":             map[string]any{"type": "string"},
			"name":             map[string]any{"type": "string"},
			"description":      map[string]any{"type": "string"},
			"status":           map[string]any{"type": "string"},
			"hostname":         map[string]any{"type": "string"},
			"dns_mode":         map[string]any{"type": "string"},
			"allow_http":       map[string]any{"type": "boolean"},
			"cors":             corsPolicySchema(),
			"auth":             authPolicySchema(),
		}, nil), Handler: a.toolAPIUpdate},
		{Name: "api_delete", Description: "Delete an API.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"},
			"id":         map[string]any{"type": "integer"},
			"slug":       map[string]any{"type": "string"},
		}, nil), Handler: a.toolAPIDelete},
		{
			Name:        "api_route_add",
			Description: "Add or update a route. target_kind is function, app, http, app_events, or ws_ticket. For app_events, target_ref is the source app and events must contain topics, optional exact or bounded-in data.* match fields, a safe output object with optional constrained $data.* projections, and optional coalesce_ms. websocket (GET app routes only) lets clients open a WebSocket to the app path through the gateway; authenticated routes only. Browsers connect with ?ticket= from a POST ws_ticket route (target_ref \"gateway\"), which mints a single-use ticket for the calling API key valid 60 s; API keys in WebSocket URLs are refused.",
			InputSchema: schemaObject(map[string]any{
				"project_id":   map[string]any{"type": "string"},
				"api_id":       map[string]any{"type": "integer"},
				"api_slug":     map[string]any{"type": "string"},
				"method":       map[string]any{"type": "string"},
				"path_pattern": map[string]any{"type": "string"},
				"target_kind":  map[string]any{"type": "string"},
				"target_ref":   map[string]any{"type": "string"},
				"target_path":  map[string]any{"type": "string"},
				"stage":        map[string]any{"type": "string", "description": "Function routes only: the Functions stage to invoke (Functions 1.23.0+), e.g. \"{{stage.vars.functions_stage}}\". Resolved per stage-served request; unknown or paused stages are refused by Functions. Empty runs the active version."},
				"events":       map[string]any{"type": "object"},
				"websocket": map[string]any{
					"description": "true, or an object with enabled, max_connections_per_key (default 4), max_duration_seconds (default 3600), idle_timeout_seconds (default 300), max_message_bytes (default 4194304), bytes_per_second (one budget for both directions, 0 = unlimited). Gateway close codes: 4001 credential revoked, 4002 max duration, 4003 idle timeout, 4004 credential expired, 1009 message too big, 1012 route changed. Upstream close codes are relayed unchanged.",
					"oneOf":       []any{map[string]any{"type": "boolean"}, map[string]any{"type": "object"}},
				},
				"auth":            authPolicySchema(),
				"cors":            corsPolicySchema(),
				"timeout_ms":      map[string]any{"type": "integer", "description": "Total upstream budget in milliseconds, including queueing, preparation, execution and response transfer (default 30000, maximum 300000)."},
				"priority":        map[string]any{"type": "integer"},
				"enabled":         map[string]any{"type": "boolean"},
				"summary":         map[string]any{"type": "string", "description": "OpenAPI (generated mode): operation summary."},
				"description":     map[string]any{"type": "string", "description": "OpenAPI (generated mode): operation description."},
				"tags":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "OpenAPI (generated mode): operation tags."},
				"operation_id":    map[string]any{"type": "string", "description": "OpenAPI (generated mode): operationId; generated from method and path when empty."},
				"deprecated":      map[string]any{"type": "boolean"},
				"request_schema":  map[string]any{"type": "object", "description": "OpenAPI (generated mode): JSON Schema of the JSON request body."},
				"response_schema": map[string]any{"type": "object", "description": "OpenAPI (generated mode): JSON Schema of the JSON 200 response."},
			}, []string{"method", "path_pattern", "target_kind", "target_ref"}),
			Handler: a.toolRouteAdd,
		},
		{Name: "api_route_list", Description: "List routes for an API.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"},
			"api_id":     map[string]any{"type": "integer"},
			"api_slug":   map[string]any{"type": "string"},
		}, nil), Handler: a.toolRouteList},
		{Name: "api_route_delete", Description: "Delete a route by id.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"},
			"id":         map[string]any{"type": "integer"},
		}, []string{"id"}), Handler: a.toolRouteDelete},
		{Name: "api_key_create", Description: "Create a generic API credential. Returns plaintext key only when newly created; an idempotent retry returns metadata with created=false and no secret.", InputSchema: schemaObject(map[string]any{
			"project_id":      map[string]any{"type": "string"},
			"api_id":          map[string]any{"type": "integer"},
			"api_slug":        map[string]any{"type": "string"},
			"name":            map[string]any{"type": "string"},
			"subject_type":    map[string]any{"type": "string"},
			"subject_id":      map[string]any{"type": "string"},
			"claims":          map[string]any{"type": "object", "description": "Generic verified claims forwarded to authenticated Functions. Reserved or secret-like claim names are rejected."},
			"scopes":          map[string]any{"type": "array", "maxItems": 64, "uniqueItems": true, "items": map[string]any{"type": "string"}},
			"expires_at":      map[string]any{"type": "string", "description": "Optional RFC3339 expiration timestamp."},
			"metadata":        map[string]any{"type": "object", "description": "Management metadata; never forwarded to Functions."},
			"external_id":     map[string]any{"type": "string", "description": "Optional unique external credential identifier within the API."},
			"idempotency_key": map[string]any{"type": "string", "description": "Optional issuance operation key. Reuse with different arguments is rejected."},
			"template":        map[string]any{"description": "Optional key template name or id. The key copies the template's scopes, claims, limits, expiry (ttl_seconds) and usage plan; fields given here win. Unknown templates are refused.", "oneOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "integer"}}},
			"allowed_routes":  keyLimitSchema()["allowed_routes"],
			"allowed_methods": keyLimitSchema()["allowed_methods"],
			"allowed_cidrs":   keyLimitSchema()["allowed_cidrs"],
			"allowed_stages":  keyLimitSchema()["allowed_stages"],
			"read_only":       keyLimitSchema()["read_only"],
		}, []string{"name"}), Handler: a.toolKeyCreate},
		{Name: "api_key_update", Description: "Change an active key: name, scopes, claims, metadata, expires_at (empty removes it), limits, or template (re-copies the template's current values). A limit field given replaces that field; null clears it. The key's open WebSockets and event streams close with code 4005 and its unused tickets are dropped, so they reconnect under the new values. The secret never changes. actor is an optional label recorded in the gateway log.", InputSchema: schemaObject(map[string]any{
			"project_id":      map[string]any{"type": "string"},
			"id":              map[string]any{"type": "integer"},
			"name":            map[string]any{"type": "string"},
			"scopes":          map[string]any{"type": "array", "maxItems": 64, "uniqueItems": true, "items": map[string]any{"type": "string"}},
			"claims":          map[string]any{"type": "object"},
			"metadata":        map[string]any{"type": "object"},
			"expires_at":      map[string]any{"type": "string", "description": "RFC3339 timestamp, or empty to remove the expiry."},
			"template":        map[string]any{"oneOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "integer"}}},
			"actor":           map[string]any{"type": "string", "description": "Who asked for the change; written to the gateway log."},
			"allowed_routes":  keyLimitSchema()["allowed_routes"],
			"allowed_methods": keyLimitSchema()["allowed_methods"],
			"allowed_cidrs":   keyLimitSchema()["allowed_cidrs"],
			"allowed_stages":  keyLimitSchema()["allowed_stages"],
			"read_only":       keyLimitSchema()["read_only"],
		}, []string{"id"}), Handler: a.toolKeyUpdate},
		{Name: "api_key_template_save", Description: "Create or replace a named key template for an API: scopes, claims, limits, ttl_seconds (default expiry) and usage_plan_id. Changing a template affects keys created from it later, never existing keys.", InputSchema: schemaObject(map[string]any{
			"project_id":      map[string]any{"type": "string"},
			"api_id":          map[string]any{"type": "integer"},
			"api_slug":        map[string]any{"type": "string"},
			"name":            map[string]any{"type": "string", "description": "Lowercase letters, digits and dashes, unique per API."},
			"description":     map[string]any{"type": "string"},
			"scopes":          map[string]any{"type": "array", "maxItems": 64, "uniqueItems": true, "items": map[string]any{"type": "string"}},
			"claims":          map[string]any{"type": "object"},
			"ttl_seconds":     map[string]any{"type": "integer", "minimum": 0},
			"usage_plan_id":   map[string]any{"type": "integer"},
			"allowed_routes":  keyLimitSchema()["allowed_routes"],
			"allowed_methods": keyLimitSchema()["allowed_methods"],
			"allowed_cidrs":   keyLimitSchema()["allowed_cidrs"],
			"allowed_stages":  keyLimitSchema()["allowed_stages"],
			"read_only":       keyLimitSchema()["read_only"],
		}, []string{"name"}), Handler: a.toolKeyTemplateSave},
		{Name: "api_key_template_list", Description: "List key templates for an API.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"}, "api_id": map[string]any{"type": "integer"}, "api_slug": map[string]any{"type": "string"},
		}, nil), Handler: a.toolKeyTemplateList},
		{Name: "api_key_template_delete", Description: "Delete a key template by name or id. Keys made from it keep their values.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"}, "api_id": map[string]any{"type": "integer"}, "api_slug": map[string]any{"type": "string"},
			"template": map[string]any{"oneOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "integer"}}},
		}, []string{"template"}), Handler: a.toolKeyTemplateDelete},
		{Name: "api_key_get", Description: "Fetch API key metadata by id. Secrets and hashes are never returned.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"}, "id": map[string]any{"type": "integer"},
		}, []string{"id"}), Handler: a.toolKeyGet},
		{Name: "api_key_list", Description: "List API keys for an API.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"},
			"api_id":     map[string]any{"type": "integer"},
			"api_slug":   map[string]any{"type": "string"},
		}, nil), Handler: a.toolKeyList},
		{Name: "api_key_list_by_subject", Description: "List generic API credentials by exact subject_type and subject_id, optionally restricted to one API.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"}, "api_id": map[string]any{"type": "integer"}, "api_slug": map[string]any{"type": "string"},
			"subject_type": map[string]any{"type": "string"}, "subject_id": map[string]any{"type": "string"},
		}, []string{"subject_type", "subject_id"}), Handler: a.toolKeyListBySubject},
		{Name: "api_key_revoke", Description: "Revoke an API key by id.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"},
			"id":         map[string]any{"type": "integer"},
		}, []string{"id"}), Handler: a.toolKeyRevoke},
		{Name: "api_key_revoke_by_subject", Description: "Revoke every active credential for an exact generic subject, optionally restricted to one API.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"}, "api_id": map[string]any{"type": "integer"}, "api_slug": map[string]any{"type": "string"},
			"subject_type": map[string]any{"type": "string"}, "subject_id": map[string]any{"type": "string"},
		}, []string{"subject_type", "subject_id"}), Handler: a.toolKeyRevokeBySubject},
		{Name: "api_usage_plan_create", Description: "Create an operational token-bucket request policy for an API. This is traffic control, not billing.", InputSchema: usagePlanInputSchema(false), Handler: a.toolUsagePlanCreate},
		{Name: "api_usage_plan_get", Description: "Fetch an API usage plan by id.", InputSchema: schemaObject(map[string]any{"project_id": map[string]any{"type": "string"}, "id": map[string]any{"type": "integer"}}, []string{"id"}), Handler: a.toolUsagePlanGet},
		{Name: "api_usage_plan_list", Description: "List operational usage plans for an API.", InputSchema: schemaObject(map[string]any{"project_id": map[string]any{"type": "string"}, "api_id": map[string]any{"type": "integer"}, "api_slug": map[string]any{"type": "string"}}, nil), Handler: a.toolUsagePlanList},
		{Name: "api_usage_plan_update", Description: "Update an operational usage plan.", InputSchema: usagePlanInputSchema(true), Handler: a.toolUsagePlanUpdate},
		{Name: "api_usage_plan_attach_key", Description: "Attach one usage plan to an API key, replacing its prior plan.", InputSchema: schemaObject(map[string]any{"project_id": map[string]any{"type": "string"}, "key_id": map[string]any{"type": "integer"}, "usage_plan_id": map[string]any{"type": "integer"}}, []string{"key_id", "usage_plan_id"}), Handler: a.toolUsagePlanAttachKey},
		{Name: "api_usage_plan_detach_key", Description: "Remove the operational usage plan from an API key.", InputSchema: schemaObject(map[string]any{"project_id": map[string]any{"type": "string"}, "key_id": map[string]any{"type": "integer"}}, []string{"key_id"}), Handler: a.toolUsagePlanDetachKey},
		{Name: "api_logs", Description: "List recent request logs for an API.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"},
			"api_id":     map[string]any{"type": "integer"},
			"api_slug":   map[string]any{"type": "string"},
			"limit":      map[string]any{"type": "integer"},
			"before_id":  map[string]any{"type": "integer", "minimum": 1},
		}, nil), Handler: a.toolLogs},
		{Name: "api_config_create", Description: "Create an immutable configuration snapshot of the current API routes and policies, including the API's openapi settings and document. openapi and openapi_document replace those for this snapshot only. Returns openapi_warnings (spec operations without a route, routes without a spec operation, scope mismatches); warnings never block the save.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"}, "api_id": map[string]any{"type": "integer"}, "api_slug": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"},
			"openapi": openAPISettingsSchema(), "openapi_document": openAPIDocumentSchema(),
		}, nil), Handler: a.toolConfigCreate},
		{Name: "api_config_clone", Description: "Clone an immutable API configuration into a new version.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"}, "api_id": map[string]any{"type": "integer"}, "api_slug": map[string]any{"type": "string"}, "configuration_id": map[string]any{"type": "integer"}, "name": map[string]any{"type": "string"},
		}, []string{"configuration_id"}), Handler: a.toolConfigClone},
		{Name: "api_config_list", Description: "List immutable API configurations.", InputSchema: schemaObject(map[string]any{"project_id": map[string]any{"type": "string"}, "api_id": map[string]any{"type": "integer"}, "api_slug": map[string]any{"type": "string"}}, nil), Handler: a.toolConfigList},
		{Name: "api_config_diff", Description: "Compare the routes in two immutable API configurations.", InputSchema: schemaObject(map[string]any{"project_id": map[string]any{"type": "string"}, "left_configuration_id": map[string]any{"type": "integer"}, "right_configuration_id": map[string]any{"type": "integer"}}, []string{"left_configuration_id", "right_configuration_id"}), Handler: a.toolConfigDiff},
		{Name: "api_stage_create", Description: "Create an opt-in stage pointing at an immutable configuration. Existing APIs remain legacy unless a stage is created. vars fill {{stage.vars.<key>}} placeholders in route targets for requests served by this stage.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"}, "api_id": map[string]any{"type": "integer"}, "api_slug": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}, "configuration_id": map[string]any{"type": "integer"}, "hostname": map[string]any{"type": "string"}, "status": map[string]any{"type": "string"}, "cors": corsPolicySchema(), "auth": authPolicySchema(), "vars": stageVarsSchema(),
		}, []string{"name"}), Handler: a.toolStageCreate},
		{Name: "api_stage_list", Description: "List stages for an API.", InputSchema: schemaObject(map[string]any{"project_id": map[string]any{"type": "string"}, "api_id": map[string]any{"type": "integer"}, "api_slug": map[string]any{"type": "string"}}, nil), Handler: a.toolStageList},
		{Name: "api_stage_get", Description: "Fetch a stage by id.", InputSchema: schemaObject(map[string]any{"project_id": map[string]any{"type": "string"}, "stage_id": map[string]any{"type": "integer"}}, []string{"stage_id"}), Handler: a.toolStageGet},
		{Name: "api_stage_update", Description: "Update stage metadata, hostname, enabled state, vars, or optional CORS/auth defaults. vars replaces the whole variable map. Pass expected_rev to fail with a conflict if the stage changed since it was read.", InputSchema: schemaObject(map[string]any{"project_id": map[string]any{"type": "string"}, "stage_id": map[string]any{"type": "integer"}, "name": map[string]any{"type": "string"}, "hostname": map[string]any{"type": "string"}, "status": map[string]any{"type": "string"}, "cors": corsPolicySchema(), "auth": authPolicySchema(), "vars": stageVarsSchema(), "expected_rev": expectedRevSchema()}, []string{"stage_id"}), Handler: a.toolStageUpdate},
		{Name: "api_stage_promote", Description: "Atomically point a stage at an immutable configuration, recording the replaced one as previous_configuration_id.", InputSchema: schemaObject(map[string]any{"project_id": map[string]any{"type": "string"}, "stage_id": map[string]any{"type": "integer"}, "configuration_id": map[string]any{"type": "integer"}, "expected_rev": expectedRevSchema()}, []string{"stage_id", "configuration_id"}), Handler: a.toolStagePromote},
		{Name: "api_openapi_get", Description: "Render the OpenAPI document as it is served: for a stage (stage_id), a configuration (configuration_id) or the live API. Returns document, warnings, settings and the served url.", InputSchema: schemaObject(map[string]any{
			"project_id": map[string]any{"type": "string"}, "api_id": map[string]any{"type": "integer"}, "api_slug": map[string]any{"type": "string"},
			"stage_id": map[string]any{"type": "integer"}, "configuration_id": map[string]any{"type": "integer"},
		}, nil), Handler: a.toolOpenAPIGet},
		{Name: "api_stage_rollback", Description: "Roll a stage back to its previous configuration, or to configuration_id when given. Errors when the stage has no previous configuration.", InputSchema: schemaObject(map[string]any{"project_id": map[string]any{"type": "string"}, "stage_id": map[string]any{"type": "integer"}, "configuration_id": map[string]any{"type": "integer", "description": "Optional; defaults to the stage's previous_configuration_id."}, "expected_rev": expectedRevSchema()}, []string{"stage_id"}), Handler: a.toolStageRollback},
	}
}

func (a *App) toolAPICreate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	pid, err := projectFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	corsJSON, err := jsonTextArg(args, "cors", "{}")
	if err != nil {
		return nil, err
	}
	if _, err := parseEffectiveCORSPolicy(corsJSON, "{}"); err != nil {
		return nil, err
	}
	authJSON, err := normalizedAuthArg(args, "auth", "{}")
	if err != nil {
		return nil, err
	}
	openapiJSON, openapiDoc, setSettings, setDoc, err := openAPIArgs(args)
	if err != nil {
		return nil, err
	}
	if setSettings && parseOpenAPISettings(openapiJSON).Mode == openAPIModeDocument && openapiDoc == "" {
		return nil, errors.New("openapi mode document needs openapi_document")
	}
	api, err := dbCreateAPI(ctx.AppDB(), apiInput{
		ProjectID:   pid,
		Slug:        stringArg(args, "slug", ""),
		Name:        stringArg(args, "name", ""),
		Description: stringArg(args, "description", ""),
		Hostname:    stringArg(args, "hostname", ""),
		DNSMode:     stringArg(args, "dns_mode", "manual"),
		AllowHTTP:   boolArg(args, "allow_http", false),
		CORSJSON:    corsJSON,
		AuthJSON:    authJSON,
	})
	if err != nil {
		return nil, err
	}
	if setSettings || setDoc {
		if _, err := ctx.AppDB().Exec(`UPDATE apis SET openapi_json=?, openapi_document=? WHERE project_id=? AND id=?`, defaultJSON(openapiJSON), openapiDoc, pid, api.ID); err != nil {
			return nil, err
		}
	}
	a.configureExposure(ctx, api)
	api, _ = dbGetAPIByID(ctx.AppDB(), pid, api.ID)
	out := map[string]any{"api": api}
	attempted, syncErr := syncAPIBrowserOriginPolicy(ctx, api)
	recordBrowserOriginSync(out, attempted, syncErr)
	return out, nil
}

func (a *App) toolAPIGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	api, err := a.resolveAPI(ctx, args)
	return map[string]any{"api": api}, err
}

func (a *App) toolAPIList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := projectFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	rows, err := dbListAPIs(ctx.AppDB(), pid)
	if err != nil {
		return nil, err
	}
	return map[string]any{"apis": rows, "count": len(rows)}, nil
}

func (a *App) toolAPIUpdate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return nil, err
	}
	if _, ok := args["cors"]; ok {
		corsJSON, err := jsonTextArg(args, "cors", api.CORSJSON)
		if err != nil {
			return nil, err
		}
		if _, err := parseEffectiveCORSPolicy(corsJSON, "{}"); err != nil {
			return nil, err
		}
		// dbUpdateAPI accepts structured values. Preserve a caller-supplied JSON
		// string as an object rather than storing it as a quoted JSON string.
		args["cors"] = json.RawMessage(corsJSON)
	}
	candidate := *api
	if _, ok := args["auth"]; ok {
		raw, err := normalizedAuthArg(args, "auth", api.AuthJSON)
		if err != nil {
			return nil, err
		}
		args["auth"] = json.RawMessage(raw)
		candidate.AuthJSON = raw
	}
	if _, ok := args["cors"]; ok {
		raw, err := jsonTextArg(args, "cors", api.CORSJSON)
		if err != nil {
			return nil, err
		}
		candidate.CORSJSON = raw
	}
	if err := validateEffectivePolicies(ctx.AppDB(), &candidate, nil, 0); err != nil {
		return nil, err
	}
	openapiJSON, openapiDoc, setSettings, setDoc, err := openAPIArgs(args)
	if err != nil {
		return nil, err
	}
	if setSettings || setDoc {
		finalSettings, finalDoc := api.OpenAPIJSON, ""
		if setSettings {
			finalSettings = openapiJSON
		}
		if setDoc {
			finalDoc = openapiDoc
		} else if finalDoc, err = dbOpenAPIDocument(ctx.AppDB(), api.ProjectID, api.ID, 0); err != nil {
			return nil, err
		}
		if parseOpenAPISettings(finalSettings).Mode == openAPIModeDocument && strings.TrimSpace(finalDoc) == "" {
			return nil, errors.New("openapi mode document needs an openapi_document")
		}
	}
	updated, err := dbUpdateAPI(ctx.AppDB(), api.ProjectID, api.ID, args)
	if err != nil {
		return nil, err
	}
	if setSettings {
		if _, err := ctx.AppDB().Exec(`UPDATE apis SET openapi_json=? WHERE project_id=? AND id=?`, openapiJSON, api.ProjectID, api.ID); err != nil {
			return nil, err
		}
	}
	if setDoc {
		if _, err := ctx.AppDB().Exec(`UPDATE apis SET openapi_document=? WHERE project_id=? AND id=?`, openapiDoc, api.ProjectID, api.ID); err != nil {
			return nil, err
		}
	}
	a.streams.cancelMatching(api.ProjectID, api.ID, 0, 0)
	if api.Hostname != "" && (updated.Hostname != api.Hostname || updated.Status != "active") {
		if err := queueExposureCleanup(ctx, api); err != nil {
			return nil, err
		}
	}
	a.configureExposure(ctx, updated)
	updated, _ = dbGetAPIByID(ctx.AppDB(), api.ProjectID, api.ID)
	out := map[string]any{"api": updated}
	attempted, syncErr := syncAPIBrowserOriginPolicy(ctx, updated)
	recordBrowserOriginSync(out, attempted, syncErr)
	return out, nil
}

func (a *App) toolAPIDelete(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return nil, err
	}
	a.streams.cancelMatching(api.ProjectID, api.ID, 0, 0)
	flushRequestLogs(ctx.AppDB())
	ok, err := dbDeleteAPI(ctx.AppDB(), api.ProjectID, api.ID)
	if err != nil {
		return nil, err
	}
	attempted := true
	syncErr := deleteAPIBrowserPolicy(ctx, api.ID)
	out := map[string]any{"deleted": ok}
	recordBrowserOriginSync(out, attempted, syncErr)
	if cleanupErr := a.reconcileExposures(ctx); cleanupErr != nil {
		out["exposure_error"] = safeUpstreamError(cleanupErr)
	}
	if cleanupErr := a.reconcileStageExposures(ctx); cleanupErr != nil {
		out["stage_exposure_error"] = safeUpstreamError(cleanupErr)
	}
	return out, err
}

func (a *App) toolRouteAdd(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return nil, err
	}
	authJSON, err := normalizedAuthArg(args, "auth", "{}")
	if err != nil {
		return nil, err
	}
	corsJSON, err := jsonTextArg(args, "cors", "{}")
	if err != nil {
		return nil, err
	}
	eventsJSON, err := jsonTextArg(args, "events", "{}")
	if err != nil {
		return nil, err
	}
	wsJSON, err := webSocketArg(args)
	if err != nil {
		return nil, err
	}
	openapiJSON, err := routeOpenAPIArg(args)
	if err != nil {
		return nil, err
	}
	if _, err := parseEffectiveCORSPolicy(api.CORSJSON, corsJSON); err != nil {
		return nil, err
	}
	enabled := true
	if _, ok := args["enabled"]; ok {
		enabled = boolArg(args, "enabled", true)
	}
	method, err := normalizeMethod(stringArg(args, "method", ""))
	if err != nil {
		return nil, err
	}
	pattern, err := normalizePathPattern(stringArg(args, "path_pattern", ""))
	if err != nil {
		return nil, err
	}
	candidate := &APIRoute{Method: method, PathPattern: pattern, AuthJSON: authJSON, CORSJSON: corsJSON, Enabled: enabled, TargetKind: stringArg(args, "target_kind", "")}
	if err := validateEffectivePolicies(ctx.AppDB(), api, candidate, 0); err != nil {
		return nil, err
	}
	if err := routeStageVarRefs(stringArg(args, "target_ref", ""), stringArg(args, "target_path", ""), stringArg(args, "stage", ""), eventsJSON, map[string]struct{}{}); err != nil {
		return nil, err
	}
	if err := validateRouteTargetStage(candidate.TargetKind, strings.TrimSpace(stringArg(args, "stage", ""))); err != nil {
		return nil, err
	}
	if err := validateRouteTargetPath(sampleStageValue(stringArg(args, "target_path", ""))); err != nil {
		return nil, err
	}
	// A templated app target resolves per stage; it is checked at request time.
	if candidate.TargetKind == "app" && enabled && sampleStageValue(stringArg(args, "target_ref", "")) == stringArg(args, "target_ref", "") {
		if err := a.validateAppTarget(api.ProjectID, stringArg(args, "target_ref", "")); err != nil {
			return nil, err
		}
	}
	timeout, err := boundedIntArg(args, "timeout_ms", 30000, 1, 300000)
	if err != nil {
		return nil, err
	}
	priority, err := boundedIntArg(args, "priority", 100, -2147483648, 2147483647)
	if err != nil {
		return nil, err
	}
	route, action, err := dbUpsertRoute(ctx.AppDB(), routeInput{
		ProjectID:   api.ProjectID,
		APIID:       api.ID,
		Method:      stringArg(args, "method", ""),
		PathPattern: stringArg(args, "path_pattern", ""),
		TargetKind:  stringArg(args, "target_kind", ""),
		TargetRef:   stringArg(args, "target_ref", ""),
		TargetPath:  stringArg(args, "target_path", ""),
		TargetStage: stringArg(args, "stage", ""),
		EventsJSON:  eventsJSON,
		WebSocket:   wsJSON,
		AuthJSON:    authJSON,
		CORSJSON:    corsJSON,
		TimeoutMS:   timeout,
		Enabled:     enabled,
		Priority:    priority,
		PrioritySet: true,
		OpenAPIJSON: openapiJSON,
	})
	if err != nil {
		return nil, err
	}
	a.streams.cancelMatching(api.ProjectID, api.ID, route.ID, 0)
	out := map[string]any{"route": route, "action": action}
	attempted, syncErr := syncAPIBrowserOriginPolicy(ctx, api)
	recordBrowserOriginSync(out, attempted, syncErr)
	return out, nil
}

func (a *App) toolRouteList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return nil, err
	}
	rows, err := dbListRoutes(ctx.AppDB(), api.ProjectID, api.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"routes": rows, "count": len(rows)}, nil
}

func (a *App) toolRouteDelete(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	pid, err := projectFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	route, err := dbGetRouteByID(ctx.AppDB(), pid, int64(intArg(args, "id", 0)))
	if err != nil {
		return nil, err
	}
	if route == nil {
		return map[string]any{"deleted": false}, nil
	}
	api, err := dbGetAPIByID(ctx.AppDB(), pid, route.APIID)
	if err != nil {
		return nil, err
	}
	if api != nil {
		if err := validateEffectivePolicies(ctx.AppDB(), api, nil, route.ID); err != nil {
			return nil, err
		}
	}
	ok, err := dbDeleteRoute(ctx.AppDB(), pid, route.ID)
	if err == nil {
		a.streams.cancelMatching(pid, route.APIID, route.ID, 0)
	}
	out := map[string]any{"deleted": ok}
	if err == nil && api != nil {
		attempted, syncErr := syncAPIBrowserOriginPolicy(ctx, api)
		recordBrowserOriginSync(out, attempted, syncErr)
	}
	return out, err
}

func (a *App) toolKeyCreate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return nil, err
	}
	tmpl, err := templateArg(ctx.AppDB(), api.ProjectID, api.ID, args)
	if err != nil {
		return nil, err
	}
	in, err := normalizedCredentialInputFrom(api.ProjectID, api.ID, args, tmpl)
	if err != nil {
		return nil, err
	}
	if tmpl != nil && tmpl.TTLSeconds > 0 && in.ExpiresAt == "" {
		in.ExpiresAt = time.Now().Add(time.Duration(tmpl.TTLSeconds) * time.Second).UTC().Format(time.RFC3339)
	}
	key, plaintext, created, err := dbCreateAPIKey(ctx.AppDB(), in)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"key": key, "created": created}
	if created && tmpl != nil && tmpl.UsagePlanID != 0 {
		// The key exists and its secret is returned below either way; a plan
		// that disappeared since the template was saved is reported, not fatal.
		if err := dbAttachUsagePlan(ctx.AppDB(), api.ProjectID, key.ID, tmpl.UsagePlanID); err != nil {
			out["usage_plan_error"] = err.Error()
		} else {
			out["usage_plan_id"] = tmpl.UsagePlanID
		}
		a.forgetThrottle(key.ID)
	}
	if created {
		out["secret"] = plaintext
	}
	return out, nil
}

func (a *App) toolKeyGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := projectFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	key, err := dbGetAPIKey(ctx.AppDB(), pid, int64(intArg(args, "id", 0)))
	if err != nil {
		return nil, err
	}
	if key == nil {
		return nil, errors.New("api key not found")
	}
	return map[string]any{"key": key}, nil
}

func (a *App) toolKeyList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return nil, err
	}
	keys, err := dbListAPIKeys(ctx.AppDB(), api.ProjectID, api.ID)
	return map[string]any{"keys": keys, "count": len(keys)}, err
}

func (a *App) optionalAPIForKeyQuery(ctx *sdk.AppCtx, args map[string]any) (int64, error) {
	if intArg(args, "api_id", 0) == 0 && strings.TrimSpace(stringArg(args, "api_slug", "")) == "" {
		return 0, nil
	}
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return 0, err
	}
	return api.ID, nil
}

func validatedSubjectArgs(args map[string]any) (string, string, error) {
	subjectType := strings.TrimSpace(stringArg(args, "subject_type", ""))
	subjectID := strings.TrimSpace(stringArg(args, "subject_id", ""))
	if !subjectTypePattern.MatchString(subjectType) || !identityString(subjectID) {
		return "", "", errors.New("valid subject_type and subject_id are required")
	}
	return subjectType, subjectID, nil
}

func (a *App) toolKeyListBySubject(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := projectFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	subjectType, subjectID, err := validatedSubjectArgs(args)
	if err != nil {
		return nil, err
	}
	apiID, err := a.optionalAPIForKeyQuery(ctx, args)
	if err != nil {
		return nil, err
	}
	keys, err := dbListAPIKeysBySubject(ctx.AppDB(), pid, apiID, subjectType, subjectID)
	return map[string]any{"keys": keys, "count": len(keys)}, err
}

func (a *App) toolKeyRevoke(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	pid, err := projectFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	id := int64(intArg(args, "id", 0))
	ok, err := dbRevokeAPIKey(ctx.AppDB(), pid, id)
	if err == nil {
		a.streams.cancelMatching(pid, 0, 0, id)
		a.wsTickets.revokeKey(pid, id)
		a.forgetThrottle(id)
	}
	return map[string]any{"revoked": ok}, err
}

func (a *App) toolKeyRevokeBySubject(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	pid, err := projectFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	subjectType, subjectID, err := validatedSubjectArgs(args)
	if err != nil {
		return nil, err
	}
	apiID, err := a.optionalAPIForKeyQuery(ctx, args)
	if err != nil {
		return nil, err
	}
	ids, err := dbRevokeAPIKeysBySubject(ctx.AppDB(), pid, apiID, subjectType, subjectID)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		a.streams.cancelMatching(pid, 0, 0, id)
		a.wsTickets.revokeKey(pid, id)
		a.forgetThrottle(id)
	}
	return map[string]any{"revoked": len(ids), "key_ids": ids}, nil
}

func (a *App) toolLogs(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return nil, err
	}
	logs, err := dbListLogsBefore(ctx.AppDB(), api.ProjectID, api.ID, intArg(args, "limit", 100), int64(intArg(args, "before_id", 0)))
	out := map[string]any{"logs": logs, "count": len(logs)}
	if len(logs) > 0 {
		out["next_before_id"] = logs[len(logs)-1].ID
	}
	return out, err
}

func (a *App) toolConfigCreate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return nil, err
	}
	openapiJSON, openapiDoc, setSettings, setDoc, err := openAPIArgs(args)
	if err != nil {
		return nil, err
	}
	var override *configurationOpenAPI
	if setSettings || setDoc {
		override = &configurationOpenAPI{}
		if setSettings {
			override.SettingsJSON = &openapiJSON
		}
		if setDoc {
			override.Document = &openapiDoc
		}
	}
	c, err := dbCreateConfigurationWith(ctx.AppDB(), api.ProjectID, api.ID, 0, stringArg(args, "name", ""), override)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"configuration": c}
	if parseOpenAPISettings(c.OpenAPIJSON).enabled() {
		out["openapi_warnings"] = a.openAPIWarningsForConfiguration(ctx.AppDB(), api, c)
	}
	return out, nil
}

func (a *App) toolConfigClone(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return nil, err
	}
	c, err := dbCreateConfiguration(ctx.AppDB(), api.ProjectID, api.ID, int64(intArg(args, "configuration_id", 0)), stringArg(args, "name", ""))
	return map[string]any{"configuration": c}, err
}

func (a *App) toolConfigList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return nil, err
	}
	rows, err := dbListConfigurations(ctx.AppDB(), api.ProjectID, api.ID)
	return map[string]any{"configurations": rows, "count": len(rows)}, err
}

func (a *App) toolConfigDiff(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := projectFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	left, right := int64(intArg(args, "left_configuration_id", 0)), int64(intArg(args, "right_configuration_id", 0))
	lc, err := dbGetConfiguration(ctx.AppDB(), pid, left)
	if err != nil || lc == nil {
		if err == nil {
			err = errors.New("left configuration not found")
		}
		return nil, err
	}
	rc, err := dbGetConfiguration(ctx.AppDB(), pid, right)
	if err != nil || rc == nil {
		if err == nil {
			err = errors.New("right configuration not found")
		}
		return nil, err
	}
	if lc.APIID != rc.APIID {
		return nil, errors.New("configurations belong to different APIs")
	}
	diff, err := configurationDiff(ctx.AppDB(), pid, left, right)
	return map[string]any{"diff": diff}, err
}

func (a *App) toolStageCreate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return nil, err
	}
	configID := int64(intArg(args, "configuration_id", 0))
	var c *APIConfiguration
	if configID == 0 {
		c, err = dbCreateConfiguration(ctx.AppDB(), api.ProjectID, api.ID, 0, "")
		if err != nil {
			return nil, err
		}
		configID = c.ID
	}
	vars, _, err := normalizeStageVars(args["vars"])
	if err != nil {
		return nil, err
	}
	stage := APIStage{ProjectID: api.ProjectID, APIID: api.ID, Name: stringArg(args, "name", ""), ConfigurationID: configID, Hostname: stringArg(args, "hostname", ""), Status: stringArg(args, "status", "active"), Vars: vars}
	if _, ok := args["cors"]; ok {
		stage.CORSJSON, err = jsonTextArg(args, "cors", "")
		if err != nil {
			return nil, err
		}
	}
	if _, ok := args["auth"]; ok {
		stage.AuthJSON, err = normalizedAuthArg(args, "auth", "")
		if err != nil {
			return nil, err
		}
	}
	s, err := dbCreateStage(ctx.AppDB(), stage)
	if err == nil {
		a.configureStageExposure(ctx, s)
	}
	return map[string]any{"stage": s}, err
}

func (a *App) toolStageList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	api, err := a.resolveAPI(ctx, args)
	if err != nil || api == nil {
		return nil, err
	}
	rows, err := dbListStages(ctx.AppDB(), api.ProjectID, api.ID)
	return map[string]any{"stages": rows, "count": len(rows)}, err
}

func (a *App) toolStageGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := projectFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	s, err := dbGetStage(ctx.AppDB(), pid, int64(intArg(args, "stage_id", 0)))
	if err == nil && s == nil {
		err = errors.New("stage not found")
	}
	return map[string]any{"stage": s}, err
}

func (a *App) toolStageUpdate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	pid, err := projectFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	s, err := dbGetStage(ctx.AppDB(), pid, int64(intArg(args, "stage_id", 0)))
	if err != nil || s == nil {
		if err == nil {
			err = errors.New("stage not found")
		}
		return nil, err
	}
	updated, err := dbUpdateStage(ctx.AppDB(), s, args, int64(intArg(args, "expected_rev", 0)))
	if err == nil {
		a.configureStageExposure(ctx, updated)
	}
	return map[string]any{"stage": updated}, err
}

func (a *App) toolStagePromote(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	pid, err := projectFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	s, err := dbPromoteStage(ctx.AppDB(), pid, int64(intArg(args, "stage_id", 0)), int64(intArg(args, "configuration_id", 0)), int64(intArg(args, "expected_rev", 0)))
	return map[string]any{"stage": s}, err
}

func (a *App) toolStageRollback(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.mutationMu.Lock()
	defer a.mutationMu.Unlock()
	pid, err := projectFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	s, err := dbRollbackStage(ctx.AppDB(), pid, int64(intArg(args, "stage_id", 0)), int64(intArg(args, "configuration_id", 0)), int64(intArg(args, "expected_rev", 0)))
	return map[string]any{"stage": s}, err
}

func stageVarsSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"description":          "Stage variables (string values) substituted into {{stage.vars.<key>}} placeholders in route target_ref, target_path and events for requests served by this stage. Keys: letters, digits, _ or -, starting with a letter or _.",
		"additionalProperties": map[string]any{"type": "string"},
	}
}

func expectedRevSchema() map[string]any {
	return map[string]any{"type": "integer", "minimum": 1, "description": "Optional optimistic concurrency guard: the stage rev you last read. A mismatch fails with a conflict and changes nothing."}
}

func (a *App) resolveAPI(ctx *sdk.AppCtx, args map[string]any) (*API, error) {
	pid, err := projectFromArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if id := intArg(args, "id", 0); id != 0 {
		api, err := dbGetAPIByID(ctx.AppDB(), pid, int64(id))
		if err != nil || api != nil {
			return api, err
		}
		return nil, errors.New("api not found")
	}
	if id := intArg(args, "api_id", 0); id != 0 {
		api, err := dbGetAPIByID(ctx.AppDB(), pid, int64(id))
		if err != nil || api != nil {
			return api, err
		}
		return nil, errors.New("api not found")
	}
	slug := stringArg(args, "slug", "")
	if slug == "" {
		slug = stringArg(args, "api_slug", "")
	}
	if slug == "" {
		return nil, errors.New("id, api_id, slug, or api_slug required")
	}
	api, err := dbGetAPIBySlug(ctx.AppDB(), pid, slug)
	if err != nil || api != nil {
		return api, err
	}
	return nil, errors.New("api not found")
}

// keyLimitSchema describes the per-key limit fields (0.17.0).
func keyLimitSchema() map[string]any {
	strs := func(desc string) map[string]any {
		return map[string]any{"type": []any{"array", "null"}, "maxItems": maxKeyLimitEntries, "items": map[string]any{"type": "string"}, "description": desc}
	}
	return map[string]any{
		"allowed_routes":  strs("Optional. Entries \"METHOD /pattern\" or \"/pattern\" (same pattern syntax as routes: :param, terminal *), matched against the public request path. Others get 403 route_not_allowed."),
		"allowed_methods": strs("Optional. Methods the key may use. Others get 403 method_not_allowed."),
		"allowed_cidrs":   strs("Optional. IPv4/IPv6 addresses or CIDRs. Checked against the client address the platform signs for this app; forwarded headers are never trusted. Others, or requests without a signed address, get 403 ip_not_allowed."),
		"allowed_stages":  strs("Optional. Stage names the key may be used on; requests not served by one of them (including the stage-less API path) get 403 stage_not_allowed."),
		"read_only":       map[string]any{"type": []any{"boolean", "null"}, "description": "Allows GET, HEAD and OPTIONS only, even if the key's scopes include writes. Others get 403 method_not_allowed."},
	}
}

// openAPIArgs reads the optional openapi settings and document arguments.
func openAPIArgs(args map[string]any) (settings, document string, setSettings, setDocument bool, err error) {
	if v, ok := args["openapi"]; ok {
		if settings, err = normalizeOpenAPISettings(v); err != nil {
			return
		}
		setSettings = true
	}
	if v, ok := args["openapi_document"]; ok {
		if document, err = normalizeOpenAPIDocument(v); err != nil {
			return
		}
		setDocument = true
	}
	return
}

func openAPISettingsSchema() map[string]any {
	return map[string]any{"type": []any{"object", "null"}, "description": "OpenAPI per API (0.17.0): {mode: off|generated|document, visibility: public|authenticated, path (default /openapi.json), base_path (e.g. /v1, appended to the server URL), title, description, version}. generated builds paths from routes and their summary/tags/request_schema/response_schema; document serves openapi_document. Either way the gateway fills servers, security schemes and, where an operation has none, its route's security and x-required-scopes.",
		"properties": map[string]any{
			"mode": map[string]any{"type": "string", "enum": []any{"off", "generated", "document"}}, "visibility": map[string]any{"type": "string", "enum": []any{"public", "authenticated"}},
			"path": map[string]any{"type": "string"}, "base_path": map[string]any{"type": "string"}, "title": map[string]any{"type": "string"}, "description": map[string]any{"type": "string"}, "version": map[string]any{"type": "string"},
		}}
}

func openAPIDocumentSchema() map[string]any {
	return map[string]any{"description": "An OpenAPI 3.1 document (object or JSON string, at most 2 MiB) for mode document. Paths are relative to base_path. Empty or null removes it.",
		"oneOf": []any{map[string]any{"type": "object"}, map[string]any{"type": "string"}, map[string]any{"type": "null"}}}
}

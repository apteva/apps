package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/gorilla/websocket"
)

func (a *App) handleAPIs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		pid, err := a.projectFromRequest(r)
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		rows, err := dbListAPIs(a.ctx.AppDB(), pid)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		httpJSON(w, map[string]any{"apis": rows, "count": len(rows)})
	case http.MethodPost:
		var body map[string]any
		if err := decodeManagementBody(w, r, &body); err != nil {
			httpErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		ctx, err := a.managementContext(r, body)
		if err != nil {
			httpErr(w, http.StatusForbidden, err.Error())
			return
		}
		res, err := a.toolAPICreate(ctx, body)
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		httpJSON(w, res)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "GET or POST")
	}
}

func (a *App) handleAPIItem(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/apis/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		httpErr(w, http.StatusBadRequest, "api id or slug required")
		return
	}
	args := map[string]any{"project_id": r.URL.Query().Get("project_id")}
	if id, err := strconv.Atoi(parts[0]); err == nil {
		args["id"] = id
	} else {
		args["slug"] = parts[0]
	}
	ctx, err := a.managementContext(r, args)
	if err != nil {
		httpErr(w, http.StatusForbidden, err.Error())
		return
	}
	api, err := a.resolveAPI(ctx, args)
	if err != nil {
		httpErr(w, http.StatusNotFound, err.Error())
		return
	}
	if len(parts) > 1 {
		switch parts[1] {
		case "routes":
			a.handleAPIRoutes(w, r, api)
		case "keys":
			a.handleAPIKeys(w, r, api)
		case "logs":
			if r.Method != http.MethodGet {
				httpErr(w, http.StatusMethodNotAllowed, "GET")
				return
			}
			logs, err := dbListLogsBefore(a.ctx.AppDB(), api.ProjectID, api.ID, atoiDefault(r.URL.Query().Get("limit"), 100), int64(atoiDefault(r.URL.Query().Get("before_id"), 0)))
			if err != nil {
				httpErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			httpJSON(w, map[string]any{"logs": logs, "count": len(logs)})
		default:
			httpErr(w, http.StatusNotFound, "not found")
		}
		return
	}
	switch r.Method {
	case http.MethodGet:
		httpJSON(w, map[string]any{"api": api})
	case http.MethodPatch, http.MethodPut:
		var patch map[string]any
		if err := decodeManagementBody(w, r, &patch); err != nil {
			httpErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		patch["project_id"] = api.ProjectID
		patch["id"] = api.ID
		res, err := a.toolAPIUpdate(a.ctx.WithProject(api.ProjectID), patch)
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		httpJSON(w, res)
	case http.MethodDelete:
		res, err := a.toolAPIDelete(a.ctx.WithProject(api.ProjectID), map[string]any{"project_id": api.ProjectID, "id": api.ID})
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		httpJSON(w, res)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "GET, PATCH, PUT, or DELETE")
	}
}

func (a *App) handleAPIRoutes(w http.ResponseWriter, r *http.Request, api *API) {
	switch r.Method {
	case http.MethodGet:
		rows, err := dbListRoutes(a.ctx.AppDB(), api.ProjectID, api.ID)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		httpJSON(w, map[string]any{"routes": rows, "count": len(rows)})
	case http.MethodPost:
		var body map[string]any
		if err := decodeManagementBody(w, r, &body); err != nil {
			httpErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		body["project_id"] = api.ProjectID
		body["api_id"] = api.ID
		res, err := a.toolRouteAdd(a.ctx.WithProject(api.ProjectID), body)
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		httpJSON(w, res)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "GET or POST")
	}
}

func (a *App) handleAPIKeys(w http.ResponseWriter, r *http.Request, api *API) {
	switch r.Method {
	case http.MethodGet:
		keys, err := dbListAPIKeys(a.ctx.AppDB(), api.ProjectID, api.ID)
		if err != nil {
			httpErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		httpJSON(w, map[string]any{"keys": keys, "count": len(keys)})
	case http.MethodPost:
		var body map[string]any
		if err := decodeManagementBody(w, r, &body); err != nil {
			httpErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		body["api_id"] = api.ID
		result, err := a.toolKeyCreate(a.ctx.WithProject(api.ProjectID), body)
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		httpJSON(w, result)
	default:
		httpErr(w, http.StatusMethodNotAllowed, "GET or POST")
	}
}

func (a *App) handleToolsCall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var body struct {
		Tool string         `json:"tool"`
		Args map[string]any `json:"args"`
	}
	if err := decodeManagementBody(w, r, &body); err != nil {
		httpErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if body.Tool == "" {
		httpErr(w, http.StatusBadRequest, "tool required")
		return
	}
	if body.Args == nil {
		body.Args = map[string]any{}
	}
	ctx, err := a.managementContext(r, body.Args)
	if err != nil {
		httpErr(w, http.StatusForbidden, err.Error())
		return
	}

	var handler sdk.ToolHandler
	for _, t := range a.MCPTools() {
		if t.Name == body.Tool {
			handler = t.Handler
			break
		}
	}
	if handler == nil {
		httpErr(w, http.StatusNotFound, "unknown tool: "+body.Tool)
		return
	}
	out, err := handler(ctx, body.Args)
	if err != nil {
		httpErr(w, http.StatusBadGateway, err.Error())
		return
	}
	httpJSON(w, out)
}

func (a *App) handleGateway(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rawW := w
	releaseSlot := func() {}
	if a.requestSlots != nil {
		select {
		case a.requestSlots <- struct{}{}:
			var once sync.Once
			releaseSlot = func() { once.Do(func() { <-a.requestSlots }) }
			defer releaseSlot()
		default:
			httpErr(w, 429, "gateway concurrency limit reached")
			return
		}
	}
	if r.ContentLength > maxRequestBytes {
		httpErr(w, 413, "request body too large")
		return
	}
	w, finishBody := boundGatewayBody(w, r, bodyTimeout)
	defer finishBody()
	pid, err := a.projectFromRequest(r)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	host := hostOnly(r.Host)
	gwPath := strings.TrimPrefix(r.URL.EscapedPath(), "/gw")
	if gwPath == "" {
		gwPath = "/"
	}
	api, publicPath, err := a.resolvePublicAPI(r, pid, host, gwPath)
	if err != nil {
		httpErr(w, http.StatusNotFound, err.Error())
		return
	}
	logRow := RequestLog{ProjectID: pid, APIID: api.ID, StageID: api.StageID, ConfigurationID: api.ConfigurationID, Hostname: host, Method: r.Method, Path: publicPath, StatusCode: 500, RequestID: newRequestID()}
	w.Header().Set("X-Request-ID", logRow.RequestID)
	r = r.Clone(context.WithValue(context.WithValue(r.Context(), gatewayRequestIDKey{}, logRow.RequestID), gatewayPathKey{}, publicPath))
	r.Header.Set("X-Request-ID", logRow.RequestID)
	defer func() {
		logRow.DurationMS = time.Since(start).Milliseconds()
		logRow.Error = redactErrorText(logRow.Error)
		enqueueRequestLog(a.ctx.AppDB(), logRow)
	}()
	if api.Status != "active" {
		logRow.StatusCode = http.StatusServiceUnavailable
		httpErr(w, http.StatusServiceUnavailable, "api disabled")
		return
	}
	requestMethod := r.Method
	preflight := r.Method == http.MethodOptions && strings.TrimSpace(r.Header.Get("Origin")) != "" &&
		strings.TrimSpace(r.Header.Get("Access-Control-Request-Method")) != ""
	// The OpenAPI path is answered by the gateway itself when the API (or the
	// stage's configuration) turned it on; otherwise it is routed as before.
	if spec := parseOpenAPISettings(api.OpenAPIJSON); spec.enabled() && publicPath == spec.Path {
		a.serveOpenAPI(w, r, api, spec, preflight, &logRow, start)
		return
	}
	if preflight {
		requestMethod = strings.ToUpper(strings.TrimSpace(r.Header.Get("Access-Control-Request-Method")))
	}
	var route *APIRoute
	var params map[string]string
	if api.ConfigurationID != 0 {
		route, params, err = dbMatchConfigurationRoute(a.ctx.AppReadDB(), pid, api.ID, api.ConfigurationID, requestMethod, publicPath)
	} else {
		route, params, err = dbMatchRoute(a.ctx.AppReadDB(), pid, api.ID, requestMethod, publicPath)
	}
	if err != nil {
		logRow.Error = safeUpstreamError(err)
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if route == nil {
		logRow.StatusCode = http.StatusNotFound
		httpErr(w, http.StatusNotFound, "route not found")
		return
	}
	logRow.RouteID = route.ID
	logRow.TargetKind = route.TargetKind
	logRow.TargetRef = route.TargetRef
	wsCfg, wsErr := parseWebSocketConfig(route.WebSocketJSON)
	if wsErr != nil {
		logRow.StatusCode = http.StatusBadGateway
		logRow.Error = safeUpstreamError(wsErr)
		httpErr(w, http.StatusBadGateway, "invalid websocket configuration")
		return
	}
	wsMode := false
	var ticket *wsTicket
	var ticketValues []string
	if !preflight && websocket.IsWebSocketUpgrade(r) {
		if !wsCfg.Enabled {
			logRow.StatusCode = http.StatusBadRequest
			logRow.Error = "websocket not enabled on route"
			httpErr(w, http.StatusBadRequest, "this route does not accept WebSocket connections")
			return
		}
		wsMode = true
		query, qErr := url.ParseQuery(r.URL.RawQuery)
		if qErr != nil {
			logRow.StatusCode = http.StatusBadRequest
			httpErr(w, http.StatusBadRequest, "invalid request query")
			return
		}
		if _, ok := query["api_key"]; ok {
			logRow.StatusCode = http.StatusBadRequest
			logRow.Error = "api key in websocket url"
			httpErr(w, http.StatusBadRequest, "API keys are not accepted in WebSocket URLs; send X-API-Key or connect with a ticket")
			return
		}
		ticketValues = query["ticket"]
	}
	corsWriter, handled, err := prepareGatewayCORS(w, r, api, route, requestMethod, preflight)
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
	// A ticket is spent only once the request passed the origin check, so a
	// request from a disallowed origin cannot burn it.
	if wsMode && len(ticketValues) > 0 {
		t, ok := a.wsTickets.consume(strings.TrimSpace(ticketValues[0]), pid, api.ID, time.Now())
		if !ok || len(ticketValues) > 1 {
			logRow.StatusCode = http.StatusUnauthorized
			logRow.AuthKind = "api_key"
			logRow.Error = "invalid or expired websocket ticket"
			httpErr(w, http.StatusUnauthorized, "invalid or expired websocket ticket")
			return
		}
		ticket = &t
	}
	if route.TargetKind != "app_events" && !wsMode {
		ctx, cancel := context.WithTimeoutCause(r.Context(), time.Duration(route.TimeoutMS)*time.Millisecond, errGatewayDeadline)
		defer cancel()
		r = r.WithContext(ctx)
	}
	authorize := a.authorizeRequest
	if wsMode {
		authorize = func(r *http.Request, api *API, route *APIRoute) (authContext, error) {
			return a.authorizeWebSocket(r, api, route, ticket)
		}
	}
	authCtx, err := authorize(r, api, route)
	logRow.AuthKind = authCtx.Kind
	logRow.Subject = authCtx.Subject
	if err != nil {
		a.writeAuthorizationError(w, r, err, &logRow, start)
		return
	}
	if authCtx.KeyID != 0 {
		allowed, retryAfter, throttleErr := a.allowAPIKeyRequest(api.ProjectID, api.ID, authCtx.KeyID)
		if throttleErr != nil {
			a.writeAuthorizationError(w, r, authFailure(503, "request throttling unavailable", throttleErr), &logRow, start)
			return
		}
		if !allowed {
			a.writeAuthorizationError(w, r, throttleFailure(retryAfter), &logRow, start)
			return
		}
	}
	w.Header().Set("X-Request-ID", logRow.RequestID)
	if route.TargetKind == "app_events" || wsMode {
		// Share the mutation lock with revocation so a stream cannot register
		// after the mutation canceled its older credentials/configuration.
		a.mutationMu.Lock()
		var freshAPI *API
		var loadErr, routeErr error
		if api.StageID != 0 {
			freshAPI, loadErr = dbGetPublicStageAPI(a.ctx.AppReadDB(), pid, host)
		} else {
			freshAPI, loadErr = dbGetPublicAPI(a.ctx.AppReadDB(), pid, "id", api.ID)
		}
		var freshRoute *APIRoute
		if api.ConfigurationID != 0 {
			freshRoute, routeErr = dbGetConfigurationRouteByID(a.ctx.AppReadDB(), pid, route.ID)
		} else {
			freshRoute, routeErr = dbGetRouteByID(a.ctx.AppReadDB(), pid, route.ID)
		}
		if loadErr != nil || routeErr != nil || freshAPI == nil || freshRoute == nil || freshAPI.Status != "active" || !freshRoute.Enabled || *freshAPI != *api || *freshRoute != *route {
			a.mutationMu.Unlock()
			httpErr(w, 503, "stream route unavailable")
			logRow.StatusCode = 503
			return
		}
		verified, authErr := authorize(r, freshAPI, freshRoute)
		if authErr != nil {
			a.mutationMu.Unlock()
			a.writeAuthorizationError(w, r, authErr, &logRow, start)
			return
		}
		kind, perKey := streamKindSSE, 0
		if wsMode {
			kind, perKey = streamKindWebSocket, wsCfg.MaxConnectionsPerKey
		}
		streamCtx, done, registerErr := a.streams.registerKind(r.Context(), kind, pid, api.ID, route.ID, verified.KeyID, verified.ExpiresAt, perKey)
		a.mutationMu.Unlock()
		if registerErr != nil {
			logRow.Error = registerErr.Error()
			httpErr(w, 429, registerErr.Error())
			logRow.StatusCode = 429
			return
		}
		defer done()
		r = r.WithContext(streamCtx)
		api = freshAPI
		route = freshRoute
		authCtx = verified
	}
	// Stage-served requests resolve {{stage.*}} placeholders in route targets.
	// A missing or invalid variable fails closed with stage_config_error.
	var status int
	if resolved, resolveErr := resolveStageRoute(api, route); resolveErr != nil {
		status, err = writeGatewayFailure(w, r.Context(), resolveErr)
	} else {
		route = resolved
		logRow.TargetRef = route.TargetRef
		logRow.TargetStage = route.TargetStage
		if wsMode {
			status, err = a.serveWebSocket(rawW, r, route, publicPath, authCtx, wsCfg, &logRow, releaseSlot)
		} else {
			status, err = a.dispatchRoute(w, r, api, route, publicPath, params, authCtx)
		}
	}
	logRow.StatusCode = status
	if err != nil {
		logRow.Error = safeUpstreamError(err)
		var failure *gatewayFailure
		if errors.As(err, &failure) {
			logRow.Error = "[" + failure.code + "] " + failure.message
			a.ctx.Logger().Warn("gateway upstream failed", "request_id", logRow.RequestID, "error_code", failure.code, "status", status, "elapsed_ms", time.Since(start).Milliseconds())
		}
		var transfer *responseTransferError
		if errors.As(err, &transfer) || status == 499 {
			panic(http.ErrAbortHandler)
		}
	}
}

func (a *App) resolvePublicAPI(r *http.Request, pid, host, path string) (*API, string, error) {
	if host != "" {
		if api, err := dbGetPublicStageAPI(a.ctx.AppReadDB(), pid, host); err != nil {
			return nil, "", err
		} else if api != nil {
			return api, path, nil
		}
		if api, err := dbGetPublicAPI(a.ctx.AppReadDB(), pid, "hostname", host); err != nil {
			return nil, "", err
		} else if api != nil {
			return api, path, nil
		}
	}
	parts := splitPath(path)
	if len(parts) == 0 {
		return nil, "", errors.New("api slug required")
	}
	api, err := dbGetPublicAPI(a.ctx.AppReadDB(), pid, "slug", parts[0])
	if err != nil || api == nil {
		return nil, "", errors.New("api not found")
	}
	rest := "/" + strings.Join(parts[1:], "/")
	if len(parts) == 1 {
		rest = "/"
	}
	return api, rest, nil
}

// gatewayPathKey carries the public request path (after the API slug or
// stage hostname) to the authorizers, for path-based key limits.
type gatewayPathKey struct{}

func gatewayPath(r *http.Request) string {
	if p, ok := r.Context().Value(gatewayPathKey{}).(string); ok {
		return p
	}
	return r.URL.Path
}

type authContext struct {
	Kind      string     `json:"kind"`
	Principal *Principal `json:"-"`
	Subject   string     `json:"subject"`
	KeyID     int64      `json:"-"`
	ExpiresAt time.Time  `json:"-"`
}

func (a *App) authorizeRequest(r *http.Request, api *API, route *APIRoute) (authContext, error) {
	policy, err := effectiveAuthPolicy(api.AuthJSON, route.AuthJSON)
	kind := policy.Kind
	if err != nil {
		return authContext{}, authFailure(500, "invalid authentication configuration", err)
	}
	if route.TargetKind == "app_events" && (kind == "" || kind == "public") {
		return authContext{Kind: "public"}, authFailure(401, "app_events routes require authentication", nil)
	}
	policy, r, err = selectAuthMethod(r, policy)
	if err != nil {
		return authContext{Kind: kind}, err
	}
	kind = policy.Kind
	switch kind {
	case "", "public":
		return authContext{Kind: "public"}, nil
	case "api_key":
		// Prefer explicit public API-key carriers over Authorization. The
		// platform app proxy authenticates itself to this sidecar by replacing
		// Authorization with the app-install token. Native EventSource cannot
		// set a header, so its ?api_key= must survive that internal hop.
		key := strings.TrimSpace(r.Header.Get("X-API-Key"))
		if queryKey := strings.TrimSpace(r.URL.Query().Get("api_key")); queryKey != "" {
			key = queryKey
		}
		if key == "" {
			key = bearerToken(r.Header.Get("Authorization"))
		}
		credential, ok, err := validateAPIKey(a.ctx.AppDB(), api.ProjectID, api.ID, key)
		if err != nil {
			return authContext{Kind: "api_key"}, authFailure(503, "authentication service unavailable", err)
		}
		if !ok {
			return authContext{Kind: "api_key"}, authFailure(401, "invalid api key", nil)
		}
		if err := checkKeyLimits(r, api, credential.Limits, r.Method, gatewayPath(r), true); err != nil {
			return authContext{Kind: "api_key", Subject: "api_key:" + strconv.FormatInt(credential.ID, 10), KeyID: credential.ID}, err
		}
		if !keyHasRequiredScopes(credential.Scopes, policy.RequiredScopes) {
			return authContext{Kind: "api_key", Subject: "api_key", KeyID: credential.ID}, authFailure(403, "api key lacks a required scope", nil)
		}
		principal, expiry := principalForAPIKey(credential)
		return authContext{Kind: "api_key", Subject: principal.Subject, KeyID: credential.ID, Principal: principal, ExpiresAt: expiry}, nil
	case "auth_jwt", "authorizer":
		principal, expiry, err := a.authenticatePrincipal(r, api.ProjectID, policy)
		result := authContext{Kind: kind, Principal: principal, ExpiresAt: expiry}
		if principal != nil {
			result.Subject = principal.Subject
		}
		return result, err
	default:
		return authContext{Kind: kind}, errors.New("unknown auth policy")
	}
}

func (a *App) verifyAuthJWT(r *http.Request, projectID string) (string, error) {
	principal, _, err := a.authenticatePrincipal(r, projectID, authorizerPolicy{Kind: "auth_jwt", Provider: "auth"})
	if err != nil {
		return "", err
	}
	return principal.Subject, nil
}

func (a *App) dispatchRoute(w http.ResponseWriter, r *http.Request, api *API, route *APIRoute, publicPath string, params map[string]string, auth authContext) (int, error) {
	if route.TargetKind == "app_events" {
		return a.dispatchAppEvents(w, r, api, route)
	}
	ctx, cancel := context.WithTimeoutCause(r.Context(), time.Duration(route.TimeoutMS)*time.Millisecond, errGatewayDeadline)
	defer cancel()
	switch route.TargetKind {
	case "function":
		return a.dispatchFunction(w, r.WithContext(ctx), api, route, publicPath, params, auth)
	case "http":
		return a.dispatchHTTP(w, r.WithContext(ctx), route, publicPath)
	case "app":
		return a.dispatchApp(w, r.WithContext(ctx), route, publicPath)
	case "ws_ticket":
		return a.dispatchWSTicket(w, api, auth)
	default:
		httpErr(w, http.StatusBadGateway, "unsupported target kind")
		return http.StatusBadGateway, errors.New("unsupported target kind")
	}
}

func (a *App) dispatchFunction(w http.ResponseWriter, r *http.Request, api *API, route *APIRoute, publicPath string, params map[string]string, auth authContext) (int, error) {
	raw, readErr := readBounded(r.Body, maxFunctionBytes)
	if readErr != nil {
		code := http.StatusBadRequest
		var sizeErr *http.MaxBytesError
		if errors.As(readErr, &sizeErr) {
			code = http.StatusRequestEntityTooLarge
		}
		httpErr(w, code, "invalid or oversized function request")
		return code, readErr
	}
	event := map[string]any{
		"method":      r.Method,
		"path":        publicPath,
		"headers":     publicHeaders(r.Header),
		"query":       queryMap(sanitizedQuery(r.URL.Query())),
		"params":      params,
		"raw_body":    string(raw),
		"body":        nil,
		"auth":        auth,
		"principal":   auth.Principal,
		"received_at": time.Now().UTC().Format(time.RFC3339),
		"request_id":  gatewayRequestID(r.Context()),
	}
	if deadline, ok := r.Context().Deadline(); ok {
		event["deadline"] = deadline.UTC().Format(time.RFC3339Nano)
	}
	if len(raw) > 0 {
		var body any
		if err := json.Unmarshal(raw, &body); err == nil {
			event["body"] = body
		} else {
			event["body"] = string(raw)
		}
	}
	if auth.Principal != nil || (auth.Kind != "" && auth.Kind != "public") {
		return a.dispatchAuthenticatedFunction(w, r, api, route, event, auth)
	}
	eventJSON, err := json.Marshal(event)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return http.StatusInternalServerError, err
	}
	base := strings.TrimRight(os.Getenv("APTEVA_GATEWAY_URL"), "/")
	token := outboundAppToken()
	if base == "" || token == "" {
		err := errors.New("APTEVA_GATEWAY_URL/APTEVA_OUTBOUND_TOKEN required for function targets")
		httpErr(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	query := url.Values{"project_id": []string{api.ProjectID}}
	if route.TargetStage != "" {
		query.Set("stage", route.TargetStage)
	}
	target := base + "/api/apps/callback/apps/functions/proxy/fn/" + url.PathEscape(route.TargetRef) + "?" + query.Encode()
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, target, bytes.NewReader(eventJSON))
	if err != nil {
		httpErr(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Request-ID", gatewayRequestID(r.Context()))
	if accept := r.Header.Get("Accept"); accept != "" {
		req.Header.Set("Accept", accept)
	}

	resp, err := a.performRequest(req)
	if err != nil {
		return writeGatewayFailure(w, r.Context(), err)
	}
	defer resp.Body.Close()

	if functionResponseIsStreaming(resp) {
		copyUpstreamResponseHeaders(w.Header(), resp.Header)
		w.WriteHeader(resp.StatusCode)
		if err := flushResponse(w); err != nil {
			return resp.StatusCode, err
		}
		if err := copyResponseStream(w, resp.Body); err != nil {
			return resp.StatusCode, &responseTransferError{classifyGatewayFailure(r.Context(), err)}
		}
		return resp.StatusCode, nil
	}

	responseBody, readErr := readBounded(resp.Body, maxFunctionResponseBytes)
	if readErr != nil {
		return writeGatewayFailure(w, r.Context(), readErr)
	}
	if failure := functionDeadlineFailure(resp.StatusCode, responseBody); failure != nil {
		return writeGatewayFailure(w, r.Context(), failure)
	}
	if len(responseBody) == 0 {
		copyUpstreamResponseHeaders(w.Header(), resp.Header)
		w.WriteHeader(resp.StatusCode)
		return resp.StatusCode, nil
	}
	rawResp := json.RawMessage(responseBody)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && json.Valid(rawResp) {
		capture := &statusCapture{ResponseWriter: w}
		if writeStructuredResponse(capture, rawResp) {
			return capture.status, nil
		}
	}
	copyUpstreamResponseHeaders(w.Header(), resp.Header)
	if json.Valid(rawResp) {
		w.Header().Set("Content-Type", "application/json")
	} else if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	w.WriteHeader(resp.StatusCode)
	_, writeErr := w.Write(responseBody)
	return resp.StatusCode, writeErr
}

func outboundAppToken() string {
	if token := strings.TrimSpace(os.Getenv("APTEVA_OUTBOUND_TOKEN")); token != "" {
		return token
	}
	return strings.TrimSpace(os.Getenv("APTEVA_APP_TOKEN"))
}

func functionResponseIsStreaming(resp *http.Response) bool {
	if strings.EqualFold(strings.TrimSpace(resp.Header.Get("X-Apteva-Function-Stream")), "true") {
		return true
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return strings.EqualFold(mediaType, "text/event-stream")
}

func functionUpstreamError(body []byte) string {
	var payload struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &payload) == nil && strings.TrimSpace(payload.Error) != "" {
		return payload.Error
	}
	if msg := strings.TrimSpace(string(body)); msg != "" {
		return msg
	}
	return "function invocation failed"
}

func copyUpstreamResponseHeaders(dst, src http.Header) {
	src = src.Clone()
	stripHopHeaders(src)
	for key, values := range src {
		if !proxyResponseHeaderAllowed(key) {
			continue
		}
		dst.Del(key)
		for _, value := range values {
			dst.Add(key, value)
		}
	}
}

func proxyResponseHeaderAllowed(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "", "connection", "proxy-connection", "keep-alive", "proxy-authenticate",
		"proxy-authorization", "te", "trailer", "transfer-encoding", "upgrade",
		"content-length", "x-request-id":
		return false
	default:
		return true
	}
}

func flushResponse(w http.ResponseWriter) error {
	err := http.NewResponseController(w).Flush()
	if errors.Is(err, http.ErrNotSupported) {
		return nil
	}
	return err
}

var responseBuffers = sync.Pool{New: func() any { return new([32 * 1024]byte) }}

func copyResponseStream(w http.ResponseWriter, src io.Reader) error {
	defer http.NewResponseController(w).SetWriteDeadline(time.Time{})
	buffer := responseBuffers.Get().(*[32 * 1024]byte)
	defer responseBuffers.Put(buffer)
	buf := buffer[:]
	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Second))
			if _, err := w.Write(buf[:n]); err != nil {
				return err
			}
			if err := flushResponse(w); err != nil {
				return err
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

func (a *App) dispatchHTTP(w http.ResponseWriter, r *http.Request, route *APIRoute, publicPath string) (int, error) {
	target, err := joinTarget(route.TargetRef, route.TargetPath, publicPath, r.URL.RawQuery)
	if err != nil {
		httpErr(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	return a.proxyRequest(w, r, target)
}

func (a *App) dispatchApp(w http.ResponseWriter, r *http.Request, route *APIRoute, publicPath string) (int, error) {
	base := strings.TrimRight(os.Getenv("APTEVA_GATEWAY_URL"), "/")
	token := outboundAppToken()
	if base == "" || token == "" {
		httpErr(w, 502, "gateway configuration missing")
		return 502, errors.New("gateway configuration missing")
	}
	targetPath := route.TargetPath
	if targetPath == "" {
		targetPath = publicPath
	}
	q := sanitizedQuery(r.URL.Query())
	q.Set("project_id", route.ProjectID)
	u, err := joinTarget(base+"/api/apps/callback/apps/"+url.PathEscape(route.TargetRef)+"/proxy", targetPath, publicPath, q.Encode())
	if err != nil {
		httpErr(w, 502, "invalid app target")
		return 502, err
	}
	req, err := cloneProxyRequest(r, u)
	if err != nil {
		httpErr(w, 502, "invalid app request")
		return 502, err
	}
	// joinTarget removes public routing metadata. Set the resolved project after sanitation.
	values := req.URL.Query()
	values.Set("project_id", route.ProjectID)
	req.URL.RawQuery = values.Encode()
	req.Header.Set("Authorization", "Bearer "+token)
	return a.doProxy(w, req)
}

func (a *App) proxyRequest(w http.ResponseWriter, r *http.Request, target string) (int, error) {
	req, err := cloneProxyRequest(r, target)
	if err != nil {
		httpErr(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	return a.doProxy(w, req)
}

func (a *App) performRequest(req *http.Request) (*http.Response, error) {
	client := *a.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client.Do(req)
}
func (a *App) doProxy(w http.ResponseWriter, req *http.Request) (int, error) {
	resp, err := a.performRequest(req)
	if err != nil {
		return writeGatewayFailure(w, req.Context(), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusGatewayTimeout || resp.StatusCode == http.StatusRequestTimeout {
		body, readErr := readBounded(resp.Body, maxFunctionResponseBytes)
		if readErr != nil {
			return writeGatewayFailure(w, req.Context(), readErr)
		}
		failure := functionDeadlineFailure(resp.StatusCode, body)
		if failure == nil {
			failure = &gatewayFailure{"upstream_timeout", "Upstream timed out", 504, nil}
		}
		return writeGatewayFailure(w, req.Context(), failure)
	}
	if resp.StatusCode == 101 {
		httpErr(w, 502, "protocol upgrades are not supported")
		return 502, errors.New("unsupported upstream upgrade")
	}
	copyUpstreamResponseHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	// Known-size ordinary responses send headers with the first body chunk.
	// Streams still expose headers immediately, before an event arrives.
	if resp.ContentLength < 0 || functionResponseIsStreaming(resp) {
		if err := flushResponse(w); err != nil {
			return resp.StatusCode, &responseTransferError{classifyGatewayFailure(req.Context(), err)}
		}
	}
	err = copyResponseStream(w, resp.Body)
	if err != nil {
		return resp.StatusCode, &responseTransferError{classifyGatewayFailure(req.Context(), err)}
	}
	return resp.StatusCode, nil
}
func cloneProxyRequest(r *http.Request, target string) (*http.Request, error) {
	if r.Header.Get("Upgrade") != "" {
		return nil, errors.New("protocol upgrades are not supported")
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target, r.Body)
	if err != nil {
		return nil, err
	}
	req.ContentLength = r.ContentLength
	req.Header = sanitizedHeaders(r.Header)
	return req, nil
}

func copyHeaders(dst, src http.Header) {
	for k, vals := range src {
		dst.Del(k)
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func joinTarget(base, targetPath, publicPath, rawQuery string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	if u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil {
		return "", errors.New("invalid upstream URL")
	}
	p := targetPath
	if p == "" {
		p = publicPath
	}
	escaped := strings.TrimRight(u.EscapedPath(), "/") + "/" + strings.TrimLeft(p, "/")
	decoded, err := url.PathUnescape(escaped)
	if err != nil {
		return "", err
	}
	u.Path = decoded
	u.RawPath = escaped
	supplied, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", err
	}
	q := sanitizedQuery(u.Query())
	for k, v := range sanitizedQuery(supplied) {
		q[k] = v
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func effectiveJSON(apiJSON, routeJSON string) map[string]any {
	base := parseJSONObj(apiJSON)
	route := parseJSONObj(routeJSON)
	if len(route) == 0 {
		return base
	}
	for k, v := range route {
		base[k] = v
	}
	if _, ok := route["origins"]; ok {
		delete(base, "allow_origin")
	}
	if _, ok := route["allow_origin"]; ok {
		delete(base, "origins")
	}
	if _, ok := route["credentials"]; ok {
		delete(base, "allow_credentials")
	}
	return base
}

func parseJSONObj(s string) map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal([]byte(defaultJSON(s)), &out)
	if out == nil {
		out = map[string]any{}
	}
	return out
}

func stringFromMap(m map[string]any, key, def string) string {
	if s, _ := m[key].(string); s != "" {
		return s
	}
	return def
}

func writeStructuredResponse(w http.ResponseWriter, raw json.RawMessage) bool {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return false
	}
	// A body field alone is ordinary application JSON, not an envelope.
	if _, ok := obj["statusCode"]; !ok {
		return false
	}
	code := statusFromStructured(raw, 0)
	if code < 200 || code > 599 {
		httpErr(w, 502, "invalid function response status")
		return true
	}
	var headers map[string]any
	if value, ok := obj["headers"]; ok && json.Unmarshal(value, &headers) != nil {
		httpErr(w, 502, "invalid function headers")
		return true
	}
	candidate := make(http.Header)
	for key, value := range headers {
		if !validHTTPToken(key) {
			httpErr(w, 502, "invalid function header name")
			return true
		}
		switch v := value.(type) {
		case string:
			if !validHeaderValue(v) {
				httpErr(w, 502, "invalid function header value")
				return true
			}
			candidate.Set(key, v)
		case []any:
			for _, item := range v {
				str, ok := item.(string)
				if !ok {
					httpErr(w, 502, "invalid function header value")
					return true
				}
				candidate.Add(key, str)
			}
		default:
			httpErr(w, 502, "invalid function header value")
			return true
		}
	}
	copyUpstreamResponseHeaders(w.Header(), candidate)
	body := obj["body"]
	var text string
	if json.Unmarshal(body, &text) == nil {
		w.WriteHeader(code)
		if code != 204 && code != 304 {
			_, _ = io.WriteString(w, text)
		}
	} else {
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(code)
		if len(body) > 0 && code != 204 && code != 304 {
			_, _ = w.Write(body)
		}
	}
	return true
}
func statusFromStructured(raw json.RawMessage, def int) int {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return def
	}
	value, ok := obj["statusCode"]
	if !ok {
		return def
	}
	var code int
	if json.Unmarshal(value, &code) != nil {
		return 0
	}
	return code
}

func publicHeaders(h http.Header) map[string]string {
	out := map[string]string{}
	for key, values := range sanitizedHeaders(h) {
		out[key] = strings.Join(values, ", ")
	}
	return out
}

func queryMap(v url.Values) map[string]any {
	out := map[string]any{}
	for k, vals := range v {
		if len(vals) == 1 {
			out[k] = vals[0]
		} else {
			out[k] = vals
		}
	}
	return out
}

func bearerToken(authz string) string {
	if strings.HasPrefix(authz, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
	}
	return ""
}

func hostOnly(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	return strings.TrimSuffix(strings.ToLower(h), ".")
}

func atoiDefault(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}

type statusCapture struct {
	http.ResponseWriter
	status int
}

func (w *statusCapture) WriteHeader(code int) { w.status = code; w.ResponseWriter.WriteHeader(code) }

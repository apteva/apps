package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	webhookConfigured    = "configured"
	webhookMissing       = "missing"
	webhookMismatch      = "mismatch"
	webhookNotConfigured = "not_configured"
	webhookDisabled      = "disabled"
	webhookUnsupported   = "unsupported"
	webhookUnknown       = "unknown"
	webhookNotApplicable = "not_applicable"
	routingDirectSIP     = "sip_direct"
)

type ownedNumber struct {
	ProviderNumberID string
	PhoneNumber      string
	FriendlyName     string
	Capabilities     []string
	CarrierStatus    string
	VoiceURL         string
	VoiceMethod      string
	StatusCallback   string
	StatusMethod     string
	ApplicationID    string
	ConnectionID     string
}

type connectedRouteView struct {
	ID                            string `json:"id"`
	AgentID                       int64  `json:"agent_id"`
	AgentName                     string `json:"agent_name,omitempty"`
	Enabled                       bool   `json:"enabled"`
	AnswerMode                    string `json:"answer_mode"`
	Voice                         string `json:"voice,omitempty"`
	RecordingMode                 string `json:"recording_mode"`
	Transport                     string `json:"inbound_transport"`
	TransportConfigured           bool   `json:"transport_configured"`
	ExternalForwardingApplication string `json:"external_forwarding_application,omitempty"`
}

type connectedNumberView struct {
	OutboundFallbackAllowed bool                      `json:"outbound_fallback_allowed,omitempty"`
	OutboundVerification    *outboundVerificationView `json:"outbound_verification,omitempty"`
	VerifiedAt              string                    `json:"verified_at,omitempty"`
	OutboundNumberEnabled   bool                      `json:"outbound_number_enabled"`
	CarrierConnectionID     int64                     `json:"carrier_connection_id"`
	OutboundEnabled         bool                      `json:"outbound_enabled"`
	OutboundDisabledReason  string                    `json:"outbound_disabled_reason,omitempty"`
	PhoneNumber             string                    `json:"phone_number"`
	Provider                string                    `json:"provider"`
	ProviderNumberID        string                    `json:"provider_number_id,omitempty"`
	FriendlyName            string                    `json:"friendly_name,omitempty"`
	Capabilities            []string                  `json:"capabilities"`
	CarrierStatus           string                    `json:"carrier_status,omitempty"`
	RouteStatus             string                    `json:"route_status"`
	Route                   *connectedRouteView       `json:"route,omitempty"`
	VoiceWebhookStatus      string                    `json:"voice_webhook_status"`
	StatusCallbackState     string                    `json:"status_callback_status"`
	RoutingHealth           string                    `json:"routing_health"`
	HealthMessage           string                    `json:"health_message,omitempty"`
	OutboundTransport       outboundTransportView     `json:"outbound_transport"`
	Outbound                outboundReadinessView     `json:"outbound"`
}

// resolveOutboundFrom checks authoritative ownership once. Temporary carrier
// failures may use recent evidence for configured numbers under this binding.
func (a *App) resolveOutboundFrom(
	ctx *sdk.AppCtx,
	projectID string,
	bound *sdk.BoundIntegration,
	creds *sdk.ConnectionCredentials,
	requested string,
) (string, error) {
	normalized := *creds
	normalized.Slug = strings.ToLower(firstNonEmpty(creds.Slug, bound.AppSlug))
	creds = &normalized
	requested = strings.TrimSpace(requested)
	if requested != "" && !validE164(requested) {
		return "", errors.New("from must be a valid E.164 number (+ followed by 8-15 digits)")
	}
	routes, err := a.db().listRoutesForProjectConnection(projectID, bound.ConnectionID)
	if err != nil {
		return "", fmt.Errorf("list outbound caller IDs: %w", err)
	}
	routes = currentRoutesByNumber(routes)
	routed := make([]string, 0, len(routes))
	for _, route := range routes {
		phone := strings.TrimSpace(route.PhoneNumber)
		if !validE164(phone) {
			continue
		}
		if route.Enabled && !containsString(routed, phone) {
			routed = append(routed, phone)
		}
	}
	if requested == "" {
		if len(routed) == 1 {
			requested = routed[0]
		}
		if len(routed) > 1 {
			return "", errors.New("multiple connected caller-ID numbers are available; choose a from number")
		}
	}

	legacy := strings.TrimSpace(creds.Fields["phone_number"])
	if requested == "" && validE164(legacy) {
		requested = legacy
	}

	owned, err := a.outboundOwnedNumbers(ctx, projectID, bound, creds)
	if err != nil {
		return "", fmt.Errorf("list owned caller-ID numbers: %w", err)
	}
	available := make([]string, 0, len(owned))
	for _, number := range owned {
		phone := strings.TrimSpace(number.PhoneNumber)
		if !voiceOwnedNumber(number) {
			continue
		}
		if requested != "" && compactPhoneNumber(phone) == compactPhoneNumber(requested) {
			return phone, nil
		}
		if !containsString(available, phone) {
			available = append(available, phone)
		}
	}
	if requested != "" {
		return "", errors.New("selected from number is not owned by the bound carrier")
	}
	if len(available) == 1 {
		return available[0], nil
	}
	if len(available) > 1 {
		return "", errors.New("multiple owned caller-ID numbers are available; choose a from number")
	}
	return "", errors.New("the bound carrier has no voice-capable caller-ID number")
}

// resolveOutboundCarrierCredentials enriches provider adapter fields with
// resources that belong to the selected number rather than to the API-key
// credential. Telnyx Call Control applications are one such resource.
func (a *App) resolveOutboundCarrierCredentials(
	ctx *sdk.AppCtx,
	projectID string,
	bound *sdk.BoundIntegration,
	creds *sdk.ConnectionCredentials,
	from string,
) (*sdk.ConnectionCredentials, error) {
	normalized := *creds
	normalized.Slug = strings.ToLower(firstNonEmpty(creds.Slug, bound.AppSlug))
	creds = &normalized
	sipCreds, selected, err := a.resolveOutboundSIPCredentials(ctx, projectID, bound, creds, from)
	if err != nil {
		return nil, err
	}
	if selected {
		return sipCreds, nil
	}
	slug := strings.ToLower(firstNonEmpty(creds.Slug, bound.AppSlug))
	if slug != "telnyx" {
		return creds, nil
	}
	connectionID, err := a.resolveTelnyxApplicationID(ctx, projectID, bound, creds, from)
	if err != nil {
		return nil, err
	}
	if err := a.ensureOutboundReadyWithEvidence(ctx, projectID, bound.ConnectionID, creds, connectionID); err != nil {
		return nil, err
	}

	resolved := *creds
	resolved.Fields = make(map[string]string, len(creds.Fields)+1)
	for key, value := range creds.Fields {
		resolved.Fields[key] = value
	}
	resolved.Fields["connection_id"] = connectionID
	return &resolved, nil
}

func (a *App) resolveTelnyxApplicationID(
	ctx *sdk.AppCtx,
	projectID string,
	bound *sdk.BoundIntegration,
	creds *sdk.ConnectionCredentials,
	from string,
) (string, error) {
	accountID := strings.TrimSpace(creds.Fields["connection_id"])
	applicationID := ""
	routes, err := a.db().listRoutesForProjectConnection(projectID, bound.ConnectionID)
	if err != nil {
		return "", fmt.Errorf("list Telnyx routes for outbound call: %w", err)
	}
	for _, route := range currentRoutesByNumber(routes) {
		if compactPhoneNumber(route.PhoneNumber) != compactPhoneNumber(from) {
			continue
		}
		if route.InboundTransport == inboundTransportSIPDirect {
			if id := telnyxRouteApplicationID(&route, ""); id != "" {
				return id, nil
			}
			if validProviderResourceID(accountID) {
				return accountID, nil
			}
			return "", errors.New("open Numbers and choose Configure external forwarding for this Telnyx SIP line")
		}
		if id := telnyxRouteApplicationID(&route, ""); id != "" {
			applicationID = id
			break
		}
	}

	if validProviderResourceID(accountID) {
		return accountID, nil
	}
	if applicationID == "" {
		// Selection has just verified ownership (or its bounded outage
		// evidence). Reuse that snapshot to resolve the associated application
		// rather than introducing a second independent inventory outage gate.
		var owned []ownedNumber
		_, proofErr := a.carrierVerification(projectID, bound.ConnectionID, creds, "numbers", "", &owned)
		if proofErr != nil {
			var listErr error
			owned, listErr = a.outboundOwnedNumbers(ctx, projectID, bound, creds)
			if listErr != nil {
				return "", fmt.Errorf("resolve Telnyx connection for %s: %w", from, listErr)
			}
		}
		for _, number := range owned {
			if compactPhoneNumber(number.PhoneNumber) == compactPhoneNumber(from) && validProviderResourceID(number.ConnectionID) {
				applicationID = number.ConnectionID
				break
			}
		}
	}
	if applicationID == "" {
		return "", errors.New("selected Telnyx number has no Call Control connection configured")
	}
	return applicationID, nil
}

type numberInventoryWarning struct {
	Provider     string `json:"provider"`
	ConnectionID int64  `json:"carrier_connection_id"`
	Code         string `json:"code"`
	Message      string `json:"message"`
}

func (a *App) connectedNumbers(ctx *sdk.AppCtx, requests ...context.Context) (map[string]any, error) {
	bindings := ctx.IntegrationsFor("carrier")
	project := currentProject(ctx)
	if project == "" {
		return nil, errors.New("project context required for connected numbers")
	}
	request := context.Background()
	if len(requests) > 0 && requests[0] != nil {
		request = requests[0]
	}
	request, cancel := context.WithTimeout(request, numberInventoryTimeout)
	defer cancel()
	inventories := a.accountNumberInventories(ctx, bindings, request)

	numbers := []connectedNumberView{}
	providers := []string{}
	warnings := []numberInventoryWarning{}
	statuses := []map[string]any{}
	var directSIP map[string]any
	successes := 0
	for i, bound := range bindings {
		if bound == nil {
			continue
		}
		inventory := inventories[i]
		err := inventory.err
		slug := strings.ToLower(bound.AppSlug)
		if inventory.provider != nil {
			slug = inventory.provider.Slug
		}
		result := inventory.result

		providers = append(providers, slug)
		admissionErr := a.checkOutboundAdmission(project, slug, bound.ConnectionID, "")
		if admissionErr != nil && !errors.Is(admissionErr, errOutboundDisabled) {
			return nil, admissionErr
		}
		providerEnabled, e := a.outboundScopeEnabled(project, "provider", slug)
		if e != nil {
			return nil, e
		}
		connectionEnabled, e := a.outboundScopeEnabled(project, "connection", strconv.FormatInt(bound.ConnectionID, 10))
		if e != nil {
			return nil, e
		}
		var draining int
		if e = a.db().db.QueryRow(`SELECT COUNT(*) FROM carrier_binding_drains WHERE connection_id=?`, bound.ConnectionID).Scan(&draining); e != nil {
			return nil, e
		}
		bindingState := "active"
		if draining > 0 {
			bindingState = "draining_or_removed"
		}

		status := map[string]any{"binding_state": bindingState, "connection_outbound_enabled": connectionEnabled, "provider_outbound_enabled": providerEnabled, "provider": slug, "carrier_connection_id": bound.ConnectionID, "outbound_enabled": admissionErr == nil, "inventory_status": "available"}
		if err != nil {
			code := "inventory_unavailable"
			if errors.Is(err, context.DeadlineExceeded) {
				code = "inventory_timeout"
			}
			warnings = append(warnings, numberInventoryWarning{slug, bound.ConnectionID, code, "Carrier account number inventory is unavailable; other accounts remain usable"})
			status["inventory_status"] = "unavailable"
			if inventory.provider != nil {
				if temporaryCarrierVerificationError(err) {
					if cached, e := a.cachedConnectedNumbers(ctx, project, inventory.provider); e == nil {
						sipState := a.inventorySIPState(ctx, inventory.provider.Slug)
						for i := range cached {
							if cached[i].OutboundTransport.Transport == inboundTransportSIPDirect && (sipState["available"] == false || sipState["ready"] == false && sipState["enabled"] == true) {
								cached[i].OutboundFallbackAllowed = false
								cached[i].Outbound.Status = outboundConfigError
								cached[i].Outbound.Message = "SIP gateway unavailable: " + stringValue(sipState["reason"])
							}
						}
						result = map[string]any{"numbers": cached, "direct_sip": sipState}
					}
				} else if !errors.Is(err, context.Canceled) {
					p := inventory.provider
					_ = a.forgetCarrierVerification(project, p.ConnID, &sdk.ConnectionCredentials{Slug: p.Slug, Fields: p.Fields}, "numbers", "")
				}
			}
		} else {
			successes++
			status["verified_at"] = result["verified_at"]
		}
		if result != nil {
			for _, n := range result["numbers"].([]connectedNumberView) {
				n.CarrierConnectionID = bound.ConnectionID
				e := a.checkOutboundAdmission(project, slug, bound.ConnectionID, n.PhoneNumber)
				if e != nil && !errors.Is(e, errOutboundDisabled) {
					return nil, e
				}
				n.OutboundEnabled = e == nil
				if e != nil {
					n.OutboundDisabledReason = "outbound_disabled"
					n.OutboundFallbackAllowed = false
				}
				n.OutboundNumberEnabled, e = a.outboundScopeEnabled(project, "number", n.PhoneNumber)
				if e != nil {
					return nil, e
				}
				numbers = append(numbers, n)
			}
			if directSIP == nil {
				directSIP, _ = result["direct_sip"].(map[string]any)
			}
		}
		statuses = append(statuses, status)
	}

	sort.SliceStable(numbers, func(i, j int) bool {
		li := numbers[i].Route != nil && numbers[i].Route.Enabled
		lj := numbers[j].Route != nil && numbers[j].Route.Enabled
		if li != lj {
			return li
		}
		if numbers[i].PhoneNumber != numbers[j].PhoneNumber {
			return numbers[i].PhoneNumber < numbers[j].PhoneNumber
		}
		return numbers[i].Provider < numbers[j].Provider
	})
	if directSIP == nil {
		directSIP = map[string]any{"supported": false, "enabled": false, "ready": false, "managed": true}
	}
	providerName := "multiple"
	if len(providers) == 1 {
		providerName = providers[0]
	}
	state := "available"
	if successes == 0 {
		state = "unavailable"
		// Partial data includes still-eligible configured caller IDs from
		// bounded verification evidence. Provider status and warnings retain
		// the failed live lookup; this does not assert fresh inventory.
		for _, n := range numbers {
			if n.OutboundFallbackAllowed && n.OutboundEnabled && n.OutboundNumberEnabled {
				state = "partial"
				break
			}
		}
	} else if len(warnings) > 0 {
		state = "partial"
	}
	a.outboundHints.remember(project, numbers)
	return map[string]any{"provider": providerName, "providers": providers, "provider_statuses": statuses, "inventory_status": state, "warnings": warnings, "count": len(numbers), "numbers": numbers, "direct_sip": directSIP}, nil
}

func (a *App) connectedNumbersForProvider(ctx *sdk.AppCtx, provider *numberProvider) (map[string]any, error) {
	projectID := currentProject(ctx)
	if projectID == "" {
		return nil, errors.New("project context required for connected numbers")
	}
	routes, err := a.db().listRoutesForProjectConnection(projectID, provider.ConnID)
	if err != nil {
		return nil, fmt.Errorf("list project routes: %w", err)
	}
	routes = currentRoutesByNumber(routes)
	request := provider.inventoryContext
	if request == nil {
		request = context.Background()
	}
	scope, err := inventoryScope(a.installID, projectID, provider, routes, ctx.IntegrationsFor("carrier"))
	if err != nil {
		return nil, err
	}
	freshAfter, fresh := request.Value(inventoryFreshKey{}).(time.Time)
	publicKey, keyErr := decodeTelnyxSignatureValue(strings.TrimSpace(provider.Fields["public_key"]))
	loader := &inventoryReadSession{app: a, ctx: ctx, request: request, provider: provider,
		scope: scope,
		fresh: fresh, freshAfter: freshAfter, results: map[string]inventoryReadResult{},
		publicKeyValid: keyErr == nil && len(publicKey) == ed25519.PublicKeySize}
	provider.inventoryReads = loader
	started := time.Now()
	owned, err := listOwnedCarrierNumbers(ctx, provider)
	if err != nil {
		return nil, err
	}
	creds := &sdk.ConnectionCredentials{Slug: provider.Slug, Fields: provider.Fields}
	verified := loader.verifiedAt
	if verified.IsZero() || verified.After(started) {
		verified = started
	}
	if err = a.saveCarrierVerification(projectID, provider.ConnID, creds, "numbers", "", owned, verified); err != nil {
		return nil, err
	}

	routesByID := make(map[string]*routeRow, len(routes))
	routesByPhone := make(map[string]*routeRow, len(routes))
	ownedConnectionsByPhone := make(map[string]string, len(owned))
	for _, number := range owned {
		if phone := compactPhoneNumber(number.PhoneNumber); phone != "" && validProviderResourceID(number.ConnectionID) {
			ownedConnectionsByPhone[phone] = number.ConnectionID
		}
	}
	for i := range routes {
		route := &routes[i]
		if id := strings.TrimSpace(route.PhoneNumberSID); id != "" {
			routesByID[id] = route
		}
		if phone := compactPhoneNumber(route.PhoneNumber); phone != "" {
			routesByPhone[phone] = route
		}
	}

	// Outbound transport per number, including routed numbers the carrier no
	// longer lists; numbers that dial over direct SIP read no application.
	transportByPhone := map[string]outboundTransportView{}
	routeFor := func(number ownedNumber) *routeRow {
		if route := routesByID[strings.TrimSpace(number.ProviderNumberID)]; route != nil {
			return route
		}
		return routesByPhone[compactPhoneNumber(number.PhoneNumber)]
	}
	listedRoutes := make(map[string]bool, len(routes))
	for _, n := range owned {
		v, _, _, e := a.outboundTransport(projectID, provider.ConnID, n.PhoneNumber)
		if e != nil {
			return nil, e
		}
		transportByPhone[n.PhoneNumber] = v
		if route := routeFor(n); route != nil {
			listedRoutes[route.ID] = true
		}
	}
	for i := range routes {
		if phone := routes[i].PhoneNumber; !listedRoutes[routes[i].ID] {
			if _, ok := transportByPhone[phone]; !ok {
				v, _, _, e := a.outboundTransport(projectID, provider.ConnID, phone)
				if e != nil {
					return nil, e
				}
				transportByPhone[phone] = v
			}
		}
	}

	if provider.Slug == "telnyx" {
		// Prefetch exactly the applications read below: outbound readiness for
		// numbers not dialing over direct SIP, and the webhook check of Call
		// Control routes whose number is assigned to the route's application.
		seen := map[string]bool{}
		ids := []string{}
		add := func(id string) {
			if validProviderResourceID(id) && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		for _, n := range owned {
			if transportByPhone[n.PhoneNumber].Transport != inboundTransportSIPDirect {
				add(telnyxRouteApplicationID(routesByPhone[compactPhoneNumber(n.PhoneNumber)], n.ConnectionID))
			}
			var config telnyxRouteConfig
			if route := routeFor(n); route != nil && route.InboundTransport != inboundTransportSIPDirect &&
				json.Unmarshal([]byte(route.PreviousVoiceURL), &config) == nil && config.ApplicationID != "" && n.ConnectionID == config.ApplicationID {
				add(config.ApplicationID)
			}
		}
		for i := range routes {
			if !listedRoutes[routes[i].ID] && transportByPhone[routes[i].PhoneNumber].Transport != inboundTransportSIPDirect {
				add(telnyxRouteApplicationID(&routes[i], ""))
			}
		}
		loader.prefetchApplications(ids)
	}
	if err := request.Err(); err != nil {
		return nil, err
	}
	agentNames := make(map[int64]string)
	resolveAgentName := func(agentID int64) string {
		if name, ok := agentNames[agentID]; ok {
			return name
		}
		agentNames[agentID] = ""
		if agentID <= 0 {
			return ""
		}
		agent, getErr := ctx.GetAgent(agentID)
		if getErr == nil && agent != nil && (agent.ProjectID == "" || agent.ProjectID == projectID) {
			agentNames[agentID] = strings.TrimSpace(agent.Name)
		}
		return agentNames[agentID]
	}

	usedRoutes := make(map[string]bool, len(routes))
	numbers := make([]connectedNumberView, 0, len(owned)+len(routes))
	for _, number := range owned {
		route := routeFor(number)
		view := a.connectedNumberView(ctx, provider.Slug, number, route, resolveAgentName, loader)
		if route != nil {
			usedRoutes[route.ID] = true
		}
		numbers = append(numbers, view)
	}

	// A route should remain visible even if the carrier no longer returns the
	// number. That is an important operational warning, not an empty state.
	for i := range routes {
		route := &routes[i]
		if usedRoutes[route.ID] {
			continue
		}
		number := ownedNumber{
			ProviderNumberID: route.PhoneNumberSID,
			PhoneNumber:      route.PhoneNumber,
			Capabilities:     []string{},
			CarrierStatus:    "not_found",
		}
		numbers = append(numbers, a.connectedNumberView(ctx, provider.Slug, number, route, resolveAgentName, loader))
	}
	readinessErrors := map[string]error{}
	if provider.Slug == "telnyx" {
		profiles, profileErr := listTelnyxOutboundProfilesWithLoader(ctx, provider.ConnID, loader, provider.inventoryContext)
		readinessCache := map[string]outboundReadinessView{}
		for i := range numbers {
			if transportByPhone[numbers[i].PhoneNumber].Transport == inboundTransportSIPDirect {
				continue
			}
			phone := compactPhoneNumber(numbers[i].PhoneNumber)
			applicationID := telnyxRouteApplicationID(routesByPhone[phone], ownedConnectionsByPhone[phone])
			if profileErr != nil {
				readinessErrors[applicationID] = profileErr
				numbers[i].Outbound = outboundReadinessView{
					Required: true, Status: outboundConfigError, ApplicationID: applicationID,
					Profiles: []outboundProfileOption{}, Message: profileErr.Error(),
				}
				continue
			}
			if cached, ok := readinessCache[applicationID]; ok {
				numbers[i].Outbound = cached
				continue
			}
			readiness, readinessErr := a.telnyxOutboundReadinessWithLoader(ctx, provider.ConnID, applicationID, profiles, loader, provider.inventoryContext)
			readiness.profilesVerified = profileErr == nil
			if readinessErr != nil {
				readinessErrors[applicationID] = readinessErr
				readiness.Status = outboundConfigError
				readiness.Message = readinessErr.Error()
			}
			readinessCache[applicationID] = readiness
			numbers[i].Outbound = readiness
		}
	}

	sipReadiness := map[string]outboundReadinessView{}
	for i := range numbers {
		v, ok := transportByPhone[numbers[i].PhoneNumber]
		if !ok {
			v, _, _, err = a.outboundTransport(projectID, provider.ConnID, numbers[i].PhoneNumber)
			if err != nil {
				return nil, err
			}
		}
		numbers[i].OutboundTransport = v
		if v.Transport == inboundTransportSIPDirect {
			numbers[i].Outbound = outboundReadinessView{Status: outboundConfigError, Message: "SIP configuration unavailable", Profiles: []outboundProfileOption{}}
			// Provider setup remains independently verified; number ownership
			// alone cannot authorize a cached trunk/profile.
			if v.Config != nil {
				key := sipVerificationKey(*v.Config)
				r, ok := sipReadiness[key]
				var e error
				if !ok {
					r, e = a.inventorySIPReadiness(ctx, projectID, provider, *v.Config, fresh)
					if e != nil && r.Status != previouslyVerified {
						r = outboundReadinessView{Status: outboundConfigError, Message: e.Error(), Profiles: []outboundProfileOption{}}
					}
					sipReadiness[key] = r
				}
				if e == nil || r.Status == previouslyVerified {
					numbers[i].Outbound = r
				} else {
					numbers[i].Outbound = outboundReadinessView{Status: outboundConfigError, Message: e.Error(), Profiles: []outboundProfileOption{}}
				}
				if r.Status == previouslyVerified {
					a.markOutboundFallback(projectID, provider, &numbers[i], key, verified)
				}
			}
		} else {
			key := programmableVerificationKey(provider.Slug, numbers[i].Outbound.ApplicationID)
			if numbers[i].Outbound.Status == outboundReady {
				if e := a.saveCarrierVerification(projectID, provider.ConnID, creds, "ready", key, numbers[i].Outbound, verified); e != nil {
					return nil, e
				}
			} else if e := readinessErrors[numbers[i].Outbound.ApplicationID]; temporaryCarrierVerificationError(e) {
				prior, _, priorErr := a.cachedOutboundReadiness(projectID, provider.ConnID, creds, key)
				allow := priorErr == nil
				if numbers[i].Outbound.profilesVerified {
					allow = false
					for _, p := range numbers[i].Outbound.Profiles {
						if p.ID == prior.ProfileID && p.Enabled {
							allow = priorErr == nil
						}
					}
				}
				if allow {
					prior.Status = previouslyVerified
					numbers[i].Outbound = prior
					a.markOutboundFallback(projectID, provider, &numbers[i], key, verified)
				} else {
					_ = a.forgetCarrierVerification(projectID, provider.ConnID, creds, "ready", key)
				}
			} else {
				_ = a.forgetCarrierVerification(projectID, provider.ConnID, creds, "ready", key)
			}
		}
	}
	for i := range numbers {
		if numbers[i].Outbound.Status == previouslyVerified {
			if numbers[i].OutboundFallbackAllowed {
				numbers[i].Outbound.Status = outboundReady
				numbers[i].Outbound.Message = "Carrier verification temporarily unavailable; using recently verified outbound configuration"
			} else {
				numbers[i].Outbound.Status = outboundConfigError
				numbers[i].Outbound.Message = "Carrier verification unavailable; no eligible verified fallback"
			}
		}
	}
	sort.SliceStable(numbers, func(i, j int) bool {
		leftRouted := numbers[i].Route != nil && numbers[i].Route.Enabled
		rightRouted := numbers[j].Route != nil && numbers[j].Route.Enabled
		if leftRouted != rightRouted {
			return leftRouted
		}
		return numbers[i].PhoneNumber < numbers[j].PhoneNumber
	})
	if err := request.Err(); err != nil {
		return nil, err
	}
	directSIP := a.inventorySIPState(ctx, provider.Slug)
	for i := range numbers {
		if numbers[i].OutboundTransport.Transport == inboundTransportSIPDirect && (directSIP["available"] == false || directSIP["ready"] == false && directSIP["enabled"] == true) {
			numbers[i].Outbound.Status = outboundConfigError
			numbers[i].Outbound.Message = "SIP gateway unavailable: " + stringValue(directSIP["reason"])
			numbers[i].OutboundFallbackAllowed = false
		}
	}
	for i := range numbers {
		if !loader.verifiedAt.IsZero() {
			numbers[i].VerifiedAt = loader.verifiedAt.Format(time.RFC3339Nano)
		}
	}
	return map[string]any{
		"provider":    provider.Slug,
		"count":       len(numbers),
		"numbers":     numbers,
		"direct_sip":  directSIP,
		"verified_at": loader.verifiedAt.Format(time.RFC3339Nano),
	}, nil
}

// Local listener/certificate health stays current even when carrier REST
// inventory is unavailable. This performs no carrier network requests.
func (a *App) inventorySIPState(ctx *sdk.AppCtx, provider string) map[string]any {
	directSIP := map[string]any{
		"supported": provider == "twilio" || provider == "telnyx",
		"enabled":   false,
		"ready":     false,
		"managed":   true,
	}
	if gateway := a.directSIPGateway(); gateway != nil {
		directSIP = map[string]any{
			"supported": true, "enabled": true, "ready": true, "available": true, "managed": true,
			"endpoint": gateway.cfg.endpointURI(), "transport": gateway.cfg.Transport, "srtp": gateway.cfg.SRTPMode,
		}
		if gateway.listenerDown.Load() {
			directSIP["ready"] = false
			directSIP["reason"] = "The direct SIP listener stopped and is being restarted."
		}
		if gateway.cfg.Transport == "tls" && gateway.cfg.certificate != nil {
			state := gateway.cfg.certificate.status()
			directSIP["tls"] = state
			if state["ready"] != true {
				directSIP["ready"] = false
				directSIP["reason"] = state["error"]
			}
		}
	} else if provider == "twilio" || provider == "telnyx" {
		cfg, configErr := a.resolveSIPGatewayConfig(ctx, true)
		if configErr != nil {
			directSIP["available"] = false
			directSIP["reason"] = configErr.Error()
		} else {
			directSIP["available"] = true
			directSIP["endpoint"] = cfg.endpointURI()
			directSIP["transport"] = cfg.Transport
			directSIP["srtp"] = cfg.SRTPMode
		}
	}
	return directSIP
}

// toolNumbersConnected exposes the same carrier-owned inventory used by the
// Numbers panel. Unlike telephony_routes_list, it includes purchased numbers
// that have not been configured with an inbound Telephony route yet.
func (a *App) toolNumbersConnected(request context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	result, err := a.connectedNumbers(ctx, inventoryFreshContext(request, boolArg(args, "fresh", false)))
	if err != nil {
		return mcpError(err.Error()), nil
	}
	return result, nil
}

func (a *App) configureNumberOutboundProfile(ctx *sdk.AppCtx, phoneNumber, profileID string) (map[string]any, error) {
	projectID := currentProject(ctx)
	if projectID == "" {
		return nil, errors.New("project context required for outbound configuration")
	}
	bound, creds, from, err := a.selectCarrierBinding(ctx, projectID, strings.TrimSpace(phoneNumber))
	if err != nil {
		return nil, err
	}
	provider := strings.ToLower(firstNonEmpty(creds.Slug, bound.AppSlug))
	if provider != "telnyx" {
		return nil, fmt.Errorf("provider %s does not require outbound profile selection", provider)
	}
	applicationID, err := a.resolveTelnyxApplicationID(ctx, projectID, bound, creds, from)
	if err != nil {
		return nil, err
	}
	readiness, err := a.applyOutboundProfile(ctx, provider, bound.ConnectionID, applicationID, profileID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"ok": true, "provider": provider, "phone_number": from, "outbound": readiness,
	}, nil
}

const maxOwnedNumberPages = 100

func listOwnedCarrierNumbers(ctx *sdk.AppCtx, provider *numberProvider) ([]ownedNumber, error) {
	if provider.inventoryContext == nil {
		request, cancel := context.WithTimeout(context.Background(), numberInventoryTimeout)
		defer cancel()
		copy := *provider
		provider = &copy
		provider.inventoryContext = request
	}

	var tool string
	var input map[string]any
	switch provider.Slug {
	case "twilio", "signalwire":
		tool = "list_phone_numbers"
		input = map[string]any{"PageSize": 1000}
	case "telnyx":
		return listPaginatedTelnyxNumbers(ctx, provider)
	case "sinch":
		return listPaginatedSinchNumbers(ctx, provider)
	case "didww":
		return listPaginatedDIDWWNumbers(ctx, provider)
	case "plivo":
		return listPaginatedPlivoNumbers(ctx, provider)
	case "vonage":
		tool = "numbers_list"
		input = map[string]any{"size": 100}
	default:
		return nil, fmt.Errorf("owned phone-number listing is unsupported for provider %s", provider.Slug)
	}
	raw, err := executeNumberInventoryTool(ctx, provider, tool, input)
	if err != nil {
		return nil, err
	}
	owned, err := parseOwnedCarrierNumbers(provider.Slug, raw)
	if err != nil {
		return nil, fmt.Errorf("decode %s owned phone numbers: %w", provider.Slug, err)
	}
	return owned, nil
}

func listPaginatedSinchNumbers(ctx *sdk.AppCtx, provider *numberProvider) ([]ownedNumber, error) {
	var owned []ownedNumber
	pageToken := ""
	for page := 0; page < maxOwnedNumberPages; page++ {
		input := map[string]any{"pageSize": 100}
		if pageToken != "" {
			input["pageToken"] = pageToken
		}
		raw, err := executeNumberInventoryTool(ctx, provider, "list_active_numbers", input)
		if err != nil {
			return nil, err
		}
		items, err := parseOwnedCarrierNumbers("sinch", raw)
		if err != nil {
			return nil, err
		}
		owned = append(owned, items...)
		var response struct {
			NextPageToken string `json:"nextPageToken"`
		}
		if err := json.Unmarshal(raw, &response); err != nil {
			return nil, err
		}
		if response.NextPageToken == "" {
			return owned, nil
		}
		if response.NextPageToken == pageToken {
			return nil, errors.New("Sinch owned-number listing repeated a page token")
		}
		pageToken = response.NextPageToken
	}
	return nil, fmt.Errorf("Sinch owned-number listing exceeded %d pages", maxOwnedNumberPages)
}

func listPaginatedDIDWWNumbers(ctx *sdk.AppCtx, provider *numberProvider) ([]ownedNumber, error) {
	const pageSize = 100
	var owned []ownedNumber
	for page := 1; page <= maxOwnedNumberPages; page++ {
		raw, err := executeNumberInventoryTool(ctx, provider, "list_dids", map[string]any{"page_number": page, "page_size": pageSize})
		if err != nil {
			return nil, err
		}
		items, err := parseOwnedCarrierNumbers("didww", raw)
		if err != nil {
			return nil, err
		}
		owned = append(owned, items...)
		var response struct {
			Data []json.RawMessage `json:"data"`
			Meta struct {
				TotalPages int `json:"total_pages"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(raw, &response); err != nil {
			return nil, err
		}
		if response.Meta.TotalPages > 0 && page >= response.Meta.TotalPages || len(response.Data) < pageSize {
			return owned, nil
		}
	}
	return nil, fmt.Errorf("DIDWW owned-number listing exceeded %d pages", maxOwnedNumberPages)
}

func listPaginatedTelnyxNumbers(ctx *sdk.AppCtx, provider *numberProvider) ([]ownedNumber, error) {
	const pageSize = 250
	var owned []ownedNumber
	for page := 1; page <= maxOwnedNumberPages; page++ {
		raw, err := executeNumberInventoryTool(ctx, provider, "list_phone_numbers", map[string]any{
			"page[number]": page,
			"page[size]":   pageSize,
		})
		if err != nil {
			return nil, err
		}
		pageNumbers, err := parseOwnedCarrierNumbers("telnyx", raw)
		if err != nil {
			return nil, fmt.Errorf("decode Telnyx owned phone numbers page %d: %w", page, err)
		}
		owned = append(owned, pageNumbers...)

		response, err := telnyxResponse(raw)
		if err != nil {
			return nil, err
		}
		itemCount := len(telnyxDataList(response))
		meta, _ := response["meta"].(map[string]any)
		totalPages := intValue(meta["total_pages"])
		hasMore := itemCount == pageSize
		if totalPages > 0 {
			hasMore = page < totalPages
		}
		if hasMore && itemCount == 0 {
			return nil, fmt.Errorf("Telnyx owned phone-number listing made no progress on page %d", page)
		}
		if !hasMore {
			return owned, nil
		}
	}
	return nil, fmt.Errorf("Telnyx owned phone-number listing exceeded %d pages", maxOwnedNumberPages)
}

func listPaginatedPlivoNumbers(ctx *sdk.AppCtx, provider *numberProvider) ([]ownedNumber, error) {
	const pageSize = 20
	var owned []ownedNumber
	offset := 0
	for page := 0; page < maxOwnedNumberPages; page++ {
		raw, err := executeNumberInventoryTool(ctx, provider, "list_owned_phone_numbers", map[string]any{
			"limit": pageSize, "offset": offset,
		})
		if err != nil {
			return nil, err
		}
		pageNumbers, err := parseOwnedCarrierNumbers("plivo", raw)
		if err != nil {
			return nil, fmt.Errorf("decode Plivo owned phone numbers page %d: %w", page+1, err)
		}
		owned = append(owned, pageNumbers...)

		var response map[string]any
		if err := json.Unmarshal(raw, &response); err != nil {
			return nil, fmt.Errorf("decode Plivo owned phone numbers page %d: %w", page+1, err)
		}
		itemCount := len(anyList(response["objects"]))
		meta, _ := response["meta"].(map[string]any)
		totalCount := intValue(meta["total_count"])
		hasMore := itemCount == pageSize
		if totalCount > 0 {
			hasMore = offset+itemCount < totalCount
		}
		if hasMore && itemCount == 0 {
			return nil, fmt.Errorf("Plivo owned phone-number listing made no progress at offset %d", offset)
		}
		if !hasMore {
			return owned, nil
		}
		offset += itemCount
	}
	return nil, fmt.Errorf("Plivo owned phone-number listing exceeded %d pages", maxOwnedNumberPages)
}

func parseOwnedCarrierNumbers(provider string, raw json.RawMessage) ([]ownedNumber, error) {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	var values []any
	switch provider {
	case "twilio", "signalwire":
		values = anyList(root["incoming_phone_numbers"])
	case "telnyx":
		response, err := telnyxResponse(raw)
		if err != nil {
			return nil, err
		}
		values = telnyxDataList(response)
	case "plivo":
		values = anyList(root["objects"])
	case "vonage":
		values = anyList(root["numbers"])
	case "sinch":
		values = anyList(root["activeNumbers"])
	case "didww":
		values = anyList(root["data"])
	default:
		return nil, fmt.Errorf("unsupported provider %s", provider)
	}

	out := make([]ownedNumber, 0, len(values))
	for _, value := range values {
		item, ok := value.(map[string]any)
		if !ok {
			continue
		}
		number := ownedNumber{Capabilities: []string{}}
		switch provider {
		case "twilio", "signalwire":
			number.ProviderNumberID = firstNonEmpty(stringValue(item["sid"]), stringValue(item["id"]))
			number.PhoneNumber = normalizedOwnedPhone(firstNonEmpty(stringValue(item["phone_number"]), stringValue(item["number"])))
			number.FriendlyName = stringValue(item["friendly_name"])
			number.Capabilities = normalizedCapabilities(item["capabilities"])
			number.CarrierStatus = stringValue(item["status"])
			number.VoiceURL = stringValue(item["voice_url"])
			number.VoiceMethod = stringValue(item["voice_method"])
			number.StatusCallback = stringValue(item["status_callback"])
			number.StatusMethod = stringValue(item["status_callback_method"])
			number.ConnectionID = stringValue(item["trunk_sid"])
		case "telnyx":
			number.ProviderNumberID = stringValue(item["id"])
			number.PhoneNumber = normalizedOwnedPhone(stringValue(item["phone_number"]))
			number.FriendlyName = firstNonEmpty(stringValue(item["customer_reference"]), stringValue(item["name"]))
			number.Capabilities = normalizedCapabilities(firstNonNil(item["features"], item["capabilities"]))
			number.CarrierStatus = stringValue(item["status"])
			number.ConnectionID = firstNonEmpty(stringValue(item["connection_id"]), nestedString(item["connection"], "id"))
		case "plivo":
			number.PhoneNumber = normalizedOwnedPhone(firstNonEmpty(stringValue(item["number"]), stringValue(item["phone_number"])))
			number.ProviderNumberID = firstNonEmpty(stringValue(item["id"]), compactPhoneNumber(number.PhoneNumber))
			number.FriendlyName = firstNonEmpty(stringValue(item["alias"]), stringValue(item["name"]))
			number.Capabilities = normalizedCapabilities(firstNonNil(item["services"], item["capabilities"]))
			if boolValue(item["voice_enabled"]) {
				number.Capabilities = appendUnique(number.Capabilities, "voice")
			}
			if boolValue(item["sms_enabled"]) {
				number.Capabilities = appendUnique(number.Capabilities, "sms")
			}
			number.CarrierStatus = stringValue(item["status"])
			number.ApplicationID = plivoApplicationID(firstNonNil(item["application"], item["app_id"]))
		case "vonage":
			number.PhoneNumber = normalizedOwnedPhone(firstNonEmpty(stringValue(item["msisdn"]), stringValue(item["phone_number"])))
			number.ProviderNumberID = firstNonEmpty(stringValue(item["id"]), compactPhoneNumber(number.PhoneNumber))
			number.FriendlyName = firstNonEmpty(stringValue(item["name"]), stringValue(item["label"]))
			number.Capabilities = normalizedCapabilities(item["features"])
			number.CarrierStatus = stringValue(item["status"])
			number.ApplicationID = stringValue(item["application_id"])
		case "sinch":
			number.PhoneNumber = normalizedOwnedPhone(stringValue(item["phoneNumber"]))
			number.ProviderNumberID = number.PhoneNumber
			number.FriendlyName = stringValue(item["displayName"])
			number.Capabilities = normalizedCapabilities(item["capability"])
			number.CarrierStatus = "active"
		case "didww":
			attributes, _ := item["attributes"].(map[string]any)
			if boolValue(attributes["terminated"]) {
				continue
			}
			number.PhoneNumber = normalizedOwnedPhone(stringValue(attributes["number"]))
			number.ProviderNumberID = stringValue(item["id"])
			number.FriendlyName = stringValue(attributes["description"])
			number.Capabilities = []string{"voice"}
			if boolValue(attributes["blocked"]) {
				number.CarrierStatus = "blocked"
			} else {
				number.CarrierStatus = "active"
			}
			relationships, _ := item["relationships"].(map[string]any)
			trunk, _ := relationships["voice_in_trunk"].(map[string]any)
			trunkData, _ := trunk["data"].(map[string]any)
			number.ConnectionID = stringValue(trunkData["id"])
		}
		if number.PhoneNumber == "" {
			continue
		}
		sort.Strings(number.Capabilities)
		out = append(out, number)
	}
	return out, nil
}

func (a *App) connectedNumberView(ctx *sdk.AppCtx, provider string, number ownedNumber, route *routeRow, agentName func(int64) string, loaders ...*inventoryReadSession) connectedNumberView {
	view := connectedNumberView{
		PhoneNumber:      number.PhoneNumber,
		Provider:         provider,
		ProviderNumberID: number.ProviderNumberID,
		FriendlyName:     number.FriendlyName,
		// Always encode an empty JSON array rather than null. Some carriers,
		// including Telnyx, omit capabilities when no feature metadata is
		// available, and the panel treats this field as a collection.
		Capabilities:        append([]string{}, number.Capabilities...),
		CarrierStatus:       number.CarrierStatus,
		RouteStatus:         "not_configured",
		VoiceWebhookStatus:  webhookNotConfigured,
		StatusCallbackState: webhookNotConfigured,
		RoutingHealth:       "not_configured",
		Outbound:            carrierOutboundReady(),
	}
	if route == nil {
		return view
	}
	view.Route = &connectedRouteView{
		ID:                  route.ID,
		AgentID:             route.AgentID,
		AgentName:           agentName(route.AgentID),
		Enabled:             route.Enabled,
		AnswerMode:          firstNonEmpty(route.AnswerMode, answerModeAgent),
		Voice:               route.AutoVoice,
		RecordingMode:       firstNonEmpty(route.RecordingMode, recordingModeInherit),
		Transport:           firstNonEmpty(route.InboundTransport, inboundTransportProgrammable),
		TransportConfigured: route.TransportConfig != "",
	}
	if provider == "telnyx" && route.InboundTransport == inboundTransportSIPDirect {
		view.Route.ExternalForwardingApplication = telnyxRouteApplicationID(route, "")
	}
	if !route.Enabled {
		view.RouteStatus = "disabled"
		view.VoiceWebhookStatus = webhookDisabled
		view.StatusCallbackState = webhookDisabled
		view.RoutingHealth = "disabled"
		return view
	}
	view.RouteStatus = "enabled"
	if route.InboundTransport == inboundTransportSIPDirect {
		view.StatusCallbackState = webhookNotApplicable
		switch {
		case a.directSIPGateway() == nil:
			view.VoiceWebhookStatus = webhookMissing
			view.RoutingHealth = "degraded"
			view.HealthMessage = "The direct SIP listener is not running."
		case route.TransportConfig == "":
			view.VoiceWebhookStatus = webhookNotConfigured
			view.RoutingHealth = "degraded"
			view.HealthMessage = "Direct SIP is selected but carrier routing has not been applied."
		default:
			var config directSIPProviderConfig
			if json.Unmarshal([]byte(route.TransportConfig), &config) != nil || config.Provider != provider {
				view.VoiceWebhookStatus = webhookMismatch
				view.RoutingHealth = "degraded"
				view.HealthMessage = "The saved direct SIP carrier configuration is invalid."
				return view
			}
			expectedConnection := config.TrunkID
			if provider == "telnyx" {
				expectedConnection = config.FQDNConnectionID
			}
			switch {
			case number.CarrierStatus == "not_found":
				view.VoiceWebhookStatus = webhookMissing
				view.RoutingHealth = "degraded"
				view.HealthMessage = "The routed number was not found in the carrier account."
			case number.ConnectionID == "":
				view.VoiceWebhookStatus = webhookUnknown
				view.RoutingHealth = "unverified"
				view.HealthMessage = "Direct SIP is configured, but the carrier number response did not expose its current connection."
			case number.ConnectionID != expectedConnection:
				view.VoiceWebhookStatus = webhookMismatch
				view.RoutingHealth = "degraded"
				view.HealthMessage = "The carrier number is assigned to a different SIP connection."
			default:
				view.VoiceWebhookStatus = routingDirectSIP
				view.RoutingHealth = "healthy"
				view.HealthMessage = "Carrier calls are routed to the Telephony SIP gateway."
			}
		}
		return view
	}
	view.VoiceWebhookStatus, view.StatusCallbackState, view.HealthMessage = a.routeWebhookHealth(ctx, provider, number, *route, loaders...)
	switch {
	case view.VoiceWebhookStatus == webhookConfigured && view.StatusCallbackState == webhookConfigured:
		view.RoutingHealth = "healthy"
	case view.VoiceWebhookStatus == webhookUnknown || view.StatusCallbackState == webhookUnknown:
		view.RoutingHealth = "unverified"
	default:
		view.RoutingHealth = "degraded"
	}
	return view
}

func (a *App) routeWebhookHealth(ctx *sdk.AppCtx, provider string, number ownedNumber, route routeRow, loaders ...*inventoryReadSession) (string, string, string) {
	var loader *inventoryReadSession
	if len(loaders) > 0 {
		loader = loaders[0]
	}
	read := func(tool string, input map[string]any) ([]byte, error) {
		if loader != nil && loader.provider.ConnID == route.CarrierConnectionID {
			return loader.read(tool, input)
		}
		return executeCarrierTool(ctx, route.CarrierConnectionID, tool, input)
	}
	switch provider {
	case "twilio":
		return webhookURLState(number.VoiceURL, a.inboundRouteURL(route), number.VoiceMethod),
			webhookURLState(number.StatusCallback, a.twilioRouteStatusURL(route), number.StatusMethod), ""
	case "telnyx":
		validKey := false
		if loader != nil && loader.provider.ConnID == route.CarrierConnectionID {
			validKey = loader.publicKeyValid
		} else {
			creds, err := ctx.PlatformAPI().GetConnectionCredentials(route.CarrierConnectionID)
			if err != nil {
				return webhookUnknown, webhookUnknown, "Could not verify the Telnyx webhook signing key."
			}
			publicKey, keyErr := decodeTelnyxSignatureValue(strings.TrimSpace(creds.Fields["public_key"]))
			validKey = keyErr == nil && len(publicKey) == ed25519.PublicKeySize
		}
		if !validKey {
			return webhookMissing, webhookMissing, "A valid Telnyx webhook public key is required before this route can receive calls."
		}
		var config telnyxRouteConfig
		if json.Unmarshal([]byte(route.PreviousVoiceURL), &config) != nil || config.ApplicationID == "" {
			return webhookMissing, webhookMissing, "Telephony has no saved Telnyx application for this route."
		}
		if number.ConnectionID == "" {
			return webhookMissing, webhookUnknown, "The Telnyx number is not assigned to a voice application."
		}
		if number.ConnectionID != config.ApplicationID {
			return webhookMismatch, webhookMismatch, "The Telnyx number is assigned to a different voice application."
		}
		raw, err := read("get_call_control_application", map[string]any{"id": config.ApplicationID})
		switch carrierErrorStatus(err) {
		case 0:
		case 404:
			return webhookUnknown, webhookUnknown, fmt.Sprintf("Telnyx Call Control application %s no longer exists. Apply carrier routing to this number again.", config.ApplicationID)
		case 429:
			return webhookUnknown, webhookUnknown, "Telnyx rate-limited the application check, so routing is not verified yet. Refresh in a moment."
		}
		if err != nil {
			return webhookUnknown, webhookUnknown, "Could not verify the Telnyx application."
		}
		response, err := telnyxResponse(raw)
		if err != nil {
			return webhookUnknown, webhookUnknown, "Could not decode the Telnyx application."
		}
		webhook := stringValue(telnyxDataMap(response)["webhook_event_url"])
		state := webhookURLState(webhook, a.inboundRouteURL(route), "")
		return state, state, ""
	case "plivo":
		var config plivoRouteConfig
		if json.Unmarshal([]byte(route.PreviousVoiceURL), &config) != nil || config.ApplicationID == "" {
			return webhookMissing, webhookMissing, "Telephony has no saved Plivo application for this route."
		}
		if number.ApplicationID == "" {
			return webhookMissing, webhookMissing, "The Plivo number is not assigned to a voice application."
		}
		if number.ApplicationID != config.ApplicationID {
			return webhookMismatch, webhookMismatch, "The Plivo number is assigned to a different voice application."
		}
		raw, err := read("get_application", map[string]any{"app_id": config.ApplicationID})
		if err != nil {
			return webhookUnknown, webhookUnknown, "Could not verify the Plivo application."
		}
		var application map[string]any
		if json.Unmarshal(raw, &application) != nil {
			return webhookUnknown, webhookUnknown, "Could not decode the Plivo application."
		}
		return webhookURLState(stringValue(application["answer_url"]), plivoReliableCallbackURL(a.inboundRouteURL(route)), stringValue(application["answer_method"])),
			webhookURLState(stringValue(application["hangup_url"]), plivoReliableCallbackURL(a.plivoRouteStatusURL(route)), stringValue(application["hangup_method"])), ""
	default:
		return webhookUnsupported, webhookUnsupported, "Inbound route verification is not supported for this provider."
	}
}

func webhookURLState(actual, expected, method string) string {
	actual = strings.TrimSpace(actual)
	if actual == "" {
		return webhookMissing
	}
	if actual != strings.TrimSpace(expected) {
		return webhookMismatch
	}
	method = strings.ToUpper(strings.TrimSpace(method))
	if method != "" && method != "POST" {
		return webhookMismatch
	}
	return webhookConfigured
}

func currentRoutesByNumber(routes []routeRow) []routeRow {
	out := make([]routeRow, 0, len(routes))
	seen := make(map[string]bool)
	for _, route := range routes {
		key := compactPhoneNumber(route.PhoneNumber)
		if key == "" {
			key = strings.TrimSpace(route.PhoneNumberSID)
		}
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, route)
	}
	return out
}

func normalizedOwnedPhone(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.HasPrefix(value, "+") {
		return value
	}
	digits := compactPhoneNumber(value)
	if digits == "" {
		return value
	}
	return "+" + digits
}

func normalizedCapabilities(value any) []string {
	out := make([]string, 0)
	switch typed := value.(type) {
	case map[string]any:
		for name, enabled := range typed {
			if boolValue(enabled) {
				out = appendUnique(out, strings.ToLower(strings.TrimSpace(name)))
			}
		}
	case []any:
		for _, item := range typed {
			if object, ok := item.(map[string]any); ok {
				out = appendUnique(out, strings.ToLower(firstNonEmpty(stringValue(object["name"]), stringValue(object["type"]))))
				continue
			}
			out = appendUnique(out, strings.ToLower(strings.TrimSpace(stringValue(item))))
		}
	case []string:
		for _, item := range typed {
			out = appendUnique(out, strings.ToLower(strings.TrimSpace(item)))
		}
	case string:
		for _, item := range strings.Split(typed, ",") {
			out = appendUnique(out, strings.ToLower(strings.TrimSpace(item)))
		}
	}
	sort.Strings(out)
	return out
}

func appendUnique(values []string, value string) []string {
	if value == "" || containsString(values, value) {
		return values
	}
	return append(values, value)
}

func anyList(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	case []map[string]any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out
	default:
		return nil
	}
}

func nestedString(value any, key string) string {
	object, _ := value.(map[string]any)
	return stringValue(object[key])
}

func boolValue(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		parsed, _ := strconv.ParseBool(strings.TrimSpace(typed))
		return parsed
	case float64:
		return typed != 0
	case int:
		return typed != 0
	default:
		return false
	}
}

func (c *callsDB) listRoutesForProjectConnection(project string, connectionID int64) ([]routeRow, error) {
	rows, err := c.db.Query(`SELECT id, project_id, carrier_slug, carrier_connection_id, phone_number,
	        phone_number_sid, agent_id, enabled, hold_prompt, timeout_sec,
	        COALESCE(answer_mode,'agent'), COALESCE(auto_directive,''), COALESCE(auto_voice,''),
	        COALESCE(auto_greeting,''), secret,
	        COALESCE(previous_voice_url,''), COALESCE(previous_status_callback,''), created_at, updated_at,
	        COALESCE(recording_mode,'inherit'), COALESCE(inbound_transport,'programmable_websocket'),
	        COALESCE(transport_config,''),outbound_application_id
	        FROM inbound_routes
	        WHERE project_id = ? AND carrier_connection_id = ?
	        ORDER BY enabled DESC, updated_at DESC`, project, connectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []routeRow
	for rows.Next() {
		var route routeRow
		var enabled int
		if err := rows.Scan(&route.ID, &route.ProjectID, &route.CarrierSlug, &route.CarrierConnectionID, &route.PhoneNumber,
			&route.PhoneNumberSID, &route.AgentID, &enabled, &route.HoldPrompt, &route.TimeoutSec,
			&route.AnswerMode, &route.AutoDirective, &route.AutoVoice, &route.AutoGreeting, &route.Secret,
			&route.PreviousVoiceURL, &route.PreviousStatusCallback, &route.CreatedAt, &route.UpdatedAt, &route.RecordingMode,
			&route.InboundTransport, &route.TransportConfig, &route.OutboundApplicationID); err != nil {
			return nil, err
		}
		route.Enabled = enabled != 0
		out = append(out, route)
	}
	return out, rows.Err()
}

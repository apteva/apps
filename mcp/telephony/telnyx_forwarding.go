package main

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func (a *App) toolExternalForwarding(c context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	if err := requirePlatformPolicyCaller(c); err != nil {
		return mcpError(err.Error()), nil
	}
	result, err := a.externalForwarding(ctx, args)
	if err != nil {
		return mcpError(err.Error()), nil
	}
	return result, nil
}

// Verify an application on this account. Never patch a legacy or shared
// application: other lines may depend on its webhook or calling policy.
func forwardingApplication(ctx *sdk.AppCtx, connection int64, id string) (map[string]any, error) {
	raw, err := executeCarrierTool(ctx, connection, "get_call_control_application", map[string]any{"id": id})
	if err != nil {
		if carrierErrorStatus(err) == 404 {
			return nil, nil
		}
		return nil, errors.New("could not verify the Telnyx application. Check account permissions and retry")
	}
	response, err := telnyxResponse(raw)
	if err != nil {
		return nil, err
	}
	app := telnyxDataMap(response)
	if stringValue(app["id"]) != id {
		return nil, errors.New("Telnyx returned a different application. Verify the carrier account")
	}
	return app, nil
}

func forwardingProfile(app map[string]any) string {
	outbound, _ := app["outbound"].(map[string]any)
	return stringValue(outbound["outbound_voice_profile_id"])
}

// An exact, route-specific name and webhook distinguish our application from
// customer-owned resources. Incomplete listings must not trigger creation.
func findForwardingApplication(ctx *sdk.AppCtx, connection int64, name, webhook string) (string, error) {
	id := ""
	for page := 1; page <= maxOwnedNumberPages; page++ {
		raw, err := executeCarrierTool(ctx, connection, "list_call_control_applications", map[string]any{"filter[application_name][contains]": name, "page[number]": page, "page[size]": 100})
		if err != nil {
			return "", errors.New("cannot list Telnyx Call Control applications. Check the carrier connection and retry")
		}
		response, err := telnyxResponse(raw)
		if err != nil {
			return "", err
		}
		values, ok := response["data"].([]any)
		if !ok {
			return "", errors.New("incomplete Telnyx application list. Retry before provisioning")
		}
		for _, v := range values {
			entry, ok := v.(map[string]any)
			if !ok || stringValue(entry["application_name"]) == "" {
				return "", errors.New("Telnyx returned an application without a name. Check the application list")
			}
			if stringValue(entry["application_name"]) != name {
				continue
			}
			candidate := stringValue(entry["id"])
			if !validProviderResourceID(candidate) || id != "" || stringValue(entry["webhook_event_url"]) != webhook {
				return "", fmt.Errorf("conflicting Telnyx application %q. Check its webhook and remove name conflicts before retrying", name)
			}
			id = candidate
		}
		meta, _ := response["meta"].(map[string]any)
		pages := intValue(meta["total_pages"])
		if pages > 0 && page >= pages || pages == 0 && len(values) < 100 {
			return id, nil
		}
		if len(values) == 0 {
			break
		}
	}
	return "", errors.New("Telnyx application list incomplete. Retry before provisioning")
}

func (a *App) externalForwarding(ctx *sdk.AppCtx, args map[string]any) (map[string]any, error) {
	routeID := strings.TrimSpace(strArg(args, "route_id", ""))
	// Serialize with transport changes on this line, never with media or
	// answering. A second local apply can simply verify the committed result.
	unlock := lockRoutingCall("transport:" + routeID)
	defer unlock()
	r, err := a.routeForCaller(ctx, routeID, 0)
	if err != nil {
		return nil, err
	}
	if r.CarrierSlug != "telnyx" || r.InboundTransport != inboundTransportSIPDirect || !r.Enabled || r.ProjectID == "" {
		return nil, errors.New("choose an enabled Telnyx direct SIP route")
	}
	if err = a.checkInboundAdmission(r); err != nil {
		return nil, err
	}
	provider, err := a.numberProviderByID(ctx, r.CarrierConnectionID)
	if err != nil {
		return nil, err
	}
	if provider.Slug != "telnyx" {
		return nil, errors.New("the route's carrier connection is no longer Telnyx")
	}
	key, err := decodeTelnyxSignatureValue(strings.TrimSpace(provider.Fields["public_key"]))
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, errors.New("configure the Telnyx webhook public key on this carrier account first")
	}
	webhook := a.inboundRouteURL(*r) + "&outbound_only=1"
	if u, e := url.Parse(webhook); e != nil || u.Scheme != "https" || u.Host == "" || r.Secret == "" {
		return nil, errors.New("configure public HTTPS callbacks and a route secret first")
	}
	phoneID, assigned, err := a.findTelnyxPhoneNumber(ctx, r)
	if err != nil || phoneID == "" || r.PhoneNumberSID != "" && phoneID != r.PhoneNumberSID {
		return nil, errors.New("cannot verify number ownership on this Telnyx account. Refresh connected numbers")
	}
	profiles, err := listTelnyxOutboundProfiles(ctx, r.CarrierConnectionID)
	if err != nil {
		return nil, err
	}
	enabled := enabledOutboundProfiles(profiles)
	allowed := func(id string) bool {
		for _, p := range enabled {
			if p.ID == id {
				return true
			}
		}
		return false
	}
	profile := strings.TrimSpace(strArg(args, "profile_id", ""))
	if profile != "" && !allowed(profile) {
		return nil, errors.New("select an enabled outbound voice profile on this Telnyx account")
	}
	id := telnyxRouteApplicationID(r, "")
	result := map[string]any{"route_id": r.ID, "ready": false, "profiles": enabled, "recommended_profile_id": soleEnabledOutboundProfileID(profiles)}
	if id != "" && id != assigned {
		app, err := forwardingApplication(ctx, r.CarrierConnectionID, id)
		if err != nil {
			return nil, err
		}
		if app != nil {
			if !boolValue(app["active"]) {
				return nil, fmt.Errorf("enable Telnyx Call Control application %s before forwarding", id)
			}
			if !allowed(forwardingProfile(app)) {
				return nil, fmt.Errorf("assign an enabled outbound voice profile to Telnyx application %s and retry", id)
			}
			if r.OutboundApplicationID != "" && stringValue(app["webhook_event_url"]) != webhook {
				return nil, fmt.Errorf("verify the webhook for Telnyx outbound application %s before forwarding", id)
			}
			if profile != "" && profile != forwardingProfile(app) {
				return nil, errors.New("application already uses a different profile. Check the outbound policy before changing it")
			}
			result["ready"], result["application_id"], result["profile_id"] = true, id, forwardingProfile(app)
			return result, nil
		}
	}
	if len(enabled) == 0 {
		return nil, errors.New("enable a Telnyx outbound voice profile with the required destinations first")
	}
	name := "Apteva outbound " + r.ID
	var pendingName, pendingProfile string
	err = ctx.AppDB().QueryRow(`SELECT application_name,profile_id FROM telnyx_forward_provisioning WHERE route_id=?`, r.ID).Scan(&pendingName, &pendingProfile)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil {
		if pendingName != name || !allowed(pendingProfile) || (profile != "" && profile != pendingProfile) {
			return nil, fmt.Errorf("check pending Telnyx application %q and retry with its enabled profile %s", pendingName, pendingProfile)
		}
		profile = pendingProfile
		result["recommended_profile_id"] = profile
	}
	if !boolArg(args, "apply", false) {
		return result, nil
	}
	if profile == "" {
		profile = soleEnabledOutboundProfileID(profiles)
	}
	if profile == "" {
		return nil, errors.New("choose an outbound voice profile for this number")
	}
	id, err = findForwardingApplication(ctx, r.CarrierConnectionID, name, webhook)
	if err != nil {
		return nil, err
	}
	if id == "" {
		// A durable claim prevents concurrent instances, timeouts and restarts
		// from placing a second create. Never hold a SQLite lock across HTTP.
		claim, err := ctx.AppDB().Exec(`INSERT OR IGNORE INTO telnyx_forward_provisioning(route_id,application_name,profile_id)
  SELECT id,?,? FROM inbound_routes WHERE id=? AND project_id=? AND carrier_connection_id=? AND enabled=1 AND inbound_transport='sip_direct' AND outbound_application_id=?
  AND NOT EXISTS(SELECT 1 FROM carrier_binding_drains WHERE connection_id=?)`, name, profile, r.ID, r.ProjectID, r.CarrierConnectionID, r.OutboundApplicationID, r.CarrierConnectionID)
		if err != nil {
			return nil, err
		}
		if n, _ := claim.RowsAffected(); n != 1 {
			return nil, fmt.Errorf("setup is pending or the route changed. Check %q in Telnyx and retry to reconcile", name)
		}
		raw, createErr := executeCarrierTool(ctx, r.CarrierConnectionID, "create_call_control_application", map[string]any{
			"application_name": name, "webhook_event_url": webhook, "active": true, "webhook_api_version": "2", "webhook_timeout_secs": 5,
			"outbound": map[string]any{"outbound_voice_profile_id": profile},
		})
		if createErr != nil {
			if numberPurchaseDefinitivelyRejected(createErr) {
				_, err = ctx.AppDB().Exec("DELETE FROM telnyx_forward_provisioning WHERE route_id=?", r.ID)
				if err != nil {
					return nil, err
				}
				return nil, errors.New("Telnyx rejected application creation. Check the profile and account permissions before retrying")
			}
			return nil, fmt.Errorf("creation outcome unknown. Check %q in Telnyx and retry to reconcile", name)
		}
		response, err := telnyxResponse(raw)
		if err != nil {
			return nil, err
		}
		id = stringValue(telnyxDataMap(response)["id"])
	}
	if !validProviderResourceID(id) || id == assigned {
		return nil, errors.New("Telnyx did not return a separate outbound application. Check the application list before retrying")
	}
	app, err := forwardingApplication(ctx, r.CarrierConnectionID, id)
	if err != nil {
		return nil, err
	}
	if app == nil || stringValue(app["application_name"]) != name || stringValue(app["webhook_event_url"]) != webhook || !boolValue(app["active"]) || forwardingProfile(app) != profile {
		return nil, fmt.Errorf("could not verify %q. Check its active state, webhook and outbound profile %s, then retry", name, profile)
	}
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	saved, err := tx.Exec(`UPDATE inbound_routes SET outbound_application_id=?,updated_at=?
 WHERE id=? AND project_id=? AND carrier_connection_id=? AND carrier_slug='telnyx' AND phone_number=? AND enabled=1 AND inbound_transport='sip_direct'
 AND secret=? AND previous_voice_url=? AND transport_config=? AND phone_number_sid=? AND outbound_application_id IN (?,?)
 AND NOT EXISTS(SELECT 1 FROM carrier_binding_drains WHERE connection_id=?)`,
		id, time.Now().UTC().Format(time.RFC3339), r.ID, r.ProjectID, r.CarrierConnectionID, r.PhoneNumber, r.Secret, r.PreviousVoiceURL, r.TransportConfig, r.PhoneNumberSID, r.OutboundApplicationID, id, r.CarrierConnectionID)
	if err != nil {
		return nil, err
	}
	if n, _ := saved.RowsAffected(); n != 1 {
		return nil, errors.New("route changed during setup. Refresh the number and retry")
	}
	if _, err = tx.Exec("DELETE FROM telnyx_forward_provisioning WHERE route_id=?", r.ID); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	a.inventoryReads.invalidate()
	result["ready"], result["application_id"], result["profile_id"] = true, id, profile
	return result, nil
}

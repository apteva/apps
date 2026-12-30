package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

var errIVRUnavailable = errors.New("IVR unavailable")

// One local number per country. Keep these controls separate from carrier
// admission and the normal flow assignment, including during republishing.
func (a *App) ivrSafety(r *routeRow) (paused bool, fallback string, err error) {
	err = a.db().db.QueryRow("SELECT ivr_paused,ivr_fallback_version FROM inbound_routes WHERE project_id=? AND id=?", r.ProjectID, r.ID).Scan(&paused, &fallback)
	return
}

func (a *App) toolIVRSafety(caller context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	if requirePlatformPolicyCaller(caller) != nil {
		return mcpError("IVR safety requires a platform principal"), nil
	}
	id := strings.TrimSpace(strArg(args, "route_id", ""))
	unlock := lockRoutingCall("transport:" + id)
	defer unlock()
	r, err := a.routeForCaller(ctx, id, 0)
	if err != nil {
		return mcpError(err.Error()), nil
	}
	if r.InboundTransport != inboundTransportSIPDirect {
		return mcpError("requires a direct SIP route"), nil
	}
	a.admissionMu.Lock()
	defer a.admissionMu.Unlock()
	paused, fallback, err := a.ivrSafety(r)
	if err != nil {
		return mcpError(err.Error()), nil
	}
	_, changePause := args["paused"]
	_, changeFallback := args["fallback_version_id"]
	if changePause {
		v, ok := args["paused"].(bool)
		if !ok {
			return mcpError("paused must be a boolean"), nil
		}
		paused = v
	}
	if changeFallback {
		v, ok := args["fallback_version_id"].(string)
		if !ok {
			return mcpError("fallback_version_id must be a string"), nil
		}
		fallback = strings.TrimSpace(v)
		if fallback != "" {
			if _, _, err = a.staffedFallback(r, fallback, ""); err != nil {
				return mcpError(err.Error()), nil
			}
		}
	}
	if changePause || changeFallback {
		res, err := a.db().db.Exec("UPDATE inbound_routes SET ivr_paused=?,ivr_fallback_version=? WHERE project_id=? AND id=? AND inbound_transport=?", paused, fallback, r.ProjectID, r.ID, inboundTransportSIPDirect)
		if err != nil {
			return mcpError(err.Error()), nil
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return mcpError("SIP route changed"), nil
		}
	}
	return map[string]any{"route_id": r.ID, "phone_number": r.PhoneNumber, "paused": paused, "fallback_version_id": fallback}, nil
}

// Only a published, single browser destination is eligible. A pause must
// never send the caller back through a partner or another routing function.
func (a *App) staffedFallback(r *routeRow, id, from string) (*routeRow, *inboundRoutingPlan, error) {
	v, err := a.findRoutingVersion(r.ProjectID, id)
	if err != nil {
		return nil, nil, err
	}
	if v == nil {
		return nil, nil, errors.New("fallback version unavailable")
	}
	def, err := parseRoutingDefinition(v.Definition)
	if err != nil {
		return nil, nil, err
	}
	if len(def.Nodes) != 1 || def.Nodes[0].Type != "destination" || def.Entry != def.Nodes[0].ID {
		return nil, nil, errors.New("fallback requires one browser destination")
	}
	dest := def.Destinations[routingConfigString(def.Nodes[0].Config, "destination_id")]
	if dest.Kind != "browser" || !dest.Enabled {
		return nil, nil, errors.New("fallback must be an enabled browser destination")
	}
	alt := *r
	alt.FlowID, alt.PublishedFlowVersionID = v.FlowID, v.ID
	alt.AgentID = 0
	plan, err := a.resolveInboundRoutingPlan(&alt, from, nil)
	if err != nil {
		return nil, nil, err
	}
	if plan == nil || plan.DestinationID != dest.ID || plan.AnswerMode != answerModeHumanBrowser || plan.AgentID != 0 {
		return nil, nil, errIVRUnavailable
	}
	return &alt, plan, nil
}

func (a *App) initialRoutingPlan(r *routeRow, from string) (*inboundRoutingPlan, error) {
	if r.InboundTransport != inboundTransportSIPDirect {
		return a.resolveInboundRoutingPlan(r, from, nil)
	}
	paused, fallback, err := a.ivrSafety(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errIVRUnavailable, err)
	}
	if !paused {
		if r.PublishedFlowVersionID == "" && r.FlowID == "" && fallback == "" {
			return nil, nil
		}
		if err = a.validatePublishedFlowForInboundRoute(r); err == nil {
			var plan *inboundRoutingPlan
			plan, err = a.resolveInboundRoutingPlan(r, from, nil)
			if err == nil && plan != nil {
				return plan, nil
			}
		}
	}
	if fallback != "" {
		alt, plan, e := a.staffedFallback(r, fallback, from)
		if e == nil {
			*r = *alt
			return plan, nil
		}
		err = e
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errIVRUnavailable, err)
	}
	return nil, errIVRUnavailable
}

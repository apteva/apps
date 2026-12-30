package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// forwardLeg is one outside call placed for a caller. It belongs to a ring
// offer (a flow step, a ring group or a queue) or to a transfer.
type forwardLeg struct {
	OfferID, TransferID             string
	DestinationID, Kind, ConfigJSON string
	Deadline                        time.Time
}

// forwardSetupError is a line that cannot place outside calls as configured.
type forwardSetupError struct{ Message string }

func (e *forwardSetupError) Error() string { return e.Message }

const forwardCallerIDRefused = "caller_id_refused"

// dialedNothing reports whether a failed dial certainly placed no call: the
// carrier refused the request, or the request was never sent. A timeout or a
// transport error is neither: the carrier may have placed the call, and
// dialing again could ring the same phone twice.
func dialedNothing(err error) bool {
	var unsent *notDialedError
	if errors.As(err, &unsent) {
		return true
	}
	status := carrierErrorStatus(err)
	return status >= 400 && status < 500 && status != http.StatusRequestTimeout && status != http.StatusTooManyRequests
}

// forwardRefusedAfterDial reports whether an outside leg that showed the
// caller's number was refused by the carrier after the request was accepted:
// it failed unanswered with a SIP 403, or with no SIP code within moments of
// being placed. A phone that rang and was declined is not a refusal. It is
// meant for a leg whose dial request returned (status ringing): a failure of
// the request itself is judged by dialedNothing.
func forwardRefusedAfterDial(child *callRow) bool {
	if child.Status != "failed" || child.AnsweredAt != "" {
		return false
	}
	if child.TerminationCode != "" {
		return child.TerminationCode == "403"
	}
	started, err := time.Parse(time.RFC3339Nano, child.PlacedAt)
	ended, e := time.Parse(time.RFC3339Nano, firstNonEmpty(child.EndedAt, child.UpdatedAt))
	return err == nil && e == nil && ended.Sub(started) < 5*time.Second
}

// forwardNumbers returns the company number of a call and the number of the
// person on its other end.
func forwardNumbers(parent *callRow) (line, caller string) {
	if parent.Direction == "outbound" {
		return parent.FromNumber, parent.ToNumber
	}
	return parent.ToNumber, parent.FromNumber
}

// forwardRoute is the route an outside call for parent goes out on. A direct
// SIP call uses the route as it was when the call arrived.
func (a *App) forwardRoute(parent *callRow) (*routeRow, error) {
	route, err := a.db().findRoute(parent.RouteID)
	if a.callUsesDirectSIP(parent) {
		var raw string
		e := a.db().db.QueryRow(`SELECT context_json FROM call_route_executions WHERE call_id=? AND project_id=?`, parent.ID, parent.ProjectID).Scan(&raw)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
		if raw != "" {
			var snapshot routingExecutionContext
			if json.Unmarshal([]byte(raw), &snapshot) != nil || snapshot.Route.ID != parent.RouteID || snapshot.Route.CarrierConnectionID != parent.CarrierConnectionID || snapshot.Route.CarrierSlug != parent.CarrierSlug {
				return nil, errors.New("ring route snapshot unavailable")
			}
			return &snapshot.Route, nil
		}
	}
	if err != nil || route == nil {
		return nil, firstError(err, errors.New("ring route unavailable"))
	}
	return route, nil
}

// telnyxForwardConnection is the Telnyx application outside calls of a route
// are placed through. A direct SIP line needs a programmable application next
// to its SIP connection.
func telnyxForwardConnection(route *routeRow) (string, error) {
	id := telnyxRouteApplicationID(route, "")
	if id == "" && route.InboundTransport == inboundTransportSIPDirect {
		return "", &forwardSetupError{Message: "open Numbers and choose Configure external forwarding for this Telnyx SIP line"}
	}
	if id == "" && route.PreviousVoiceURL != "" && !json.Valid([]byte(route.PreviousVoiceURL)) {
		return "", errors.New("invalid saved Telnyx application configuration")
	}
	return id, nil
}

// forwardCarrier picks how an outside call is placed and which number it
// shows. Calls use the inbound number's provider and an owned caller ID: a
// team member cannot substitute another project's integration or an arbitrary
// number. The caller's own number is shown only where the carrier ties the
// outside call to the live inbound call.
func (a *App) forwardCarrier(ctx *sdk.AppCtx, parent *callRow, settings forwardSettings, line, caller string, companyOnly bool) (carrierAdapter, string, error) {
	fields := map[string]string{}
	if parent.CarrierSlug == "didww" {
		credentials, err := ctx.PlatformAPI().GetConnectionCredentials(parent.CarrierConnectionID)
		if err != nil || credentials == nil || credentials.Slug != parent.CarrierSlug {
			return nil, "", firstError(err, errors.New("outbound SIP credentials unavailable"))
		}
		fields = credentials.Fields
	}
	showCaller := settings.showsCaller() && !companyOnly && parent.Direction == "inbound" && validE164(caller) && caller != line
	if parent.CarrierSlug == "telnyx" {
		route, err := a.forwardRoute(parent)
		if err != nil {
			return nil, "", err
		}
		if showCaller && a.callUsesDirectSIP(parent) {
			// A SIP line shows the caller's number on its own trunk: the
			// Diversion header names our number (see startSIPOutbound).
			if carrier := a.forwardSIPTrunk(ctx, parent, line); carrier != nil {
				return carrier, caller, nil
			}
		}
		connection, err := telnyxForwardConnection(route)
		if err != nil {
			return nil, "", err
		}
		fields["connection_id"] = connection
		if showCaller && !a.callUsesDirectSIP(parent) && parent.CarrierSID != "" {
			// Telnyx accepts the caller's number on a call linked to the
			// inbound call it forwards.
			fields["link_to"] = parent.CarrierSID
			carrier, err := a.carrierForSlug(parent.CarrierSlug, parent.CarrierConnectionID, fields)
			return carrier, caller, err
		}
	}
	carrier, err := a.carrierForSlug(parent.CarrierSlug, parent.CarrierConnectionID, fields)
	return carrier, line, err
}

// forwardSIPTrunk is the line's own SIP trunk for outgoing calls, or nil when
// it has none.
func (a *App) forwardSIPTrunk(ctx *sdk.AppCtx, parent *callRow, line string) carrierAdapter {
	if ctx.PlatformAPI() == nil {
		return nil
	}
	credentials, err := ctx.PlatformAPI().GetConnectionCredentials(parent.CarrierConnectionID)
	if err != nil || credentials == nil {
		return nil
	}
	bound := &sdk.BoundIntegration{ConnectionID: parent.CarrierConnectionID, AppSlug: parent.CarrierSlug}
	resolved, direct, err := a.resolveOutboundSIPCredentials(ctx, parent.ProjectID, bound, credentials, line)
	if err != nil || !direct || resolved == nil {
		return nil
	}
	return &sipOutboundCarrier{app: a, provider: parent.CarrierSlug, fields: resolved.Fields}
}

// placeForwardLeg places the outside call of a ring offer or a transfer. It
// is the only place outside numbers are dialed, so the project's forwarding
// rules and the number's own settings apply to every forward.
func (a *App) placeForwardLeg(ctx *sdk.AppCtx, parent *callRow, leg forwardLeg) error {
	if isTestPhoneCall(parent.ID) || sdk.CurrentEnvironmentID() != "" {
		return errTestDial
	}
	var config map[string]any
	if err := json.Unmarshal([]byte(leg.ConfigJSON), &config); err != nil {
		return err
	}
	to := routingConfigString(config, "phone_number")
	if leg.Kind == "sip" {
		to = routingConfigString(config, "uri")
	}
	if leg.Kind == "pstn" && !validE164(to) {
		return errors.New("invalid ring destination phone number")
	}
	if leg.Kind == "sip" && !validRingSIPURI(to) {
		return errors.New("invalid ring destination SIP URI")
	}
	line, caller := forwardNumbers(parent)
	if err := a.checkForwardTarget(parent.ProjectID, leg.Kind, leg.ConfigJSON, line); err != nil {
		return err
	}
	settings := forwardSettingsOf(leg.ConfigJSON)
	// A carrier that refused the caller's number rings again with ours.
	var refused int
	if err := ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM call_legs WHERE call_id=? AND destination_id=? AND error_message=?`, parent.ID, leg.DestinationID, forwardCallerIDRefused).Scan(&refused); err != nil {
		return err
	}
	carrier, from, err := a.forwardCarrier(ctx, parent, settings, line, caller, refused > 0)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	timeout := int(time.Until(leg.Deadline).Seconds())
	if timeout < 1 {
		return nil
	}
	childID := "leg_" + newPhoneCallID()
	// Insert once before the provider request. A lost response/restart does not
	// make another paid call: callbacks correlate through this durable child ID.
	var res sql.Result
	if leg.TransferID != "" {
		res, err = ctx.AppDB().Exec(`INSERT OR IGNORE INTO call_legs(id,call_id,project_id,destination_id,provider,direction,kind,status,started_at,transfer_id,shown_number) SELECT ?,?,?,?,?, 'outbound',?,'placing',?,?,?
			WHERE EXISTS(SELECT 1 FROM call_transfers t JOIN calls c ON c.id=t.call_id WHERE t.id=? AND t.status='ringing' AND c.status IN ('answered','in-progress'))
			AND NOT EXISTS(SELECT 1 FROM call_legs WHERE transfer_id<>'' AND transfer_id=? AND status NOT IN ('finished','canceled'))`,
			childID, parent.ID, parent.ProjectID, leg.DestinationID, parent.CarrierSlug, leg.Kind, ringTime(now), leg.TransferID, from, leg.TransferID, leg.TransferID)
	} else {
		res, err = ctx.AppDB().Exec(`INSERT OR IGNORE INTO call_legs(id,call_id,project_id,destination_id,provider,direction,kind,status,started_at,offer_id,shown_number) SELECT ?,?,?,?,?, 'outbound',?,'placing',?,?,? WHERE EXISTS(SELECT 1 FROM call_offers o JOIN calls c ON c.id=o.call_id WHERE o.id=? AND o.status='offered' AND o.expires_at>? AND c.status='pending')`,
			childID, parent.ID, parent.ProjectID, leg.DestinationID, parent.CarrierSlug, leg.Kind, ringTime(now), leg.OfferID, from, leg.OfferID, ringTime(now))
	}
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	key := "ring:" + leg.OfferID
	if leg.TransferID != "" {
		key = "transfer:" + leg.TransferID
	}
	if refused > 0 {
		key += ":company"
	}
	maxDuration := parent.MaxDurationSec
	if settings.MaxDurationSec > 0 && (maxDuration == 0 || settings.MaxDurationSec < maxDuration) {
		maxDuration = settings.MaxDurationSec
	}
	child := callRow{ID: childID, ThreadID: "external-" + childID, Direction: "outbound", AgentID: 0, CarrierSlug: parent.CarrierSlug, CarrierConnectionID: parent.CarrierConnectionID, CallbackSecret: newSecret(), ToNumber: to, FromNumber: from, IngressPath: "ring_group", Status: "initiated", PlacedAt: now.Format(time.RFC3339), ProjectID: parent.ProjectID, StateExpiresAt: leg.Deadline.Format(time.RFC3339), DeadlineAt: parent.DeadlineAt, MaxDurationSec: maxDuration, MediaRecoveryTimeoutSec: parent.MediaRecoveryTimeoutSec, DurationStartedAt: parent.DurationStartedAt, ConnectedDeadlineAt: parent.ConnectedDeadlineAt, PeerKind: peerKindExternal, RecordingMode: recordingModeOff, RecordingChannels: "dual", RecordingStorageMode: recordingStorageCopy, IdempotencyKey: key}
	child.AudioBridgeURL = a.peerLoopbackURL(&child)
	if leg.OfferID != "" {
		// Before the dial: a request that hangs, or a restart in the middle
		// of it, must not let a later queue round dial the number again.
		a.useQueueForward(parent.ID, leg.OfferID)
	}
	if err = a.placeOutboundLeg(ctx, carrier, &child, timeout, maxDuration, nil); err != nil {
		if leg.OfferID != "" {
			placed, e := a.db().findCall(childID)
			if dialedNothing(err) || (e == nil && placed == nil) {
				a.returnQueueForward(parent.ID, leg.OfferID)
			}
		}
		if from != line && dialedNothing(err) {
			// The call could not be placed with the caller's number and no
			// call exists. Free the offer's slot and ring again, this time
			// showing the company number. Any other error may have placed a
			// call: the leg stays attached so a late provider ID is hung up.
			if _, e := ctx.AppDB().Exec(`UPDATE call_legs SET status='finished',offer_id='',transfer_id='',error_message=?,ended_at=? WHERE id=?`, forwardCallerIDRefused, ringTime(time.Now()), childID); e != nil {
				return e
			}
			ctx.Logger().Warn("not placed with the caller's number; ringing with the company number", "call", parent.ID, "destination", leg.DestinationID, "err", err)
			return a.placeForwardLeg(ctx, parent, leg)
		}
		// A leg the carrier already reported answered keeps its status: the
		// caller may be connected to it.
		_, _ = ctx.AppDB().Exec(`UPDATE call_legs SET status='failed',error_message=? WHERE id=? AND status='placing'`, err.Error(), childID)
		if leg.OfferID != "" {
			_, _ = ctx.AppDB().Exec(`UPDATE call_offers SET status='failed',last_error=? WHERE id=? AND status='offered'`, err.Error(), leg.OfferID)
		}
		return err
	}
	_, err = ctx.AppDB().Exec(`UPDATE call_legs SET status='ringing',provider_call_id=? WHERE id=? AND status='placing'`, child.CarrierSID, childID)
	return err
}

// forwardLegOf returns the destination settings and the shown number of an
// outside leg.
func (a *App) forwardLegOf(childID string) (settings forwardSettings, parentID, destination, shown, accepted string, err error) {
	var offer, transfer, config string
	err = a.db().db.QueryRow(`SELECT call_id,destination_id,offer_id,transfer_id,shown_number,accepted_at FROM call_legs WHERE id=?`, childID).Scan(&parentID, &destination, &offer, &transfer, &shown, &accepted)
	if err != nil {
		return
	}
	if offer != "" {
		err = a.db().db.QueryRow(`SELECT config_json FROM call_offers WHERE id=?`, offer).Scan(&config)
	} else {
		err = a.db().db.QueryRow(`SELECT config_json FROM routing_destinations WHERE id=?`, destination).Scan(&config)
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return forwardSettingsOf(config), parentID, destination, shown, accepted, err
}

// forwardDiversion is the company number a forwarded SIP call names in its
// Diversion header, or "" when the call shows the company number itself.
func (a *App) forwardDiversion(child *callRow) string {
	if child == nil || child.PeerKind != peerKindExternal {
		return ""
	}
	var parentID, shown string
	if err := a.db().db.QueryRow(`SELECT call_id,shown_number FROM call_legs WHERE id=?`, child.ID).Scan(&parentID, &shown); err != nil || shown == "" {
		return ""
	}
	parent, err := a.db().findCall(parentID)
	if err != nil || parent == nil {
		return ""
	}
	line, _ := forwardNumbers(parent)
	if line == shown || !validE164(line) {
		return ""
	}
	return line
}

// forwardLateIDWait is how long a canceled outside leg waits for the provider
// ID of a dial request that had not returned when the leg was canceled. Past
// it no carrier is still ringing the request.
const forwardLateIDWait = 10 * time.Minute

// runTransferLegTick follows the outside legs of transfers. It reads nothing
// while no transfer rings and none is connected to an outside number. A
// canceled leg without a provider ID has nothing to hang up until that ID
// arrives, so it stays out of the work list until then.
func (a *App) runTransferLegTick(work context.Context, ctx *sdk.AppCtx) error {
	rows, err := ctx.AppDB().Query(`SELECT l.id,l.call_id,l.transfer_id FROM call_legs l INDEXED BY idx_call_legs_active LEFT JOIN calls child ON child.id=l.id
        LEFT JOIN calls parent ON parent.id=l.call_id
        LEFT JOIN call_transfers tr ON tr.id=l.transfer_id
		WHERE l.project_id=? AND l.status NOT IN ('finished','canceled') AND l.transfer_id<>''
		AND NOT (l.status='connected' AND COALESCE(tr.status,'')='answered' AND tr.leg_id=l.id
            AND COALESCE(parent.status,'') IN ('answered','in-progress')
            AND COALESCE(child.status,'') IN ('answered','in-progress'))
        AND (l.status<>'cancel_pending' OR COALESCE(child.carrier_sid,'')<>'' OR l.started_at<?)
		ORDER BY l.started_at,l.id`, ctx.CurrentProject(), ringTime(time.Now().Add(-forwardLateIDWait)))
	if err != nil {
		return err
	}
	type leg struct{ id, parent, transfer string }
	legs := []leg{}
	for rows.Next() {
		var l leg
		if err = rows.Scan(&l.id, &l.parent, &l.transfer); err != nil {
			rows.Close()
			return err
		}
		legs = append(legs, l)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	byCall := map[string][]leg{}
	calls := []string{}
	for _, l := range legs {
		byCall[l.parent] = append(byCall[l.parent], l)
		calls = append(calls, l.parent)
	}
	return a.forEachCall(work, ctx.CurrentProject(), calls, func(call string) {
		for _, l := range byCall[call] {
			if err := a.reconcileTransferLeg(ctx, l.id, l.parent, l.transfer); err != nil {
				ctx.Logger().Warn("reconcile transfer leg", "call", l.parent, "leg", l.id, "err", err)
			}
		}
	})
}

// hangUpOutsideLeg ends an outside call at the carrier. A carrier that no
// longer knows the call has nothing left to end.
func (a *App) hangUpOutsideLeg(ctx *sdk.AppCtx, child *callRow) error {
	carrier, err := a.carrierForRow(ctx, nil, child)
	if err != nil {
		return err
	}
	err = carrier.Hangup(ctx, child)
	if errors.Is(err, errOutboundSIPGone) {
		return nil
	}
	switch carrierErrorStatus(err) {
	case http.StatusNotFound, http.StatusGone, http.StatusUnprocessableEntity:
		return nil
	}
	return err
}

// hangUpFailedLeg ends the carrier's side of an outside call that failed here:
// a dial request can fail although the carrier placed the call.
func (a *App) hangUpFailedLeg(ctx *sdk.AppCtx, child *callRow) {
	if child.Status != "failed" || child.CarrierSID == "" {
		return
	}
	if err := a.hangUpOutsideLeg(ctx, child); err != nil {
		ctx.Logger().Warn("hang up outside leg", "leg", child.ID, "err", err)
	}
}

// reconcileTransferLeg moves a transfer's outside leg along: it connects the
// caller when the leg is answered, ends the transfer when the leg fails, and
// hangs up whichever side is left when the other ends.
func (a *App) reconcileTransferLeg(ctx *sdk.AppCtx, childID, parentID, transferID string) error {
	parent, err := a.db().findCall(parentID)
	if err != nil {
		return err
	}
	child, err := a.db().findCall(childID)
	if err != nil {
		return err
	}
	var legStatus, shown, started string
	if err = ctx.AppDB().QueryRow(`SELECT status,shown_number,started_at FROM call_legs WHERE id=?`, childID).Scan(&legStatus, &shown, &started); err != nil {
		return err
	}
	var status, answeredLeg string
	if err = ctx.AppDB().QueryRow(`SELECT status,leg_id FROM call_transfers WHERE id=?`, transferID).Scan(&status, &answeredLeg); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	ringing := status == transferRinging
	connected := status == transferAnswered && answeredLeg == childID
	// A leg this process failed to place or already canceled is over, even
	// while its transfer still rings. One that has the caller is not: its end
	// must end the caller's call too.
	local := !connected && (legStatus == "failed" || legStatus == "cancel_pending")
	over := local || parent == nil || isTerminalStatus(parent.Status) || (!ringing && !connected)
	placed, placedErr := time.Parse(time.RFC3339Nano, started)
	stale := placedErr != nil || time.Since(placed) > forwardLateIDWait
	if legStatus == "failed" && ringing {
		if t := a.transfers.find(transferID); t != nil {
			a.finishTransfer(ctx, t, transferFailed, "the outside number could not be called")
		}
	}
	if child == nil {
		// No call exists for this leg: its placement failed before one was
		// created, or it is being placed and creates the call in a moment.
		if legStatus == "failed" || (over && stale) {
			_, err = ctx.AppDB().Exec(`UPDATE call_legs SET status='canceled',ended_at=? WHERE id=?`, ringTime(time.Now()), childID)
		}
		return err
	}
	if over {
		// The caller left, the transfer ended another way, or the dial
		// failed here. A carrier that reported the end has nothing to hang
		// up. A dial request that has not returned has no provider ID yet:
		// the leg waits as cancel_pending and is hung up when the ID arrives.
		if child.CarrierSID != "" && (local || !isTerminalStatus(child.Status)) {
			if err = a.hangUpOutsideLeg(ctx, child); err != nil {
				return err
			}
		}
		if !isTerminalStatus(child.Status) {
			if err = a.db().updateStatus(child.ID, "canceled", "the transfer ended"); err != nil {
				return err
			}
			if legStatus == "placing" && child.CarrierSID != "" {
				// A SIP dial may have started its dialog between the hang-up
				// and the status above; from here on it sees the status.
				if err = a.hangUpOutsideLeg(ctx, child); err != nil {
					ctx.Logger().Warn("hang up outside leg", "leg", childID, "err", err)
				}
			}
		}
		next := "canceled"
		if child.CarrierSID == "" && !stale {
			next = "cancel_pending"
		}
		_, err = ctx.AppDB().Exec(`UPDATE call_legs SET status=?,ended_at=? WHERE id=?`, next, ringTime(time.Now()), childID)
		return err
	}
	if isTerminalStatus(child.Status) {
		if connected {
			// The person at the outside number hung up, or the dial request
			// failed after the carrier had connected the call.
			a.hangUpFailedLeg(ctx, child)
			if _, message := a.hangupCall(ctx, parent.ID, 0, parent.ProjectID, hangupActor{Initiator: terminationByTelephony, Action: "answered_leg_ended", Path: "ring_leg"}); message != "" {
				return errors.New(message)
			}
			_, err = ctx.AppDB().Exec(`UPDATE call_legs SET status='finished',ended_at=? WHERE id=?`, ringTime(time.Now()), childID)
			return err
		}
		if legStatus == "placing" {
			return nil // the dial request is still returning; it settles the leg
		}
		line, _ := forwardNumbers(parent)
		t := a.transfers.find(transferID)
		if legStatus == "ringing" && shown != "" && shown != line && t != nil && forwardRefusedAfterDial(child) {
			// The carrier refused the caller's number: ring again with ours.
			if _, err = ctx.AppDB().Exec(`UPDATE call_legs SET status='finished',transfer_id='',error_message=?,ended_at=? WHERE id=?`, forwardCallerIDRefused, ringTime(time.Now()), childID); err != nil {
				return err
			}
			dest, err := a.findRoutingDestination(parent.ProjectID, t.TargetID)
			if err == nil && dest != nil {
				err = a.placeForwardLeg(ctx, parent, forwardLeg{TransferID: transferID, DestinationID: dest.ID, Kind: dest.Kind, ConfigJSON: dest.ConfigJSON, Deadline: t.expiry()})
			}
			if err != nil || dest == nil {
				a.finishTransfer(ctx, t, transferFailed, "the outside number could not be called")
			}
			return err
		}
		if _, err = ctx.AppDB().Exec(`UPDATE call_legs SET status='finished',ended_at=? WHERE id=?`, ringTime(time.Now()), childID); err != nil {
			return err
		}
		if t != nil {
			a.finishTransfer(ctx, t, transferNoAnswer, "the outside number did not answer")
		}
		return nil
	}
	if !ringing || (child.Status != "answered" && child.Status != "in-progress") {
		return nil
	}
	if a.forwardNeedsScreening(childID) {
		if a.forwardScreeningOverdue(child) {
			return a.endForwardLeg(ctx, childID, "not_accepted")
		}
		return nil
	}
	return a.answerTransferLeg(ctx, transferID, childID)
}

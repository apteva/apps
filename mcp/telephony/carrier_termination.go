package main

import (
	"database/sql"
	"errors"
	sdk "github.com/apteva/app-sdk"
)

func carrierAnswerObserved(row *callRow) bool {
	if row.CarrierSlug == "telnyx" {
		return row.CarrierAnsweredAt != "" || row.MediaConnectedAt != ""
	}
	return row.AnsweredAt != "" || row.CarrierAnsweredAt != "" || row.MediaConnectedAt != "" || row.Status == "answered" || row.Status == "in-progress"
}

// Ending an unanswered inbound attempt is a rejection; an established call
// needs hangup. This policy applies before the burst threshold as well as after
// it, and leaves any preceding announcement to the routing executor.
//
// terminateCarrierCall is the single decision point: it selects the operation
// directly and only calls leaf operations, never rejectInboundCarrierCall. In
// 0.12.28 the two called each other when they disagreed about "answered" (a
// direct SIP call answered by Telephony itself but by no adviser) until the
// stack overflowed and the app died.
func (a *App) terminateCarrierCall(ctx *sdk.AppCtx, row *callRow) error {
	if row == nil {
		return errors.New("call unavailable")
	}
	if a.callUsesDirectSIP(row) {
		// The live dialog, not a stored timestamp, says whether SIP needs a
		// decline or a BYE.
		gateway := a.directSIPGateway()
		if gateway == nil {
			return errors.New("direct SIP gateway is not running")
		}
		return gateway.End(row)
	}
	if row.CarrierSID == "" {
		return a.terminateUnidentifiedCarrierCall(ctx, row)
	}
	if row.Direction == "inbound" && !carrierAnswerObserved(row) {
		return a.rejectUnansweredCarrierCall(ctx, row)
	}
	carrier, err := a.carrierForRow(ctx, nil, row)
	if err != nil {
		return err
	}
	return carrier.Hangup(ctx, row)
}

// errCarrierCallIDUnavailable keeps a placed-but-unidentified call retryable:
// the carrier accepted the request, so reporting success would leave it ringing.
var errCarrierCallIDUnavailable = errors.New("carrier call id is not available yet")

// A carrier request without a call id is still a live attempt. Plivo queues
// outbound calls under request_uuid until the leg exists; cancel that request.
// With no carrier identity at all nothing was placed, so there is nothing to end.
func (a *App) terminateUnidentifiedCarrierCall(ctx *sdk.AppCtx, row *callRow) error {
	if row.CarrierRequestID == "" {
		return nil
	}
	if row.CarrierSlug != "plivo" {
		return errCarrierCallIDUnavailable
	}
	_, err := executeCarrierTool(ctx, row.CarrierConnectionID, "cancel_call_request", map[string]any{
		"request_uuid": row.CarrierRequestID,
	})
	return err
}

// endLatePlacement hangs up a call the carrier placed although Telephony
// already gave it up: the placement request timed out, or the user hung up
// before the carrier named the call. The first live event for such a call is
// also the first to carry its ID. An error makes the carrier send the event
// again, and the ID stays unset until the hang-up was accepted.
func (a *App) endLatePlacement(row *callRow, update callbackUpdate) error {
	if row.Direction != "outbound" || !isTerminalStatus(row.Status) || row.CarrierSID != "" || update.CarrierSID == "" ||
		update.Status == "" || isTerminalStatus(normalizeCallStatus(update.Status)) || globalCtx == nil {
		return nil
	}
	if row.IngressPath == "ring_group" || row.CarrierSlug == "sinch" || a.callUsesDirectSIP(row) {
		// Outside legs are ended by their reconciliation, and Sinch by the
		// reply to its callback. A SIP dialog has no callback.
		return nil
	}
	// The ID may belong to a newer request that is still wanted.
	var other string
	err := a.db().db.QueryRow(`SELECT id FROM calls WHERE project_id=? AND carrier_slug=? AND carrier_sid=? AND id<>? LIMIT 1`, row.ProjectID, row.CarrierSlug, update.CarrierSID, row.ID).Scan(&other)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	placed := *row
	placed.CarrierSID = update.CarrierSID
	ctx := globalCtx.WithProject(row.ProjectID)
	if err = a.hangUpOutsideLeg(ctx, &placed); err != nil {
		ctx.Logger().Warn("late carrier call did not end", "call", row.ID, "err", err)
		return err
	}
	ctx.Logger().Info("ended a carrier call that was placed late", "call", row.ID)
	return nil
}

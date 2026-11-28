package main

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// An adviser's own dial takes priority over inbound calls that only ring them.
// Those offers are withdrawn in the transaction that gives the dial the line,
// and their calls go on routing (the next adviser or the AI fallback). A call
// the adviser has claimed, or is already on, keeps the line: the dial is busy.

const (
	phoneBusyIncomingCall = "incoming_call"
	phoneBusyOnCall       = "on_call"
	// last_error of an offer withdrawn because its adviser dialed out.
	offerWithdrawnAdviserDialing = "adviser_dialing"
	phoneBusyMessagePrefix       = "phone busy: "
)

// phoneBusyError is a dial refused because the adviser's line is taken.
type phoneBusyError struct{ Reason string }

func (e *phoneBusyError) Error() string {
	if e.Reason == phoneBusyIncomingCall {
		return phoneBusyMessagePrefix + "an incoming call is being picked up"
	}
	return phoneBusyMessagePrefix + "already on a call"
}

// phoneBusyFromCall recognizes a dial that already failed as busy, so a
// retry under the same idempotency key gets the same answer.
func phoneBusyFromCall(row *callRow) *phoneBusyError {
	if row == nil || row.Status != "failed" || !strings.HasPrefix(row.ErrorMessage, phoneBusyMessagePrefix) {
		return nil
	}
	if row.ErrorMessage == (&phoneBusyError{Reason: phoneBusyIncomingCall}).Error() {
		return &phoneBusyError{Reason: phoneBusyIncomingCall}
	}
	return &phoneBusyError{Reason: phoneBusyOnCall}
}

type withdrawnOffer struct{ ID, CallID, RunID string }

// ringingOffersTx lists the principal's offers that are still ringing,
// unanswered, on calls other than callID.
func ringingOffersTx(tx *sql.Tx, callID, project, principal string, now time.Time) ([]withdrawnOffer, error) {
	rows, err := tx.Query(`SELECT o.id,o.call_id,o.run_id FROM call_offers o JOIN calls c ON c.id=o.call_id JOIN call_ring_runs r ON r.id=o.run_id WHERE o.project_id=? AND o.capacity_principal=? AND o.status='offered' AND o.expires_at>? AND o.call_id<>? AND c.status='pending' AND r.status='ringing' ORDER BY o.offered_at,o.id`, project, principal, ringTime(now), callID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []withdrawnOffer
	for rows.Next() {
		var o withdrawnOffer
		if err = rows.Scan(&o.ID, &o.CallID, &o.RunID); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func offerCalls(offers []withdrawnOffer) int {
	calls := map[string]bool{}
	for _, o := range offers {
		calls[o.CallID] = true
	}
	return len(calls)
}

// withdrawRingingOffersTx fails the principal's ringing offers and frees the
// line they reserved. The caller advances their ring runs once the dial holds
// the line, so a queued offer to the same adviser is skipped, not re-reserved.
func withdrawRingingOffersTx(tx *sql.Tx, callID, project, principal string, now time.Time) ([]withdrawnOffer, error) {
	offers, err := ringingOffersTx(tx, callID, project, principal, now)
	if err != nil {
		return nil, err
	}
	for _, o := range offers {
		if _, err = tx.Exec(`UPDATE call_offers SET status='failed',last_error=? WHERE id=? AND status='offered'`, offerWithdrawnAdviserDialing, o.ID); err != nil {
			return nil, err
		}
		if _, err = tx.Exec(`DELETE FROM phone_capacity WHERE call_id=? AND project_id=? AND principal=? AND expires_at<>''`, o.CallID, project, principal); err != nil {
			return nil, err
		}
	}
	return offers, nil
}

// phoneBusyTx names what holds the principal's line. Ringing offers are not
// counted: a dial withdraws them.
func phoneBusyTx(tx *sql.Tx, callID, project, principal string) *phoneBusyError {
	var incoming int
	err := tx.QueryRow(`SELECT COUNT(*) FROM calls c WHERE c.project_id=? AND c.id<>? AND c.direction='inbound' AND c.status IN ('pending','answering') AND (EXISTS(SELECT 1 FROM phone_capacity p WHERE p.call_id=c.id AND p.project_id=c.project_id AND p.principal=?) OR EXISTS(SELECT 1 FROM telephony_call_owners o WHERE o.call_id=c.id AND o.principal=?)) AND NOT EXISTS(SELECT 1 FROM call_offers o WHERE o.call_id=c.id AND o.capacity_principal=? AND o.status='offered')`, project, callID, principal, principal, principal).Scan(&incoming)
	if err == nil && incoming > 0 {
		return &phoneBusyError{Reason: phoneBusyIncomingCall}
	}
	return &phoneBusyError{Reason: phoneBusyOnCall}
}

// outboundCapacityPreflight refuses a busy dial before its call row exists,
// so a busy adviser leaves no failed call behind. It writes nothing; the
// owner step decides under the same lock that takes the line.
func (a *App) outboundCapacityPreflight(row *callRow, p *phonePrincipal) error {
	c, err := a.capacityForIdentity(row.ProjectID, p.Identity)
	if err != nil || c.Limit == 0 {
		return err
	}
	tx, err := a.db().db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	limit, count, err := capacityInUseTx(tx, row.ID, row.ProjectID, c)
	if err != nil || count < limit {
		return err
	}
	principal := c.Identity.key()
	ringing, err := ringingOffersTx(tx, row.ID, row.ProjectID, principal, time.Now())
	if err != nil {
		return err
	}
	if count-offerCalls(ringing) < limit {
		return nil
	}
	return phoneBusyTx(tx, row.ID, row.ProjectID, principal)
}

// setOutboundOwner records the adviser as the owner of their own outbound
// call, withdrawing their ringing offers when those alone fill the line.
func (a *App) setOutboundOwner(row *callRow, p *phonePrincipal) error {
	c, err := a.capacityForIdentity(row.ProjectID, p.Identity)
	if err != nil {
		return err
	}
	tx, err := a.db().db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now()
	principal := c.Identity.key()
	var withdrawn []withdrawnOffer
	if c.Limit > 0 {
		limit, count, err := capacityInUseTx(tx, row.ID, row.ProjectID, c)
		if err != nil {
			return err
		}
		if count >= limit {
			if withdrawn, err = withdrawRingingOffersTx(tx, row.ID, row.ProjectID, principal, now); err != nil {
				return err
			}
		}
	}
	if err = setPhoneOwnerTx(tx, row, p, "", c); err != nil {
		if errors.Is(err, errPhoneCapacity) {
			// Rolling back keeps the offers ringing: the dial did not get the line.
			return phoneBusyTx(tx, row.ID, row.ProjectID, principal)
		}
		return err
	}
	advanced := map[string]bool{}
	for _, o := range withdrawn {
		if advanced[o.RunID] {
			continue
		}
		advanced[o.RunID] = true
		if err = advanceRingRunTx(tx, o.RunID, now); err != nil {
			return err
		}
	}
	if h := a.softphones.lookup(row.ID); h != nil {
		h.invalidateCoaching()
	}
	if err = a.db().commitCall(tx, row.ID); err != nil {
		return err
	}
	for _, o := range withdrawn {
		logSoftphone("telephony offer withdrawn for adviser dial",
			"call_id", o.CallID, "offer_id", o.ID, "outbound_call_id", row.ID, "principal", phoneHash(principal)[:16])
	}
	return nil
}

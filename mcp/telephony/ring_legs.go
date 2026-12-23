package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/gobwas/ws"
)

const peerKindExternal = "external"

// Outbound legs use the existing carrier adapters and the same 24kHz PCM
// bridge as browser calls. Only the claimed leg is connected to the caller.
func (a *App) startRingLeg(ctx *sdk.AppCtx, parent *callRow, offer ringOffer) error {
	expires, err := time.Parse(time.RFC3339Nano, offer.ExpiresAt)
	if err != nil {
		return err
	}
	err = a.placeForwardLeg(ctx, parent, forwardLeg{OfferID: offer.ID, DestinationID: offer.DestinationID, Kind: offer.Kind, ConfigJSON: offer.ConfigJSON, Deadline: expires})
	var refused *forwardRefusal
	var setup *forwardSetupError
	if errors.As(err, &refused) || errors.As(err, &setup) {
		// Nothing will ring: move on now instead of at the ring timeout.
		_, _ = ctx.AppDB().Exec(`UPDATE call_offers SET status='failed',last_error=? WHERE id=? AND status='offered'`, err.Error(), offer.ID)
	}
	return err
}

func validRingSIPURI(uri string) bool {
	if len(uri) > 512 || strings.ContainsAny(uri, "\r\n\t ") {
		return false
	}
	return (strings.HasPrefix(uri, "sip:") || strings.HasPrefix(uri, "sips:")) && strings.Contains(uri, "@")
}

func (a *App) runRingLegTick(work context.Context, ctx *sdk.AppCtx) error {
	if ctx.CurrentProject() == "" {
		return nil
	}
	// Reconcile in stable order; claims are atomic even if callbacks or another
	// worker observes two answers at the same instant.
	// Failed answer setup can reactivate sibling offers after their phone legs
	// were already canceled. Reconcile those terminal legs too so the offer
	// fails promptly instead of waiting for a phone that is no longer ringing.
	// A canceled leg without a provider ID has nothing left to reconcile until
	// its late callback supplies that ID. Exclude it from the work list
	// so uncertain requests cannot starve newly answered calls. An in-flight
	// placement is likewise picked up once its child call record exists.
	rows, err := ctx.AppDB().Query(`SELECT l.id,l.call_id,l.offer_id FROM (SELECT id FROM call_legs INDEXED BY idx_call_legs_active WHERE project_id=? AND status NOT IN ('finished','canceled') UNION SELECT legs.id FROM call_offers offers INDEXED BY idx_call_offers_call_active CROSS JOIN call_legs legs WHERE offers.project_id=? AND offers.status='offered' AND legs.offer_id=offers.id AND legs.offer_id<>'') candidates JOIN call_legs l ON l.id=candidates.id JOIN calls child ON child.id=l.id JOIN call_offers o ON o.id=l.offer_id
        JOIN calls parent ON parent.id=l.call_id
        WHERE l.project_id=?
        AND NOT (l.status='connected' AND o.status='claimed' AND parent.status IN ('answered','in-progress')
            AND child.status IN ('answered','in-progress')) AND (l.status<>'cancel_pending' OR child.carrier_sid<>'' OR o.status='offered') ORDER BY COALESCE(NULLIF(child.answered_at,''),'9999'),l.started_at,l.id`, ctx.CurrentProject(), ctx.CurrentProject(), ctx.CurrentProject())
	if err != nil {
		return err
	}
	type leg struct{ id, parent, offer string }
	legs := []leg{}
	for rows.Next() {
		var l leg
		if err = rows.Scan(&l.id, &l.parent, &l.offer); err != nil {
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
	// The legs of one caller keep their order: the first answer wins.
	byCall := map[string][]leg{}
	calls := []string{}
	for _, l := range legs {
		byCall[l.parent] = append(byCall[l.parent], l)
		calls = append(calls, l.parent)
	}
	if err = a.forEachCall(work, ctx.CurrentProject(), calls, func(call string) {
		for _, l := range byCall[call] {
			if err := a.reconcileRingLeg(ctx, l.id, l.parent, l.offer); err != nil {
				ctx.Logger().Warn("reconcile ring leg", "call", l.parent, "leg", l.id, "err", err)
			}
		}
	}); err != nil {
		return err
	}
	return a.runTransferLegTick(work, ctx)
}

func (a *App) reconcileRingLeg(ctx *sdk.AppCtx, childID, parentID, offerID string) error {
	parent, err := a.db().findCall(parentID)
	if err != nil || parent == nil {
		return err
	}
	child, err := a.db().findCall(childID)
	if err != nil {
		return err
	}
	var offerStatus, destination string
	if err = ctx.AppDB().QueryRow(`SELECT status,destination_id FROM call_offers WHERE id=?`, offerID).Scan(&offerStatus, &destination); err != nil {
		return err
	}
	if child == nil {
		return nil
	} // In-flight placement; never retry an ambiguous dial.
	if isTerminalStatus(parent.Status) || offerStatus == "canceled" || offerStatus == "expired" || offerStatus == "declined" || offerStatus == "failed" {
		if child.CarrierSID != "" { // Even a local failed placement may receive a late provider ID.
			var finished string
			_ = ctx.AppDB().QueryRow(`SELECT status FROM call_legs WHERE id=?`, childID).Scan(&finished)
			if finished != "canceled" && finished != "finished" {
				if err = a.hangUpOutsideLeg(ctx, child); err != nil {
					return err
				}
			}
		}
		if !isTerminalStatus(child.Status) {
			if err = a.db().updateStatus(child.ID, "canceled", "another destination answered or ringing ended"); err != nil {
				return err
			}
		}
		status := "canceled"
		if child.CarrierSID == "" {
			status = "cancel_pending"
		}
		_, err = ctx.AppDB().Exec(`UPDATE call_legs SET status=?,ended_at=? WHERE id=?`, status, ringTime(time.Now()), childID)
		return err
	}
	if isTerminalStatus(child.Status) {
		if offerStatus == "offered" && forwardRefusedAfterDial(child) {
			var shown, legStatus string
			_ = ctx.AppDB().QueryRow(`SELECT shown_number,status FROM call_legs WHERE id=?`, childID).Scan(&shown, &legStatus)
			if line, _ := forwardNumbers(parent); legStatus == "ringing" && shown != "" && shown != line {
				// The carrier refused the caller's number after the request was
				// accepted. Free the offer; the next tick rings with ours.
				_, err = ctx.AppDB().Exec(`UPDATE call_legs SET status='finished',offer_id='',error_message=?,ended_at=? WHERE id=?`, forwardCallerIDRefused, ringTime(time.Now()), childID)
				return err
			}
		}
		_, err = ctx.AppDB().Exec(`UPDATE call_offers SET status='failed',last_error=? WHERE id=? AND status='offered'`, child.Status, offerID)
		if err != nil {
			return err
		}
		if offerStatus == "claimed" && !isTerminalStatus(parent.Status) {
			a.hangUpFailedLeg(ctx, child)
			if _, message := a.hangupCall(ctx, parent.ID, 0, parent.ProjectID, hangupActor{Initiator: terminationByTelephony, Action: "answered_leg_ended", Path: "ring_leg"}); message != "" {
				return errors.New(message)
			}
		}
		_, err = ctx.AppDB().Exec(`UPDATE call_legs SET status='finished',ended_at=? WHERE id=?`, ringTime(time.Now()), childID)
		return err
	}
	if child.Status != "answered" && child.Status != "in-progress" {
		return nil
	}
	if offerStatus == "offered" {
		if a.forwardNeedsScreening(childID) {
			// The leg's audio socket plays the announcement and waits for the
			// accept key. This is the backstop for a socket that never came.
			if a.forwardScreeningOverdue(child) {
				return a.endForwardLeg(ctx, childID, "not_accepted")
			}
			return nil
		}
		grouped, won, err := a.db().claimRingOffer(parentID, parent.ProjectID, destination, "external", 0)
		if err != nil {
			return err
		}
		if !grouped || !won {
			return nil
		}
	}
	parent, err = a.db().findCall(parentID)
	if err != nil {
		return err
	}
	if parent.RoutingDestinationID != destination || parent.PeerKind != peerKindExternal {
		return nil
	}
	if parent.Status == "answering" {
		parent.AudioBridgeURL = a.peerLoopbackURL(parent)
		parent.ThreadID = "external-" + parent.ID
		if _, err = ctx.AppDB().Exec(`UPDATE calls SET audio_bridge_url=?,thread_id=? WHERE id=? AND status='answering'`, parent.AudioBridgeURL, parent.ThreadID, parent.ID); err != nil {
			return err
		}
		a.stopCarrierRingAudio(ctx, parent)
		if err = a.answerInboundCarrierCall(ctx, parent); err != nil {
			return err
		}
		if err = a.db().updateStatus(parent.ID, "answered", ""); err != nil {
			return err
		}
		a.softphones.updateCallState(parent.ID, parent.Direction, "answered")
		if a.callUsesDirectSIP(parent) {
			if gateway := a.directSIPGateway(); gateway != nil {
				if err = gateway.StartMedia(parent); err != nil {
					return err
				}
			}
		}
	}
	_, err = ctx.AppDB().Exec(`UPDATE call_legs SET status='connected',answered_at=CASE WHEN answered_at='' THEN ? ELSE answered_at END WHERE id=?`, ringTime(time.Now()), childID)
	return err
}

func (a *App) startOfferedRingLegs(ctx *sdk.AppCtx, parent *callRow, offers []ringOffer) {
	// Provider calls have independent latency. Start a simultaneous tier with
	// bounded concurrency, rather than waiting for each remote dial in turn.
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, o := range offers {
		if o.Kind != "pstn" && o.Kind != "sip" {
			continue
		}
		slots <- struct{}{}
		wg.Add(1)
		go func(o ringOffer) {
			defer wg.Done()
			defer func() { <-slots }()
			if err := a.startRingLeg(ctx, parent, o); err != nil {
				ctx.Logger().Warn("start ring leg", "call", parent.ID, "destination", o.DestinationID, "err", err)
			}
		}(o)
	}
	wg.Wait()
}

// Both sides are trusted carrier bridges authenticated with independent call
// secrets. A non-winning child never attaches to the shared hub.
func (a *App) handleRingPeerSocket(w http.ResponseWriter, r *http.Request, row *callRow, token string) {
	if !secureEqual(token, row.CallbackSecret) || isTerminalStatus(row.Status) {
		http.Error(w, "forbidden", 403)
		return
	}
	parentID := row.ID
	childSide := false
	err := a.db().db.QueryRow(`SELECT call_id FROM call_legs WHERE id=?`, row.ID).Scan(&parentID)
	if err == nil {
		childSide = true
	} else if !errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "load call leg", 500)
		return
	}
	// Early-media sockets may precede the answer callback (notably Telnyx).
	// Keep their own socket open while discarding pre-answer audio, then attach
	// only when the scheduler has selected this leg.
	conn, readConn, err := upgradeBuffered(w, r)
	if err != nil {
		return
	}
	writer := newWebSocketWriterPump(conn, ws.StateServerSide)
	closer := newGracefulWebSocket(conn, writer)
	defer closer.Close(ws.StatusNormalClosure, "ring leg closed")
	var hub *softphoneHub
	attached := false
	stopped := false
	var attachMu sync.Mutex
	done := make(chan struct{})
	defer close(done)
	var retryAt time.Time
	// Never block every early-media frame on SQL. Probe immediately, then
	// at most once per 60ms until the caller and the winning leg are ready.
	attach := func() bool {
		attachMu.Lock()
		defer attachMu.Unlock()
		if stopped {
			return false
		}
		if attached {
			return true
		}
		if time.Now().Before(retryAt) {
			return false
		}
		direction, status, ok := a.forwardAttachment(parentID, row.ID, childSide)
		if !ok {
			retryAt = time.Now().Add(60 * time.Millisecond)
			return false
		}
		// Attach under the registry lock so a concurrent dropIfEmpty cannot
		// orphan the hub between lookup and attachment.
		var old *websocketWriterPump
		hub = a.softphones.attach(parentID, func(h *softphoneHub) {
			h.setCallState(direction, status)
			if childSide {
				old = h.setBrowser(writer)
			} else {
				old = h.setPeer(writer)
			}
		})
		if old != nil {
			old.Stop()
			_ = old.conn.Close()
		}
		attached = true
		return true
	}
	defer func() {
		attachMu.Lock()
		defer attachMu.Unlock()
		stopped = true
		if attached {
			if childSide {
				hub.clearBrowser(writer)
			} else {
				hub.clearPeer(writer)
			}
			a.softphones.dropIfEmpty(parentID, hub)
		}
	}()
	// This also attaches a silent answered caller, and closes losing sockets even
	// when their peer is silent and the read below is blocked.
	go func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		screened := false
		failures := 0
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				var current string
				err := a.db().db.QueryRow("SELECT status FROM calls WHERE id=?", row.ID).Scan(&current)
				if errors.Is(err, sql.ErrNoRows) {
					_ = conn.Close()
					return
				}
				state := ""
				if err == nil && childSide {
					state = a.forwardLegState(row.ID)
				}
				if err != nil || state == "unknown" {
					// A read error is not a hangup. Allow two short retries,
					// without granting a new attachment on uncertain state.
					failures++
					if failures >= 3 {
						_ = conn.Close()
						return
					}
					ticker.Reset(100 * time.Millisecond)
					continue
				}
				failures = 0
				if isTerminalStatus(current) || state == "ended" {
					_ = conn.Close()
					return
				}
				if childSide {
					if !screened && (current == "answered" || current == "in-progress") {
						// Once per leg: the announcement and the accept key,
						// when the outside number asks for them. A read that
						// failed is tried again on the next pass.
						if needed, err := a.forwardScreeningState(row.ID); err == nil {
							screened = true
							if needed {
								go a.runForwardScreening(done, writer, row.ID)
							}
						}
					}
				}
				if attach() {
					ticker.Reset(time.Second)
				}
			}
		}
	}()
	for {
		data, op, err := readWebSocketData(readConn, ws.StateServerSide, writer)
		if err != nil {
			return
		}
		if op != ws.OpBinary || !attach() {
			continue
		}
		attachMu.Lock()
		activeHub := hub
		attachMu.Unlock()
		if childSide {
			activeHub.mu.Lock()
			target := activeHub.peer
			activeHub.mu.Unlock()
			if target != nil {
				target.QueueAudio(data)
			}
		} else {
			activeHub.toBrowser(ws.OpBinary, data)
		}
	}
}

// Called at the authenticated answer callback before slower event publication.
// The first accepted answer claims immediately, rather than whichever dial was
// created first when a worker later observes several answered legs.
func (a *App) claimAnsweredRingLeg(childID string) error {
	child, err := a.db().findCall(childID)
	if err != nil || child == nil {
		return err
	}
	if child.Status != "answered" && child.Status != "in-progress" {
		return nil
	}
	var parent, destination string
	err = a.db().db.QueryRow(`SELECT call_id,destination_id FROM call_legs WHERE id=? AND offer_id<>''`, childID).Scan(&parent, &destination)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if a.forwardNeedsScreening(childID) {
		return nil // claimed once the person there has accepted the call
	}
	_, _, err = a.db().claimRingOffer(parent, child.ProjectID, destination, "external", 0)
	return err
}

// Read just the fields needed to connect. Check child ownership and
// parent state in the same SQLite snapshot, including the winning leg ID.
func (a *App) forwardAttachment(parentID, socketID string, child bool) (string, string, bool) {
	var direction, status string
	query := `SELECT p.direction,p.status FROM calls p WHERE p.id=? AND p.peer_kind='external' AND p.status IN ('answered','in-progress')`
	args := []any{parentID}
	if child {
		query += ` AND EXISTS (SELECT 1 FROM call_legs l
            LEFT JOIN call_offers o ON o.id=l.offer_id
            LEFT JOIN call_transfers t ON t.id=l.transfer_id
            WHERE l.id=? AND l.call_id=p.id AND l.project_id=p.project_id
              AND ((l.transfer_id='' AND o.status='claimed') OR
                   (l.transfer_id<>'' AND t.status='answered' AND t.leg_id=l.id)))`
		args = append(args, socketID)
	}
	err := a.db().db.QueryRow(query, args...).Scan(&direction, &status)
	return direction, status, err == nil
}

// forwardLegState is where an outside leg stands for its offer or transfer:
// offered while it rings, claimed once it has the caller, ended otherwise.
func (a *App) forwardLegState(childID string) string {
	var state string
	err := a.db().db.QueryRow(`SELECT CASE
        WHEN l.transfer_id<>'' THEN CASE WHEN t.status='ringing' THEN 'offered'
            WHEN t.status='answered' AND t.leg_id=l.id THEN 'claimed' ELSE 'ended' END
        WHEN o.status IN ('offered','claimed') THEN o.status ELSE 'ended' END
        FROM call_legs l LEFT JOIN call_transfers t ON t.id=l.transfer_id
        LEFT JOIN call_offers o ON o.id=l.offer_id WHERE l.id=?`, childID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return "ended"
	}
	if err != nil {
		return "unknown"
	}
	return state
}

// runForwardScreening runs an answered outside leg's announcement and accept
// key, then connects the caller or ends the leg.
func (a *App) runForwardScreening(done <-chan struct{}, writer *websocketWriterPump, childID string) {
	settings, parentID, _, _, _, err := a.forwardLegOf(childID)
	if err != nil || globalCtx == nil {
		return
	}
	child, err := a.db().findCall(childID)
	if err != nil || child == nil {
		return
	}
	parent, err := a.db().findCall(parentID)
	if err != nil || parent == nil {
		return
	}
	ctx := globalCtx.WithProject(parent.ProjectID)
	a.forwardScreens.Store(childID, struct{}{})
	defer a.forwardScreens.Delete(childID)
	hold := func(until time.Time) { a.holdForwardLeg(childID, until) }
	if !a.screenForwardLeg(done, writer, child, parent, settings, hold) {
		if err := a.endForwardLeg(ctx, childID, "not_accepted"); err != nil {
			ctx.Logger().Warn("end unaccepted outside leg", "call", parentID, "leg", childID, "err", err)
		}
		return
	}
	if !a.markForwardAccepted(childID) {
		return
	}
	if err := a.forwardLegAccepted(ctx, childID); err != nil {
		ctx.Logger().Warn("connect accepted outside leg", "call", parentID, "leg", childID, "err", err)
	}
}

// forwardLegAccepted connects the caller to an outside leg that passed its
// screening: the ring offer is claimed, or the transfer is answered.
func (a *App) forwardLegAccepted(ctx *sdk.AppCtx, childID string) error {
	var parentID, offer, transfer string
	if err := a.db().db.QueryRow(`SELECT call_id,offer_id,transfer_id FROM call_legs WHERE id=?`, childID).Scan(&parentID, &offer, &transfer); err != nil {
		return err
	}
	if transfer != "" {
		return a.answerTransferLeg(ctx, transfer, childID)
	}
	if err := a.claimAnsweredRingLeg(childID); err != nil {
		return err
	}
	return a.reconcileRingLeg(ctx, childID, parentID, offer)
}

// endForwardLeg hangs up an outside leg nobody accepted and lets the caller
// move on: the ring offer fails, or the transfer ends as not answered.
func (a *App) endForwardLeg(ctx *sdk.AppCtx, childID, reason string) error {
	var offer, transfer string
	if err := a.db().db.QueryRow(`SELECT offer_id,transfer_id FROM call_legs WHERE id=?`, childID).Scan(&offer, &transfer); err != nil {
		return err
	}
	if child, err := a.db().findCall(childID); err == nil && child != nil && !isTerminalStatus(child.Status) && child.CarrierSID != "" {
		if carrier, err := a.carrierForRow(ctx, nil, child); err == nil {
			if err = carrier.Hangup(ctx, child); err != nil {
				ctx.Logger().Warn("hang up outside leg", "leg", childID, "err", err)
			}
		}
	}
	if transfer != "" {
		if t := a.transfers.find(transfer); t != nil {
			a.finishTransfer(ctx, t, transferNoAnswer, "the outside number did not take the call")
		}
		return nil
	}
	_, err := ctx.AppDB().Exec(`UPDATE call_offers SET status='failed',last_error=? WHERE id=? AND status='offered'`, reason, offer)
	return err
}

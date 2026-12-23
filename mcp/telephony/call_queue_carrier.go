package main

import (
	"database/sql"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Carrier-played waiting audio. Telnyx Call Control and Twilio play the queue
// audio themselves; the entry's audio_state says what plays now:
//
//	''         nothing yet (the call may still be ringing)
//	greeting:N the Nth part of the intro and entry message
//	music      the music loop (or silence when there is none)
//	message:N  the Nth part of a periodic message
//	stopped    the call left the queue or reached an adviser
//
// audio_seq tags each carrier command so a late or repeated webhook of an
// earlier command changes nothing. audio_next_at is when the next periodic
// message is due; the queue worker acts on it.

const (
	queueDefaultTelnyxVoice    = "Telnyx.NaturalHD.Astra"
	queueDefaultTelnyxLanguage = "fr-FR"
)

type queueAudioPart struct {
	Text string
	URL  string
}

func (a *App) queueMessagePart(ctx *sdk.AppCtx, project string, m queueMessage) (queueAudioPart, bool) {
	if m.StorageFileID > 0 {
		url, err := holdMusicFromStorage(ctx, project, m.StorageFileID)
		if err != nil {
			ctx.Logger().Warn("queue message file unavailable", "project", project, "file", m.StorageFileID, "err", err)
			return queueAudioPart{}, false
		}
		return queueAudioPart{URL: url}, true
	}
	if t := strings.TrimSpace(m.Text); t != "" {
		return queueAudioPart{Text: t}, true
	}
	return queueAudioPart{}, false
}

// queueGreetingParts is what a caller hears on joining: the flow's
// announcements on the way in, then the queue's entry message.
func (a *App) queueGreetingParts(ctx *sdk.AppCtx, e queueEntryRow) []queueAudioPart {
	var parts []queueAudioPart
	if t := strings.TrimSpace(e.IntroText); t != "" {
		parts = append(parts, queueAudioPart{Text: t})
	}
	if p, ok := a.queueMessagePart(ctx, e.ProjectID, e.settings().EntryMessage); ok {
		parts = append(parts, p)
	}
	return parts
}

// queuePeriodicParts is the periodic message and the caller's position.
func (a *App) queuePeriodicParts(ctx *sdk.AppCtx, e queueEntryRow) []queueAudioPart {
	p := e.settings().PeriodicMessage
	var parts []queueAudioPart
	if part, ok := a.queueMessagePart(ctx, e.ProjectID, queueMessage{Text: p.Text, StorageFileID: p.StorageFileID}); ok {
		parts = append(parts, part)
	}
	if p.AnnouncePosition {
		if position, _ := queuePosition(a.db().db, e); position > 0 {
			parts = append(parts, queueAudioPart{Text: queuePositionText(p.PositionText, position)})
		}
	}
	return parts
}

func (a *App) queueMusicURL(ctx *sdk.AppCtx, e queueEntryRow) string {
	src, err := a.queueMusicSource(e.ProjectID, e.settings())
	if err != nil || src.none() {
		return ""
	}
	url, err := src.carrierURL(ctx)
	if err != nil {
		ctx.Logger().Warn("queue music unavailable", "call", e.CallID, "err", err)
		return ""
	}
	return url
}

func queueNextMessageAt(s queueSettings, now time.Time) string {
	if !s.PeriodicMessage.enabled() {
		return ""
	}
	return ringTime(now.Add(time.Duration(s.PeriodicMessage.EverySeconds) * time.Second))
}

func queueAudioStep(state string) (string, int) {
	kind, n, ok := strings.Cut(state, ":")
	if !ok {
		return state, 0
	}
	i, _ := strconv.Atoi(n)
	return kind, i
}

// setQueueAudioState records the step a carrier command started. It only
// applies on top of the state the command was chosen from.
func (a *App) setQueueAudioState(e queueEntryRow, state, nextAt string) (bool, error) {
	return setQueueAudioStateIn(a.db().db, e, state, nextAt)
}

func setQueueAudioStateIn(db *sql.DB, e queueEntryRow, state, nextAt string) (bool, error) {
	res, err := db.Exec(`UPDATE call_queue_entries SET audio_state=?,audio_seq=audio_seq+1,audio_next_at=? WHERE id=? AND audio_seq=?`, state, nextAt, e.ID, e.AudioSeq)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (a *App) findQueueEntry(id string) (*queueEntryRow, error) {
	e, err := scanQueueEntry(a.db().db.QueryRow(`SELECT `+queueEntryColumns+` FROM call_queue_entries WHERE id=?`, id))
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// ─── Telnyx ────────────────────────────────────────────────────────────────

func telnyxQueueClientState(entryID string, seq int) string {
	return base64.StdEncoding.EncodeToString([]byte("queue:" + entryID + ":" + strconv.Itoa(seq)))
}

func parseTelnyxQueueClientState(v string) (string, int, bool) {
	raw, err := base64.StdEncoding.DecodeString(v)
	if err != nil || !strings.HasPrefix(string(raw), "queue:") {
		return "", 0, false
	}
	rest := strings.TrimPrefix(string(raw), "queue:")
	i := strings.LastIndex(rest, ":")
	if i <= 0 {
		return "", 0, false
	}
	seq, err := strconv.Atoi(rest[i+1:])
	return rest[:i], seq, err == nil
}

// ensureTelnyxQueueAudio answers a queued Telnyx call and starts its waiting
// audio. Every routing round and offer of the queue lands here; only the
// first one after the answer starts anything.
func (a *App) ensureTelnyxQueueAudio(ctx *sdk.AppCtx, row *callRow, plan *inboundRoutingPlan) error {
	entry, err := a.activeQueueEntry(row.ID)
	if err != nil || entry == nil || entry.QueueID != plan.QueueID {
		return err
	}
	fresh, err := a.db().findCall(row.ID)
	if err != nil || fresh == nil || !routingMayControlCall(fresh) {
		return err
	}
	if !carrierAnswerObserved(fresh) {
		return a.answerTelnyxIVR(ctx, fresh)
	}
	if fresh.Status == "answered" {
		// The carrier answer marks the call answered. A queued call stays
		// pending: offers, claims and routing rounds all require it.
		if _, err = a.db().db.Exec(`UPDATE calls SET status='pending',updated_at=? WHERE id=? AND status='answered' AND peer_token='' AND media_connected_at=''`, time.Now().UTC().Format(time.RFC3339Nano), fresh.ID); err != nil {
			return err
		}
	}
	if entry.AudioState != "" {
		return nil
	}
	return a.advanceTelnyxQueueAudio(ctx, fresh, entry.ID, entry.AudioSeq, "start")
}

// advanceTelnyxQueueAudio moves a call's waiting audio one step:
//
//	start     the call was answered: play the greeting, or the music
//	ended     the command tagged seq finished: play the next part, or the music
//	periodic  the periodic message is due: interrupt the music with it
func (a *App) advanceTelnyxQueueAudio(ctx *sdk.AppCtx, row *callRow, entryID string, seq int, trigger string) error {
	unlock := a.softphones.lockClaim(row.ID)
	defer unlock()
	e, err := a.findQueueEntry(entryID)
	if err != nil {
		return err
	}
	if (e.Status != "waiting" && e.Status != "offering") || e.AudioSeq != seq {
		return nil
	}
	fresh, err := a.db().findCall(row.ID)
	if err != nil || fresh == nil || !routingMayControlCall(fresh) || fresh.MediaConnectedAt != "" {
		return err
	}
	kind, index := queueAudioStep(e.AudioState)
	var parts []queueAudioPart
	switch trigger {
	case "start":
		if e.AudioState != "" {
			return nil
		}
		kind, index, parts = "greeting", 0, a.queueGreetingParts(ctx, *e)
	case "ended":
		switch kind {
		case "greeting":
			parts = a.queueGreetingParts(ctx, *e)
		case "message":
			parts = a.queuePeriodicParts(ctx, *e)
		default:
			return nil // the music stopped for a message or a hand-off
		}
		index++
	case "periodic":
		if kind != "music" {
			return nil
		}
		kind, index, parts = "message", 0, a.queuePeriodicParts(ctx, *e)
		if len(parts) > 0 {
			if err = a.telnyxStopAudio(ctx, fresh, e.ID+":"+strconv.Itoa(e.AudioSeq)); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unknown queue audio trigger %q", trigger)
	}
	if index < len(parts) {
		return a.telnyxQueuePlay(ctx, fresh, *e, parts[index], fmt.Sprintf("%s:%d", kind, index), "")
	}
	music := a.queueMusicURL(ctx, *e)
	next := queueNextMessageAt(e.settings(), time.Now())
	if music == "" {
		_, err = a.setQueueAudioState(*e, "music", next)
		return err
	}
	return a.telnyxQueuePlay(ctx, fresh, *e, queueAudioPart{URL: music}, "music", next)
}

func (a *App) telnyxQueuePlay(ctx *sdk.AppCtx, row *callRow, e queueEntryRow, part queueAudioPart, state, nextAt string) error {
	seq := e.AudioSeq + 1
	input := map[string]any{
		"call_control_id": row.CarrierSID,
		"client_state":    telnyxQueueClientState(e.ID, seq),
		"command_id":      telnyxCommandID(row.ID, "queue:"+e.ID+":"+strconv.Itoa(seq)),
	}
	tool := "speak_text"
	if part.URL != "" {
		tool = "play_audio"
		input["audio_url"] = part.URL
		input["target_legs"] = "self"
		if state == "music" {
			input["loop"] = "infinity"
		}
	} else {
		s := e.settings()
		input["payload"] = part.Text
		input["payload_type"] = "text"
		input["voice"] = firstNonEmpty(s.Voice, queueDefaultTelnyxVoice)
		input["language"] = firstNonEmpty(s.Language, queueDefaultTelnyxLanguage)
	}
	if _, err := executeCarrierTool(ctx, row.CarrierConnectionID, tool, input); err != nil {
		return err
	}
	_, err := a.setQueueAudioState(e, state, nextAt)
	return err
}

func (a *App) telnyxStopAudio(ctx *sdk.AppCtx, row *callRow, tag string) error {
	_, err := executeCarrierTool(ctx, row.CarrierConnectionID, "stop_audio", map[string]any{
		"call_control_id": row.CarrierSID, "stop": "all",
		"command_id": telnyxCommandID(row.ID, "queue-stop:"+tag),
	})
	return err
}

// stopTelnyxQueueAudio silences the waiting audio when the call leaves the
// queue or an adviser takes it. Callers may hold the call's claim lock. It
// works through ctx only, like the answer path that calls it.
func (a *App) stopTelnyxQueueAudio(ctx *sdk.AppCtx, row *callRow) error {
	if row == nil || row.CarrierSlug != "telnyx" || a.callUsesDirectSIP(row) {
		return nil
	}
	e, err := latestQueueEntryIn(ctx.AppDB(), row.ID)
	if err != nil || e == nil || e.AudioState == "" || e.AudioState == "stopped" {
		return err
	}
	if err = a.telnyxStopAudio(ctx, row, e.ID+":"+strconv.Itoa(e.AudioSeq)); err != nil {
		return err
	}
	_, err = setQueueAudioStateIn(ctx.AppDB(), *e, "stopped", "")
	return err
}

// telnyxQueueEvent handles a playback or speech end webhook of queue audio.
// It reports whether the event belonged to a queue.
func (a *App) telnyxQueueEvent(ctx *sdk.AppCtx, row *callRow, clientState, status string) (bool, error) {
	entryID, seq, ok := parseTelnyxQueueClientState(clientState)
	if !ok {
		return false, nil
	}
	switch status {
	case "", "completed", "failed":
		// A recording that cannot be played is skipped, not waited for.
		return true, a.advanceTelnyxQueueAudio(ctx, row, entryID, seq, "ended")
	}
	return true, nil // stopped by us, or the call ended: the next step comes from elsewhere
}

// telnyxQueueDigit takes the queue's callback branch when the caller presses
// its key. It reports whether the digit belonged to a queue.
func (a *App) telnyxQueueDigit(ctx *sdk.AppCtx, row *callRow, digit string) (bool, error) {
	entry, err := a.activeQueueEntry(row.ID)
	if err != nil || entry == nil {
		return false, err
	}
	defer lockRoutingCall(row.ID)()
	var current string
	if err = a.db().db.QueryRow(`SELECT current_node_id FROM call_route_executions WHERE call_id=?`, row.ID).Scan(&current); err != nil {
		return true, err
	}
	if base, _ := decisionRuntimeNode(current); base != entry.NodeID {
		return false, nil
	}
	route, plan, err := a.routingPlanForCall(row, map[string]string{current: digit})
	if err != nil || plan == nil || plan.QueueID != "" {
		return true, err // not the callback key: keep waiting
	}
	return true, a.executeTelnyxRoutingPlan(ctx, row, route, plan)
}

// ─── Twilio ────────────────────────────────────────────────────────────────

// twilioQueueTwiML renders the next stretch of a queued Twilio call: the
// greeting once, a due periodic message, then one pass of the music, all
// inside a Gather for the callback key, then back to the wait URL.
func (a *App) twilioQueueTwiML(ctx *sdk.AppCtx, row *callRow, route *routeRow, plan *inboundRoutingPlan) string {
	wait := a.twilioWaitURL(*route, row.ID)
	e, err := a.activeQueueEntry(row.ID)
	if err != nil || e == nil {
		return `<Response><Pause length="1"/><Redirect method="POST">` + xmlEscape(wait) + `</Redirect></Response>`
	}
	s := e.settings()
	now := time.Now()
	var parts []queueAudioPart
	state, next := e.AudioState, e.AudioNextAt
	switch {
	case e.AudioState == "" || e.AudioState == "stopped":
		parts = a.queueGreetingParts(ctx, *e)
		state, next = "music", queueNextMessageAt(s, now)
	case s.PeriodicMessage.enabled() && e.AudioNextAt != "" && e.AudioNextAt <= ringTime(now):
		parts = a.queuePeriodicParts(ctx, *e)
		next = queueNextMessageAt(s, now)
	}
	if state != e.AudioState || next != e.AudioNextAt {
		if _, err = a.setQueueAudioState(*e, state, next); err != nil {
			ctx.Logger().Warn("queue audio state", "call", row.ID, "err", err)
		}
	}
	var body strings.Builder
	say := `<Say`
	if s.Voice != "" {
		say += ` voice="` + xmlEscape(s.Voice) + `"`
	}
	if s.Language != "" {
		say += ` language="` + xmlEscape(s.Language) + `"`
	}
	say += `>`
	for _, p := range parts {
		if p.URL != "" {
			body.WriteString(`<Play>` + xmlEscape(p.URL) + `</Play>`)
		} else {
			body.WriteString(say + xmlEscape(p.Text) + `</Say>`)
		}
	}
	if music := a.queueMusicURL(ctx, *e); music != "" {
		body.WriteString(`<Play>` + xmlEscape(music) + `</Play>`)
	} else {
		body.WriteString(`<Pause length="10"/>`)
	}
	inner := body.String()
	if _, step, ok := queueNodeOfPlan(plan); ok && step.CallbackDigit != "" {
		inner = `<Gather input="dtmf" numDigits="1" action="` + xmlEscape(a.twilioIVRActionURL(row, e.NodeID)) + `" method="POST">` + inner + `</Gather>`
	}
	return `<Response>` + inner + `<Redirect method="POST">` + xmlEscape(wait) + `</Redirect></Response>`
}

// ─── Periodic messages ─────────────────────────────────────────────────────

// runQueueAudioTick starts periodic messages that are due on carrier-played
// queues. Direct SIP times its own messages.
func (a *App) runQueueAudioTick(ctx *sdk.AppCtx, project string, now time.Time) error {
	rows, err := a.db().db.Query(`SELECT `+prefixedQueueEntryColumns("e")+` FROM call_queue_entries e INDEXED BY idx_call_queue_entries_active JOIN calls c ON c.id=e.call_id
		WHERE e.project_id=? AND e.status IN ('waiting','offering') AND e.audio_next_at<>'' AND e.audio_next_at<=? AND e.audio_state='music'
			AND c.status='pending' AND c.carrier_slug IN ('telnyx','twilio') LIMIT 100`, project, ringTime(now))
	if err != nil {
		return err
	}
	var due []queueEntryRow
	for rows.Next() {
		e, err := scanQueueEntry(rows)
		if err != nil {
			rows.Close()
			return err
		}
		due = append(due, e)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, e := range due {
		row, err := a.db().findCall(e.CallID)
		if err != nil || row == nil || a.callUsesDirectSIP(row) {
			continue
		}
		switch row.CarrierSlug {
		case "telnyx":
			err = a.advanceTelnyxQueueAudio(ctx, row, e.ID, e.AudioSeq, "periodic")
		case "twilio":
			err = a.refreshTwilioQueue(ctx, row)
		}
		if err != nil {
			ctx.Logger().Warn("queue periodic message", "call", row.ID, "err", err)
		}
	}
	return nil
}

// refreshTwilioQueue cuts into a long music file with the due periodic
// message by replacing the call's TwiML.
func (a *App) refreshTwilioQueue(ctx *sdk.AppCtx, row *callRow) error {
	unlock := a.softphones.lockClaim(row.ID)
	defer unlock()
	fresh, err := a.db().findCall(row.ID)
	if err != nil || fresh == nil || !routingMayControlCall(fresh) || fresh.MediaConnectedAt != "" {
		return err
	}
	route, plan, err := a.routingPlanForCall(fresh, nil)
	if err != nil || plan == nil || plan.QueueID == "" || route == nil {
		return err
	}
	twiml := a.twilioQueueTwiML(ctx, fresh, route, plan)
	_, err = executeCarrierTool(ctx, fresh.CarrierConnectionID, "update_call", map[string]any{"CallSid": fresh.CarrierSID, "Twiml": twiml})
	return err
}

// leaveCarrierQueueAudio ends carrier-played waiting audio once the call has
// left its queue for another step. Twilio would otherwise finish the current
// music file before fetching the next step.
func (a *App) leaveCarrierQueueAudio(ctx *sdk.AppCtx, row *callRow) error {
	if row == nil || a.callUsesDirectSIP(row) {
		return nil
	}
	switch row.CarrierSlug {
	case "telnyx":
		return a.stopTelnyxQueueAudio(ctx, row)
	case "twilio":
		e, err := a.latestQueueEntry(row.ID)
		if err != nil || e == nil || e.Status == "waiting" || e.Status == "offering" || e.AudioState == "" || e.AudioState == "stopped" {
			return err
		}
		route, err := a.db().findRoute(row.RouteID)
		if err != nil || route == nil {
			return err
		}
		twiml := `<Response><Redirect method="POST">` + xmlEscape(a.twilioWaitURL(*route, row.ID)) + `</Redirect></Response>`
		if _, err = executeCarrierTool(ctx, row.CarrierConnectionID, "update_call", map[string]any{"CallSid": row.CarrierSID, "Twiml": twiml}); err != nil {
			return err
		}
		_, err = a.setQueueAudioState(*e, "stopped", "")
		return err
	}
	return nil
}

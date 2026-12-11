package main

import (
	"context"
	"encoding/binary"
	"math"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/gobwas/ws"
)

// Screening an outside leg: once the outside phone is answered, the person
// there can be told who is calling and asked to press a key before the caller
// is connected. A voicemail or a pocket answer never presses the key, so the
// caller moves on to the next step instead of talking to a mailbox.
//
// Screening runs on the leg's own audio socket and is the same for every
// carrier. Carriers report key presses in different ways; they all end in
// noteLegDigit.

// legDigitHub passes the keys pressed on an outside leg to its screening.
type legDigitHub struct {
	mu   sync.Mutex
	subs map[string]chan string
}

func (h *legDigitHub) subscribe(callID string) chan string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs == nil {
		h.subs = map[string]chan string{}
	}
	ch := make(chan string, 16)
	h.subs[callID] = ch
	return ch
}

func (h *legDigitHub) unsubscribe(callID string, ch chan string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs[callID] == ch {
		delete(h.subs, callID)
	}
}

// noteLegDigit records a key pressed on a call. Only an outside leg that is
// being screened listens; every other call ignores it.
func (a *App) noteLegDigit(callID, digit string) {
	if a == nil {
		return
	}
	if digit == "" {
		return
	}
	a.legDigits.mu.Lock()
	ch := a.legDigits.subs[callID]
	a.legDigits.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- digit:
	default:
	}
}

// forwardScreeningState reports whether an answered outside leg still waits
// for its announcement or its accept key.
func (a *App) forwardScreeningState(childID string) (bool, error) {
	settings, _, _, _, accepted, err := a.forwardLegOf(childID)
	return err == nil && settings.screens() && accepted == "", err
}

// forwardNeedsScreening is forwardScreeningState for the paths that connect
// the caller. A leg whose settings cannot be read counts as still waiting, so
// a caller is never connected ahead of the accept key.
func (a *App) forwardNeedsScreening(childID string) bool {
	needed, err := a.forwardScreeningState(childID)
	return needed || err != nil
}

// forwardScreenStartWait is how long an answered outside leg may wait for the
// audio socket that screens it.
const forwardScreenStartWait = 30 * time.Second

// forwardScreeningOverdue reports whether an answered outside leg that waits
// for its accept key should be given up: no audio socket came to screen it.
// A screening that is running ends the leg itself.
func (a *App) forwardScreeningOverdue(child *callRow) bool {
	if _, running := a.forwardScreens.Load(child.ID); running {
		return false
	}
	answered, err := time.Parse(time.RFC3339Nano, child.AnsweredAt)
	return err == nil && time.Since(answered) > forwardScreenStartWait
}

// holdForwardLeg keeps the ring offer or the transfer of an answered outside
// leg open until the given time. The ring time keeps running after the phone
// is picked up, and must not end while the person there is listening to the
// announcement or reaching for the key.
func (a *App) holdForwardLeg(childID string, until time.Time) {
	var offer, transfer string
	if err := a.db().db.QueryRow(`SELECT offer_id,transfer_id FROM call_legs WHERE id=?`, childID).Scan(&offer, &transfer); err != nil {
		return
	}
	at := ringTime(until)
	if transfer != "" {
		if t := a.transfers.find(transfer); t != nil {
			t.extend(until)
		}
		_, _ = a.db().db.Exec(`UPDATE call_transfers SET expires_at=? WHERE id=? AND status=? AND expires_at<?`, at, transfer, transferRinging, at)
		return
	}
	if offer == "" {
		return
	}
	res, err := a.db().db.Exec(`UPDATE call_offers SET expires_at=? WHERE id=? AND status='offered' AND expires_at<?`, at, offer, at)
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return
	}
	// The run and the waiting call end no sooner than the offer they carry.
	_, _ = a.db().db.Exec(`UPDATE call_ring_runs SET deadline_at=? WHERE id=(SELECT run_id FROM call_offers WHERE id=?) AND status='ringing' AND deadline_at<?`, at, offer, at)
	_, _ = a.db().db.Exec(`UPDATE calls SET state_expires_at=? WHERE id=(SELECT call_id FROM call_offers WHERE id=?) AND status='pending' AND state_expires_at<>'' AND state_expires_at<?`, until.UTC().Format(time.RFC3339), offer, at)
}

const forwardFrameBytes = 960 // 20 ms of 24 kHz 16-bit audio

// forwardPrompt is the audio played to the person at the outside number: the
// spoken announcement, or two short tones when no speech can be rendered.
func (a *App) forwardPrompt(ctx context.Context, appCtx *sdk.AppCtx, parent *callRow, settings forwardSettings) []int16 {
	line, caller := forwardNumbers(parent)
	text := forwardAnnouncementText(settings, line, caller, !validE164(caller))
	if text != "" && appCtx != nil {
		if cfg, err := a.localMediaSettingsForCall(parent.ProjectID, parent.RouteID, "inbound", parent.CarrierConnectionID, line); err == nil {
			audio := queueSIPAudio{app: a, appCtx: appCtx, cfg: cfg}
			if pcm, err := audio.speech(ctx, text); err == nil && len(pcm) > 0 {
				return pcm
			} else if err != nil {
				appCtx.Logger().Warn("forward announcement unavailable", "call", parent.ID, "err", err)
			}
		}
	}
	if !settings.AcceptKey {
		return nil
	}
	return forwardTone(660, 180, 120, 2)
}

// forwardTone is count tones of a frequency at 24 kHz, separated by silence.
func forwardTone(hz float64, toneMS, gapMS, count int) []int16 {
	tone, gap := 24*toneMS, 24*gapMS
	out := make([]int16, 0, count*(tone+gap))
	for n := 0; n < count; n++ {
		for i := 0; i < tone; i++ {
			fade := math.Min(1, math.Min(float64(i), float64(tone-i))/240)
			out = append(out, int16(6000*fade*math.Sin(2*math.Pi*hz*float64(i)/24000)))
		}
		out = append(out, make([]int16, gap)...)
	}
	return out
}

const (
	// forwardPromptWait is how long the announcement may take to render.
	// Past it the person hears the tones instead.
	forwardPromptWait = 12 * time.Second
	// forwardPromptMaxSeconds is the longest one play of the announcement.
	forwardPromptMaxSeconds = 45
	// forwardHoldMargin is how long the offer or transfer outlives the
	// screening, so a key pressed at the last moment still takes the call.
	forwardHoldMargin = 5 * time.Second
)

// screenForwardLeg plays the announcement on an answered outside leg and,
// when the destination asks for it, waits for the accept key. It returns true
// when the caller may be connected. hold is told how long the leg's offer or
// transfer must stay open for the screening to finish.
func (a *App) screenForwardLeg(done <-chan struct{}, writer *websocketWriterPump, child *callRow, parent *callRow, settings forwardSettings, hold func(time.Time)) bool {
	var appCtx *sdk.AppCtx
	if globalCtx != nil {
		appCtx = globalCtx.WithProject(parent.ProjectID)
	}
	digits := a.legDigits.subscribe(child.ID)
	defer a.legDigits.unsubscribe(child.ID, digits)
	stopped := make(chan struct{})
	defer close(stopped)
	hold(time.Now().Add(forwardPromptWait + forwardAcceptWait + forwardHoldMargin))
	render, stopRender := context.WithTimeout(context.Background(), forwardPromptWait)
	go func() {
		select {
		case <-done:
			stopRender()
		case <-stopped:
		}
	}()
	prompt := a.forwardPrompt(render, appCtx, parent, settings)
	stopRender()
	if len(prompt) > 24000*forwardPromptMaxSeconds {
		prompt = prompt[:24000*forwardPromptMaxSeconds]
	}
	frames := make([]byte, 0, len(prompt)*2)
	for _, sample := range prompt {
		frames = binary.LittleEndian.AppendUint16(frames, uint16(sample))
	}
	// The announcement plays twice when a key is expected, so someone who
	// picked up mid-sentence hears it whole.
	plays := 1
	if settings.AcceptKey {
		plays = 2
	}
	// The time the screening needs: every play, the pause between plays, and
	// the wait for the key after the last one.
	budget := time.Duration(len(prompt))*time.Second/24000*time.Duration(plays) + time.Duration(plays-1)*time.Second + 3*time.Second
	if settings.AcceptKey {
		budget += forwardAcceptWait
	}
	hold(time.Now().Add(budget + forwardHoldMargin))
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	go func() {
		select {
		case <-done:
			cancel()
		case <-ctx.Done():
		}
	}()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	offset, played, pause := 0, 0, 0
	var deadline <-chan time.Time
	if len(frames) == 0 {
		if !settings.AcceptKey {
			// Nothing to play. A leg whose socket closed meanwhile is gone.
			select {
			case <-done:
				return false
			default:
				return true
			}
		}
		deadline = time.After(forwardAcceptWait)
	}
	for {
		select {
		case <-ctx.Done():
			return false
		case <-deadline:
			return false
		case d := <-digits:
			if settings.AcceptKey && strings.TrimSpace(d) == forwardAcceptKey {
				return true
			}
		case <-ticker.C:
			if deadline != nil {
				continue
			}
			frame := make([]byte, forwardFrameBytes)
			if pause > 0 {
				pause--
			} else {
				end := min(len(frames), offset+forwardFrameBytes)
				copy(frame, frames[offset:end])
				offset = end
			}
			if err := writer.Write(ws.OpBinary, frame); err != nil {
				return false
			}
			if pause > 0 || offset < len(frames) {
				continue
			}
			played++
			if played < plays {
				offset, pause = 0, 50 // one second of silence between the two plays
				continue
			}
			if !settings.AcceptKey {
				return true
			}
			deadline = time.After(forwardAcceptWait)
		}
	}
}

// markForwardAccepted records that the person at the outside number may take
// the call. It returns false when the leg was already accepted.
func (a *App) markForwardAccepted(childID string) bool {
	res, err := a.db().db.Exec(`UPDATE call_legs SET accepted_at=? WHERE id=? AND accepted_at=''`, ringTime(time.Now()), childID)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

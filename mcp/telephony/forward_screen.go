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

// forwardNeedsScreening reports whether an answered outside leg still waits
// for its announcement or its accept key.
func (a *App) forwardNeedsScreening(childID string) bool {
	settings, _, _, _, accepted, err := a.forwardLegOf(childID)
	return err == nil && settings.screens() && accepted == ""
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

// screenForwardLeg plays the announcement on an answered outside leg and,
// when the destination asks for it, waits for the accept key. It returns true
// when the caller may be connected.
func (a *App) screenForwardLeg(done <-chan struct{}, writer *websocketWriterPump, child *callRow, parent *callRow, settings forwardSettings) bool {
	var appCtx *sdk.AppCtx
	if globalCtx != nil {
		appCtx = globalCtx.WithProject(parent.ProjectID)
	}
	digits := a.legDigits.subscribe(child.ID)
	defer a.legDigits.unsubscribe(child.ID, digits)
	ctx, cancel := context.WithTimeout(context.Background(), forwardAcceptWait+30*time.Second)
	defer cancel()
	go func() {
		select {
		case <-done:
			cancel()
		case <-ctx.Done():
		}
	}()
	prompt := a.forwardPrompt(ctx, appCtx, parent, settings)
	frames := make([]byte, 0, len(prompt)*2)
	for _, sample := range prompt {
		frames = binary.LittleEndian.AppendUint16(frames, uint16(sample))
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	// The announcement plays twice when a key is expected, so someone who
	// picked up mid-sentence hears it whole.
	plays := 1
	if settings.AcceptKey {
		plays = 2
	}
	offset, played, pause := 0, 0, 0
	var deadline <-chan time.Time
	if len(frames) == 0 {
		if !settings.AcceptKey {
			return true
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

package main

import (
	"context"
	"errors"
	"math"

	sdk "github.com/apteva/app-sdk"
)

// What an already answered caller hears while an outside phone rings. A
// caller who has not been answered yet hears the carrier's own ringing; one
// who has (after a queue, a menu or an announcement) would hear nothing.

// forwardCallerAudio is the audio a ring plan asks for: music when one of its
// outside numbers wants music, ringing when one wants ringing, "" otherwise.
func forwardCallerAudio(plan *inboundRoutingPlan) string {
	if plan == nil || plan.Group == nil {
		return ""
	}
	audio := ""
	for _, d := range plan.GroupDestinations {
		if d.Kind != "pstn" && d.Kind != "sip" {
			continue
		}
		switch forwardSettingsOf(d.ConfigJSON).callerAudio() {
		case forwardAudioMusic:
			return forwardAudioMusic
		case forwardAudioRinging:
			audio = forwardAudioRinging
		}
	}
	return audio
}

// ringbackTone is one cycle of a ringing tone at rate: 1.5 s of 425 Hz, then
// 3.5 s of silence.
func ringbackTone(rate int) []int16 {
	on, cycle := rate*3/2, rate*5
	out := make([]int16, cycle)
	for i := 0; i < on; i++ {
		fade := math.Min(1, math.Min(float64(i), float64(on-i))/float64(rate/100))
		out[i] = int16(5000 * fade * math.Sin(2*math.Pi*425*float64(i)/float64(rate)))
	}
	return out
}

// playRingAudio plays music or a ringing tone on an answered direct SIP call
// until the plan ends: the outside phone answers, or routing moves on. Audio
// that cannot be played is logged and never ends the call.
func (s *sipSession) playRingAudio(appCtx *sdk.AppCtx, plan *inboundRoutingPlan, ctx context.Context, kind string) error {
	a := s.gateway.app
	// The next plan stops this player the way it stops a queue's.
	key := "ring:" + plan.NodeID
	s.local.mu.Lock()
	s.local.queue = key
	digits, cfg := s.local.digits, s.local.config
	s.local.mu.Unlock()
	defer func() {
		s.local.mu.Lock()
		if s.local.queue == key {
			s.local.queue = ""
		}
		s.local.mu.Unlock()
	}()
	_ = a.completeRoutingEffect(s.call.ID + ":" + plan.NodeID)
	s.answerMu.Lock()
	media := s.media
	s.answerMu.Unlock()
	if media == nil {
		return nil
	}
	rate := media.sampleRate()
	frameSize := rate / 50
	mediaCtx, stop := context.WithCancel(ctx)
	defer stop()
	readsDone := make(chan struct{})
	go func() { defer close(readsDone); s.readLocalRTP(mediaCtx, media, digits, false) }()
	defer func() { stop(); <-readsDone }()
	pacer := newSIPRTPPacer(mediaCtx, media, &sipPlaybackState{}, nil)
	defer func() { stop(); <-pacer.done }()

	loop := ringbackTone(rate)
	loaded := make(chan []int16, 1)
	if kind == forwardAudioMusic {
		go func() {
			pcm, err := (queueSIPAudio{app: a, appCtx: appCtx, cfg: cfg}).music(mediaCtx, queueSettings{}, rate)
			if err != nil {
				appCtx.Logger().Warn("forward music unavailable; playing a ringing tone", "call", s.call.ID, "err", err)
			}
			loaded <- pcm
		}()
	}
	at := 0
	for {
		for len(pacer.queue) < 4 {
			frame := make([]int16, frameSize)
			for i := range frame {
				frame[i] = loop[at]
				at = (at + 1) % len(loop)
			}
			if _, err := pacer.enqueue([]sipRTPOutboundPacket{{pcm: frame}}); err != nil {
				appCtx.Logger().Warn("forward ring audio stopped", "call", s.call.ID, "err", err)
				return nil
			}
		}
		select {
		case <-pacer.progress:
		case <-pacer.done:
			if ctx.Err() != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return ctx.Err()
			}
			return nil
		case err := <-pacer.Err():
			appCtx.Logger().Warn("forward ring audio stopped", "call", s.call.ID, "err", err)
			return nil
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil
			}
			return ctx.Err()
		case <-digits:
		case pcm := <-loaded:
			if len(pcm) > 0 {
				loop, at = pcm, 0
			}
		}
	}
}

// startCarrierRingAudio plays the project's hold music on an answered Telnyx
// programmable call while an outside phone rings. A queue plays its own
// waiting audio, so a queued caller is left alone. Other carriers play
// nothing here.
func (a *App) startCarrierRingAudio(ctx *sdk.AppCtx, parent *callRow, offers []ringOffer) {
	if parent == nil || parent.CarrierSlug != "telnyx" || a.callUsesDirectSIP(parent) || parent.CarrierAnsweredAt == "" || parent.CarrierSID == "" || parent.Status != "pending" {
		return
	}
	wanted := false
	for _, o := range offers {
		if (o.Kind == "pstn" || o.Kind == "sip") && forwardSettingsOf(o.ConfigJSON).callerAudio() == forwardAudioMusic {
			wanted = true
		}
	}
	if !wanted {
		return
	}
	if entry, err := a.activeQueueEntry(parent.ID); err != nil || entry != nil {
		return
	}
	if _, playing := a.ringAudio.LoadOrStore(parent.ID, true); playing {
		return
	}
	musicURL := parent.HoldMusicURL
	if parent.HoldMusicStorageFileID > 0 {
		var err error
		if musicURL, err = holdMusicFromStorage(ctx, parent.ProjectID, parent.HoldMusicStorageFileID); err != nil {
			ctx.Logger().Warn("forward music unavailable", "call", parent.ID, "err", err)
			musicURL = ""
		}
	}
	if musicURL == "" {
		a.ringAudio.Delete(parent.ID)
		return
	}
	_, err := executeCarrierTool(ctx, parent.CarrierConnectionID, "play_audio", map[string]any{
		"call_control_id": parent.CarrierSID, "audio_url": musicURL, "loop": "infinity", "target_legs": "self",
		"command_id": telnyxCommandID(parent.ID, "forward-music:"+newSecret()[:12]),
	})
	if err != nil {
		a.ringAudio.Delete(parent.ID)
		ctx.Logger().Warn("forward music failed", "call", parent.ID, "err", err)
	}
}

// stopCarrierRingAudio stops the music startCarrierRingAudio started, before
// the caller is connected or routing moves on.
func (a *App) stopCarrierRingAudio(ctx *sdk.AppCtx, row *callRow) {
	if row == nil {
		return
	}
	if _, playing := a.ringAudio.LoadAndDelete(row.ID); !playing || isTerminalStatus(row.Status) {
		return
	}
	if err := a.telnyxStopAudio(ctx, row, "forward:"+newSecret()[:12]); err != nil {
		ctx.Logger().Warn("forward music did not stop", "call", row.ID, "err", err)
	}
}

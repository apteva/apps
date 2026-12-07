package main

import (
	"context"
	"errors"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Direct SIP queue player. The call is answered locally while the caller
// waits: announcements before the queue and the entry message play first, then
// the music loops, interrupted by the periodic and position messages. The
// player is the session's local media task, so the adviser hand-off
// (startMedia → stopLocalMedia) and any step after the queue stop it the same
// way they stop an IVR prompt.

// ensureSIPQueuePlayer starts the player for a queue plan unless it already
// runs. Every routing round and every offer of the queue lands here; only the
// first one starts anything.
func (a *App) ensureSIPQueuePlayer(ctx *sdk.AppCtx, g *sipGateway, s *sipSession, row *callRow, plan *inboundRoutingPlan) error {
	s.local.mu.Lock()
	if s.local.done != nil {
		select {
		case <-s.local.done:
		default:
			running := s.local.queue
			s.local.mu.Unlock()
			if running == plan.QueueID {
				return nil
			}
			if running == "" {
				return errAnswerPreparationInProgress
			}
			// The caller moved to another queue: play that queue's audio.
			if err := s.stopQueuePlayer(); err != nil {
				return err
			}
			return a.ensureSIPQueuePlayer(ctx, g, s, row, plan)
		}
	}
	entry, err := a.activeQueueEntry(row.ID)
	if err != nil || entry == nil || entry.QueueID != plan.QueueID {
		// The caller already left; the plan that took them out carries on.
		s.local.mu.Unlock()
		return err
	}
	limit := 2 * time.Minute
	if deadline, e := time.Parse(time.RFC3339Nano, entry.DeadlineAt); e == nil {
		limit += time.Until(deadline)
	}
	limit = min(max(limit, time.Minute), time.Duration(queueMaxWaitLimit)*time.Second+5*time.Minute)
	localCtx, cancel := context.WithTimeout(s.ctx, limit)
	done := make(chan struct{})
	s.local.cancel, s.local.done, s.local.digits = cancel, done, make(chan string, 16)
	s.local.queue = plan.QueueID
	greet := s.local.queueGreeted != entry.ID
	s.local.queueGreeted = entry.ID
	digits, cfg := s.local.digits, s.local.config
	s.local.mu.Unlock()
	started := g.runTask(func() {
		var callback string
		err := func() (err error) {
			defer cancel()
			defer close(done)
			defer func() {
				s.local.mu.Lock()
				if s.local.done == done {
					s.local.queue = ""
				}
				s.local.mu.Unlock()
			}()
			callback, err = s.runQueuePlayer(ctx, plan, localCtx, *entry, greet, digits, cfg)
			return err
		}()
		if callback != "" && s.ctx.Err() == nil {
			if e := s.resumeQueueCallback(ctx, entry.NodeID, callback); e != nil {
				ctx.Logger().Warn("queue callback request", "call", row.ID, "err", e)
			}
			return
		}
		if err != nil && s.ctx.Err() == nil && !errors.Is(err, errAnswerCallEnded) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			ctx.Logger().Warn("local SIP queue audio failed", "call", row.ID, "queue", plan.QueueID, "err", err)
			var status string
			_ = a.db().db.QueryRow(`SELECT status FROM calls WHERE id=?`, row.ID).Scan(&status)
			if status == "pending" || status == "answering" {
				s.finish("local_error", errors.New("local SIP queue audio failed"))
			}
		}
	})
	if !started {
		s.local.mu.Lock()
		if s.local.done == done {
			s.local.queue = ""
		}
		s.local.mu.Unlock()
		cancel()
		close(done)
		return errors.New("SIP gateway stopping")
	}
	return nil
}

// stopQueuePlayer stops the queue player before the call leaves the queue.
func (s *sipSession) stopQueuePlayer() error {
	s.local.mu.Lock()
	queue := s.local.queue
	s.local.mu.Unlock()
	if queue == "" {
		return nil
	}
	return s.stopLocalMedia()
}

// runQueuePlayer answers the call and plays the waiting audio until the player
// is canceled or the caller presses the callback key, which it returns.
func (s *sipSession) runQueuePlayer(appCtx *sdk.AppCtx, plan *inboundRoutingPlan, ctx context.Context, entry queueEntryRow, greet bool, digits chan string, cfg localMediaSettings) (string, error) {
	a := s.gateway.app
	row, err := a.db().findCall(s.call.ID)
	if err != nil {
		return "", err
	}
	if !routingMayControlCall(row) {
		return "", errAnswerCallEnded
	}
	settings := entry.settings()
	_, step, _ := queueNodeOfPlan(plan)
	audio := queueSIPAudio{app: a, appCtx: appCtx, cfg: cfg, voice: firstNonEmpty(settings.Voice, plan.Voice)}
	// Render the greeting before answering, like other local prompts: the
	// caller hears ringback meanwhile, never silence on an answered line.
	var greeting [][]int16
	if greet {
		for _, part := range localRoutingSpeechParts(plan) {
			pcm, e := audio.speech(ctx, part)
			if e != nil {
				appCtx.Logger().Warn("queue announcement unavailable", "call", row.ID, "err", e)
				continue
			}
			greeting = append(greeting, pcm)
		}
		if !settings.EntryMessage.empty() {
			pcm, e := audio.message(ctx, settings.EntryMessage)
			if e != nil {
				appCtx.Logger().Warn("queue entry message unavailable", "call", row.ID, "err", e)
			} else {
				greeting = append(greeting, pcm)
			}
		}
	}
	if ctx.Err() != nil || s.ended.Load() {
		return "", errAnswerCallEnded
	}
	if err = s.answer(); err != nil {
		return "", err
	}
	select {
	case <-s.initialACK:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if _, err = a.db().db.Exec(`UPDATE calls SET carrier_answered_at=CASE WHEN carrier_answered_at='' THEN ? ELSE carrier_answered_at END WHERE id=? AND status='pending'`, ringTime(time.Now()), row.ID); err != nil {
		return "", err
	}
	s.answerMu.Lock()
	media := s.media
	s.answerMu.Unlock()
	if media == nil {
		return "", errAnswerCallEnded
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

	musicReady := make(chan []int16, 1)
	go func() {
		pcm, e := audio.music(mediaCtx, settings, rate)
		if e != nil {
			appCtx.Logger().Warn("queue music unavailable", "call", row.ID, "err", e)
		}
		musicReady <- pcm
	}()
	var periodic <-chan time.Time
	if settings.PeriodicMessage.enabled() {
		ticker := time.NewTicker(time.Duration(settings.PeriodicMessage.EverySeconds) * time.Second)
		defer ticker.Stop()
		periodic = ticker.C
	}
	rendered := make(chan []int16, 1)
	rendering := false

	var pending [][]int16
	for _, pcm := range greeting {
		if len(pcm) > 0 {
			pending = append(pending, newPCMResampler(24000, rate).Process(pcm))
		}
	}
	var current, music []int16
	offset, musicAt := 0, 0
	next := func() []int16 {
		if current == nil && len(pending) > 0 {
			current, pending, offset = pending[0], pending[1:], 0
		}
		frame := make([]int16, frameSize)
		if current != nil {
			end := min(len(current), offset+frameSize)
			copy(frame, current[offset:end])
			offset = end
			if offset >= len(current) {
				current = nil
			}
			return frame
		}
		if len(music) == 0 {
			return nil // the pacer keeps the line alive with silence
		}
		for i := range frame {
			frame[i] = music[musicAt]
			musicAt = (musicAt + 1) % len(music)
		}
		return frame
	}
	for {
		for len(pacer.queue) < 4 {
			frame := next()
			if frame == nil {
				break
			}
			if _, err = pacer.enqueue([]sipRTPOutboundPacket{{pcm: frame}}); err != nil {
				return "", err
			}
		}
		select {
		case <-pacer.progress:
		case <-pacer.done:
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", errors.New("SIP playback pacer stopped")
		case err = <-pacer.Err():
			return "", err
		case <-ctx.Done():
			return "", ctx.Err()
		case d := <-digits:
			if step.CallbackDigit != "" && d == step.CallbackDigit {
				return d, nil
			}
		case pcm := <-musicReady:
			music = pcm
		case <-periodic:
			if !rendering {
				rendering = true
				go func() { rendered <- audio.periodic(mediaCtx, settings, row.ID) }()
			}
		case pcm := <-rendered:
			rendering = false
			if len(pcm) > 0 {
				pending = append(pending, newPCMResampler(24000, rate).Process(pcm))
			}
		}
	}
}

// resumeQueueCallback takes the queue step's callback branch after the caller
// pressed its key, if the call still waits at that step.
func (s *sipSession) resumeQueueCallback(ctx *sdk.AppCtx, queueNode, digit string) error {
	a := s.gateway.app
	unlock := lockRoutingCall(s.call.ID)
	defer unlock()
	row, err := a.db().findCall(s.call.ID)
	if err != nil {
		return err
	}
	if !routingMayControlCall(row) {
		return errAnswerCallEnded
	}
	var current string
	if err = a.db().db.QueryRow(`SELECT current_node_id FROM call_route_executions WHERE call_id=?`, row.ID).Scan(&current); err != nil {
		return err
	}
	if base, _ := decisionRuntimeNode(current); base != queueNode {
		return nil
	}
	_, plan, err := a.routingPlanForCall(row, map[string]string{current: digit})
	if err != nil {
		return err
	}
	if err = a.updateCallRoutingPlan(row, plan); err != nil {
		return err
	}
	return a.executeSIPRoutingPlan(ctx, row, plan)
}

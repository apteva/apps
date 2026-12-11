package main

import (
	"testing"
	"time"
)

// An answered caller on a direct SIP line hears a ringing tone, not silence,
// while an outside number rings, and the tone stops when the call moves on.
func TestForwardDirectSIPCallerHearsRinging(t *testing.T) {
	h := sipQueueHarness(t)
	h.readAudio(t) // the caller is answered and hears the queue
	row, err := h.app.db().findCall(h.call.ID)
	if err != nil || row.CarrierAnsweredAt == "" {
		t.Fatalf("caller not answered: %+v %v", row, err)
	}
	plan := &inboundRoutingPlan{NodeID: "outside", TerminalType: "ring_group", Group: &ringGroupRow{ID: "destination_mobile"},
		GroupDestinations: map[string]routingDestinationRow{"mobile": {ID: "mobile", Kind: "pstn", Enabled: true, ConfigJSON: `{"phone_number":"+14155550123","forward":{"caller_audio":"ringing"}}`}}}
	if got := forwardCallerAudio(plan); got != forwardAudioRinging {
		t.Fatalf("caller audio %q", got)
	}
	if err = h.app.executeSIPRoutingPlan(h.ctx, row, plan); err != nil {
		t.Fatal(err)
	}
	s := h.gateway.sessionByCall(h.call.ID)
	forwardWait(t, "the ringing tone to start", 3*time.Second, func() bool {
		s.local.mu.Lock()
		defer s.local.mu.Unlock()
		return s.local.queue == "ring:outside"
	})
	// The tone is on for the first 1.5 s of each 5 s cycle.
	_, _ = h.soundFrames(t, 200*time.Millisecond) // the queue music still in flight
	sound, total := h.soundFrames(t, 800*time.Millisecond)
	if total < 25 || sound < total*7/10 {
		t.Fatalf("ringing tone: %d of %d packets carry sound", sound, total)
	}
	// Then silence until the next ring.
	_, _ = h.soundFrames(t, 700*time.Millisecond)
	sound, total = h.soundFrames(t, 800*time.Millisecond)
	if total < 25 || sound > total/10 {
		t.Fatalf("gap between rings: %d of %d packets carry sound", sound, total)
	}
	if err = s.stopLocalMedia(); err != nil {
		t.Fatalf("ringing tone did not stop: %v", err)
	}
	s.local.mu.Lock()
	left := s.local.queue
	s.local.mu.Unlock()
	if left != "" {
		t.Fatalf("player still marked running: %q", left)
	}
	if fresh, _ := h.app.db().findCall(h.call.ID); fresh.Status != "pending" {
		t.Fatalf("ring audio changed the call: %s", fresh.Status)
	}
}

package main

import (
	"time"

	"github.com/pion/rtp"
)

type rtcTimingEvent struct {
	ConnectionID string    `json:"connection_id"`
	PathRevision uint64    `json:"path_revision"`
	QueuePackets int       `json:"queue_packets"`
	At           time.Time `json:"at"`
	Kind         string    `json:"kind"`
	Reason       string    `json:"reason,omitempty"`
	SSRC         uint32    `json:"ssrc"`
	Sequence     uint16    `json:"sequence"`
	Timestamp    uint32    `json:"rtp_timestamp"`
	LastPlayed   uint32    `json:"last_played_timestamp"`
	OffsetMS     float64   `json:"playout_offset_ms"`
	TargetMS     float64   `json:"target_ms"`
	Epoch        uint64    `json:"epoch"`
}
type rtcTimingSnapshot struct {
	Rejections         map[string]uint64 `json:"rejections,omitempty"`
	Resynchronizations uint64            `json:"resynchronizations"`
	DecodedRecoveries  uint64            `json:"decoded_recoveries"`
	BridgeHandoffs     uint64            `json:"bridge_handoffs"`
	TargetMS           float64           `json:"target_ms"`
	Events             []rtcTimingEvent  `json:"events,omitempty"`
}

// Publishes the receive reserve after each packet so snapshots report the
// current target_ms, not the value at the last timing event.
func (s *rtcMediaStats) observeReceiveReserve(reserve time.Duration) {
	if reserve > 0 {
		s.receiveReserveUS.Store(reserve.Microseconds())
	}
}

func (s *rtcMediaStats) timing(e rtcTimingEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e.ConnectionID = s.rtp.connectionID
	e.PathRevision = s.rtp.pathRevision.Load()
	t := &s.value.Timing
	if e.TargetMS > 0 {
		t.TargetMS = e.TargetMS
	}
	switch e.Kind {
	case "rejected":
		if t.Rejections == nil {
			t.Rejections = map[string]uint64{}
		}
		t.Rejections[e.Reason]++
	case "resynchronized":
		t.Resynchronizations++
	case "decoded":
		t.DecodedRecoveries++
	case "bridge_handoff":
		t.BridgeHandoffs++
	}
	t.Events = append(t.Events, e)
	if len(t.Events) > 32 {
		copy(t.Events, t.Events[len(t.Events)-32:])
		t.Events = t.Events[:32]
	}
}
func (j *rtcJitter) timing(kind, reason string, p *rtp.Packet, now, due time.Time) {
	if j.onTiming != nil {
		j.onTiming(rtcTimingEvent{QueuePackets: len(j.packets), At: now.UTC(), Kind: kind, Reason: reason, SSRC: p.SSRC, Sequence: p.SequenceNumber, Timestamp: p.Timestamp, LastPlayed: j.last, OffsetMS: float64(due.Sub(now)) / float64(time.Millisecond), TargetMS: float64(j.reserve) / float64(time.Millisecond), Epoch: j.epoch})
	}
}
func (j *rtcJitter) reject(reason string, p *rtp.Packet, now, due time.Time) bool {
	j.lastReject = reason
	j.timing("rejected", reason, p, now, due)
	return false
}

// A capture pause carries less media time than it lasts, and nothing catches up
// afterwards: every later packet stays that much behind its media time, and the
// next pause adds to it. From liveAudioMaxAge on, everything after the jitter
// buffer discards such audio as too old, while the buffer itself still accepts
// it until 320 ms past its playout time: the adviser stayed unheard in between
// until the call ended. A delay that stands at this level is the stream's new
// clock, not late audio. It leaves room for the loopback and the carrier queue,
// like the backlog recovery in rtcAudioRelease.pop.
const rtcStandingLateness = 180 * time.Millisecond

// Packets closer together than this are one arrival.
const rtcArrivalGap = 5 * time.Millisecond

type rtcTimingCandidate struct {
	first, last          time.Time
	seq                  uint16
	ts                   uint32
	count, arrivals      int
	arrival              time.Duration // offset of the last packet that arrived together
	minOffset, maxOffset time.Duration // over the arrivals before that one
}

// joins reports whether p came in together with the candidate's last packet.
func (c *rtcTimingCandidate) joins(p *rtp.Packet, now time.Time) bool {
	return c.count > 0 && p.SequenceNumber-c.seq == 1 && now.Sub(c.last) < rtcArrivalGap
}

// Only sustained, paced, forward-sequence input can prove a replacement clock.
// Replays, duplicates, batch catch-up, malformed Opus and isolated reorder cannot.
//
// A browser whose audio device has a large buffer sends two to five packets at
// a time, for the whole call. They are one arrival, on the clock of the last of
// them: however many packets a catch-up batch holds, it proves nothing alone.
func (j *rtcJitter) considerRecovery(p *rtp.Packet, now, due time.Time, forward bool, reason string) bool {
	c := &j.candidate
	if !forward {
		return false
	}
	if !j.lastRecovery.IsZero() && now.Sub(j.lastRecovery) < 2*time.Second {
		*c = rtcTimingCandidate{}
		return false
	}
	if j.validate == nil || !j.validate(p.Payload) {
		*c = rtcTimingCandidate{}
		return false
	}
	offset := now.Sub(due)
	gap := now.Sub(c.last)
	step := time.Duration(int32(p.Timestamp-c.ts)) * time.Second / 48000
	together := c.joins(p, now)
	continuous := c.count > 0 && uint16(p.SequenceNumber-c.seq) == 1 && gap >= 0 && gap <= 120*time.Millisecond && step >= 2500*time.Microsecond && step <= 120*time.Millisecond
	low, high := c.arrival, c.arrival
	if c.arrivals > 1 {
		low, high = min(c.minOffset, low), max(c.maxOffset, high)
	}
	switch {
	case continuous && together:
		c.count++
		c.arrival = offset
	case continuous && high-low <= 40*time.Millisecond:
		c.minOffset, c.maxOffset = low, high
		c.count++
		c.arrivals++
		c.arrival = offset
	default:
		*c = rtcTimingCandidate{first: now, count: 1, arrivals: 1, arrival: offset}
		together = false
	}
	c.last = now
	c.seq = p.SequenceNumber
	c.ts = p.Timestamp
	// Decide on the first packet of an arrival: it is the latest one, so the new
	// timeline has room for the whole group.
	if together || c.count < 6 || c.arrivals < 4 || now.Sub(c.first) < 100*time.Millisecond {
		return false
	}
	for _, q := range j.packets {
		j.timing("rejected", "epoch_replaced", q.packet, now, q.due)
		if j.discard != nil {
			j.discard(q.packet)
		}
	}
	j.packets = nil
	j.baseTS = p.Timestamp
	j.base = now.Add(60 * time.Millisecond)
	j.played = false
	j.lastRecovery = now
	j.epoch++
	j.candidate = rtcTimingCandidate{}
	j.distribution = audioDelayDistribution{}
	j.reserve = 60 * time.Millisecond
	j.timing("resynchronized", reason, p, now, due)
	return true
}

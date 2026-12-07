package main

import (
	"encoding/binary"
	"slices"
	"testing"
	"time"

	"github.com/pion/rtp"
)

// Stamps every decoded frame with its RTP sequence number; concealment is -1.
type rtcSequenceDecoder struct{}

func (rtcSequenceDecoder) decode(p []byte, out []int16) (int, error) {
	for i := range 480 {
		out[i] = int16(binary.BigEndian.Uint16(p))
	}
	return 480, nil
}
func (rtcSequenceDecoder) recover(_ []byte, out []int16, _ bool) (int, error) {
	for i := range 480 {
		out[i] = -1
	}
	return 480, nil
}
func (rtcSequenceDecoder) Close() {}

type rtcReleaseReplay struct {
	residence map[int][]time.Duration // second -> time each frame spent in the release queue
	at        []time.Duration         // release times since the start
	released  []int16
}

// Runs the receive loop's jitter -> decode -> release path at 1 ms resolution.
// arrival gives each packet's arrival (sent every 20 ms from 0) in ms.
func replayRTCRelease(t *testing.T, adaptive bool, arrival func(seq int) int) rtcReleaseReplay {
	t.Helper()
	type packet struct{ seq, at int }
	var input []packet
	for seq := 0; seq < 1000; seq++ {
		input = append(input, packet{seq, arrival(seq)})
	}
	slices.SortStableFunc(input, func(a, b packet) int { return a.at - b.at })
	j := rtcJitter{adaptive: adaptive}
	stats := &rtcMediaStats{}
	var timeline rtcDecodeTimeline
	var release rtcAudioRelease
	pcm := make([]int16, 2880)
	base := time.Unix(100, 0)
	popped := map[int16]time.Time{}
	out := rtcReleaseReplay{residence: map[int][]time.Duration{}}
	next := 0
	for ms := 0; ms < 20_500; ms++ {
		now := base.Add(time.Duration(ms) * time.Millisecond)
		for ; next < len(input) && input[next].at <= ms; next++ {
			payload := binary.BigEndian.AppendUint16(nil, uint16(input[next].seq))
			j.push(&rtp.Packet{Header: rtp.Header{SSRC: 42, SequenceNumber: uint16(input[next].seq), Timestamp: uint32(input[next].seq * 960)}, Payload: payload}, now)
		}
		for p := j.pop(now); p != nil; p = j.pop(now) {
			popped[int16(p.SequenceNumber)] = now
			decodeRTCPacket(p, &j, &timeline, &release, rtcSequenceDecoder{}, pcm, stats, "operator_to_carrier", true, now, 0)
		}
		// The loop only wakes for the release at release.due().
		if release.count == 0 || now.Before(release.due()) {
			continue
		}
		f, ok := release.pop(now, stats, "operator_to_carrier")
		if !ok {
			continue
		}
		out.at = append(out.at, now.Sub(base))
		seq := f.pcm[len(f.pcm)-1]
		out.released = append(out.released, seq)
		if at, ok := popped[seq]; ok && seq >= 0 {
			out.residence[ms/1000] = append(out.residence[ms/1000], now.Sub(at))
		}
	}
	return out
}

func medianDuration(values []time.Duration) time.Duration {
	if len(values) == 0 {
		return -1
	}
	v := slices.Clone(values)
	slices.Sort(v)
	return v[len(v)/2]
}

// After a delay step or a delivery stall, frames used to wait almost a whole
// frame in the release queue for the rest of the call: its cadence only
// re-anchored after falling a full frame behind. A lone frame may now leave up
// to half a frame early, so the cadence follows the jitter buffer again.
func TestRTCReleaseRephasesAfterBurst(t *testing.T) {
	for _, tc := range []struct {
		name     string
		adaptive bool
		arrival  func(seq int) int
	}{
		{"healthy", true, func(seq int) int { return seq*20 + seq%3*8 }},
		{"delay_step_180ms_adaptive", true, func(seq int) int {
			at := seq*20 + seq%3*8
			if at >= 3000 && at < 11000 {
				at += 180
			}
			return at
		}},
		{"delay_step_180ms_fixed", false, func(seq int) int {
			at := seq * 20
			if at >= 3000 && at < 11000 {
				at += 180
			}
			return at
		}},
		{"stall_200ms", false, func(seq int) int {
			if at := seq * 20; at >= 5000 && at < 5200 {
				return 5200
			}
			return seq * 20
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := replayRTCRelease(t, tc.adaptive, tc.arrival)
			for second := 14; second < 20; second++ {
				if got := medianDuration(r.residence[second]); got < 0 || got > 2*time.Millisecond {
					t.Fatalf("second %d: frames wait %v in the release queue", second, got)
				}
			}
			// Pacing: the cadence's timer catch-up already allowed one frame of
			// lead; re-phasing adds at most one more.
			for i := range r.at {
				n := 0
				for k := i; k < len(r.at) && r.at[k]-r.at[i] < 200*time.Millisecond; k++ {
					n++
				}
				if n > 12 {
					t.Fatalf("%d releases in 200 ms from %v", n, r.at[i])
				}
				if gap := r.at[i] - r.at[max(i-1, 0)]; i > 0 && r.at[i] >= 14*time.Second && (gap < 19*time.Millisecond || gap > 21*time.Millisecond) {
					t.Fatalf("settled cadence broken at %v: %v", r.at[i], gap)
				}
			}
			for i := 1; i < len(r.released); i++ {
				if r.released[i] >= 0 && r.released[i-1] >= 0 && r.released[i] <= r.released[i-1] {
					t.Fatalf("frames reordered: %d after %d", r.released[i], r.released[i-1])
				}
			}
		})
	}
}

// A backlog keeps the full cadence; only the last frame may leave early.
func TestRTCReleaseBacklogKeepsCadence(t *testing.T) {
	stats := &rtcMediaStats{}
	now := time.Unix(100, 0)
	var q rtcAudioRelease
	for i := range 4 {
		pcm := make([]int16, 480)
		pcm[0] = int16(i)
		q.push(pcm, now, stats, "operator_to_carrier")
	}
	want := []time.Duration{0, 20, 40, 50} // ms after the burst
	for i, offset := range want {
		at := now.Add(offset * time.Millisecond)
		if q.count > 0 && at.Add(-time.Millisecond).After(now) && !at.Add(-time.Millisecond).Before(q.due()) {
			t.Fatalf("frame %d due before %v", i, offset)
		}
		f, ok := q.pop(at, stats, "operator_to_carrier")
		if !ok || f.pcm[0] != int16(i) {
			t.Fatalf("frame %d not released at %vms", i, offset)
		}
	}
	if q.count != 0 {
		t.Fatal("frames left", q.count)
	}
}

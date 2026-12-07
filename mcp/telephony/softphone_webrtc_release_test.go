package main

import (
	"encoding/binary"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/pion/rtp"
)

// Stamps every decoded frame with its RTP sequence number in the last three
// samples (base 64, so a pause frame stays silent); concealment is all -1.
// Speech frames are loud enough that the pause detector never sees a pause.
type rtcSequenceDecoder struct{ speech bool }

func (d rtcSequenceDecoder) decode(p []byte, out []int16) (int, error) {
	seq := int(binary.BigEndian.Uint16(p))
	for i := range 477 {
		out[i] = 0
		if d.speech {
			out[i] = int16(2000 + (seq*477+i)%7*700)
			if i%2 == 1 {
				out[i] = -out[i]
			}
		}
	}
	out[477], out[478], out[479] = int16(seq/4096%64), int16(seq/64%64), int16(seq%64)
	return 480, nil
}
func (rtcSequenceDecoder) recover(_ []byte, out []int16, _ bool) (int, error) {
	for i := range 480 {
		out[i] = -1
	}
	return 480, nil
}
func (rtcSequenceDecoder) Close() {}

func rtcFrameSequence(pcm []int16) int {
	if pcm[479] < 0 {
		return -1
	}
	return int(pcm[477])*4096 + int(pcm[478])*64 + int(pcm[479])
}

type rtcPathReplay struct {
	delay    map[int][]int         // second -> ms from the frame's send time to the carrier pacer sending it
	reserve  map[int]time.Duration // second -> jitter reserve at its end
	at       []time.Duration       // release times since the start
	released []int
	stats    *rtcMediaStats
}

// Runs jitter -> decode -> release -> carrier pacer at 1 ms resolution. Packets
// are sent every 20 ms from 0 and arrive at arrival(seq) ms. The pacer sends
// one queued frame per 20 ms tick at phase ms, like sipRTPPacer, and leaves an
// empty tick as a gap: no release schedule can lower its delay, only a drop.
func replayRTCPath(t *testing.T, adaptive, speech bool, phase, seconds int, arrival func(seq int) int) rtcPathReplay {
	t.Helper()
	type packet struct{ seq, at int }
	var input []packet
	for seq := 0; seq < seconds*50; seq++ {
		input = append(input, packet{seq, arrival(seq)})
	}
	slices.SortStableFunc(input, func(a, b packet) int { return a.at - b.at })
	j := rtcJitter{adaptive: adaptive}
	out := rtcPathReplay{delay: map[int][]int{}, reserve: map[int]time.Duration{}, stats: &rtcMediaStats{}}
	var timeline rtcDecodeTimeline
	var release rtcAudioRelease
	pcm := make([]int16, 2880)
	base := time.Unix(100, 0)
	var pacer []int
	next := 0
	for ms := 0; ms < seconds*1000+500; ms++ {
		now := base.Add(time.Duration(ms) * time.Millisecond)
		for ; next < len(input) && input[next].at <= ms; next++ {
			payload := binary.BigEndian.AppendUint16(nil, uint16(input[next].seq))
			j.push(&rtp.Packet{Header: rtp.Header{SSRC: 42, SequenceNumber: uint16(input[next].seq), Timestamp: uint32(input[next].seq * 960)}, Payload: payload}, now)
		}
		for p := j.pop(now); p != nil; p = j.pop(now) {
			decodeRTCPacket(p, &j, &timeline, &release, rtcSequenceDecoder{speech}, pcm, out.stats, "operator_to_carrier", true, now, 0)
		}
		out.reserve[ms/1000] = j.reserve
		if f, ok := release.pop(now, out.stats, "operator_to_carrier"); ok {
			out.at = append(out.at, now.Sub(base))
			seq := rtcFrameSequence(f.pcm)
			out.released = append(out.released, seq)
			pacer = append(pacer, seq)
		}
		if ms%20 == phase && len(pacer) > 0 {
			if seq := pacer[0]; seq >= 0 {
				out.delay[ms/1000] = append(out.delay[ms/1000], ms-seq*20)
			}
			pacer = pacer[1:]
		}
	}
	return out
}

func medianInt(values []int) int {
	if len(values) == 0 {
		return -1
	}
	v := slices.Clone(values)
	slices.Sort(v)
	return v[len(v)/2]
}

// A burst shorter than the 180 ms recovery used to stay queued as 40-100 ms of
// added delay for the rest of the call, and a shrinking jitter reserve never
// gave its time back. The release queue now drains a standing backlog, so the
// delay the carrier sees returns to its level before the fault.
func TestRTCReleaseReturnsToBaselineDelay(t *testing.T) {
	jitter := func(seq int) int { return seq*20 + seq%3*8 }
	stall := func(from, ms int, arrive func(int) int) func(int) int {
		return func(seq int) int {
			if at := arrive(seq); at >= from && at < from+ms {
				return from + ms
			}
			return arrive(seq)
		}
	}
	flat := func(seq int) int { return seq * 20 }
	for _, tc := range []struct {
		name     string
		adaptive bool
		seconds  int
		arrival  func(seq int) int
		// Allowed end-of-call delay above the start beyond the adaptive
		// reserve's own growth, which its window keeps after the fault.
		extra int
	}{
		{"healthy", true, 20, jitter, 0},
		{"stall_100ms", false, 20, stall(5000, 100, flat), 0},
		{"stall_160ms", false, 20, stall(5000, 160, flat), 0},
		{"stall_200ms", false, 20, stall(5000, 200, flat), 0},
		{"stall_140ms_adaptive", true, 20, stall(9000, 140, jitter), 0},
		{"delay_step_180ms_fixed", false, 20, func(seq int) int {
			if at := seq * 20; at >= 3000 && at < 11000 {
				return at + 180
			}
			return seq * 20
		}, 0},
		// Late packets bypass the reserve during the step; at some pacer
		// phases the carrier pacer keeps one frame of their arrival jitter.
		{"delay_step_180ms_adaptive", true, 20, func(seq int) int {
			at := jitter(seq)
			if at >= 3000 && at < 11000 {
				at += 180
			}
			return at
		}, 20},
		// The reserve grows during 4 s of 0-75 ms jitter, then shrinks back
		// 0.125 ms per packet. Speech may keep the last sub-frame lag, under
		// the half-frame drain threshold: at most one frame at the pacer.
		{"jitter_episode_then_clean", true, 40, func(seq int) int {
			if at := seq * 20; at >= 2000 && at < 6000 {
				return at + seq%4*25
			}
			return seq * 20
		}, 20},
	} {
		for _, speech := range []bool{false, true} {
			for _, phase := range []int{0, 7, 14} {
				t.Run(fmt.Sprintf("%s/speech=%v/phase=%d", tc.name, speech, phase), func(t *testing.T) {
					r := replayRTCPath(t, tc.adaptive, speech, phase, tc.seconds, tc.arrival)
					before := medianInt(r.delay[1])
					for second := tc.seconds - 3; second < tc.seconds; second++ {
						reserve := int((r.reserve[second] - r.reserve[1]) / time.Millisecond)
						if got := medianInt(r.delay[second]); got < 0 || got > before+reserve+tc.extra {
							t.Fatalf("second %d: carrier delay %d ms, %d ms before the fault, reserve %+d ms", second, got, before, reserve)
						}
					}
					// Pacing: drops reuse a slot, so the release rate never rises.
					for i := range r.at {
						n := 0
						for k := i; k < len(r.at) && r.at[k]-r.at[i] < 200*time.Millisecond; k++ {
							n++
						}
						if n > 11 {
							t.Fatalf("%d releases in 200 ms from %v", n, r.at[i])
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
	}
}

// A paced backlog is released at media cadence; four frames never trigger a drop.
func TestRTCReleaseBacklogKeepsCadence(t *testing.T) {
	stats := &rtcMediaStats{}
	now := time.Unix(100, 0)
	var q rtcAudioRelease
	for i := range 4 {
		pcm := make([]int16, 480)
		pcm[0] = int16(i)
		q.push(pcm, now, stats, "operator_to_carrier")
	}
	for i, offset := range []time.Duration{0, 20, 40, 60} { // ms after the burst
		if offset > 0 {
			if _, ok := q.pop(now.Add((offset-1)*time.Millisecond), stats, "operator_to_carrier"); ok {
				t.Fatalf("frame %d released before %vms", i, offset)
			}
		}
		f, ok := q.pop(now.Add(offset*time.Millisecond), stats, "operator_to_carrier")
		if !ok || f.pcm[0] != int16(i) {
			t.Fatalf("frame %d not released at %vms", i, offset)
		}
	}
	if q.count != 0 || len(stats.snapshot().Events) != 0 {
		t.Fatal("frames left or dropped", q.count, stats.snapshot().Events)
	}
}

// A backlog left by a burst drains one frame at a time: a frame in a pause
// after about 200 ms, speech after about 500 ms, each reported.
func TestRTCReleaseDrainsStandingBacklog(t *testing.T) {
	for _, tc := range []struct {
		name   string
		speech bool
		every  time.Duration
	}{
		{"pause", false, 200 * time.Millisecond},
		{"speech", true, 500 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stats := &rtcMediaStats{}
			start := time.Unix(100, 0)
			var q rtcAudioRelease
			frame := func(seq int) []int16 {
				pcm := make([]int16, 480)
				payload := binary.BigEndian.AppendUint16(nil, uint16(seq))
				rtcSequenceDecoder{tc.speech}.decode(payload, pcm)
				return pcm
			}
			// A four-frame burst, then one frame per 20 ms: three stand.
			seq := 0
			for ; seq < 4; seq++ {
				q.push(frame(seq), start, stats, "operator_to_carrier")
			}
			var drops []time.Duration
			var released []int
			for ms := 0; ms < 4000; ms++ {
				now := start.Add(time.Duration(ms) * time.Millisecond)
				if ms > 0 && ms%20 == 0 {
					q.push(frame(seq), now, stats, "operator_to_carrier")
					seq++
				}
				before := len(stats.snapshot().Events)
				f, ok := q.pop(now, stats, "operator_to_carrier")
				if ok {
					released = append(released, rtcFrameSequence(f.pcm))
				}
				if events := stats.snapshot().Events; len(events) > before {
					e := events[len(events)-1]
					if e.Reason != "webrtc_capture_release_backlog" || e.DurationMS != 20 {
						t.Fatalf("unexpected drop %+v", e)
					}
					drops = append(drops, now.Sub(start))
				}
			}
			if len(drops) != 3 {
				t.Fatalf("drops at %v, want 3", drops)
			}
			// The successor that takes a dropped frame's slot starts the next run.
			for i, at := range drops {
				gap := at
				if i > 0 {
					gap = at - drops[i-1]
				}
				if gap < tc.every-20*time.Millisecond || gap > tc.every {
					t.Fatalf("drops at %v, want every %v", drops, tc.every)
				}
			}
			// Each drop skips exactly one frame; at the end each frame leaves
			// as soon as it arrives.
			if skipped := released[len(released)-1] + 1 - len(released); skipped != 3 || q.count != 0 || stats.snapshot().IngressDiscardedMS != 60 {
				t.Fatal("backlog left", skipped, q.count, stats.snapshot().IngressDiscardedMS)
			}
		})
	}
}

// Arrival jitter within the reserve never leaves a frame standing: no drop.
func TestRTCReleaseKeepsJitteredStream(t *testing.T) {
	for _, speech := range []bool{false, true} {
		r := replayRTCPath(t, false, speech, 0, 20, func(seq int) int { return seq*20 + (seq*17)%21 })
		for i := 1; i < len(r.released); i++ {
			if r.released[i] != r.released[i-1]+1 {
				t.Fatalf("frame %d followed %d", r.released[i], r.released[i-1])
			}
		}
		if s := r.stats.snapshot(); s.IngressDiscardedMS != 0 || len(r.released) < 990 {
			t.Fatal("jittered stream altered", s.IngressDiscardedMS, len(r.released))
		}
	}
}

// A lost packet is concealed in its own slot: the release never goes a frame
// without audio, no frame is left standing, and nothing is dropped. Before,
// the concealment came with the next packet's slot: a 20 ms hole, then a frame
// that stood behind its neighbour for the rest of the call.
func TestRTCLossConcealedInItsOwnSlot(t *testing.T) {
	for _, phase := range []int{0, 7, 14} {
		r := replayRTCPath(t, false, true, phase, 20, func(seq int) int {
			if seq%97 == 50 || seq == 700 || seq == 701 {
				return 1 << 30 // lost
			}
			return seq*20 + (seq*17)%21
		})
		for i := 1; i < len(r.at); i++ {
			if gap := r.at[i] - r.at[i-1]; gap > 21*time.Millisecond {
				t.Fatalf("phase %d: no audio for %v at %v", phase, gap, r.at[i])
			}
		}
		before := medianInt(r.delay[0])
		for second := 1; second < 20; second++ {
			if got := medianInt(r.delay[second]); got != before {
				t.Fatalf("phase %d second %d: carrier delay %d ms, %d ms at the start", phase, second, got, before)
			}
		}
		if s := r.stats.snapshot(); s.IngressDiscardedMS != 0 || s.IngressConcealedMS != 240 {
			t.Fatal("loss handling changed audio", s.IngressDiscardedMS, s.IngressConcealedMS)
		}
	}
}

package main

import (
	"encoding/binary"
	"fmt"
	"math/rand"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

type rtcStandingReplay struct {
	silent     map[int]int // second -> ms of the adviser's audio the carrier never got
	recoveries uint64
	maxAge     time.Duration
}

func (r rtcStandingReplay) total() (ms int) {
	for _, n := range r.silent {
		ms += n
	}
	return ms
}

// Runs jitter -> decode -> release -> carrier pacer at 1 ms resolution, like
// replayRTCPath, with the two rules that decide whether a late stream is heard:
// recovery may re-anchor the timeline, and the carrier drops audio older than
// liveAudioMaxAge. Packet seq carries media time seq*20 and arrives at
// arrival(seq) ms.
func replayRTCStanding(adaptive bool, phase, seconds int, arrival func(seq int) int) rtcStandingReplay {
	type packet struct{ seq, at int }
	type paced struct {
		seq    int
		source time.Time
	}
	var input []packet
	for seq := 0; seq < seconds*50; seq++ {
		if at := arrival(seq); at < seconds*1000 {
			input = append(input, packet{seq, at})
		}
	}
	slices.SortStableFunc(input, func(a, b packet) int { return a.at - b.at })
	j := rtcJitter{adaptive: adaptive, validate: func([]byte) bool { return true }}
	stats := &rtcMediaStats{}
	out := rtcStandingReplay{silent: map[int]int{}}
	var timeline rtcDecodeTimeline
	var release rtcAudioRelease
	pcm := make([]int16, 2880)
	base := time.Unix(100, 0)
	heard := map[int]bool{}
	var queue []paced
	next := 0
	for ms := 0; ms < seconds*1000+500; ms++ {
		now := base.Add(time.Duration(ms) * time.Millisecond)
		for ; next < len(input) && input[next].at <= ms; next++ {
			seq := input[next].seq
			payload := binary.BigEndian.AppendUint16(nil, uint16(seq))
			j.push(&rtp.Packet{Header: rtp.Header{SSRC: 42, SequenceNumber: uint16(seq), Timestamp: uint32(seq * 960)}, Payload: payload}, now)
			if release.epoch != j.epoch {
				release.resetTimeline(stats, "operator_to_carrier", j.epoch, now)
				timeline.valid = false
			}
		}
		for p := j.pop(now); p != nil; p = j.pop(now) {
			decodeRTCPacket(p, &j, &timeline, &release, rtcSequenceDecoder{speech: true}, pcm, stats, "operator_to_carrier", true, now, 0)
		}
		if f, ok := release.pop(now, stats, "operator_to_carrier"); ok {
			queue = append(queue, paced{rtcFrameSequence(f.pcm), f.source})
		}
		for ms%20 == phase && len(queue) > 0 {
			f := queue[0]
			queue = queue[1:]
			if age := now.Sub(f.source); age < liveAudioMaxAge {
				out.maxAge = max(out.maxAge, age)
				heard[f.seq] = true
				break
			}
		}
	}
	for _, p := range input {
		if !heard[p.seq] {
			out.silent[p.at/1000] += 20
		}
	}
	out.recoveries = j.epoch
	return out
}

// A capture pause of gap ms carries only one 20 ms frame, and nothing catches
// up: every later packet stays gap-20 ms behind its media time.
func rtcCapturePauses(gap int, at ...int) func(int) int {
	return func(seq int) int {
		ms := seq * 20
		late := 0
		for _, second := range at {
			if ms >= second*1000 {
				late += gap - 20
			}
		}
		return ms + late
	}
}

func rtcJittered(arrival func(int) int, spread int) func(int) int {
	random := rand.New(rand.NewSource(7))
	extra := make([]int, 60*50)
	for i := range extra {
		extra[i] = random.Intn(spread + 1)
	}
	return func(seq int) int { return arrival(seq) + extra[seq%len(extra)] }
}

func worstRTCStanding(seconds int, arrival func(int) int) (silent int, recoveries uint64) {
	for _, phase := range []int{0, 6, 13, 19} {
		for _, adaptive := range []bool{false, true} {
			r := replayRTCStanding(adaptive, phase, seconds, arrival)
			silent, recoveries = max(silent, r.total()), max(recoveries, r.recoveries)
		}
	}
	return silent, recoveries
}

// Between about 240 and 370 ms the adviser used to stay unheard for the rest of
// the call: too old for the release and the carrier, not late enough for the
// jitter recovery. Whatever the delay is, only a moment may be lost now.
func TestRTCStandingDelayKeepsTheAdviserHeard(t *testing.T) {
	for _, jitter := range []int{0, 15, 30} {
		for late := 180; late <= 420; late += 20 {
			silent, recoveries := worstRTCStanding(20, rtcJittered(rtcCapturePauses(late+20, 5), jitter))
			if silent > 200 || recoveries > 1 {
				t.Errorf("%d ms late with %d ms jitter: %d ms unheard, %d recoveries", late, jitter, silent, recoveries)
			}
		}
	}
}

// The reported call: pauses of about 0.1 s add up until the voice is lost.
func TestRTCRepeatedCapturePausesKeepTheAdviserHeard(t *testing.T) {
	seconds := func(count, every int) (at []int) {
		for i := range count {
			at = append(at, 5+i*every)
		}
		return at
	}
	for name, tc := range map[string]struct {
		arrival func(int) int
		silent  int
	}{
		"no pause":               {rtcCapturePauses(100), 0},
		"two pauses":             {rtcCapturePauses(100, seconds(2, 5)...), 40},
		"three pauses":           {rtcCapturePauses(100, seconds(3, 5)...), 200},
		"ten pauses":             {rtcCapturePauses(100, seconds(10, 5)...), 500},
		"a pause every second":   {rtcCapturePauses(100, seconds(50, 1)...), 2500},
		"longer pauses, 0.126 s": {rtcCapturePauses(126, seconds(10, 5)...), 500},
	} {
		silent, recoveries := worstRTCStanding(60, tc.arrival)
		t.Logf("%s: %d ms unheard in 60 s, %d recoveries", name, silent, recoveries)
		if silent > tc.silent {
			t.Errorf("%s: %d ms unheard, want at most %d", name, silent, tc.silent)
		}
	}
}

// Delay that comes and goes on its own is not a new clock.
func TestRTCTemporaryDelayKeepsTheTimeline(t *testing.T) {
	late := func(peak, from, to int) func(int) int {
		return func(seq int) int {
			if ms := seq * 20; ms >= from && ms < to {
				return ms + peak
			}
			return seq * 20
		}
	}
	burst := func(stall int) func(int) int {
		return func(seq int) int {
			if ms := seq * 20; ms >= 5000 && ms < 5000+stall {
				return 5000 + stall
			}
			return seq * 20
		}
	}
	for name, arrival := range map[string]func(int) int{
		"steady":                 rtcCapturePauses(20),
		"30 ms jitter":           rtcJittered(rtcCapturePauses(20), 30),
		"60 ms jitter":           rtcJittered(rtcCapturePauses(20), 60),
		"standing 140 ms":        rtcCapturePauses(160, 5),
		"200 ms late for 0.1 s":  late(200, 5000, 5100),
		"200 ms delivery burst":  burst(200),
		"300 ms delivery burst":  burst(300),
		"500 ms delivery burst":  burst(500),
		"one packet 250 ms late": late(250, 5000, 5020),
	} {
		if _, recoveries := worstRTCStanding(12, arrival); recoveries != 0 {
			t.Errorf("%s: timeline replaced %d times", name, recoveries)
		}
	}
}

// A browser whose audio device has a large buffer sends n packets at a time, at
// the time of the last. Jitter moves the group, not the packets inside it.
func rtcGrouped(arrival func(int) int, n, spread int) func(int) int {
	random := rand.New(rand.NewSource(3))
	extra := make([]int, 60*50)
	for i := range extra {
		extra[i] = random.Intn(spread + 1)
	}
	return func(seq int) int { return arrival(seq-seq%n+n-1) + extra[seq/n] }
}

// Grouped packets used to be taken for a backlog, all but the newest of which
// is dropped, and never proved a new clock: 30 to 48 s of 60 went unheard.
func TestRTCGroupedPacketsKeepTheAdviserHeard(t *testing.T) {
	for n := 2; n <= 5; n++ {
		for _, jitter := range []int{0, 20} {
			for _, late := range []int{0, 80, 120, 140, 160, 180, 200, 240, 300, 400} {
				silent, recoveries := worstRTCStanding(20, rtcGrouped(rtcCapturePauses(late+20, 5), n, jitter))
				if silent > 600 || recoveries > 2 {
					t.Errorf("groups of %d, %d ms late, %d ms jitter: %d ms unheard, %d recoveries", n, late, jitter, silent, recoveries)
				}
				if late == 0 && recoveries != 0 {
					t.Errorf("groups of %d, %d ms jitter: healthy timeline replaced", n, jitter)
				}
			}
			silent, _ := worstRTCStanding(30, rtcGrouped(rtcCapturePauses(100, 4, 8, 12, 16, 20), n, jitter))
			if silent > 1000 { // up to 0.2 s for each pause
				t.Errorf("groups of %d, five pauses, %d ms jitter: %d ms unheard", n, jitter, silent)
			}
		}
	}
}

// The same three pauses through the real receive loop, over a real connection:
// the voice must still be coming out, young enough for the carrier, at the end.
func TestRTCCapturePausesOnTheWire(t *testing.T) {
	for _, group := range []int{1, 3} {
		t.Run(fmt.Sprintf("%d at a time", group), func(t *testing.T) {
			t.Parallel()
			testRTCCapturePausesOnTheWire(t, group)
		})
	}
}

func testRTCCapturePausesOnTheWire(t *testing.T, group int) {
	stats := &rtcMediaStats{}
	done := make(chan struct{})
	var mu sync.Mutex
	var heard []time.Time
	track := rtcLoopback(t, func(remote *webrtc.TrackRemote) {
		receiveRTCAudio(remote, stats, done, func() {}, true, func(_ []int16, source time.Time) {
			if now := time.Now(); now.Sub(source) < liveAudioMaxAge {
				mu.Lock()
				heard = append(heard, now)
				mu.Unlock()
			}
		}, "distribution")
	})
	defer close(done)
	speech := rtcRecoverySpeech(t)
	next := time.Now()
	for seq := range 200 {
		if seq == 25 || seq == 40 || seq == 55 {
			next = next.Add(100 * time.Millisecond) // 300 ms late in all
		}
		if seq%group == 0 {
			time.Sleep(time.Until(next.Add(time.Duration(group-1) * 20 * time.Millisecond)))
		}
		if err := track.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: uint16(seq), Timestamp: uint32(seq * 960)}, Payload: speech[seq]}); err != nil {
			t.Fatal(err)
		}
		next = next.Add(20 * time.Millisecond)
	}
	end := time.Now()
	mu.Lock()
	defer mu.Unlock()
	last := 0
	for _, at := range heard {
		if end.Sub(at) < 2*time.Second {
			last++
		}
	}
	timing := stats.snapshot().Timing
	if last < 70 {
		t.Fatalf("%d of the last 100 frames usable, %d recoveries", last, timing.Resynchronizations)
	}
	if !slices.ContainsFunc(timing.Events, func(e rtcTimingEvent) bool {
		return e.Kind == "resynchronized" && e.Reason == "standing_delay"
	}) {
		t.Fatalf("recovery not reported: %+v", timing)
	}
}

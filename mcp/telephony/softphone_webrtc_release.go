package main

import "time"

// Decode can catch up in a burst after a scheduler/network pause. Keep a fixed
// 320ms reserve, then release at media cadence so a carrier doesn't receive a
// burst disguised as newly captured speech. Genuine old audio keeps its age.
type rtcReleaseFrame struct {
	pcm    []int16
	source time.Time
	seen   time.Time // the first pop that found it queued
}
type rtcAudioRelease struct {
	epoch         uint64
	recoveryEpoch uint64
	frames        [16]rtcReleaseFrame
	storage       [16][480]int16
	head, count   int
	next          time.Time
	tail          [120]int16
	tailN         int
	crossfade     bool
	// Consecutive releases of a frame that waited at least half a frame.
	standing int
	pause    rtcPauseDetector
}

// Nothing else gives back time a frame spends waiting here: decode adds one
// frame per 20 ms and the queue releases one, so the backlog a delivery stall
// shorter than the 180 ms recovery leaves, or the lag behind a cadence that the
// jitter reserve moved away from, stays as delay for the rest of the call. The
// carrier pacer re-clocks every frame, so only a shorter stream lowers that
// delay: once frames have kept waiting this long, drop one, in a pause first,
// in speech only after longer and with the usual crossfade.
//
// A frame count below rtcReleaseBacklogFrames is not a backlog to jump over: a
// browser whose audio device has a large buffer delivers up to five frames
// together for the whole call. Jumping to the newest one discarded most of
// every group as soon as such a stream was late.
const (
	rtcReleaseBacklogFrames         = 6
	rtcReleaseBacklogPauseReleases  = 10 // 200 ms
	rtcReleaseBacklogSpeechReleases = 25 // 500 ms
)

func (q *rtcAudioRelease) push(pcm []int16, at time.Time, stats *rtcMediaStats, direction string) {
	for len(pcm) > 0 {
		n := min(480, len(pcm))
		if q.count == len(q.frames) {
			old := q.frames[q.head]
			stats.drop("webrtc_capture_release_overflow", direction, 0, len(old.pcm)*1000/24000)
			q.frames[q.head] = rtcReleaseFrame{}
			q.head = (q.head + 1) % len(q.frames)
			q.count--
		}
		slot := (q.head + q.count) % len(q.frames)
		copy(q.storage[slot][:], pcm[:n])
		q.frames[slot] = rtcReleaseFrame{pcm: q.storage[slot][:n], source: at}
		q.count++
		atomicMax(&stats.captureMaxQueue, int64(q.count*20))
		pcm = pcm[n:]
		at = at.Add(time.Duration(n) * time.Second / 24000)
	}
}
func (q *rtcAudioRelease) pop(now time.Time, stats *rtcMediaStats, direction string) (rtcReleaseFrame, bool) {
	// The receive loop pops after every decode, so this is when a frame arrived.
	for i := range q.count {
		if f := &q.frames[(q.head+i)%len(q.frames)]; f.seen.IsZero() {
			f.seen = now
		}
	}
	if now.Before(q.next) {
		return rtcReleaseFrame{}, false
	}
	// After a pause, a paced backlog can remain at the edge of the shared
	// 250ms source budget forever. Leave room for the loopback and carrier pacer
	// by catching up to the fresh end of a backlog. Never change source times;
	// a single genuinely delayed frame still uses the normal expiry rule.
	recoverBacklog := q.count >= rtcReleaseBacklogFrames && now.Sub(q.frames[q.head].source) >= 180*time.Millisecond
	for recoverBacklog && q.count > 1 && now.Sub(q.frames[q.head].source) > 80*time.Millisecond {
		old := q.frames[q.head]
		q.frames[q.head] = rtcReleaseFrame{}
		q.head = (q.head + 1) % len(q.frames)
		q.count--
		reason := "webrtc_capture_release_recovery"
		if now.Sub(old.source) >= liveAudioMaxAge {
			reason = "webrtc_capture_source_age"
		}
		stats.drop(reason, direction, 0, len(old.pcm)*1000/24000)
		q.crossfade = true
	}
	for q.count > 0 {
		f := q.frames[q.head]
		q.frames[q.head] = rtcReleaseFrame{}
		q.head = (q.head + 1) % len(q.frames)
		q.count--
		if now.Sub(f.source) >= liveAudioMaxAge {
			stats.drop("webrtc_capture_source_age", direction, 0, len(f.pcm)*1000/24000)
			q.crossfade = true
			continue
		}
		step := time.Duration(len(f.pcm)) * time.Second / 24000
		quiet := q.pause.observe(f.pcm) || q.pause.active()
		if now.Sub(f.seen) < step/2 {
			q.standing = 0
		} else if q.standing++; q.standing >= rtcReleaseBacklogSpeechReleases || quiet && q.standing >= rtcReleaseBacklogPauseReleases {
			stats.drop("webrtc_capture_release_backlog", direction, 0, len(f.pcm)*1000/24000)
			q.standing = 0
			q.crossfade = true
			if q.count > 0 {
				continue // its successor takes this slot
			}
			// The next frame arrives after this slot: it restarts the cadence.
			q.next = time.Time{}
			return rtcReleaseFrame{}, false
		}
		// Keep absolute media cadence under ordinary timer lateness. Reset only
		// after a full missed interval; a scheduler pause cannot trigger a
		// catch-up burst, and sub-frame lateness cannot accumulate clock drift.
		if q.next.IsZero() || now.Sub(q.next) >= step {
			q.next = now.Add(step)
		} else {
			q.next = q.next.Add(step)
		}
		if q.crossfade && q.tailN > 0 {
			applyPCMOverlapCrossfade(q.tail[:q.tailN], f.pcm, min(q.tailN, len(f.pcm)))
		}
		q.crossfade = false
		q.tailN = min(len(q.tail), len(f.pcm))
		copy(q.tail[:q.tailN], f.pcm[len(f.pcm)-q.tailN:])
		return f, true
	}
	return rtcReleaseFrame{}, false
}

// Drop only this receiver's old-epoch decoded queue. Retain the rendered tail
// for a short fade; never carry the old loss-repair cursor into the new epoch.
func (q *rtcAudioRelease) resetTimeline(stats *rtcMediaStats, direction string, epoch uint64, now time.Time) {
	if q.epoch == epoch {
		return
	}
	q.epoch = epoch
	if q.next.IsZero() || now.Sub(q.next) > 60*time.Millisecond {
		clear(q.tail[:])
	}
	for q.count > 0 {
		f := q.frames[q.head]
		stats.drop("webrtc_capture_timeline_reset", direction, 0, len(f.pcm)*1000/24000)
		q.frames[q.head] = rtcReleaseFrame{}
		q.head = (q.head + 1) % len(q.frames)
		q.count--
	}
	q.next = time.Time{}
	q.standing = 0
	q.crossfade = true
	q.recoveryEpoch = epoch
}

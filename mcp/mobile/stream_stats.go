package main

import "time"

// Protected by liveStream.mu. Keep only a bounded window of frame times.
// Browser latency is a viewer report and is never used for authorization.
type streamStats struct {
	started, first, last   time.Time
	viewerMS               *int
	generation, reconnects int
	lastError              string
	frames                 []time.Time
}

func (m *streamStats) prune(now time.Time) {
	for len(m.frames) > 0 && now.Sub(m.frames[0]) >= time.Second {
		m.frames = m.frames[1:]
	}
}

func (m *streamStats) frame(now time.Time, gen int) {
	if m.first.IsZero() {
		m.first = now
	} else if gen != m.generation {
		m.reconnects++
	}
	m.generation = gen
	m.last = now
	m.prune(now)
	if len(m.frames) >= 1024 {
		m.frames = m.frames[1:]
	}
	m.frames = append(m.frames, now)
}

func (st *liveStream) picture(ms int) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if ms >= 0 && ms <= 600000 && st.stats.viewerMS == nil && !st.stats.first.IsZero() {
		st.stats.viewerMS = &ms
	}
}

func (h *streamHub) statsFor(s Session) (any, error) {
	h.mu.Lock()
	st := h.streams[s.ID]
	h.mu.Unlock()
	if st == nil || st.s.ProjectID != s.ProjectID {
		return nil, problem("not_found", "no video stream for session")
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	m := &st.stats
	m.prune(time.Now())
	out := map[string]any{"session_id": s.ID, "mode": "stats", "first_frame_ms": m.viewerMS, "runner_first_frame_ms": nil, "fps": len(m.frames), "last_frame_at": nil, "last_error": m.lastError, "reconnect_count": m.reconnects}
	if !m.last.IsZero() {
		out["last_frame_at"] = m.last.UTC().Format(time.RFC3339Nano)
	}
	if !m.first.IsZero() && !m.started.IsZero() {
		out["runner_first_frame_ms"] = m.first.Sub(m.started).Milliseconds()
	}
	return out, nil
}

package engine

import (
	"context"
	"time"
)

// Timing splits an operation's duration into time spent waiting (for a native
// query slot, the database lock or an earlier writer) and the whole call.
type Timing struct {
	Wait  time.Duration
	Total time.Duration
}

// ExecuteTimed is Execute that also reports how long the operation waited.
func (m *Manager) ExecuteTimed(ctx context.Context, scope, op string, r Request) (any, Timing, error) {
	var t Timing
	r.timing = &t
	start := time.Now()
	out, e := m.Execute(ctx, scope, op, r)
	t.Total = time.Since(start)
	return out, t, e
}

// waited records the time from since until the operation holds what it needs.
func (q Query) waited(since time.Time) {
	if q.timing != nil {
		q.timing.Wait = time.Since(since)
	}
}

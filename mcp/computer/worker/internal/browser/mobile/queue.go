package mobile

import (
	"context"
	"time"
)

// Queue is Computer's waiting list for busy phones. Callers that wait for the
// same phone are served oldest first, across projects on a global install;
// only the caller at the head of the line asks Mobile for the phone. Mobile
// still decides whether the phone is free: the line only orders the callers
// that go through Computer.
type Queue interface {
	// Join adds a waiter for device and returns its ticket.
	Join(ctx context.Context, device string) (string, error)
	// Position marks the ticket as still waiting and returns how many live
	// waiters are ahead of it (0 = head of the line).
	Position(ctx context.Context, device, ticket string) (int, error)
	// Waiting returns how many live waiters the device has.
	Waiting(ctx context.Context, device string) (int, error)
	// Leave removes the ticket. It must be safe to call more than once.
	Leave(ctx context.Context, device, ticket string)
}

const defaultQueuePoll = time.Second

// maxQueueRejoins bounds rejoining after a lapsed ticket, so a waiting list
// that keeps failing falls back to plain retries instead of spinning.
const maxQueueRejoins = 3

// SetQueue enables the waiting list for this backend's opens.
func (c *Computer) SetQueue(q Queue) { c.queue = q }

// queueDevice is the phone a queued open waits for. Selector opens (no exact
// device) cannot be lined up for one phone, so they only retry.
func (c *Computer) queueDevice() string {
	if c.queue == nil {
		return ""
	}
	return c.target.DeviceID
}

func (c *Computer) leaveQueue(device, ticket string) {
	if ticket == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c.queue.Leave(ctx, device, ticket)
}

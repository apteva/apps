package mobile

import (
	"context"
	"errors"
	"slices"
	"time"
)

// ErrTicketLapsed reports a waiter that lost its place in line. Any other
// Position error is a failed read and says nothing about the ticket.
var ErrTicketLapsed = errors.New("waiting ticket lapsed")

// Queue is Computer's waiting list for busy phones. Callers that wait for the
// same phone are served oldest first, across projects on a global install;
// only the caller at the head of the line asks Mobile for the phone. Mobile
// still decides whether the phone is free: the line only orders the callers
// that go through Computer.
type Queue interface {
	// Join adds a waiter for device and returns its ticket.
	Join(ctx context.Context, device string) (string, error)
	// Position marks the ticket as still waiting and returns how many live
	// waiters are ahead of it (0 = head of the line). It returns
	// ErrTicketLapsed when the ticket no longer holds a place.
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

// maxQueueErrors bounds consecutive failed reads of the waiting list before
// falling back to plain retries. A ticket keeps its place meanwhile.
const maxQueueErrors = 10

// SetQueue enables the waiting list for this backend's opens.
func (c *Computer) SetQueue(q Queue) { c.queue = q }

// queueDevice is the phone an open lines up for. A selector open (no exact
// device) lines up only when a single usable phone matches it, since Mobile
// could then choose no other. With several matches it only retries.
func (c *Computer) queueDevice(ctx context.Context) string {
	if c.queue == nil {
		return ""
	}
	if c.target.DeviceID != "" {
		return c.target.DeviceID
	}
	args := map[string]any{}
	if c.target.Platform != "" {
		args["platform"] = c.target.Platform
	}
	if c.target.Physical != nil {
		args["physical"] = *c.target.Physical
	}
	var out struct {
		Devices []struct {
			ID       string `json:"id"`
			Platform string `json:"platform"`
			Physical bool   `json:"physical"`
			State    string `json:"state"`
		} `json:"devices"`
	}
	if err := c.invoke(ctx, "mobile_devices", args, &out); err != nil {
		return ""
	}
	only := ""
	for _, d := range out.Devices {
		if d.ID == "" || !slices.Contains([]string{"ready", "configured", "busy"}, d.State) ||
			(c.target.Platform != "" && d.Platform != c.target.Platform) ||
			(c.target.Physical != nil && d.Physical != *c.target.Physical) {
			continue
		}
		if only != "" {
			return ""
		}
		only = d.ID
	}
	return only
}

func (c *Computer) leaveQueue(device, ticket string) {
	if ticket == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c.queue.Leave(ctx, device, ticket)
}

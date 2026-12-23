package cdputil

import (
	"context"
	"fmt"
	"time"
)

// StartupTimeout bounds connecting to a provider's browser. It applies on top
// of the caller's own deadline.
const StartupTimeout = time.Minute

// Caller holds the request a backend is serving. BindRequest runs before a
// browser exists during an open, so the request must also be reachable from
// the provider calls and attached to the browser once it connects.
type Caller struct {
	ctx     context.Context
	release []func()
}

// Bind records the request and associates it with the browser, if there is one.
func (c *Caller) Bind(browserCtx, request context.Context) func() {
	previous := c.ctx
	c.ctx = request
	c.Attach(browserCtx)
	return func() {
		for _, release := range c.release {
			release()
		}
		c.release = nil
		c.ctx = previous
	}
}

// Attach extends the current request to a browser that has just connected.
func (c *Caller) Attach(browserCtx context.Context) {
	if c.ctx != nil && browserCtx != nil {
		c.release = append(c.release, Bind(browserCtx, c.ctx))
	}
}

// Context is the current request, or Background outside of one.
func (c *Caller) Context() context.Context {
	if c.ctx == nil {
		return context.Background()
	}
	return c.ctx
}

// Startup runs teardown if the caller gives up, or StartupTimeout passes, before
// finish is called. chromedp ties a browser's lifetime to the context of its
// first command, so that command cannot simply be given a deadline.
func Startup(request context.Context, teardown func()) (finish func(error) error) {
	ctx, cancel := context.WithTimeout(request, StartupTimeout)
	stop := context.AfterFunc(ctx, teardown)
	return func(err error) error {
		defer cancel()
		if stop() {
			return err
		}
		return fmt.Errorf("browser connection interrupted: %w", ctx.Err())
	}
}

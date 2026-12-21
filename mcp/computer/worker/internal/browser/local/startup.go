package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"
)

// Only errors during Chrome's initial CDP handshake are eligible. Retrying
// OpenSession itself could repeat a navigation or another page-side effect.
type handshakeError struct{ err error }

func (e *handshakeError) Error() string { return e.err.Error() }
func (e *handshakeError) Unwrap() error { return e.err }

func transientStartup(err error) bool {
	var handshake *handshakeError
	if !errors.As(err, &handshake) || errors.Is(err, context.Canceled) {
		return false
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, io.ErrUnexpectedEOF) ||
		strings.Contains(err.Error(), "websocket url timeout reached")
}

func retryStartup(ctx context.Context, launch func() error) error {
	const attempts = 3
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := launch()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		transient := transientStartup(err)
		if !transient || attempt == attempts {
			return fmt.Errorf("local chrome startup (attempts=%d, transient=%t): %w", attempt, transient, err)
		}
		delay := 300 * time.Millisecond << (attempt - 1)
		fmt.Fprintf(os.Stderr, "[BROWSER] transient launch failure on attempt %d/%d, retry in %v\n", attempt, attempts, delay)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

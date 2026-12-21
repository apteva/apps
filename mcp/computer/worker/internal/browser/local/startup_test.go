package local

import (
	"context"
	"errors"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestLocalStartupRetry(t *testing.T) {
	timeout := &handshakeError{errors.New("websocket url timeout reached")}
	for _, tc := range []struct {
		name            string
		failure         error
		succeedAt, want int
		elapsed         time.Duration
	}{
		{"transient", timeout, 2, 2, 300 * time.Millisecond},
		{"connection", &handshakeError{syscall.ECONNREFUSED}, 3, 3, 900 * time.Millisecond},
		{"exhausted", timeout, 0, 3, 900 * time.Millisecond},
		{"missing executable", &handshakeError{errors.New("executable file not found")}, 0, 1, 0},
		{"profile locked", errors.New("Chrome SingletonLock held"), 0, 1, 0},
		{"later timeout", context.DeadlineExceeded, 0, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				calls := 0
				err := retryStartup(t.Context(), func() error {
					calls++
					if calls == tc.succeedAt {
						return nil
					}
					return tc.failure
				})
				if calls != tc.want || time.Since(start) != tc.elapsed || (err == nil) != (tc.succeedAt > 0) {
					t.Fatalf("calls=%d elapsed=%v err=%v", calls, time.Since(start), err)
				}
				if err != nil && (!errors.Is(err, tc.failure) || !strings.Contains(err.Error(), "transient=")) {
					t.Fatalf("missing diagnostics: %v", err)
				}
			})
		})
	}
}

func TestLocalStartupCallerDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		calls := 0
		err := retryStartup(ctx, func() error { calls++; return &handshakeError{context.DeadlineExceeded} })
		if calls != 1 || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("calls=%d err=%v", calls, err)
		}
	})
}

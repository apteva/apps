package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

type authorizationError struct {
	status     int
	code       string // machine-readable refusal reason, e.g. route_not_allowed (0.17.0)
	message    string
	cause      error
	retryAfter time.Duration
}

func (e *authorizationError) Error() string { return e.message }
func (e *authorizationError) Unwrap() error { return e.cause }
func authFailure(status int, message string, cause error) error {
	return &authorizationError{status: status, message: message, cause: cause}
}

// authFailureCode is authFailure with a machine-readable code, returned in
// the response body next to the message and recorded in the request log.
func authFailureCode(status int, code, message string, cause error) error {
	return &authorizationError{status: status, code: code, message: message, cause: cause}
}
func throttleFailure(retryAfter time.Duration) error {
	return &authorizationError{status: http.StatusTooManyRequests, message: "api key request rate exceeded", retryAfter: retryAfter}
}
func authBackendFailure(err error) error {
	if errors.Is(err, context.Canceled) {
		return authFailure(503, "authentication request canceled", err)
	}
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()) {
		return authFailure(504, "authentication service timed out", err)
	}
	return authFailure(502, "authentication service unavailable", err)
}
func (a *App) writeAuthorizationError(w http.ResponseWriter, r *http.Request, err error, row *RequestLog, start time.Time) {
	status, message, code := http.StatusUnauthorized, "authentication rejected", ""
	var failure *authorizationError
	if errors.As(err, &failure) {
		status, message, code = failure.status, failure.message, failure.code
	}
	if r.Context().Err() != nil {
		status = 499
		message = "client request canceled"
		if errors.Is(r.Context().Err(), context.DeadlineExceeded) {
			status = 504
			message = "request timed out"
		}
	}
	row.StatusCode = status
	row.Error = message
	if code != "" {
		row.Error = "[" + code + "] " + message
	}
	deadline, _ := r.Context().Deadline()
	connection := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprint(r.Context().Value(http.LocalAddrContextKey))+"|"+r.RemoteAddr)))[:16]
	cause := err
	if failure != nil && failure.cause != nil {
		cause = failure.cause
	}
	if a.ctx != nil {
		a.ctx.Logger().Warn("gateway authorization failed", "request_id", row.RequestID, "connection_key", connection, "status", status, "parent_context", fmt.Sprint(r.Context().Err()), "parent_deadline", deadline, "elapsed_ms", time.Since(start).Milliseconds(), "cause", safeUpstreamError(cause))
	}
	if errors.Is(context.Cause(r.Context()), errGatewayDeadline) {
		_, _ = writeGatewayFailure(w, r.Context(), err)
		return
	}
	if r.Context().Err() != nil {
		panic(http.ErrAbortHandler)
	}
	if failure != nil && failure.retryAfter > 0 {
		seconds := int(failure.retryAfter.Round(time.Second) / time.Second)
		if seconds < 1 {
			seconds = 1
		}
		w.Header().Set("Retry-After", fmt.Sprint(seconds))
	} else if status == 503 {
		w.Header().Set("Retry-After", "1")
	}
	if code != "" {
		httpErrCode(w, status, code, message)
		return
	}
	httpErr(w, status, message)
}

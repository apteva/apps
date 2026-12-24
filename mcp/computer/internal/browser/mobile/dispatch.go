package mobile

import (
	"context"
	"errors"
	"strings"

	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
)

// notSent marks a failure that happened before any input was sent to Mobile.
// An expired lease or a canceled caller keeps its own meaning, because the
// session ends on those.
func notSent(err error) error {
	if err == nil || errors.Is(err, api.ErrSessionExpired) || errors.Is(err, context.Canceled) {
		return err
	}
	return api.BeforeInput(err)
}

// mobileRefusals are messages Mobile returns only while validating an action,
// before it sends anything to the phone. Mobile's error codes do not survive
// the app-to-app call. Anything not listed here stays uncertain.
var mobileRefusals = []string{
	"ADB typing supports printable ASCII excluding",
	"ADB text requires 1-8192 bytes",
	"unsupported action; ADB supports",
	"key must be home, back or enter",
	"iOS has no system back key",
	"text is required",
	"app_id is required",
	"invalid app_id",
	"url must be HTTP(S), with no embedded credentials",
	"url is too long",
	"no launcher activity found for this app",
	"the phone is offline; the session is paused until it reconnects",
}

func refusedByMobile(err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	for _, refusal := range mobileRefusals {
		if strings.Contains(err.Error(), refusal) {
			return api.BeforeInput(err)
		}
	}
	return err
}

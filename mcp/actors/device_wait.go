package main

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// defaultMobileDeviceWaitSeconds keeps a waiting run from holding one of
	// the few worker slots for long; definitions can raise it to the maximum.
	defaultMobileDeviceWaitSeconds = 120
	maxMobileDeviceWaitSeconds     = 300
	// mobileDeviceWaitMarginSeconds is left for the run's own steps.
	mobileDeviceWaitMarginSeconds = 30
	mobileDeviceBusyCode          = "mobile_device_busy"
)

func validateDeviceWaitSeconds(b actorBrowser) error {
	if b.DeviceWaitSeconds == nil {
		return nil
	}
	if text, ok := b.DeviceWaitSeconds.(string); ok && strings.Contains(text, "{{") {
		return nil
	}
	if b.Backend != "mobile" && !strings.Contains(b.Backend, "{{") {
		return errors.New("definition.browser.device_wait_seconds requires backend=mobile")
	}
	n, ok := wholeNumberArg(b.DeviceWaitSeconds)
	if !ok || n < 0 || n > maxMobileDeviceWaitSeconds {
		return fmt.Errorf("definition.browser.device_wait_seconds must be a whole number from 0 to %d", maxMobileDeviceWaitSeconds)
	}
	return nil
}

// mobileDeviceWait is how long a Mobile open may wait for a busy phone: the
// definition's device_wait_seconds (default 120 s), never more than the run's
// remaining time minus a 30 s margin.
func mobileDeviceWait(b actorBrowser, deadline time.Time) int {
	limit := defaultMobileDeviceWaitSeconds
	if b.DeviceWaitSeconds != nil {
		if n, ok := wholeNumberArg(b.DeviceWaitSeconds); ok {
			limit = max(0, min(n, maxMobileDeviceWaitSeconds))
		}
	}
	room := int(time.Until(deadline)/time.Second) - mobileDeviceWaitMarginSeconds
	return max(0, min(limit, room))
}

// rejectedWaitSeconds reports Computer refusing wait_seconds as an unknown
// argument (Computer before 0.19.0). Only that rejection is retried.
func rejectedWaitSeconds(err error, openArgs map[string]any) bool {
	if _, sent := openArgs["wait_seconds"]; !sent {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "unsupported_argument") && strings.Contains(msg, "wait_seconds")
}

// browserOpenFailure turns Computer's startup result into the run's error.
func browserOpenFailure(out browserSession, openArgs map[string]any) error {
	if out.ErrorCode == mobileDeviceBusyCode {
		device := openDeviceLabel(openArgs)
		return fmt.Errorf("%s: phone %s is in use by another session (waited %d s); nothing was opened, so actors_run_retry is safe", mobileDeviceBusyCode, device, out.WaitedSeconds)
	}
	msg := firstNonEmpty(out.Error, "no session was opened")
	if out.NextStep != "" {
		msg += " Next: " + out.NextStep
	}
	return fmt.Errorf("computer.browser_open %s: %s", out.ErrorCode, msg)
}

func openDeviceLabel(openArgs map[string]any) string {
	if target, ok := openArgs["target"].(*actorSessionTarget); ok && target != nil && target.DeviceID != "" {
		return target.DeviceID
	}
	if id := stringArg(openArgs, "device_id"); id != "" {
		return id
	}
	if id := stringArg(openArgs, "context_id"); id != "" {
		return "for context " + id
	}
	return "(unknown device)"
}

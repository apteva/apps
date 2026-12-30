package main

import (
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// Only the trusted Environment runtime selects the test namespace. Keep it
// on the persisted ID so retries and reconciliation cannot lose the exclusion.
func newPhoneCallID() string {
	id := newCallID()
	if sdk.CurrentEnvironmentID() != "" {
		return "test_" + id
	}
	return id
}

func isTestPhoneCall(id string) bool {
	return strings.HasPrefix(id, "test_") || strings.HasPrefix(id, "leg_test_")
}

func markTestCall(payload map[string]any, id string) {
	if isTestPhoneCall(id) {
		excludeTestPayout(payload)
	}
}

func excludeTestPayout(payload map[string]any) {
	payload["is_test"] = true
	payload["payable"] = false
	payload["payout_eligible"] = false
}

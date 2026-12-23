package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	sdk "github.com/apteva/app-sdk"
)

const phoneInspectStep = "Outcome unknown. Do not repeat the input. Take a screenshot (or use native_read or native_read_list); its result has input_recovery with the arguments to continue."

// usePhoneAware runs one action. On a phone it also tracks an input whose
// outcome is unknown, so the session can continue after the caller has looked
// at the screen, but never by blindly repeating that input. Browser sessions
// pass straight through. Called under actionMu.
func (a *App) usePhoneAware(ctx *sdk.AppCtx, args map[string]any, id, action string, s *session) (any, error) {
	if s.backend != "mobile" {
		return a.useLocked(ctx, args, id, action, s)
	}
	fingerprint := phoneInputFingerprint(args)
	before, wasUncertain := s.pendingReceipt, s.inputUncertain
	if !wasUncertain && before != nil && before.applied && before.input == fingerprint {
		return nil, &actionRecoveryError{map[string]any{
			"error_code": "input_already_applied", "session_id": id, "action": action, "success": false,
			"error":             "You confirmed that this exact input already took effect, so it was not sent again.",
			"action_dispatched": false, "inspection_required": true,
			"recovery": map[string]any{"next_step": "Take a new screenshot. If that screen really needs the same input once more, send it then."},
		}}
	}
	out, err := a.useLocked(ctx, args, id, action, s)
	switch {
	case s.inputUncertain && !wasUncertain:
		s.pendingReceipt = &inputReceipt{id: newSessionID(), action: action, phone: true, input: fingerprint}
	case s.inputUncertain && s.pendingReceipt == nil:
		s.pendingReceipt = before // navigation drops browser receipts only
	}
	r := s.pendingReceipt
	if err != nil || r == nil || !r.phone || action == "verify_input" {
		return out, err
	}
	switch action {
	case "screenshot", "native_read", "native_read_list":
		if !s.inputUncertain {
			s.pendingReceipt = nil // seen again after the confirmation
			return out, err
		}
		r.inspected = true
		if result, ok := out.(map[string]any); ok {
			result["input_recovery"] = r.phoneRecovery(id)
		}
	default:
		if !s.inputUncertain && navigationMayWrite(action) {
			s.pendingReceipt = nil // the caller moved on with another input
		}
	}
	return out, err
}

// phoneRecovery reveals the receipt id only after the screen was read again.
func (r *inputReceipt) phoneRecovery(id string) map[string]any {
	if !r.inspected {
		return map[string]any{"next_step": phoneInspectStep}
	}
	return map[string]any{
		"uncertain_action": r.action, "arguments": r.arguments(id), "required_arguments": []string{"outcome"},
		"next_step": "Decide from this screen whether the uncertain input took effect, then call verify_input with these arguments and outcome=applied or outcome=not_applied. If the screen does not show it, look further first.",
	}
}

func acknowledgePhoneInput(id string, s *session, args map[string]any) (any, error) {
	r := s.pendingReceipt
	if !s.inputUncertain || r == nil || !r.inspected || r.id != stringArg(args, "recovery_id") {
		return nil, errors.New("verify_input requires the pending recovery_id, which a new screenshot or native_read returns in input_recovery after an uncertain phone input")
	}
	outcome := stringArg(args, "outcome")
	if outcome != "applied" && outcome != "not_applied" {
		return nil, errors.New("verify_input on a phone requires outcome=applied or outcome=not_applied, as the new screen shows")
	}
	s.inputUncertain = false
	text := "Recorded that the input did not take effect. You may send it again."
	if outcome == "applied" {
		r.applied = true
		text = "Recorded that the input took effect. Continue after it; do not repeat it."
	} else {
		s.pendingReceipt = nil
	}
	return map[string]any{
		"session_id": id, "success": true, "action": "verify_input", "verified_action": r.action, "outcome": outcome,
		"outcome_verified": false, "acknowledged": true, "action_dispatched": false, "text": text,
	}, nil
}

// phoneInputFingerprint identifies an input by what it does on the phone. The
// typed text is only kept as part of a hash.
func phoneInputFingerprint(args map[string]any) string {
	input := map[string]any{}
	for _, key := range []string{"action", "coordinate", "x", "y", "to_x", "to_y", "text", "key", "app_id", "url", "direction", "amount"} {
		if value, ok := args[key]; ok {
			input[key] = value
		}
	}
	body, _ := json.Marshal(input)
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

package main

import (
	"errors"
	"fmt"
	"strings"

	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/elementread"
)

// A recovery condition has to be chosen before the input. A caller cannot
// clear an uncertain write by pointing to an arbitrary element afterwards.
type inputReceipt struct {
	id, action, selector, text, url, tab string

	// Phones have no DOM marker to verify, so an uncertain phone input is
	// cleared in two steps: a new look at the screen, whose result carries this
	// receipt's id, then a statement of what that screen showed.
	phone     bool
	input     string // fingerprint of the uncertain input
	inspected bool
	applied   bool // the caller confirmed the input took effect
}

func (r *inputReceipt) samePage(s *session) bool {
	tabs, ok := s.comp.(api.TabController)
	return ok && tabs.ActiveTabID() == r.tab && currentURL(s.comp) == r.url
}

func prepareInputReceipt(s *session, args map[string]any) (*inputReceipt, error) {
	if !rawArgPresent(args, "recovery_selector") && !rawArgPresent(args, "recovery_text") {
		return nil, nil
	}
	action := stringArg(args, "action")
	switch action {
	case "click", "double_click", "key", "type", "set_checked", "set_text", "set_temporal", "select_option":
	default:
		return nil, errors.New("recovery_selector and recovery_text require a browser input action")
	}
	selector, text := strings.TrimSpace(stringArg(args, "recovery_selector")), strings.TrimSpace(stringArg(args, "recovery_text"))
	if selector == "" || len(selector) > elementread.MaxSelectorChars || text == "" || len(text) > elementread.MaxTextChars {
		return nil, errors.New("supply both a bounded recovery_selector and exact nonempty recovery_text")
	}
	reader, ok := s.comp.(api.ElementReader)
	tabs, hasTabs := s.comp.(api.TabController)
	if !ok || !hasTabs {
		return nil, errors.New("outcome verification requires browser element and tab support")
	}
	r := &inputReceipt{id: newSessionID(), action: action, selector: selector, text: text, url: currentURL(s.comp), tab: tabs.ActiveTabID()}
	if r.url == "" || r.tab == "" {
		return nil, errors.New("cannot establish the active page for outcome verification")
	}
	before, err := reader.ReadElement(selector, api.ElementReadOptions{})
	if err != nil || !r.samePage(s) || before.Count > 1 || before.Count != len(before.Elements) {
		return nil, errors.New("cannot establish an unambiguous recovery marker before input")
	}
	if before.Count == 1 {
		el := before.Elements[0]
		if el.Truncated || el.Redacted || el.ValueRedacted || el.Text == text {
			return nil, errors.New("recovery marker already matches or cannot be verified; inspect before sending input")
		}
	}
	return r, nil
}

func (r *inputReceipt) arguments(id string) map[string]any {
	return map[string]any{"action": "verify_input", "session_id": id, "recovery_id": r.id}
}

// Called under actionMu. Only positive evidence can release the write block.
// A missing receipt never means that replaying the input is safe.
func verifyInput(id string, s *session, args map[string]any) (any, error) {
	if s.backend == "mobile" {
		return acknowledgePhoneInput(id, s, args)
	}
	r := s.pendingReceipt
	if !s.inputUncertain || r == nil || r.id != stringArg(args, "recovery_id") || rawArgPresent(args, "recovery_selector") || rawArgPresent(args, "recovery_text") {
		return nil, errors.New("verify_input requires the pending recovery_id for this session and its original condition")
	}
	if !r.samePage(s) {
		return nil, errors.New("inspection_required: return to the original page and tab; do not repeat the input")
	}
	reader := s.comp.(api.ElementReader)
	after, err := reader.ReadElement(r.selector, api.ElementReadOptions{})
	if err == nil && after.Count == 1 && len(after.Elements) == 1 && r.samePage(s) {
		el := after.Elements[0]
		if el.Visible && !el.Truncated && !el.Redacted && !el.ValueRedacted && el.Text == r.text {
			s.inputUncertain = false
			s.pendingReceipt = nil
			markSemanticSnapshotDirty(s, r.action)
			return map[string]any{
				"session_id": id, "success": true, "action": "verify_input", "verified_action": r.action,
				"outcome_verified": true, "action_dispatched": false, "recovery_id": r.id,
				"text": "The expected result is visible. Continue after the original input. Do not repeat it.",
			}, nil
		}
	}
	return nil, &actionRecoveryError{map[string]any{
		"session_id": id, "action": "verify_input", "success": false, "error_code": "inspection_required",
		"error":               "Expected result is unconfirmed. Inspect again without repeating the input.",
		"inspection_required": true, "action_dispatched": false, "outcome_verified": false,
		"recovery": map[string]any{"arguments": r.arguments(id)},
	}}
}

func failedInput(id string, s *session, action string, err error, receipt *inputReceipt, completed []map[string]any, step int) *actionRecoveryError {
	safe := api.InputNotDispatched(err)
	code := "input_not_dispatched"
	hint := "Inspect current targets and correct the failed input. Do not repeat completed steps."
	if !safe {
		s.inputUncertain = true
		s.pendingReceipt = receipt
		markSemanticSnapshotDirty(s, action)
		code = "backend_error"
		if isActionTimeoutError(err) {
			code = "action_timeout"
		}
		hint = "Outcome unknown. Inspect without repeating the input."
	}
	if step > 0 {
		code = "batch_step_failed"
	}
	if strings.Contains(err.Error(), "click rejected:") {
		code = "unsafe_click_rejected"
	}
	recovery := map[string]any{"next_step": hint}
	details := map[string]any{"error_code": code, "error": err.Error(), "session_id": id, "action": action, "success": false, "action_completed": false, "retryable": safe, "inspection_required": !safe, "recovery": recovery}
	if safe {
		details["action_dispatched"] = len(completed) > 0
		details["failed_action_dispatched"] = false
		recovery["retry_scope"] = "failed_step_only"
	} else {
		details["dispatch_status"] = "unknown"
		if s.backend == "mobile" {
			recovery["next_step"] = phoneInspectStep
		}
		if receipt != nil {
			recovery["arguments"] = receipt.arguments(id)
			recovery["next_step"] = "Call verify_input to check the original success marker. Never replay the input."
		}
	}
	if step > 0 {
		details["action"] = "batch"
		details["retryable"] = safe && len(completed) == 0
		details["failed_step_retryable"] = safe
		details["failed_step"] = step
		details["completed_steps"] = len(completed)
		details["steps"] = completed
		details["error"] = fmt.Sprintf("step %d (%s) failed after %d completed steps: %v", step, action, len(completed), err)
	}
	return &actionRecoveryError{details}
}

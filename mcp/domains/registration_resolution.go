package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// A submission can only still be in flight for a short time. After this, an
// order without an operation ID was interrupted and will never update itself.
const interruptedSubmissionAge = 15 * time.Minute

const porkbunResumeWindow = 23 * time.Hour

var emailPattern = regexp.MustCompile(`[^\s@"'<>]+@[^\s@"'<>]+`)

// submissionRejected reports whether the registrar itself refused the request,
// so no order exists. 409, 5xx and anything unrecognised stay ambiguous.
func submissionRejected(status int) bool {
	switch status {
	case 400, 401, 403, 404, 422, 429:
		return true
	}
	return false
}

// spaceshipErrorDetail extracts only the documented problem fields and removes
// contact data, so the result is safe to store and return.
func spaceshipErrorDetail(raw json.RawMessage, payload map[string]any) string {
	var body map[string]any
	if json.Unmarshal(raw, &body) != nil {
		return ""
	}
	// The platform wraps provider 404 replies.
	if inner, ok := body["provider_error"].(map[string]any); ok {
		body = inner
	}
	parts := []string{}
	if s := firstString([]map[string]any{body}, "detail", "message", "title"); s != "" {
		parts = append(parts, s)
	}
	if items, ok := body["data"].([]any); ok {
		for _, item := range items {
			row, ok := item.(map[string]any)
			if !ok {
				continue
			}
			text := firstString([]map[string]any{row}, "details", "detail", "message")
			if text == "" {
				continue
			}
			if field := strArg(row, "field"); field != "" {
				text = field + ": " + text
			}
			parts = append(parts, text)
		}
	}
	detail := emailPattern.ReplaceAllString(strings.Join(parts, "; "), "[redacted]")
	if contacts, ok := payload["contacts"].(map[string]any); ok {
		for _, value := range contacts {
			switch v := value.(type) {
			case string:
				if v != "" {
					detail = strings.ReplaceAll(detail, v, "[contact]")
				}
			case []any:
				for _, item := range v {
					if id, ok := item.(string); ok && id != "" {
						detail = strings.ReplaceAll(detail, id, "[contact]")
					}
				}
			}
		}
	}
	return strings.ToValidUTF8(truncate(detail, 500), "")
}

// spaceshipSubmissionFailed records a reply that did not yield an operation ID.
func spaceshipSubmissionFailed(ctx *sdk.AppCtx, in *RegistrationIntent, result *sdk.ExecuteResult, callErr error, payload map[string]any) (any, error) {
	outcome := registrationOutcome{Status: "unknown"}
	reply := "no reply from Spaceship"
	// A platform or transport error is not a Spaceship reply, even if it has a
	// 4xx code, so it never proves that the order was refused.
	if callErr == nil && result != nil {
		outcome.ProviderStatus = result.Status
		outcome.ProviderDetail = spaceshipErrorDetail(result.Data, payload)
		reply = fmt.Sprintf("HTTP %d", result.Status)
		if outcome.ProviderDetail != "" {
			reply += ": " + outcome.ProviderDetail
		}
		if !result.Success && submissionRejected(result.Status) {
			outcome.Status = "failed"
		}
	}
	if outcome.Status == "unknown" {
		outcome.Message = "Spaceship purchase outcome unknown (" + reply + "); do not resubmit. Check the Spaceship account, then close the order with domain_registration_resolve if no order or charge exists."
		if err := registrationTransitionOutcome(ctx, in, outcome); err != nil {
			return nil, fmt.Errorf("%s Status could not be saved: %w", outcome.Message, err)
		}
		return nil, apiError(502, outcome.Message)
	}
	next := "Fix the reported problem, then prepare and confirm a new purchase."
	if outcome.ProviderStatus == 429 {
		next = "Rate limited: wait before you prepare and confirm a new purchase."
	}
	outcome.Message = "Spaceship rejected the registration (" + reply + "). No order was placed. " + next
	if err := registrationTransitionOutcome(ctx, in, outcome); err != nil {
		return nil, fmt.Errorf("%s Status could not be saved: %w", outcome.Message, err)
	}
	return map[string]any{
		"registered": false, "status": "failed", "domain": in.Domain, "confirmation_token": in.Token,
		"provider_status": outcome.ProviderStatus, "provider_detail": outcome.ProviderDetail,
		"rate_limited": outcome.ProviderStatus == 429, "error": outcome.Message,
	}, nil
}

// registrarOwnership reports whether the bound account holds the domain. Only a
// provider 404 (or a complete Porkbun inventory) counts as not owned; any other
// failure is returned as an error because ownership is then not known.
func registrarOwnership(ctx *sdk.AppCtx, bound *sdk.BoundIntegration, domain string, parent context.Context) (map[string]any, bool, error) {
	if bound.AppSlug != "spaceship" && bound.AppSlug != "ovhcloud" {
		row, err := porkbunOwnedDomain(ctx, bound, domain)
		return row, row != nil, err
	}
	var row map[string]any
	var err error
	if bound.AppSlug == "ovhcloud" {
		row, err = (&ovhRegistrar{bound: bound}).owned(ctx, domain, parent)
	} else {
		row, err = spaceshipOwnedDomain(ctx, bound, domain, parent)
	}
	if err != nil {
		var reply *responseError
		if errors.As(err, &reply) && reply.ProviderStatus == 404 {
			return nil, false, nil
		}
		return nil, false, err
	}
	return row, true, nil
}

func resolverIdentity(parent context.Context) string {
	caller := sdk.CallerFrom(parent)
	switch {
	case caller == nil:
		return "operator"
	case caller.SubjectID != "":
		return "user:" + caller.SubjectID
	case caller.AgentID != 0:
		return fmt.Sprintf("agent:%d", caller.AgentID)
	case caller.AppName != "":
		return "app:" + caller.AppName
	}
	return "operator"
}

func parseIntentTime(value string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02 15:04:05", value)
}

func (a *App) toolRegistrationResolve(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return a.resolveRegistration(context.Background(), ctx, args)
}

// resolveRegistration closes a stuck purchase as failed. It never contacts the
// registrar's purchase endpoint and never adds the domain to the inventory.
func (a *App) resolveRegistration(parent context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(strArg(args, "confirmation_token"))
	if token == "" {
		return nil, errors.New("confirmation_token required")
	}
	reference := strings.TrimSpace(strArg(args, "other_order_reference"))
	note := strings.TrimSpace(strArg(args, "note"))
	if len(reference) > 200 || len(note) > 500 {
		return nil, errors.New("other_order_reference is limited to 200 characters and note to 500")
	}
	in, err := dbRegistrationIntentGet(ctx.AppDB(), pid, token)
	if err != nil {
		return nil, err
	}
	if in == nil {
		return nil, apiError(404, "intent not found")
	}
	if err = registrationResolvable(in, time.Now().UTC()); err != nil {
		return nil, err
	}
	if !boolArg(args, "confirm_no_order_or_charge", false) {
		return nil, apiError(409, "check the registrar account first, then set confirm_no_order_or_charge:true only if the user confirms that this submission created no order or charge")
	}
	_, bound, err := a.registrarFor(ctx, in.ConnectionID, pid)
	if err != nil {
		return nil, err
	}
	if bound.AppSlug != in.Provider {
		return nil, apiError(409, "registrar identity changed")
	}
	_, owned, err := registrarOwnership(ctx, bound, in.Domain, parent)
	if err != nil {
		return nil, fmt.Errorf("ownership could not be checked, so the order stays unresolved: %w", err)
	}
	if owned && reference == "" {
		return nil, apiError(409, "the account already owns "+in.Domain+", possibly through this order; pass other_order_reference with the separate order that bought it")
	}
	outcome := registrationOutcome{
		Status: "failed", ProviderStatus: in.ProviderStatus, ProviderDetail: in.ProviderDetail,
		Message:    "Closed manually: no order or charge from this submission.",
		ResolvedBy: resolverIdentity(parent), ResolvedAt: time.Now().UTC().Format(time.RFC3339),
		Reference: reference, Note: note,
	}
	if reference != "" {
		outcome.Message += " Separate order: " + reference + "."
	}
	if err = registrationTransitionOutcome(ctx, in, outcome); err != nil {
		return nil, err
	}
	in, err = dbRegistrationIntentGet(ctx.AppDB(), pid, token)
	if err != nil {
		return nil, err
	}
	result := registrationDetails(in)
	result["owned"] = owned
	return result, nil
}

func registrationResolvable(in *RegistrationIntent, now time.Time) error {
	if in.Status != "unknown" && in.Status != "processing" {
		return apiError(409, "only an unresolved purchase can be closed; this one is "+in.Status)
	}
	if in.OperationID != "" {
		return apiError(409, "the registrar accepted this purchase; use domain_registration_status to follow its operation")
	}
	if in.Status == "processing" {
		updated, err := parseIntentTime(in.UpdatedAt)
		if err != nil || now.Sub(updated) < interruptedSubmissionAge {
			return apiError(409, "the submission may still be in progress; try again 15 minutes after it was sent")
		}
	}
	if in.Provider == "porkbun" {
		attempted, err := parseIntentTime(in.AttemptedAt)
		if err == nil && now.Sub(attempted) <= porkbunResumeWindow {
			return apiError(409, "resume this purchase with the same token first; Porkbun keeps it idempotent for 23 hours")
		}
	}
	return nil
}

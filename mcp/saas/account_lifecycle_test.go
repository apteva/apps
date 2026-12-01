package main

import (
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func useLifecycleClock(t *testing.T, start time.Time) *time.Time {
	t.Helper()
	now := start
	prev := lifecycleNow
	lifecycleNow = func() time.Time { return now }
	t.Cleanup(func() { lifecycleNow = prev })
	return &now
}

// A plan with a 30-day cancellation grace that can be reactivated within it,
// keys on the API Gateway and an action that retires the add-on when the
// grace ends.
func setupGracePlan(t *testing.T, metadata map[string]any) (*App, *sdk.AppCtx, *prepaidStub, *Account, *AccountKey) {
	t.Helper()
	pricing = &pricingCache{}
	pf := newPrepaidStub()
	ctx, db := newTestCtx(t, pf)
	t.Cleanup(func() { db.Close() })
	app := &App{}
	meta := map[string]any{"credential_provider": map[string]any{
		"app": "api", "create_tool": "api_key_create", "revoke_tool": "api_key_revoke",
		"args": map[string]any{"api_slug": "apteva"}, "arg_names": map[string]any{"label": "name", "token_id": "id"},
		"result_paths": map[string]any{"id": "key.id", "secret": "secret", "display": "key.key_prefix"},
	}}
	for k, v := range metadata {
		meta[k] = v
	}
	if _, err := app.toolPlanUpsert(ctx, map[string]any{"key": "one", "name": "One", "metadata": meta}); err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"account_grace_ended", "account_resumed"} {
		if _, err := app.toolPlanActionAdd(ctx, map[string]any{"plan_key": "one", "event": event, "app_name": "addons", "tool_name": event, "args": map[string]any{"account_id": "{{account.id}}"}}); err != nil {
			t.Fatal(err)
		}
	}
	created, err := app.toolAccountCreate(ctx, map[string]any{"owner_email": "acme@example.com", "slug": "acme", "plan_key": "one"})
	if err != nil {
		t.Fatal(err)
	}
	acct := asMap(t, created)["account"].(*Account)
	out, err := app.toolAccountKeysCreate(ctx, map[string]any{"account_id": acct.ID})
	if err != nil {
		t.Fatal(err)
	}
	return app, ctx, pf, acct, asMap(t, out)["key"].(*AccountKey)
}

func callCount(pf *prepaidStub, app, tool string) int {
	pf.platformStub.mu.Lock()
	defer pf.platformStub.mu.Unlock()
	n := 0
	for _, c := range pf.platformStub.calls {
		if c.App == app && c.Tool == tool {
			n++
		}
	}
	return n
}

func TestLifecycle_CancelGraceKeepsKeysThenRetires(t *testing.T) {
	now := useLifecycleClock(t, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	app, ctx, pf, acct, key := setupGracePlan(t, map[string]any{"cancel_grace_days": 30, "reactivation": "within_grace"})
	if _, err := app.toolAccountCancel(ctx, map[string]any{"account_id": acct.ID, "immediate": true}); err != nil {
		t.Fatal(err)
	}
	if len(pf.revoked) != 0 {
		t.Fatalf("keys revoked at cancel despite a grace period: %v", pf.revoked)
	}
	out, err := app.toolAccessCheck(ctx, map[string]any{"account_id": acct.ID, "feature_key": "mail:read"})
	if err != nil {
		t.Fatal(err)
	}
	check := asMap(t, out)
	if check["allowed"] != false || check["cancel_grace_until"] != "2026-12-31T10:00:00Z" {
		t.Fatalf("access check during grace = %v", check)
	}
	// Before the grace ends the worker does nothing.
	*now = now.Add(29 * 24 * time.Hour)
	if err := app.runCancelGrace(ctx); err != nil {
		t.Fatal(err)
	}
	if len(pf.revoked) != 0 || callCount(pf, "addons", "account_grace_ended") != 0 {
		t.Fatal("grace ended early")
	}
	// After it: keys revoked, grace-ended actions run once.
	*now = now.Add(2 * 24 * time.Hour)
	for i := 0; i < 2; i++ {
		if err := app.runCancelGrace(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(pf.revoked) != 1 || pf.revoked[0] != key.TokenID {
		t.Fatalf("revoked=%v, want the account's key", pf.revoked)
	}
	if n := callCount(pf, "addons", "account_grace_ended"); n != 1 {
		t.Fatalf("account_grace_ended actions ran %d times", n)
	}
	// Too late to come back.
	if _, err := app.toolAccountResume(ctx, map[string]any{"account_id": acct.ID}); err == nil || !strings.Contains(err.Error(), "grace period has ended") {
		t.Fatalf("resume after grace: %v", err)
	}
}

func TestLifecycle_ReactivateWithinGrace(t *testing.T) {
	useLifecycleClock(t, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	app, ctx, pf, acct, _ := setupGracePlan(t, map[string]any{"cancel_grace_days": 30, "reactivation": "within_grace"})
	if _, err := app.toolAccountCancel(ctx, map[string]any{"account_id": acct.ID, "immediate": true}); err != nil {
		t.Fatal(err)
	}
	out, err := app.toolAccountResume(ctx, map[string]any{"account_id": acct.ID})
	if err != nil {
		t.Fatal(err)
	}
	got := asMap(t, out)["account"].(*Account)
	if got.Status != StatusActive {
		t.Fatalf("status=%s", got.Status)
	}
	if _, ok := mapFromAny(got.Metadata)[cancelGraceKey]; ok {
		t.Fatalf("grace not cleared: %s", got.Metadata)
	}
	if callCount(pf, "addons", "account_resumed") != 1 {
		t.Fatal("account_resumed actions should run on reactivation")
	}
	if err := app.runCancelGrace(ctx); err != nil {
		t.Fatal(err)
	}
	if len(pf.revoked) != 0 {
		t.Fatalf("a reactivated account lost its keys: %v", pf.revoked)
	}
}

func TestLifecycle_DefaultsKeepTodaysBehaviour(t *testing.T) {
	useLifecycleClock(t, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	app, ctx, pf, acct, key := setupGracePlan(t, nil)
	if _, err := app.toolAccountCancel(ctx, map[string]any{"account_id": acct.ID, "immediate": true}); err != nil {
		t.Fatal(err)
	}
	if len(pf.revoked) != 1 || pf.revoked[0] != key.TokenID {
		t.Fatalf("no grace: keys should be revoked at cancel, got %v", pf.revoked)
	}
	if _, err := app.toolAccountResume(ctx, map[string]any{"account_id": acct.ID}); err == nil || !strings.Contains(err.Error(), "reactivation policy") {
		t.Fatalf("resume without a policy: %v", err)
	}
	// The grace-ended actions still run (right away) so add-ons retire.
	if err := app.runCancelGrace(ctx); err != nil {
		t.Fatal(err)
	}
	if callCount(pf, "addons", "account_grace_ended") != 1 || len(pf.revoked) != 1 {
		t.Fatalf("grace_ended runs=%d revoked=%v", callCount(pf, "addons", "account_grace_ended"), pf.revoked)
	}
}

func TestLifecycle_PolicyValidationAndPaidPlans(t *testing.T) {
	ctx, db := newTestCtx(t, &platformStub{entitled: true})
	defer db.Close()
	app := &App{}
	for _, bad := range []map[string]any{
		{"cancel_grace_days": -1},
		{"cancel_grace_days": 2.5},
		{"reactivation": "sometimes"},
		{"reactivation": "within_grace"},
	} {
		if _, err := app.toolPlanUpsert(ctx, map[string]any{"key": "p", "name": "P", "metadata": bad}); err == nil {
			t.Errorf("metadata %v should be refused", bad)
		}
	}
	if _, err := app.toolPlanUpsert(ctx, map[string]any{"key": "pro", "name": "Pro", "subscription_required": true, "metadata": map[string]any{"reactivation": "always"}}); err != nil {
		t.Fatal(err)
	}
	acct := &Account{ID: "acct_x", PlanKey: "pro", Status: StatusCancelled}
	if err := app.reactivationError(ctx, "proj-test", acct, "resumed"); err == nil || !strings.Contains(err.Error(), "new subscription") {
		t.Fatalf("manual resume of a paid plan: %v", err)
	}
	if err := app.reactivationError(ctx, "proj-test", acct, "subscription.active"); err != nil {
		t.Fatalf("a new subscription should reactivate: %v", err)
	}
}

// Rerunning fulfillment after fixing what failed moves the account on.
func TestLifecycle_FulfillmentRerunRecoversFailedAccount(t *testing.T) {
	pf := &platformStub{entitled: true, failures: map[string]int{"addons:provision": 1}}
	ctx, db := newTestCtx(t, pf)
	defer db.Close()
	app := &App{}
	if _, err := app.toolPlanUpsert(ctx, map[string]any{"key": "one", "name": "One"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolPlanActionAdd(ctx, map[string]any{"plan_key": "one", "event": "account_active", "app_name": "addons", "tool_name": "provision"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolAccountCreate(ctx, map[string]any{"owner_email": "a@example.com", "slug": "acme", "plan_key": "one"}); err == nil {
		t.Fatal("first activation should fail")
	}
	accts, err := dbAccountList(ctx.AppDB(), "proj-test", map[string]any{})
	if err != nil || len(accts) != 1 || accts[0].Status != StatusFailed || accts[0].LastError == "" {
		t.Fatalf("after failure: %+v err=%v", accts, err)
	}
	out, err := app.toolFulfillmentRun(ctx, map[string]any{"account_id": accts[0].ID, "event": "account_active"})
	if err != nil {
		t.Fatal(err)
	}
	res := asMap(t, out)
	got := res["account"].(*Account)
	if res["recovered"] != true || got.Status != StatusActive || got.LastError != "" {
		t.Fatalf("rerun: recovered=%v status=%s last_error=%q", res["recovered"], got.Status, got.LastError)
	}
	n := 0
	for _, c := range pf.calls {
		if c.App == "addons" && c.Tool == "provision" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("provision called %d times, want 2 (failed + rerun)", n)
	}
}

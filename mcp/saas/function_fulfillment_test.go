package main

import (
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

// A Function runs as an ordinary app action on functions_invoke
// (Functions >= 1.25.0): fail_on_error makes a failed run fail the action
// and parse_response gives store a JSON object to read.

func functionPlan(t *testing.T, pf *platformStub, failureMode string) (*sdk.AppCtx, func(slug string) (*Account, error)) {
	t.Helper()
	ctx, db := newTestCtx(t, pf)
	t.Cleanup(func() { db.Close() })
	app := &App{}
	if _, err := app.toolPlanUpsert(ctx, map[string]any{"key": "one", "name": "Apteva One"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolPlanActionAdd(ctx, map[string]any{"plan_key": "one", "event": "account_active", "execution_kind": "function", "tool_name": "x"}); err == nil {
		t.Fatal("execution_kind function is not a kind; Functions are app actions")
	}
	if _, err := app.toolPlanActionAdd(ctx, map[string]any{
		"plan_key": "one", "event": "account_active", "app_name": "functions", "tool_name": "functions_invoke",
		"args": map[string]any{
			"name": "apteva-mail-provision", "fail_on_error": true, "parse_response": true,
			"event": map[string]any{"op": "provision", "account_id": "{{account.id}}", "slug": "{{account.slug}}", "idempotency_key": "{{run.idempotency_key}}"},
		},
		"store":        map[string]any{"metadata.addons.mail": "response_json.addon"},
		"failure_mode": failureMode,
	}); err != nil {
		t.Fatal(err)
	}
	return ctx, func(slug string) (*Account, error) {
		out, err := app.toolAccountCreate(ctx, map[string]any{"owner_email": slug + "@example.com", "slug": slug, "plan_key": "one"})
		if err != nil {
			return nil, err
		}
		acct, _ := dbAccountGet(ctx.AppDB(), "proj-test", asMap(t, out)["account"].(*Account).ID)
		return acct, nil
	}
}

func TestFunctionAction_RunsFunctionAndStoresItsResult(t *testing.T) {
	pf := &platformStub{functionResponse: `{"addon":{"state":"active","domain":"acme.apteva.dev"},"dns":{"MX acme":"set"}}`}
	_, create := functionPlan(t, pf, "")
	acct, err := create("acme")
	if err != nil {
		t.Fatal(err)
	}
	var invoke map[string]any
	for _, c := range pf.calls {
		if c.App == "functions" && c.Tool == "functions_invoke" {
			invoke = c.Input
		}
	}
	event := mapFromAny(invoke["event"])
	if invoke["name"] != "apteva-mail-provision" || event["op"] != "provision" || event["account_id"] != acct.ID || event["slug"] != "acme" {
		t.Fatalf("functions_invoke input = %#v", invoke)
	}
	if key := strFromAny(event["idempotency_key"]); key == "" || strings.Contains(key, "{{") {
		t.Fatalf("event idempotency_key = %q", key)
	}
	mail := mapFromAny(mapFromAny(mapFromAny(acct.Metadata)["addons"])["mail"])
	if mail["domain"] != "acme.apteva.dev" || mail["state"] != "active" {
		t.Fatalf("stored add-on = %#v (metadata %s)", mail, string(acct.Metadata))
	}
}

func TestFunctionAction_FailedFunctionFailsTheAction(t *testing.T) {
	pf := &platformStub{functionStatus: "error"}
	ctx, create := functionPlan(t, pf, "ignore")
	acct, err := create("acme")
	if err != nil {
		t.Fatal(err)
	}
	if mail := mapFromAny(mapFromAny(acct.Metadata)["addons"]); len(mail) != 0 {
		t.Fatalf("a failed Function must store nothing: %s", string(acct.Metadata))
	}
	var status, lastErr string
	if err := ctx.AppDB().QueryRow(`SELECT status, error FROM saas_fulfillment_runs WHERE account_id=? ORDER BY id DESC LIMIT 1`, acct.ID).Scan(&status, &lastErr); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || !strings.Contains(lastErr, "invocation 215") || strings.Contains(lastErr, "secret-ish") {
		t.Fatalf("run status=%q error=%q", status, lastErr)
	}
}

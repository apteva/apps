package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func prepareSpaceshipTest(t *testing.T) (*stubPlatform, *sdk.AppCtx, *App, string) {
	t.Helper()
	plat := newSpaceshipPurchaseStub()
	ctx := newTestCtx(t, plat)
	app := &App{}
	p, err := app.toolDomainRegistrationPrepare(ctx, spaceshipPrepareArgs())
	if err != nil {
		t.Fatal(err)
	}
	return plat, ctx, app, p.(map[string]any)["confirmation_token"].(string)
}

func intentFor(t *testing.T, ctx *sdk.AppCtx, token string) *RegistrationIntent {
	t.Helper()
	in, err := dbRegistrationIntentGet(ctx.AppDB(), "test-proj", token)
	if err != nil || in == nil {
		t.Fatalf("intent: %v %v", in, err)
	}
	return in
}

func TestSpaceshipRegistrantFillsMissingContacts(t *testing.T) {
	other := "2ZdMXpapqp9sle5dl8BlppTJXAzf5"
	for _, explicitTech := range []bool{false, true} {
		plat := newSpaceshipPurchaseStub()
		ctx := newTestCtx(t, plat)
		app := &App{}
		args := spaceshipPrepareArgs()
		want := map[string]string{"registrant": contactIDFixture, "admin": contactIDFixture, "tech": contactIDFixture, "billing": contactIDFixture}
		if explicitTech {
			args["contacts"].(map[string]any)["tech"] = other
			want["tech"] = other
		}
		p, err := app.toolDomainRegistrationPrepare(ctx, args)
		if err != nil {
			t.Fatal(err)
		}
		var shown struct {
			Contacts map[string]string `json:"contacts"`
		}
		if err = json.Unmarshal(p.(map[string]any)["options"].(json.RawMessage), &shown); err != nil {
			t.Fatal(err)
		}
		if _, err = app.toolDomainRegister(ctx, map[string]any{"confirmation_token": p.(map[string]any)["confirmation_token"]}); err != nil {
			t.Fatal(err)
		}
		sent := plat.callsFor("register_domain")[0].Input["contacts"].(map[string]any)
		for role, id := range want {
			if shown.Contacts[role] != id || sent[role] != id {
				t.Fatalf("%s: shown %q sent %v want %q", role, shown.Contacts[role], sent[role], id)
			}
		}
	}
}

func TestSpaceshipReplyClassification(t *testing.T) {
	cases := []struct {
		name    string
		result  *sdk.ExecuteResult
		err     error
		want    string
		limited bool
	}{
		{"400", &sdk.ExecuteResult{Status: 400}, nil, "failed", false},
		{"401", &sdk.ExecuteResult{Status: 401}, nil, "failed", false},
		{"403", &sdk.ExecuteResult{Status: 403}, nil, "failed", false},
		{"404", &sdk.ExecuteResult{Status: 404}, nil, "failed", false},
		{"422", &sdk.ExecuteResult{Status: 422}, nil, "failed", false},
		{"429", &sdk.ExecuteResult{Status: 429}, nil, "failed", true},
		{"409", &sdk.ExecuteResult{Status: 409}, nil, "unknown", false},
		{"500", &sdk.ExecuteResult{Status: 500}, nil, "unknown", false},
		{"503", &sdk.ExecuteResult{Status: 503}, nil, "unknown", false},
		{"418", &sdk.ExecuteResult{Status: 418}, nil, "unknown", false},
		{"200", &sdk.ExecuteResult{Success: true, Status: 200, Data: json.RawMessage(`{"operation_id":"operation123"}`)}, nil, "unknown", false},
		{"202 without operation", &sdk.ExecuteResult{Success: true, Status: 202, Data: json.RawMessage(`{}`)}, nil, "unknown", false},
		{"timeout", nil, errors.New("timeout"), "unknown", false},
		{"platform 404", nil, errors.New("platform HTTP 404: connection not found"), "unknown", false},
		{"nil reply", nil, nil, "unknown", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plat, ctx, app, token := prepareSpaceshipTest(t)
			plat.executeFn = func(_ int64, tool string, _ map[string]any) (*sdk.ExecuteResult, error) {
				if tool == "register_domain" {
					return tc.result, tc.err
				}
				return plat.replyByTool[tool], nil
			}
			out, err := app.toolDomainRegister(ctx, map[string]any{"confirmation_token": token})
			in := intentFor(t, ctx, token)
			if in.Status != tc.want {
				t.Fatalf("status=%s want %s", in.Status, tc.want)
			}
			if tc.want == "failed" {
				if err != nil {
					t.Fatal(err)
				}
				row := out.(map[string]any)
				if row["registered"] != false || row["status"] != "failed" || row["provider_status"] != tc.result.Status || row["rate_limited"] != tc.limited {
					t.Fatalf("result %v", row)
				}
			} else if err == nil {
				t.Fatal("unknown outcome must be an error")
			}
			_, again := app.toolDomainRegister(ctx, map[string]any{"confirmation_token": token, "resume": true})
			if again == nil {
				t.Fatal("same confirmation submitted twice")
			}
			_, prepareErr := app.toolDomainRegistrationPrepare(ctx, spaceshipPrepareArgs())
			if (prepareErr == nil) != (tc.want == "failed") {
				t.Fatalf("new prepare after %s: %v", tc.want, prepareErr)
			}
			if n := len(plat.callsFor("register_domain")); n != 1 {
				t.Fatalf("%d submissions", n)
			}
		})
	}
}

func TestSpaceshipRejectionReasonIsSavedWithoutContactData(t *testing.T) {
	plat, ctx, app, token := prepareSpaceshipTest(t)
	plat.replyByTool["register_domain"] = &sdk.ExecuteResult{Status: 422, Data: json.RawMessage(`{"detail":"The request is invalid.","data":[{"field":"contacts.admin","details":"Admin contact is required"},{"details":"Bad contact ` + contactIDFixture + ` jane@example.org"}],"echo":{"phone":"+33123456789"}}`)}
	out, err := app.toolDomainRegister(ctx, map[string]any{"confirmation_token": token})
	if err != nil {
		t.Fatal(err)
	}
	status, err := app.toolRegistrationStatus(ctx, map[string]any{"confirmation_token": token})
	if err != nil {
		t.Fatal(err)
	}
	for name, row := range map[string]map[string]any{"register": out.(map[string]any), "status": status.(map[string]any)} {
		detail := row["provider_detail"].(string)
		if row["provider_status"] != 422 || !strings.Contains(detail, "contacts.admin: Admin contact is required") || !strings.Contains(row["error"].(string), "HTTP 422") {
			t.Fatalf("%s hides the reason: %v", name, row)
		}
		for _, private := range []string{contactIDFixture, "jane@example.org", "+33123456789"} {
			if strings.Contains(detail, private) || strings.Contains(row["error"].(string), private) {
				t.Fatalf("%s leaks %q", name, private)
			}
		}
	}
	if raw := string(intentFor(t, ctx, token).Raw); raw != "" {
		t.Fatalf("raw reply stored: %s", raw)
	}
}

func unknownOrder(t *testing.T) (*stubPlatform, *sdk.AppCtx, *App, string) {
	t.Helper()
	plat, ctx, app, token := prepareSpaceshipTest(t)
	plat.replyByTool["register_domain"] = &sdk.ExecuteResult{Status: 503}
	if _, err := app.toolDomainRegister(ctx, map[string]any{"confirmation_token": token}); err == nil {
		t.Fatal("expected unknown")
	}
	return plat, ctx, app, token
}

func TestResolveUnknownOrder(t *testing.T) {
	notFound := &sdk.ExecuteResult{Status: 404, Data: json.RawMessage(`{"error":"not_found"}`)}
	cases := []struct {
		name    string
		confirm bool
		info    *sdk.ExecuteResult
		ref     string
		ok      bool
	}{
		{"no confirmation", false, notFound, "", false},
		{"not owned", true, notFound, "", true},
		{"owned without another order", true, nil, "", false},
		{"owned through another order", true, nil, "67fa5c4f-0e83-4664-97cb-d7933429a26d", true},
		{"ownership check failed", true, &sdk.ExecuteResult{Status: 500}, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plat, ctx, app, token := unknownOrder(t)
			if tc.info != nil {
				plat.replyByTool["get_domain_info"] = tc.info
			}
			caller := sdk.WithCaller(t.Context(), &sdk.Caller{AgentID: 7})
			out, err := app.resolveRegistration(caller, ctx, map[string]any{"confirmation_token": token, "confirm_no_order_or_charge": tc.confirm, "other_order_reference": tc.ref})
			in := intentFor(t, ctx, token)
			if !tc.ok {
				if err == nil || in.Status != "unknown" || in.ResolvedBy != "" {
					t.Fatalf("err=%v intent=%+v", err, in)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if in.Status != "failed" || in.ResolvedBy != "agent:7" || in.ResolvedAt == "" || in.ResolutionReference != tc.ref || in.ProviderStatus != 503 {
				t.Fatalf("audit missing: %+v", in)
			}
			if out.(map[string]any)["owned"] != (tc.ref != "") {
				t.Fatalf("owned: %v", out)
			}
			if d, _ := dbDomainGetByName(ctx.AppDB(), "test-proj", "example.com"); d != nil {
				t.Fatal("resolve added inventory")
			}
			if _, err = app.toolDomainRegistrationPrepare(ctx, spaceshipPrepareArgs()); err != nil {
				t.Fatalf("new purchase still blocked: %v", err)
			}
			if len(plat.callsFor("register_domain")) != 1 {
				t.Fatal("resolve submitted a purchase")
			}
		})
	}
}

func TestResolveOnlyClosesStuckOrders(t *testing.T) {
	plat, ctx, app, token := prepareSpaceshipTest(t)
	plat.replyByTool["get_domain_info"] = &sdk.ExecuteResult{Status: 404}
	args := map[string]any{"confirmation_token": token, "confirm_no_order_or_charge": true}
	resolve := func(want bool, why string) {
		t.Helper()
		if _, err := app.toolRegistrationResolve(ctx, args); (err == nil) != want {
			t.Fatalf("%s: %v", why, err)
		}
	}
	set := func(query string, values ...any) {
		t.Helper()
		if _, err := ctx.AppDB().Exec(query, append(values, token)...); err != nil {
			t.Fatal(err)
		}
	}
	resolve(false, "prepared")
	now := time.Now().UTC()
	set(`UPDATE registration_intents SET status='processing',operation_id='operation123',updated_at=? WHERE token=?`, now.Add(-time.Hour).Format(time.RFC3339))
	resolve(false, "accepted operation")
	set(`UPDATE registration_intents SET operation_id='',updated_at=? WHERE token=?`, now.Format(time.RFC3339))
	resolve(false, "submission in flight")
	set(`UPDATE registration_intents SET updated_at=? WHERE token=?`, now.Add(-time.Hour).Format(time.RFC3339))
	args["_project_id"] = "other"
	t.Setenv("APTEVA_PROJECT_ID", "")
	resolve(false, "another project")
	delete(args, "_project_id")
	t.Setenv("APTEVA_PROJECT_ID", "test-proj")
	resolve(true, "interrupted submission")
	resolve(false, "already closed")
	if by := intentFor(t, ctx, token).ResolvedBy; by != "operator" {
		t.Fatal(by)
	}
}

func TestPorkbunResolveWaitsForResumeWindow(t *testing.T) {
	now := time.Now().UTC()
	in := &RegistrationIntent{Provider: "porkbun", Status: "unknown", AttemptedAt: now.Add(-time.Hour).Format(time.RFC3339)}
	if registrationResolvable(in, now) == nil {
		t.Fatal("closed while an idempotent resume is still possible")
	}
	in.AttemptedAt = now.Add(-24 * time.Hour).Format(time.RFC3339)
	if err := registrationResolvable(in, now); err != nil {
		t.Fatal(err)
	}
}

func TestInspectOwnershipOnMissingDomain(t *testing.T) {
	plat, ctx, app, token := unknownOrder(t)
	args := map[string]any{"confirmation_token": token, "inspect_ownership": true}
	for _, tc := range []struct {
		reply *sdk.ExecuteResult
		owned any
	}{
		{plat.replyByTool["get_domain_info"], true},
		{&sdk.ExecuteResult{Status: 404}, false},
		{&sdk.ExecuteResult{Status: 500}, nil},
	} {
		plat.replyByTool["get_domain_info"] = tc.reply
		out, err := app.toolRegistrationStatus(ctx, args)
		if tc.owned == nil {
			if err == nil {
				t.Fatal("provider failure reported as an ownership answer")
			}
			continue
		}
		if err != nil || out.(map[string]any)["owned"] != tc.owned {
			t.Fatalf("%v %v", out, err)
		}
	}
}

package main

import (
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

const ovhOfferFixture = `[{"action":"create","orderable":true,"duration":["P2Y","P1Y"],"pricingMode":"create-default","prices":[{"label":"TOTAL","price":{"currencyCode":"EUR","value":10.2}}]}]`
const ovhItemFixture = `{"cartId":"cart-1","itemId":81,"duration":"P1Y","configurations":[12],"options":[],"settings":{"domain":"example.com","quantity":1,"pricingMode":"create-default"}}`
const ovhQuoteFixture = `{"contracts":[{"url":"https://www.ovh.com/terms.pdf","name":"Domain terms"}],"prices":{"withTax":{"currencyCode":"EUR","value":12.24},"withoutTax":{"currencyCode":"EUR","value":10.2}}}`

func newOVHPurchaseStub() *stubPlatform {
	replies := map[string]*sdk.ExecuteResult{}
	for tool, body := range map[string]string{
		"get_account": `{"ovhSubsidiary":"FR","email":"private@example.com"}`,
		"cart_create": `{"cartId":"cart-1","items":[]}`,
		"cart_delete": "null", "cart_assign": "null",
		"cart_domain_options":         ovhOfferFixture,
		"cart_domain_add":             ovhItemFixture,
		"cart_get":                    `{"cartId":"cart-1","items":[81]}`,
		"cart_item_get":               ovhItemFixture,
		"cart_required_configuration": `[{"label":"OWNER_LEGAL_AGE","type":"bool"},{"label":"OWNER_CONTACT","required":false}]`,
		"cart_configuration_add":      `{"id":12}`,
		"cart_quote":                  ovhQuoteFixture,
		"cart_checkout":               `{"orderId":42,"url":"private-order-url"}`,
		"order_status":                `"notPaid"`,
		"domain_get":                  `{"domain":"example.com","whoisOwner":"private"}`,
	} {
		replies[tool] = &sdk.ExecuteResult{Status: 200, Success: true, Data: json.RawMessage(body)}
	}
	return &stubPlatform{connSlug: "ovhcloud", replyByTool: replies}
}
func ovhArgs() map[string]any {
	return map[string]any{"domain": "example.com", "owner_legal_age": true, "connection_id": 1}
}
func ovhCallCount(p *stubPlatform, tool string) int {
	count := 0
	for _, c := range p.calls {
		if c.Tool == tool {
			count++
		}
	}
	return count
}
func ovhPrepare(t *testing.T, ctx *sdk.AppCtx) map[string]any {
	t.Helper()
	v, err := (&App{}).toolDomainRegistrationPrepare(ctx, ovhArgs())
	if err != nil {
		t.Fatal(err)
	}
	review := v.(map[string]any)
	if review["price"] != "12.24" || review["currency"] != "EUR" || review["years"] != 1 || review["auto_renew"] != nil {
		t.Fatal(review)
	}
	data, _ := json.Marshal(v)
	if strings.Contains(string(data), "cart-1") || strings.Contains(string(data), "private") || !strings.Contains(string(data), "terms.pdf") {
		t.Fatalf("invalid review %s", data)
	}
	return map[string]any{"confirmation_token": review["confirmation_token"], "accept_ovh_terms": true}
}

func TestOVHAvailability(t *testing.T) {
	for _, tc := range []struct {
		name, offers             string
		available, premium, fail bool
	}{
		{"standard", ovhOfferFixture, true, false, false},
		{"premium", strings.Replace(ovhOfferFixture, "create-default", "create-premium", 1), true, true, false},
		{"taken", `[{"action":"transfer","orderable":true}]`, false, false, false},
		{"blocked", `[{"action":"create","orderable":false}]`, false, false, false},
		{"empty", "[]", false, false, false},
		{"malformed", `[{}]`, false, false, true},
		{"null", "null", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newOVHPurchaseStub()
			p.replyByTool["cart_domain_options"].Data = json.RawMessage(tc.offers)
			ctx := newTestCtx(t, p)
			v, err := (&App{}).toolDomainAvailabilityCheck(ctx, ovhArgs())
			if (err != nil) != tc.fail {
				t.Fatalf("error %v", err)
			}
			if len(p.calls) != 4 || p.calls[1].Input["ovhSubsidiary"] != "FR" || p.calls[2].Tool != "cart_domain_options" || p.calls[3].Tool != "cart_delete" {
				t.Fatal(p.calls)
			}
			if err != nil {
				return
			}
			av := v.(map[string]any)["availability"].(*DomainAvailability)
			if av.Available != tc.available || av.Premium != tc.premium || av.ConnectionID != 1 || !av.Known || av.Provider != "ovhcloud" {
				t.Fatal(av)
			}
			if av.Available && (av.Price != "10.2" || av.MinDuration != 1 || av.Currency != "EUR") {
				t.Fatal(av)
			}
		})
	}
}

func TestOVHBatchReusesLookupCart(t *testing.T) {
	p := newOVHPurchaseStub()
	ctx := newTestCtx(t, p)
	v, err := (&App{}).toolDomainAvailabilityCheck(ctx, map[string]any{"connection_id": 1, "domains": []any{"EXAMPLE.com", "example.org", "example.com"}})
	if err != nil || v.(map[string]any)["count"] != 2 || ovhCallCount(p, "cart_domain_options") != 2 || ovhCallCount(p, "cart_create") != 1 || ovhCallCount(p, "cart_delete") != 1 {
		t.Fatal(v, err, p.calls)
	}
}
func TestOVHApprovalCheckoutAndDelivery(t *testing.T) {
	p := newOVHPurchaseStub()
	ctx := newTestCtx(t, p)
	a := &App{}
	args := ovhPrepare(t, ctx)
	token := args["confirmation_token"].(string)
	if ovhCallCount(p, "cart_configuration_add") != 1 || ovhCallCount(p, "cart_checkout") != 0 {
		t.Fatal(p.calls)
	}
	for _, consent := range []any{nil, false, "true"} {
		if _, err := a.toolDomainRegister(ctx, map[string]any{"confirmation_token": token, "accept_ovh_terms": consent}); err == nil {
			t.Fatal("missing explicit agreement")
		}
	}
	if ovhCallCount(p, "cart_checkout") != 0 {
		t.Fatal("early checkout")
	}
	for range 2 {
		out, err := a.toolDomainRegister(ctx, args)
		if err != nil || out.(map[string]any)["registered"] != false {
			t.Fatal(out, err)
		}
	}
	in, _ := dbRegistrationIntentGet(ctx.AppDB(), "test-proj", token)
	if in.OperationID != "42" || in.ProviderDetail != "notPaid" || in.Status != "processing" {
		t.Fatalf("%+v", in)
	}
	if _, err := a.toolDomainRegistrationPrepare(ctx, ovhArgs()); err == nil {
		t.Fatal("pending purchase bypassed")
	}
	p.replyByTool["order_status"].Data = json.RawMessage(`"delivered"`)
	p.replyByTool["domain_get"].Data = json.RawMessage(`{"domain":"other.com"}`)
	if _, err := a.toolRegistrationStatus(ctx, args); err == nil {
		t.Fatal("accepted wrong domain")
	}
	if d, _ := dbDomainGetByName(ctx.AppDB(), "test-proj", "example.com"); d != nil {
		t.Fatal("premature inventory write")
	}
	p.replyByTool["domain_get"].Data = json.RawMessage(`{"domain":"example.com"}`)
	out, err := a.toolRegistrationStatus(ctx, args)
	if err != nil || out.(map[string]any)["status"] != "succeeded" {
		t.Fatal(out, err)
	}
	d, err := dbDomainGetByName(ctx.AppDB(), "test-proj", "example.com")
	if err != nil || d == nil || d.RegistrarSlug != "ovhcloud" || d.ConnectionID != 1 {
		t.Fatal(d, err)
	}
	out, err = a.toolDomainRegister(ctx, args)
	if err != nil || out.(map[string]any)["idempotent_replay"] != true {
		t.Fatal(out, err)
	}
	data, _ := json.Marshal(out)
	if strings.Contains(string(data), "private") || ovhCallCount(p, "cart_checkout") != 1 || ovhCallCount(p, "cart_quote") != 2 {
		t.Fatal(string(data), p.calls)
	}
	for _, c := range p.calls {
		if c.Tool == "cart_checkout" && (c.Input["waiveRetractationPeriod"] != true || c.Input["autoPayWithPreferredPaymentMethod"] != true || c.Input["cartId"] != "cart-1") {
			t.Fatal(c)
		}
	}
}

func TestOVHRejectsCartOrQuoteChanges(t *testing.T) {
	for name, change := range map[string][2]string{
		"price":         {"cart_quote", strings.Replace(ovhQuoteFixture, "12.24", "12.25", 1)},
		"currency":      {"cart_quote", strings.ReplaceAll(ovhQuoteFixture, "EUR", "USD")},
		"terms":         {"cart_quote", strings.Replace(ovhQuoteFixture, "terms.pdf", "new.pdf", 1)},
		"items":         {"cart_get", `{"cartId":"cart-1","items":[81,82]}`},
		"duration":      {"cart_item_get", strings.Replace(ovhItemFixture, "P1Y", "P2Y", 1)},
		"domain":        {"cart_item_get", strings.Replace(ovhItemFixture, "example.com", "other.org", 1)},
		"configuration": {"cart_item_get", strings.Replace(ovhItemFixture, "[12]", "[45]", 1)},
		"transfer":      {"cart_item_get", strings.Replace(ovhItemFixture, "create-default", "transfer-default", 1)},
	} {
		t.Run(name, func(t *testing.T) {
			p := newOVHPurchaseStub()
			ctx := newTestCtx(t, p)
			args := ovhPrepare(t, ctx)
			p.replyByTool[change[0]].Data = json.RawMessage(change[1])
			if _, err := (&App{}).toolDomainRegister(ctx, args); err == nil || ovhCallCount(p, "cart_checkout") != 0 {
				t.Fatal(err, p.calls)
			}
		})
	}
}
func TestOVHUnsupportedOrders(t *testing.T) {
	for _, tc := range []struct {
		key            string
		value          any
		tool, response string
	}{
		{"owner_legal_age", false, "", ""},
		{"years", 2, "", ""},
		{"auto_renew", true, "", ""},
		{"", nil, "cart_domain_options", strings.Replace(ovhOfferFixture, "create-default", "create-premium", 1)},
		{"", nil, "cart_required_configuration", `[{"label":"ACCEPT_CONDITIONS"}]`},
		{"", nil, "cart_quote", `{"prices":{"withoutTax":{"currencyCode":"EUR","value":1}}}`},
	} {
		p := newOVHPurchaseStub()
		ctx := newTestCtx(t, p)
		args := ovhArgs()
		if tc.key != "" {
			args[tc.key] = tc.value
		} else {
			p.replyByTool[tc.tool].Data = json.RawMessage(tc.response)
		}
		if _, err := (&App{}).toolDomainRegistrationPrepare(ctx, args); err == nil || ovhCallCount(p, "cart_checkout") != 0 {
			t.Fatal(args, p.calls)
		}
	}
}
func TestOVHNeverResubmits(t *testing.T) {
	for _, tc := range []struct {
		code int
		want string
	}{{400, "failed"}, {500, "unknown"}, {200, "unknown"}, {0, "unknown"}} {
		p := newOVHPurchaseStub()
		ctx := newTestCtx(t, p)
		args := ovhPrepare(t, ctx)
		p.replyByTool["cart_checkout"] = &sdk.ExecuteResult{Success: tc.code == 200, Status: tc.code, Data: json.RawMessage(`{"private":"sensitive"}`)}
		if tc.code == 0 {
			delete(p.replyByTool, "cart_checkout")
		}
		a := &App{}
		for i := range 2 {
			out, err := a.toolDomainRegister(ctx, args)
			if i == 0 && tc.want == "failed" {
				if err != nil || out.(map[string]any)["status"] != "failed" {
					t.Fatal(out, err)
				}
			} else if err == nil || strings.Contains(err.Error(), "sensitive") {
				t.Fatal(err)
			}
		}
		info, err := a.toolRegistrationStatus(ctx, args)
		if err != nil || info.(map[string]any)["status"] != tc.want || ovhCallCount(p, "cart_checkout") != 1 {
			t.Fatal(info, err, p.calls)
		}
		if tc.want == "unknown" {
			if _, err := a.toolDomainRegistrationPrepare(ctx, ovhArgs()); err == nil {
				t.Fatal("unresolved order replaced")
			}
		}
	}
}

func TestOVHStopsBeforeCheckout(t *testing.T) {
	for _, reason := range []string{"expired", "cancelled", "connection changed", "project changed"} {
		t.Run(reason, func(t *testing.T) {
			p := newOVHPurchaseStub()
			ctx := newTestCtx(t, p)
			a := &App{}
			args := ovhPrepare(t, ctx)
			switch reason {
			case "expired":
				if _, err := ctx.AppDB().Exec("UPDATE registration_intents SET expires_at='2020-01-01T00:00:00Z'"); err != nil {
					t.Fatal(err)
				}
			case "cancelled":
				if _, err := a.toolRegistrationStatus(ctx, map[string]any{"confirmation_token": args["confirmation_token"], "cancel": true}); err != nil {
					t.Fatal(err)
				}
			case "connection changed":
				p.connSlug = "porkbun"
			case "project changed":
				p.connProject = "another-project"
			}
			if _, err := a.toolDomainRegister(ctx, args); err == nil || ovhCallCount(p, "cart_checkout") != 0 {
				t.Fatal(err, p.calls)
			}
		})
	}
}

func TestOVHConcurrentConfirmation(t *testing.T) {
	p := newOVHPurchaseStub()
	ctx := newTestCtx(t, p)
	a := &App{}
	args := ovhPrepare(t, ctx)
	// Model simultaneous approvals that both read the same prepared intent.
	first, err := dbRegistrationIntentGet(ctx.AppDB(), "test-proj", args["confirmation_token"].(string))
	if err != nil {
		t.Fatal(err)
	}
	second := *first
	results := make(chan error, 2)
	for _, in := range []*RegistrationIntent{first, &second} {
		go func() { _, err := a.registerOVH(ctx, in, args); results <- err }()
	}
	err1, err2 := <-results, <-results
	if (err1 == nil) == (err2 == nil) || ovhCallCount(p, "cart_checkout") != 1 {
		t.Fatal(err1, err2, p.calls)
	}
}

func TestOVHCancelledOrderAndOwnership(t *testing.T) {
	p := newOVHPurchaseStub()
	ctx := newTestCtx(t, p)
	a := &App{}
	args := ovhPrepare(t, ctx)
	if _, err := a.toolDomainRegister(ctx, args); err != nil {
		t.Fatal(err)
	}
	p.replyByTool["order_status"].Data = json.RawMessage(`"cancelled"`)
	p.replyByTool["domain_get"] = &sdk.ExecuteResult{Status: 404}
	args["inspect_ownership"] = true
	status, err := a.toolRegistrationStatus(ctx, args)
	if err != nil || status.(map[string]any)["status"] != "failed" || status.(map[string]any)["owned"] != false {
		t.Fatal(status, err)
	}
	if d, _ := dbDomainGetByName(ctx.AppDB(), "test-proj", "example.com"); d != nil {
		t.Fatal("cancelled order in inventory")
	}
	if _, err := a.toolDomainRegister(ctx, args); err == nil || ovhCallCount(p, "cart_checkout") != 1 {
		t.Fatal(err, p.calls)
	}
}

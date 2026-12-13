package main

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

type numberAccountPlatform struct {
	*answerPlatform
	used []int64
}

func (p *numberAccountPlatform) ExecuteIntegrationTool(id int64, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
	p.used = append(p.used, id)
	return p.answerPlatform.ExecuteIntegrationTool(id, tool, input)
}

func purchaseAccounts() *numberAccountPlatform {
	p := multiCarrierPlatform()
	p.bindings["carrier"] = map[string]any{"ids": []any{37, 147, 148}, "default_id": 37}
	p.connectionsByID[37] = p.connectionsByID[11]
	p.credentialsByID[37] = p.credentialsByID[11]
	for _, id := range []int64{147, 148} {
		p.connectionsByID[id] = p.connectionsByID[10]
		p.credentialsByID[id] = &sdk.ConnectionCredentials{Slug: "telnyx", Fields: map[string]string{"connection_id": "app-148"}}
		p.integrationResponsesByConn[id] = map[string]json.RawMessage{
			"search_available_phone_numbers": json.RawMessage(`{"data":[{"phone_number":"+12025550147","phone_number_type":"local","cost_information":{"upfront_cost":"1.00","monthly_cost":"1.00","currency":"USD"},"features":[{"name":"voice"},{"name":"sms"}]}]}`),
			"list_regulatory_requirements":   json.RawMessage(`{"data":[]}`),
			"list_addresses":                 json.RawMessage(`{"data":[]}`),
			"list_requirement_groups":        json.RawMessage(`{"data":[]}`),
			"create_number_order":            json.RawMessage(`{"data":{"id":"order","status":"success"}}`),
			"list_phone_numbers":             json.RawMessage(`{"data":[{"id":"number","phone_number":"+12025550147","features":["voice","sms"]}]}`),
		}
	}
	p.credentialsByID[147].Fields["connection_id"] = "app-147"
	return &numberAccountPlatform{answerPlatform: p}
}

func numberAccountRequest(t *testing.T, a *App, path, body string, status int) map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	a.handleNumbers(w, httptest.NewRequest("POST", "/numbers/"+path+"?project_id=project-a", strings.NewReader(body)))
	if w.Code != status {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
	}
	if status != 200 {
		return nil
	}
	var result map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestNumberAccountSearchAndPurchase(t *testing.T) {
	p := purchaseAccounts()
	a, ctx := withTelephonyTestContext(t, p)
	accounts := numberAccountRequest(t, a, "accounts", "{}", 200)["accounts"].([]any)
	if len(accounts) != 3 || accounts[0].(map[string]any)["is_default"] != true {
		t.Fatal(accounts)
	}
	r := numberAccountRequest(t, a, "search", `{"country":"US","number_type":"local","features":["voice","sms"],"carrier_connection_id":147,"limit":10}`, 200)
	if r["provider"] != "telnyx" || r["carrier_connection_id"] != float64(147) {
		t.Fatal(r)
	}
	if !slices.Equal(p.integrationCalls[0].Input["filter[features]"].([]string), []string{"voice", "sms"}) {
		t.Fatal(p.integrationCalls)
	}
	offer := r["offers"].([]any)[0].(map[string]any)
	token := offer["confirmation_token"].(string)
	intent, err := dbNumberPurchaseIntentGet(ctx.AppDB(), "project-a", token)
	if err != nil || intent == nil || intent.CarrierConnectionID != 147 || offer["carrier_connection_id"] != float64(147) {
		t.Fatal(intent, err)
	}
	for _, path := range []string{"addresses/list", "regulatory/bundles/list", "regulatory/requirements"} {
		result := numberAccountRequest(t, a, path, `{"country":"US","number_type":"local","carrier_connection_id":147}`, 200)
		if result["provider"] != "telnyx" {
			t.Fatal(result)
		}
	}
	if ctx.IntegrationFor("carrier").ConnectionID != 37 {
		t.Fatal("default changed")
	}
	numberAccountRequest(t, a, "purchase", `{}`, 400)
	result := numberAccountRequest(t, a, "purchase", `{"confirmation_token":"`+token+`"}`, 200)
	if result["purchased"] != true || result["carrier_connection_id"] != float64(147) {
		t.Fatal(result)
	}
	count := len(p.used)
	replay, err := a.purchaseNumber(ctx, token, "", "")
	if err != nil || replay["idempotent_replay"] != true || len(p.used) != count {
		t.Fatal(replay, err)
	}
	for i, id := range p.used {
		if id != 147 {
			t.Fatalf("%s used %d", p.integrationCalls[i].Tool, id)
		}
	}
	if last := p.integrationCalls[count-1]; last.Tool != "create_number_order" || last.Input["connection_id"] != "app-147" {
		t.Fatal(last)
	}
}

func TestNumberAccountMCPQuoteSurvivesDefaultChange(t *testing.T) {
	for _, state := range []string{"quoted", "unknown", "purchasing", "removed", "changed"} {
		t.Run(state, func(t *testing.T) {
			p := purchaseAccounts()
			a, ctx := withTelephonyTestContext(t, p)
			value, err := a.toolNumbersSearch(t.Context(), ctx, map[string]any{"country": "US", "carrier_connection_id": int64(148)})
			if err != nil {
				t.Fatal(err)
			}
			offer := value.(map[string]any)["offers"].([]numberOffer)[0]
			if offer.CarrierConnectionID != 148 || !offer.PurchaseReady {
				t.Fatal(offer)
			}
			p.bindings["carrier"] = map[string]any{"ids": []any{37, 147, 148}, "default_id": 147}
			if state == "removed" {
				p.bindings["carrier"] = int64(147)
			}
			if state == "changed" {
				p.credentialsByID[148] = p.credentialsByID[37]
			}
			if state == "unknown" || state == "purchasing" {
				if err := dbNumberPurchaseIntentStatus(ctx.AppDB(), offer.ConfirmationToken, state, nil, ""); err != nil {
					t.Fatal(err)
				}
			}
			before := len(p.used)
			result, err := a.purchaseNumber(ctx, offer.ConfirmationToken, "", "")
			if state == "removed" || state == "changed" {
				if err == nil || len(p.used) != before {
					t.Fatal("wrong account reached", p.used, err)
				}
				return
			}
			if err != nil || result["purchased"] != true || result["carrier_connection_id"] != int64(148) {
				t.Fatal(result, err)
			}
			for i, id := range p.used {
				if id != 148 || (state != "quoted" && p.integrationCalls[i].Tool == "create_number_order") {
					t.Fatal(p.used, p.integrationCalls)
				}
			}
		})
	}
}

func TestNumberAccountInvalidSelectionAndDefault(t *testing.T) {
	p := purchaseAccounts()
	a, ctx := withTelephonyTestContext(t, p)
	for _, id := range []string{"null", "0", "-1", "147.5", "999", "true", `"147"`, "9007199254740992"} {
		for _, path := range []string{"search", "addresses/list", "regulatory/requirements", "regulatory/bundles/list"} {
			numberAccountRequest(t, a, path, `{"country":"US","carrier_connection_id":`+id+`}`, 400)
		}
	}
	if len(p.used) != 0 {
		t.Fatal(p.used)
	}
	result, err := a.searchNumberInventory(ctx, map[string]any{"country": "US"})
	if err != nil || result["carrier_connection_id"] != int64(37) || result["provider"] != "twilio" {
		t.Fatal(result, err)
	}
	for _, id := range p.used {
		if id != 37 {
			t.Fatal(p.used)
		}
	}
	for _, tool := range a.MCPTools() {
		if tool.Name == "telephony_numbers_search" || strings.HasPrefix(tool.Name, "telephony_address") || strings.HasPrefix(tool.Name, "telephony_regulatory_") || strings.HasPrefix(tool.Name, "telephony_compliance_") || strings.HasPrefix(tool.Name, "telephony_identit") {
			if tool.InputSchema["properties"].(map[string]any)["carrier_connection_id"] == nil {
				t.Error(tool.Name)
			}
		}
	}
}

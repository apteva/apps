package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const numberOfferTTL = 10 * time.Minute

type numberSearchRequest struct {
	Countries  []string
	NumberType string
	Features   []string
	AreaCode   string
	Pattern    string
	Limit      int
}

type numberOffer struct {
	ConfirmationToken          string   `json:"confirmation_token,omitempty"`
	ExpiresAt                  string   `json:"expires_at,omitempty"`
	Provider                   string   `json:"provider"`
	CarrierConnectionID        int64    `json:"carrier_connection_id"`
	PhoneNumber                string   `json:"phone_number"`
	Country                    string   `json:"country"`
	NumberType                 string   `json:"number_type"`
	FriendlyName               string   `json:"friendly_name,omitempty"`
	Locality                   string   `json:"locality,omitempty"`
	Region                     string   `json:"region,omitempty"`
	Features                   []string `json:"features,omitempty"`
	MonthlyPrice               string   `json:"monthly_price,omitempty"`
	UpfrontPrice               string   `json:"upfront_price,omitempty"`
	InboundPrice               string   `json:"inbound_price,omitempty"`
	Currency                   string   `json:"currency,omitempty"`
	AddressRequirement         string   `json:"address_requirement,omitempty"`
	RequirementsMet            *bool    `json:"requirements_met,omitempty"`
	ComplianceRequired         bool     `json:"compliance_required,omitempty"`
	RecommendedComplianceID    string   `json:"recommended_compliance_id,omitempty"`
	RecommendedComplianceName  string   `json:"recommended_compliance_name,omitempty"`
	MatchingComplianceProfiles int      `json:"matching_compliance_profiles,omitempty"`
	PurchaseReady              bool     `json:"purchase_ready"`
	PurchaseBlocker            string   `json:"purchase_blocker,omitempty"`
	ProviderResourceID         string   `json:"provider_resource_id,omitempty"`
	ProviderGroupID            string   `json:"provider_group_id,omitempty"`
	ProviderSKUID              string   `json:"provider_sku_id,omitempty"`
	InventoryMode              string   `json:"inventory_mode,omitempty"`
}

type numberCountryResult struct {
	Country  string        `json:"country"`
	Count    int           `json:"count"`
	Offers   []numberOffer `json:"offers"`
	Warnings []string      `json:"warnings,omitempty"`
	Error    string        `json:"error,omitempty"`
}

type numberPurchaseIntent struct {
	Token               string
	ProjectID           string
	Provider            string
	CarrierConnectionID int64
	Country             string
	PhoneNumber         string
	NumberType          string
	MonthlyPrice        string
	UpfrontPrice        string
	InboundPrice        string
	Currency            string
	AddressRequirement  string
	ComplianceRequired  bool
	SelectedAddressSID  string
	SelectedBundleSID   string
	Status              string
	ResponseJSON        string
	ErrorMessage        string
	ExpiresAt           time.Time
	ProviderResourceID  string
	ProviderGroupID     string
	ProviderSKUID       string
	InventoryMode       string
}

type numberProvider struct {
	inventoryContext context.Context
	inventoryReads   *inventoryReadSession
	Slug             string
	ConnID           int64
	Fields           map[string]string
	Search           bool
	Purchase         bool
	Types            []string
	Reason           string
}

func (a *App) numberProviderFor(ctx *sdk.AppCtx) (*numberProvider, error) {
	bound := ctx.IntegrationFor("carrier")
	if bound == nil {
		return nil, errors.New("no carrier bound")
	}
	return a.numberProviderForBinding(ctx, bound)
}

// A missing selection keeps the installation default. An explicit selection
// must match a carrier binding before we ask for credentials.
func (a *App) numberProviderForArgs(ctx *sdk.AppCtx, args map[string]any) (*numberProvider, error) {
	raw, present := args["carrier_connection_id"]
	if !present {
		return a.numberProviderFor(ctx)
	}
	var id int64
	switch v := raw.(type) {
	case int64:
		id = v
	case int:
		id = int64(v)
	case float64:
		if v > 0 && v < 1<<53 && float64(int64(v)) == v {
			id = int64(v)
		}
	case json.Number:
		id, _ = v.Int64()
	}
	return a.numberProviderByID(ctx, id)
}

func (a *App) numberProviderByID(ctx *sdk.AppCtx, id int64) (*numberProvider, error) {
	if id <= 0 || id >= 1<<53 {
		return nil, errors.New("carrier_connection_id must be a positive safe integer")
	}
	for _, bound := range ctx.IntegrationsFor("carrier") {
		if bound != nil && bound.ConnectionID == id {
			return a.numberProviderForBinding(ctx, bound)
		}
	}
	return nil, errors.New("carrier_connection_id is not bound to this installation")
}

func numberAccountSchema(props map[string]any, required []string) map[string]any {
	props["carrier_connection_id"] = map[string]any{"type": "integer", "minimum": 1, "description": "Carrier account from telephony_numbers_connected provider_statuses. Omit for the default account."}
	return schemaObject(props, required)
}

func (a *App) numberProviderForBinding(ctx *sdk.AppCtx, bound *sdk.BoundIntegration) (*numberProvider, error) {
	if bound == nil {
		return nil, errors.New("no carrier bound")
	}
	creds, err := ctx.PlatformAPI().GetConnectionCredentials(bound.ConnectionID)
	if err != nil {
		return nil, fmt.Errorf("read carrier credentials: %w", err)
	}
	slug := strings.ToLower(strings.TrimSpace(creds.Slug))
	if slug == "" {
		slug = strings.ToLower(strings.TrimSpace(bound.AppSlug))
	}
	p := &numberProvider{Slug: slug, ConnID: bound.ConnectionID, Fields: creds.Fields}
	switch slug {
	case "twilio":
		p.Search, p.Purchase = true, true
		p.Types = []string{"local", "toll_free"}
	case "telnyx":
		p.Search, p.Purchase = true, true
		p.Types = []string{"local", "mobile", "national", "toll_free"}
	case "vonage":
		p.Search, p.Purchase = true, true
		p.Types = []string{"local", "mobile", "toll_free"}
	case "plivo":
		p.Search, p.Purchase = true, true
		p.Types = []string{"local", "mobile", "national", "toll_free"}
	case "signalwire":
		p.Search = true
		p.Types = []string{"local", "toll_free"}
		p.Reason = "SignalWire inventory is searchable, but purchase is disabled because its inventory API does not return a verifiable price quote"
	case "didww":
		p.Search, p.Purchase = true, true
		p.Types = []string{"local", "mobile", "national", "toll_free"}
	default:
		p.Reason = "phone-number inventory is not implemented for this carrier"
	}
	return p, nil
}

func parseNumberSearchRequest(args map[string]any) (numberSearchRequest, error) {
	request := numberSearchRequest{
		NumberType: strings.ToLower(strings.TrimSpace(strArg(args, "number_type", "local"))),
		AreaCode:   strings.TrimSpace(strArg(args, "area_code", "")),
		Pattern:    strings.TrimSpace(strArg(args, "pattern", "")),
		Limit:      intArg(args, "limit", 10),
	}
	if request.NumberType == "toll-free" || request.NumberType == "tollfree" {
		request.NumberType = "toll_free"
	}
	validTypes := map[string]bool{"any": true, "local": true, "mobile": true, "national": true, "toll_free": true}
	if !validTypes[request.NumberType] {
		return request, errors.New("number_type must be any, local, mobile, national, or toll_free")
	}
	if request.Limit < 1 || request.Limit > 20 {
		return request, errors.New("limit must be between 1 and 20 per country")
	}
	if len(request.AreaCode) > 12 || !digitsOnly(request.AreaCode) {
		return request, errors.New("area_code must contain at most 12 digits")
	}
	if len(request.Pattern) > 32 || !numberPatternSafe(request.Pattern) {
		return request, errors.New("pattern may contain only digits, +, *, #, spaces, parentheses, and hyphens")
	}

	seenCountries := map[string]bool{}
	addCountry := func(country string) error {
		country = strings.ToUpper(strings.TrimSpace(country))
		if len(country) != 2 || country[0] < 'A' || country[0] > 'Z' || country[1] < 'A' || country[1] > 'Z' {
			return fmt.Errorf("invalid ISO country code %q", country)
		}
		if !seenCountries[country] {
			seenCountries[country] = true
			request.Countries = append(request.Countries, country)
		}
		return nil
	}
	if country := strArg(args, "country", ""); country != "" {
		if err := addCountry(country); err != nil {
			return request, err
		}
	}
	for _, country := range stringListArg(args, "countries") {
		if err := addCountry(country); err != nil {
			return request, err
		}
	}
	if len(request.Countries) == 0 {
		return request, errors.New("country or countries is required")
	}
	if len(request.Countries) > 30 {
		return request, errors.New("at most 30 countries may be searched at once")
	}

	seenFeatures := map[string]bool{}
	for _, feature := range stringListArg(args, "features") {
		feature = strings.ToLower(strings.TrimSpace(feature))
		if feature != "voice" && feature != "sms" && feature != "mms" {
			return request, fmt.Errorf("unsupported feature %q", feature)
		}
		if !seenFeatures[feature] {
			seenFeatures[feature] = true
			request.Features = append(request.Features, feature)
		}
	}
	if len(request.Features) == 0 {
		request.Features = []string{"voice"}
	}
	return request, nil
}

func (a *App) searchNumberInventory(ctx *sdk.AppCtx, args map[string]any) (map[string]any, error) {
	request, err := parseNumberSearchRequest(args)
	if err != nil {
		return nil, err
	}
	projectID := currentProject(ctx)
	if projectID == "" {
		return nil, errors.New("project context required for number search")
	}
	provider, err := a.numberProviderForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	base := map[string]any{
		"provider":               provider.Slug,
		"carrier_connection_id":  provider.ConnID,
		"supported":              provider.Search,
		"purchase_supported":     provider.Purchase,
		"supported_number_types": provider.Types,
		"number_type":            request.NumberType,
	}
	if provider.Reason != "" {
		base["note"] = provider.Reason
	}
	if !provider.Search {
		base["reason"] = provider.Reason
		base["countries"] = []numberCountryResult{}
		base["offers"] = []numberOffer{}
		return base, nil
	}
	if request.NumberType != "any" && !containsString(provider.Types, request.NumberType) {
		return nil, fmt.Errorf("provider %s does not support %s searches; supported types: %s",
			provider.Slug, request.NumberType, strings.Join(provider.Types, ", "))
	}

	expiresAt := time.Now().UTC().Add(numberOfferTTL)
	results := make([]numberCountryResult, 0, len(request.Countries))
	allOffers := make([]numberOffer, 0)
	for _, country := range request.Countries {
		offers, warnings, searchErr := a.searchProviderCountry(ctx, provider, request, country)
		result := numberCountryResult{Country: country, Offers: []numberOffer{}, Warnings: warnings}
		if searchErr != nil {
			result.Error = searchErr.Error()
			results = append(results, result)
			continue
		}
		if len(offers) > request.Limit {
			offers = offers[:request.Limit]
		}
		for i := range offers {
			offers[i].Provider = provider.Slug
			offers[i].CarrierConnectionID = provider.ConnID
			offers[i].Country = country
			if offers[i].PurchaseBlocker != "" {
				// Provider-specific enrichment already found a safety or
				// compliance blocker. Preserve it and do not mint a purchase
				// token that could bypass the UI warning.
			} else if !validE164(offers[i].PhoneNumber) && !(provider.Slug == "didww" && offers[i].ProviderGroupID != "") {
				offers[i].PurchaseBlocker = "provider returned an invalid phone number"
			} else if offers[i].MonthlyPrice == "" {
				offers[i].PurchaseBlocker = "provider did not return a monthly price"
			} else if offers[i].Currency == "" {
				offers[i].PurchaseBlocker = "provider did not return the quote currency"
			} else if offers[i].RequirementsMet != nil && !*offers[i].RequirementsMet && provider.Slug != "telnyx" {
				offers[i].PurchaseBlocker = "provider regulatory requirements are not met"
			} else if provider.Purchase {
				offers[i].ComplianceRequired = offers[i].ComplianceRequired || offers[i].RequirementsMet != nil && !*offers[i].RequirementsMet
				token := newSecret()
				intent := numberPurchaseIntent{
					Token: token, ProjectID: projectID, Provider: provider.Slug,
					CarrierConnectionID: provider.ConnID, Country: country,
					PhoneNumber: offers[i].PhoneNumber, NumberType: offers[i].NumberType,
					MonthlyPrice: offers[i].MonthlyPrice, UpfrontPrice: offers[i].UpfrontPrice,
					InboundPrice: offers[i].InboundPrice, Currency: offers[i].Currency,
					AddressRequirement: offers[i].AddressRequirement,
					ComplianceRequired: offers[i].ComplianceRequired,
					ProviderResourceID: offers[i].ProviderResourceID,
					ProviderGroupID:    offers[i].ProviderGroupID,
					ProviderSKUID:      offers[i].ProviderSKUID,
					InventoryMode:      offers[i].InventoryMode,
					Status:             "quoted", ExpiresAt: expiresAt,
				}
				if err := dbNumberPurchaseIntentInsert(ctx.AppDB(), intent); err != nil {
					return nil, fmt.Errorf("persist number offer: %w", err)
				}
				offers[i].PurchaseReady = true
				offers[i].ConfirmationToken = token
				offers[i].ExpiresAt = expiresAt.Format(time.RFC3339)
			} else {
				offers[i].PurchaseBlocker = firstNonEmpty(provider.Reason, "provider purchase is not supported")
			}
		}
		result.Offers = offers
		result.Count = len(offers)
		results = append(results, result)
		allOffers = append(allOffers, offers...)
	}
	sort.SliceStable(allOffers, func(i, j int) bool {
		left, leftOK := priceFloat(allOffers[i].MonthlyPrice)
		right, rightOK := priceFloat(allOffers[j].MonthlyPrice)
		if leftOK != rightOK {
			return leftOK
		}
		if leftOK && left != right {
			return left < right
		}
		return allOffers[i].PhoneNumber < allOffers[j].PhoneNumber
	})
	base["countries"] = results
	base["offers"] = allOffers
	base["offer_count"] = len(allOffers)
	base["pricing_note"] = "Prices are provider quotes and may exclude taxes, regulatory fees, media streaming, and AI usage. Purchase tokens expire after 10 minutes."
	return base, nil
}

func (a *App) searchProviderCountry(ctx *sdk.AppCtx, provider *numberProvider, request numberSearchRequest, country string) ([]numberOffer, []string, error) {
	switch provider.Slug {
	case "twilio":
		return searchTwilioNumbers(ctx, provider.ConnID, request, country)
	case "telnyx":
		return searchTelnyxNumbers(ctx, provider.ConnID, request, country)
	case "vonage":
		return searchVonageNumbers(ctx, provider.ConnID, request, country)
	case "plivo":
		return searchPlivoNumbers(ctx, provider.ConnID, request, country)
	case "signalwire":
		return searchSignalWireNumbers(ctx, provider.ConnID, request, country)
	case "didww":
		return searchDIDWWNumbers(ctx, provider, request, country)
	default:
		return nil, nil, fmt.Errorf("number search is unsupported for provider %s", provider.Slug)
	}
}

func searchTwilioNumbers(ctx *sdk.AppCtx, connID int64, request numberSearchRequest, country string) ([]numberOffer, []string, error) {
	types := []string{request.NumberType}
	if request.NumberType == "any" {
		types = []string{"local", "toll_free"}
	}
	monthly, currency, monthlyErr := twilioNumberPricing(ctx, connID, country)
	inbound, inboundCurrency, inboundErr := twilioInboundPricing(ctx, connID, country)
	if currency == "" {
		currency = inboundCurrency
	}
	warnings := []string{}
	if monthlyErr != nil {
		warnings = append(warnings, "monthly pricing unavailable: "+monthlyErr.Error())
	}
	if inboundErr != nil {
		warnings = append(warnings, "inbound pricing unavailable: "+inboundErr.Error())
	}
	offers := []numberOffer{}
	var firstErr error
	for _, numberType := range types {
		tool := "search_available_numbers"
		if numberType == "toll_free" {
			tool = "search_toll_free_numbers"
		}
		input := map[string]any{"Country": country, "PageSize": request.Limit}
		if containsString(request.Features, "voice") {
			input["VoiceEnabled"] = true
		}
		if containsString(request.Features, "sms") {
			input["SmsEnabled"] = true
		}
		if containsString(request.Features, "mms") && numberType == "local" {
			input["MmsEnabled"] = true
		}
		if request.AreaCode != "" && numberType == "local" {
			input["AreaCode"] = request.AreaCode
		}
		if request.Pattern != "" {
			input["Contains"] = request.Pattern
		}
		data, err := executeCarrierTool(ctx, connID, tool, input)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		parsed, err := parseTwilioOffers(data, country, numberType, monthly, inbound, currency)
		if err != nil {
			return nil, warnings, err
		}
		offers = append(offers, parsed...)
	}
	if len(offers) == 0 && firstErr != nil {
		return nil, warnings, firstErr
	}
	return offers, warnings, nil
}

func twilioNumberPricing(ctx *sdk.AppCtx, connID int64, country string) (map[string]string, string, error) {
	data, err := executeCarrierTool(ctx, connID, "get_phone_number_pricing", map[string]any{"Country": country})
	if err != nil {
		return nil, "", err
	}
	var out struct {
		PriceUnit         string `json:"price_unit"`
		PhoneNumberPrices []struct {
			NumberType   string `json:"number_type"`
			CurrentPrice string `json:"current_price"`
			BasePrice    string `json:"base_price"`
		} `json:"phone_number_prices"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, "", fmt.Errorf("decode Twilio number pricing: %w", err)
	}
	prices := map[string]string{}
	for _, price := range out.PhoneNumberPrices {
		value := firstNonEmpty(price.CurrentPrice, price.BasePrice)
		prices[normalizeNumberType(price.NumberType)] = value
	}
	return prices, strings.ToUpper(out.PriceUnit), nil
}

func twilioInboundPricing(ctx *sdk.AppCtx, connID int64, country string) (map[string]string, string, error) {
	data, err := executeCarrierTool(ctx, connID, "get_voice_pricing", map[string]any{"Country": country})
	if err != nil {
		return nil, "", err
	}
	var out struct {
		PriceUnit         string `json:"price_unit"`
		InboundCallPrices []struct {
			NumberType   string `json:"number_type"`
			CurrentPrice string `json:"current_price"`
			BasePrice    string `json:"base_price"`
		} `json:"inbound_call_prices"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, "", fmt.Errorf("decode Twilio voice pricing: %w", err)
	}
	prices := map[string]string{}
	for _, price := range out.InboundCallPrices {
		prices[normalizeNumberType(price.NumberType)] = firstNonEmpty(price.CurrentPrice, price.BasePrice)
	}
	return prices, strings.ToUpper(out.PriceUnit), nil
}

func parseTwilioOffers(data json.RawMessage, country, numberType string, monthly, inbound map[string]string, currency string) ([]numberOffer, error) {
	var out struct {
		Available []struct {
			FriendlyName       string          `json:"friendly_name"`
			PhoneNumber        string          `json:"phone_number"`
			Locality           string          `json:"locality"`
			Region             string          `json:"region"`
			ISOCountry         string          `json:"iso_country"`
			AddressRequirement string          `json:"address_requirements"`
			Capabilities       map[string]bool `json:"capabilities"`
		} `json:"available_phone_numbers"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode Twilio number search: %w", err)
	}
	typeKey := twilioPricedNumberType(numberType, monthly)
	offers := make([]numberOffer, 0, len(out.Available))
	for _, item := range out.Available {
		features := []string{}
		for key, enabled := range item.Capabilities {
			if enabled {
				features = append(features, strings.ToLower(key))
			}
		}
		sort.Strings(features)
		offers = append(offers, numberOffer{
			PhoneNumber: item.PhoneNumber, Country: firstNonEmpty(item.ISOCountry, country),
			NumberType: typeKey, FriendlyName: item.FriendlyName, Locality: item.Locality,
			Region: item.Region, Features: features, MonthlyPrice: monthly[typeKey],
			InboundPrice: inbound[typeKey], Currency: currency,
			AddressRequirement: item.AddressRequirement,
		})
	}
	return offers, nil
}

func twilioPricedNumberType(requested string, monthly map[string]string) string {
	typeKey := normalizeNumberType(requested)
	if typeKey == "local" && strings.TrimSpace(monthly[typeKey]) == "" && strings.TrimSpace(monthly["national"]) != "" {
		return "national"
	}
	return typeKey
}

func searchTelnyxNumbers(ctx *sdk.AppCtx, connID int64, request numberSearchRequest, country string) ([]numberOffer, []string, error) {
	input := map[string]any{
		"filter[country_code]": country,
		"filter[features]":     request.Features,
		"filter[limit]":        request.Limit,
		"page[size]":           request.Limit,
	}
	if request.NumberType != "any" {
		input["filter[phone_number_type]"] = request.NumberType
	}
	if request.AreaCode != "" {
		input["filter[national_destination_code]"] = request.AreaCode
	}
	if request.Pattern != "" {
		input["filter[starts_with]"] = compactPhoneNumber(request.Pattern)
	}
	data, err := executeCarrierTool(ctx, connID, "search_available_phone_numbers", input)
	if err != nil {
		return nil, nil, err
	}
	offers, err := parseTelnyxOffers(data, country, request.NumberType)
	if err != nil {
		return nil, nil, err
	}
	warnings := enrichTelnyxOffersCompliance(ctx, connID, country, offers)
	return offers, warnings, nil
}

func parseTelnyxOffers(data json.RawMessage, country, requestedType string) ([]numberOffer, error) {
	var out struct {
		Data []struct {
			PhoneNumber     string `json:"phone_number"`
			PhoneNumberType string `json:"phone_number_type"`
			Cost            struct {
				Upfront  string `json:"upfront_cost"`
				Monthly  string `json:"monthly_cost"`
				Currency string `json:"currency"`
			} `json:"cost_information"`
			Features []struct {
				Name string `json:"name"`
			} `json:"features"`
			Regions []struct {
				Type string `json:"region_type"`
				Name string `json:"region_name"`
			} `json:"region_information"`
			RequirementsMet *bool `json:"requirements_met"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode Telnyx number search: %w", err)
	}
	offers := make([]numberOffer, 0, len(out.Data))
	for _, item := range out.Data {
		locality, region := "", ""
		for _, info := range item.Regions {
			switch info.Type {
			case "locality", "rate_center":
				if locality == "" {
					locality = info.Name
				}
			case "administrative_area":
				region = info.Name
			}
		}
		features := []string{}
		for _, feature := range item.Features {
			features = append(features, strings.ToLower(feature.Name))
		}
		numberType := normalizeNumberType(firstNonEmpty(item.PhoneNumberType, requestedType))
		if numberType == "any" || numberType == "" {
			numberType = "local"
		}
		offers = append(offers, numberOffer{
			PhoneNumber: item.PhoneNumber, Country: country, NumberType: numberType,
			Locality: locality, Region: region, Features: features,
			MonthlyPrice: item.Cost.Monthly, UpfrontPrice: item.Cost.Upfront,
			Currency: strings.ToUpper(item.Cost.Currency), RequirementsMet: item.RequirementsMet,
		})
	}
	return offers, nil
}

func searchVonageNumbers(ctx *sdk.AppCtx, connID int64, request numberSearchRequest, country string) ([]numberOffer, []string, error) {
	input := map[string]any{"country": country, "size": request.Limit}
	if request.NumberType != "any" {
		mapping := map[string]string{"local": "landline", "mobile": "mobile-lvn", "toll_free": "landline-toll-free"}
		input["type"] = mapping[request.NumberType]
	}
	features := []string{}
	for _, feature := range request.Features {
		if feature == "voice" || feature == "sms" {
			features = append(features, strings.ToUpper(feature))
		}
	}
	if len(features) > 0 {
		input["features"] = strings.Join(features, ",")
	}
	if request.Pattern != "" {
		input["pattern"] = compactPhoneNumber(request.Pattern)
		input["search_pattern"] = 1
	} else if request.AreaCode != "" {
		input["pattern"] = request.AreaCode
		input["search_pattern"] = 0
	}
	data, err := executeCarrierTool(ctx, connID, "numbers_search", input)
	if err != nil {
		return nil, nil, err
	}
	offers, err := parseVonageOffers(data, country, request.NumberType)
	return offers, nil, err
}

func parseVonageOffers(data json.RawMessage, country, requestedType string) ([]numberOffer, error) {
	var out struct {
		Numbers []map[string]any `json:"numbers"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode Vonage number search: %w", err)
	}
	offers := make([]numberOffer, 0, len(out.Numbers))
	for _, item := range out.Numbers {
		phone := stringValue(item["msisdn"])
		if phone != "" && !strings.HasPrefix(phone, "+") {
			phone = "+" + phone
		}
		features := anyStringList(item["features"])
		for i := range features {
			features[i] = strings.ToLower(features[i])
		}
		numberType := normalizeNumberType(firstNonEmpty(stringValue(item["type"]), requestedType))
		if numberType == "landline" {
			numberType = "local"
		}
		if numberType == "mobile_lvn" {
			numberType = "mobile"
		}
		monthly := firstNonEmpty(stringValue(item["monthly_cost"]), stringValue(item["cost"]))
		offers = append(offers, numberOffer{
			PhoneNumber: phone, Country: firstNonEmpty(stringValue(item["country"]), country),
			NumberType: numberType, Features: features, MonthlyPrice: monthly,
			UpfrontPrice: stringValue(item["setup_cost"]), Currency: strings.ToUpper(stringValue(item["currency"])),
		})
	}
	return offers, nil
}

type plivoPrice struct {
	Monthly  string
	Upfront  string
	Inbound  string
	Currency string
}

func searchPlivoNumbers(ctx *sdk.AppCtx, connID int64, request numberSearchRequest, country string) ([]numberOffer, []string, error) {
	input := map[string]any{
		"country_iso": country,
		"services":    strings.Join(request.Features, ","),
		"limit":       request.Limit,
	}
	if request.NumberType != "any" {
		numberType := request.NumberType
		if numberType == "toll_free" {
			numberType = "tollfree"
		}
		input["type"] = numberType
	}
	if request.Pattern != "" {
		input["pattern"] = compactPhoneNumber(request.Pattern)
	}
	if request.AreaCode != "" {
		input["pattern"] = request.AreaCode
	}
	data, err := executeCarrierTool(ctx, connID, "search_phone_numbers", input)
	if err != nil {
		return nil, nil, err
	}
	prices, priceErr := plivoNumberPricing(ctx, connID, country, request.Features)
	warnings := []string{}
	if priceErr != nil {
		warnings = append(warnings, "pricing unavailable: "+priceErr.Error())
	}
	offers, err := parsePlivoOffers(data, country, request.NumberType, prices)
	return offers, warnings, err
}

func plivoNumberPricing(ctx *sdk.AppCtx, connID int64, country string, requiredFeatures []string) (map[string]plivoPrice, error) {
	data, err := executeCarrierTool(ctx, connID, "get_number_pricing", map[string]any{"country_iso": country})
	if err != nil {
		return nil, err
	}
	var raw map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.UseNumber()
	if err := decoder.Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode Plivo pricing: %w", err)
	}
	currency := strings.ToUpper(firstNonEmpty(stringValue(raw["currency"]), stringValue(raw["price_unit"])))
	phoneNumbers, _ := raw["phone_numbers"].(map[string]any)
	voice, _ := raw["voice"].(map[string]any)
	inboundRoot, _ := voice["inbound"].(map[string]any)
	prices := map[string]plivoPrice{}
	for rawType, value := range phoneNumbers {
		typeKey := normalizeNumberType(rawType)
		entry, _ := value.(map[string]any)
		price := plivoPrice{Monthly: stringValue(entry["rate"]), Currency: currency}
		if rates, ok := entry["rates"].([]any); ok {
			for _, rateValue := range rates {
				rate, _ := rateValue.(map[string]any)
				capabilities := anyStringList(rate["capabilities"])
				matches := true
				for _, required := range requiredFeatures {
					if !containsString(capabilities, required) {
						matches = false
						break
					}
				}
				if matches {
					price.Monthly = firstNonEmpty(stringValue(rate["rental_rate"]), price.Monthly)
					price.Upfront = stringValue(rate["setup_rate"])
					break
				}
			}
		}
		if inbound, ok := inboundRoot[rawType].(map[string]any); ok {
			price.Inbound = stringValue(inbound["rate"])
		} else if inbound, ok := inboundRoot[typeKey].(map[string]any); ok {
			price.Inbound = stringValue(inbound["rate"])
		}
		prices[typeKey] = price
	}
	return prices, nil
}

func parsePlivoOffers(data json.RawMessage, country, requestedType string, prices map[string]plivoPrice) ([]numberOffer, error) {
	var out struct {
		Objects []struct {
			Number      string `json:"number"`
			Type        string `json:"type"`
			Region      string `json:"region"`
			City        string `json:"city"`
			Restriction string `json:"restriction"`
			Monthly     string `json:"monthly_rental_rate"`
			Setup       string `json:"setup_rate"`
			Voice       bool   `json:"voice_enabled"`
			SMS         bool   `json:"sms_enabled"`
			MMS         bool   `json:"mms_enabled"`
		} `json:"objects"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode Plivo number search: %w", err)
	}
	offers := make([]numberOffer, 0, len(out.Objects))
	for _, item := range out.Objects {
		phone := item.Number
		if phone != "" && !strings.HasPrefix(phone, "+") {
			phone = "+" + phone
		}
		numberType := normalizeNumberType(firstNonEmpty(item.Type, requestedType))
		if numberType == "any" || numberType == "" {
			numberType = "local"
		}
		features := []string{}
		if item.Voice {
			features = append(features, "voice")
		}
		if item.SMS {
			features = append(features, "sms")
		}
		if item.MMS {
			features = append(features, "mms")
		}
		price := prices[numberType]
		offers = append(offers, numberOffer{
			PhoneNumber: phone, Country: country, NumberType: numberType,
			Locality: item.City, Region: item.Region, Features: features,
			MonthlyPrice: firstNonEmpty(item.Monthly, price.Monthly),
			UpfrontPrice: firstNonEmpty(item.Setup, price.Upfront),
			InboundPrice: price.Inbound, Currency: price.Currency,
			AddressRequirement: item.Restriction,
		})
	}
	return offers, nil
}

func searchSignalWireNumbers(ctx *sdk.AppCtx, connID int64, request numberSearchRequest, country string) ([]numberOffer, []string, error) {
	types := []string{request.NumberType}
	if request.NumberType == "any" {
		types = []string{"local", "toll_free"}
	}
	offers := []numberOffer{}
	var firstErr error
	for _, numberType := range types {
		tool := "search_available_numbers"
		if numberType == "toll_free" {
			tool = "search_toll_free_numbers"
		}
		input := map[string]any{"Country": country, "PageSize": request.Limit}
		if containsString(request.Features, "voice") {
			input["VoiceEnabled"] = true
		}
		if containsString(request.Features, "sms") {
			input["SmsEnabled"] = true
		}
		if containsString(request.Features, "mms") && numberType == "local" {
			input["MmsEnabled"] = true
		}
		if request.AreaCode != "" && numberType == "local" {
			input["AreaCode"] = request.AreaCode
		}
		if request.Pattern != "" {
			input["Contains"] = request.Pattern
		}
		data, err := executeCarrierTool(ctx, connID, tool, input)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		parsed, err := parseTwilioOffers(data, country, numberType, nil, nil, "")
		if err != nil {
			return nil, nil, err
		}
		offers = append(offers, parsed...)
	}
	if len(offers) == 0 && firstErr != nil {
		return nil, nil, firstErr
	}
	return offers, []string{"SignalWire search results do not include a verifiable price; purchase is disabled"}, nil
}

func (a *App) purchaseNumber(ctx *sdk.AppCtx, token, addressID, complianceID string) (map[string]any, error) {
	a.inventoryReads.invalidate()
	defer a.inventoryReads.invalidate()
	token = strings.TrimSpace(token)
	addressID = strings.TrimSpace(addressID)
	complianceID = strings.TrimSpace(complianceID)
	if token == "" {
		return nil, errors.New("confirmation_token required; call telephony_numbers_search and obtain explicit user confirmation first")
	}
	projectID := currentProject(ctx)
	if projectID == "" {
		return nil, errors.New("project context required for number purchase")
	}
	intent, err := dbNumberPurchaseIntentGet(ctx.AppDB(), projectID, token)
	if err != nil {
		return nil, err
	}
	if intent == nil {
		return nil, errors.New("confirmation token not found")
	}
	switch intent.Status {
	case "succeeded":
		return numberPurchaseResult(intent, true), nil
	case "quoted":
		if time.Now().UTC().After(intent.ExpiresAt) {
			_ = dbNumberPurchaseIntentStatus(ctx.AppDB(), token, "expired", nil, "confirmation token expired")
			return nil, errors.New("confirmation token expired; search for the number again")
		}
	case "pending":
		if intent.Provider != "didww" {
			return nil, errors.New("number purchase intent is pending")
		}
	case "purchasing", "unknown":
		// Only reconcile inventory for ambiguous outcomes, even after quote expiry.
	default:
		return nil, fmt.Errorf("number purchase intent is %s", intent.Status)
	}
	// Never redirect a quote or a pending order to a new default account.
	provider, err := a.numberProviderByID(ctx, intent.CarrierConnectionID)
	if err != nil {
		return nil, err
	}
	if provider.Slug != intent.Provider {
		return nil, errors.New("carrier changed since quote; verify the original carrier account before retrying")
	}
	if intent.Status == "pending" {
		return a.reconcileDIDWWOrder(ctx, intent)
	}
	if intent.Status == "purchasing" || intent.Status == "unknown" {
		owned, err := listOwnedCarrierNumbers(ctx, provider)
		if err != nil {
			return nil, fmt.Errorf("purchase outcome unknown; could not reconcile inventory: %w", err)
		}
		for _, number := range owned {
			if compactPhoneNumber(number.PhoneNumber) == compactPhoneNumber(intent.PhoneNumber) {
				raw, _ := json.Marshal(map[string]any{"reconciled": true, "phone_number": number.PhoneNumber, "provider_number_id": number.ProviderNumberID})
				if err := dbNumberPurchaseIntentStatus(ctx.AppDB(), token, "succeeded", raw, ""); err != nil {
					return nil, err
				}
				intent.Status = "succeeded"
				intent.ResponseJSON = string(raw)
				return numberPurchaseResult(intent, true), nil
			}
		}
		if abandoned, err := dbNumberPurchaseIntentAbandonStaleUnknown(ctx.AppDB(), token); err != nil {
			return nil, err
		} else if abandoned {
			return nil, errors.New("purchase outcome stayed unknown past the reconciliation window and the carrier never listed the number; search for the number again")
		}
		return nil, errors.New("purchase outcome remains unknown; the carrier has not listed the number yet. Retry this same confirmation token to reconcile without buying again")
	}
	if intent.Provider == "telnyx" && complianceID == "" {
		plan, planErr := inspectTelnyxCompliancePlan(ctx, intent.CarrierConnectionID,
			intent.Country, intent.NumberType, intent.ComplianceRequired)
		if planErr != nil {
			return nil, fmt.Errorf("verify Telnyx regulatory requirements before purchase: %w", planErr)
		}
		if plan.Required {
			switch {
			case plan.AutoProfileID != "":
				complianceID = plan.AutoProfileID
			case plan.ApprovedMatches == 0:
				return nil, errors.New("compliance_id required; no approved Telnyx requirement group matches this country and number type")
			default:
				return nil, errors.New("compliance_id required; multiple approved Telnyx requirement groups match this country and number type")
			}
		}
	}
	if intent.Provider == "twilio" && requiresNumberAddress(intent.AddressRequirement) {
		if addressID == "" {
			return nil, fmt.Errorf("address_id required for this Twilio number (address requirement: %s)", intent.AddressRequirement)
		}
		if !validTwilioAddressSID(addressID) {
			return nil, errors.New("address_id must be a Twilio Address SID beginning with AD")
		}
	} else if addressID != "" && intent.Provider != "twilio" {
		return nil, fmt.Errorf("address_id is not attached directly for provider %s; assign it to the compliance profile instead", intent.Provider)
	}
	if intent.Provider == "twilio" {
		if complianceID != "" && !validTwilioBundleSID(complianceID) {
			return nil, errors.New("compliance_id must be a Twilio Regulatory Bundle SID beginning with BU")
		}
		if err := validateTwilioPurchaseResources(ctx, intent, addressID, complianceID); err != nil {
			return nil, err
		}
	} else if intent.Provider == "telnyx" {
		if err := validateTelnyxPurchaseProfile(ctx, intent, complianceID); err != nil {
			return nil, err
		}
	} else if intent.Provider == "didww" {
		if err := validateDIDWWPurchaseResources(ctx, intent, addressID, complianceID); err != nil {
			return nil, err
		}
	} else if complianceID != "" {
		return nil, fmt.Errorf("compliance_id is not supported for provider %s", intent.Provider)
	}
	claimed, err := dbNumberPurchaseIntentClaim(ctx.AppDB(), projectID, token, addressID, complianceID)
	if err != nil {
		return nil, err
	}
	if !claimed {
		// An older succeeded intent for a number that has since been released
		// must not block buying it again. Retire it only after the carrier
		// inventory confirms the number is no longer owned.
		retired, retireErr := a.retireReleasedNumberIntents(ctx, provider, intent)
		if retireErr != nil {
			return nil, retireErr
		}
		if retired {
			claimed, err = dbNumberPurchaseIntentClaim(ctx.AppDB(), projectID, token, addressID, complianceID)
			if err != nil {
				return nil, err
			}
		}
	}
	if !claimed {
		return nil, errors.New("number purchase is already in progress; do not retry automatically")
	}
	intent.SelectedAddressSID = addressID
	intent.SelectedBundleSID = complianceID

	var raw json.RawMessage
	switch intent.Provider {
	case "twilio":
		input := map[string]any{
			"PhoneNumber":  intent.PhoneNumber,
			"FriendlyName": "Apteva Telephony",
		}
		if addressID != "" {
			input["AddressSid"] = addressID
		}
		if complianceID != "" {
			input["BundleSid"] = complianceID
		}
		raw, err = executeCarrierTool(ctx, intent.CarrierConnectionID, "buy_phone_number", input)
	case "telnyx":
		input := telnyxNumberOrderInput(intent, provider, complianceID)
		raw, err = executeCarrierTool(ctx, intent.CarrierConnectionID, "create_number_order", input)
	case "vonage":
		raw, err = executeCarrierTool(ctx, intent.CarrierConnectionID, "number_buy", map[string]any{
			"country": intent.Country,
			"msisdn":  compactPhoneNumber(intent.PhoneNumber),
		})
	case "plivo":
		raw, err = executeCarrierTool(ctx, intent.CarrierConnectionID, "buy_phone_number", map[string]any{
			"number": compactPhoneNumber(intent.PhoneNumber),
		})
	case "didww":
		raw, err = executeCarrierTool(ctx, intent.CarrierConnectionID, "create_order", didwwNumberOrderInput(intent))
	default:
		err = fmt.Errorf("number purchase is unsupported for provider %s", intent.Provider)
	}
	if err != nil {
		if numberPurchaseDefinitivelyRejected(err) {
			// The carrier refused the order outright; nothing was bought, so the
			// intent must not keep blocking this number.
			_ = dbNumberPurchaseIntentStatus(ctx.AppDB(), token, "failed", nil, err.Error())
			return nil, fmt.Errorf("provider rejected the purchase: %w", err)
		}
		_ = dbNumberPurchaseIntentStatus(ctx.AppDB(), token, "unknown", nil, err.Error())
		return nil, fmt.Errorf("provider purchase failed; do not retry automatically: %w", err)
	}
	if intent.Provider == "vonage" {
		var body map[string]any
		if json.Unmarshal(raw, &body) == nil {
			code := stringValue(body["error-code"])
			if code != "" && code != "0" && code != "200" {
				message := firstNonEmpty(stringValue(body["error-code-label"]), "Vonage rejected the purchase")
				_ = dbNumberPurchaseIntentStatus(ctx.AppDB(), token, "failed", raw, message)
				return nil, errors.New(message)
			}
		}
	}
	if intent.Provider == "didww" {
		orderID, orderStatus := didwwOrderState(raw)
		if orderID == "" {
			_ = dbNumberPurchaseIntentStatus(ctx.AppDB(), token, "unknown", raw, "DIDWW returned no order ID")
			return nil, errors.New("DIDWW order was accepted without an order ID; reconcile it in the DIDWW portal before retrying")
		}
		if orderStatus == "pending" {
			if err := dbNumberPurchaseIntentStatus(ctx.AppDB(), token, "pending", raw, ""); err != nil {
				return nil, err
			}
			intent.Status, intent.ResponseJSON = "pending", string(raw)
			return didwwPendingPurchaseResult(intent, orderID, orderStatus), nil
		}
		if orderStatus == "canceled" {
			_ = dbNumberPurchaseIntentStatus(ctx.AppDB(), token, "failed", raw, "DIDWW canceled the order")
			return nil, errors.New("DIDWW canceled the order")
		}
		if number := didwwNumberFromOrder(raw); number != "" {
			intent.PhoneNumber = number
		}
	}
	if err := dbNumberPurchaseIntentStatus(ctx.AppDB(), token, "succeeded", raw, ""); err != nil {
		return nil, fmt.Errorf("number purchased but local confirmation persistence failed; do not retry: %w", err)
	}
	intent.Status = "succeeded"
	intent.ResponseJSON = string(raw)
	return numberPurchaseResult(intent, false), nil
}

func validateDIDWWPurchaseResources(_ *sdk.AppCtx, intent *numberPurchaseIntent, addressID, verificationID string) error {
	if intent == nil {
		return nil
	}
	// DIDWW creates the order first. Registration is completed after the
	// allocated DID is returned, so its order API has no compliance fields.
	if addressID != "" || verificationID != "" {
		return errors.New("DIDWW registration is completed after the order allocates a DID; omit address_id and compliance_id when ordering")
	}
	return nil
}

func telnyxNumberOrderInput(intent *numberPurchaseIntent, provider *numberProvider, complianceID string) map[string]any {
	phoneNumber := map[string]any{"phone_number": intent.PhoneNumber}
	if complianceID != "" {
		phoneNumber["requirement_group_id"] = complianceID
	}
	input := map[string]any{"phone_numbers": []map[string]any{phoneNumber}}
	if connectionID := strings.TrimSpace(provider.Fields["connection_id"]); connectionID != "" {
		input["connection_id"] = connectionID
	}
	return input
}

func didwwNumberOrderInput(intent *numberPurchaseIntent) map[string]any {
	attributes := map[string]any{"sku_id": intent.ProviderSKUID}
	if intent.InventoryMode == "available_did" && intent.ProviderResourceID != "" {
		attributes["available_did_id"] = intent.ProviderResourceID
	} else {
		// DIDWW selects the group represented by the SKU. Group orders use qty;
		// did_group_id is returned by DIDWW after allocation, not an order input.
		attributes["qty"] = 1
	}
	return map[string]any{
		"items":                 []map[string]any{{"type": "did_order_items", "attributes": attributes}},
		"allow_back_ordering":   false,
		"external_reference_id": "telephony-" + intent.Token,
	}
}

func didwwOrderState(raw json.RawMessage) (string, string) {
	var root struct {
		Data struct {
			ID         string `json:"id"`
			Attributes struct {
				Status string `json:"status"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &root) != nil {
		return "", ""
	}
	return root.Data.ID, strings.ToLower(strings.TrimSpace(root.Data.Attributes.Status))
}

func didwwPendingPurchaseResult(intent *numberPurchaseIntent, orderID, status string) map[string]any {
	result := map[string]any{
		"purchased": false, "order_pending": true, "order_id": orderID, "order_status": status,
		"idempotent_replay": true, "provider": intent.Provider, "carrier_connection_id": intent.CarrierConnectionID, "phone_number": intent.PhoneNumber,
		"country": intent.Country, "number_type": intent.NumberType, "provider_group_id": intent.ProviderGroupID,
		"provider_sku_id": intent.ProviderSKUID,
		"message":         "DIDWW accepted the order; wait for completion and retry the same confirmation token to reconcile it.",
	}
	if intent.ComplianceRequired {
		result["registration_required"] = true
		result["registration_message"] = "After DIDWW allocates the DID, create or select an identity and address, then submit the approved address verification for that DID before activation."
	}
	return result
}

func (a *App) reconcileDIDWWOrder(ctx *sdk.AppCtx, intent *numberPurchaseIntent) (map[string]any, error) {
	orderID, _ := didwwOrderState(json.RawMessage(intent.ResponseJSON))
	if orderID == "" {
		return nil, errors.New("DIDWW pending order has no order ID; reconcile it in the DIDWW portal")
	}
	raw, err := executeCarrierTool(ctx, intent.CarrierConnectionID, "get_order", map[string]any{"id": orderID})
	if err != nil {
		return nil, fmt.Errorf("check DIDWW order %s: %w", orderID, err)
	}
	currentID, status := didwwOrderState(raw)
	if currentID == "" {
		currentID = orderID
	}
	if status == "pending" || status == "" {
		return didwwPendingPurchaseResult(intent, currentID, firstNonEmpty(status, "pending")), nil
	}
	if status == "canceled" {
		_ = dbNumberPurchaseIntentStatus(ctx.AppDB(), intent.Token, "failed", raw, "DIDWW canceled the order")
		return nil, errors.New("DIDWW canceled the order")
	}
	if number := didwwNumberFromOrder(raw); number != "" {
		intent.PhoneNumber = number
	}
	if err := dbNumberPurchaseIntentStatus(ctx.AppDB(), intent.Token, "succeeded", raw, ""); err != nil {
		return nil, err
	}
	intent.Status, intent.ResponseJSON = "succeeded", string(raw)
	return numberPurchaseResult(intent, true), nil
}

func numberPurchaseResult(intent *numberPurchaseIntent, replay bool) map[string]any {
	var response any
	if intent.ResponseJSON != "" {
		if err := json.Unmarshal([]byte(intent.ResponseJSON), &response); err != nil {
			response = intent.ResponseJSON
		}
	}
	result := map[string]any{
		"purchased": true, "idempotent_replay": replay,
		"provider": intent.Provider, "carrier_connection_id": intent.CarrierConnectionID, "phone_number": intent.PhoneNumber,
		"country": intent.Country, "number_type": intent.NumberType,
		"monthly_price": intent.MonthlyPrice, "upfront_price": intent.UpfrontPrice,
		"inbound_price": intent.InboundPrice, "currency": intent.Currency,
		"address_sid": intent.SelectedAddressSID, "bundle_sid": intent.SelectedBundleSID,
		"address_id": intent.SelectedAddressSID, "compliance_id": intent.SelectedBundleSID,
		"provider_resource_id": intent.ProviderResourceID, "provider_group_id": intent.ProviderGroupID,
		"provider_sku_id": intent.ProviderSKUID, "inventory_mode": intent.InventoryMode,
		"provider_response": response,
		"next":              "Create an inbound route for this number, then configure the carrier webhook where that provider is supported.",
	}
	if intent.ComplianceRequired {
		result["registration_required"] = true
		result["registration_message"] = "This DIDWW number requires registration after allocation. Create or select an identity and address, then submit an approved address verification for the allocated DID before activation."
	}
	return result
}

func didwwNumberFromOrder(raw json.RawMessage) string {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	var walk func(any) string
	walk = func(node any) string {
		switch item := node.(type) {
		case map[string]any:
			for _, key := range []string{"number", "phone_number", "did_number"} {
				if candidate := normalizedOwnedPhone(stringValue(item[key])); validE164(candidate) {
					return candidate
				}
			}
			for _, child := range item {
				if found := walk(child); found != "" {
					return found
				}
			}
		case []any:
			for _, child := range item {
				if found := walk(child); found != "" {
					return found
				}
			}
		}
		return ""
	}
	return walk(value)
}

func (a *App) toolNumbersSearch(_ context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	result, err := a.searchNumberInventory(ctx, args)
	if err != nil {
		return mcpError(err.Error()), nil
	}
	return result, nil
}

func (a *App) toolNumbersPurchase(_ context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	result, err := a.purchaseNumber(ctx, strArg(args, "confirmation_token", ""),
		firstNonEmpty(strArg(args, "address_id", ""), strArg(args, "address_sid", "")),
		firstNonEmpty(strArg(args, "compliance_id", ""), strArg(args, "bundle_sid", "")))
	if err != nil {
		return mcpError(err.Error()), nil
	}
	return result, nil
}

func (a *App) handleNumbers(w http.ResponseWriter, r *http.Request) {
	projectID, err := a.panelProject(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	// Another app may read which numbers exist, as with the matching tool.
	if boundServiceHTTP(r) && strings.TrimSuffix(r.URL.Path, "/") != "/numbers/connected" {
		http.Error(w, "operator setup credentials required", http.StatusForbidden)
		return
	}
	var body map[string]any
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20))
	if err := decoder.Decode(&body); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	ctx := globalCtx.WithProject(projectID)
	path := strings.TrimSuffix(r.URL.Path, "/")
	var result map[string]any
	switch path {
	case "/numbers/network-policy":
		result, err = a.networkPolicies(ctx, body, nil)
	case "/numbers/turn-policy":
		result, err = a.turnPolicies(ctx, body, nil)
	case "/numbers/outbound-transport":
		result, err = a.configureOutboundTransport(ctx, body, r.Context())
	case "/numbers/outbound-policy":
		result, err = a.outboundPolicy(ctx, body)
	case "/numbers/routes/enable":
		var route *routeRow
		route, err = a.routeForCaller(ctx, strArg(body, "route_id", ""), 0)
		if err == nil {
			result, err = a.setInboundRouteEnabled(route, true)
		}
	case "/numbers/accounts":
		// List choices without querying or refreshing carrier inventories.
		accounts := []map[string]any{}
		for _, b := range ctx.IntegrationsFor("carrier") {
			accounts = append(accounts, map[string]any{"provider": b.AppSlug, "carrier_connection_id": b.ConnectionID, "is_default": b.IsDefault})
		}
		result = map[string]any{"accounts": accounts}
	case "/numbers/connected":
		result, err = a.connectedNumbers(ctx, inventoryFreshContext(r.Context(), boolArg(body, "fresh", false)))
	case "/numbers/external-forwarding":
		if phoneUserFrom(r) != nil || requirePlatformPolicyCaller(r.Context()) != nil {
			http.Error(w, "operator required", 403)
			return
		}
		result, err = a.externalForwarding(ctx, body)
	case "/numbers/outbound-profile":
		result, err = a.configureNumberOutboundProfile(ctx,
			strings.TrimSpace(strArg(body, "phone_number", "")),
			strings.TrimSpace(strArg(body, "profile_id", "")))
	case "/numbers/carrier-media":
		result, err = a.configureCarrierMedia(r.Context(), ctx, body)
	case "/numbers/agent-audio-profile":
		value, e := a.toolAgentAudioProfile(r.Context(), ctx, body)
		err = e
		if e == nil {
			result = value.(map[string]any)
		}
	case "/numbers/sip-audio-profile":
		result, err = a.sipAudioProfileSettings(ctx, body)
	case "/numbers/local-media":
		routeID := strArg(body, "route_id", "")
		if routeID != "" {
			if _, err = a.routeForCaller(ctx, routeID, 0); err != nil {
				break
			}
		}
		if boolArg(body, "inherit", false) && routeID != "" {
			_, err = a.db().db.Exec(`DELETE FROM local_media_settings WHERE project_id=? AND route_id=?`, ctx.CurrentProject(), routeID)
			a.inventoryReads.invalidate()
			result = map[string]any{"ok": err == nil}
			break
		}
		if body["config"] == nil {
			var cfg localMediaSettings
			cfg, err = a.localMediaSettings(ctx.CurrentProject(), routeID)
			result = map[string]any{"config": cfg, "recovery_policy": playbackPolicyName(cfg.RTPPlayback), "legacy_resynchronize_deprecated": true}
		} else {
			var cfg localMediaSettings
			raw, _ := json.Marshal(body["config"])
			decoder := json.NewDecoder(strings.NewReader(string(raw)))
			decoder.DisallowUnknownFields()
			if err = decoder.Decode(&cfg); err == nil {
				err = a.saveLocalMediaSettings(ctx, routeID, cfg)
			}
			result = map[string]any{"ok": err == nil, "config": cfg, "recovery_policy": playbackPolicyName(cfg.RTPPlayback), "legacy_resynchronize_deprecated": true}
		}
	case "/numbers/transport":
		var route *routeRow
		if boolArg(body, "configure", true) {
			route, err = a.applyRouteTransport(ctx, strArg(body, "route_id", ""), strArg(body, "inbound_transport", ""), 0)
		} else {
			route, err = a.setRouteTransport(ctx, strArg(body, "route_id", ""), strArg(body, "inbound_transport", ""), 0)
		}
		if err == nil {
			result = map[string]any{
				"ok": true, "route": routePublic(a, *route),
				"carrier_configured": route.TransportConfig != "" || route.InboundTransport == inboundTransportProgrammable,
			}
		}
	case "/numbers/answer-mode":
		var route *routeRow
		route, err = a.setRouteAnswerMode(ctx,
			strings.TrimSpace(strArg(body, "route_id", "")),
			strings.TrimSpace(strArg(body, "answer_mode", "")),
			strings.TrimSpace(strArg(body, "directive", "")),
			strings.TrimSpace(strArg(body, "voice", "")),
			strings.TrimSpace(strArg(body, "greeting", "")))
		if err == nil {
			result = map[string]any{"ok": true, "route": routePublic(a, *route)}
		}
	case "/numbers/agents":
		result, err = a.projectAgents(ctx)
	case "/numbers/routes/create":
		result, err = a.createRouteFromPanel(ctx, body)
	case "/numbers/routes/disable":
		var route *routeRow
		route, err = a.routeForCaller(ctx, strArg(body, "route_id", ""), 0)
		if err == nil {
			result, err = a.disableInboundRoute(ctx, route)
		}
	case "/numbers/search":
		result, err = a.searchNumberInventory(ctx, body)
	case "/numbers/purchase":
		result, err = a.purchaseNumber(ctx, strArg(body, "confirmation_token", ""),
			firstNonEmpty(strArg(body, "address_id", ""), strArg(body, "address_sid", "")),
			firstNonEmpty(strArg(body, "compliance_id", ""), strArg(body, "bundle_sid", "")))
	case "/numbers/addresses/list":
		result, err = a.addressesList(ctx, body)
	case "/numbers/addresses/create":
		result, err = a.addressCreate(ctx, body)
	case "/numbers/identities/list":
		result, err = a.didwwIdentitiesList(ctx, body)
	case "/numbers/identities/create":
		result, err = a.didwwIdentityCreate(ctx, body)
	case "/numbers/identities/get":
		result, err = a.didwwIdentityGet(ctx, body)
	case "/numbers/regulatory/requirements":
		result, err = a.regulatoryRequirements(ctx, body)
	case "/numbers/regulatory/bundles/list":
		result, err = a.complianceProfilesList(ctx, body)
	case "/numbers/regulatory/bundles/create":
		result, err = a.complianceProfileCreate(ctx, body)
	case "/numbers/regulatory/bundles/get":
		result, err = a.complianceProfileGet(ctx, body)
	case "/numbers/regulatory/bundles/items/create":
		result, err = a.complianceRequirementSet(ctx, body)
	case "/numbers/regulatory/bundles/evaluate":
		result, err = a.complianceProfileEvaluate(ctx, body)
	case "/numbers/regulatory/bundles/submit":
		result, err = a.complianceProfileSubmit(ctx, body)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func dbNumberPurchaseIntentInsert(db *sql.DB, intent numberPurchaseIntent) error {
	_, err := db.Exec(`INSERT INTO number_purchase_intents
		(token, project_id, provider_slug, carrier_connection_id, country, phone_number,
		         number_type, monthly_price, upfront_price, inbound_price, currency, address_requirement, compliance_required,
		         provider_resource_id, provider_group_id, provider_sku_id, inventory_mode, status, expires_at)
		        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'quoted', ?)`,
		intent.Token, intent.ProjectID, intent.Provider, intent.CarrierConnectionID,
		intent.Country, intent.PhoneNumber, intent.NumberType, intent.MonthlyPrice,
		intent.UpfrontPrice, intent.InboundPrice, intent.Currency, intent.AddressRequirement, intent.ComplianceRequired,
		intent.ProviderResourceID, intent.ProviderGroupID, intent.ProviderSKUID, intent.InventoryMode,
		intent.ExpiresAt.Format(time.RFC3339))
	return err
}

func dbNumberPurchaseIntentGet(db *sql.DB, projectID, token string) (*numberPurchaseIntent, error) {
	var intent numberPurchaseIntent
	var expires string
	err := db.QueryRow(`SELECT token, project_id, provider_slug, carrier_connection_id, country,
        phone_number, number_type, monthly_price, upfront_price, inbound_price, currency,
        address_requirement, compliance_required, provider_resource_id, provider_group_id, provider_sku_id, inventory_mode,
        selected_address_sid, selected_bundle_sid, status, response_json, error_message, expires_at
        FROM number_purchase_intents WHERE project_id = ? AND token = ?`, projectID, token).Scan(
		&intent.Token, &intent.ProjectID, &intent.Provider, &intent.CarrierConnectionID,
		&intent.Country, &intent.PhoneNumber, &intent.NumberType, &intent.MonthlyPrice,
		&intent.UpfrontPrice, &intent.InboundPrice, &intent.Currency, &intent.AddressRequirement, &intent.ComplianceRequired,
		&intent.ProviderResourceID, &intent.ProviderGroupID, &intent.ProviderSKUID, &intent.InventoryMode,
		&intent.SelectedAddressSID, &intent.SelectedBundleSID, &intent.Status,
		&intent.ResponseJSON, &intent.ErrorMessage, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	intent.ExpiresAt, err = time.Parse(time.RFC3339, expires)
	if err != nil {
		return nil, fmt.Errorf("invalid number purchase expiry: %w", err)
	}
	if intent.Provider == "didww" && intent.PhoneNumber == "" && intent.ResponseJSON != "" {
		intent.PhoneNumber = didwwNumberFromOrder(json.RawMessage(intent.ResponseJSON))
	}
	return &intent, nil
}

func dbNumberPurchaseIntentClaim(db *sql.DB, projectID, token, addressSID, bundleSID string) (bool, error) {
	result, err := db.Exec(`UPDATE number_purchase_intents
        SET status = 'purchasing', selected_address_sid = ?, selected_bundle_sid = ?, updated_at = CURRENT_TIMESTAMP
        WHERE project_id = ? AND token = ? AND status = 'quoted' AND NOT EXISTS (SELECT 1 FROM number_purchase_intents other WHERE other.carrier_connection_id=number_purchase_intents.carrier_connection_id AND ((number_purchase_intents.phone_number<>'' AND other.phone_number=number_purchase_intents.phone_number) OR (number_purchase_intents.provider_resource_id<>'' AND other.provider_resource_id=number_purchase_intents.provider_resource_id)) AND other.token<>number_purchase_intents.token AND (other.status IN ('purchasing','pending','succeeded') OR (other.status='unknown' AND other.updated_at > datetime('now', ?))))`, addressSID, bundleSID, projectID, token, numberPurchaseUnknownWindow)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

// numberPurchaseUnknownWindow bounds how long an ambiguous purchase blocks the
// number. After it, the carrier inventory has had ample time to list a real
// purchase, and the intent can be abandoned.
const numberPurchaseUnknownWindow = "-24 hours"

// numberPurchaseDefinitivelyRejected: a carrier 4xx means the order was
// refused. 408/409/425/429 are excluded: a timeout, conflict (possibly an
// already-placed order) or rate limit does not prove nothing was bought.
func numberPurchaseDefinitivelyRejected(err error) bool {
	var carrier *carrierHTTPError
	if !errors.As(err, &carrier) || carrier.status < 400 || carrier.status > 499 {
		return false
	}
	switch carrier.status {
	case 408, 409, 425, 429:
		return false
	}
	return true
}

func dbNumberPurchaseIntentAbandonStaleUnknown(db *sql.DB, token string) (bool, error) {
	result, err := db.Exec(`UPDATE number_purchase_intents SET status='abandoned', updated_at=CURRENT_TIMESTAMP
        WHERE token=? AND status='unknown' AND updated_at <= datetime('now', ?)`, token, numberPurchaseUnknownWindow)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

// dbNumberPurchaseIntentRetireSucceeded marks other tokens' succeeded intents
// for the same number on the same carrier connection as released.
func dbNumberPurchaseIntentRetireSucceeded(db *sql.DB, intent *numberPurchaseIntent) (bool, error) {
	if intent.PhoneNumber == "" {
		return false, nil
	}
	result, err := db.Exec(`UPDATE number_purchase_intents SET status='released', updated_at=CURRENT_TIMESTAMP
        WHERE carrier_connection_id=? AND phone_number=? AND token<>? AND status='succeeded'`, intent.CarrierConnectionID, intent.PhoneNumber, intent.Token)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

func (a *App) retireReleasedNumberIntents(ctx *sdk.AppCtx, provider *numberProvider, intent *numberPurchaseIntent) (bool, error) {
	var blocking int
	if err := ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM number_purchase_intents WHERE carrier_connection_id=? AND phone_number=? AND phone_number<>'' AND token<>? AND status='succeeded'`, intent.CarrierConnectionID, intent.PhoneNumber, intent.Token).Scan(&blocking); err != nil || blocking == 0 {
		return false, err
	}
	owned, err := listOwnedCarrierNumbers(ctx, provider)
	if err != nil {
		return false, fmt.Errorf("could not confirm the number was released: %w", err)
	}
	for _, number := range owned {
		if compactPhoneNumber(number.PhoneNumber) == compactPhoneNumber(intent.PhoneNumber) {
			return false, nil
		}
	}
	return dbNumberPurchaseIntentRetireSucceeded(ctx.AppDB(), intent)
}

func dbNumberPurchaseIntentStatus(db *sql.DB, token, status string, response json.RawMessage, errorMessage string) error {
	_, err := db.Exec(`UPDATE number_purchase_intents
        SET status = ?, response_json = ?, error_message = ?, updated_at = CURRENT_TIMESTAMP
        WHERE token = ?`, status, string(response), errorMessage, token)
	return err
}

func normalizeNumberType(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.NewReplacer("-", "_", " ", "_").Replace(value)
	switch value {
	case "tollfree", "toll_free_number", "landline_toll_free":
		return "toll_free"
	case "landline":
		return "local"
	case "fixed":
		return "local"
	case "mobile_lvn":
		return "mobile"
	default:
		return value
	}
}

func requiresNumberAddress(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	return value != "" && value != "none"
}

func validTwilioAddressSID(value string) bool {
	if len(value) != 34 || !strings.HasPrefix(value, "AD") {
		return false
	}
	for _, char := range value[2:] {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') && (char < 'A' || char > 'F') {
			return false
		}
	}
	return true
}

func stringListArg(args map[string]any, key string) []string {
	value, ok := args[key]
	if !ok || value == nil {
		return nil
	}
	switch list := value.(type) {
	case []string:
		return list
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, text)
			}
		}
		return out
	case string:
		if strings.TrimSpace(list) == "" {
			return nil
		}
		return strings.Split(list, ",")
	default:
		return nil
	}
}

func anyStringList(value any) []string {
	switch list := value.(type) {
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if text := stringValue(item); text != "" {
				out = append(out, text)
			}
		}
		return out
	case []string:
		return list
	case string:
		if list == "" {
			return nil
		}
		return strings.Split(list, ",")
	default:
		return nil
	}
}

func stringValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(typed), 'f', -1, 64)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	default:
		return ""
	}
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), strings.TrimSpace(wanted)) {
			return true
		}
	}
	return false
}

func digitsOnly(value string) bool {
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func numberPatternSafe(value string) bool {
	for _, char := range value {
		if (char >= '0' && char <= '9') || strings.ContainsRune("+*# ()-", char) {
			continue
		}
		return false
	}
	return true
}

func compactPhoneNumber(value string) string {
	var out strings.Builder
	for _, char := range value {
		if char >= '0' && char <= '9' {
			out.WriteRune(char)
		}
	}
	return out.String()
}

func priceFloat(value string) (float64, bool) {
	price, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	return price, err == nil
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// https://docs.ovhcloud.com/en/guides/web-cloud/domains/api-domain-order
// A lookup uses an empty, unassigned cart. Never add anything to a lookup cart.
type ovhRegistrar struct {
	bound *sdk.BoundIntegration
}

type ovhCart struct {
	CartID   string
	Items    []int64
	ReadOnly bool
}

type ovhMoney struct {
	Value        json.Number
	CurrencyCode string
}

type ovhOffer struct {
	Action      string
	Orderable   *bool
	PricingMode string
	Duration    []string
	Prices      []struct {
		Label string
		Price ovhMoney
	}
}

var ovhCartID = regexp.MustCompile("^[A-Za-z0-9-]{1,80}$")
var ovhCurrency = regexp.MustCompile("^[A-Z]{3}$")

// Do not return account details, provider error bodies or checkout URLs to callers.
func (r *ovhRegistrar) call(ctx *sdk.AppCtx, tool string, args map[string]any, out any, parents ...context.Context) error {
	raw, err := providerCall(ctx, r.bound, tool, args, parents...)
	if err != nil {
		var resp *responseError
		if errors.As(err, &resp) && resp.ProviderStatus > 0 {
			return &responseError{Code: 502, ProviderStatus: resp.ProviderStatus, Message: fmt.Sprintf("OVHcloud %s returned HTTP %d", tool, resp.ProviderStatus)}
		}
		return apiError(502, "OVHcloud "+tool+" failed; check the connection and permissions")
	}
	if out != nil && json.Unmarshal(raw, out) != nil {
		return apiError(502, "invalid OVHcloud "+tool+" response")
	}
	return nil
}

func (r *ovhRegistrar) newCart(ctx *sdk.AppCtx) (string, error) {
	var account struct{ OVHSubsidiary string }
	if err := r.call(ctx, "get_account", map[string]any{}, &account); err != nil {
		return "", err
	}
	if account.OVHSubsidiary == "" {
		return "", errors.New("OVHcloud omitted the billing subsidiary")
	}
	var c ovhCart
	err := r.call(ctx, "cart_create", map[string]any{"ovhSubsidiary": account.OVHSubsidiary, "expire": time.Now().UTC().Add(30 * time.Minute).Format(time.RFC3339)}, &c)
	if err != nil {
		return "", err
	}
	if !ovhCartID.MatchString(c.CartID) || c.ReadOnly || c.Items == nil || len(c.Items) != 0 {
		return "", errors.New("OVHcloud did not return a new empty cart")
	}
	return c.CartID, nil
}

func (r *ovhRegistrar) discard(ctx *sdk.AppCtx, cart string) {
	// If DELETE isn't granted the temporary cart still has a bounded lifetime.
	_ = r.call(ctx, "cart_delete", map[string]any{"cartId": cart}, nil)
}

func (r *ovhRegistrar) CheckAvailability(ctx *sdk.AppCtx, domain string) (*DomainAvailability, error) {
	cart, err := r.newCart(ctx)
	if err != nil {
		return nil, err
	}
	defer r.discard(ctx, cart)
	return r.lookup(ctx, cart, domain)
}

func (r *ovhRegistrar) lookup(ctx *sdk.AppCtx, cart, domain string) (*DomainAvailability, error) {
	var offers []ovhOffer
	if err := r.call(ctx, "cart_domain_options", map[string]any{"cartId": cart, "domain": domain}, &offers); err != nil {
		return nil, err
	}
	if offers == nil {
		return nil, errors.New("OVHcloud omitted domain offers")
	}
	av := &DomainAvailability{Domain: domain, Provider: "ovhcloud", ConnectionID: r.bound.ConnectionID, Known: true, Source: "registrar"}
	for _, offer := range offers {
		if offer.Orderable == nil || offer.Action == "" {
			return nil, errors.New("incomplete OVHcloud offer")
		}
		if !*offer.Orderable || offer.Action == "transfer" {
			continue
		}
		if offer.Action != "create" {
			return nil, errors.New("unrecognized OVHcloud offer action")
		}
		switch offer.PricingMode {
		case "create-premium", "premium":
			av.Premium = true
		case "create-default", "default":
			av.Premium = false
		default:
			return nil, errors.New("unsupported OVHcloud offer type")
		}
		av.Available = true
		av.MinDuration, av.Price, av.Currency = 0, "", ""
		for year := 1; year <= 10; year++ {
			if includes(offer.Duration, ovhTerm(year)) {
				av.MinDuration = year
				break
			}
		}
		if av.MinDuration == 0 {
			return nil, errors.New("no supported OVHcloud registration term")
		}
		for _, p := range offer.Prices {
			if p.Label == "TOTAL" && ovhCurrency.MatchString(p.Price.CurrencyCode) {
				if _, err := decimalCents(p.Price.Value.String()); err == nil {
					av.Price = p.Price.Value.String()
					av.Currency = p.Price.CurrencyCode
				}
			}
		}
		if !av.Premium {
			break
		}
	}
	return av, nil
}

func ovhTerm(years int) string { return "P" + strconv.Itoa(years) + "Y" }

func (r *ovhRegistrar) Pricing(*sdk.AppCtx, string) (any, error) {
	return nil, errors.New("OVHcloud quotes individual names; use domain_availability_check with a full domain")
}
func (r *ovhRegistrar) Register(*sdk.AppCtx, DomainRegistrationRequest) (json.RawMessage, error) {
	return nil, errors.New("OVHcloud checkout requires a confirmed registration intent")
}

func (r *ovhRegistrar) owned(ctx *sdk.AppCtx, domain string, parent context.Context) (map[string]any, error) {
	var row struct{ Domain string }
	if err := r.call(ctx, "domain_get", map[string]any{"serviceName": domain}, &row, parent); err != nil {
		return nil, err
	}
	if !strings.EqualFold(row.Domain, domain) {
		return nil, errors.New("OVHcloud did not confirm the requested domain")
	}
	return map[string]any{"domain": domain}, nil
}

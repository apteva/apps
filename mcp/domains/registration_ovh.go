package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type ovhItem struct {
	CartID         string
	ItemID         int64
	Duration       string
	Configurations []int64
	Options        []int64
	Settings       struct {
		Domain      string
		PricingMode string
		Quantity    int
	}
}

type ovhContract struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Kept server-side. Only reviewable terms are exposed by registrationDetails.
type ovhReview struct {
	CartID         string
	ItemID         int64
	Configurations []int64
	Contracts      []ovhContract
}

func (r *ovhRegistrar) prepare(ctx *sdk.AppCtx, args map[string]any, pid, domain string) (any, error) {
	if args["owner_legal_age"] != true {
		return nil, errors.New("confirm that the domain holder is of legal age before preparing an OVHcloud order")
	}
	for _, key := range []string{"auto_renew", "whois_privacy", "contacts", "coupon"} {
		if _, ok := args[key]; ok {
			return nil, fmt.Errorf("OVHcloud uses account defaults; omit %s", key)
		}
	}
	unlock, err := acquireDNSMutation(ctx.Done(), "registration:"+pid+":"+domain)
	if err != nil {
		return nil, err
	}
	defer unlock()
	var pending int
	if err = ctx.AppDB().QueryRow("SELECT COUNT(*) FROM registration_intents WHERE project_id=? AND domain=? AND status IN ('processing','unknown')", pid, domain).Scan(&pending); err != nil {
		return nil, err
	}
	if pending > 0 {
		return nil, apiError(409, "prior purchase unresolved; inspect its status before another purchase")
	}
	if d, err := dbDomainGetByName(ctx.AppDB(), pid, domain); err != nil {
		return nil, err
	} else if d != nil {
		return nil, apiError(409, "domain already exists in inventory")
	}
	cart, err := r.newCart(ctx)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			r.discard(ctx, cart)
		}
	}()
	if err = r.call(ctx, "cart_assign", map[string]any{"cartId": cart}, nil); err != nil {
		return nil, err
	}
	av, err := r.lookup(ctx, cart, domain)
	if err != nil {
		return nil, err
	}
	if !av.Known || !av.Available || av.Premium {
		return nil, errors.New("OVHcloud has no standard new registration for this name")
	}
	years, err := strictIntArg(args, "years", av.MinDuration, 1, 10)
	if err != nil {
		return nil, err
	}
	if years != av.MinDuration {
		return nil, fmt.Errorf("use the OVHcloud minimum term of %d year(s)", av.MinDuration)
	}
	var item ovhItem
	if err = r.call(ctx, "cart_domain_add", map[string]any{"cartId": cart, "domain": domain, "duration": ovhTerm(years), "pricingMode": "create-default", "quantity": 1}, &item); err != nil {
		return nil, err
	}
	if item.ItemID <= 0 || !item.matches(cart, domain, years) {
		return nil, errors.New("OVHcloud returned a different product or term")
	}
	var fields []struct {
		Label    string
		Required bool
	}
	if err = r.call(ctx, "cart_required_configuration", map[string]any{"cartId": cart, "itemId": item.ItemID}, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, errors.New("OVHcloud omitted configuration requirements")
	}
	for _, f := range fields {
		switch f.Label {
		case "OWNER_LEGAL_AGE":
			if err = r.call(ctx, "cart_configuration_add", map[string]any{"cartId": cart, "itemId": item.ItemID, "label": f.Label, "value": "true"}, nil); err != nil {
				return nil, err
			}
		case "DNS", "ADMIN_ACCOUNT", "TECH_ACCOUNT", "OWNER_CONTACT":
			if !f.Required {
				continue
			}
			fallthrough
		default:
			return nil, fmt.Errorf("OVHcloud requires additional configuration (%s); complete this registration with OVHcloud", f.Label)
		}
	}
	review, cents, currency, err := r.quote(ctx, cart, item.ItemID, domain, years)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(review)
	if err != nil {
		return nil, err
	}
	token, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	in := &RegistrationIntent{
		Token: token, ProjectID: pid, Domain: domain, Years: years, Notes: strArg(args, "notes"),
		Provider: "ovhcloud", ConnectionID: r.bound.ConnectionID,
		Price: fmt.Sprintf("%d.%02d", cents/100, cents%100), Currency: currency, CostCents: cents,
		Status: "prepared", BillingMode: "quoted", RequestJSON: data,
		ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
	}
	if err = dbRegistrationIntentInsert(ctx.AppDB(), in, ctx); err != nil {
		return nil, err
	}
	keep = true
	return registrationDetails(in), nil
}

func (item *ovhItem) matches(cart, domain string, years int) bool {
	return item.CartID == cart && item.Duration == ovhTerm(years) &&
		item.Settings.Domain == domain && item.Settings.Quantity == 1 &&
		item.Settings.PricingMode == "create-default" && len(item.Options) == 0
}

// Validate both the single cart item and the tax-inclusive dry-run quote.
// Never rely on the indicative offer price or trust a client-supplied total.
func (r *ovhRegistrar) quote(ctx *sdk.AppCtx, cart string, id int64, domain string, years int) (ovhReview, int64, string, error) {
	var c ovhCart
	var item ovhItem
	var q struct {
		OrderID   int64
		Prices    struct{ WithTax ovhMoney }
		Contracts []ovhContract
	}
	var review ovhReview
	args := map[string]any{"cartId": cart}
	if err := r.call(ctx, "cart_get", args, &c); err != nil {
		return review, 0, "", err
	}
	if c.CartID != cart || c.ReadOnly || len(c.Items) != 1 || c.Items[0] != id {
		return review, 0, "", errors.New("OVHcloud cart changed or expired")
	}
	if err := r.call(ctx, "cart_item_get", map[string]any{"cartId": cart, "itemId": id}, &item); err != nil {
		return review, 0, "", err
	}
	if item.ItemID != id || !item.matches(cart, domain, years) {
		return review, 0, "", errors.New("OVHcloud domain, offer or term changed")
	}
	if err := r.call(ctx, "cart_quote", args, &q); err != nil {
		return review, 0, "", err
	}
	money := q.Prices.WithTax
	cents, err := decimalCents(money.Value.String())
	if err != nil || cents > 100000000 || !ovhCurrency.MatchString(money.CurrencyCode) || q.OrderID != 0 || q.Contracts == nil {
		return review, 0, "", errors.New("invalid OVHcloud checkout preview")
	}
	for _, contract := range q.Contracts {
		u, err := url.Parse(contract.URL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.TrimSpace(contract.Name) == "" {
			return review, 0, "", errors.New("invalid OVHcloud contract link")
		}
	}
	return ovhReview{cart, id, item.Configurations, q.Contracts}, cents, money.CurrencyCode, nil
}

func (a *App) registerOVH(ctx *sdk.AppCtx, in *RegistrationIntent, args map[string]any) (any, error) {
	if in.Status == "succeeded" {
		return a.registrationResult(ctx, in, true), nil
	}
	if in.Status == "processing" && in.OperationID != "" {
		return a.pollOVH(ctx, in, context.Background())
	}
	if in.Status != "prepared" {
		return nil, apiError(409, "OVHcloud checkout cannot be repeated; inspect the original order")
	}
	if args["accept_ovh_terms"] != true {
		return nil, errors.New("explicit approval of OVHcloud contracts, withdrawal waiver and preferred payment is required")
	}
	var saved ovhReview
	if json.Unmarshal(in.RequestJSON, &saved) != nil || !ovhCartID.MatchString(saved.CartID) || saved.ItemID <= 0 || in.BillingMode != "quoted" || in.CostCents <= 0 {
		return nil, apiError(409, "invalid OVHcloud intent")
	}
	r, err := a.ovhForIntent(ctx, in)
	if err != nil {
		return nil, err
	}
	if time.Now().Before(in.ExpiresAt) {
		review, cents, currency, err := r.quote(ctx, saved.CartID, saved.ItemID, in.Domain, in.Years)
		if err != nil {
			return nil, err
		}
		if !slices.Equal(saved.Configurations, review.Configurations) || !slices.Equal(saved.Contracts, review.Contracts) || cents != in.CostCents || currency != in.Currency {
			if err = registrationTransition(ctx, in, "expired", nil, "cart or price changed"); err != nil {
				return nil, err
			}
			return nil, apiError(409, "OVHcloud cart or price changed; prepare and approve a new quote")
		}
	}
	now := time.Now().UTC()
	if !now.Before(in.ExpiresAt) {
		if err = registrationTransition(ctx, in, "expired", nil, "quote expired"); err != nil {
			return nil, err
		}
		return nil, apiError(409, "quote expired; prepare again")
	}
	// Claim before the only billable call. A lost response must never trigger a retry.
	if err = claimRegistration(ctx, in, now.Format(time.RFC3339)); err != nil {
		return nil, err
	}
	res, callErr := ctx.PlatformAPI().ExecuteIntegrationTool(in.ConnectionID, "cart_checkout", map[string]any{
		"cartId": saved.CartID, "autoPayWithPreferredPaymentMethod": true, "waiveRetractationPeriod": true,
	})
	var order struct{ OrderID int64 }
	if callErr != nil || res == nil || !res.Success || json.Unmarshal(res.Data, &order) != nil || order.OrderID <= 0 {
		out := registrationOutcome{Status: "unknown", Message: "OVHcloud checkout outcome unknown. Check the account and do not resubmit."}
		if callErr == nil && res != nil && !res.Success && submissionRejected(res.Status) {
			out.Status = "failed"
			out.ProviderStatus = res.Status
			out.Message = fmt.Sprintf("OVHcloud rejected checkout (HTTP %d)", res.Status)
		}
		if err = registrationTransitionOutcome(ctx, in, out); err != nil {
			return nil, err
		}
		if out.Status == "failed" {
			return map[string]any{"registered": false, "status": "failed", "provider_status": out.ProviderStatus, "error": out.Message, "confirmation_token": in.Token}, nil
		}
		return nil, apiError(502, out.Message)
	}
	in.OperationID = strconv.FormatInt(order.OrderID, 10)
	savedOrder, err := ctx.AppDB().Exec("UPDATE registration_intents SET operation_id=?,updated_at=CURRENT_TIMESTAMP WHERE project_id=? AND token=? AND status='processing' AND operation_id=''", in.OperationID, in.ProjectID, in.Token)
	if err != nil {
		return nil, fmt.Errorf("OVHcloud accepted order %s but persistence failed; do not resubmit: %w", in.OperationID, err)
	}
	if n, err := savedOrder.RowsAffected(); err != nil || n != 1 {
		return nil, fmt.Errorf("check OVHcloud order %s manually; do not resubmit", in.OperationID)
	}
	return ovhPending(in), nil
}

func ovhPending(in *RegistrationIntent) map[string]any {
	return map[string]any{"registered": false, "status": "processing", "operation_id": in.OperationID, "confirmation_token": in.Token}
}

func (a *App) ovhForIntent(ctx *sdk.AppCtx, in *RegistrationIntent) (*ovhRegistrar, error) {
	reg, _, err := a.registrarFor(ctx, in.ConnectionID, in.ProjectID)
	if err != nil {
		return nil, err
	}
	r, ok := reg.(*ovhRegistrar)
	if !ok || r.bound.ConnectionID != in.ConnectionID {
		return nil, apiError(409, "registrar identity changed")
	}
	return r, nil
}

func (a *App) pollOVH(ctx *sdk.AppCtx, in *RegistrationIntent, parent context.Context) (any, error) {
	r, err := a.ovhForIntent(ctx, in)
	if err != nil {
		return nil, err
	}
	id, err := strconv.ParseInt(in.OperationID, 10, 64)
	if err != nil || id <= 0 {
		return nil, errors.New("invalid OVHcloud order ID")
	}
	var status string
	if err = r.call(ctx, "order_status", map[string]any{"orderId": id}, &status, parent); err != nil {
		return nil, err
	}
	switch status {
	case "delivered":
		if _, err = r.owned(ctx, in.Domain, parent); err != nil {
			return nil, err
		}
		in.Raw, _ = json.Marshal(map[string]any{"order_id": id, "status": status})
		return completeRegistration(ctx, in)
	case "cancelled":
		if err = registrationTransition(ctx, in, "failed", nil, "OVHcloud cancelled the order. Verify billing before ordering again."); err != nil {
			return nil, err
		}
		return map[string]any{"registered": false, "status": "failed", "operation_id": in.OperationID}, nil
	case "checking", "delivering", "cancelling", "documentsRequested", "notPaid", "unknown":
		_, err = ctx.AppDB().Exec("UPDATE registration_intents SET provider_detail=?, updated_at=CURRENT_TIMESTAMP WHERE project_id=? AND token=? AND status='processing'", status, in.ProjectID, in.Token)
		return ovhPending(in), err
	default:
		return nil, errors.New("unrecognized OVHcloud order status")
	}
}

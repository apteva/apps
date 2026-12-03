package main

// v0.20.0: short product and plan overviews for agents.
//
// saas_plan_list used to return every plan in full (features, limits, usage
// sources, actions with their templates), which runs to ~100k characters on
// a real project, and SaaS had no way to list its products at all. These
// tools return one short row per product or plan; saas_plan_get (or
// saas_plan_list detail=true) still returns plans in full.

import (
	"database/sql"
	"errors"
	"sort"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// PlanPrice is the Catalog price a plan sells at, when Catalog answered.
type PlanPrice struct {
	ID              int64  `json:"id"`
	UnitAmountCents int64  `json:"unit_amount_cents"`
	Currency        string `json:"currency,omitempty"`
	Interval        string `json:"interval,omitempty"`
	IntervalCount   int64  `json:"interval_count,omitempty"`
	Nickname        string `json:"nickname,omitempty"`
}

// AccountCounts is how many accounts sit on a plan or product, by status.
type AccountCounts struct {
	Total    int            `json:"total"`
	ByStatus map[string]int `json:"by_status"`
}

func (c *AccountCounts) add(other AccountCounts) {
	c.Total += other.Total
	for status, n := range other.ByStatus {
		c.ByStatus[status] += n
	}
}

func newAccountCounts() AccountCounts { return AccountCounts{ByStatus: map[string]int{}} }

// PlanSummary is the short form of a plan.
type PlanSummary struct {
	Key                  string          `json:"key"`
	Name                 string          `json:"name"`
	BillingMode          string          `json:"billing_mode"`
	CatalogProductID     *int64          `json:"catalog_product_id,omitempty"`
	CatalogProduct       *CatalogProduct `json:"catalog_product,omitempty"`
	CatalogPriceID       *int64          `json:"catalog_price_id,omitempty"`
	Price                *PlanPrice      `json:"price,omitempty"`
	SubscriptionRequired bool            `json:"subscription_required"`
	Addons               int             `json:"addons"`
	Accounts             AccountCounts   `json:"accounts"`
}

// ProductSummary groups plans under their Catalog product. Plans with no
// product land in one row with product_id 0 and no_product true.
type ProductSummary struct {
	ProductID int64          `json:"product_id"`
	Name      string         `json:"name"`
	Slug      string         `json:"slug,omitempty"`
	NoProduct bool           `json:"no_product,omitempty"`
	Plans     []*PlanSummary `json:"plans"`
	Addons    int            `json:"addons"`
	Accounts  AccountCounts  `json:"accounts"`
}

// planProductFilter reads catalog_product_id: absent = no filter, 0 = plans
// without a product, n = plans on product n.
func planProductFilter(args map[string]any) (bool, int64, error) {
	if _, ok := args["catalog_product_id"]; !ok || args["catalog_product_id"] == nil {
		return false, 0, nil
	}
	id := int64Arg(args, "catalog_product_id")
	if id < 0 {
		return false, 0, errors.New("catalog_product_id must be 0 (no product) or a product id")
	}
	return true, id, nil
}

func dbPlanPage(db *sql.DB, pid string, filterProduct bool, productID int64, limit, offset int) ([]*Plan, int, error) {
	where := ` WHERE project_id=?`
	params := []any{pid}
	if filterProduct {
		if productID == 0 {
			where += ` AND catalog_product_id IS NULL`
		} else {
			where += ` AND catalog_product_id=?`
			params = append(params, productID)
		}
	}
	var total int
	if err := db.QueryRow(`SELECT COUNT(*) FROM saas_plans`+where, params...).Scan(&total); err != nil {
		return nil, 0, err
	}
	q := planSelect() + where + ` ORDER BY key`
	if limit > 0 {
		q += ` LIMIT ? OFFSET ?`
		params = append(params, limit, offset)
	}
	rows, err := db.Query(q, params...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*Plan
	for rows.Next() {
		p, err := scanPlan(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, p)
	}
	return out, total, rows.Err()
}

// dbPlanAccountCounts counts accounts per plan and status in one query.
func dbPlanAccountCounts(db *sql.DB, pid string) (map[string]AccountCounts, error) {
	rows, err := db.Query(`SELECT plan_key, status, COUNT(*) FROM saas_accounts WHERE project_id=? GROUP BY plan_key, status`, pid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]AccountCounts{}
	for rows.Next() {
		var plan, status string
		var n int
		if err := rows.Scan(&plan, &status, &n); err != nil {
			return nil, err
		}
		c, ok := out[plan]
		if !ok {
			c = newAccountCounts()
		}
		c.Total += n
		c.ByStatus[status] += n
		out[plan] = c
	}
	return out, rows.Err()
}

// catalogPrices fetches every Catalog price in one call. Best effort: on any
// error plans keep catalog_price_id only.
func catalogPrices(ctx *sdk.AppCtx, pid string) map[int64]*PlanPrice {
	var out struct {
		Prices []*PlanPrice `json:"prices"`
	}
	if err := ctx.PlatformAPI().CallAppResult("catalog", "catalog_prices_list", map[string]any{
		"_project_id": pid,
		"archived":    true,
		"limit":       200,
	}, &out); err != nil {
		return nil
	}
	prices := make(map[int64]*PlanPrice, len(out.Prices))
	for _, p := range out.Prices {
		if p != nil && p.ID != 0 {
			p.Currency = strings.ToUpper(p.Currency)
			prices[p.ID] = p
		}
	}
	return prices
}

// summarizePlans builds short rows for plans. Catalog product names come
// from enrichPlansWithCatalog; prices from one catalog_prices_list call.
func (a *App) summarizePlans(ctx *sdk.AppCtx, pid string, plans []*Plan) ([]*PlanSummary, map[string][]string, error) {
	db := ctx.AppDB()
	counts, err := dbPlanAccountCounts(db, pid)
	if err != nil {
		return nil, nil, err
	}
	addons, err := dbAddonsList(db, pid, false)
	if err != nil {
		return nil, nil, err
	}
	a.enrichPlansWithCatalog(ctx, pid, plans)
	var prices map[int64]*PlanPrice
	for _, p := range plans {
		if p.CatalogPriceID != nil {
			prices = catalogPrices(ctx, pid)
			break
		}
	}
	offered := map[string][]string{}
	out := make([]*PlanSummary, 0, len(plans))
	for _, p := range plans {
		s := &PlanSummary{
			Key: p.Key, Name: p.Name, BillingMode: p.BillingMode,
			CatalogProductID: p.CatalogProductID, CatalogProduct: p.CatalogProduct,
			CatalogPriceID: p.CatalogPriceID, SubscriptionRequired: p.SubscriptionRequired,
			Accounts: newAccountCounts(),
		}
		if c, ok := counts[p.Key]; ok {
			s.Accounts = c
		}
		if p.CatalogPriceID != nil && prices != nil {
			s.Price = prices[*p.CatalogPriceID]
		}
		for _, d := range addons {
			if addonOffered(d, p) == nil {
				s.Addons++
				offered[p.Key] = append(offered[p.Key], d.Key)
			}
		}
		out = append(out, s)
	}
	return out, offered, nil
}

func (a *App) toolProductList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := requireProject(ctx, args)
	if err != nil {
		return nil, err
	}
	plans, _, err := dbPlanPage(ctx.AppDB(), pid, false, 0, 0, 0)
	if err != nil {
		return nil, err
	}
	summaries, offered, err := a.summarizePlans(ctx, pid, plans)
	if err != nil {
		return nil, err
	}
	byProduct := map[int64]*ProductSummary{}
	addonSets := map[int64]map[string]bool{}
	for _, s := range summaries {
		var id int64
		if s.CatalogProductID != nil {
			id = *s.CatalogProductID
		}
		row, ok := byProduct[id]
		if !ok {
			row = &ProductSummary{ProductID: id, Accounts: newAccountCounts()}
			switch {
			case id == 0:
				row.Name, row.NoProduct = "No product", true
			case s.CatalogProduct != nil:
				row.Name, row.Slug = s.CatalogProduct.Name, s.CatalogProduct.Slug
			}
			byProduct[id] = row
			addonSets[id] = map[string]bool{}
		}
		row.Plans = append(row.Plans, s)
		row.Accounts.add(s.Accounts)
		for _, key := range offered[s.Key] {
			addonSets[id][key] = true
		}
	}
	products := make([]*ProductSummary, 0, len(byProduct))
	for id, row := range byProduct {
		row.Addons = len(addonSets[id])
		products = append(products, row)
	}
	// Named products first by name, then unknown names by id, "No product" last.
	sort.Slice(products, func(i, j int) bool {
		a, b := products[i], products[j]
		if a.NoProduct != b.NoProduct {
			return b.NoProduct
		}
		if (a.Name == "") != (b.Name == "") {
			return b.Name == ""
		}
		if a.Name != b.Name {
			return strings.ToLower(a.Name) < strings.ToLower(b.Name)
		}
		return a.ProductID < b.ProductID
	})
	return map[string]any{"products": products, "count": len(products), "plans": len(summaries)}, nil
}

func (a *App) toolPlanList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := requireProject(ctx, args)
	if err != nil {
		return nil, err
	}
	filter, productID, err := planProductFilter(args)
	if err != nil {
		return nil, err
	}
	detail := boolArg(args, "detail")
	limit := int(int64Arg(args, "limit"))
	if limit <= 0 {
		limit = 50
	}
	max := 200
	if detail {
		max = 20
	}
	if limit > max {
		limit = max
	}
	offset := int(int64Arg(args, "offset"))
	if offset < 0 {
		return nil, errors.New("offset must be non-negative")
	}
	db := ctx.AppDB()
	plans, total, err := dbPlanPage(db, pid, filter, productID, limit, offset)
	if err != nil {
		return nil, err
	}
	page := map[string]any{
		"count": len(plans), "total": total, "limit": limit, "offset": offset,
		"has_more": offset+len(plans) < total, "detail": detail,
	}
	if detail {
		if err := hydratePlanList(db, pid, plans); err != nil {
			return nil, err
		}
		a.enrichPlansWithCatalog(ctx, pid, plans)
		if plans == nil {
			plans = []*Plan{}
		}
		page["plans"] = plans
		return page, nil
	}
	summaries, _, err := a.summarizePlans(ctx, pid, plans)
	if err != nil {
		return nil, err
	}
	page["plans"] = summaries
	return page, nil
}

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Importing a Shopify catalogue. Everything that knows about Shopify is in
// this file.
//
//   - Each product becomes a Catalog product and a draft Commerce listing in
//     the store named by the shopify_import_store setting (or the project's
//     only store). An import never publishes, and a re-import leaves the
//     listing's status alone.
//   - Each variant becomes a Commerce variant with a Catalog price in the
//     shop's currency, converted to minor units exactly. A changed price
//     gets a new Catalog price and the old one is archived.
//   - Custom and smart collections become draft Commerce collections with
//     their products. Smart collections arrive as plain lists.
//   - Active locations become Inventory locations, and each variant's
//     available stock per location is set by adjusting the difference.
//     Without the Inventory app, stock is skipped.
//
// Orders, customers, discounts, metafields and image files are not
// imported; the product's image URL is kept in the listing's metadata.
// Nothing is written to Shopify, and nothing is deleted here when it is
// deleted there.

const (
	shopifySource         = "shopify"
	shopifyRole           = "shopify_source"
	shopifyStoreConfigKey = "shopify_import_store"

	// Page sizes keep each GraphQL query under Shopify's 1,000-point cost cap.
	shopifyProductsPage   = 5
	shopifyVariantsPage   = 50
	shopifyCollectionPage = 10
	shopifyMembersPage    = 50
	shopifyLevelsPage     = 100
	shopifyThrottleTries  = 6
)

// shopifySleep waits between throttled GraphQL calls; tests replace it.
var shopifySleep = func(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// commerceImports serves imports_list, import_start and import_status, and
// the /imports routes.
var commerceImports = sdk.NewImports(sdk.ImportSource{
	Source: shopifySource, Role: shopifyRole,
	Run: func(ctx context.Context, run *sdk.ImportRun) error { return (&App{}).importShopify(ctx, run) },
})

// ---- Shopify reads ----

type shopifyPageInfo struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

type shopifyVariant struct {
	ID              string  `json:"id"`
	Title           string  `json:"title"`
	SKU             string  `json:"sku"`
	Price           string  `json:"price"`
	CompareAtPrice  *string `json:"compareAtPrice"`
	Position        int     `json:"position"`
	Taxable         bool    `json:"taxable"`
	SelectedOptions []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"selectedOptions"`
	InventoryItem struct {
		ID               string `json:"id"`
		Tracked          bool   `json:"tracked"`
		RequiresShipping bool   `json:"requiresShipping"`
	} `json:"inventoryItem"`
}

type shopifyVariantConnection struct {
	PageInfo shopifyPageInfo  `json:"pageInfo"`
	Nodes    []shopifyVariant `json:"nodes"`
}

type shopifyProduct struct {
	ID              string `json:"id"`
	Handle          string `json:"handle"`
	Title           string `json:"title"`
	DescriptionHTML string `json:"descriptionHtml"`
	Vendor          string `json:"vendor"`
	ProductType     string `json:"productType"`
	Status          string `json:"status"`
	FeaturedMedia   *struct {
		Preview struct {
			Image *struct {
				URL string `json:"url"`
			} `json:"image"`
		} `json:"preview"`
	} `json:"featuredMedia"`
	Options []struct {
		Name string `json:"name"`
	} `json:"options"`
	Variants shopifyVariantConnection `json:"variants"`
}

type shopifyCollection struct {
	ID              string `json:"id"`
	Handle          string `json:"handle"`
	Title           string `json:"title"`
	DescriptionHTML string `json:"descriptionHtml"`
	RuleSet         *struct {
		AppliedDisjunctively bool `json:"appliedDisjunctively"`
	} `json:"ruleSet"`
	Products struct {
		PageInfo shopifyPageInfo `json:"pageInfo"`
		Nodes    []struct {
			ID string `json:"id"`
		} `json:"nodes"`
	} `json:"products"`
}

type shopifyLocation struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	IsActive bool   `json:"isActive"`
}

type shopifyLevel struct {
	Item struct {
		ID      string `json:"id"`
		Tracked bool   `json:"tracked"`
		Variant *struct {
			ID string `json:"id"`
		} `json:"variant"`
	} `json:"item"`
	Quantities []struct {
		Name     string `json:"name"`
		Quantity int64  `json:"quantity"`
	} `json:"quantities"`
}

const shopifyVariantFields = `id title sku price compareAtPrice position taxable
  selectedOptions { name value }
  inventoryItem { id tracked requiresShipping }`

var (
	shopifyShopQuery     = `query ShopCurrency { shop { currencyCode } }`
	shopifyProductsQuery = `query Products($cursor: String) {
  products(first: ` + strconv.Itoa(shopifyProductsPage) + `, after: $cursor, sortKey: ID) {
    pageInfo { hasNextPage endCursor }
    nodes {
      id handle title descriptionHtml vendor productType status
      featuredMedia { preview { image { url } } }
      options { name }
      variants(first: ` + strconv.Itoa(shopifyVariantsPage) + `) { pageInfo { hasNextPage endCursor } nodes { ` + shopifyVariantFields + ` } }
    }
  }
}`
	shopifyMoreVariantsQuery = `query MoreVariants($id: ID!, $cursor: String) {
  product(id: $id) {
    variants(first: 100, after: $cursor) { pageInfo { hasNextPage endCursor } nodes { ` + shopifyVariantFields + ` } }
  }
}`
	shopifyCollectionsQuery = `query Collections($cursor: String) {
  collections(first: ` + strconv.Itoa(shopifyCollectionPage) + `, after: $cursor, sortKey: ID) {
    pageInfo { hasNextPage endCursor }
    nodes {
      id handle title descriptionHtml ruleSet { appliedDisjunctively }
      products(first: ` + strconv.Itoa(shopifyMembersPage) + `) { pageInfo { hasNextPage endCursor } nodes { id } }
    }
  }
}`
	shopifyMoreMembersQuery = `query MoreMembers($id: ID!, $cursor: String) {
  collection(id: $id) { products(first: 250, after: $cursor) { pageInfo { hasNextPage endCursor } nodes { id } } }
}`
	shopifyLocationsQuery = `query Locations($cursor: String) {
  locations(first: 100, after: $cursor) { pageInfo { hasNextPage endCursor } nodes { id name isActive } }
}`
	shopifyLevelsQuery = `query Levels($id: ID!, $cursor: String) {
  location(id: $id) {
    inventoryLevels(first: ` + strconv.Itoa(shopifyLevelsPage) + `, after: $cursor) {
      pageInfo { hasNextPage endCursor }
      nodes { item { id tracked variant { id } } quantities(names: ["available"]) { name quantity } }
    }
  }
}`
)

// shopifyGraphQL runs one query through the connector's graphql tool and
// decodes its data. Shopify reports throttling inside a 200 answer, which
// the SDK does not retry, so it is retried here.
func shopifyGraphQL(ctx context.Context, run *sdk.ImportRun, query string, variables map[string]any, out any) error {
	if variables == nil {
		variables = map[string]any{}
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	var err error
	for attempt := 1; attempt <= shopifyThrottleTries; attempt++ {
		err = run.Call(ctx, "graphql", map[string]any{"query": query, "variables": variables}, &envelope)
		if err == nil || !strings.Contains(strings.ToUpper(err.Error()), "THROTTLED") || attempt == shopifyThrottleTries {
			break
		}
		if waitErr := shopifySleep(ctx, time.Duration(attempt*2)*time.Second); waitErr != nil {
			return waitErr
		}
	}
	if err != nil {
		return err
	}
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return errors.New("shopify graphql: answer has no data")
	}
	return json.Unmarshal(envelope.Data, out)
}

// ---- Money ----

// currencyMinorUnits is ISO 4217's number of decimal places for the
// currencies that do not use two.
var currencyMinorUnits = map[string]int{
	"BIF": 0, "CLP": 0, "DJF": 0, "GNF": 0, "ISK": 0, "JPY": 0, "KMF": 0, "KRW": 0, "PYG": 0,
	"RWF": 0, "UGX": 0, "UYI": 0, "VND": 0, "VUV": 0, "XAF": 0, "XOF": 0, "XPF": 0,
	"BHD": 3, "IQD": 3, "JOD": 3, "KWD": 3, "LYD": 3, "OMR": 3, "TND": 3,
	"CLF": 4, "UYW": 4,
}

// shopifyMinorUnits turns Shopify's decimal price string into the
// currency's minor units without going through floating point. A price
// with more decimal places than the currency has is rejected rather than
// rounded.
func shopifyMinorUnits(amount, currency string) (int64, error) {
	amount = strings.TrimSpace(amount)
	if amount == "" {
		return 0, errors.New("price is empty")
	}
	places, ok := currencyMinorUnits[strings.ToUpper(currency)]
	if !ok {
		places = 2
	}
	if strings.HasPrefix(amount, "-") {
		return 0, fmt.Errorf("price %s is negative", amount)
	}
	whole, frac, _ := strings.Cut(amount, ".")
	frac = strings.TrimRight(frac, "0")
	if len(frac) > places {
		return 0, fmt.Errorf("price %s has more decimal places than %s allows", amount, currency)
	}
	frac += strings.Repeat("0", places-len(frac))
	if whole == "" {
		whole = "0"
	}
	for _, r := range whole + frac {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("price %s is not a decimal number", amount)
		}
	}
	return strconv.ParseInt(whole+frac, 10, 64)
}

// shopifyLegacyID returns the number at the end of a Shopify global id.
func shopifyLegacyID(gid string) string {
	if i := strings.LastIndex(gid, "/"); i >= 0 {
		return gid[i+1:]
	}
	return gid
}

// ---- The run ----

type shopifyImport struct {
	a        *App
	ctx      context.Context
	run      *sdk.ImportRun
	app      *sdk.AppCtx
	db       *sql.DB
	pid      string
	store    *Store
	currency string
}

func (a *App) importShopify(ctx context.Context, run *sdk.ImportRun) error {
	app := run.App()
	pid := run.ProjectID()
	store, err := resolveStore(app.AppDB(), pid, map[string]any{"store_slug": strings.TrimSpace(app.Config().Get(shopifyStoreConfigKey))})
	if err != nil {
		return fmt.Errorf("choose the store to import into in the %s setting: %w", shopifyStoreConfigKey, err)
	}
	im := &shopifyImport{a: a, ctx: ctx, run: run, app: app.WithProject(pid), db: app.AppDB(), pid: pid, store: store}

	var shop struct {
		Shop struct {
			CurrencyCode string `json:"currencyCode"`
		} `json:"shop"`
	}
	if err := shopifyGraphQL(ctx, run, shopifyShopQuery, nil, &shop); err != nil {
		return err
	}
	im.currency = strings.ToUpper(shop.Shop.CurrencyCode)
	if !looksLikeCurrency(im.currency) {
		return fmt.Errorf("shopify returned no shop currency")
	}

	if err := im.importProducts(); err != nil {
		return err
	}
	if err := im.importCollections(); err != nil {
		return err
	}
	return im.importStock()
}

// lookupLocal returns what the id map holds for key, ignoring the hash.
func (im *shopifyImport) lookupLocal(key string) (int64, error) {
	item, err := im.run.Lookup(key, "")
	if err != nil {
		return 0, err
	}
	id, _ := strconv.ParseInt(item.LocalID, 10, 64)
	return id, nil
}

func (im *shopifyImport) record(key string, localID int64, hash string) error {
	return im.run.Record(nil, key, strconv.FormatInt(localID, 10), hash)
}

// ---- Products and variants ----

func (im *shopifyImport) importProducts() error {
	cursor := ""
	for {
		var page struct {
			Products struct {
				PageInfo shopifyPageInfo  `json:"pageInfo"`
				Nodes    []shopifyProduct `json:"nodes"`
			} `json:"products"`
		}
		vars := map[string]any{}
		if cursor != "" {
			vars["cursor"] = cursor
		}
		if err := shopifyGraphQL(im.ctx, im.run, shopifyProductsQuery, vars, &page); err != nil {
			return err
		}
		for _, product := range page.Products.Nodes {
			if err := im.ctx.Err(); err != nil {
				return err
			}
			if err := im.completeVariants(&product); err != nil {
				return err
			}
			if err := im.importProduct(product); err != nil {
				return err
			}
		}
		if !page.Products.PageInfo.HasNextPage {
			return nil
		}
		cursor = page.Products.PageInfo.EndCursor
	}
}

func (im *shopifyImport) completeVariants(product *shopifyProduct) error {
	info := product.Variants.PageInfo
	for info.HasNextPage {
		var more struct {
			Product struct {
				Variants shopifyVariantConnection `json:"variants"`
			} `json:"product"`
		}
		if err := shopifyGraphQL(im.ctx, im.run, shopifyMoreVariantsQuery, map[string]any{"id": product.ID, "cursor": info.EndCursor}, &more); err != nil {
			return err
		}
		product.Variants.Nodes = append(product.Variants.Nodes, more.Product.Variants.Nodes...)
		info = more.Product.Variants.PageInfo
	}
	return nil
}

func (p shopifyProduct) imageURL() string {
	if p.FeaturedMedia != nil && p.FeaturedMedia.Preview.Image != nil {
		return p.FeaturedMedia.Preview.Image.URL
	}
	return ""
}

func (p shopifyProduct) hash() string {
	options := make([]string, 0, len(p.Options))
	for _, o := range p.Options {
		options = append(options, o.Name)
	}
	return sdk.ImportHash(p.Handle, p.Title, p.DescriptionHTML, p.Vendor, p.ProductType, p.imageURL(), strings.Join(options, "\x1f"))
}

func (im *shopifyImport) listingMetadata(p shopifyProduct, existing map[string]any) map[string]any {
	meta := copyMap(existing)
	meta["source"] = shopifySource
	meta["shopify_product_id"] = p.ID
	meta["shopify_handle"] = p.Handle
	meta["shopify_status"] = strings.ToLower(p.Status)
	meta["image_url"] = p.imageURL()
	meta["image_note"] = "Image kept as its Shopify URL; image files are not imported."
	return meta
}

// importProduct writes one product and its variants. It returns an error
// only when the run cannot go on; an item that fails is reported.
func (im *shopifyImport) importProduct(p shopifyProduct) error {
	productKey := "product:" + p.ID
	if strings.EqualFold(p.Status, "ARCHIVED") {
		im.run.Skipped(p.ID, p.Title, "archived in Shopify")
		return nil
	}
	hash := p.hash()
	item, err := im.run.Lookup(productKey, hash)
	if err != nil {
		return err
	}
	listingID, _ := strconv.ParseInt(item.LocalID, 10, 64)
	var listing *Listing
	if listingID != 0 {
		if listing, err = dbListingGet(im.db, im.pid, listingID, false); err != nil {
			return err
		}
	}

	switch {
	case im.run.Preview():
		if item.Changed || listing == nil {
			im.run.WouldWrite(listing != nil)
		} else {
			im.run.Unchanged()
		}
	case listing == nil:
		listing, err = im.createListing(p)
		if err != nil {
			im.run.Failed(p.ID, p.Title, err)
			return nil
		}
		if err := im.record(productKey, listing.ID, hash); err != nil {
			return err
		}
	case item.Changed:
		if err := im.updateListing(p, listing); err != nil {
			im.run.Failed(p.ID, p.Title, err)
			return nil
		}
		if err := im.record(productKey, listing.ID, hash); err != nil {
			return err
		}
	default:
		im.run.Unchanged()
	}

	for _, v := range p.Variants.Nodes {
		if err := im.importVariant(p, listing, v); err != nil {
			return err
		}
	}
	return nil
}

// createListing creates the Catalog product (or reuses the one an earlier,
// half-finished run created) and then the draft listing.
func (im *shopifyImport) createListing(p shopifyProduct) (*Listing, error) {
	catalogKey := "catalog:" + p.ID
	catalogID, err := im.lookupLocal(catalogKey)
	if err != nil {
		return nil, err
	}
	if catalogID == 0 {
		var resp map[string]any
		if err := im.app.PlatformAPI().CallAppResult("catalog", "catalog_products_create", map[string]any{
			"_project_id":  im.pid,
			"name":         p.Title,
			"type":         "one_time",
			"slug":         "shopify-" + shopifyLegacyID(p.ID),
			"description":  p.DescriptionHTML,
			"category":     p.ProductType,
			"tax_category": "standard",
			"metadata":     map[string]any{"source": shopifySource, "shopify_product_id": p.ID, "store_id": im.store.ID},
		}, &resp); err != nil {
			return nil, fmt.Errorf("create Catalog product: %w", err)
		}
		catalogID = firstNonZero(intArg(unwrap(resp, "product"), "id"), intArg(resp, "id"))
		if catalogID == 0 {
			return nil, errors.New("Catalog product response has no id")
		}
		if err := im.record(catalogKey, catalogID, "1"); err != nil {
			return nil, err
		}
	}
	handle, err := im.freeListingHandle(p.Handle, p.Title)
	if err != nil {
		return nil, err
	}
	meta := im.listingMetadata(p, nil)
	if handle != slugify(firstNonEmpty(p.Handle, p.Title)) {
		meta["handle_note"] = "The Shopify handle " + p.Handle + " was already used in this store, so this listing is " + handle + "."
	}
	listing, err := dbListingCreate(im.db, im.pid, map[string]any{
		"store_id": im.store.ID, "catalog_product_id": catalogID, "handle": handle, "title": p.Title,
		"description_html": p.DescriptionHTML, "vendor": p.Vendor, "product_type": p.ProductType,
		"status": "draft", "metadata": meta,
	})
	if err != nil {
		return nil, fmt.Errorf("create Commerce listing: %w", err)
	}
	return listing, nil
}

func (im *shopifyImport) updateListing(p shopifyProduct, listing *Listing) error {
	if listing.CatalogProductID != nil {
		var ignored map[string]any
		if err := im.app.PlatformAPI().CallAppResult("catalog", "catalog_products_update", map[string]any{
			"_project_id": im.pid, "id": *listing.CatalogProductID,
			"patch": map[string]any{"name": p.Title, "description": p.DescriptionHTML, "category": p.ProductType},
		}, &ignored); err != nil {
			return fmt.Errorf("update Catalog product: %w", err)
		}
	}
	_, err := dbListingUpdate(im.db, im.pid, listing.ID, map[string]any{
		"title": p.Title, "description_html": p.DescriptionHTML, "vendor": p.Vendor, "product_type": p.ProductType,
		"metadata": im.listingMetadata(p, listing.Metadata),
	})
	return err
}

// freeListingHandle returns the Shopify handle, or the first of
// handle-shopify, handle-shopify-2, ... that no listing in the store uses.
func (im *shopifyImport) freeListingHandle(handle, title string) (string, error) {
	base := slugify(firstNonEmpty(handle, title))
	if base == "" {
		base = "shopify-product"
	}
	for n := 0; n < 100; n++ {
		candidate := base
		if n == 1 {
			candidate = base + "-shopify"
		} else if n > 1 {
			candidate = fmt.Sprintf("%s-shopify-%d", base, n)
		}
		var taken int
		err := im.db.QueryRow(`SELECT COUNT(*) FROM commerce_listings WHERE project_id=? AND store_id=? AND handle=?`, im.pid, im.store.ID, candidate).Scan(&taken)
		if err != nil {
			return "", err
		}
		if taken == 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no free handle for %s", base)
}

func (im *shopifyImport) freeCollectionHandle(handle, title string) (string, error) {
	base := slugify(firstNonEmpty(handle, title))
	for n := 0; n < 100; n++ {
		candidate := base
		if n == 1 {
			candidate = base + "-shopify"
		} else if n > 1 {
			candidate = fmt.Sprintf("%s-shopify-%d", base, n)
		}
		var taken int
		err := im.db.QueryRow(`SELECT COUNT(*) FROM commerce_collections WHERE project_id=? AND store_id=? AND handle=?`, im.pid, im.store.ID, candidate).Scan(&taken)
		if err != nil {
			return "", err
		}
		if taken == 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no free handle for %s", base)
}

type shopifyVariantValues struct {
	priceCents   int64
	compareCents int64
	options      [3]string
}

func (im *shopifyImport) variantValues(v shopifyVariant) (shopifyVariantValues, error) {
	var out shopifyVariantValues
	var err error
	if out.priceCents, err = shopifyMinorUnits(v.Price, im.currency); err != nil {
		return out, err
	}
	if v.CompareAtPrice != nil && strings.TrimSpace(*v.CompareAtPrice) != "" {
		if out.compareCents, err = shopifyMinorUnits(*v.CompareAtPrice, im.currency); err != nil {
			return out, err
		}
	}
	for i, o := range v.SelectedOptions {
		if i < 3 {
			out.options[i] = o.Value
		}
	}
	return out, nil
}

func (im *shopifyImport) variantHash(v shopifyVariant) string {
	compare := ""
	if v.CompareAtPrice != nil {
		compare = *v.CompareAtPrice
	}
	options := make([]string, 0, len(v.SelectedOptions))
	for _, o := range v.SelectedOptions {
		options = append(options, o.Name+"="+o.Value)
	}
	return sdk.ImportHash(v.SKU, v.Title, strings.Join(options, "\x1f"), v.Price, compare, im.currency,
		strconv.FormatBool(v.Taxable), strconv.FormatBool(v.InventoryItem.RequiresShipping), strconv.Itoa(v.Position))
}

func (im *shopifyImport) variantMetadata(v shopifyVariant, existing map[string]any) map[string]any {
	meta := copyMap(existing)
	meta["source"] = shopifySource
	meta["shopify_variant_id"] = v.ID
	meta["shopify_inventory_item_id"] = v.InventoryItem.ID
	return meta
}

func (im *shopifyImport) importVariant(p shopifyProduct, listing *Listing, v shopifyVariant) error {
	key := "variant:" + v.ID
	title := p.Title + " / " + v.Title
	hash := im.variantHash(v)
	item, err := im.run.Lookup(key, hash)
	if err != nil {
		return err
	}
	variantID, _ := strconv.ParseInt(item.LocalID, 10, 64)
	var existing *Variant
	if variantID != 0 {
		if existing, err = dbVariantGet(im.db, im.pid, variantID); err != nil {
			return err
		}
	}
	values, valueErr := im.variantValues(v)

	if im.run.Preview() {
		switch {
		case valueErr != nil:
			im.run.Failed(v.ID, title, valueErr)
		case item.Changed || existing == nil:
			im.run.WouldWrite(existing != nil)
		default:
			im.run.Unchanged()
		}
		return nil
	}
	if listing == nil {
		// The product failed; the next run imports its variants with it.
		return nil
	}
	if valueErr != nil {
		im.run.Failed(v.ID, title, valueErr)
		return nil
	}
	if existing != nil {
		im.archivePendingPrice(existing)
		if !item.Changed {
			im.run.Unchanged()
			return nil
		}
		return im.updateVariant(key, hash, title, v, values, existing)
	}

	result, err := im.a.toolVariantsCreate(im.app, map[string]any{
		"_project_id": im.pid, "listing_id": listing.ID, "sku": v.SKU, "title": v.Title,
		"option1": values.options[0], "option2": values.options[1], "option3": values.options[2],
		"price_cents": values.priceCents, "currency": im.currency, "compare_at_price_cents": values.compareCents,
		"taxable": v.Taxable, "requires_shipping": v.InventoryItem.RequiresShipping, "sort_order": v.Position,
		"metadata": im.variantMetadata(v, nil),
	})
	if err != nil {
		im.run.Failed(v.ID, title, err)
		return nil
	}
	created, _ := result.(map[string]any)["variant"].(*Variant)
	if created == nil {
		im.run.Failed(v.ID, title, errors.New("Commerce returned no variant"))
		return nil
	}
	return im.record(key, created.ID, hash)
}

// updateVariant changes a variant in place. A new amount or currency gets a
// new Catalog price (Catalog prices cannot change amount); the old price is
// archived once the variant points at the new one.
func (im *shopifyImport) updateVariant(key, hash, title string, v shopifyVariant, values shopifyVariantValues, existing *Variant) error {
	patch := map[string]any{
		"sku": v.SKU, "title": v.Title,
		"option1": values.options[0], "option2": values.options[1], "option3": values.options[2],
		"compare_at_price_cents": values.compareCents, "taxable": v.Taxable,
		"requires_shipping": v.InventoryItem.RequiresShipping, "sort_order": v.Position,
		"metadata": im.variantMetadata(v, existing.Metadata),
	}
	priceChanged := values.priceCents != existing.PriceCents || im.currency != existing.Currency
	var oldPriceID int64
	if existing.CatalogPriceID != nil {
		oldPriceID = *existing.CatalogPriceID
	}
	if priceChanged {
		patch["price_cents"] = values.priceCents
		patch["currency"] = im.currency
		if values.priceCents == 0 {
			patch["catalog_price_id"] = int64(0)
		}
	}
	result, err := im.a.toolVariantsUpdate(im.app, map[string]any{"_project_id": im.pid, "id": existing.ID, "patch": patch})
	if err != nil {
		im.run.Failed(v.ID, title, err)
		return nil
	}
	updated, _ := result.(map[string]any)["variant"].(*Variant)
	if priceChanged && oldPriceID != 0 && updated != nil && (updated.CatalogPriceID == nil || *updated.CatalogPriceID != oldPriceID) {
		if err := im.archiveCatalogPrice(oldPriceID); err != nil {
			// Keep the variant's new price; archive the old one next run.
			meta := copyMap(updated.Metadata)
			meta["shopify_pending_price_archive"] = oldPriceID
			if _, err := dbVariantUpdate(im.db, im.pid, updated.ID, map[string]any{"metadata": meta}); err != nil {
				return err
			}
		}
	}
	return im.record(key, existing.ID, hash)
}

func (im *shopifyImport) archiveCatalogPrice(id int64) error {
	var ignored map[string]any
	return im.app.PlatformAPI().CallAppResult("catalog", "catalog_prices_archive", map[string]any{"_project_id": im.pid, "id": id}, &ignored)
}

// archivePendingPrice finishes a price change whose old price could not be
// archived on an earlier run.
func (im *shopifyImport) archivePendingPrice(variant *Variant) {
	pending := intArg(variant.Metadata, "shopify_pending_price_archive")
	if pending == 0 {
		return
	}
	if err := im.archiveCatalogPrice(pending); err != nil {
		return
	}
	meta := copyMap(variant.Metadata)
	delete(meta, "shopify_pending_price_archive")
	_, _ = dbVariantUpdate(im.db, im.pid, variant.ID, map[string]any{"metadata": meta})
}

// ---- Collections ----

func (im *shopifyImport) importCollections() error {
	cursor := ""
	for {
		var page struct {
			Collections struct {
				PageInfo shopifyPageInfo     `json:"pageInfo"`
				Nodes    []shopifyCollection `json:"nodes"`
			} `json:"collections"`
		}
		vars := map[string]any{}
		if cursor != "" {
			vars["cursor"] = cursor
		}
		if err := shopifyGraphQL(im.ctx, im.run, shopifyCollectionsQuery, vars, &page); err != nil {
			return err
		}
		for _, c := range page.Collections.Nodes {
			if err := im.ctx.Err(); err != nil {
				return err
			}
			members, err := im.collectionMembers(c)
			if err != nil {
				return err
			}
			if err := im.importCollection(c, members); err != nil {
				return err
			}
		}
		if !page.Collections.PageInfo.HasNextPage {
			return nil
		}
		cursor = page.Collections.PageInfo.EndCursor
	}
}

func (im *shopifyImport) collectionMembers(c shopifyCollection) ([]string, error) {
	var ids []string
	for _, n := range c.Products.Nodes {
		ids = append(ids, n.ID)
	}
	info := c.Products.PageInfo
	for info.HasNextPage {
		var more struct {
			Collection struct {
				Products struct {
					PageInfo shopifyPageInfo `json:"pageInfo"`
					Nodes    []struct {
						ID string `json:"id"`
					} `json:"nodes"`
				} `json:"products"`
			} `json:"collection"`
		}
		if err := shopifyGraphQL(im.ctx, im.run, shopifyMoreMembersQuery, map[string]any{"id": c.ID, "cursor": info.EndCursor}, &more); err != nil {
			return nil, err
		}
		for _, n := range more.Collection.Products.Nodes {
			ids = append(ids, n.ID)
		}
		info = more.Collection.Products.PageInfo
	}
	return ids, nil
}

func (im *shopifyImport) importCollection(c shopifyCollection, members []string) error {
	key := "collection:" + c.ID
	// Membership is part of the hash, and so is whether each member has a
	// listing yet, so a collection whose product failed is written again.
	listings := make([]int64, 0, len(members))
	present := make([]string, 0, len(members))
	for _, productID := range members {
		listingID, err := im.lookupLocal("product:" + productID)
		if err != nil {
			return err
		}
		if listingID != 0 {
			listings = append(listings, listingID)
		}
		present = append(present, productID+"="+strconv.FormatBool(listingID != 0))
	}
	smart := c.RuleSet != nil
	hash := sdk.ImportHash(c.Handle, c.Title, c.DescriptionHTML, strconv.FormatBool(smart), strings.Join(present, "\x1f"))
	item, err := im.run.Lookup(key, hash)
	if err != nil {
		return err
	}
	collectionID, _ := strconv.ParseInt(item.LocalID, 10, 64)
	var collection *Collection
	if collectionID != 0 {
		if collection, err = dbCollectionGet(im.db, im.pid, collectionID); err != nil {
			return err
		}
	}
	if im.run.Preview() {
		if item.Changed || collection == nil {
			im.run.WouldWrite(collection != nil)
		} else {
			im.run.Unchanged()
		}
		return nil
	}
	if collection != nil && !item.Changed {
		im.run.Unchanged()
		return nil
	}
	meta := map[string]any{"source": shopifySource, "shopify_collection_id": c.ID, "shopify_handle": c.Handle, "shopify_smart": smart}
	if smart {
		meta["note"] = "Imported from a Shopify smart collection as a fixed list; its rules are not imported."
	}
	if collection == nil {
		handle, err := im.freeCollectionHandle(c.Handle, c.Title)
		if err != nil {
			im.run.Failed(c.ID, c.Title, err)
			return nil
		}
		collection, err = dbCollectionCreate(im.db, im.pid, map[string]any{
			"store_id": im.store.ID, "handle": handle, "title": c.Title, "description_html": c.DescriptionHTML,
			"status": "draft", "metadata": meta,
		})
		if err != nil {
			im.run.Failed(c.ID, c.Title, err)
			return nil
		}
	} else if _, err := dbCollectionUpdate(im.db, im.pid, collection.ID, map[string]any{"title": c.Title, "description_html": c.DescriptionHTML}); err != nil {
		im.run.Failed(c.ID, c.Title, err)
		return nil
	}
	if err := im.syncCollectionListings(collection.ID, listings); err != nil {
		im.run.Failed(c.ID, c.Title, err)
		return nil
	}
	return im.record(key, collection.ID, hash)
}

// syncCollectionListings makes the collection hold the imported listings in
// Shopify's order. Listings that did not come from Shopify are left alone.
func (im *shopifyImport) syncCollectionListings(collectionID int64, listings []int64) error {
	want := map[int64]bool{}
	for i, listingID := range listings {
		want[listingID] = true
		if err := dbCollectionAddListing(im.db, im.pid, collectionID, listingID, i); err != nil {
			return err
		}
	}
	rows, err := im.db.Query(`SELECT cl.listing_id, l.metadata_json FROM commerce_collection_listings cl
		JOIN commerce_listings l ON l.id=cl.listing_id WHERE cl.collection_id=? AND l.project_id=?`, collectionID, im.pid)
	if err != nil {
		return err
	}
	var stale []int64
	for rows.Next() {
		var listingID int64
		var metaJSON string
		if err := rows.Scan(&listingID, &metaJSON); err != nil {
			rows.Close()
			return err
		}
		var meta map[string]any
		_ = json.Unmarshal([]byte(metaJSON), &meta)
		if !want[listingID] && strArg(meta, "source") == shopifySource {
			stale = append(stale, listingID)
		}
	}
	rows.Close()
	for _, listingID := range stale {
		if err := dbCollectionRemoveListing(im.db, im.pid, collectionID, listingID); err != nil {
			return err
		}
	}
	return nil
}

// ---- Locations and stock ----

func (im *shopifyImport) importStock() error {
	var locations []shopifyLocation
	cursor := ""
	for {
		var page struct {
			Locations struct {
				PageInfo shopifyPageInfo   `json:"pageInfo"`
				Nodes    []shopifyLocation `json:"nodes"`
			} `json:"locations"`
		}
		vars := map[string]any{}
		if cursor != "" {
			vars["cursor"] = cursor
		}
		if err := shopifyGraphQL(im.ctx, im.run, shopifyLocationsQuery, vars, &page); err != nil {
			return err
		}
		for _, l := range page.Locations.Nodes {
			if l.IsActive {
				locations = append(locations, l)
			}
		}
		if !page.Locations.PageInfo.HasNextPage {
			break
		}
		cursor = page.Locations.PageInfo.EndCursor
	}
	if len(locations) == 0 {
		return nil
	}

	if !im.run.Preview() {
		var probe map[string]any
		if err := im.app.PlatformAPI().CallAppResult("inventory", "inventory_locations_list", map[string]any{"_project_id": im.pid}, &probe); err != nil {
			im.run.Skipped("stock", "Stock levels", "the Inventory app is not available, so stock was not imported: "+err.Error())
			return nil
		}
	}
	for _, location := range locations {
		localLocation, err := im.importLocation(location)
		if err != nil {
			return err
		}
		if localLocation == 0 && !im.run.Preview() {
			continue
		}
		if err := im.importLevels(location, localLocation); err != nil {
			return err
		}
	}
	return nil
}

func (im *shopifyImport) importLocation(l shopifyLocation) (int64, error) {
	key := "location:" + l.ID
	hash := sdk.ImportHash(l.Name)
	item, err := im.run.Lookup(key, hash)
	if err != nil {
		return 0, err
	}
	localID, _ := strconv.ParseInt(item.LocalID, 10, 64)
	if im.run.Preview() {
		if item.Changed {
			im.run.WouldWrite(localID != 0)
		} else {
			im.run.Unchanged()
		}
		return localID, nil
	}
	if localID != 0 {
		if !item.Changed {
			im.run.Unchanged()
			return localID, nil
		}
		var ignored map[string]any
		if err := im.app.PlatformAPI().CallAppResult("inventory", "inventory_locations_update", map[string]any{
			"_project_id": im.pid, "id": localID, "patch": map[string]any{"name": l.Name},
		}, &ignored); err != nil {
			im.run.Failed(l.ID, l.Name, err)
			return localID, nil
		}
		return localID, im.record(key, localID, hash)
	}
	code := "shopify-" + shopifyLegacyID(l.ID)
	var resp map[string]any
	err = im.app.PlatformAPI().CallAppResult("inventory", "inventory_locations_create", map[string]any{
		"_project_id": im.pid, "name": l.Name, "code": code, "type": "warehouse",
		"metadata": map[string]any{"source": shopifySource, "shopify_location_id": l.ID},
	}, &resp)
	if err != nil {
		// An earlier run may have created it and stopped before recording it.
		localID, findErr := im.inventoryLocationByCode(code)
		if findErr != nil || localID == 0 {
			im.run.Failed(l.ID, l.Name, err)
			return 0, nil
		}
		return localID, im.record(key, localID, hash)
	}
	localID = intArg(unwrap(resp, "location"), "id")
	if localID == 0 {
		im.run.Failed(l.ID, l.Name, errors.New("Inventory returned no location id"))
		return 0, nil
	}
	return localID, im.record(key, localID, hash)
}

func (im *shopifyImport) inventoryLocationByCode(code string) (int64, error) {
	var resp struct {
		Locations []struct {
			ID   int64  `json:"id"`
			Code string `json:"code"`
		} `json:"locations"`
	}
	if err := im.app.PlatformAPI().CallAppResult("inventory", "inventory_locations_list", map[string]any{"_project_id": im.pid}, &resp); err != nil {
		return 0, err
	}
	for _, l := range resp.Locations {
		if strings.EqualFold(l.Code, code) {
			return l.ID, nil
		}
	}
	return 0, nil
}

func (im *shopifyImport) importLevels(l shopifyLocation, localLocation int64) error {
	cursor := ""
	for {
		var page struct {
			Location *struct {
				InventoryLevels struct {
					PageInfo shopifyPageInfo `json:"pageInfo"`
					Nodes    []shopifyLevel  `json:"nodes"`
				} `json:"inventoryLevels"`
			} `json:"location"`
		}
		vars := map[string]any{"id": l.ID}
		if cursor != "" {
			vars["cursor"] = cursor
		}
		if err := shopifyGraphQL(im.ctx, im.run, shopifyLevelsQuery, vars, &page); err != nil {
			return err
		}
		if page.Location == nil {
			return nil
		}
		levels := page.Location.InventoryLevels
		for _, level := range levels.Nodes {
			if err := im.importLevel(l, localLocation, level); err != nil {
				return err
			}
		}
		if !levels.PageInfo.HasNextPage {
			return nil
		}
		cursor = levels.PageInfo.EndCursor
	}
}

func (im *shopifyImport) importLevel(l shopifyLocation, localLocation int64, level shopifyLevel) error {
	if level.Item.Variant == nil || !level.Item.Tracked {
		return nil
	}
	variantGID := level.Item.Variant.ID
	variantID, err := im.lookupLocal("variant:" + variantGID)
	if err != nil {
		return err
	}
	if variantID == 0 && !im.run.Preview() {
		return nil // the variant was not imported; it is reported on its own
	}
	var available int64
	for _, q := range level.Quantities {
		if q.Name == "available" {
			available = q.Quantity
		}
	}
	key := "stock:" + variantGID + "@" + l.ID
	hash := strconv.FormatInt(available, 10)
	item, err := im.run.Lookup(key, hash)
	if err != nil {
		return err
	}
	if im.run.Preview() {
		if item.Changed {
			im.run.WouldWrite(item.LocalID != "")
		} else {
			im.run.Unchanged()
		}
		return nil
	}
	if !item.Changed {
		im.run.Unchanged()
		return nil
	}
	variant, err := dbVariantGet(im.db, im.pid, variantID)
	if err != nil {
		return err
	}
	if variant == nil {
		return nil
	}
	title := "Stock of " + firstNonEmpty(variant.SKU, variant.Title) + " at " + l.Name
	itemID, err := im.inventoryItemFor(variant)
	if err != nil {
		im.run.Failed(key, title, err)
		return nil
	}
	var levels struct {
		Levels []struct {
			LocationID int64   `json:"location_id"`
			OnHand     float64 `json:"on_hand"`
		} `json:"levels"`
	}
	if err := im.app.PlatformAPI().CallAppResult("inventory", "inventory_levels_get", map[string]any{
		"_project_id": im.pid, "item_id": itemID, "location_id": localLocation,
	}, &levels); err != nil {
		im.run.Failed(key, title, err)
		return nil
	}
	var onHand float64
	for _, lv := range levels.Levels {
		if lv.LocationID == localLocation {
			onHand = lv.OnHand
		}
	}
	if delta := float64(available) - onHand; delta != 0 {
		var ignored map[string]any
		if err := im.app.PlatformAPI().CallAppResult("inventory", "inventory_adjust", map[string]any{
			"_project_id": im.pid, "item_id": itemID, "location_id": localLocation, "quantity_delta": delta,
			"reason": "Shopify import", "actor": "commerce", "reference_app": "commerce",
			"reference_type": "shopify_import", "reference_id": variantGID,
		}, &ignored); err != nil {
			im.run.Failed(key, title, err)
			return nil
		}
	}
	return im.run.Record(nil, key, fmt.Sprintf("%d@%d", itemID, localLocation), hash)
}

// inventoryItemFor returns the variant's Inventory item, creating it the
// first time. A SKU already in Inventory that this import did not create
// is not taken over.
func (im *shopifyImport) inventoryItemFor(variant *Variant) (int64, error) {
	if variant.InventoryItemID != nil && *variant.InventoryItemID != 0 {
		return *variant.InventoryItemID, nil
	}
	shopifyVariantID := strArg(variant.Metadata, "shopify_variant_id")
	key := "inventory_item:" + shopifyVariantID
	itemID, err := im.lookupLocal(key)
	if err != nil {
		return 0, err
	}
	if itemID == 0 {
		listing, err := dbListingGet(im.db, im.pid, variant.ListingID, false)
		if err != nil || listing == nil {
			return 0, firstErr(err, errors.New("listing not found"))
		}
		sku := firstNonEmpty(variant.SKU, "SHOPIFY-"+shopifyLegacyID(shopifyVariantID))
		args := map[string]any{
			"_project_id": im.pid, "sku": sku, "name": listing.Title + " / " + variant.Title, "track_quantity": true,
			"metadata": map[string]any{"source": shopifySource, "shopify_variant_id": shopifyVariantID},
		}
		if listing.CatalogProductID != nil {
			args["catalog_product_id"] = *listing.CatalogProductID
		}
		if variant.CatalogPriceID != nil {
			args["catalog_price_id"] = *variant.CatalogPriceID
		}
		var resp map[string]any
		if err := im.app.PlatformAPI().CallAppResult("inventory", "inventory_items_create", args, &resp); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return 0, fmt.Errorf("SKU %s is already in Inventory and was not created by this import, so its stock was not changed", sku)
			}
			return 0, fmt.Errorf("create Inventory item: %w", err)
		}
		itemID = intArg(unwrap(resp, "item"), "id")
		if itemID == 0 {
			return 0, errors.New("Inventory returned no item id")
		}
		if err := im.record(key, itemID, "1"); err != nil {
			return 0, err
		}
	}
	if _, err := dbVariantUpdate(im.db, im.pid, variant.ID, map[string]any{"inventory_item_id": itemID}); err != nil {
		return 0, err
	}
	return itemID, nil
}

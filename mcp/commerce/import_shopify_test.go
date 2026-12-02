package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// ---- A fake Shopify, answering the connector's graphql tool ----

type fakeShopify struct {
	currency    string
	products    []map[string]any
	collections []map[string]any
	locations   []map[string]any
	// location gid → levels
	levels map[string][]map[string]any
	// Variants beyond the first page, by product gid.
	moreVariants map[string][]map[string]any
	throttleOnce bool
	calls        map[string]int
}

func shopifyTestVariant(id, sku, title, price string, compare any, position int, options ...string) map[string]any {
	selected := []map[string]any{}
	for i := 0; i+1 < len(options); i += 2 {
		selected = append(selected, map[string]any{"name": options[i], "value": options[i+1]})
	}
	return map[string]any{
		"id": "gid://shopify/ProductVariant/" + id, "sku": sku, "title": title, "price": price,
		"compareAtPrice": compare, "position": position, "taxable": true, "selectedOptions": selected,
		"inventoryItem": map[string]any{"id": "gid://shopify/InventoryItem/" + id, "tracked": true, "requiresShipping": true},
	}
}

func shopifyTestProduct(id, handle, title, status string, variants ...map[string]any) map[string]any {
	return map[string]any{
		"id": "gid://shopify/Product/" + id, "handle": handle, "title": title, "descriptionHtml": "<p>" + title + "</p>",
		"vendor": "Acme", "productType": "Apparel", "status": status,
		"featuredMedia": map[string]any{"preview": map[string]any{"image": map[string]any{"url": "https://cdn.shopify.com/" + handle + ".jpg"}}},
		"options":       []map[string]any{{"name": "Size"}},
		"variants":      map[string]any{"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""}, "nodes": variants},
	}
}

func shopifyTestLevel(variantID string, available int) map[string]any {
	return map[string]any{
		"item": map[string]any{"id": "gid://shopify/InventoryItem/" + variantID, "tracked": true,
			"variant": map[string]any{"id": "gid://shopify/ProductVariant/" + variantID}},
		"quantities": []map[string]any{{"name": "available", "quantity": available}},
	}
}

func newFakeShopify() *fakeShopify {
	tee := shopifyTestProduct("1", "tee", "Tee", "ACTIVE",
		shopifyTestVariant("11", "TEE-S", "S", "19.90", nil, 1, "Size", "S"))
	// The second variant arrives on a second page.
	tee["variants"].(map[string]any)["pageInfo"] = map[string]any{"hasNextPage": true, "endCursor": "v1"}
	return &fakeShopify{
		currency: "EUR",
		products: []map[string]any{
			tee,
			shopifyTestProduct("2", "mug", "Mug", "DRAFT", shopifyTestVariant("21", "MUG", "Default Title", "8.5", nil, 1)),
			shopifyTestProduct("3", "old", "Old thing", "ARCHIVED", shopifyTestVariant("31", "OLD", "Default Title", "1.00", nil, 1)),
		},
		moreVariants: map[string][]map[string]any{
			"gid://shopify/Product/1": {shopifyTestVariant("12", "TEE-M", "M", "21.00", "25.00", 2, "Size", "M")},
		},
		collections: []map[string]any{{
			"id": "gid://shopify/Collection/7", "handle": "summer", "title": "Summer", "descriptionHtml": "", "ruleSet": nil,
			"products": map[string]any{"pageInfo": map[string]any{"hasNextPage": false},
				"nodes": []map[string]any{{"id": "gid://shopify/Product/2"}, {"id": "gid://shopify/Product/1"}}},
		}},
		locations: []map[string]any{
			{"id": "gid://shopify/Location/100", "name": "Warehouse", "isActive": true},
			{"id": "gid://shopify/Location/200", "name": "Closed shop", "isActive": false},
		},
		levels: map[string][]map[string]any{
			"gid://shopify/Location/100": {shopifyTestLevel("11", 5), shopifyTestLevel("12", 3), shopifyTestLevel("21", 10)},
		},
		calls: map[string]int{},
	}
}

func (f *fakeShopify) call(_ context.Context, _ *sdk.AppCtx, role, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
	if role != shopifyRole || tool != "graphql" {
		return nil, fmt.Errorf("unexpected %s %s", role, tool)
	}
	query, _ := input["query"].(string)
	vars, _ := input["variables"].(map[string]any)
	name := strings.Fields(strings.TrimPrefix(strings.TrimSpace(query), "query "))[0]
	name = strings.SplitN(name, "(", 2)[0]
	f.calls[name]++
	if f.throttleOnce {
		f.throttleOnce = false
		body, _ := json.Marshal(map[string]any{"error": "upstream_graphql_error", "message": "Throttled",
			"details": []map[string]any{{"message": "Throttled", "extensions": map[string]any{"code": "THROTTLED"}}}})
		return &sdk.ExecuteResult{Success: false, Status: 200, Data: body}, nil
	}
	page := func(nodes any) map[string]any {
		return map[string]any{"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""}, "nodes": nodes}
	}
	var data any
	switch name {
	case "ShopCurrency":
		data = map[string]any{"shop": map[string]any{"currencyCode": f.currency}}
	case "Products":
		data = map[string]any{"products": page(f.products)}
	case "MoreVariants":
		data = map[string]any{"product": map[string]any{"variants": page(f.moreVariants[vars["id"].(string)])}}
	case "Collections":
		data = map[string]any{"collections": page(f.collections)}
	case "Locations":
		data = map[string]any{"locations": page(f.locations)}
	case "Levels":
		data = map[string]any{"location": map[string]any{"inventoryLevels": page(f.levels[vars["id"].(string)])}}
	default:
		return nil, fmt.Errorf("unexpected query %q", name)
	}
	body, _ := json.Marshal(map[string]any{"data": data})
	return &sdk.ExecuteResult{Success: true, Status: 200, Data: body}, nil
}

func (f *fakeShopify) variant(id string) map[string]any {
	for _, p := range f.products {
		for _, v := range p["variants"].(map[string]any)["nodes"].([]map[string]any) {
			if v["id"] == "gid://shopify/ProductVariant/"+id {
				return v
			}
		}
	}
	for _, vs := range f.moreVariants {
		for _, v := range vs {
			if v["id"] == "gid://shopify/ProductVariant/"+id {
				return v
			}
		}
	}
	return nil
}

// ---- Catalog and Inventory with state ----

type fakeApps struct {
	stub          *commercePlatformStub
	nextID        int64
	prices        map[int64]map[string]any
	locations     []map[string]any
	itemSKUs      map[string]int64
	onHand        map[string]float64 // "item@location"
	inventoryDown bool
}

func newFakeApps() *fakeApps {
	f := &fakeApps{stub: newCommercePlatformStub(), nextID: 1000, prices: map[int64]map[string]any{},
		itemSKUs: map[string]int64{}, onHand: map[string]float64{}}
	id := func() int64 { f.nextID++; return f.nextID }
	r := f.stub.responses
	r["catalog:catalog_products_create"] = platformResponseFunc(func(map[string]any) (any, error) {
		return map[string]any{"product": map[string]any{"id": id()}}, nil
	})
	r["catalog:catalog_products_update"] = map[string]any{"product": map[string]any{}}
	r["catalog:catalog_prices_create"] = platformResponseFunc(func(in map[string]any) (any, error) {
		price := map[string]any{"id": id(), "product_id": in["product_id"], "unit_amount_cents": in["unit_amount_cents"],
			"currency": in["currency"], "active": true}
		f.prices[price["id"].(int64)] = price
		return map[string]any{"price": price}, nil
	})
	r["catalog:catalog_prices_get"] = platformResponseFunc(func(in map[string]any) (any, error) {
		price, ok := f.prices[intArg(in, "id")]
		if !ok {
			return nil, errors.New("price not found")
		}
		return map[string]any{"price": price}, nil
	})
	r["catalog:catalog_prices_archive"] = platformResponseFunc(func(in map[string]any) (any, error) {
		f.prices[intArg(in, "id")]["active"] = false
		return map[string]any{"ok": true}, nil
	})
	r["inventory:inventory_locations_list"] = platformResponseFunc(func(map[string]any) (any, error) {
		if f.inventoryDown {
			return nil, errors.New("app inventory is not installed")
		}
		return map[string]any{"locations": f.locations}, nil
	})
	r["inventory:inventory_locations_create"] = platformResponseFunc(func(in map[string]any) (any, error) {
		loc := map[string]any{"id": id(), "code": in["code"], "name": in["name"]}
		f.locations = append(f.locations, loc)
		return map[string]any{"location": loc}, nil
	})
	r["inventory:inventory_items_create"] = platformResponseFunc(func(in map[string]any) (any, error) {
		sku := strArg(in, "sku")
		if _, taken := f.itemSKUs[sku]; taken {
			return nil, errors.New("UNIQUE constraint failed: inventory_items.sku")
		}
		f.itemSKUs[sku] = id()
		return map[string]any{"item": map[string]any{"id": f.itemSKUs[sku], "sku": sku}}, nil
	})
	r["inventory:inventory_levels_get"] = platformResponseFunc(func(in map[string]any) (any, error) {
		key := fmt.Sprintf("%d@%d", intArg(in, "item_id"), intArg(in, "location_id"))
		onHand, ok := f.onHand[key]
		if !ok {
			return map[string]any{"levels": []any{}}, nil
		}
		return map[string]any{"levels": []map[string]any{{"location_id": intArg(in, "location_id"), "on_hand": onHand}}}, nil
	})
	r["inventory:inventory_adjust"] = platformResponseFunc(func(in map[string]any) (any, error) {
		key := fmt.Sprintf("%d@%d", intArg(in, "item_id"), intArg(in, "location_id"))
		f.onHand[key] += floatArg(in, "quantity_delta", 0)
		return map[string]any{"ok": true}, nil
	})
	return f
}

func (f *fakeApps) writes() []string {
	var out []string
	for _, c := range f.stub.calls {
		if strings.Contains(c.Tool, "_create") || strings.Contains(c.Tool, "_update") || strings.Contains(c.Tool, "_archive") || c.Tool == "inventory_adjust" {
			out = append(out, c.App+":"+c.Tool)
		}
	}
	return out
}

// ---- Harness ----

type shopifyFixture struct {
	t       *testing.T
	ctx     *sdk.AppCtx
	pid     string
	shopify *fakeShopify
	apps    *fakeApps
	store   *Store
}

func newShopifyFixture(t *testing.T, pid string) *shopifyFixture {
	t.Helper()
	apps := newFakeApps()
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(pid), tk.WithPlatform(apps.stub),
		tk.WithConfig(map[string]string{shopifyStoreConfigKey: "main"}))
	if _, err := dbStoreCreate(ctx.AppDB(), pid, map[string]any{"slug": "main", "name": "Main", "default_currency": "usd"}); err != nil {
		t.Fatalf("create store: %v", err)
	}
	if _, err := dbStoreCreate(ctx.AppDB(), pid, map[string]any{"slug": "other", "name": "Other"}); err != nil {
		t.Fatalf("create store: %v", err)
	}
	store, err := dbStoreGetBySlug(ctx.AppDB(), pid, "main")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	f := &shopifyFixture{t: t, ctx: ctx.WithProject(pid), pid: pid, shopify: newFakeShopify(), apps: apps, store: store}
	commerceImports.SetCaller(f.shopify.call)
	previousSleep := shopifySleep
	shopifySleep = func(context.Context, time.Duration) error { return nil }
	t.Cleanup(func() {
		commerceImports.SetCaller(nil)
		shopifySleep = previousSleep
	})
	return f
}

func (f *shopifyFixture) run(preview bool) sdk.ImportStatus {
	f.t.Helper()
	f.apps.stub.calls = nil
	started, err := commerceImports.Start(f.ctx, shopifySource, preview)
	if err != nil {
		f.t.Fatalf("start: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		status, err := commerceImports.Status(f.ctx, started.ID)
		if err != nil {
			f.t.Fatalf("status: %v", err)
		}
		if status.Status != sdk.ImportRunning {
			if status.Status != sdk.ImportSucceeded {
				f.t.Fatalf("run %s: %s", status.Status, status.Error)
			}
			return status
		}
		if time.Now().After(deadline) {
			f.t.Fatal("import did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *shopifyFixture) listingByHandle(handle string) *Listing {
	f.t.Helper()
	var id int64
	if err := f.ctx.AppDB().QueryRow(`SELECT id FROM commerce_listings WHERE project_id=? AND store_id=? AND handle=?`, f.pid, f.store.ID, handle).Scan(&id); err != nil {
		f.t.Fatalf("listing %s: %v", handle, err)
	}
	listing, err := dbListingGet(f.ctx.AppDB(), f.pid, id, true)
	if err != nil || listing == nil {
		f.t.Fatalf("listing %s: %v", handle, err)
	}
	return listing
}

func (f *shopifyFixture) count(table string) int {
	f.t.Helper()
	var n int
	if err := f.ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM ` + table + ` WHERE project_id=?`, f.pid).Scan(&n); err != nil {
		f.t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func variantBySKU(t *testing.T, listing *Listing, sku string) *Variant {
	t.Helper()
	for _, v := range listing.Variants {
		if v.SKU == sku {
			return v
		}
	}
	t.Fatalf("listing %s has no variant %s", listing.Handle, sku)
	return nil
}

// ---- Tests ----

func TestShopifyImportFirstRunCreatesDraftCatalogue(t *testing.T) {
	f := newShopifyFixture(t, "shopify-first")
	status := f.run(false)

	if status.Failed != 0 {
		t.Fatalf("failed items: %+v", status.FailedItems)
	}
	tee := f.listingByHandle("tee")
	if tee.Status != "draft" || tee.StoreID != f.store.ID || tee.CatalogProductID == nil {
		t.Fatalf("tee listing = %+v", tee)
	}
	if got := strArg(tee.Metadata, "image_url"); got != "https://cdn.shopify.com/tee.jpg" {
		t.Fatalf("image url = %q", got)
	}
	if len(tee.Variants) != 2 {
		t.Fatalf("tee has %d variants, want 2 (second page included)", len(tee.Variants))
	}
	small, medium := variantBySKU(t, tee, "TEE-S"), variantBySKU(t, tee, "TEE-M")
	if small.PriceCents != 1990 || small.Currency != "EUR" || small.Option1 != "S" || small.CatalogPriceID == nil {
		t.Fatalf("small = %+v", small)
	}
	if medium.PriceCents != 2100 || medium.CompareAtPriceCents != 2500 {
		t.Fatalf("medium = %+v", medium)
	}
	price := f.apps.prices[*small.CatalogPriceID]
	if intArg(price, "unit_amount_cents") != 1990 || strArg(price, "currency") != "EUR" {
		t.Fatalf("catalog price = %+v", price)
	}
	mug := f.listingByHandle("mug")
	if mug.Status != "draft" || variantBySKU(t, mug, "MUG").PriceCents != 850 {
		t.Fatalf("mug = %+v", mug)
	}
	if len(status.SkippedItems) != 1 || status.SkippedItems[0].Reason != "archived in Shopify" {
		t.Fatalf("skipped = %+v", status.SkippedItems)
	}

	var collection *Collection
	collections, err := dbCollectionsList(f.ctx.AppDB(), f.pid, map[string]any{"store_id": f.store.ID})
	if err != nil || len(collections) != 1 {
		t.Fatalf("collections = %v, %v", collections, err)
	}
	collection, err = dbCollectionGetWithProducts(f.ctx.AppDB(), f.pid, collections[0].ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if collection.Status != "draft" || len(collection.Products) != 2 || collection.Products[0].Handle != "mug" {
		t.Fatalf("collection = %+v", collection)
	}

	if len(f.apps.locations) != 1 || f.apps.locations[0]["code"] != "shopify-100" {
		t.Fatalf("inventory locations = %+v", f.apps.locations)
	}
	small = variantBySKU(t, f.listingByHandle("tee"), "TEE-S")
	if small.InventoryItemID == nil {
		t.Fatal("variant not linked to an Inventory item")
	}
	location := f.apps.locations[0]["id"].(int64)
	if got := f.apps.onHand[fmt.Sprintf("%d@%d", *small.InventoryItemID, location)]; got != 5 {
		t.Fatalf("TEE-S on hand = %v, want 5", got)
	}
	if hasPlatformCall(f.apps.stub.calls, "commerce", "commerce_products_publish") {
		t.Fatal("import published a listing")
	}
}

func TestShopifyImportSecondRunChangesNothing(t *testing.T) {
	f := newShopifyFixture(t, "shopify-second")
	f.run(false)
	listings := f.count("commerce_listings")

	status := f.run(false)
	if status.Created != 0 || status.Updated != 0 || status.Failed != 0 {
		t.Fatalf("second run = %+v", status)
	}
	if writes := f.apps.writes(); len(writes) != 0 {
		t.Fatalf("second run wrote to other apps: %v", writes)
	}
	if got := f.count("commerce_listings"); got != listings {
		t.Fatalf("listings %d → %d", listings, got)
	}
}

func TestShopifyImportUpdatesPriceAndStockInPlace(t *testing.T) {
	f := newShopifyFixture(t, "shopify-change")
	f.run(false)
	before := variantBySKU(t, f.listingByHandle("tee"), "TEE-S")
	oldPrice := *before.CatalogPriceID

	f.shopify.variant("11")["price"] = "17.50"
	f.shopify.levels["gid://shopify/Location/100"][0] = shopifyTestLevel("11", 2)
	status := f.run(false)
	if status.Failed != 0 {
		t.Fatalf("failed: %+v", status.FailedItems)
	}

	after := variantBySKU(t, f.listingByHandle("tee"), "TEE-S")
	if after.ID != before.ID || after.PriceCents != 1750 || after.CatalogPriceID == nil || *after.CatalogPriceID == oldPrice {
		t.Fatalf("variant after price change = %+v", after)
	}
	if f.apps.prices[oldPrice]["active"] != false {
		t.Fatal("old Catalog price was not archived")
	}
	if intArg(f.apps.prices[*after.CatalogPriceID], "unit_amount_cents") != 1750 {
		t.Fatal("new Catalog price has the wrong amount")
	}
	adjust := findPlatformCall(f.apps.stub.calls, "inventory", "inventory_adjust")
	if floatArg(adjust.Input, "quantity_delta", 0) != -3 {
		t.Fatalf("stock adjustment = %+v, want -3", adjust.Input)
	}
	if countPlatformCalls(f.apps.stub.calls, "inventory", "inventory_adjust") != 1 {
		t.Fatal("expected exactly one stock adjustment")
	}
	if got := f.count("commerce_variants"); got != 3 {
		t.Fatalf("variants = %d, want 3", got)
	}
}

func TestShopifyImportRepairsHalfWrittenProduct(t *testing.T) {
	f := newShopifyFixture(t, "shopify-repair")
	if _, err := f.ctx.AppDB().Exec(`CREATE TRIGGER fail_listing BEFORE INSERT ON commerce_listings
		WHEN NEW.handle='tee' BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	status := f.run(false)
	if status.Failed != 1 || !strings.Contains(status.FailedItems[0].Reason, "disk full") {
		t.Fatalf("first run = %+v", status)
	}
	if got := countPlatformCalls(f.apps.stub.calls, "catalog", "catalog_products_create"); got != 2 {
		t.Fatalf("catalog products created = %d, want 2 (tee and mug)", got)
	}
	if _, err := f.ctx.AppDB().Exec(`DROP TRIGGER fail_listing`); err != nil {
		t.Fatal(err)
	}

	status = f.run(false)
	if status.Failed != 0 {
		t.Fatalf("repair run failed: %+v", status.FailedItems)
	}
	if hasPlatformCall(f.apps.stub.calls, "catalog", "catalog_products_create") {
		t.Fatal("repair created a second Catalog product")
	}
	tee := f.listingByHandle("tee")
	if len(tee.Variants) != 2 {
		t.Fatalf("repaired tee has %d variants", len(tee.Variants))
	}
	collections, _ := dbCollectionsList(f.ctx.AppDB(), f.pid, map[string]any{"store_id": f.store.ID})
	collection, _ := dbCollectionGetWithProducts(f.ctx.AppDB(), f.pid, collections[0].ID, "")
	if len(collection.Products) != 2 {
		t.Fatalf("collection holds %d products after repair, want 2", len(collection.Products))
	}
}

func TestShopifyImportPreviewWritesNothing(t *testing.T) {
	f := newShopifyFixture(t, "shopify-preview")
	status := f.run(true)
	if !status.Preview || status.Created == 0 {
		t.Fatalf("preview = %+v", status)
	}
	if len(f.apps.stub.calls) != 0 {
		t.Fatalf("preview called other apps: %+v", f.apps.stub.calls)
	}
	for _, table := range []string{"commerce_listings", "commerce_variants", "commerce_collections"} {
		if got := f.count(table); got != 0 {
			t.Fatalf("preview wrote %d rows to %s", got, table)
		}
	}
	// A real run afterwards still imports everything.
	if real := f.run(false); real.Created == 0 {
		t.Fatalf("run after preview = %+v", real)
	}
}

func TestShopifyImportNeverPublishesAndKeepsMerchantStatus(t *testing.T) {
	f := newShopifyFixture(t, "shopify-status")
	f.run(false)
	var active int
	_ = f.ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM commerce_listings WHERE project_id=? AND status<>'draft'`, f.pid).Scan(&active)
	if active != 0 {
		t.Fatalf("%d imported listings are not drafts", active)
	}
	tee := f.listingByHandle("tee")
	if _, err := dbListingStatus(f.ctx.AppDB(), f.pid, tee.ID, "active"); err != nil {
		t.Fatal(err)
	}
	f.shopify.products[0]["title"] = "Tee (new)"
	f.run(false)
	tee = f.listingByHandle("tee")
	if tee.Status != "active" || tee.Title != "Tee (new)" {
		t.Fatalf("published listing after re-import = %+v", tee)
	}
}

func TestShopifyImportSkipsStockWithoutInventory(t *testing.T) {
	f := newShopifyFixture(t, "shopify-no-inventory")
	f.apps.inventoryDown = true
	status := f.run(false)
	if status.Failed != 0 {
		t.Fatalf("failed: %+v", status.FailedItems)
	}
	found := false
	for _, s := range status.SkippedItems {
		found = found || (s.ExternalID == "stock" && strings.Contains(s.Reason, "Inventory app is not available"))
	}
	if !found {
		t.Fatalf("stock not reported as skipped: %+v", status.SkippedItems)
	}
	if f.count("commerce_listings") != 2 {
		t.Fatal("products were not imported")
	}
}

func TestShopifyImportSuffixesTakenHandle(t *testing.T) {
	f := newShopifyFixture(t, "shopify-handles")
	existing, err := dbListingCreate(f.ctx.AppDB(), f.pid, map[string]any{"store_id": f.store.ID, "handle": "tee", "title": "Our own tee"})
	if err != nil {
		t.Fatal(err)
	}
	f.run(false)
	kept, _ := dbListingGet(f.ctx.AppDB(), f.pid, existing.ID, false)
	if kept.Title != "Our own tee" {
		t.Fatal("import overwrote a listing it did not create")
	}
	imported := f.listingByHandle("tee-shopify")
	if strArg(imported.Metadata, "handle_note") == "" {
		t.Fatalf("imported listing = %+v", imported)
	}
}

func TestShopifyImportRetriesThrottledQueries(t *testing.T) {
	f := newShopifyFixture(t, "shopify-throttle")
	f.shopify.throttleOnce = true
	f.run(false)
	if f.shopify.calls["ShopCurrency"] != 2 {
		t.Fatalf("ShopCurrency calls = %d, want a retry", f.shopify.calls["ShopCurrency"])
	}
}

func TestShopifyImportNeedsAStoreChoiceWithSeveralStores(t *testing.T) {
	f := newShopifyFixture(t, "shopify-no-store")
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID(f.pid), tk.WithPlatform(f.apps.stub))
	for _, slug := range []string{"a", "b"} {
		if _, err := dbStoreCreate(ctx.AppDB(), f.pid, map[string]any{"slug": slug, "name": slug}); err != nil {
			t.Fatal(err)
		}
	}
	started, err := commerceImports.Start(ctx.WithProject(f.pid), shopifySource, false)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		status, _ := commerceImports.Status(ctx.WithProject(f.pid), started.ID)
		if status.Status == sdk.ImportFailed {
			if !strings.Contains(status.Error, shopifyStoreConfigKey) {
				t.Fatalf("error = %q", status.Error)
			}
			return
		}
		if status.Status == sdk.ImportSucceeded || time.Now().After(deadline) {
			t.Fatalf("status = %+v", status)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestShopifyMinorUnitsAreExact(t *testing.T) {
	cases := []struct {
		amount, currency string
		want             int64
		fails            bool
	}{
		{"19.90", "EUR", 1990, false},
		{"8.5", "USD", 850, false},
		{"21", "GBP", 2100, false},
		{"1500.0", "JPY", 1500, false},
		{"1500.5", "JPY", 0, true},
		{"1.234", "KWD", 1234, false},
		{"0.10", "BHD", 100, false},
		{"0.00", "EUR", 0, false},
		{"0.105", "EUR", 0, true},
		{"-1.00", "EUR", 0, true},
		{"1e3", "EUR", 0, true},
		{"99999999.99", "EUR", 9999999999, false},
	}
	for _, c := range cases {
		got, err := shopifyMinorUnits(c.amount, c.currency)
		if c.fails != (err != nil) || got != c.want {
			t.Errorf("shopifyMinorUnits(%q, %s) = %d, %v", c.amount, c.currency, got, err)
		}
	}
}

func TestManifestDeclaresShopifyImport(t *testing.T) {
	raw, err := os.ReadFile("apteva.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m, err := sdk.ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := sdk.ValidateManifest(m); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if len(m.Provides.Imports) != 1 || m.Provides.Imports[0].Source != shopifySource || m.Provides.Imports[0].Role != shopifyRole {
		t.Fatalf("imports = %+v", m.Provides.Imports)
	}
	if m.Version != "0.12.0" || m.Runtime.Source.Ref != "commerce/v0.12.0" {
		t.Fatalf("version %s with ref %s", m.Version, m.Runtime.Source.Ref)
	}
}

package main

import (
	"errors"
	sdk "github.com/apteva/app-sdk"
	"strings"
)

func (a *App) inventoryTools() []sdk.Tool {
	var tools []sdk.Tool
	for _, spec := range []struct {
		name                string
		read                bool
		description, fields string
	}{
		{"destinations_list", true, "List publishing accounts, brand mappings, sync health and coverage.", "destination_id archived"},
		{"destinations_create", false, "Create an external destination with stable account_ref and brand_id.", "!name !platform !account_ref !brand_id brand_ids kind external_id handle url"},
		{"destinations_update", false, "Edit destination settings, map additional brands, archive or pause automatic import.", "!destination_id !expected_revision name brand_id brand_ids kind handle url archived enabled interval_minutes full_minutes"},
		{"integrations_discover", true, "Discover bound Social installations, profiles and active or disconnected accounts.", ""},
		{"integrations_map", false, "Map a Social account to a brand. Supply current expected_revision for a prior mapping. Only set storage_install_id to confirm shared Storage scope.", "!install_id !account_id !brand_id expected_revision enabled interval_minutes full_minutes storage_install_id"},
		{"integrations_sync", false, "Queue a read-only Social scan. Modes full, recent, historical or preview. Optional RFC3339 from/to and drafts.", "!destination_id mode from to drafts"},
		{"sync_start", false, "Start external full, historical, recent, refresh or preview import. Pass expected target count for exhaustive inventory.", "!destination_id mode expected from to"},
		{"posts_bulk_upsert", false, "Apply up to 200 rows per batch. Supply external_post_id or stable source_key per row. Retry identical payloads with the same key.", "!sync_run_id !destination_id !idempotency_key !publications checkpoint"},
		{"sync_list", true, "Read sync progress, coverage, errors and checkpoints.", "destination_id id limit cursor"},
		{"sync_checkpoint", false, "Save an opaque external pagination checkpoint.", "!sync_run_id !checkpoint"},
		{"sync_complete", false, "Complete an external run. Only declare coverage.complete and scope all for an exhaustive full inventory.", "!sync_run_id coverage"},
		{"sync_fail", false, "Close failed external import without deleting evidence.", "!sync_run_id message"},
		{"sync_cancel", false, "Stop an active import while retaining committed records.", "!sync_run_id"},
		{"posts_link_assets", false, "Replace ordered confirmed asset IDs after review. Empty list unlinks unverified records.", "!post_id !asset_ids !expected_revision"},
		{"distribution_matrix", true, "View per-asset destination evidence and gaps. Unknown coverage never counts as unpublished.", "brand_id query destination_ids published_on unpublished_on require_complete_coverage cursor limit"},
		{"distribution_summary", true, "Aggregate by brand, destination, platform, audience or status.", "group_by brand_id destination_id from to source association stage purchase"},
		{"reconciliation_list", true, "List unresolved import, identity and media issues.", "destination_id kind cursor limit"},
		{"reconciliation_resolve", false, "Record resolution with revision guard.", "!destination_id post_id !kind !expected_revision note"},
		{"reconciliation_dismiss", false, "Dismiss an issue without confirming publication absence.", "!destination_id post_id !kind !expected_revision note"},
	} {
		props := M{}
		var mandatory []string
		for _, field := range strings.Fields(spec.fields) {
			key := strings.TrimPrefix(field, "!")
			if key != field {
				mandatory = append(mandatory, key)
			}
			schema := M{"type": "string"}
			switch key {
			case "install_id", "account_id", "storage_install_id", "expected_revision", "interval_minutes", "full_minutes", "expected", "limit":
				schema["type"] = "integer"
			case "enabled", "drafts", "require_complete_coverage":
				schema["type"] = "boolean"
			case "archived":
				if !spec.read {
					schema["type"] = "boolean"
				}
			case "coverage":
				schema["type"] = "object"
				schema["properties"] = M{"complete": M{"type": "boolean"}, "scope": text("all only for an exhaustive destination inventory")}
			case "destination_ids", "brand_ids", "asset_ids", "published_on", "unpublished_on":
				schema = M{"type": "array", "items": M{"type": "string"}}
			case "publications":
				fields := M{}
				for _, k := range strings.Fields("external_post_id source_key brand_id external_url title body status content_type modified_at observed_at published_at scheduled_at subdestination_id failure_details") {
					fields[k] = M{"type": "string"}
				}
				fields["assets"] = M{"type": "array", "maxItems": 100, "items": M{"type": "object", "properties": M{
					"asset_id": text("Exact Catalog ID"), "role": text("main, preview, thumbnail or attachment"), "storage_installation_id": integer("Source Storage installation"), "storage_file_id": M{"type": []string{"integer", "string"}}, "provider_media_id": text("Stable media ID on this destination"), "sha256": text("Exact SHA-256 digest")}}}
				fields["offers"] = M{"type": "array", "items": M{"type": "object", "properties": M{"offer_type": text("For example individual_purchase"), "currency": text("Three-letter ISO currency"), "status": choice("Availability", "active", "inactive", "expired"), "price_minor": integer("Nonnegative minor units")}}}
				fields["audience"] = M{"type": "object", "properties": M{"visibility": text("public, private, restricted, unknown or access policy"), "groups": M{"type": "array", "items": M{"type": "string"}}, "group_scope": text("all_eligible, selected or unknown"), "access_policy": text("Access policy")}}
				fields["metadata"] = M{"type": "object"}
				fields["expected_revision"] = M{"type": "integer"}
				schema = M{"type": "array", "maxItems": 200, "items": M{"type": "object", "properties": fields}}
			}
			props[key] = schema
		}
		tool := sdk.Tool{Name: "content_catalog_" + spec.name, Description: spec.description, InputSchema: args(props, mandatory...), Handler: func(ctx *sdk.AppCtx, input M) (any, error) {
			pid, e := project(ctx)
			if e != nil {
				return nil, e
			}
			if e = required(input, mandatory...); e != nil {
				return nil, e
			}
			db := ctx.AppDB()
			did, rid := str(input, "destination_id"), str(input, "sync_run_id")
			switch spec.name {
			case "destinations_list":
				return destinationList(db, pid, input)
			case "destinations_create", "destinations_update":
				if spec.name == "destinations_create" {
					delete(input, "destination_id")
				}
				delete(input, "storage_install_id")
				return saveDestination(ctx, pid, input, nil)
			case "integrations_discover":
				return discover(ctx)
			case "integrations_map":
				delete(input, "destination_id")
				return connectSocial(ctx, pid, input)
			case "integrations_sync":
				return beginRun(db, pid, did, "social", input)
			case "sync_start":
				return beginRun(db, pid, did, "external", input)
			case "sync_list":
				return syncHistory(db, pid, input)
			case "posts_bulk_upsert":
				return batch(db, pid, input, "")
			case "posts_link_assets":
				return linkAssets(ctx, pid, input)
			case "sync_complete", "sync_fail", "sync_cancel", "sync_checkpoint":
				return endRun(db, pid, rid, map[string]string{"sync_complete": "completed", "sync_fail": "failed", "sync_cancel": "cancelled", "sync_checkpoint": "checkpoint"}[spec.name], input, "")
			case "distribution_matrix":
				return distribution(db, pid, input)
			case "distribution_summary":
				return summary(db, pid, input)
			case "reconciliation_list", "reconciliation_resolve", "reconciliation_dismiss":
				return review(ctx, pid, spec.name, input)
			}
			return nil, errors.New("unsupported operation")
		}}
		if spec.read {
			tool.Annotations = M{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true}
		}
		tools = append(tools, tool)
	}
	return tools
}

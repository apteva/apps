package main

// Every argument a tool handler reads must be declared as a schema property.
// Some models fill only declared properties and leave out arguments named
// only in the description, so an undeclared required argument arrives empty.
// additionalProperties stays true so older callers keep working unchanged.

func text(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func integer(description string) map[string]any {
	return map[string]any{"type": "integer", "description": description}
}

func choice(description string, values ...string) map[string]any {
	return map[string]any{"type": "string", "enum": values, "description": description}
}

// args builds an object schema with declared properties and required keys.
func args(properties map[string]any, required ...string) map[string]any {
	s := schema(required...)
	s["properties"] = properties
	return s
}

func brandHostFields(p map[string]any) map[string]any {
	p["host_provider"] = text("Optional video host provider, such as bunny.")
	p["host_connection_id"] = integer("Optional hosting connection ID.")
	p["host_library_id"] = text("Optional hosting library ID.")
	p["host_collection_id"] = text("Optional hosting collection ID.")
	return p
}

func brandCreateSchema() map[string]any {
	return args(brandHostFields(map[string]any{
		"slug":         text("Stable lowercase brand slug, such as satin-step."),
		"name":         text("Brand display name."),
		"storage_root": text("Brand's Storage root folder, such as /satin-step/."),
	}), "slug", "name", "storage_root")
}

func brandUpdateSchema() map[string]any {
	return args(brandHostFields(map[string]any{
		"id":           text("Catalog brand ID."),
		"name":         text("New brand display name."),
		"storage_root": text("New Storage root folder."),
	}), "id")
}

func sessionCreateSchema() map[string]any {
	return args(map[string]any{
		"brand_id":           text("Catalog brand ID the session belongs to."),
		"title":              text("Session title."),
		"session_date":       text("Recording date YYYY-MM-DD; empty means unknown."),
		"notes":              text("Optional session notes."),
		"host_collection_id": text("Optional hosting collection override."),
	}, "brand_id", "title")
}

func sessionUpdateSchema() map[string]any {
	return args(map[string]any{
		"id":                 text("Catalog session ID."),
		"title":              text("New session title."),
		"session_date":       text("Recording date YYYY-MM-DD; empty means unknown."),
		"notes":              text("New session notes."),
		"host_collection_id": text("Hosting collection override; empty clears it."),
	}, "id")
}

func sessionLinkGigSchema() map[string]any {
	return args(map[string]any{
		"session_id": text("Catalog session ID."),
		"gig_id":     integer("Existing Gig ID."),
		"role":       text("Optional role of the Gig for this session."),
	}, "session_id", "gig_id")
}

func assetAttachSchema() map[string]any {
	return args(map[string]any{
		"session_id":      text("Catalog session ID."),
		"storage_file_id": text("Existing Storage file ID."),
		"kind":            text("Optional asset kind, such as video, image or audio; inferred when omitted."),
	}, "session_id", "storage_file_id")
}

func assetAttachUploadedSchema() map[string]any {
	return args(map[string]any{
		"session_id":      text("Catalog session ID."),
		"storage_file_id": text("Storage file ID uploaded into the session's exact folder."),
		"kind":            text("Optional asset kind, such as video, image or audio; inferred when omitted."),
	}, "session_id", "storage_file_id")
}

func sessionIDSchema() map[string]any {
	return args(map[string]any{"session_id": text("Catalog session ID.")}, "session_id")
}

func idSchema(description string) map[string]any {
	return args(map[string]any{"id": text(description)}, "id")
}

func assetReviewSchema() map[string]any {
	return args(map[string]any{
		"asset_id":      text("Catalog asset ID."),
		"review_status": choice("Editorial review status.", "pending", "approved", "rejected"),
	}, "asset_id", "review_status")
}

func hostingCancelSchema() map[string]any {
	return args(map[string]any{"intent_id": text("Hosting intent ID.")}, "intent_id")
}

func hostingLinkExistingSchema() map[string]any {
	return args(map[string]any{
		"asset_id":      text("Catalog video asset ID."),
		"remote_id":     text("Existing Bunny video GUID."),
		"connection_id": integer("Bunny connection ID."),
	}, "asset_id", "remote_id", "connection_id")
}

func lifecycleHistorySchema() map[string]any {
	return args(map[string]any{
		"entity_type": choice("Entity type.", "asset", "session"),
		"id":          text("Catalog asset or session ID."),
	}, "entity_type", "id")
}

func noArgsSchema() map[string]any {
	return args(map[string]any{})
}

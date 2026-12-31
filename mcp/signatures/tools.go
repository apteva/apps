package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func (a *App) MCPTools() []sdk.Tool {
	recipientItem := schemaObject(map[string]any{
		"name":          sString(),
		"email":         sString(),
		"role":          map[string]any{"type": "string", "enum": []string{"signer", "approver"}},
		"signing_order": sInteger(),
	}, "name")
	fieldItem := schemaObject(map[string]any{
		"recipient_id": sInteger(),
		"field_type":   map[string]any{"type": "string", "enum": []string{"signature", "initials", "date_signed", "text", "checkbox"}},
		"page":         sInteger(),
		"x":            sNumber(),
		"y":            sNumber(),
		"width":        sNumber(),
		"height":       sNumber(),
		"label":        sString(),
		"required":     sBool(),
	}, "recipient_id", "field_type", "page", "x", "y", "width", "height")
	return []sdk.Tool{
		{Name: "signatures_envelopes_create", Description: "Create a draft envelope. Either from a PDF already in Storage (source_file_id; optional layout slug places a saved layout's recipients and fields, with recipients[i] naming layout role i), or from a Docs template (template slug + data): Signatures renders it through the Docs app and places every field from the template's data-sign-field markers, with recipients[i] as signer number i+1. Either way the envelope is linked to a readable Docs document when Docs is installed.", InputSchema: schemaObject(map[string]any{
			"source_file_id": sInteger(), "title": sString(), "sender_name": sString(), "message": sString(), "expires_at": sString(), "append_certificate": sBool(), "separate_certificate": sBool(),
			"layout": sString(), "template": sString(), "data": map[string]any{"type": "object"},
			"output_folder": sString(), "output_name": sString(),
			"recipients": map[string]any{"type": "array", "items": schemaObject(map[string]any{"name": sString(), "email": sString(), "signing_order": sInteger(), "role": map[string]any{"type": "string", "enum": []string{"signer", "approver"}}})},
		}), Handler: a.toolEnvelopeCreate},
		{Name: "signatures_envelopes_update", Description: "Update a draft envelope.", InputSchema: schemaObject(map[string]any{
			"envelope_id": sInteger(), "title": sString(), "sender_name": sString(), "message": sString(), "expires_at": sString(), "append_certificate": sBool(), "separate_certificate": sBool(),
		}, "envelope_id"), Handler: a.toolEnvelopeUpdate},
		{Name: "signatures_envelopes_read", Description: "Read what an envelope's document says: its text, page by page. Use this to answer questions about an agreement's terms (dates, amounts, parties, clauses); never open the PDF in a browser. Args: envelope_id, page? (one page), copy? (original, default, or signed).", InputSchema: schemaObject(map[string]any{
			"envelope_id": sInteger(), "page": sInteger(), "copy": map[string]any{"type": "string", "enum": []string{"original", "signed"}},
		}, "envelope_id"), Handler: a.toolEnvelopeRead},
		{Name: "signatures_envelopes_link_document", Description: "Link an envelope to its readable Docs document. Without document_id the source PDF is registered with Docs (docs_import_pdf); with document_id that document must be for the exact same PDF bytes. Works on any envelope status. Args: envelope_id, document_id?.", InputSchema: schemaObject(map[string]any{
			"envelope_id": sInteger(), "document_id": sInteger(),
		}, "envelope_id"), Handler: a.toolEnvelopeLinkDocument},
		{Name: "signatures_envelopes_get", Description: "Get an envelope's details: status, recipients, fields and its docs_document_id. This does not include the document's text; use signatures_envelopes_read for that.", InputSchema: schemaObject(map[string]any{"envelope_id": sInteger()}, "envelope_id"), Handler: a.toolEnvelopeGet},
		{Name: "signatures_envelopes_list", Description: "List envelopes, optionally by docs_document_id for linked completion and audit files.", InputSchema: schemaObject(map[string]any{"docs_document_id": sInteger(), "status": sString(), "limit": sInteger()}), Handler: a.toolEnvelopeList},
		{Name: "signatures_recipients_set", Description: "Replace a draft envelope's recipients. Recipients sharing a signing_order sign at the same time; distinct orders run in sequence.", InputSchema: schemaObject(map[string]any{
			"envelope_id": sInteger(), "recipients": map[string]any{"type": "array", "items": recipientItem},
		}, "envelope_id", "recipients"), Handler: a.toolRecipientsSet},
		{Name: "signatures_fields_set", Description: "Replace a draft envelope's fields.", InputSchema: schemaObject(map[string]any{
			"envelope_id": sInteger(), "fields": map[string]any{"type": "array", "items": fieldItem},
		}, "envelope_id", "fields"), Handler: a.toolFieldsSet},
		{Name: "signatures_envelopes_validate", Description: "Validate that an envelope is ready to send.", InputSchema: schemaObject(map[string]any{
			"envelope_id": sInteger(), "delivery_mode": map[string]any{"type": "string", "enum": []string{"manual", "messaging"}},
		}, "envelope_id"), Handler: a.toolEnvelopeValidate},
		{Name: "signatures_envelopes_send", Description: "Freeze and activate a draft envelope.", InputSchema: schemaObject(map[string]any{
			"envelope_id": sInteger(), "delivery_mode": map[string]any{"type": "string", "enum": []string{"manual", "messaging"}}, "idempotency_key": sString(),
		}, "envelope_id", "delivery_mode"), Handler: a.toolEnvelopeSend},
		{Name: "signatures_recipient_link_create", Description: "Generate or rotate an active recipient's signing link (every recipient in the current signing_order group is active).", InputSchema: schemaObject(map[string]any{
			"envelope_id": sInteger(), "recipient_id": sInteger(),
		}, "envelope_id", "recipient_id"), Handler: a.toolRecipientLinkCreate},
		{Name: "signatures_envelopes_remind", Description: "Send a reminder through optional Messaging.", InputSchema: schemaObject(map[string]any{
			"envelope_id": sInteger(), "recipient_id": sInteger(),
		}, "envelope_id", "recipient_id"), Handler: a.toolEnvelopeRemind},
		{Name: "signatures_envelopes_void", Description: "Void a draft or active envelope.", InputSchema: schemaObject(map[string]any{
			"envelope_id": sInteger(), "reason": sString(),
		}, "envelope_id"), Handler: a.toolEnvelopeVoid},
		{Name: "signatures_envelopes_finalize", Description: "Retry final document generation after every recipient has finished.", InputSchema: schemaObject(map[string]any{
			"envelope_id": sInteger(),
		}, "envelope_id"), Handler: a.toolEnvelopeFinalize},
		{Name: "signatures_audit_get", Description: "Return an envelope's append-only audit timeline.", InputSchema: schemaObject(map[string]any{"envelope_id": sInteger()}, "envelope_id"), Handler: a.toolAuditGet},
		{Name: "signatures_layouts_list", Description: "List saved layouts (reusable signer roles and field positions).", InputSchema: schemaObject(map[string]any{}), Handler: a.toolLayoutsList},
		{Name: "signatures_layouts_get", Description: "Get one saved layout by layout_id or slug.", InputSchema: schemaObject(map[string]any{"layout_id": sInteger(), "slug": sString()}), Handler: a.toolLayoutGet},
		{Name: "signatures_layouts_save", Description: "Create or replace a layout by slug. recipients[] are roles (label, role, signing_order; equal orders sign together); fields[] use recipient = role index and normalized page coordinates.", InputSchema: schemaObject(map[string]any{
			"slug": sString(), "name": sString(), "description": sString(),
			"recipients": map[string]any{"type": "array", "items": schemaObject(map[string]any{"label": sString(), "role": map[string]any{"type": "string", "enum": []string{"signer", "approver"}}, "signing_order": sInteger()}, "label")},
			"fields": map[string]any{"type": "array", "items": schemaObject(map[string]any{
				"recipient": sInteger(), "field_type": map[string]any{"type": "string", "enum": []string{"signature", "initials", "date_signed", "text", "checkbox"}},
				"page": sInteger(), "x": sNumber(), "y": sNumber(), "width": sNumber(), "height": sNumber(), "label": sString(), "required": sBool(),
			}, "recipient", "field_type", "page", "x", "y", "width", "height")},
		}, "name", "recipients", "fields"), Handler: a.toolLayoutSave},
		{Name: "signatures_layouts_save_from_envelope", Description: "Save an envelope's recipients (names become role labels) and field positions as a layout.", InputSchema: schemaObject(map[string]any{
			"envelope_id": sInteger(), "slug": sString(), "name": sString(), "description": sString(),
		}, "envelope_id", "name"), Handler: a.toolLayoutSaveFromEnvelope},
		{Name: "signatures_layouts_delete", Description: "Delete a saved layout.", InputSchema: schemaObject(map[string]any{"layout_id": sInteger()}, "layout_id"), Handler: a.toolLayoutDelete},
		{Name: "signatures_seal_certificate_get", Description: "Describe the certificate that digitally seals completed PDFs: source (configured or self_signed), subject, issuer, SHA-256 fingerprint, validity, PEM, and how Acrobat will treat it.", InputSchema: schemaObject(map[string]any{}), Handler: a.toolSealCertificateGet},
		{Name: "signatures_seal_verify", Description: "Check the digital seal of a PDF in Storage: whether it is sealed, whether every byte is still covered by an intact signature, and whether it was sealed by this install.", InputSchema: schemaObject(map[string]any{"file_id": sInteger()}, "file_id"), Handler: a.toolSealVerify},
	}
}

func (a *App) toolEnvelopeCreate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	opts := CertificateOptions{AppendCertificate: ctx.Config().Get("append_certificate") == "true", SeparateCertificate: ctx.Config().Get("separate_certificate") != "false"}
	for key, dst := range map[string]*bool{"append_certificate": &opts.AppendCertificate, "separate_certificate": &opts.SeparateCertificate} {
		if v, exists := args[key]; exists {
			b, ok := v.(bool)
			if !ok {
				return nil, fmt.Errorf("%s must be boolean", key)
			}
			*dst = b
		}
	}
	expiresAt := defaultExpiry(ctx)
	if value := stringArg(args, "expires_at"); value != "" {
		parsed, err := parseRFC3339(value)
		if err != nil {
			return nil, err
		}
		expiresAt = parsed
	}
	if expiresAt.Before(time.Now().UTC().Add(15 * time.Minute)) {
		return nil, errors.New("expires_at must be at least 15 minutes in the future")
	}
	if stringArg(args, "template") != "" {
		if int64Arg(args, "source_file_id") != 0 || stringArg(args, "layout") != "" {
			return nil, errors.New("pass either template (+ data) or source_file_id (+ layout), not both")
		}
		return a.envelopeFromTemplate(ctx, args, expiresAt, opts)
	}
	fileID := int64Arg(args, "source_file_id")
	if fileID == 0 {
		return nil, errors.New("source_file_id or template required")
	}
	if stringArg(args, "title") == "" {
		return nil, errors.New("title required")
	}
	file, body, _, err := sourcePDF(ctx, fileID)
	if err != nil {
		return nil, err
	}
	var layout *Layout
	var people []map[string]any
	if slug := stringArg(args, "layout"); slug != "" {
		if layout, err = getLayout(ctx.AppDB(), ctx.CurrentProject(), 0, slug); err != nil {
			return nil, err
		}
		if _, ok := args["recipients"]; ok {
			if people, err = mapSliceArg(args, "recipients"); err != nil {
				return nil, err
			}
		}
		if len(people) > len(layout.Recipients) {
			return nil, fmt.Errorf("layout %q has %d roles but %d recipients were given", layout.Slug, len(layout.Recipients), len(people))
		}
	}
	env, err := createEnvelope(ctx.AppDB(), ctx.CurrentProject(), file, bytesHash(body), stringArg(args, "title"), stringArg(args, "sender_name"), stringArg(args, "message"), expiresAt, opts)
	if err != nil {
		return nil, err
	}
	// Best effort: register the PDF with Docs so the agreement is
	// readable. signatures_envelopes_read retries (or falls back to
	// local extraction) when Docs is not installed.
	if _, linkErr := linkEnvelopeDocument(ctx, env, 0); linkErr != nil {
		ctx.Logger().Info("docs link skipped", "envelope_id", env.ID, "err", linkErr)
	}
	if layout == nil {
		return map[string]any{"envelope": env}, nil
	}
	if _, _, err := applyLayout(ctx.AppDB(), ctx.CurrentProject(), env.ID, layout, people); err != nil {
		return nil, fmt.Errorf("draft envelope %d created but layout %q could not be applied: %w", env.ID, layout.Slug, err)
	}
	detail, err := getEnvelopeDetail(ctx.AppDB(), ctx.CurrentProject(), env.ID, false)
	if err != nil {
		return nil, err
	}
	return map[string]any{"envelope": detail, "layout": layout.Slug}, nil
}

// envelopeFromTemplate renders a Docs template, creates the envelope
// from the resulting PDF and places a field for every data-sign-field
// marker, with recipients[i] as signer number i+1.
func (a *App) envelopeFromTemplate(ctx *sdk.AppCtx, args map[string]any, expiresAt time.Time, opts CertificateOptions) (any, error) {
	slug := stringArg(args, "template")
	people, err := mapSliceArg(args, "recipients")
	if err != nil {
		return nil, err
	}
	data, _ := args["data"].(map[string]any)
	if data == nil {
		data = map[string]any{}
	}
	renderArgs := map[string]any{"template_slug": slug, "data": data}
	for _, key := range []string{"output_folder", "output_name"} {
		if v := stringArg(args, key); v != "" {
			renderArgs[key] = v
		}
	}
	var rendered struct {
		FileID     int64        `json:"file_id"`
		RenderID   int64        `json:"render_id"`
		DocumentID int64        `json:"document_id"`
		Fields     []docsMarker `json:"fields"`
		Warnings   []string     `json:"warnings"`
	}
	if err := callDocs(ctx, ctx.CurrentProject(), "docs_render", renderArgs, &rendered); err != nil {
		return nil, fmt.Errorf("render template %q (is the Docs app installed?): %w", slug, err)
	}
	maxRole := 0
	for _, f := range rendered.Fields {
		if f.Role > maxRole {
			maxRole = f.Role
		}
	}
	if maxRole > len(people) {
		return nil, fmt.Errorf("template %q has signature markers for %d signers but %d recipients were given (rendered file %d was kept)", slug, maxRole, len(people), rendered.FileID)
	}
	file, body, _, err := sourcePDF(ctx, rendered.FileID)
	if err != nil {
		return nil, err
	}
	title := stringArg(args, "title")
	if title == "" {
		if t, ok := data["title"].(string); ok && strings.TrimSpace(t) != "" {
			title = strings.TrimSpace(t)
		} else {
			title = slug
		}
	}
	db, project := ctx.AppDB(), ctx.CurrentProject()
	env, err := createEnvelope(db, project, file, bytesHash(body), title, stringArg(args, "sender_name"), stringArg(args, "message"), expiresAt, opts)
	if err != nil {
		return nil, err
	}
	if rendered.DocumentID > 0 {
		if err := setEnvelopeDocument(db, project, env.ID, rendered.DocumentID, rendered.RenderID); err != nil {
			return nil, err
		}
		_ = addAudit(db, env.ID, project, 0, "document.linked", map[string]any{"docs_document_id": rendered.DocumentID, "docs_render_id": rendered.RenderID, "template": slug})
	}
	if len(people) > 0 {
		layout := &Layout{Slug: slug}
		for i, p := range people {
			role := strings.ToLower(stringArg(p, "role"))
			if role == "" {
				role = "signer"
			}
			layout.Recipients = append(layout.Recipients, LayoutRecipient{Label: stringArg(p, "name"), Role: role, SigningOrder: intArg(p, "signing_order", i+1)})
		}
		for _, f := range rendered.Fields {
			layout.Fields = append(layout.Fields, LayoutField{Recipient: f.Role - 1, FieldType: f.FieldType, Page: f.Page,
				X: f.X, Y: f.Y, Width: f.Width, Height: f.Height, Label: f.Label, Required: f.Required})
		}
		if _, _, err := applyLayout(db, project, env.ID, layout, people); err != nil {
			return nil, fmt.Errorf("draft envelope %d created but its recipients and fields could not be placed: %w", env.ID, err)
		}
	}
	detail, err := getEnvelopeDetail(db, project, env.ID, false)
	if err != nil {
		return nil, err
	}
	return map[string]any{"envelope": detail, "template": slug, "docs_render_id": rendered.RenderID, "docs_document_id": rendered.DocumentID, "fields_from_markers": len(rendered.Fields), "warnings": rendered.Warnings}, nil
}

func (a *App) toolEnvelopeUpdate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	env, err := updateEnvelope(ctx.AppDB(), ctx.CurrentProject(), int64Arg(args, "envelope_id"), args)
	if err != nil {
		return nil, err
	}
	return map[string]any{"envelope": env}, nil
}

func (a *App) toolEnvelopeGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	detail, err := getEnvelopeDetail(ctx.AppDB(), ctx.CurrentProject(), int64Arg(args, "envelope_id"), false)
	if err != nil {
		return nil, err
	}
	return map[string]any{"envelope": detail}, nil
}

func (a *App) toolEnvelopeList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	envelopes, err := listEnvelopes(ctx.AppDB(), ctx.CurrentProject(), strings.ToLower(stringArg(args, "status")), intArg(args, "limit", 50), int64Arg(args, "docs_document_id"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"envelopes": envelopes}, nil
}

func (a *App) toolRecipientsSet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	specs, err := mapSliceArg(args, "recipients")
	if err != nil {
		return nil, err
	}
	recipients, err := setRecipients(ctx.AppDB(), ctx.CurrentProject(), int64Arg(args, "envelope_id"), specs)
	if err != nil {
		return nil, err
	}
	return map[string]any{"recipients": recipients}, nil
}

func (a *App) toolFieldsSet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	specs, err := mapSliceArg(args, "fields")
	if err != nil {
		return nil, err
	}
	fields, err := setFields(ctx.AppDB(), ctx.CurrentProject(), int64Arg(args, "envelope_id"), specs)
	if err != nil {
		return nil, err
	}
	return map[string]any{"fields": fields}, nil
}

func (a *App) toolEnvelopeValidate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	envelopeID := int64Arg(args, "envelope_id")
	env, err := getEnvelopeRequired(ctx.AppDB(), ctx.CurrentProject(), envelopeID)
	if err != nil {
		return nil, err
	}
	_, body, pageCount, err := sourcePDF(ctx, env.SourceFileID)
	if err != nil {
		return map[string]any{"valid": false, "errors": []string{err.Error()}}, nil
	}
	if bytesHash(body) != env.SourceSHA256 {
		return map[string]any{"valid": false, "errors": []string{"source PDF changed after envelope creation"}}, nil
	}
	deliveryMode := strings.ToLower(stringArg(args, "delivery_mode"))
	if deliveryMode == "" {
		deliveryMode = "manual"
	}
	errs := validateEnvelope(ctx.AppDB(), ctx.CurrentProject(), envelopeID, pageCount, deliveryMode)
	return map[string]any{"valid": len(errs) == 0, "errors": errs, "page_count": pageCount}, nil
}

func (a *App) toolEnvelopeSend(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	envelopeID := int64Arg(args, "envelope_id")
	deliveryMode := strings.ToLower(stringArg(args, "delivery_mode"))
	idempotencyKey := stringArg(args, "idempotency_key")
	existing, err := getEnvelopeRequired(ctx.AppDB(), ctx.CurrentProject(), envelopeID)
	if err != nil {
		return nil, err
	}
	if existing.Status != "draft" {
		matched, err := sendIdempotencyMatches(ctx.AppDB(), ctx.CurrentProject(), envelopeID, idempotencyKey)
		if err != nil {
			return nil, err
		}
		if !matched {
			return nil, errors.New("only draft envelopes can be sent")
		}
		detail, err := getEnvelopeDetail(ctx.AppDB(), ctx.CurrentProject(), envelopeID, false)
		if err != nil {
			return nil, err
		}
		return map[string]any{"envelope": detail, "idempotent_replay": true}, nil
	}
	validation, err := a.toolEnvelopeValidate(ctx, map[string]any{"envelope_id": envelopeID, "delivery_mode": deliveryMode})
	if err != nil {
		return nil, err
	}
	result := validation.(map[string]any)
	if valid, _ := result["valid"].(bool); !valid {
		return nil, fmt.Errorf("envelope is not ready: %v", result["errors"])
	}
	env, active, err := activateEnvelope(ctx.AppDB(), ctx.CurrentProject(), envelopeID, deliveryMode, idempotencyKey)
	if err != nil {
		return nil, err
	}
	emit(ctx, "envelope.sent", env, 0)
	if deliveryMode == "messaging" {
		for i := range active {
			_, _, token, err := createRecipientToken(ctx.AppDB(), env.ProjectID, env.ID, active[i].ID)
			if err != nil {
				return nil, fmt.Errorf("envelope activated but signing link creation failed: %w", err)
			}
			if err := sendInvitation(ctx, env, &active[i], token, false); err != nil {
				return nil, fmt.Errorf("envelope activated but invitation delivery failed: %w", err)
			}
		}
	}
	detail, err := getEnvelopeDetail(ctx.AppDB(), ctx.CurrentProject(), envelopeID, false)
	if err != nil {
		return nil, err
	}
	return map[string]any{"envelope": detail}, nil
}

func (a *App) toolRecipientLinkCreate(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	env, recipient, token, err := createRecipientToken(ctx.AppDB(), ctx.CurrentProject(), int64Arg(args, "envelope_id"), int64Arg(args, "recipient_id"))
	if err != nil {
		return nil, err
	}
	url, err := signingURL(ctx.WithProject(env.ProjectID), token)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"envelope_id": env.ID, "recipient_id": recipient.ID, "url": url,
		"expires_at": env.ExpiresAt, "warning": "Treat this URL as a secret; generating another link revokes it.",
	}, nil
}

func (a *App) toolEnvelopeRemind(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	env, recipient, token, err := createRecipientToken(ctx.AppDB(), ctx.CurrentProject(), int64Arg(args, "envelope_id"), int64Arg(args, "recipient_id"))
	if err != nil {
		return nil, err
	}
	if recipient.Email == "" {
		return nil, errors.New("recipient has no email; create a manual link instead")
	}
	if err := sendInvitation(ctx, env, recipient, token, true); err != nil {
		return nil, err
	}
	return map[string]any{"sent": true, "envelope_id": env.ID, "recipient_id": recipient.ID}, nil
}

func (a *App) toolEnvelopeVoid(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	env, err := voidEnvelope(ctx.AppDB(), ctx.CurrentProject(), int64Arg(args, "envelope_id"), stringArg(args, "reason"))
	if err != nil {
		return nil, err
	}
	emit(ctx, "envelope.voided", env, 0)
	return map[string]any{"envelope": env}, nil
}

func (a *App) toolEnvelopeFinalize(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	env, err := getEnvelopeRequired(ctx.AppDB(), ctx.CurrentProject(), int64Arg(args, "envelope_id"))
	if err != nil {
		return nil, err
	}
	if env.Status == "completed" {
		return map[string]any{"envelope": env, "idempotent_replay": true}, nil
	}
	if env.Status != "sent" {
		return nil, errors.New("only an active envelope can be finalized")
	}
	completed, err := finalizeEnvelope(ctx, env)
	if err != nil {
		return nil, err
	}
	emit(ctx, "envelope.completed", completed, 0)
	sendCompletionNotices(ctx, completed)
	return map[string]any{"envelope": completed}, nil
}

func (a *App) toolAuditGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	envelopeID := int64Arg(args, "envelope_id")
	if _, err := getEnvelopeRequired(ctx.AppDB(), ctx.CurrentProject(), envelopeID); err != nil {
		return nil, err
	}
	events, err := listAudit(ctx.AppDB(), ctx.CurrentProject(), envelopeID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"events": events}, nil
}

func (a *App) toolSealCertificateGet(ctx *sdk.AppCtx, _ map[string]any) (any, error) {
	seal, err := loadSealIdentity(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"seal": seal.info(ctx)}, nil
}

func (a *App) toolSealVerify(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	fileID := int64Arg(args, "file_id")
	if fileID == 0 {
		return nil, errors.New("file_id required")
	}
	file, body, err := storageDownload(ctx, fileID)
	if err != nil {
		return nil, err
	}
	seal, err := loadSealIdentity(ctx)
	if err != nil {
		return nil, err
	}
	result := verifySealedPDF(body, seal)
	return map[string]any{"file_id": file.ID, "file_name": file.Name, "sha256": bytesHash(body), "verification": result}, nil
}

func (a *App) toolLayoutsList(ctx *sdk.AppCtx, _ map[string]any) (any, error) {
	layouts, err := listLayouts(ctx.AppDB(), ctx.CurrentProject())
	if err != nil {
		return nil, err
	}
	return map[string]any{"layouts": layouts}, nil
}

func (a *App) toolLayoutGet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	layout, err := getLayout(ctx.AppDB(), ctx.CurrentProject(), int64Arg(args, "layout_id"), stringArg(args, "slug"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"layout": layout}, nil
}

func (a *App) toolLayoutSave(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	recipientSpecs, err := mapSliceArg(args, "recipients")
	if err != nil {
		return nil, err
	}
	recipients, err := parseLayoutRecipients(recipientSpecs)
	if err != nil {
		return nil, err
	}
	fieldSpecs, err := mapSliceArg(args, "fields")
	if err != nil {
		return nil, err
	}
	fields, err := parseLayoutFields(fieldSpecs, recipients)
	if err != nil {
		return nil, err
	}
	layout, err := saveLayout(ctx.AppDB(), ctx.CurrentProject(), stringArg(args, "slug"), stringArg(args, "name"), stringArg(args, "description"), recipients, fields)
	if err != nil {
		return nil, err
	}
	return map[string]any{"layout": layout}, nil
}

func (a *App) toolLayoutSaveFromEnvelope(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	envelopeID := int64Arg(args, "envelope_id")
	if _, err := getEnvelopeRequired(ctx.AppDB(), ctx.CurrentProject(), envelopeID); err != nil {
		return nil, err
	}
	recipients, fields, err := layoutFromEnvelope(ctx.AppDB(), ctx.CurrentProject(), envelopeID)
	if err != nil {
		return nil, err
	}
	layout, err := saveLayout(ctx.AppDB(), ctx.CurrentProject(), stringArg(args, "slug"), stringArg(args, "name"), stringArg(args, "description"), recipients, fields)
	if err != nil {
		return nil, err
	}
	return map[string]any{"layout": layout}, nil
}

func (a *App) toolLayoutDelete(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	if err := deleteLayout(ctx.AppDB(), ctx.CurrentProject(), int64Arg(args, "layout_id")); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": true}, nil
}

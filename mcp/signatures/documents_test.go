package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/apteva/app-sdk/testkit"
	"github.com/phpdave11/gofpdf"
)

func agreementPDF(t *testing.T) []byte {
	t.Helper()
	pdf := gofpdf.New("P", "mm", "A4", "")
	pdf.AddPage()
	pdf.SetFont("Helvetica", "", 12)
	pdf.Text(20, 30, "Collaboration Agreement")
	pdf.Text(20, 45, "The revenue share starts on 1 December 2026.")
	pdf.AddPage()
	pdf.Text(20, 30, "Signatures of the parties")
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// docsStub plays Storage and, when docs != nil, the Docs app.
type docsStub struct {
	testkit.BasePlatformClient
	files map[int64][]byte
	docs  map[string]func(args map[string]any) (any, error)
	calls []string
}

func (s *docsStub) CallAppResult(app, tool string, input map[string]any, out any) error {
	s.calls = append(s.calls, app+"."+tool)
	var result any
	switch {
	case app == "storage" && tool == "files_get_content":
		id := int64(input["id"].(int64))
		body := s.files[id]
		result = map[string]any{"id": id, "name": "agreement.pdf", "content_type": "application/pdf", "content_base64": base64.StdEncoding.EncodeToString(body)}
	case app == "docs" && s.docs != nil && s.docs[tool] != nil:
		var err error
		if result, err = s.docs[tool](input); err != nil {
			return err
		}
	default:
		return testkit.ErrNotImplemented
	}
	raw, _ := json.Marshal(result)
	return json.Unmarshal(raw, out)
}

func newDocsTestEnvelope(t *testing.T, stub *docsStub) (*sdk.AppCtx, *Envelope) {
	t.Helper()
	ctx := testkit.NewAppCtx(t, "apteva.yaml", testkit.WithProjectID("project-a"), testkit.WithPlatform(stub))
	body := stub.files[11]
	env, err := createEnvelope(ctx.AppDB(), "project-a", StorageFile{ID: 11, Name: "agreement.pdf"}, bytesHash(body), "Agreement", "Operator", "", time.Now().Add(24*time.Hour), CertificateOptions{SeparateCertificate: true})
	if err != nil {
		t.Fatal(err)
	}
	return ctx, env
}

func TestEnvelopeReadWithoutDocsExtractsAndCaches(t *testing.T) {
	stub := &docsStub{files: map[int64][]byte{11: agreementPDF(t)}}
	ctx, env := newDocsTestEnvelope(t, stub)
	app := &App{}
	out, err := app.toolEnvelopeRead(ctx, map[string]any{"envelope_id": env.ID})
	if err != nil {
		t.Fatal(err)
	}
	result := out.(map[string]any)
	pages := result["pages"].([]PageText)
	if result["source"] != "signatures" || len(pages) != 2 || !strings.Contains(pages[0].Text, "The revenue share starts on 1 December 2026.") {
		t.Fatalf("result = %+v", result)
	}
	if result["docs_unavailable"] == nil {
		t.Fatal("missing docs fallback reason")
	}
	downloads := 0
	for _, c := range stub.calls {
		if c == "storage.files_get_content" {
			downloads++
		}
	}
	out, err = app.toolEnvelopeRead(ctx, map[string]any{"envelope_id": env.ID, "page": int64(2)})
	if err != nil {
		t.Fatal(err)
	}
	pages = out.(map[string]any)["pages"].([]PageText)
	if len(pages) != 1 || pages[0].Page != 2 || !strings.Contains(pages[0].Text, "Signatures of the parties") {
		t.Fatalf("page 2 = %+v", pages)
	}
	after := 0
	for _, c := range stub.calls {
		if c == "storage.files_get_content" {
			after++
		}
	}
	if after != downloads {
		t.Fatalf("cached text should not download again: %d -> %d", downloads, after)
	}
}

func TestEnvelopeReadLinksAndUsesDocs(t *testing.T) {
	body := agreementPDF(t)
	imports := 0
	stub := &docsStub{files: map[int64][]byte{11: body}}
	doc := map[string]any{"id": 77, "kind": "imported", "file_id": 11, "sha256": bytesHash(body), "page_count": 2, "text_status": "ok"}
	stub.docs = map[string]func(map[string]any) (any, error){
		"docs_import_pdf": func(args map[string]any) (any, error) {
			imports++
			if args["file_id"].(int64) != 11 {
				t.Fatalf("import args = %+v", args)
			}
			return map[string]any{"found": true, "created": true, "document": doc, "pages": []PageText{{1, "Docs page one"}, {2, "Docs page two"}}}, nil
		},
		"docs_get_document": func(args map[string]any) (any, error) {
			if args["document_id"].(int64) != 77 {
				t.Fatalf("get args = %+v", args)
			}
			return map[string]any{"found": true, "document": doc, "pages": []PageText{{2, "Docs page two"}}}, nil
		},
	}
	ctx, env := newDocsTestEnvelope(t, stub)
	app := &App{}
	out, err := app.toolEnvelopeRead(ctx, map[string]any{"envelope_id": env.ID})
	if err != nil {
		t.Fatal(err)
	}
	result := out.(map[string]any)
	if result["source"] != "docs" || result["docs_document_id"].(int64) != 77 || len(result["pages"].([]PageText)) != 2 {
		t.Fatalf("result = %+v", result)
	}
	linked, _ := getEnvelopeRequired(ctx.AppDB(), "project-a", env.ID)
	if linked.DocsDocumentID != 77 {
		t.Fatalf("envelope not linked: %+v", linked)
	}
	out, err = app.toolEnvelopeRead(ctx, map[string]any{"envelope_id": env.ID, "page": int64(2)})
	if err != nil {
		t.Fatal(err)
	}
	if pages := out.(map[string]any)["pages"].([]PageText); len(pages) != 1 || pages[0].Text != "Docs page two" || imports != 1 {
		t.Fatalf("second read pages=%+v imports=%d", pages, imports)
	}
	audit, _ := listAudit(ctx.AppDB(), "project-a", env.ID)
	found := false
	for _, e := range audit {
		found = found || e.EventType == "document.linked"
	}
	if !found {
		t.Fatal("document.linked audit event missing")
	}
}

func TestLinkDocumentRejectsDifferentPDF(t *testing.T) {
	body := agreementPDF(t)
	stub := &docsStub{files: map[int64][]byte{11: body}}
	stub.docs = map[string]func(map[string]any) (any, error){
		"docs_get_document": func(args map[string]any) (any, error) {
			return map[string]any{"found": true, "document": map[string]any{"id": 5, "file_id": 11, "sha256": "deadbeef"}}, nil
		},
	}
	ctx, env := newDocsTestEnvelope(t, stub)
	_, err := (&App{}).toolEnvelopeLinkDocument(ctx, map[string]any{"envelope_id": env.ID, "document_id": int64(5)})
	if err == nil || !strings.Contains(err.Error(), "not this envelope's source PDF") {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateFromTemplatePlacesMarkerFields(t *testing.T) {
	body := agreementPDF(t)
	stub := &docsStub{files: map[int64][]byte{11: body}}
	stub.docs = map[string]func(map[string]any) (any, error){
		"docs_render": func(args map[string]any) (any, error) {
			if args["template_slug"] != "collab" {
				t.Fatalf("render args = %+v", args)
			}
			return map[string]any{"file_id": 11, "render_id": 3, "document_id": 9, "fields": []map[string]any{
				{"role": 1, "field_type": "signature", "page": 2, "x": .1, "y": .4, "width": .3, "height": .05, "required": true, "label": "Operator"},
				{"role": 2, "field_type": "signature", "page": 2, "x": .1, "y": .5, "width": .3, "height": .05, "required": true, "label": "Creator"},
			}}, nil
		},
	}
	ctx := testkit.NewAppCtx(t, "apteva.yaml", testkit.WithProjectID("project-a"), testkit.WithPlatform(stub))
	app := &App{}
	_, err := app.toolEnvelopeCreate(ctx, map[string]any{"template": "collab", "data": map[string]any{"title": "Monika agreement"}, "recipients": []any{map[string]any{"name": "Marc"}}})
	if err == nil || !strings.Contains(err.Error(), "markers for 2 signers but 1 recipients") {
		t.Fatalf("err = %v", err)
	}
	out, err := app.toolEnvelopeCreate(ctx, map[string]any{"template": "collab", "data": map[string]any{"title": "Monika agreement"},
		"recipients": []any{map[string]any{"name": "Marc", "email": "marc@example.com"}, map[string]any{"name": "Monika", "email": "monika@example.com", "signing_order": int64(1)}}})
	if err != nil {
		t.Fatal(err)
	}
	detail := out.(map[string]any)["envelope"].(*EnvelopeDetail)
	if detail.Title != "Monika agreement" || detail.DocsDocumentID != 9 || detail.DocsRenderID != 3 || len(detail.Recipients) != 2 || len(detail.Fields) != 2 {
		t.Fatalf("detail = %+v", detail)
	}
	byName := map[int64]string{}
	for _, r := range detail.Recipients {
		byName[r.ID] = r.Name
		if r.SigningOrder != 1 {
			t.Fatalf("both signers should share order 1: %+v", r)
		}
	}
	for _, f := range detail.Fields {
		want := map[string]string{"Operator": "Marc", "Creator": "Monika"}[f.Label]
		if byName[f.RecipientID] != want || f.Page != 2 {
			t.Fatalf("field %+v assigned to %s", f, byName[f.RecipientID])
		}
	}
	if _, err := app.toolEnvelopeCreate(ctx, map[string]any{"template": "collab", "source_file_id": int64(11)}); err == nil {
		t.Fatal("template + source_file_id should be rejected")
	}
}

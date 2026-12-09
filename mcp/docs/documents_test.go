package main

import (
	"context"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const twoPageAgreement = `
<section class="page"><h1>{{.title}}</h1><p>The revenue share starts on 1 December 2026.</p></section>
<section class="page">
  <p>Signed by the parties.</p>
  <div class="sig">Operator signature: <span class="box" data-sign-field="signature" data-sign-role="1" data-sign-label="Operator signature"></span></div>
  <div class="sig">Date: <span data-sign-field="date_signed" data-sign-role="1"></span></div>
  <div class="sig">Creator signature: <span class="box" data-sign-field="signature" data-sign-role="2" data-sign-required="false"></span></div>
</section>`

const twoPageCSS = `
@page { size: A4; margin: 0; }
body { font-family: Arial, sans-serif; }
.page { width: 210mm; height: 297mm; padding: 20mm; box-sizing: border-box; page-break-after: always; overflow: hidden; }
.sig { margin-top: 30mm; }
.box { display: inline-block; width: 70mm; height: 15mm; vertical-align: bottom; border-bottom: 1px solid #000; }
`

func TestHTMLDocumentReportsSignatureMarkers(t *testing.T) {
	if _, err := findChromeExecutable(); err != nil {
		t.Skip(err)
	}
	zero := 0.0
	pdf, fields, err := renderHTMLDocument(context.Background(), twoPageAgreement, twoPageCSS,
		map[string]any{"title": "Collaboration Agreement"},
		DocumentSettings{PageSize: "A4", MarginTopMM: &zero, MarginRightMM: &zero, MarginBottomMM: &zero, MarginLeftMM: &zero},
		htmlRenderOptions{PageSize: "A4", Timeout: 20 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if len(fields) != 3 {
		t.Fatalf("fields = %+v", fields)
	}
	sig := fields[0]
	if sig.Page != 2 || sig.Role != 1 || sig.FieldType != "signature" || sig.Label != "Operator signature" || !sig.Required {
		t.Fatalf("first field = %+v", sig)
	}
	// 70mm x 15mm box on a 210mm x 297mm page.
	if math.Abs(sig.Width-70.0/210) > 0.01 || math.Abs(sig.Height-15.0/297) > 0.01 {
		t.Fatalf("signature box size = %.4f x %.4f", sig.Width, sig.Height)
	}
	if sig.X < 0.1 || sig.X > 0.7 || sig.Y < 0.05 || sig.Y > 0.5 {
		t.Fatalf("signature box position = %.4f, %.4f", sig.X, sig.Y)
	}
	if d := fields[1]; d.FieldType != "date_signed" || d.Width != signFieldTypes["date_signed"][0] || d.Y <= sig.Y {
		t.Fatalf("empty date marker should get the default size below the signature: %+v", d)
	}
	if c := fields[2]; c.Role != 2 || c.Required {
		t.Fatalf("creator field = %+v", c)
	}
	pages, err := extractPDFText(pdf)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 || !strings.Contains(pages[0], "The revenue share starts on 1 December 2026.") || !strings.Contains(pages[1], "Operator signature:") {
		t.Fatalf("pages = %q", pages)
	}
}

func TestHTMLDocumentRejectsUnknownMarker(t *testing.T) {
	if _, err := findChromeExecutable(); err != nil {
		t.Skip(err)
	}
	_, _, err := renderHTMLDocument(context.Background(), `<section class="page"><span data-sign-field="stamp"></span></section>`, twoPageCSS, nil,
		DocumentSettings{PageSize: "A4"}, htmlRenderOptions{PageSize: "A4", Timeout: 20 * time.Second})
	if err == nil || !strings.Contains(err.Error(), "unknown data-sign-field") {
		t.Fatalf("err = %v", err)
	}
}

func TestDocumentStoreRoundTripAndSearch(t *testing.T) {
	db := testDB(t)
	templateID, err := createTemplate(db, &Template{Slug: "agreement", Name: "Agreement", Body: "# {{.title}}"})
	if err != nil {
		t.Fatal(err)
	}
	pdf, err := renderPDF("# Collaboration Agreement\n\nThe revenue share starts on 1 December 2026.", nil, RenderOptions{PageSize: "A4"})
	if err != nil {
		t.Fatal(err)
	}
	tpl, _ := getTemplate(db, templateID, "")
	render := &Render{ID: 5, TemplateID: templateID, TemplateSlug: "agreement", OutputFileID: "42", OutputName: "a.pdf", OutputFolder: "/docs/", RenderedBy: "mcp"}
	doc, err := recordRenderedDocument(db, tpl, render, map[string]any{"title": "Monika agreement"}, "# Monika agreement", pdf, "", []SignField{{Role: 1, FieldType: "signature", Page: 1, X: .1, Y: .8, Width: .3, Height: .05, Required: true}})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Kind != "rendered" || doc.FileID != 42 || doc.Title != "Monika agreement" || doc.PageCount != 1 || doc.TextStatus != "ok" || len(doc.Fields) != 1 || doc.SHA256 == "" {
		t.Fatalf("doc = %+v", doc)
	}
	if again, _ := getDocumentWhere(db, "render_id = ?", int64(5)); again == nil || again.ID != doc.ID {
		t.Fatal("document not found by render id")
	}

	listed, err := listDocuments(context.Background(), db, map[string]any{"q": "revenue share"})
	if err != nil {
		t.Fatal(err)
	}
	matches := listed["documents"].([]DocumentMatch)
	if len(matches) != 1 || matches[0].MatchPage != 1 || matches[0].Content != "" {
		t.Fatalf("matches = %+v", matches)
	}
	if none, _ := listDocuments(context.Background(), db, map[string]any{"q": "no such clause"}); len(none["documents"].([]DocumentMatch)) != 0 {
		t.Fatal("unexpected match")
	}
	page, snippet := findSnippet(doc.Pages, "REVENUE share")
	if page != 1 || !strings.Contains(snippet, "starts on 1 December 2026") {
		t.Fatalf("snippet = %d %q", page, snippet)
	}
}

func TestDocumentAuthorization(t *testing.T) {
	caller := &sdk.Caller{
		DefaultEffect: "deny",
		Resources:     []sdk.ResourceDecl{{Name: "template", Matcher: "id_set"}},
		Grants:        []sdk.Grant{{Effect: "allow", Permission: "docs.read", Resource: strconv.Itoa(7)}},
	}
	ctx := sdk.WithCaller(context.Background(), caller)
	if err := authorizeDocument(ctx, "docs.read", &Document{Kind: "rendered", TemplateID: 7}); err != nil {
		t.Fatalf("render of granted template: %v", err)
	}
	if err := authorizeDocument(ctx, "docs.read", &Document{Kind: "imported"}); err == nil {
		t.Fatal("imported documents need broad docs.read")
	}
}

func TestApplyPDFTextFlagsMissingTextLayer(t *testing.T) {
	d := &Document{}
	applyPDFText(d, []byte("%PDF-1.4 garbage"))
	if d.TextStatus != "failed" || d.TextError == "" {
		t.Fatalf("doc = %+v", d)
	}
}

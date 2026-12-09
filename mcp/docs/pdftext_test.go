package main

import (
	"strings"
	"testing"
)

func TestExtractPDFTextFromMarkdownRender(t *testing.T) {
	pdfBytes, err := renderPDF("# Collaboration Agreement\n\nThe revenue share starts on 1 December 2026.\n\nSecond paragraph here.", map[string]any{}, RenderOptions{PageSize: "A4"})
	if err != nil {
		t.Fatal(err)
	}
	pages, err := extractPDFText(pdfBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 1 {
		t.Fatalf("pages = %d", len(pages))
	}
	for _, want := range []string{"Collaboration Agreement", "The revenue share starts on 1 December 2026.", "Second paragraph here."} {
		if !strings.Contains(pages[0], want) {
			t.Fatalf("page text missing %q:\n%s", want, pages[0])
		}
	}
}

func TestExtractPDFTextRejectsNonPDF(t *testing.T) {
	if _, err := extractPDFText([]byte("hello")); err == nil {
		t.Fatal("expected error")
	}
}

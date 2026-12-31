package main

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/ascii85"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

// A deterministic contract with one stream per page and ARTICLE 9 on page 10.
func contractPDF(t *testing.T, filter string) []byte {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := []int{}
	obj := func() { offsets = append(offsets, b.Len()); fmt.Fprintf(&b, "%d 0 obj\n", len(offsets)) }
	obj()
	b.WriteString("<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	obj()
	b.WriteString("<< /Type /Pages /Count 14 /Kids [")
	for i := range 14 {
		fmt.Fprintf(&b, "%d 0 R ", 4+2*i)
	}
	b.WriteString("] >>\nendobj\n")
	obj()
	b.WriteString("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n")
	for i := range 14 {
		obj()
		fmt.Fprintf(&b, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>\nendobj\n", 5+2*i)
		data := fmt.Appendf(nil, "BT /F1 12 Tf 50 700 Td (ARTICLE %d) Tj ET", i)
		if filter == "/RunLengthDecode" {
			data = append(append([]byte{byte(len(data) - 1)}, data...), 128)
		} else {
			if filter == contractFilters {
				var z bytes.Buffer
				w := zlib.NewWriter(&z)
				if _, err := w.Write(data); err != nil {
					t.Fatal(err)
				}
				if err := w.Close(); err != nil {
					t.Fatal(err)
				}
				data = z.Bytes()
			}
			enc := make([]byte, ascii85.MaxEncodedLen(len(data)))
			n := ascii85.Encode(enc, data)
			data = append(enc[:n], "~>\r\n"...)
		}
		obj()
		fmt.Fprintf(&b, "<< /Length %d /Filter %s >>\nstream\n", len(data), filter)
		b.Write(data)
		b.WriteString("\nendstream\nendobj\n")
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return b.Bytes()
}

const contractFilters = "[/ASCII85Decode /FlateDecode]"

func TestASCII85Native(t *testing.T) {
	t.Setenv("PATH", "")
	for _, filter := range []string{"/ASCII85Decode", contractFilters} {
		b := contractPDF(t, filter)
		original := bytes.Clone(b)
		d := Document{TextError: "old"}
		applyPDFText(&d, b)
		if !bytes.Equal(b, original) || d.PageCount != 14 || len(d.Pages) != 14 || d.TextStatus != "ok" || d.TextError != "" {
			t.Fatalf("%s: %+v", filter, d)
		}
		for i, s := range d.Pages {
			if s != fmt.Sprintf("ARTICLE %d", i) {
				t.Fatalf("page %d: %q", i+1, s)
			}
		}
	}
}

func TestPopplerFallback(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip(err)
	}
	body := contractPDF(t, "/RunLengthDecode")
	if _, _, err := nativePDFText(body); err == nil {
		t.Fatal("fixture no longer exercises fallback")
	}
	pages, n, err := readPDFText(body)
	if err != nil || n != 14 || len(pages) != 14 || pages[9] != "ARTICLE 9" {
		t.Fatalf("%d %q %v", n, pages, err)
	}
}

func TestPageCountSurvivesFailure(t *testing.T) {
	t.Setenv("PATH", "")
	db := testDB(t)
	d := Document{Kind: "imported", FileID: 42}
	applyPDFText(&d, contractPDF(t, "/RunLengthDecode"))
	id, err := insertDocument(db, &d)
	if err != nil {
		t.Fatal(err)
	}
	got, err := getDocumentWhere(db, "id = ?", id)
	if err != nil || got.PageCount != 14 || got.TextStatus != "failed" || len(got.Pages) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
}

type readOnlyStorage struct {
	sdk.PlatformClient
	body  []byte
	reads int
}

func (s *readOnlyStorage) CallAppResult(app, tool string, args map[string]any, out any) error {
	if app != "storage" || tool != "files_get_content" || args["id"] != int64(270721) {
		panic("unexpected Storage call")
	}
	s.reads++
	if s.body == nil {
		return errors.New("Storage unavailable")
	}
	*out.(*storageFile) = storageFile{Folder: "/contracts", ContentBase64: base64.StdEncoding.EncodeToString(s.body)}
	return nil
}

func TestDocumentRecovery(t *testing.T) {
	for _, mode := range []string{"manual", "upgrade"} {
		t.Run(mode, func(t *testing.T) {
			db := testDB(t)
			ctx := context.Background()
			s := &readOnlyStorage{body: contractPDF(t, contractFilters)}
			app := sdk.NewAppCtxForTest(nil, db, nil, s, nil)
			d := Document{Kind: "imported", FileID: 270721, FileName: "contract.pdf", SHA256: sha256Hex(s.body), TextStatus: "failed", TextError: "unknown filter ASCII85Decode", Fields: []SignField{{Role: 1, Page: 14, FieldType: "signature"}}}
			id, err := insertDocument(db, &d)
			if err != nil {
				t.Fatal(err)
			}
			before, err := getDocumentWhere(db, "id = ?", id)
			if err != nil {
				t.Fatal(err)
			}
			args := map[string]any{"document_id": id}
			a := &App{}
			if mode == "manual" {
				denied := sdk.WithCaller(ctx, &sdk.Caller{DefaultEffect: "deny", Grants: []sdk.Grant{{Effect: "allow", Permission: "docs.read", Resource: "*"}}})
				if _, err := a.toolReindexDocumentCtx(denied, app, args); err == nil || s.reads != 0 {
					t.Fatal("read-only caller could reindex")
				}
				orig := s.body
				s.body = append(bytes.Clone(orig), ' ')
				if _, err := a.toolReindexDocumentCtx(ctx, app, args); err == nil {
					t.Fatal("changed PDF accepted")
				}
				s.body = orig
				if _, err := a.toolReindexDocumentCtx(ctx, app, args); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := db.Exec("DROP TABLE document_retries"); err != nil {
					t.Fatal(err)
				}
				migration, err := os.ReadFile("migrations/004_reindex.sql")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(string(migration)); err != nil {
					t.Fatal(err)
				}
				orig := s.body
				s.body = nil
				if err := retryFailedDocuments(ctx, app); err != nil {
					t.Fatal(err)
				}
				s.body = orig
				for range 2 {
					if err := retryFailedDocuments(ctx, app); err != nil {
						t.Fatal(err)
					}
				}
				if s.reads != 2 {
					t.Fatalf("reads=%d", s.reads)
				}
			}
			after, err := getDocumentWhere(db, "id = ?", id)
			if err != nil || after.PageCount != 14 || after.TextStatus != "ok" || after.TextError != "" {
				t.Fatalf("%+v %v", after, err)
			}
			before.PageCount, before.TextStatus, before.TextError, before.Pages = 14, "ok", "", after.Pages
			if !reflect.DeepEqual(before, after) {
				t.Fatal("non-index fields changed")
			}
			result, err := a.toolGetDocumentCtx(ctx, app, args)
			if err != nil {
				t.Fatal(err)
			}
			pages := result.(map[string]any)["pages"].([]DocumentPage)
			if len(pages) != 14 {
				t.Fatal(len(pages))
			}
			for i, p := range pages {
				if p.Page != i+1 || p.Text != fmt.Sprintf("ARTICLE %d", i) {
					t.Fatal(p)
				}
			}
			list, err := listDocuments(ctx, db, map[string]any{"q": "ARTICLE 9"})
			if err != nil {
				t.Fatal(err)
			}
			matches := list["documents"].([]DocumentMatch)
			if len(matches) != 1 || matches[0].MatchPage != 10 {
				t.Fatal(matches)
			}
		})
	}
}

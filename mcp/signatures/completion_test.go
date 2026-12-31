package main

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apteva/app-sdk/testkit"
	"github.com/phpdave11/gofpdf"
)

type evidenceStore struct {
	docsStub
	uploads int
}

func (s *evidenceStore) CallAppResult(app, tool string, args map[string]any, out any) error {
	if app != "storage" || tool != "files_upload" {
		return s.docsStub.CallAppResult(app, tool, args, out)
	}
	if args["visibility"] != "private" {
		return fmt.Errorf("public artifact")
	}
	body, err := base64.StdEncoding.DecodeString(args["content_base64"].(string))
	if err != nil {
		return err
	}
	s.uploads++
	id := int64(100 + s.uploads)
	s.files[id] = body
	*out.(*StorageUpload) = StorageUpload{ID: id, SHA256: bytesHash(body)}
	return nil
}

func contract(t *testing.T) []byte {
	p := gofpdf.New("P", "mm", "A4", "")
	for i := 1; i <= 14; i++ {
		p.AddPage()
		p.SetFont("Helvetica", "", 14)
		p.Text(20, 25, fmt.Sprintf("Contrat / %d", i))
	}
	var b bytes.Buffer
	if err := p.Output(&b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func signingFixture(t *testing.T, appendPage, separate bool) (*evidenceStore, *Envelope, string, url.Values) {
	store := &evidenceStore{docsStub: docsStub{files: map[int64][]byte{11: contract(t)}}}
	store.docs = map[string]func(map[string]any) (any, error){
		"docs_import_pdf": func(args map[string]any) (any, error) {
			return map[string]any{"found": true, "document": map[string]any{"id": 72, "file_id": args["file_id"], "sha256": bytesHash(store.files[11]), "kind": "imported"}}, nil
		},
	}
	ctx := testkit.NewAppCtx(t, "apteva.yaml", testkit.WithProjectID("project-a"), testkit.WithPlatform(store))
	globalCtx = ctx
	t.Cleanup(func() { globalCtx = nil })
	db := ctx.AppDB()
	result, err := (&App{}).toolEnvelopeCreate(ctx, map[string]any{"source_file_id": 11, "title": "bénéfices — été"})
	if err != nil {
		t.Fatal(err)
	}
	env := result.(map[string]any)["envelope"].(*Envelope)
	if env.AppendCertificate || !env.SeparateCertificate {
		t.Fatal("wrong defaults")
	}
	if appendPage || !separate {
		env, err = updateEnvelope(db, env.ProjectID, env.ID, map[string]any{"append_certificate": appendPage, "separate_certificate": separate})
		if err != nil {
			t.Fatal(err)
		}
	}
	if env.DocsDocumentID != 72 {
		t.Fatal("missing source document link")
	}
	recipients, err := setRecipients(db, env.ProjectID, env.ID, []map[string]any{{"name": "Béatrice Noël", "role": "signer", "signing_order": 1}})
	if err != nil {
		t.Fatal(err)
	}
	var specs []map[string]any
	for i, typ := range []string{"signature", "signature", "text", "date_signed", "checkbox"} {
		specs = append(specs, map[string]any{"recipient_id": recipients[0].ID, "field_type": typ, "page": 1, "x": .1, "y": .25 + float64(i)*.12, "width": .2, "height": .06, "label": typ})
	}
	fields, err := setFields(db, env.ProjectID, env.ID, specs)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = activateEnvelope(db, env.ProjectID, env.ID, "manual", ""); err != nil {
		t.Fatal(err)
	}
	_, _, token, err := createRecipientToken(db, env.ProjectID, env.ID, recipients[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"legal_name": {"Béatrice Noël"}, "consent": {"on"}}
	for i, text := range []string{"Béatrice Noël", drawnSignatureFixture(t), "bénéfices — Αθήνα Москва", "", "on"} {
		form.Set(fmt.Sprintf("field_%d", fields[i].ID), text)
	}
	return store, env, token, form
}

func signerPost(token, action string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/sign/"+token+"/"+action, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	(&App{}).handleSigning(w, r)
	return w
}

func pdfTextCheck(t *testing.T, body []byte, expected ...string) {
	t.Helper()
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("Poppler unavailable")
	}
	cmd := exec.Command("pdftotext", "-layout", "-", "-")
	cmd.Stdin = bytes.NewReader(body)
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(string(raw)), " ")
	for _, part := range expected {
		if !strings.Contains(text, part) {
			t.Errorf("missing %q in %s", part, text)
		}
	}
	if strings.Contains(text, "Signed:") {
		t.Error("automatic prefix")
	}
}

func TestCompletionReview(t *testing.T) {
	for _, appendPage := range []bool{false, true} {
		t.Run(fmt.Sprintf("append-%v", appendPage), func(t *testing.T) {
			store, env, token, form := signingFixture(t, appendPage, true)
			original := bytesHash(store.files[11])
			preview := signerPost(token, "preview", form)
			if preview.Code != 200 || preview.Header().Get("X-Review-ID") == "" || store.uploads != 0 {
				t.Fatalf("preview %d %.240s", preview.Code, preview.Body.String())
			}
			form.Set("review_id", preview.Header().Get("X-Review-ID"))
			form.Set("legal_name", "Edited")
			if w := signerPost(token, "complete", form); w.Code != 409 {
				t.Fatalf("changed review accepted %d", w.Code)
			}
			form.Set("legal_name", "Béatrice Noël")
			if w := signerPost(token, "complete", form); w.Code != 200 {
				t.Fatalf("complete %d %s", w.Code, w.Body.String())
			}
			linked, err := listEnvelopes(globalCtx.AppDB(), env.ProjectID, "completed", 10, 72)
			if err != nil || len(linked) != 1 {
				t.Fatalf("document link %v %v", linked, err)
			}
			done := linked[0]
			signed, certificate, audit := store.files[done.CompletedFileID], store.files[done.CertificateFileID], store.files[done.AuditFileID]
			if bytesHash(store.files[11]) != original || store.uploads != 3 || len(certificate) == 0 || !json.Valid(audit) || !bytes.Contains(audit, []byte(bytesHash(certificate))) || !bytes.Contains(audit, []byte(bytesHash(signed))) || bytes.Contains(audit, []byte(drawnSignaturePrefix)) {
				t.Fatal("missing or inconsistent evidence")
			}
			seal, err := loadSealIdentity(globalCtx)
			if err != nil {
				t.Fatal(err)
			}
			if got := verifySealedPDF(signed, seal); !got.Intact || !got.CoversWholeFile || !got.MatchesThisSeal {
				t.Fatalf("seal %+v", got)
			}
			if _, err := updateEnvelope(globalCtx.AppDB(), env.ProjectID, env.ID, map[string]any{"append_certificate": !appendPage}); err == nil {
				t.Fatal("edited completed envelope")
			}
			if _, err := (&App{}).toolEnvelopeFinalize(globalCtx, map[string]any{"envelope_id": env.ID}); err != nil || store.uploads != 3 {
				t.Fatal("replay changed evidence", err)
			}
			for _, pdf := range [][]byte{preview.Body.Bytes(), signed} {
				if n, err := pdfPageCount(pdf); err != nil || n != 14+boolInt(appendPage) {
					t.Fatalf("page count %d %v", n, err)
				}
			}
			t.Run("text", func(t *testing.T) {
				pdfTextCheck(t, signed, "Béatrice Noël", "bénéfices — Αθήνα Москва")
				pdfTextCheck(t, certificate, "bénéfices — été", "Béatrice Noël", done.CompletedSHA256)
				if appendPage {
					pdfTextCheck(t, preview.Body.Bytes(), "Pending final confirmation", "Pending completion")
				}
			})
			t.Run("drawn", func(t *testing.T) { checkDrawing(t, signed) })
			t.Run("pixels", func(t *testing.T) { checkPixels(t, preview.Body.Bytes(), signed) })
		})
	}
}

func TestCertificateDefaultsAndOverrides(t *testing.T) {
	store := &docsStub{files: map[int64][]byte{11: contract(t)}}
	ctx := testkit.NewAppCtx(t, "apteva.yaml", testkit.WithProjectID("project-a"), testkit.WithPlatform(store), testkit.WithConfig(map[string]string{"append_certificate": "true", "separate_certificate": "false"}))
	for _, override := range []bool{false, true} {
		args := map[string]any{"source_file_id": 11, "title": "Test"}
		if override {
			args["append_certificate"] = false
			args["separate_certificate"] = true
		}
		result, err := (&App{}).toolEnvelopeCreate(ctx, args)
		if err != nil {
			t.Fatal(err)
		}
		env := result.(map[string]any)["envelope"].(*Envelope)
		if env.AppendCertificate == override || env.SeparateCertificate != override {
			t.Fatalf("wrong policy %+v", env)
		}
	}
}

func checkPixels(t *testing.T, preview, signed []byte) {
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		t.Skip("Poppler unavailable")
	}
	raster := func(body []byte) []byte {
		cmd := exec.Command("pdftoppm", "-singlefile", "-r", "144", "-png", "-")
		cmd.Stdin = bytes.NewReader(body)
		raw, err := cmd.Output()
		if err != nil || len(raw) == 0 {
			t.Fatal("raster", err)
		}
		return raw
	}
	before, after := raster(preview), raster(signed)
	if !bytes.Equal(before, after) {
		t.Fatal("review differs from sealed page")
	}
	page, err := png.Decode(bytes.NewReader(after))
	if err != nil {
		t.Fatal(err)
	}
	w, h := page.Bounds().Dx(), page.Bounds().Dy()
	for i := 0; i < 5; i++ {
		top := int((.25 + .12*float64(i)) * float64(h))
		bottom := top + int(.06*float64(h))
		ink := image.Rectangle{}
		for y := top - h/22; y < bottom+h/22; y++ {
			for x := 0; x < w; x++ {
				r, _, _, _ := page.At(x, y).RGBA()
				if r < 0xf000 {
					ink = ink.Union(image.Rect(x, y, x+1, y+1))
				}
			}
		}
		box := image.Rect(w/10-1, top-1, 3*w/10+1, bottom+2)
		if ink.Empty() || !ink.In(box) {
			t.Fatalf("field %d ink %v outside %v", i, ink, box)
		}
	}
}

// Compare both the embedded RGB plane and the transparency mask, without
// depending on the compression or resampling used by a particular viewer.
func checkDrawing(t *testing.T, body []byte) {
	if _, err := exec.LookPath("pdfimages"); err != nil {
		t.Skip("Poppler unavailable")
	}
	prefix := filepath.Join(t.TempDir(), "ink")
	cmd := exec.Command("pdfimages", "-png", "-", prefix)
	cmd.Stdin = bytes.NewReader(body)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	decode := func(raw []byte) image.Image {
		im, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		return im
	}
	read := func(name string) image.Image {
		raw, err := os.ReadFile(prefix + name)
		if err != nil {
			t.Fatal(err)
		}
		return decode(raw)
	}
	original, _ := drawnSignatureImage(drawnSignatureFixture(t))
	want, rgb, mask := decode(original), read("-000.png"), read("-001.png")
	if want.Bounds() != rgb.Bounds() || want.Bounds() != mask.Bounds() {
		t.Fatal("drawing resized")
	}
	for y := 0; y < want.Bounds().Dy(); y++ {
		for x := 0; x < want.Bounds().Dx(); x++ {
			r, g, b, a := want.At(x, y).RGBA()
			rr, gg, bb, _ := rgb.At(x, y).RGBA()
			aa, _, _, _ := mask.At(x, y).RGBA()
			if a != aa || a != 0 && (r != rr || g != gg || b != bb) {
				t.Fatalf("drawing changed at (%d,%d)", x, y)
			}
		}
	}
}

func TestUpgradePreservesExistingCompletion(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	files, err := filepath.Glob("migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if filepath.Base(name) == "006_certificates.sql" {
			_, err = db.Exec(`INSERT INTO envelopes(public_id,project_id,source_file_id,source_name,source_sha256,completed_file_id,completed_sha256,audit_file_id,title,status,expires_at,created_at,updated_at)
 VALUES ('old','p',12,'source.pdf','original',31,'sealed',32,'Agreement','completed','','','unchanged')`)
			if err != nil {
				t.Fatal(err)
			}
		}
		sqlBytes, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(string(sqlBytes)); err != nil {
			t.Fatal(err)
		}
	}
	env, err := getEnvelopeRequired(db, "p", 1)
	if err != nil {
		t.Fatal(err)
	}
	if env.CompletedFileID != 31 || env.AuditFileID != 32 || env.CompletedSHA256 != "sealed" || env.UpdatedAt != "unchanged" || env.CertificateFileID != 0 || !env.AppendCertificate || env.SeparateCertificate || env.Status != "completed" {
		t.Fatalf("legacy completion changed %+v", env)
	}
}

func TestSealAndEvidenceWithoutCertificate(t *testing.T) {
	store, env, token, form := signingFixture(t, false, false)
	if rec := signerPost(token, "complete", form); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	done, err := getEnvelopeRequired(globalCtx.AppDB(), env.ProjectID, env.ID)
	if err != nil {
		t.Fatal(err)
	}
	seal, err := loadSealIdentity(globalCtx)
	if err != nil {
		t.Fatal(err)
	}
	if store.uploads != 2 || done.CertificateFileID != 0 || !json.Valid(store.files[done.AuditFileID]) || !verifySealedPDF(store.files[done.CompletedFileID], seal).Intact {
		t.Fatal("missing sealed agreement or evidence")
	}
}

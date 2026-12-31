package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"path/filepath"
	"strings"

	sdk "github.com/apteva/app-sdk"
	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/phpdave11/gofpdf"
	"golang.org/x/text/unicode/norm"
)

func pdfPageCount(body []byte) (int, error) {
	return api.PageCount(bytes.NewReader(body), model.NewDefaultConfiguration())
}

func renderCompletedPDF(source []byte, env *Envelope, recipients []Recipient, values []completionValue, seal *sealIdentity) ([]byte, error) {
	bounds, err := api.Boxes(bytes.NewReader(source), nil, model.NewDefaultConfiguration())
	if err != nil {
		return nil, err
	}
	pages := map[int][]completionValue{}
	for _, v := range values {
		if v.Page < 1 || v.Page > len(bounds) {
			return nil, fmt.Errorf("invalid field page %d", v.Page)
		}
		if v.ValueText != "" {
			pages[v.Page] = append(pages[v.Page], v)
		}
	}
	watermarks := map[int]*model.Watermark{}
	for n, fields := range pages {
		// pdf.js places fields in the visible, rotated crop box.
		box := bounds[n-1]
		dim := box.CropBox().Dimensions()
		if box.Rot%180 != 0 {
			dim.Width, dim.Height = dim.Height, dim.Width
		}
		wm, err := fieldLayer(dim, fields)
		if err != nil {
			return nil, err
		}
		watermarks[n] = wm
	}
	stamped := source
	if len(watermarks) > 0 {
		var buf bytes.Buffer
		if err := api.AddWatermarksMap(bytes.NewReader(source), &buf, watermarks, model.NewDefaultConfiguration()); err != nil {
			return nil, fmt.Errorf("apply signature fields: %w", err)
		}
		stamped = buf.Bytes()
	}

	if !env.AppendCertificate {
		return stamped, nil
	}
	certificate, err := completionCertificate(env, recipients, seal, "")
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	inputs := []io.ReadSeeker{bytes.NewReader(stamped), bytes.NewReader(certificate)}
	if err := api.MergeRaw(inputs, &out, false, model.NewDefaultConfiguration()); err != nil {
		return nil, fmt.Errorf("append completion certificate: %w", err)
	}
	return out.Bytes(), nil
}

const drawnSignaturePrefix = "data:image/png;base64,"

// maxDrawnSignatureBytes bounds the decoded PNG a signer may submit.
const maxDrawnSignatureBytes = 512 * 1024

// drawnSignatureImage decodes a signing-pad value. Only PNG data URLs
// produced by the signing page's draw pad qualify; anything else is
// treated as typed text.
func drawnSignatureImage(value string) ([]byte, bool) {
	if !strings.HasPrefix(value, drawnSignaturePrefix) {
		return nil, false
	}
	raw, err := base64.StdEncoding.DecodeString(value[len(drawnSignaturePrefix):])
	if err != nil {
		return nil, false
	}
	return raw, true
}

// validateDrawnSignature vets a submitted draw-pad value: bounded size
// and a fully decodable PNG with a bounded pixel count.
func validateDrawnSignature(value string) error {
	raw, ok := drawnSignatureImage(value)
	if !ok {
		return errors.New("drawn signature must be a PNG data URL")
	}
	if len(raw) > maxDrawnSignatureBytes {
		return fmt.Errorf("drawn signature exceeds %d bytes", maxDrawnSignatureBytes)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return errors.New("invalid PNG header")
	}
	if cfg.Width > 4096 || cfg.Height > 4096 || cfg.Width*cfg.Height > 4<<20 {
		return errors.New("drawn signature dimensions too large")
	}
	if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
		return fmt.Errorf("drawn signature is not a valid PNG: %w", err)
	}
	return nil
}

func completionCertificate(env *Envelope, recipients []Recipient, seal *sealIdentity, digest string) ([]byte, error) {
	pdf := gofpdf.New("P", "mm", "A4", "")
	textFonts(pdf)
	pdf.SetTitle("Completion certificate - "+env.Title, true)
	pdf.SetAuthor("Apteva Signatures", true)
	pdf.AddPage()
	pdf.SetMargins(18, 18, 18)
	pdf.SetFont("Go", "B", 20)
	pdf.CellFormat(0, 12, "Completion certificate", "", 1, "L", false, 0, "")
	pdf.SetFont("Go", "", 11)
	pdf.SetTextColor(55, 65, 81)
	summary := "This page records the electronic signatures collected through Apteva Signatures."
	if seal == nil {
		summary = "Preview only. This agreement is pending completion and has not been sealed."
	}
	pdf.MultiCell(0, 7, summary, "", "L", false)
	pdf.Ln(5)
	pdf.SetTextColor(17, 24, 39)
	certificateRow(pdf, "Envelope", env.PublicID)
	certificateRow(pdf, "Document", env.Title)
	certificateRow(pdf, "Original file", env.SourceName)
	certificateRow(pdf, "Original SHA-256", env.SourceSHA256)
	certificateRow(pdf, "Sent", env.SentAt)
	completed := env.CompletedAt
	if seal == nil {
		completed = "Pending final confirmation"
	} else if completed == "" {
		completed = nowUTC()
	}
	certificateRow(pdf, "Completed", completed)
	if digest != "" {
		certificateRow(pdf, "Signed SHA-256", digest)
	}
	if env.DocsDocumentID > 0 {
		certificateRow(pdf, "Documents ID", fmt.Sprint(env.DocsDocumentID))
	}
	pdf.Ln(5)
	pdf.SetFont("Go", "B", 13)
	pdf.CellFormat(0, 9, "Recipients", "", 1, "L", false, 0, "")
	for _, recipient := range recipients {
		pdf.SetFont("Go", "B", 10)
		pdf.MultiCell(0, 7, norm.NFC.String(recipient.Name), "", "L", false)
		pdf.SetFont("Go", "", 10)
		line := recipient.Role + " - " + recipient.Status
		if recipient.CompletedAt != "" {
			line += " at " + recipient.CompletedAt
		}
		pdf.MultiCell(0, 7, line, "", "L", false)
	}
	if seal != nil {
		pdf.Ln(5)
		pdf.SetFont("Go", "B", 13)
		pdf.CellFormat(0, 9, "Document seal", "", 1, "L", false, 0, "")
		certificateRow(pdf, "Sealed by", seal.Certificate.Subject.CommonName)
		certificateRow(pdf, "Issuer", seal.Certificate.Issuer.CommonName)
		certificateRow(pdf, "Fingerprint", certFingerprint(seal.Certificate))
		pdf.SetFont("Go", "", 9)
		pdf.SetTextColor(55, 65, 81)
		pdf.MultiCell(0, 6, "The completed agreement is digitally sealed. Verify the seal on the signed agreement.", "", "L", false)
		pdf.SetTextColor(17, 24, 39)
	} else {
		certificateRow(pdf, "Document seal", "Pending completion")
	}
	pdf.Ln(7)
	pdf.SetFont("Go", "", 9)
	pdf.SetTextColor(75, 85, 99)
	pdf.MultiCell(0, 6, "This certificate documents an electronic-signature process. It is not a qualified electronic signature, notarization, or legal opinion.", "", "L", false)
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func certificateRow(pdf *gofpdf.Fpdf, label, value string) {
	pdf.SetFont("Go", "B", 10)
	pdf.CellFormat(38, 7, label, "", 0, "L", false, 0, "")
	pdf.SetFont("Go", "", 9)
	pdf.MultiCell(0, 7, norm.NFC.String(value), "", "L", false)
}

func finalizeEnvelope(ctx *sdk.AppCtx, env *Envelope) (*Envelope, error) {
	if ctx == nil || env == nil {
		return nil, fmt.Errorf("finalize: missing context or envelope")
	}
	if env.Status == "completed" {
		return env, nil
	}
	if env.Status != "sent" {
		return nil, errors.New("only sent envelopes may be completed")
	}
	file, source, _, err := sourcePDF(ctx.WithProject(env.ProjectID), env.SourceFileID)
	if err != nil {
		return nil, err
	}
	if got := bytesHash(source); got != env.SourceSHA256 {
		_ = addAudit(ctx.AppDB(), env.ID, env.ProjectID, 0, "finalization.failed", map[string]any{"reason": "source_hash_mismatch"})
		return nil, errors.New("source PDF changed after the envelope was created")
	}
	recipients, err := listRecipients(ctx.AppDB(), env.ProjectID, env.ID)
	if err != nil {
		return nil, err
	}
	for _, recipient := range recipients {
		if recipient.Status != "signed" && recipient.Status != "approved" {
			return nil, errors.New("not every recipient has completed")
		}
	}
	values, err := loadCompletionValues(ctx.AppDB(), env.ProjectID, env.ID)
	if err != nil {
		return nil, err
	}
	seal, err := loadSealIdentity(ctx)
	if err != nil {
		_ = addAudit(ctx.AppDB(), env.ID, env.ProjectID, 0, "finalization.failed", map[string]any{"error": err.Error()})
		return nil, err
	}
	snapshot := *env
	snapshot.CompletedAt = nowUTC()
	env = &snapshot
	stampedPDF, err := renderCompletedPDF(source, env, recipients, values, seal)
	if err != nil {
		_ = addAudit(ctx.AppDB(), env.ID, env.ProjectID, 0, "finalization.failed", map[string]any{"error": err.Error()})
		return nil, err
	}
	completedPDF, err := sealPDF(stampedPDF, seal, sealDetails{
		SignerName: seal.Certificate.Subject.CommonName,
		Reason:     "All recipients completed envelope " + env.PublicID,
		TSAURL:     timestampURL(ctx),
	})
	if err != nil {
		_ = addAudit(ctx.AppDB(), env.ID, env.ProjectID, 0, "finalization.failed", map[string]any{"error": err.Error()})
		return nil, err
	}
	completedHash := bytesHash(completedPDF)
	audit, err := listAudit(ctx.AppDB(), env.ProjectID, env.ID)
	if err != nil {
		return nil, err
	}
	evidenceEnvelope := *env
	evidenceEnvelope.Status = "completed"
	folder := outputFolder(ctx) + env.PublicID + "/"
	baseName := safeFilename(strings.TrimSuffix(file.Name, filepath.Ext(file.Name)))
	if baseName == "" {
		baseName = "document"
	}
	var certificate StorageUpload
	if env.SeparateCertificate {
		body, err := completionCertificate(env, recipients, seal, completedHash)
		if err != nil {
			return nil, err
		}
		certificate, err = storageUpload(ctx.WithProject(env.ProjectID), baseName+"-certificate.pdf", folder, "application/pdf", body)
		if err != nil {
			return nil, err
		}
		evidenceEnvelope.CertificateFileID = certificate.ID
	}
	completed, err := storageUpload(ctx.WithProject(env.ProjectID), baseName+"-signed.pdf", folder, "application/pdf", completedPDF)
	if err != nil {
		return nil, err
	}
	evidenceEnvelope.CompletedFileID = completed.ID
	evidenceEnvelope.CompletedSHA256 = completedHash
	// Drawn signatures are large PNG data URLs; the evidence JSON
	// records their hash instead of megabytes of base64. The image
	// itself is preserved inside the completed PDF.
	auditValues := make([]completionValue, len(values))
	copy(auditValues, values)
	for i := range auditValues {
		if raw, ok := drawnSignatureImage(auditValues[i].ValueText); ok && auditValues[i].FieldType == "signature" {
			auditValues[i].ValueText = "drawn-signature-png sha256:" + bytesHash(raw)
		}
	}
	auditBody, err := json.MarshalIndent(map[string]any{
		"schema":              "apteva-signatures-evidence/v1",
		"envelope":            &evidenceEnvelope,
		"recipients":          recipients,
		"field_values":        auditValues,
		"events":              audit,
		"completed_sha256":    completedHash,
		"certificate_sha256":  certificate.SHA256,
		"generated_at":        nowUTC(),
		"signature_assurance": "simple_electronic_signature",
		"document_seal": map[string]any{
			"type":               "pdf_certification_signature",
			"sub_filter":         "adbe.pkcs7.detached",
			"doc_mdp":            "no_changes_allowed",
			"digest":             "sha256",
			"certificate_source": seal.Source,
			"subject":            seal.Certificate.Subject.String(),
			"issuer":             seal.Certificate.Issuer.String(),
			"sha256_fingerprint": certFingerprint(seal.Certificate),
			"timestamp_url":      timestampURL(ctx),
		},
		"independent_verification": false,
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	auditUpload, err := storageUpload(ctx.WithProject(env.ProjectID), baseName+"-audit.json", folder, "application/json", auditBody)
	if err != nil {
		return nil, err
	}
	completed.SHA256 = completedHash
	return markEnvelopeCompleted(ctx.AppDB(), env.ProjectID, env.ID, completed, auditUpload, certificate, env.CompletedAt)
}

func safeFilename(value string) string {
	value = strings.TrimSpace(value)
	var b strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

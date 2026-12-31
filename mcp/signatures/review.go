package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
)

// Review never consumes the link, writes evidence or invokes the seal.
// Bind browser confirmation to the values reviewed, including automatic
// dates and any signatures already recorded by other recipients.
func reviewValues(session *SigningSession, name string, submitted map[int64]string) ([]completionValue, string, error) {
	prepared, err := prepareValues(session, name, submitted)
	if err != nil {
		return nil, "", err
	}
	env := session.Envelope
	values, err := loadCompletionValues(globalCtx.AppDB(), env.ProjectID, env.ID)
	if err != nil {
		return nil, "", err
	}
	for _, f := range session.Fields {
		values = append(values, completionValue{Field: f, ValueText: prepared[f.ID]})
	}
	sort.Slice(values, func(i, j int) bool { return values[i].ID < values[j].ID })
	raw, err := json.Marshal([]any{env.SourceSHA256, env.CertificateOptions, name, values})
	if err != nil {
		return nil, "", err
	}
	return values, bytesHash(raw), nil
}

func previewSigning(w http.ResponseWriter, session *SigningSession, values []completionValue, reviewID string) {
	env := session.Envelope
	_, body, _, err := sourcePDF(globalCtx.WithProject(env.ProjectID), env.SourceFileID)
	if err != nil || bytesHash(body) != env.SourceSHA256 {
		http.Error(w, "Unable to verify the original document.", http.StatusConflict)
		return
	}
	var recipients []Recipient
	if env.AppendCertificate {
		recipients, err = listRecipients(globalCtx.AppDB(), env.ProjectID, env.ID)
		if err != nil {
			http.Error(w, "Unable to load recipients.", 500)
			return
		}
		for i := range recipients {
			if recipients[i].CompletedAt == "" {
				recipients[i].Status = "pending"
			}
		}
	}
	pdf, err := renderCompletedPDF(body, &env, recipients, values, nil)
	if err != nil {
		http.Error(w, fmt.Sprintf("Cannot render preview: %v", err), http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", `inline; filename="review.pdf"`)
	w.Header().Set("X-Review-ID", reviewID)
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(pdf)
}

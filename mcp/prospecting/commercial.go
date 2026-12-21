package main

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type reviewOptions struct {
	QualificationMode string `json:"qualification_mode,omitempty"`
	DossierField      string `json:"dossier_field,omitempty"`
}

func reviewArgs(args map[string]any) (reviewOptions, error) {
	o := reviewOptions{stringArg(args, "qualification_mode"), stringArg(args, "dossier_field")}
	if o.QualificationMode != "" && o.QualificationMode != "standard" && o.QualificationMode != "commercial" {
		return o, errors.New("qualification_mode must be standard or commercial")
	}
	if o.DossierField != "" && !dossierKey.MatchString(o.DossierField) {
		return o, errors.New("expected a CRM dossier field ending in _dossier")
	}
	return o, nil
}

var dossierKey = regexp.MustCompile("^[a-zA-Z][a-zA-Z0-9_]{0,90}_dossier$")

type reviewPage struct {
	URL      string   `json:"url"`
	Topics   []string `json:"topics,omitempty"`
	Excerpts []string `json:"excerpts"`
}
type emailCheck struct {
	Syntax      bool   `json:"syntax_ok"`
	Routable    bool   `json:"routable"`
	Disposable  bool   `json:"disposable"`
	Mailbox     string `json:"mailbox_status,omitempty"`
	PublishedAt string `json:"published_at,omitempty"`
	Error       string `json:"error,omitempty"`
}
type relationship struct {
	Checked    bool    `json:"checked"`
	ContactID  int64   `json:"contact_id,omitempty"`
	Status     string  `json:"status,omitempty"`
	CompanyIDs []int64 `json:"company_matches,omitempty"`
	OtherOffer string  `json:"other_offer,omitempty"`
	Reason     string  `json:"reason,omitempty"`
}
type commercialReview struct {
	Excluded      bool         `json:"excluded,omitempty"`
	RunID         int64        `json:"run_id,omitempty"`
	Pages         []reviewPage `json:"pages"`
	Email         emailCheck   `json:"email_check"`
	CRM           relationship `json:"crm"`
	Field         string       `json:"dossier_field,omitempty"`
	NeedsEvidence bool         `json:"needs_evidence,omitempty"`
	Reviewable    bool         `json:"reviewable"`
	CheckedAt     string       `json:"checked_at"`
}

// Match whole words in flattened HTML. Short stems such as "form" and
// "reserv" also occur in "information" and copyright footers.
var topics = []struct {
	name  string
	match *regexp.Regexp
}{
	{"intake", regexp.MustCompile(`(?i)\b(intake|requests?|submit|upload|forms?|send us|attach|provide (your|the)|demande[rs]?|envoyez|envoyer|formulaire|joindre)\b`)},
	{"booking", regexp.MustCompile(`(?i)\b(appointments?|reservations?|book(ing|ings)?|schedule (a|an|your)|rendez-vous|réserver|réservation[s]?|créneau)\b`)},
	{"quotation", regexp.MustCompile(`(?i)\b(quotes?|estimates?|pricing|proposals?|devis|tarifs?|prix)\b`)},
	{"requirements", regexp.MustCompile(`(?i)\b(requir(e|es|ed|ements?)|must|minimum|maximum|deposit|within [0-9]|before (we|you|the)|by appointment only|cancell?ations?|notice|deadline|obligatoire|conditions|acompte|annulation|délai|avant de)\b`)},
	{"services", regexp.MustCompile(`(?i)\b(services?|we offer|we provide|speciali[sz]e[s]?|custom|repairs?|catering|prestations?|réparation|proposons|sur mesure|spécialiste)\b`)},
	{"workflow", regexp.MustCompile(`(?i)\b(process|respond|follow[ -]up|confirm(ation)?|approval|delivery|turnaround|steps|how it works|hours|traitement|répondre|livraison|étapes|heures)\b`)},
}
var splitSentences = regexp.MustCompile("[.!?][ \\t]+|[\\r\\n]+")
var boilerplate = regexp.MustCompile(`(?i)\b(privacy policy|all rights reserved|accept cookies|terms of use|cookie policy|tous droits réservés)\b`)
var specific = regexp.MustCompile(`(?i)\b(we|you|your|us|our|must|please|send|submit|nous|vous|votre|veuillez|[0-9]+)\b`)

func evidenceWindow(line string, at int) string {
	start := max(0, at-95)
	if start > 0 {
		if i := strings.IndexByte(line[start:at], ' '); i >= 0 {
			start += i + 1
		}
	}
	return truncate(strings.ToValidUTF8(line[start:], ""), 325)
}

func commercialPages(pages []webExtractPage, domain string) []reviewPage {
	out := []reviewPage{}
	seen := map[string]bool{}
	for _, p := range pages {
		u := defaultString(p.FinalURL, p.URL)
		_, host := normalizeWebsite(u)
		if host == "" || host != domain || seen[qualificationURLKey(u)] {
			continue
		}
		seen[qualificationURLKey(u)] = true
		page := reviewPage{URL: u, Excerpts: []string{}}
		lines := splitSentences.Split(p.Text+"\n"+p.Description, -1)
		used := map[string]bool{}
		for _, topic := range topics {
			best := ""
			rank := 0
			for _, line := range lines {
				line = compactWhitespace(line)
				if len(line) < 18 {
					continue
				}
				for _, match := range topic.match.FindAllStringIndex(line, 12) {
					quote := evidenceWindow(line, match[0])
					score := 1
					if boilerplate.MatchString(quote) {
						score -= 2
					}
					if len(line) < 400 {
						score++
					}
					score += min(4, len(specific.FindAllString(quote, 4)))
					if score > rank {
						best = quote
						rank = score
					}
				}
			}
			if best != "" {
				page.Topics = append(page.Topics, topic.name)
				if !used[best] {
					page.Excerpts = append(page.Excerpts, best)
					used[best] = true
				}
			}
		}
		if len(page.Excerpts) == 0 {
			if text := compactWhitespace(defaultString(p.Description, p.Text)); text != "" && !boilerplate.MatchString(text) {
				page.Excerpts = append(page.Excerpts, truncate(text, 260))
			}
		}
		out = append(out, page)
	}
	return out
}

func checkEmail(c context.Context, ctx *sdk.AppCtx, email string) emailCheck {
	var out emailCheck
	if normalizeEmail(email) == "" {
		out.Error = "missing or invalid email"
		return out
	}
	d, cancel := context.WithTimeout(c, 12*time.Second)
	defer cancel()
	if err := sdk.CallAppResultContext(d, ctx.PlatformAPI(), "email-checker", "email_check", map[string]any{"email": email, "smtp": false, "provider": "local"}, &out); err != nil {
		out.Error = truncate(err.Error(), 200)
	}
	return out
}
func (e emailCheck) passes() bool { return e.Error == "" && e.Syntax && e.Routable && !e.Disposable }
func prepareReview(c context.Context, ctx *sdk.AppCtx, x *Candidate, pages []webExtractPage, field string) *commercialReview {
	r := &commercialReview{Field: field, CheckedAt: nowUTC(), Pages: commercialPages(pages, x.CompanyDomain), Email: checkEmail(c, ctx, x.Email)}
	for _, p := range pages {
		u := defaultString(p.FinalURL, p.URL)
		_, host := normalizeWebsite(u)
		if host == x.CompanyDomain && x.Email != "" && strings.EqualFold(extractBestEmail([]webExtractPage{p}, host), x.Email) {
			r.Email.PublishedAt = u
			break
		}
	}
	if r.Email.passes() && r.Email.PublishedAt != "" {
		r.CRM, _ = inspectRelationship(c, ctx, x, field, "")
	}
	r.NeedsEvidence = len(r.Pages) < 2
	hasProcess := false
	for _, page := range r.Pages {
		for _, topic := range page.Topics {
			if topic == "intake" || topic == "booking" || topic == "quotation" || topic == "workflow" {
				hasProcess = true
			}
		}
	}
	r.NeedsEvidence = r.NeedsEvidence || !hasProcess
	r.Reviewable = x.Website != "" && x.Eligibility != "ineligible" && !r.NeedsEvidence && r.CRM.Checked && r.CRM.Reason == ""
	return r
}

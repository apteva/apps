package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Only decode fields needed for identity, suppression, relationship and read-back.
// In particular, conversation bodies and notes never become candidate evidence.
type crmRecord struct {
	ID         int64    `json:"id"`
	Company    string   `json:"company"`
	Email      string   `json:"primary_email"`
	Updated    string   `json:"updated_at"`
	Status     string   `json:"status"`
	Tags       []string `json:"tags"`
	Attributes []struct {
		Key   string
		Value any
	} `json:"attributes"`
	Channels []map[string]any `json:"channels"`
}

func (r crmRecord) attr(key string) any {
	for _, a := range r.Attributes {
		if a.Key == key {
			return a.Value
		}
	}
	return nil
}
func (r crmRecord) matches(email string) bool {
	if strings.EqualFold(r.Email, email) {
		return true
	}
	for _, ch := range r.Channels {
		if ch["kind"] == "email" && strings.EqualFold(stringArg(ch, "value"), email) {
			return true
		}
	}
	return false
}

type recordState struct {
	Found         *bool                               `json:"found"`
	Contact       crmRecord                           `json:"contact"`
	Conversations []struct{ Status string }           `json:"conversations"`
	Opportunities []struct{ Status string }           `json:"opportunities"`
	Info          map[string]struct{ Truncated bool } `json:"collection_info"`
	Lists         []struct {
		ID   int64
		Slug string
	} `json:"lists"`
}

func (s recordState) blockReason(field, allowed string) string {
	c := s.Contact
	if c.Status != "" && c.Status != "active" && c.Status != "lead" && c.Status != "prospect" {
		return "CRM status: " + c.Status
	}
	for _, tag := range c.Tags {
		switch strings.ToLower(tag) {
		case "client", "customer", "opted_out", "unsubscribed", "do_not_contact", "suppressed", "dnc":
			return "CRM tag: " + tag
		}
	}
	for _, a := range c.Attributes {
		v := strings.ToLower(fmt.Sprint(a.Value))
		switch a.Key {
		case "is_client", "is_customer", "opted_out", "do_not_contact", "suppressed", "unsubscribed":
			if v == "true" || v == "yes" || v == "1" {
				return "CRM flag: " + a.Key
			}
		case "relationship", "customer_status", "lifecycle_stage", "contact_type", "relationship_status":
			if v == "client" || v == "customer" || v == "active_client" {
				return "existing client"
			}
		}
	}
	for _, ch := range c.Channels {
		states, _ := ch["deliverability"].([]any)
		for _, v := range states {
			d, _ := v.(map[string]any)
			if d["suppressed"] == true || d["quarantined"] == true || d["messageable"] == false {
				return "CRM channel suppressed or unavailable"
			}
		}
	}
	for _, v := range s.Conversations {
		if v.Status == "open" || v.Status == "pending" {
			return "open conversation"
		}
	}
	for _, v := range s.Opportunities {
		if v.Status == "won" {
			return "existing client"
		}
	}
	if s.Info["conversations"].Truncated || s.Info["opportunities"].Truncated {
		return "CRM history incomplete"
	}
	if old := c.attr(field); field != "" && old != nil && old != "" && old != allowed {
		return "existing offer dossier"
	}
	return ""
}

func crmCall(c context.Context, ctx *sdk.AppCtx, tool string, args map[string]any, out any) error {
	if err := sdk.CallAppResultContext(c, ctx.PlatformAPI(), "crm", tool, args, out); err != nil {
		return fmt.Errorf("%s: %w", tool, err)
	}
	return nil
}

func inspectRelationship(c context.Context, ctx *sdk.AppCtx, x *Candidate, field, allowed string) (relationship, crmRecord) {
	d, cancel := context.WithTimeout(c, 25*time.Second)
	defer cancel()
	var s recordState
	r := relationship{}
	failed := func(reason string) (relationship, crmRecord) { r.Reason = truncate(reason, 240); return r, s.Contact }
	if err := crmCall(d, ctx, "contacts_get_context", map[string]any{"email": x.Email, "activity_limit": 1, "conversation_limit": 50, "opportunity_limit": 50}, &s); err != nil {
		return failed(err.Error())
	}
	if s.Found == nil || *s.Found != (s.Contact.ID > 0) {
		return failed("invalid CRM lookup")
	}
	r.ContactID = s.Contact.ID
	r.Status = s.Contact.Status
	if x.CRMContactID != nil && *x.CRMContactID != r.ContactID {
		return failed("linked CRM contact differs from email owner")
	}
	if *s.Found {
		if !s.Contact.matches(x.Email) {
			return failed("CRM email mismatch")
		}
		if offer, ok := s.Contact.attr("offer_key").(string); ok {
			r.OtherOffer = offer
		}
		if reason := s.blockReason(field, allowed); reason != "" {
			r.Checked = true
			return failed(reason)
		}
	}
	var search struct {
		Contacts []crmRecord
		Total    *int
	}
	if err := crmCall(d, ctx, "contacts_search", map[string]any{"q": x.CompanyName, "limit": 50}, &search); err != nil {
		return failed(err.Error())
	}
	if search.Total == nil || *search.Total > len(search.Contacts) {
		return failed("incomplete CRM company lookup")
	}
	r.Checked = true
	for _, other := range search.Contacts {
		if other.ID != r.ContactID && strings.EqualFold(compactWhitespace(other.Company), compactWhitespace(x.CompanyName)) {
			r.CompanyIDs = append(r.CompanyIDs, other.ID)
		}
	}
	if len(r.CompanyIDs) > 0 {
		r.Reason = "possible duplicate company; review CRM matches"
	}
	return r, s.Contact
}

func reviewedAttributes(x *Candidate, args map[string]any) (string, map[string]any, error) {
	field := stringArg(args, "dossier_field")
	if !dossierKey.MatchString(field) {
		return "", nil, errors.New("dossier_field must name an offer-specific _dossier field")
	}
	var d map[string]any
	if err := json.Unmarshal([]byte(mustJSON(args["dossier"])), &d); err != nil || len(d) == 0 {
		return "", nil, errors.New("completed dossier object required")
	}
	score, ok := args["ai_score"]
	n := int64Arg(args, "ai_score")
	threshold := intArg(args, "minimum_score", 70)
	if !ok || mustJSON(score) != mustJSON(n) || n < int64(threshold) || threshold < 1 || n > 100 {
		return "", nil, errors.New("integer ai_score must meet minimum_score and be at most 100")
	}
	if existing, ok := d["score"]; ok && mustJSON(existing) != mustJSON(n) {
		return "", nil, errors.New("dossier score differs from ai_score")
	}
	parts, _ := d["score_breakdown"].([]any)
	total := 0
	if len(parts) != 5 {
		return "", nil, errors.New("score_breakdown requires five numbers")
	}
	for i, maxScore := range []int{25, 25, 20, 20, 10} {
		v, ok := parts[i].(float64)
		if !ok || v != float64(int(v)) || v < 0 || int(v) > maxScore {
			return "", nil, errors.New("invalid score component")
		}
		total += int(v)
	}
	if int64(total) != n {
		return "", nil, errors.New("score_breakdown must sum to ai_score")
	}
	for _, key := range []string{"date", "campaign_key", "brand_key", "offer_key", "market", "country_code", "language", "industry", "location", "observation", "solution", "expected_outcome", "hook", "discovery_question", "evidence_confidence"} {
		if stringArg(d, key) == "" {
			return "", nil, fmt.Errorf("missing dossier.%s", key)
		}
	}
	if d["assumptions"] == nil {
		return "", nil, errors.New("state dossier assumptions explicitly, using [] if none")
	}
	if _, err := time.Parse(time.DateOnly, stringArg(d, "date")); err != nil {
		return "", nil, errors.New("invalid dossier date")
	}
	if d["evidence_confidence"] != "medium" && d["evidence_confidence"] != "high" {
		return "", nil, errors.New("medium or high evidence_confidence required")
	}
	if x.Commercial == nil || !x.Commercial.Reviewable || !x.Commercial.Email.passes() || x.Commercial.Email.PublishedAt == "" || (x.Commercial.Field != "" && x.Commercial.Field != field) {
		return "", nil, errors.New("fresh commercial qualification for this offer required")
	}
	evidence := stringSliceArg(d, "evidence")
	if len(evidence) == 0 {
		return "", nil, errors.New("first-party evidence URLs required")
	}
	for _, u := range evidence {
		found := false
		for _, p := range x.Commercial.Pages {
			if p.URL == u {
				found = true
				break
			}
		}
		if !found {
			return "", nil, errors.New("evidence URL missing from commercial review")
		}
	}
	d["company"] = x.CompanyName
	d["email"] = x.Email
	d["phone"] = x.Phone
	d["status"] = "solution_ready"
	d["score"] = n
	d["email_check"] = x.Commercial.Email
	d["decision_maker"] = defaultString(x.PersonDisplayName, "unknown")
	if args["run_id"] != nil && int64Arg(args, "run_id") != x.Commercial.RunID {
		return "", nil, errors.New("commercial review belongs to a different run")
	}
	d["source"] = map[string]any{"profile_id": x.ProfileID, "candidate_id": x.ID, "run_id": x.Commercial.RunID}
	attrs := map[string]any{field: mustJSON(d), "website": x.Website, "market_key": defaultString(stringArg(d, "market_key"), stringArg(d, "market")), "evidence_urls": strings.Join(evidence, "\n"), "opportunity_score": n, "research_status": "solution_ready", "solution_ready_at": d["date"], "email_verified_at": d["date"], "email_verification_provider": "local", "email_verification_status": "unknown"}
	for _, k := range []string{"campaign_key", "brand_key", "offer_key", "country_code", "language", "industry", "evidence_confidence"} {
		attrs[k] = d[k]
	}
	return field, attrs, nil
}

func resolveLists(c context.Context, ctx *sdk.AppCtx, args map[string]any) ([]int64, error) {
	ids := []int64{}
	if v, ok := args["list_ids"]; ok {
		var raw []any
		if json.Unmarshal([]byte(mustJSON(v)), &raw) != nil || len(raw) > 20 {
			return nil, errors.New("list_ids must be an array of up to 20 IDs or slugs")
		}
		for _, item := range raw {
			key := map[string]any{"id": item}
			id := int64Arg(key, "id")
			if _, str := item.(string); !str && mustJSON(item) != mustJSON(id) {
				return nil, errors.New("list ID must be an integer")
			}
			if id <= 0 {
				slug, ok := item.(string)
				if !ok || slug == "" {
					return nil, errors.New("invalid list ID")
				}
				var out struct{ List struct{ ID int64 } }
				if err := crmCall(c, ctx, "lists_get", map[string]any{"slug": slug}, &out); err != nil {
					return nil, err
				}
				id = out.List.ID
				if id <= 0 {
					return nil, errors.New("CRM list not found")
				}
			}
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func verifiedRecord(state recordState, id int64, email string, attrs map[string]any) bool {
	if state.Contact.ID != id || !state.Contact.matches(email) {
		return false
	}
	for k, v := range attrs {
		if mustJSON(state.Contact.attr(k)) != mustJSON(v) {
			return false
		}
	}
	return true
}
func acceptReviewed(ctx *sdk.AppCtx, args map[string]any) (map[string]any, error) {
	c, cancel := context.WithTimeout(context.Background(), 80*time.Second)
	defer cancel()
	id := int64Arg(args, "id")
	x, err := getCandidate(ctx.AppDB(), ctx.CurrentProject(), id)
	if err != nil {
		return nil, err
	}
	if x == nil || x.Status == "rejected" || x.Eligibility == "ineligible" {
		return nil, errors.New("candidate unavailable or rejected")
	}
	field, attrs, err := reviewedAttributes(x, args)
	if err != nil {
		return nil, err
	}
	blocked, err := isExcluded(ctx.AppDB(), ctx.CurrentProject(), candidateInput{CompanyName: x.CompanyName, CompanyDomain: x.CompanyDomain, Email: x.Email, Phone: x.Phone})
	if err != nil {
		return nil, err
	}
	if blocked {
		return nil, errors.New("candidate excluded")
	}
	ids, err := resolveLists(c, ctx, args)
	if err != nil {
		return nil, err
	}
	relation, record := inspectRelationship(c, ctx, x, field, attrs[field].(string))
	if !relation.Checked || relation.Reason != "" {
		return nil, errors.New(relation.Reason)
	}
	created := false
	if record.ID == 0 {
		var out crmUpsertOutput
		if err := crmCall(c, ctx, "contacts_upsert_by_channel", map[string]any{"kind": "email", "value": x.Email, "source": "prospecting", "defaults": map[string]any{"display_name": defaultString(x.PersonDisplayName, x.CompanyName), "company": x.CompanyName, "first_name": x.PersonFirstName, "last_name": x.PersonLastName, "job_title": x.JobTitle, "tags": []string{"prospecting"}}}, &out); err != nil {
			return nil, err
		}
		created = out.WasCreated
		relation, record = inspectRelationship(c, ctx, x, field, attrs[field].(string))
		if !relation.Checked || relation.Reason != "" || record.ID == 0 || out.Contact.ID != record.ID {
			return nil, fmt.Errorf("CRM identity verification failed: %s", relation.Reason)
		}
	}
	if relation.OtherOffer != "" && relation.OtherOffer != attrs["offer_key"] {
		attrs = map[string]any{field: attrs[field]}
	}
	cid := record.ID
	state := recordState{Contact: record}
	for attempt := 0; attempt < 2 && !verifiedRecord(state, cid, x.Email, attrs); attempt++ {
		record = state.Contact
		if current, ok := record.attr("offer_key").(string); ok && current != "" && len(attrs) > 1 && current != attrs["offer_key"] {
			return nil, errors.New("CRM offer changed during verification")
		}
		if record.Updated == "" || record.ID != cid || !record.matches(x.Email) || state.blockReason(field, attrs[field].(string)) != "" {
			return nil, errors.New("CRM record changed or is not writable")
		}
		patch := map[string]any{"expected_updated_at": record.Updated}
		changes := []any{}
		for k, v := range attrs {
			changes = append(changes, map[string]any{"key": k, "value": v, "source": "prospecting"})
		}
		patch["attributes"] = changes
		if len(attrs) > 1 && boolArg(args, "collect_public_business_phones", false) && strings.HasPrefix(x.Phone, "+") {
			var owner recordState
			if err := crmCall(c, ctx, "contacts_get", map[string]any{"phone": x.Phone}, &owner); err != nil {
				return nil, err
			}
			if owner.Found != nil && !*owner.Found && len(record.Channels) > 0 {
				patch["channels"] = append(record.Channels, map[string]any{"kind": "phone", "value": x.Phone, "label": "Public business line"})
			}
		}
		var out map[string]any
		if err := crmCall(c, ctx, "contacts_update", map[string]any{"id": cid, "patch": patch, "source": "prospecting"}, &out); err != nil {
			return nil, err
		}
		state = recordState{}
		if err := crmCall(c, ctx, "contacts_get", map[string]any{"id": cid}, &state); err != nil {
			return nil, err
		}
	}
	if !verifiedRecord(state, cid, x.Email, attrs) || state.blockReason(field, attrs[field].(string)) != "" {
		return nil, errors.New("CRM verification failed; no list assignment")
	}
	latest, err := getCandidate(ctx.AppDB(), ctx.CurrentProject(), id)
	if err != nil {
		return nil, err
	}
	if latest == nil || latest.EditRevision != x.EditRevision || latest.Status != x.Status {
		return nil, errors.New("candidate changed during verification; no list assignment")
	}
	for _, listID := range ids {
		var out map[string]any
		if err := crmCall(c, ctx, "lists_add_contact", map[string]any{"contact_id": cid, "list_id": listID, "source": "prospecting"}, &out); err != nil {
			return nil, err
		}
	}
	if len(ids) > 0 {
		var memberships recordState
		if err := crmCall(c, ctx, "lists_membership", map[string]any{"contact_id": cid}, &memberships); err != nil {
			return nil, err
		}
		for _, wanted := range ids {
			found := false
			for _, l := range memberships.Lists {
				if l.ID == wanted {
					found = true
					break
				}
			}
			if !found {
				return nil, fmt.Errorf("CRM membership not verified for list %d", wanted)
			}
		}
	}
	_, err = saveHandoffMode(ctx.AppDB(), ctx.CurrentProject(), id, cid, "email", x.Email, created, "", true, &x.EditRevision)
	if err != nil {
		return nil, err
	}
	if x.Status != "accepted" {
		ctx.EmitWithProject("prospecting.candidate.accepted", ctx.CurrentProject(), map[string]any{"candidate_id": id, "crm_contact_id": cid, "was_created": created})
	}
	return map[string]any{"id": id, "crm_contact_id": cid, "verified": true, "was_created": created, "list_ids": ids}, nil
}

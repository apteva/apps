package main

// Importing from Mailchimp. Everything that knows Mailchimp lives here.
//
//   - Each audience becomes a list, matched by name and created when missing.
//   - Each member becomes a contact on that list: email, first and last
//     name, phone and company from the merge fields, Mailchimp tags as tags.
//   - Unsubscribed members are imported as unsubscribed and cleaned members
//     as hard bounced, in CRM and in Messaging's suppression list, so they
//     are never messageable. An import never makes an address messageable
//     again: a member who resubscribed in Mailchimp stays unsubscribed in CRM
//     and is listed as skipped.
//
// Not imported: pending (never confirmed), transactional and archived
// members, campaigns, reports, segments and other merge fields. Nothing is
// written to Mailchimp.

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

const (
	mailchimpSource = "mailchimp"
	mailchimpRole   = "mailchimp_source"
	mailchimpPage   = 1000
	mailchimpWeb    = "https://admin.mailchimp.com"
)

type mailchimpAudience struct {
	ID    string `json:"id"`
	WebID int64  `json:"web_id"`
	Name  string `json:"name"`
}

type mailchimpMember struct {
	ID           string         `json:"id"` // the subscriber hash: the same in every audience
	WebID        int64          `json:"web_id"`
	EmailAddress string         `json:"email_address"`
	Status       string         `json:"status"`
	MergeFields  map[string]any `json:"merge_fields"`
	Tags         []struct {
		Name string `json:"name"`
	} `json:"tags"`
}

func mailchimpImportSource() sdk.ImportSource {
	return sdk.ImportSource{Source: mailchimpSource, Role: mailchimpRole, Run: importMailchimp}
}

func mailchimpAudiences(ctx context.Context, run *sdk.ImportRun) ([]mailchimpAudience, error) {
	var all []mailchimpAudience
	for offset := 0; ; offset += mailchimpPage {
		var page struct {
			Lists      []mailchimpAudience `json:"lists"`
			TotalItems int                 `json:"total_items"`
		}
		if err := run.Call(ctx, "list_audiences", map[string]any{"count": mailchimpPage, "offset": offset}, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Lists...)
		if len(page.Lists) == 0 || len(all) >= page.TotalItems {
			return all, nil
		}
	}
}

func importMailchimp(ctx context.Context, run *sdk.ImportRun) error {
	audiences, err := mailchimpAudiences(ctx, run)
	if err != nil {
		return err
	}
	m := &mailchimpImport{run: run, pid: run.ProjectID()}
	for _, audience := range audiences {
		if err := m.importAudience(ctx, audience); err != nil {
			return err
		}
	}
	return nil
}

type mailchimpImport struct {
	run   *sdk.ImportRun
	pid   string
	total int
}

func (m *mailchimpImport) report(id, title string, err error) {
	if skip, ok := err.(errImportSkip); ok {
		m.run.Skipped(id, title, skip.reason)
		return
	}
	m.run.Failed(id, title, err)
}

func (m *mailchimpImport) importAudience(ctx context.Context, audience mailchimpAudience) error {
	id := "audience:" + audience.ID
	name := strings.TrimSpace(audience.Name)
	m.run.Progress(name)
	hash := sdk.ImportHash(name)
	item, err := m.run.Lookup(id, hash)
	if err != nil {
		return err
	}
	db := m.run.App().AppDB()
	var listID int64
	if m.run.Preview() {
		if item.Changed {
			m.run.WouldWrite(item.LocalID != "")
		} else {
			m.run.Unchanged()
		}
	} else {
		ref := externalRef{Source: mailchimpSource, ExternalID: id, URL: fmt.Sprintf("%s/lists/members?id=%d", mailchimpWeb, audience.WebID)}
		listID, err = importList(db, m.pid, item.LocalID, name, ref)
		if err != nil {
			// Without its list no member of the audience can be imported.
			m.report(id, name, err)
			return nil
		}
		if !item.Changed && item.LocalID == strconv.FormatInt(listID, 10) {
			m.run.Unchanged()
		} else if err := m.run.Record(nil, id, strconv.FormatInt(listID, 10), hash); err != nil {
			return err
		}
	}
	for offset := 0; ; offset += mailchimpPage {
		if err := ctx.Err(); err != nil {
			return err
		}
		var page struct {
			Members    []mailchimpMember `json:"members"`
			TotalItems int               `json:"total_items"`
		}
		if err := m.run.Call(ctx, "list_members", map[string]any{"list_id": audience.ID, "count": mailchimpPage, "offset": offset}, &page); err != nil {
			return err
		}
		if offset == 0 {
			m.total += 1 + page.TotalItems
			m.run.SetTotal(m.total)
		}
		for _, member := range page.Members {
			if err := m.importMember(ctx, audience, listID, member); err != nil {
				return err
			}
		}
		if len(page.Members) == 0 || offset+len(page.Members) >= page.TotalItems {
			return nil
		}
	}
}

func mergeField(fields map[string]any, names ...string) string {
	for _, name := range names {
		if v, ok := fields[name].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (member mailchimpMember) contact(audience mailchimpAudience) importedContact {
	c := importedContact{
		Source:     mailchimpSource,
		ExternalID: "member:" + audience.ID + "/" + member.ID,
		URL:        fmt.Sprintf("%s/lists/members/view?id=%d", mailchimpWeb, member.WebID),
		FirstName:  mergeField(member.MergeFields, "FNAME", "FIRSTNAME"),
		LastName:   mergeField(member.MergeFields, "LNAME", "LASTNAME"),
		Company:    mergeField(member.MergeFields, "COMPANY", "MMERGE3"),
		Emails:     []string{member.EmailAddress},
	}
	if phone := mergeField(member.MergeFields, "PHONE"); phone != "" {
		c.Phones = []string{phone}
	}
	for _, tag := range member.Tags {
		c.Tags = append(c.Tags, tag.Name)
	}
	return c
}

func (m *mailchimpImport) importMember(ctx context.Context, audience mailchimpAudience, listID int64, member mailchimpMember) error {
	c := member.contact(audience)
	id := c.ExternalID
	title := member.EmailAddress
	status := strings.ToLower(member.Status)
	switch status {
	case "subscribed", "unsubscribed", "cleaned":
	case "pending":
		m.run.Skipped(id, title, "pending: never confirmed the subscription")
		return nil
	case "transactional":
		m.run.Skipped(id, title, "transactional contact, not on the audience")
		return nil
	case "archived":
		m.run.Skipped(id, title, "archived in Mailchimp")
		return nil
	default:
		m.run.Skipped(id, title, fmt.Sprintf("status %q", member.Status))
		return nil
	}
	if strings.TrimSpace(member.EmailAddress) == "" {
		m.run.Skipped(id, title, "no email address")
		return nil
	}
	m.run.Progress(title)
	db := m.run.App().AppDB()
	if status == "subscribed" && importedEmailBlocked(db, m.pid, member.EmailAddress) {
		m.run.Skipped(id, title, "resubscribed in Mailchimp; left unsubscribed in CRM")
		return nil
	}
	hash := sdk.ImportHash(c.FirstName, c.LastName, c.Company, strings.Join(c.Phones, ","), strings.Join(c.Tags, ","), status)
	item, err := m.run.Lookup(id, hash)
	if err != nil {
		return err
	}
	if m.run.Preview() {
		if !item.Changed {
			m.run.Unchanged()
		} else if existing, err := previewContact(db, m.pid, item.LocalID, c); err != nil {
			m.report(id, title, err)
		} else {
			m.run.WouldWrite(existing)
		}
		return nil
	}
	if !item.Changed {
		m.run.Unchanged()
		return nil
	}
	if listID == 0 {
		m.run.Failed(id, title, fmt.Errorf("audience %q was not imported", audience.Name))
		return nil
	}
	contactID, err := importContact(db, m.pid, item.LocalID, c)
	if err != nil {
		m.report(id, title, err)
		return nil
	}
	if err := addImportedListMember(db, m.pid, listID, contactID, importSource(mailchimpSource)); err != nil {
		m.run.Failed(id, title, err)
		return nil
	}
	if status != "subscribed" {
		if err := m.blockEmail(contactID, member.EmailAddress, status); err != nil {
			// Not recorded: the next run tries again.
			m.run.Failed(id, title, err)
			return nil
		}
	}
	return m.run.Record(nil, id, strconv.FormatInt(contactID, 10), hash)
}

// blockEmail keeps an unsubscribed or cleaned member from being messaged:
// CRM's delivery status, and Messaging's suppression list when CRM has a
// Messaging app bound.
func (m *mailchimpImport) blockEmail(contactID int64, email, status string) error {
	crmStatus, reason := "unsubscribed", "unsubscribe (Mailchimp import)"
	if status == "cleaned" {
		crmStatus, reason = "hard_bounced", "hard-bounce (cleaned in Mailchimp)"
	}
	address, err := markImportedEmailUndeliverable(m.run.App().AppDB(), m.pid, contactID, email, crmStatus, reason)
	if err != nil || address == "" {
		return err
	}
	ctx := m.run.App()
	if messagingBound(ctx) == nil {
		return nil
	}
	var added map[string]any
	if err := callMessagingTool(ctx, "suppression_add", map[string]any{
		"_project_id": m.pid, "channel": "email", "kind": "address", "address": address,
		"direction": "outbound", "reason": reason, "source": "crm",
	}, &added); err != nil {
		return fmt.Errorf("Messaging did not add %s to its suppression list: %w", address, err)
	}
	return nil
}

package main

// Importing from Pipedrive. Everything that knows Pipedrive lives here.
//
//   - Pipelines and stages come first, matched by name and created when
//     missing. A new pipeline gets Pipedrive's stages followed by Won and Lost.
//   - Persons become contacts: every email and phone as a channel, the
//     organization's name as the company.
//   - Deals become opportunities on their person's contact. An open deal goes
//     to its Pipedrive stage; a won or lost deal to the pipeline's Won or Lost
//     stage, because a CRM stage holds one kind of deal (open, won or lost).
//     The Pipedrive stage's name is kept on the opportunity's reference.
//   - Notes and activities become timeline entries on the person's contact
//     (or the deal's contact): calls and meetings as such, everything else as
//     a note.
//
// Not imported: deals with no person, deleted deals and persons,
// organizations as records of their own, products, files, custom fields.
// Nothing is written to Pipedrive.

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	pipedriveSource = "pipedrive"
	pipedriveRole   = "pipedrive_source"
	pipedrivePage   = 500
	pipedriveWeb    = "https://app.pipedrive.com"
)

// pipedriveRef decodes a field Pipedrive returns either as an id or as an
// object {"value": id, "name": ...}.
type pipedriveRef struct {
	ID   int64
	Name string
}

func (r *pipedriveRef) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		return nil
	}
	var id int64
	if json.Unmarshal(raw, &id) == nil {
		r.ID = id
		return nil
	}
	var obj struct {
		Value json.RawMessage `json:"value"`
		Name  string          `json:"name"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil
	}
	r.Name = obj.Name
	_ = json.Unmarshal(obj.Value, &r.ID)
	return nil
}

type pipedriveValue struct {
	Value   string `json:"value"`
	Primary bool   `json:"primary"`
}

type pipedrivePerson struct {
	ID         int64            `json:"id"`
	Name       string           `json:"name"`
	FirstName  string           `json:"first_name"`
	LastName   string           `json:"last_name"`
	OrgName    string           `json:"org_name"`
	Org        pipedriveRef     `json:"org_id"`
	Emails     []pipedriveValue `json:"email"`
	Phones     []pipedriveValue `json:"phone"`
	UpdateTime string           `json:"update_time"`
	Active     *bool            `json:"active_flag"`
}

type pipedrivePipeline struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Active *bool  `json:"active"`
}

type pipedriveStage struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	PipelineID int64  `json:"pipeline_id"`
	OrderNr    int    `json:"order_nr"`
	Active     *bool  `json:"active_flag"`
}

type pipedriveDeal struct {
	ID                int64        `json:"id"`
	Title             string       `json:"title"`
	Value             *float64     `json:"value"`
	Currency          string       `json:"currency"`
	Status            string       `json:"status"`
	StageID           int64        `json:"stage_id"`
	PipelineID        int64        `json:"pipeline_id"`
	Person            pipedriveRef `json:"person_id"`
	ExpectedCloseDate string       `json:"expected_close_date"`
	LostReason        string       `json:"lost_reason"`
	WonTime           string       `json:"won_time"`
	LostTime          string       `json:"lost_time"`
	CloseTime         string       `json:"close_time"`
	UpdateTime        string       `json:"update_time"`
}

type pipedriveNote struct {
	ID         int64        `json:"id"`
	Content    string       `json:"content"`
	Person     pipedriveRef `json:"person_id"`
	Deal       pipedriveRef `json:"deal_id"`
	AddTime    string       `json:"add_time"`
	UpdateTime string       `json:"update_time"`
	Active     *bool        `json:"active_flag"`
}

type pipedriveActivity struct {
	ID         int64           `json:"id"`
	Type       string          `json:"type"`
	Subject    string          `json:"subject"`
	Done       json.RawMessage `json:"done"`
	DueDate    string          `json:"due_date"`
	DueTime    string          `json:"due_time"`
	Note       string          `json:"note"`
	Person     pipedriveRef    `json:"person_id"`
	Deal       pipedriveRef    `json:"deal_id"`
	AddTime    string          `json:"add_time"`
	UpdateTime string          `json:"update_time"`
	Active     *bool           `json:"active_flag"`
}

func pipedriveImportSource() sdk.ImportSource {
	return sdk.ImportSource{Source: pipedriveSource, Role: pipedriveRole, Run: importPipedrive}
}

// pipedriveList reads every page of a Pipedrive list tool into out.
func pipedriveList[T any](ctx context.Context, run *sdk.ImportRun, tool string, input map[string]any) ([]T, error) {
	var all []T
	start := 0
	for {
		page := map[string]any{"start": start, "limit": pipedrivePage}
		for k, v := range input {
			page[k] = v
		}
		var answer struct {
			Data           []T `json:"data"`
			AdditionalData struct {
				Pagination struct {
					More      bool `json:"more_items_in_collection"`
					NextStart int  `json:"next_start"`
				} `json:"pagination"`
			} `json:"additional_data"`
		}
		if err := run.Call(ctx, tool, page, &answer); err != nil {
			return nil, err
		}
		all = append(all, answer.Data...)
		if !answer.AdditionalData.Pagination.More || answer.AdditionalData.Pagination.NextStart <= start {
			return all, nil
		}
		start = answer.AdditionalData.Pagination.NextStart
	}
}

func pipedriveID(kind string, id int64) string { return kind + ":" + strconv.FormatInt(id, 10) }

func inactive(flag *bool) bool { return flag != nil && !*flag }

func importPipedrive(ctx context.Context, run *sdk.ImportRun) error {
	pipelines, err := pipedriveList[pipedrivePipeline](ctx, run, "list_pipelines", nil)
	if err != nil {
		return err
	}
	stages, err := pipedriveList[pipedriveStage](ctx, run, "list_stages", nil)
	if err != nil {
		return err
	}
	persons, err := pipedriveList[pipedrivePerson](ctx, run, "list_persons", nil)
	if err != nil {
		return err
	}
	deals, err := pipedriveList[pipedriveDeal](ctx, run, "list_deals", map[string]any{"status": "all_not_deleted"})
	if err != nil {
		return err
	}
	notes, err := pipedriveList[pipedriveNote](ctx, run, "list_notes", nil)
	if err != nil {
		return err
	}
	// user_id 0 reads every user's activities, not only the token owner's.
	activities, err := pipedriveList[pipedriveActivity](ctx, run, "list_activities", map[string]any{"user_id": 0})
	if err != nil {
		return err
	}
	run.SetTotal(len(pipelines) + len(stages) + len(persons) + len(deals) + len(notes) + len(activities))

	p := &pipedriveImport{run: run, pid: run.ProjectID(),
		pipelines: map[int64]int64{}, stages: map[int64]int64{}, stageNames: map[int64]string{},
		contacts: map[int64]int64{}, personFailed: map[int64]string{}, dealContacts: map[int64]int64{}}
	p.importPipelines(pipelines, stages)
	for _, person := range persons {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := p.importPerson(person); err != nil {
			return err
		}
	}
	for _, deal := range deals {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := p.importDeal(deal); err != nil {
			return err
		}
	}
	for _, note := range notes {
		if err := p.importNote(note); err != nil {
			return err
		}
	}
	for _, activity := range activities {
		if err := p.importActivity(activity); err != nil {
			return err
		}
	}
	return nil
}

type pipedriveImport struct {
	run *sdk.ImportRun
	pid string

	pipelines    map[int64]int64 // Pipedrive pipeline -> CRM pipeline (0 in a preview)
	stages       map[int64]int64 // Pipedrive stage -> CRM stage
	stageNames   map[int64]string
	contacts     map[int64]int64  // Pipedrive person -> CRM contact (-1 in a preview)
	personFailed map[int64]string // Pipedrive person -> why it was not imported
	dealContacts map[int64]int64  // Pipedrive deal -> CRM contact
}

// report records an item that was not imported. A skip is a choice the
// import made; anything else is a failure.
func (p *pipedriveImport) report(id, title string, err error) {
	if skip, ok := err.(errImportSkip); ok {
		p.run.Skipped(id, title, skip.reason)
		return
	}
	p.run.Failed(id, title, err)
}

func (p *pipedriveImport) importPipelines(pipelines []pipedrivePipeline, stages []pipedriveStage) {
	db := p.run.App().AppDB()
	byPipeline := map[int64][]pipedriveStage{}
	for _, st := range stages {
		p.stageNames[st.ID] = st.Name
		if !inactive(st.Active) {
			byPipeline[st.PipelineID] = append(byPipeline[st.PipelineID], st)
		}
	}
	for _, pl := range pipelines {
		list := byPipeline[pl.ID]
		sortStages(list)
		var names []string
		for _, st := range list {
			names = append(names, st.Name)
		}
		id := pipedriveID("pipeline", pl.ID)
		p.run.Progress(pl.Name)
		hash := sdk.ImportHash(pl.Name)
		item, err := p.run.Lookup(id, hash)
		if err != nil {
			p.run.Failed(id, pl.Name, err)
			continue
		}
		if p.run.Preview() {
			p.countPreview(item)
			for _, st := range list {
				p.previewOne(pipedriveID("stage", st.ID), sdk.ImportHash(st.Name, strconv.FormatInt(pl.ID, 10)))
			}
			continue
		}
		ref := externalRef{Source: pipedriveSource, ExternalID: id, URL: fmt.Sprintf("%s/pipeline/%d", pipedriveWeb, pl.ID)}
		localID, err := importPipeline(db, p.pid, item.LocalID, pl.Name, names, ref)
		if err != nil {
			p.report(id, pl.Name, err)
			continue
		}
		p.pipelines[pl.ID] = localID
		if err := p.record(item, id, localID, hash); err != nil {
			p.run.Failed(id, pl.Name, err)
		}
		for _, st := range list {
			sid := pipedriveID("stage", st.ID)
			shash := sdk.ImportHash(st.Name, strconv.FormatInt(pl.ID, 10))
			sitem, err := p.run.Lookup(sid, shash)
			if err != nil {
				p.run.Failed(sid, st.Name, err)
				continue
			}
			sref := externalRef{Source: pipedriveSource, ExternalID: sid}
			stageID, err := importStage(db, p.pid, localID, sitem.LocalID, st.Name, opportunityStatusOpen, &sref)
			if err != nil {
				p.report(sid, st.Name, err)
				continue
			}
			p.stages[st.ID] = stageID
			if err := p.record(sitem, sid, stageID, shash); err != nil {
				p.run.Failed(sid, st.Name, err)
			}
		}
	}
}

func sortStages(list []pipedriveStage) {
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && list[j].OrderNr < list[j-1].OrderNr; j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
}

func (p *pipedriveImport) countPreview(item sdk.ImportItem) {
	if item.Changed {
		p.run.WouldWrite(item.LocalID != "")
	} else {
		p.run.Unchanged()
	}
}

func (p *pipedriveImport) previewOne(id, hash string) {
	item, err := p.run.Lookup(id, hash)
	if err == nil {
		p.countPreview(item)
	}
}

// record saves the id map entry, or counts the item unchanged.
func (p *pipedriveImport) record(item sdk.ImportItem, id string, localID int64, hash string) error {
	if !item.Changed && item.LocalID == strconv.FormatInt(localID, 10) {
		p.run.Unchanged()
		return nil
	}
	return p.run.Record(nil, id, strconv.FormatInt(localID, 10), hash)
}

func (person pipedrivePerson) contact() importedContact {
	c := importedContact{
		Source: pipedriveSource, ExternalID: pipedriveID("person", person.ID),
		URL:       fmt.Sprintf("%s/person/%d", pipedriveWeb, person.ID),
		FirstName: strings.TrimSpace(person.FirstName), LastName: strings.TrimSpace(person.LastName),
		Company: strings.TrimSpace(person.OrgName),
	}
	if c.Company == "" {
		c.Company = strings.TrimSpace(person.Org.Name)
	}
	if c.FirstName == "" && c.LastName == "" {
		c.DisplayName = strings.TrimSpace(person.Name)
	}
	// Primary values first, so they become the contact's primary channels.
	for _, primary := range []bool{true, false} {
		for _, e := range person.Emails {
			if e.Primary == primary && strings.TrimSpace(e.Value) != "" {
				c.Emails = append(c.Emails, e.Value)
			}
		}
		for _, ph := range person.Phones {
			if ph.Primary == primary && strings.TrimSpace(ph.Value) != "" {
				c.Phones = append(c.Phones, ph.Value)
			}
		}
	}
	return c
}

func (p *pipedriveImport) importPerson(person pipedrivePerson) error {
	id := pipedriveID("person", person.ID)
	title := strings.TrimSpace(person.Name)
	if inactive(person.Active) {
		p.personFailed[person.ID] = "deleted in Pipedrive"
		p.run.Skipped(id, title, "deleted in Pipedrive")
		return nil
	}
	p.run.Progress(title)
	c := person.contact()
	hash := sdk.ImportHash(c.FirstName, c.LastName, c.DisplayName, c.Company, strings.Join(c.Emails, ","), strings.Join(c.Phones, ","))
	item, err := p.run.Lookup(id, hash)
	if err != nil {
		return err
	}
	db := p.run.App().AppDB()
	if p.run.Preview() {
		if !item.Changed {
			p.run.Unchanged()
		} else if existing, err := previewContact(db, p.pid, item.LocalID, c); err != nil {
			p.personFailed[person.ID] = err.Error()
			p.report(id, title, err)
			return nil
		} else {
			p.run.WouldWrite(existing)
		}
		p.contacts[person.ID] = -1
		return nil
	}
	if !item.Changed {
		if live, err := liveContactID(db, p.pid, parseLocalID(item.LocalID)); err == nil && live != 0 {
			p.contacts[person.ID] = live
			p.run.Unchanged()
			return nil
		}
	}
	contactID, err := importContact(db, p.pid, item.LocalID, c)
	if err != nil {
		p.personFailed[person.ID] = err.Error()
		p.report(id, title, err)
		return nil
	}
	p.contacts[person.ID] = contactID
	if why := c.invalidChannels(); why != "" {
		p.run.Skipped(id, title, why)
	}
	return p.run.Record(nil, id, strconv.FormatInt(contactID, 10), hash)
}

// contactFor is the CRM contact of a Pipedrive person, or why there is none.
func (p *pipedriveImport) contactFor(person int64) (int64, string) {
	if person == 0 {
		return 0, "has no person"
	}
	if id, ok := p.contacts[person]; ok {
		return id, ""
	}
	if why, ok := p.personFailed[person]; ok {
		return 0, fmt.Sprintf("person %d was not imported: %s", person, why)
	}
	return 0, fmt.Sprintf("person %d was not found in Pipedrive", person)
}

// pipedriveTime turns Pipedrive's "2006-01-02 15:04:05" (UTC) into RFC 3339.
func pipedriveTime(v string) (time.Time, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func (p *pipedriveImport) importDeal(deal pipedriveDeal) error {
	id := pipedriveID("deal", deal.ID)
	title := strings.TrimSpace(deal.Title)
	status := strings.ToLower(deal.Status)
	if status == "deleted" {
		p.run.Skipped(id, title, "deleted in Pipedrive")
		return nil
	}
	if status != opportunityStatusOpen && status != opportunityStatusWon && status != opportunityStatusLost {
		p.run.Skipped(id, title, fmt.Sprintf("status %q is not open, won or lost", deal.Status))
		return nil
	}
	p.run.Progress(title)
	contactID, why := p.contactFor(deal.Person.ID)
	if contactID == 0 {
		if deal.Person.ID == 0 {
			p.run.Skipped(id, title, "deal has no person")
		} else {
			p.run.Failed(id, title, fmt.Errorf("%s", why))
		}
		return nil
	}
	hash := sdk.ImportHash(title, formatFloat(deal.Value), deal.Currency, status, strconv.FormatInt(deal.StageID, 10),
		strconv.FormatInt(deal.PipelineID, 10), strconv.FormatInt(deal.Person.ID, 10), deal.ExpectedCloseDate, deal.LostReason, deal.CloseTime)
	item, err := p.run.Lookup(id, hash)
	if err != nil {
		return err
	}
	if p.run.Preview() {
		p.dealContacts[deal.ID] = contactID
		p.countPreview(item)
		return nil
	}
	p.dealContacts[deal.ID] = contactID
	if !item.Changed {
		p.run.Unchanged()
		return nil
	}
	db := p.run.App().AppDB()
	pipelineID := p.pipelines[deal.PipelineID]
	if pipelineID == 0 {
		p.run.Failed(id, title, fmt.Errorf("pipeline %d was not imported", deal.PipelineID))
		return nil
	}
	stageID := p.stages[deal.StageID]
	switch status {
	case opportunityStatusWon:
		stageID, err = importStage(db, p.pid, pipelineID, "", "Won", opportunityStatusWon, nil)
	case opportunityStatusLost:
		stageID, err = importStage(db, p.pid, pipelineID, "", "Lost", opportunityStatusLost, nil)
	default:
		if stageID == 0 {
			err = fmt.Errorf("stage %d was not imported", deal.StageID)
		}
	}
	if err != nil {
		p.report(id, title, err)
		return nil
	}
	in := importedOpportunity{
		Source: pipedriveSource, ExternalID: id, URL: fmt.Sprintf("%s/deal/%d", pipedriveWeb, deal.ID),
		ContactID: contactID, PipelineID: pipelineID, StageID: stageID, Title: title, Status: status,
		Value: deal.Value, Currency: deal.Currency, LostReason: strings.TrimSpace(deal.LostReason),
		ServiceStage: p.stageNames[deal.StageID],
	}
	if _, err := time.Parse("2006-01-02", deal.ExpectedCloseDate); err == nil {
		in.ExpectedCloseDate = deal.ExpectedCloseDate
	}
	if status != opportunityStatusOpen {
		closed := deal.CloseTime
		if closed == "" {
			closed = map[string]string{opportunityStatusWon: deal.WonTime, opportunityStatusLost: deal.LostTime}[status]
		}
		if t, ok := pipedriveTime(closed); ok {
			in.ClosedAt = t.Format(time.RFC3339)
		}
	} else {
		in.LostReason = ""
	}
	localID, err := importOpportunity(db, p.pid, item.LocalID, in)
	if err != nil {
		p.report(id, title, err)
		return nil
	}
	return p.run.Record(nil, id, strconv.FormatInt(localID, 10), hash)
}

// timelineContact is the contact a note or activity belongs to: its person's,
// or its deal's.
func (p *pipedriveImport) timelineContact(person, deal int64) (int64, string) {
	if person != 0 {
		return p.contactFor(person)
	}
	if deal != 0 {
		if id, ok := p.dealContacts[deal]; ok {
			return id, ""
		}
		return 0, fmt.Sprintf("deal %d was not imported", deal)
	}
	return 0, ""
}

var htmlTags = regexp.MustCompile(`(?i)<br\s*/?>|</p>|</div>|</li>|<[^>]+>`)

// pipedriveText turns a note's HTML into plain text.
func pipedriveText(v string) string {
	text := htmlTags.ReplaceAllStringFunc(v, func(tag string) string {
		lower := strings.ToLower(tag)
		if strings.HasPrefix(lower, "<br") || lower == "</p>" || lower == "</div>" || lower == "</li>" {
			return "\n"
		}
		return ""
	})
	text = html.UnescapeString(text)
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	return strings.TrimSpace(regexp.MustCompile(`\n{3,}`).ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

func (p *pipedriveImport) importTimeline(id, title, kind, body, when string, person, deal int64, link string) error {
	if strings.TrimSpace(body) == "" {
		p.run.Skipped(id, title, "empty")
		return nil
	}
	contactID, why := p.timelineContact(person, deal)
	if contactID == 0 {
		if why == "" {
			p.run.Skipped(id, title, "not linked to a person or a deal")
		} else {
			p.run.Failed(id, title, fmt.Errorf("%s", why))
		}
		return nil
	}
	hash := sdk.ImportHash(kind, body, when, strconv.FormatInt(person, 10), strconv.FormatInt(deal, 10))
	item, err := p.run.Lookup(id, hash)
	if err != nil {
		return err
	}
	if p.run.Preview() {
		p.countPreview(item)
		return nil
	}
	if !item.Changed {
		moved, err := moveImportedActivity(p.run.App().AppDB(), p.pid, item.LocalID, contactID)
		if err != nil {
			p.run.Failed(id, title, err)
			return nil
		}
		if moved {
			return p.run.Record(nil, id, item.LocalID, hash)
		}
		p.run.Unchanged()
		return nil
	}
	occurred, ok := pipedriveTime(when)
	if !ok {
		occurred = time.Now().UTC()
	}
	ref := externalRef{Source: pipedriveSource, ExternalID: id, URL: link}
	localID, err := importActivity(p.run.App().AppDB(), p.pid, item.LocalID, contactID, kind, body, occurred, ref)
	if err != nil {
		p.run.Failed(id, title, err)
		return nil
	}
	return p.run.Record(nil, id, strconv.FormatInt(localID, 10), hash)
}

func (p *pipedriveImport) importNote(note pipedriveNote) error {
	id := pipedriveID("note", note.ID)
	if inactive(note.Active) {
		p.run.Skipped(id, "Note", "deleted in Pipedrive")
		return nil
	}
	body := pipedriveText(note.Content)
	title := body
	if len(title) > 60 {
		title = title[:60] + "…"
	}
	link := ""
	if note.Deal.ID != 0 {
		link = fmt.Sprintf("%s/deal/%d", pipedriveWeb, note.Deal.ID)
	} else if note.Person.ID != 0 {
		link = fmt.Sprintf("%s/person/%d", pipedriveWeb, note.Person.ID)
	}
	return p.importTimeline(id, title, ActivityKindNote, body, note.AddTime, note.Person.ID, note.Deal.ID, link)
}

func (p *pipedriveImport) importActivity(activity pipedriveActivity) error {
	id := pipedriveID("activity", activity.ID)
	title := strings.TrimSpace(activity.Subject)
	if inactive(activity.Active) {
		p.run.Skipped(id, title, "deleted in Pipedrive")
		return nil
	}
	kind := ActivityKindNote
	switch strings.ToLower(activity.Type) {
	case "call":
		kind = ActivityKindCall
	case "meeting":
		kind = ActivityKindMeeting
	}
	done := strings.Trim(string(activity.Done), `"`)
	state := "To do"
	if done == "true" || done == "1" {
		state = "Done"
	}
	label := activity.Type
	if label == "" {
		label = "activity"
	}
	lines := []string{fmt.Sprintf("%s (%s, %s): %s", strings.ToUpper(label[:1])+label[1:], state, strings.TrimSpace(activity.DueDate+" "+activity.DueTime), title)}
	if note := pipedriveText(activity.Note); note != "" {
		lines = append(lines, note)
	}
	when := activity.DueDate
	if activity.DueTime != "" {
		when += " " + activity.DueTime + ":00"
	}
	if _, ok := pipedriveTime(when); !ok {
		when = activity.AddTime
	}
	return p.importTimeline(id, title, kind, strings.Join(lines, "\n"), when, activity.Person.ID, activity.Deal.ID,
		fmt.Sprintf("%s/activities/list?activity_id=%d", pipedriveWeb, activity.ID))
}

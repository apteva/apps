package main

// CRM's side of importing from another service. Nothing here knows about a
// particular service: pipedrive_import.go and mailchimp_import.go read their
// service and hand plain records to these functions.
//
// Rules every import follows:
//   - An imported person that matches an existing contact by email or phone
//     merges into it; one matching two different contacts is not imported.
//   - On a merge only empty fields are filled. On later runs a field is
//     changed only while it still holds the value the import last wrote, so
//     an edit made in CRM is never overwritten.
//   - No email verification, auto-response, routing or contact events run.
//     List memberships queue a list.member.added event through a database
//     trigger; the import removes those in the same transaction.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"strconv"
	"strings"
	"time"
)

const (
	refContact     = "contact"
	refOpportunity = "opportunity"
	refPipeline    = "pipeline"
	refStage       = "stage"
	refList        = "list"
	refActivity    = "activity"
)

// errImportSkip marks an item the import leaves out on purpose; its message
// is the reason shown in the result.
type errImportSkip struct{ reason string }

func (e errImportSkip) Error() string { return e.reason }

func importSkip(format string, args ...any) error {
	return errImportSkip{reason: fmt.Sprintf(format, args...)}
}

func importSource(slug string) string { return "import:" + slug }

// externalRef is a record's link to the service it was imported from.
type externalRef struct {
	Source     string            `json:"source"`
	ExternalID string            `json:"external_id"`
	URL        string            `json:"url,omitempty"`
	Imported   map[string]string `json:"-"`
}

func loadExternalRef(db sqlQueryExecer, pid, entity string, localID int64, source, externalID string) (externalRef, error) {
	ref := externalRef{Source: source, ExternalID: externalID, Imported: map[string]string{}}
	var url sql.NullString
	var imported string
	err := db.QueryRow(`SELECT url, imported FROM crm_external_refs WHERE project_id=? AND entity=? AND local_id=? AND source=? AND external_id=?`,
		pid, entity, localID, source, externalID).Scan(&url, &imported)
	if errors.Is(err, sql.ErrNoRows) {
		return ref, nil
	}
	if err != nil {
		return ref, err
	}
	ref.URL = url.String
	_ = json.Unmarshal([]byte(imported), &ref.Imported)
	if ref.Imported == nil {
		ref.Imported = map[string]string{}
	}
	return ref, nil
}

func saveExternalRef(db sqlQueryExecer, pid, entity string, localID int64, ref externalRef) error {
	imported, _ := json.Marshal(ref.Imported)
	_, err := db.Exec(`INSERT INTO crm_external_refs(project_id,entity,local_id,source,external_id,url,imported,updated_at)
		VALUES(?,?,?,?,?,?,?,strftime('%Y-%m-%dT%H:%M:%fZ','now'))
		ON CONFLICT(project_id,entity,local_id,source,external_id) DO UPDATE SET url=excluded.url, imported=excluded.imported, updated_at=excluded.updated_at`,
		pid, entity, localID, ref.Source, ref.ExternalID, nullStr(ref.URL), string(imported))
	return err
}

// externalRefsFor lists the services a record was imported from.
func externalRefsFor(db *sql.DB, pid, entity string, localID int64) []externalRef {
	rows, err := db.Query(`SELECT source, external_id, COALESCE(url,'') FROM crm_external_refs WHERE project_id=? AND entity=? AND local_id=? ORDER BY source, external_id`, pid, entity, localID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []externalRef
	for rows.Next() {
		var ref externalRef
		if rows.Scan(&ref.Source, &ref.ExternalID, &ref.URL) == nil {
			out = append(out, ref)
		}
	}
	return out
}

// importFieldValue decides what an import writes to one field. current is
// the record's value, previous what the import last wrote (owned says
// whether it wrote one), incoming the service's value. It returns the value
// to write and whether the import still owns the field.
func importFieldValue(current, previous string, owned bool, incoming string) (string, bool) {
	switch {
	case incoming == "":
		// The service has nothing; never clear a field because of that.
		return current, owned && current == previous
	case current == "":
		return incoming, true
	case owned && current == previous:
		return incoming, true
	case current == incoming:
		return current, true
	default:
		return current, false // someone edited it in CRM
	}
}

func parseLocalID(localID string) int64 {
	id, _ := strconv.ParseInt(localID, 10, 64)
	return id
}

// importedContact is a person as an import hands it to CRM.
type importedContact struct {
	Source      string
	ExternalID  string
	URL         string
	FirstName   string
	LastName    string
	DisplayName string
	Company     string
	JobTitle    string
	Emails      []string
	Phones      []string
	Tags        []string
}

func (c importedContact) fields() map[string]string {
	return map[string]string{
		"first_name": c.FirstName, "last_name": c.LastName, "display_name": c.DisplayName,
		"company": c.Company, "job_title": c.JobTitle,
	}
}

func (c importedContact) channels() []channelInput {
	var out []channelInput
	seen := map[string]bool{}
	add := func(kind, value string) {
		value = normaliseChannel(kind, value)
		if value == "" || !validImportedChannel(kind, value) || seen[kind+"\x00"+value] {
			return
		}
		seen[kind+"\x00"+value] = true
		out = append(out, channelInput{Kind: kind, Value: value})
	}
	for _, e := range c.Emails {
		add("email", e)
	}
	for _, p := range c.Phones {
		add("phone", p)
	}
	return out
}

func validImportedChannel(kind, value string) bool {
	if kind != "email" {
		return strings.ContainsAny(value, "0123456789")
	}
	addr, err := mail.ParseAddress(value)
	return err == nil && addr.Address == value
}

// invalidChannels describes the emails and phones CRM cannot store. The rest
// of the contact is imported without them.
func (c importedContact) invalidChannels() string {
	var bad []string
	check := func(kind string, values []string) {
		for _, value := range values {
			if strings.TrimSpace(value) != "" && !validImportedChannel(kind, normaliseChannel(kind, value)) {
				bad = append(bad, fmt.Sprintf("%s %q", kind, strings.TrimSpace(value)))
			}
		}
	}
	check("email", c.Emails)
	check("phone", c.Phones)
	if len(bad) == 0 {
		return ""
	}
	return "not valid, left out: " + strings.Join(bad, ", ") + "; the rest was imported"
}

// liveContactID follows merges to the contact that holds a record now.
// It returns 0 when the contact was deleted.
func liveContactID(db sqlQueryExecer, pid string, id int64) (int64, error) {
	for hops := 0; hops < 10 && id != 0; hops++ {
		var status string
		var deleted sql.NullString
		err := db.QueryRow(`SELECT status, deleted_at FROM contacts WHERE project_id=? AND id=?`, pid, id).Scan(&status, &deleted)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		if deleted.Valid {
			return 0, nil
		}
		if status != "merged" {
			return id, nil
		}
		var winner int64
		if err := db.QueryRow(`SELECT winner_id FROM contact_merges WHERE project_id=? AND loser_id=? ORDER BY id DESC LIMIT 1`, pid, id).Scan(&winner); err != nil {
			return 0, nil
		}
		id = winner
	}
	return id, nil
}

// matchImportedContact finds the existing contact a person merges into:
// 0 when none matches, an error when its channels match two contacts.
func matchImportedContact(db *sql.DB, pid string, c importedContact) (int64, error) {
	var found int64
	var foundBy string
	for _, ch := range c.channels() {
		existing, err := dbGetByPrimary(db, pid, ch.Kind, ch.Value)
		if err != nil {
			return 0, err
		}
		if existing == nil {
			continue
		}
		if found != 0 && existing.ID != found {
			return 0, importSkip("matches two contacts (#%d by %s, #%d by %s)", found, foundBy, existing.ID, ch.Kind)
		}
		found, foundBy = existing.ID, ch.Kind
	}
	return found, nil
}

// previewContact says whether importing c would update an existing contact.
func previewContact(db *sql.DB, pid, localID string, c importedContact) (bool, error) {
	if localID != "" {
		return true, nil
	}
	id, err := matchImportedContact(db, pid, c)
	return id != 0, err
}

// importContact creates or updates the contact for c and returns its id.
// localID is the contact a previous run created or merged into, or "".
func importContact(db *sql.DB, pid, localID string, c importedContact) (int64, error) {
	var id int64
	if localID != "" {
		live, err := liveContactID(db, pid, parseLocalID(localID))
		if err != nil {
			return 0, err
		}
		if live == 0 {
			return 0, importSkip("deleted in CRM; not imported again")
		}
		id = live
	} else {
		matched, err := matchImportedContact(db, pid, c)
		if err != nil {
			return 0, err
		}
		id = matched
	}
	ref := externalRef{Source: c.Source, ExternalID: c.ExternalID, URL: c.URL, Imported: map[string]string{}}
	if id == 0 {
		args := map[string]any{"source": importSource(c.Source)}
		for field, value := range c.fields() {
			if value != "" {
				args[field] = value
				ref.Imported[field] = value
			}
		}
		if channels := c.channels(); len(channels) > 0 {
			var raw []any
			for _, ch := range channels {
				raw = append(raw, map[string]any{"kind": ch.Kind, "value": ch.Value})
			}
			args["channels"] = raw
		}
		created, err := dbCreate(db, pid, args)
		if err != nil {
			return 0, err
		}
		id = created.ID
	} else {
		previous, err := loadExternalRef(db, pid, refContact, id, c.Source, c.ExternalID)
		if err != nil {
			return 0, err
		}
		current, err := dbGetByID(db, pid, id)
		if err != nil {
			return 0, err
		}
		if current == nil {
			return 0, importSkip("deleted in CRM; not imported again")
		}
		have := map[string]string{
			"first_name": current.FirstName, "last_name": current.LastName, "display_name": current.DisplayName,
			"company": current.Company, "job_title": current.JobTitle,
		}
		var sets []string
		var values []any
		for field, incoming := range c.fields() {
			prev, owned := previous.Imported[field]
			value, keep := importFieldValue(have[field], prev, owned, incoming)
			if keep && value != "" {
				ref.Imported[field] = value
			}
			if value != have[field] {
				sets = append(sets, field+"=?")
				values = append(values, value)
			}
		}
		if len(sets) > 0 {
			values = append(values, pid, id)
			if _, err := db.Exec(`UPDATE contacts SET `+strings.Join(sets, ",")+`, updated_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE project_id=? AND id=?`, values...); err != nil {
				return 0, err
			}
		}
		if err := addImportedChannels(db, pid, id, c.channels(), importSource(c.Source)); err != nil {
			return 0, err
		}
	}
	for _, tag := range c.Tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		if _, err := db.Exec(`INSERT OR IGNORE INTO contact_tags(project_id,contact_id,tag_name) VALUES(?,?,?)`, pid, id, tag); err != nil {
			return 0, err
		}
	}
	if err := saveExternalRef(db, pid, refContact, id, ref); err != nil {
		return 0, err
	}
	return id, nil
}

// addImportedChannels adds the channels a contact does not have yet. A
// channel another contact already holds stays with that contact. The first
// email and phone become primary when the contact has none.
func addImportedChannels(db *sql.DB, pid string, contactID int64, channels []channelInput, source string) error {
	if len(channels) == 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, ch := range channels {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO contact_channels(project_id,contact_id,kind,value,is_primary,source) VALUES(?,?,?,?,0,?)`,
			pid, contactID, ch.Kind, ch.Value, source); err != nil {
			return err
		}
	}
	for _, kind := range []string{"email", "phone"} {
		var primaries int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM contact_channels WHERE project_id=? AND contact_id=? AND kind=? AND is_primary=1`, pid, contactID, kind).Scan(&primaries); err != nil {
			return err
		}
		if primaries > 0 {
			continue
		}
		var channelID int64
		var value string
		err := tx.QueryRow(`SELECT id, value FROM contact_channels WHERE project_id=? AND contact_id=? AND kind=? ORDER BY id LIMIT 1`, pid, contactID, kind).Scan(&channelID, &value)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE contact_channels SET is_primary=1 WHERE id=?`, channelID); err != nil {
			return err
		}
		column := "primary_email"
		if kind == "phone" {
			column = "primary_phone"
		}
		if _, err := tx.Exec(`UPDATE contacts SET `+column+`=? WHERE project_id=? AND id=?`, value, pid, contactID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// addImportedListMember adds a contact to a list without the
// list.member.added event the membership trigger queues.
func addImportedListMember(db *sql.DB, pid string, listID, contactID int64, source string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var before int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(id),0) FROM crm_event_outbox`).Scan(&before); err != nil {
		return err
	}
	added, err := dbListAddContactChanged(tx, pid, listID, contactID, source)
	if err != nil {
		return err
	}
	if added {
		if _, err := tx.Exec(`DELETE FROM crm_event_outbox WHERE id>? AND project_id=? AND topic='list.member.added'
			AND json_extract(payload,'$.list_id')=? AND json_extract(payload,'$.contact_id')=?`, before, pid, listID, contactID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// importList finds the list named name, or creates it. localID is the list a
// previous run used.
func importList(db *sql.DB, pid, localID, name string, ref externalRef) (int64, error) {
	if localID != "" {
		if l, err := dbListGet(db, pid, parseLocalID(localID)); err == nil && l != nil {
			if l.ArchivedAt != "" {
				return 0, importSkip("list %q is archived in CRM", l.Name)
			}
			return l.ID, saveExternalRef(db, pid, refList, l.ID, ref)
		}
	}
	l, err := dbListBySlug(db, pid, slugifyName(name))
	if err != nil {
		return 0, err
	}
	if l == nil {
		if l, err = dbListCreate(db, pid, &List{Name: name}); err != nil {
			return 0, err
		}
	}
	if l.ArchivedAt != "" {
		return 0, importSkip("list %q is archived in CRM", l.Name)
	}
	return l.ID, saveExternalRef(db, pid, refList, l.ID, ref)
}

// importPipeline finds the pipeline named name, or creates it with the given
// open stages followed by Won and Lost.
func importPipeline(db *sql.DB, pid, localID, name string, stages []string, ref externalRef) (int64, error) {
	if localID != "" {
		if p, err := dbPipelineGet(db, pid, parseLocalID(localID)); err == nil && p != nil && p.ArchivedAt == "" {
			return p.ID, saveExternalRef(db, pid, refPipeline, p.ID, ref)
		}
	}
	var id int64
	var archived sql.NullString
	err := db.QueryRow(`SELECT id, archived_at FROM crm_pipelines WHERE project_id=? AND name=?`, pid, strings.TrimSpace(name)).Scan(&id, &archived)
	switch {
	case err == nil && archived.Valid:
		return 0, importSkip("pipeline %q is archived in CRM", name)
	case err == nil:
	case errors.Is(err, sql.ErrNoRows):
		var defs []*PipelineStage
		for i, stage := range stages {
			defs = append(defs, &PipelineStage{Name: stage, Position: i + 1, Category: opportunityStatusOpen})
		}
		defs = append(defs,
			&PipelineStage{Name: "Won", Position: len(stages) + 1, Category: opportunityStatusWon},
			&PipelineStage{Name: "Lost", Position: len(stages) + 2, Category: opportunityStatusLost})
		p, err := dbPipelineCreate(db, pid, &Pipeline{Name: name}, defs)
		if err != nil {
			return 0, err
		}
		id = p.ID
	default:
		return 0, err
	}
	return id, saveExternalRef(db, pid, refPipeline, id, ref)
}

// importStage finds the active stage of the pipeline with this name and
// category, or adds it at the end.
func importStage(db *sql.DB, pid string, pipelineID int64, localID, name, category string, ref *externalRef) (int64, error) {
	if localID != "" {
		if st, err := dbPipelineStageGet(db, pid, parseLocalID(localID)); err == nil && st != nil && st.ArchivedAt == "" && st.PipelineID == pipelineID && st.Category == category {
			if ref != nil {
				return st.ID, saveExternalRef(db, pid, refStage, st.ID, *ref)
			}
			return st.ID, nil
		}
	}
	var id int64
	err := db.QueryRow(`SELECT id FROM crm_pipeline_stages WHERE project_id=? AND pipeline_id=? AND name=? AND category=? AND archived_at IS NULL ORDER BY position LIMIT 1`,
		pid, pipelineID, strings.TrimSpace(name), category).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		st, err := dbPipelineStageCreate(db, pid, &PipelineStage{PipelineID: pipelineID, Name: name, Category: category})
		if err != nil {
			return 0, err
		}
		id = st.ID
	} else if err != nil {
		return 0, err
	}
	if ref != nil {
		return id, saveExternalRef(db, pid, refStage, id, *ref)
	}
	return id, nil
}

// importedOpportunity is a deal as an import hands it to CRM.
type importedOpportunity struct {
	Source            string
	ExternalID        string
	URL               string
	ContactID         int64
	PipelineID        int64
	StageID           int64 // a stage whose category matches Status
	Title             string
	Status            string
	Value             *float64
	Currency          string
	ExpectedCloseDate string
	ClosedAt          string
	LostReason        string
	ServiceStage      string // the stage's name in the service, kept on the reference
}

func formatFloat(v *float64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatFloat(*v, 'f', -1, 64)
}

// importOpportunity creates or updates the opportunity for o.
func importOpportunity(db *sql.DB, pid, localID string, o importedOpportunity) (int64, error) {
	ref := externalRef{Source: o.Source, ExternalID: o.ExternalID, URL: o.URL, Imported: map[string]string{}}
	incoming := map[string]string{
		"title": o.Title, "value": formatFloat(o.Value), "currency": strings.ToUpper(o.Currency),
		"expected_close_date": o.ExpectedCloseDate, "lost_reason": o.LostReason,
		"stage_id": strconv.FormatInt(o.StageID, 10), "service_stage": o.ServiceStage,
		"contact_id": strconv.FormatInt(o.ContactID, 10),
	}
	var existing *Opportunity
	if localID != "" {
		found, err := dbOpportunityGet(db, pid, parseLocalID(localID))
		if err != nil {
			return 0, err
		}
		if found == nil || found.ArchivedAt != "" {
			return 0, importSkip("deleted or archived in CRM; not imported again")
		}
		existing = found
	}
	if existing == nil {
		created, err := dbOpportunityCreate(db, pid, opportunityCreateInput{
			ContactID: o.ContactID, PipelineID: o.PipelineID, StageID: o.StageID,
			Title: o.Title, Status: o.Status, Value: o.Value, Currency: o.Currency,
			ExpectedCloseDate: o.ExpectedCloseDate, ClosedAt: o.ClosedAt, LostReason: o.LostReason,
			Source: importSource(o.Source), StageChangeSource: importSource(o.Source),
			StageChangeNote: "imported from " + o.Source,
		})
		if err != nil {
			return 0, err
		}
		for field, value := range incoming {
			if value != "" {
				ref.Imported[field] = value
			}
		}
		return created.ID, saveExternalRef(db, pid, refOpportunity, created.ID, ref)
	}
	previous, err := loadExternalRef(db, pid, refOpportunity, existing.ID, o.Source, o.ExternalID)
	if err != nil {
		return 0, err
	}
	have := map[string]string{
		"title": existing.Title, "value": formatFloat(existing.Value), "currency": existing.Currency,
		"expected_close_date": existing.ExpectedCloseDate, "lost_reason": existing.LostReason,
		"stage_id": strconv.FormatInt(existing.StageID, 10), "service_stage": previous.Imported["service_stage"],
		"contact_id": strconv.FormatInt(existing.ContactID, 10),
	}
	// A deal's contact changes in CRM only through a merge, so the import
	// always follows the service. References written before 0.13.0 do not hold
	// the contact, and a merge replaces the id they hold.
	previous.Imported["contact_id"] = have["contact_id"]
	patch := map[string]any{}
	for field, value := range incoming {
		prev, owned := previous.Imported[field]
		next, keep := importFieldValue(have[field], prev, owned, value)
		if keep && next != "" {
			ref.Imported[field] = next
		}
		if next == have[field] || field == "service_stage" {
			continue
		}
		switch field {
		case "stage_id":
			// The stage carries its pipeline: a stage someone moved in CRM keeps both.
			patch["stage_id"] = o.StageID
			patch["pipeline_id"] = o.PipelineID
			patch["status"] = o.Status
			if o.Status != opportunityStatusOpen && o.ClosedAt != "" {
				patch["closed_at"] = o.ClosedAt
			}
		case "contact_id":
			patch["contact_id"] = o.ContactID
		case "value":
			patch["value"] = *o.Value
		default:
			patch[field] = next
		}
	}
	if len(patch) > 0 {
		patch["source"] = importSource(o.Source)
		patch["note"] = "updated from " + o.Source
		if _, _, err := dbOpportunityUpdateFrom(db, pid, existing.ID, patch, true); err != nil {
			return 0, err
		}
	}
	return existing.ID, saveExternalRef(db, pid, refOpportunity, existing.ID, ref)
}

// importActivity creates or updates one timeline entry.
func importActivity(db *sql.DB, pid, localID string, contactID int64, kind, body string, occurredAt time.Time, ref externalRef) (int64, error) {
	key := importSource(ref.Source) + ":" + ref.ExternalID
	when := occurredAt.UTC().Format(time.RFC3339)
	if localID != "" {
		id := parseLocalID(localID)
		res, err := db.Exec(`UPDATE contact_activities SET contact_id=?, kind=?, body=?, occurred_at=? WHERE project_id=? AND id=?`, contactID, kind, body, when, pid, id)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return id, saveExternalRef(db, pid, refActivity, id, ref)
		}
	}
	var id int64
	err := db.QueryRow(`SELECT id FROM contact_activities WHERE project_id=? AND idempotency_key=?`, pid, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		res, err := db.Exec(`INSERT INTO contact_activities(project_id,contact_id,kind,body,occurred_at,source,source_detail,idempotency_key) VALUES(?,?,?,?,?,?,?,?)`,
			pid, contactID, kind, body, when, importSource(ref.Source), nullStr(ref.URL), key)
		if err != nil {
			return 0, err
		}
		id, _ = res.LastInsertId()
	} else if err != nil {
		return 0, err
	}
	return id, saveExternalRef(db, pid, refActivity, id, ref)
}

// moveImportedActivity keeps an unchanged entry with the contact it belongs to
// now: a note linked only to a deal moves when the deal's person changes. It
// reports whether the entry moved.
func moveImportedActivity(db *sql.DB, pid, localID string, contactID int64) (bool, error) {
	res, err := db.Exec(`UPDATE contact_activities SET contact_id=? WHERE project_id=? AND id=? AND contact_id<>?`, contactID, pid, parseLocalID(localID), contactID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// markImportedEmailUndeliverable sets the delivery status of a contact's
// email: unsubscribed or hard_bounced. It never sets an address back to
// active, and records the block so that it holds until Messaging has it. It
// returns the channel's address, or "" when the contact has no such email.
func markImportedEmailUndeliverable(db *sql.DB, pid string, contactID int64, email, status, reason string) (string, error) {
	email = normaliseChannel("email", email)
	channelID, _, err := importedBlockState(db, pid, contactID, email)
	if err != nil || channelID == 0 {
		return "", err
	}
	_, err = db.Exec(`UPDATE contact_channel_delivery_state SET status=?, status_reason=?, import_block=?, import_block_synced_at=NULL,
			status_updated_at=strftime('%Y-%m-%dT%H:%M:%fZ','now'), updated_at=CURRENT_TIMESTAMP
		WHERE project_id=? AND channel_id=? AND transport='email' AND status NOT IN ('hard_bounced','complained','unsubscribed')`,
		status, reason, status, pid, channelID)
	return email, err
}

// importedBlockState finds a contact's email channel (0 when it has none) and
// says whether Messaging already holds a block for it.
func importedBlockState(db *sql.DB, pid string, contactID int64, email string) (int64, bool, error) {
	var channelID int64
	var synced bool
	err := db.QueryRow(`SELECT c.id, COALESCE(s.suppressed=1 OR s.import_block_synced_at IS NOT NULL, 0)
		FROM contact_channels c LEFT JOIN contact_channel_delivery_state s ON s.project_id=c.project_id AND s.channel_id=c.id AND s.transport='email'
		WHERE c.project_id=? AND c.contact_id=? AND c.kind='email' AND c.value=?`, pid, contactID, email).Scan(&channelID, &synced)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return channelID, synced, err
}

// importedEmailBlocked reports whether CRM holds the address as not
// messageable (unsubscribed, bounced or complained).
func importedEmailBlocked(db *sql.DB, pid, email string) bool {
	var blocked int
	_ = db.QueryRow(`SELECT COUNT(*) FROM contact_channels cc JOIN contact_channel_delivery_state ds ON ds.project_id=cc.project_id AND ds.channel_id=cc.id AND ds.transport='email'
		WHERE cc.project_id=? AND cc.kind='email' AND cc.value=? AND ds.status IN ('hard_bounced','complained','unsubscribed')`, pid, normaliseChannel("email", email)).Scan(&blocked)
	return blocked > 0
}

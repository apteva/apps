package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// fakeService answers connector calls the way Pipedrive and Mailchimp do.
type fakeService struct {
	pipedrive map[string][]map[string]any // tool -> rows
	audiences []map[string]any
	members   map[string][]map[string]any // audience id -> members
	calls     []string
}

func (f *fakeService) call(_ context.Context, _ *sdk.AppCtx, role, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
	f.calls = append(f.calls, role+" "+tool)
	if strings.HasPrefix(tool, "create_") || strings.HasPrefix(tool, "update_") || strings.HasPrefix(tool, "delete_") || strings.HasPrefix(tool, "upsert_") {
		return nil, fmt.Errorf("import wrote to the service: %s", tool)
	}
	var answer any
	switch role {
	case pipedriveRole:
		rows, ok := f.pipedrive[tool]
		if !ok {
			return nil, fmt.Errorf("unexpected Pipedrive tool %q", tool)
		}
		answer = map[string]any{"success": true, "data": rows, "additional_data": map[string]any{"pagination": map[string]any{"more_items_in_collection": false}}}
	case mailchimpRole:
		switch tool {
		case "list_audiences":
			answer = map[string]any{"lists": f.audiences, "total_items": len(f.audiences)}
		case "list_members":
			members := f.members[input["list_id"].(string)]
			answer = map[string]any{"members": members, "total_items": len(members)}
		default:
			return nil, fmt.Errorf("unexpected Mailchimp tool %q", tool)
		}
	default:
		return nil, fmt.Errorf("unexpected role %q", role)
	}
	data, _ := json.Marshal(answer)
	return &sdk.ExecuteResult{Success: true, Status: 200, Data: data}, nil
}

func newImportCtx(t *testing.T, f *fakeService, opts ...tk.Option) *sdk.AppCtx {
	t.Helper()
	ctx := newTestCtx(t, opts...)
	// The import runs in the background; one connection keeps its writes
	// and the test's polling from colliding.
	ctx.AppDB().SetMaxOpenConns(1)
	crmImports.SetCaller(f.call)
	t.Cleanup(func() { crmImports.SetCaller(nil) })
	return ctx.WithProject("test-proj")
}

func runCRMImport(t *testing.T, ctx *sdk.AppCtx, source string, preview bool) sdk.ImportStatus {
	t.Helper()
	started, err := crmImports.Start(ctx, source, preview)
	if err != nil {
		t.Fatalf("start %s: %v", source, err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		status, err := crmImports.Status(ctx, started.ID)
		if err != nil {
			t.Fatal(err)
		}
		if status.Status != sdk.ImportRunning {
			if status.Status != sdk.ImportSucceeded {
				t.Fatalf("%s import %s: %s", source, status.Status, status.Error)
			}
			return status
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s import did not finish", source)
	return sdk.ImportStatus{}
}

func count(t *testing.T, ctx *sdk.AppCtx, query string, args ...any) int {
	t.Helper()
	var n int
	if err := ctx.AppDB().QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func note(status sdk.ImportStatus, id string) string {
	for _, item := range append(append([]sdk.ImportItemNote{}, status.SkippedItems...), status.FailedItems...) {
		if item.ExternalID == id {
			return item.Reason
		}
	}
	return ""
}

func contactByEmail(t *testing.T, ctx *sdk.AppCtx, email string) *Contact {
	t.Helper()
	c, err := dbGetByPrimary(ctx.AppDB(), "test-proj", "email", email)
	if err != nil || c == nil {
		t.Fatalf("contact %s: %v", email, err)
	}
	full, _ := dbGetByID(ctx.AppDB(), "test-proj", c.ID)
	return full
}

func pipedriveFixture() *fakeService {
	return &fakeService{pipedrive: map[string][]map[string]any{
		"list_pipelines": {{"id": 1, "name": "Sales", "active": true}},
		"list_stages": {
			{"id": 11, "name": "Proposal", "pipeline_id": 1, "order_nr": 2, "active_flag": true},
			{"id": 10, "name": "Lead", "pipeline_id": 1, "order_nr": 1, "active_flag": true},
		},
		"list_persons": {
			{"id": 1, "name": "Ana Lopez", "first_name": "Ana", "last_name": "Lopez", "org_name": "Acme",
				"email": []map[string]any{{"value": "ana@x.test", "primary": true}}, "phone": []map[string]any{{"value": "+33 6 12 34 56 78", "primary": true}}},
			{"id": 2, "name": "Ben", "first_name": "Ben", "email": []map[string]any{{"value": "ben@x.test", "primary": true}}},
			{"id": 3, "name": "Cy Smith", "first_name": "Cy", "last_name": "Smith", "org_id": map[string]any{"value": 9, "name": "Smith & Co"},
				"email": []map[string]any{{"value": "cy@x.test", "primary": true}}},
			{"id": 4, "name": "Dee", "first_name": "Dee",
				"email": []map[string]any{{"value": "dee@x.test", "primary": true}}, "phone": []map[string]any{{"value": "+15550001111", "primary": true}}},
			{"id": 5, "name": "No Channels", "first_name": "Nora"},
		},
		"list_deals": {
			{"id": 100, "title": "Acme website", "value": 5000, "currency": "EUR", "status": "open", "stage_id": 11, "pipeline_id": 1,
				"person_id": map[string]any{"value": 1, "name": "Ana Lopez"}, "expected_close_date": "2027-01-15"},
			{"id": 101, "title": "Ben retainer", "value": 1200, "currency": "EUR", "status": "won", "stage_id": 10, "pipeline_id": 1,
				"person_id": 2, "close_time": "2026-11-20 09:30:00"},
			{"id": 102, "title": "Org-only deal", "value": 10, "currency": "EUR", "status": "open", "stage_id": 10, "pipeline_id": 1, "person_id": nil},
			{"id": 103, "title": "Dee deal", "status": "open", "stage_id": 10, "pipeline_id": 1, "person_id": 4},
		},
		"list_notes": {
			{"id": 500, "content": "<p>Met at the fair.</p><p>Wants a quote &amp; a demo</p>", "person_id": 1, "add_time": "2026-11-01 10:00:00", "active_flag": true},
		},
		"list_activities": {
			{"id": 600, "type": "call", "subject": "Intro call", "done": true, "due_date": "2026-11-02", "due_time": "14:00", "deal_id": 100, "active_flag": true},
		},
	}}
}

func TestPipedriveImport(t *testing.T) {
	f := pipedriveFixture()
	ctx := newImportCtx(t, f)
	// Cy already exists, typed in CRM; Dee's email and phone belong to two
	// different contacts.
	mustCreate(t, ctx, map[string]any{"first_name": "Cyrus", "channels": []any{map[string]any{"kind": "email", "value": "cy@x.test"}}})
	mustCreate(t, ctx, map[string]any{"first_name": "D1", "channels": []any{map[string]any{"kind": "email", "value": "dee@x.test"}}})
	mustCreate(t, ctx, map[string]any{"first_name": "D2", "channels": []any{map[string]any{"kind": "phone", "value": "+15550001111"}}})
	outboxBefore := count(t, ctx, `SELECT COUNT(*) FROM crm_event_outbox`)

	// Preview writes nothing.
	preview := runCRMImport(t, ctx, pipedriveSource, true)
	if preview.Created == 0 || count(t, ctx, `SELECT COUNT(*) FROM contacts`) != 3 || count(t, ctx, `SELECT COUNT(*) FROM crm_pipelines`) != 0 ||
		count(t, ctx, `SELECT COUNT(*) FROM crm_external_refs`) != 0 || count(t, ctx, `SELECT COUNT(*) FROM crm_event_outbox`) != outboxBefore {
		t.Fatalf("preview wrote: %+v", preview)
	}

	first := runCRMImport(t, ctx, pipedriveSource, false)
	if first.Failed != 1 || note(first, "deal:103") == "" || !strings.Contains(note(first, "deal:103"), "person 4 was not imported") {
		t.Fatalf("deal of a failed person: %+v", first)
	}
	if !strings.Contains(note(first, "person:4"), "matches two contacts") {
		t.Fatalf("person 4: %q", note(first, "person:4"))
	}
	if note(first, "deal:102") != "deal has no person" {
		t.Fatalf("deal 102: %q", note(first, "deal:102"))
	}

	ana := contactByEmail(t, ctx, "ana@x.test")
	if ana.FirstName != "Ana" || ana.Company != "Acme" || ana.PrimaryPhone != "+33612345678" || ana.Source != "import:pipedrive" {
		t.Fatalf("ana=%+v", ana)
	}
	cy := contactByEmail(t, ctx, "cy@x.test")
	if cy.FirstName != "Cyrus" || cy.LastName != "Smith" || cy.Company != "Smith & Co" {
		t.Fatalf("merge must fill empty fields only: %+v", cy)
	}
	if count(t, ctx, `SELECT COUNT(*) FROM contacts WHERE first_name='Nora'`) != 1 {
		t.Fatal("a person with no email or phone is imported")
	}

	var stages []string
	rows, _ := ctx.AppDB().Query(`SELECT s.name||'/'||s.category FROM crm_pipeline_stages s JOIN crm_pipelines p ON p.id=s.pipeline_id WHERE p.name='Sales' ORDER BY s.position`)
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		stages = append(stages, s)
	}
	rows.Close()
	if strings.Join(stages, ",") != "Lead/open,Proposal/open,Won/won,Lost/lost" {
		t.Fatalf("stages=%v", stages)
	}
	var oppID int64
	var stage, status, currency string
	var value float64
	if err := ctx.AppDB().QueryRow(`SELECT o.id, s.name, o.status, o.value, o.currency FROM crm_opportunities o JOIN crm_pipeline_stages s ON s.id=o.stage_id WHERE o.title='Acme website' AND o.contact_id=?`, ana.ID).
		Scan(&oppID, &stage, &status, &value, &currency); err != nil || stage != "Proposal" || status != "open" || value != 5000 || currency != "EUR" {
		t.Fatalf("deal 100: %s %s %v %s err=%v", stage, status, value, currency, err)
	}
	if err := ctx.AppDB().QueryRow(`SELECT s.name, o.status FROM crm_opportunities o JOIN crm_pipeline_stages s ON s.id=o.stage_id WHERE o.title='Ben retainer'`).Scan(&stage, &status); err != nil || stage != "Won" || status != "won" {
		t.Fatalf("won deal: %s %s %v", stage, status, err)
	}
	var body string
	if err := ctx.AppDB().QueryRow(`SELECT body FROM contact_activities WHERE contact_id=? AND kind='note'`, ana.ID).Scan(&body); err != nil || body != "Met at the fair.\nWants a quote & a demo" {
		t.Fatalf("note=%q err=%v", body, err)
	}
	if count(t, ctx, `SELECT COUNT(*) FROM contact_activities WHERE contact_id=? AND kind='call'`, ana.ID) != 1 {
		t.Fatal("the call on Ana's deal is on her timeline")
	}
	if refs := externalRefsFor(ctx.AppDB(), "test-proj", refContact, ana.ID); len(refs) != 1 || refs[0].URL != "https://app.pipedrive.com/person/1" {
		t.Fatalf("refs=%+v", refs)
	}
	// No verification, events or other app calls during the import.
	if n := count(t, ctx, `SELECT COUNT(*) FROM crm_event_outbox`); n != outboxBefore {
		t.Fatalf("import queued %d events", n-outboxBefore)
	}
	if count(t, ctx, `SELECT COUNT(*) FROM contact_channels WHERE verification_checked_at IS NOT NULL`) != 0 {
		t.Fatal("import verified emails")
	}

	// A second run changes nothing.
	second := runCRMImport(t, ctx, pipedriveSource, false)
	if second.Created != 0 || second.Updated != 0 || second.Unchanged == 0 {
		t.Fatalf("second run: %+v", second)
	}

	// Someone edits Ana's company in CRM; Pipedrive changes her organization
	// and last name, and wins the deal.
	if _, err := ctx.AppDB().Exec(`UPDATE contacts SET company='Acme (typed)' WHERE id=?`, ana.ID); err != nil {
		t.Fatal(err)
	}
	f.pipedrive["list_persons"][0]["org_name"] = "Acme Ltd"
	f.pipedrive["list_persons"][0]["last_name"] = "López"
	f.pipedrive["list_deals"][0]["status"] = "won"
	f.pipedrive["list_deals"][0]["value"] = 7000
	f.pipedrive["list_deals"][0]["close_time"] = "2026-12-01 08:00:00"
	third := runCRMImport(t, ctx, pipedriveSource, false)
	if third.Created != 0 || third.Updated != 2 {
		t.Fatalf("third run: %+v", third)
	}
	ana = contactByEmail(t, ctx, "ana@x.test")
	if ana.Company != "Acme (typed)" || ana.LastName != "López" {
		t.Fatalf("CRM edit must survive, imported field must follow: %+v", ana)
	}
	if err := ctx.AppDB().QueryRow(`SELECT s.name, o.status, o.value FROM crm_opportunities o JOIN crm_pipeline_stages s ON s.id=o.stage_id WHERE o.id=?`, oppID).Scan(&stage, &status, &value); err != nil || stage != "Won" || status != "won" || value != 7000 {
		t.Fatalf("edited deal updates in place: %s %s %v %v", stage, status, value, err)
	}
	if count(t, ctx, `SELECT COUNT(*) FROM crm_opportunities`) != 2 {
		t.Fatal("an edited deal must not create a second opportunity")
	}
	for _, call := range f.calls {
		if !strings.Contains(call, " list_") {
			t.Fatalf("import called %s", call)
		}
	}
}

func TestMailchimpImport(t *testing.T) {
	member := func(hash, email, status string, tags ...string) map[string]any {
		var tagRows []map[string]any
		for _, tag := range tags {
			tagRows = append(tagRows, map[string]any{"name": tag})
		}
		return map[string]any{"id": hash, "web_id": 7, "email_address": email, "status": status,
			"merge_fields": map[string]any{"FNAME": strings.Split(email, "@")[0], "LNAME": "", "PHONE": ""}, "tags": tagRows}
	}
	f := &fakeService{
		audiences: []map[string]any{{"id": "a1", "web_id": 1, "name": "Newsletter"}, {"id": "a2", "web_id": 2, "name": "Customers"}},
		members: map[string][]map[string]any{
			"a1": {member("h-ana", "ana@x.test", "subscribed", "VIP"), member("h-bob", "bob@x.test", "unsubscribed"),
				member("h-carl", "carl@x.test", "cleaned"), member("h-dan", "dan@x.test", "pending")},
			// The same person in a second audience has the same subscriber hash.
			"a2": {member("h-ana", "ana@x.test", "subscribed", "Customer")},
		},
	}
	platform := &crmRecordingPlatform{}
	ctx := newImportCtx(t, f, tk.WithPlatform(platform))
	outboxBefore := count(t, ctx, `SELECT COUNT(*) FROM crm_event_outbox`)

	preview := runCRMImport(t, ctx, mailchimpSource, true)
	if preview.Created == 0 || count(t, ctx, `SELECT COUNT(*) FROM contacts`) != 0 || count(t, ctx, `SELECT COUNT(*) FROM contact_lists`) != 0 || len(platform.calls) != 0 {
		t.Fatalf("preview wrote: %+v calls=%v", preview, platform.calls)
	}

	first := runCRMImport(t, ctx, mailchimpSource, false)
	if note(first, "member:a1/h-dan") == "" {
		t.Fatalf("pending member is skipped: %+v", first)
	}
	ana := contactByEmail(t, ctx, "ana@x.test")
	if count(t, ctx, `SELECT COUNT(*) FROM contact_list_members WHERE contact_id=?`, ana.ID) != 2 {
		t.Fatal("a member of two audiences is on both lists")
	}
	if count(t, ctx, `SELECT COUNT(*) FROM contact_tags WHERE contact_id=? AND tag_name IN ('VIP','Customer')`, ana.ID) != 2 {
		t.Fatal("Mailchimp tags become tags")
	}
	if n := count(t, ctx, `SELECT COUNT(*) FROM crm_event_outbox`); n != outboxBefore {
		t.Fatalf("import queued %d events", n-outboxBefore)
	}
	statusOf := func(email string) string {
		var s string
		_ = ctx.AppDB().QueryRow(`SELECT ds.status FROM contact_channels cc JOIN contact_channel_delivery_state ds ON ds.channel_id=cc.id AND ds.transport='email' WHERE cc.value=?`, email).Scan(&s)
		return s
	}
	if statusOf("bob@x.test") != "unsubscribed" || statusOf("carl@x.test") != "hard_bounced" || statusOf("ana@x.test") != "active" {
		t.Fatalf("statuses bob=%s carl=%s ana=%s", statusOf("bob@x.test"), statusOf("carl@x.test"), statusOf("ana@x.test"))
	}
	var suppressed []string
	for _, call := range platform.calls {
		if call.Tool == "suppression_add" {
			suppressed = append(suppressed, call.Input["address"].(string))
		}
	}
	if strings.Join(suppressed, ",") != "bob@x.test,carl@x.test" {
		t.Fatalf("suppression_add for %v", suppressed)
	}

	second := runCRMImport(t, ctx, mailchimpSource, false)
	if second.Created != 0 || second.Updated != 0 {
		t.Fatalf("second run: %+v", second)
	}

	// Bob resubscribes in Mailchimp: CRM keeps him unsubscribed.
	f.members["a1"][1]["status"] = "subscribed"
	third := runCRMImport(t, ctx, mailchimpSource, false)
	if !strings.Contains(note(third, "member:a1/h-bob"), "left unsubscribed") || statusOf("bob@x.test") != "unsubscribed" {
		t.Fatalf("resubscribed: %q status=%s", note(third, "member:a1/h-bob"), statusOf("bob@x.test"))
	}
}

func TestImportFieldValue(t *testing.T) {
	cases := []struct {
		current, previous string
		owned             bool
		incoming, want    string
		keep              bool
	}{
		{"", "", false, "Acme", "Acme", true},
		{"Acme", "Acme", true, "Acme Ltd", "Acme Ltd", true},
		{"Typed", "Acme", true, "Acme Ltd", "Typed", false},
		{"Typed", "", false, "Acme", "Typed", false},
		{"Acme", "Acme", true, "", "Acme", true},
	}
	for _, c := range cases {
		got, keep := importFieldValue(c.current, c.previous, c.owned, c.incoming)
		if got != c.want || keep != c.keep {
			t.Errorf("%+v: got %q %v", c, got, keep)
		}
	}
}

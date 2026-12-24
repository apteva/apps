package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// Regression tests for the 0.13.0 audit: one per defect.

func auditCtx(t *testing.T, opts ...tk.Option) *sdk.AppCtx {
	t.Helper()
	ctx := newTestCtx(t, opts...)
	ctx.AppDB().SetMaxOpenConns(1)
	return ctx
}

func auditExec(t *testing.T, ctx *sdk.AppCtx, query string, args ...any) {
	t.Helper()
	if _, err := ctx.AppDB().Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func auditValue[T any](t *testing.T, ctx *sdk.AppCtx, query string, args ...any) T {
	t.Helper()
	var v T
	if err := ctx.AppDB().QueryRow(query, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return v
}

func auditEmailContact(t *testing.T, ctx *sdk.AppCtx, name, email string) *Contact {
	t.Helper()
	return mustCreate(t, ctx, map[string]any{"display_name": name, "channels": []any{map[string]any{"kind": "email", "value": email}}})
}

func auditGateway(t *testing.T, answer func(project string) int) *[]string {
	t.Helper()
	delivered := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event struct {
			Project string         `json:"project_id"`
			Data    map[string]any `json:"data"`
		}
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Error(err)
		}
		status := answer(event.Project)
		if status == 200 {
			delivered = append(delivered, event.Project+":"+anyString(event.Data["n"]))
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("APTEVA_GATEWAY_URL", srv.URL)
	t.Setenv("APTEVA_OUTBOUND_TOKEN", "x")
	return &delivered
}

func TestOutboxRejectedEventDoesNotBlockOthers(t *testing.T) {
	ctx := auditCtx(t)
	auditExec(t, ctx, `DELETE FROM crm_event_outbox`)
	auditExec(t, ctx, `INSERT INTO crm_event_outbox(project_id,topic,payload) VALUES('dead','a','{"n":"1"}'),('bad','a','not json'),('bad','a','{"n":"2"}'),('alive','a','{"n":"3"}')`)
	delivered := auditGateway(t, func(project string) int {
		if project == "dead" {
			return 403
		}
		return 200
	})
	if err := flushCRMEvents(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*delivered, " "); got != "bad:2 alive:3" {
		t.Fatalf("delivered %q", got)
	}
	if n := auditValue[int](t, ctx, `SELECT COUNT(*) FROM crm_event_outbox WHERE parked_at IS NOT NULL AND delivered_at IS NULL AND last_error<>''`); n != 2 {
		t.Fatalf("parked=%d, want the rejected and the malformed event", n)
	}
}

func TestOutboxTransientFailureDelaysOnlyItsProjectInOrder(t *testing.T) {
	ctx := auditCtx(t)
	auditExec(t, ctx, `DELETE FROM crm_event_outbox`)
	// More waiting events than one batch holds, ahead of the healthy project.
	for i := 0; i < outboxBatch+20; i++ {
		auditExec(t, ctx, `INSERT INTO crm_event_outbox(project_id,topic,payload) VALUES('slow','a',?)`, fmt.Sprintf(`{"n":"%d"}`, i))
	}
	auditExec(t, ctx, `INSERT INTO crm_event_outbox(project_id,topic,payload) VALUES('alive','a','{"n":"x"}')`)
	down, calls := true, 0
	delivered := auditGateway(t, func(project string) int {
		if project == "slow" {
			calls++
			if down {
				return 429
			}
		}
		return 200
	})
	if err := flushCRMEvents(context.Background(), ctx); err == nil {
		t.Fatal("the failure must be reported")
	}
	if got := strings.Join(*delivered, " "); got != "alive:x" || calls != 1 {
		t.Fatalf("delivered %q after %d slow calls", got, calls)
	}
	if err := flushCRMEvents(context.Background(), ctx); err != nil || calls != 1 {
		t.Fatalf("project retried before its backoff: calls=%d err=%v", calls, err)
	}
	down = false
	auditExec(t, ctx, `UPDATE crm_event_outbox SET next_attempt_at=NULL`)
	if err := flushCRMEvents(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if len(*delivered) != outboxBatch+21 {
		t.Fatalf("delivered %d", len(*delivered))
	}
	for i, got := range (*delivered)[1:] {
		if got != fmt.Sprintf("slow:%d", i) {
			t.Fatalf("event %d is %s: order lost", i, got)
		}
	}
}

func TestOutboxStatusClassesAndBackoff(t *testing.T) {
	for status, want := range map[int]bool{400: true, 403: true, 404: false, 409: true, 401: false, 408: false, 429: false, 500: false, 503: false} {
		if permanentGatewayStatus(status) != want {
			t.Errorf("status %d permanent=%v", status, !want)
		}
	}
	if outboxBackoff(1) != 2*time.Second || outboxBackoff(50) != outboxMaxBackoff {
		t.Fatalf("backoff %v %v", outboxBackoff(1), outboxBackoff(50))
	}
}

func TestGlobalWorkerRunsOncePerTick(t *testing.T) {
	ctx := auditCtx(t)
	runs := 0
	worker := oncePerTick("test", 40*time.Millisecond, func(context.Context, *sdk.AppCtx) error { runs++; return nil })
	for i := 0; i < 5; i++ { // one tick, five projects
		_ = worker(context.Background(), ctx)
	}
	if runs != 1 {
		t.Fatalf("runs=%d in one tick", runs)
	}
	time.Sleep(40 * time.Millisecond)
	_ = worker(context.Background(), ctx)
	if runs != 2 {
		t.Fatalf("runs=%d after the next tick", runs)
	}
}

func TestRetentionKeepsRecentAndActiveDuplicateProtection(t *testing.T) {
	ctx := auditCtx(t)
	auditExec(t, ctx, `INSERT INTO crm_processed_messaging_events(project_id,source_install_id,event_id,processed_at) VALUES('p',1,'old',datetime('now','-91 days')),('p',1,'new',datetime('now','-89 days'))`)
	auditExec(t, ctx, `INSERT INTO crm_delivery_event_contributions(project_id,source_install_id,event_id,channel_id,transport,occurred_at,active_soft) VALUES
		('p',1,'old',1,'email',strftime('%Y-%m-%dT%H:%M:%fZ','now','-91 days'),0),('p',1,'active',1,'email',strftime('%Y-%m-%dT%H:%M:%fZ','now','-91 days'),1),('p',1,'new',1,'email',strftime('%Y-%m-%dT%H:%M:%fZ','now'),0)`)
	if err := pruneProcessedEvents(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if got := auditValue[string](t, ctx, `SELECT group_concat(event_id) FROM crm_processed_messaging_events`); got != "new" {
		t.Fatalf("processed events left: %s", got)
	}
	if got := auditValue[string](t, ctx, `SELECT group_concat(event_id) FROM (SELECT event_id FROM crm_delivery_event_contributions ORDER BY event_id)`); got != "active,new" {
		t.Fatalf("contributions left: %s", got)
	}
}

const auditEmailStatus = `SELECT s.status FROM contact_channel_delivery_state s JOIN contact_channels c ON c.id=s.channel_id WHERE s.transport='email' AND c.contact_id=?`

func auditReconcile(t *testing.T, ctx *sdk.AppCtx, items ...messagingSuppression) {
	t.Helper()
	time.Sleep(2 * time.Millisecond)
	if _, _, err := reconcileProjectSuppressionState(ctx.AppDB(), "test-proj", items, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
}

func TestImportedUnsubscribeSurvivesReconcileUntilMessagingReleasesIt(t *testing.T) {
	platform := &suppressionListPlatform{}
	ctx := auditCtx(t, tk.WithPlatform(platform))
	c := auditEmailContact(t, ctx, "U", "u@x.test")
	if _, err := markImportedEmailUndeliverable(ctx.AppDB(), "test-proj", c.ID, "u@x.test", "unsubscribed", "unsubscribe (Mailchimp import)"); err != nil {
		t.Fatal(err)
	}
	auditReconcile(t, ctx)
	if got := auditValue[string](t, ctx, auditEmailStatus, c.ID); got != "unsubscribed" {
		t.Fatalf("status after reconcile = %s", got)
	}
	full, _ := dbGetByID(ctx.AppDB(), "test-proj", c.ID)
	if addr, err := resolveContactAddress(ctx.AppDB(), "test-proj", full, "email"); err == nil {
		t.Fatalf("unsubscribed address is still sendable: %+v", addr)
	}
	// Messaging learns about it, once.
	for i := 0; i < 2; i++ {
		if err := (&App{}).retryMessagingSuppressions(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if platform.addCalls != 1 {
		t.Fatalf("suppression_add calls = %d", platform.addCalls)
	}
	held := messagingSuppression{Channel: "email", Kind: "address", Address: "u@x.test", Reason: "unsubscribe (Mailchimp import)", Source: "crm"}
	auditReconcile(t, ctx, held)
	if got := auditValue[string](t, ctx, auditEmailStatus, c.ID); got != "unsubscribed" {
		t.Fatalf("status while suppressed = %s", got)
	}
	// Someone removes the suppression in Messaging: a genuine release.
	auditReconcile(t, ctx)
	if got := auditValue[string](t, ctx, auditEmailStatus, c.ID); got != "active" {
		t.Fatalf("status after release = %s", got)
	}
}

func TestStatusFromSuppressionStillClears(t *testing.T) {
	ctx := auditCtx(t)
	c := auditEmailContact(t, ctx, "S", "s@x.test")
	auditReconcile(t, ctx, messagingSuppression{Channel: "email", Kind: "address", Address: "s@x.test", Reason: "unsubscribe"})
	if got := auditValue[string](t, ctx, auditEmailStatus, c.ID); got != "unsubscribed" {
		t.Fatalf("status = %s", got)
	}
	auditReconcile(t, ctx)
	if got := auditValue[string](t, ctx, auditEmailStatus, c.ID); got != "active" {
		t.Fatalf("status after un-suppress = %s", got)
	}
}

type lostReplyPlatform struct {
	*idempotentMessagingPlatform
	loseNext bool
}

func (p *lostReplyPlatform) CallAppResult(app, tool string, in map[string]any, out any) error {
	err := p.idempotentMessagingPlatform.CallAppResult(app, tool, in, out)
	if tool == "send_message" && p.loseNext {
		p.loseNext = false
		return errors.New("context deadline exceeded")
	}
	return err
}

func auditClock(t *testing.T, offset *time.Duration) {
	t.Helper()
	sendClock = func() time.Time { return time.Now().Add(*offset) }
	t.Cleanup(func() { sendClock = time.Now })
}

func TestUncertainSendRetryAcrossWindowDoesNotSendTwice(t *testing.T) {
	p := &lostReplyPlatform{newIdempotentMessagingPlatform(), true}
	ctx := newTestCtx(t, tk.WithPlatform(p))
	var offset time.Duration
	auditClock(t, &offset)
	c := mustCreate(t, ctx, map[string]any{"display_name": "A", "channels": []any{map[string]any{"kind": "phone", "value": "+420123456789"}}})
	args := map[string]any{"id": c.ID, "channel": "sms", "body": "Hello", "from": "+447380368854"}
	if _, err := (&App{}).toolSendMessage(ctx, args); err == nil {
		t.Fatal("the lost reply must surface as an error")
	}
	offset = 3 * outboundIdempotencyWindow
	if _, err := (&App{}).toolSendMessage(ctx, args); err != nil {
		t.Fatal(err)
	}
	if p.createdMessages != 1 {
		t.Fatalf("Messaging sent %d messages for one", p.createdMessages)
	}
	// Once settled, the same words are a new message.
	offset = 6 * outboundIdempotencyWindow
	if _, err := (&App{}).toolSendMessage(ctx, args); err != nil {
		t.Fatal(err)
	}
	if p.createdMessages != 2 {
		t.Fatalf("a later message was swallowed: %d", p.createdMessages)
	}
}

func TestDefiniteSendFailureCanBeRetriedAtOnce(t *testing.T) {
	p := newIdempotentMessagingPlatform()
	ctx := newTestCtx(t, tk.WithPlatform(p))
	c := mustCreate(t, ctx, map[string]any{"display_name": "A", "channels": []any{map[string]any{"kind": "phone", "value": "+420123456789"}}})
	args := map[string]any{"id": c.ID, "channel": "sms", "body": "Hello", "from": "+447380368854"}
	p.sendResponse = map[string]any{"id": 5, "status": "failed", "status_reason": "no credit"}
	if _, err := (&App{}).toolSendMessage(ctx, args); err == nil {
		t.Fatal("expected a failure")
	}
	failedKey := strArg(p.calls[len(p.calls)-1].Input, "idempotency_key")
	p.sendResponse = nil
	for i := 0; i < 2; i++ {
		if _, err := (&App{}).toolSendMessage(ctx, args); err != nil {
			t.Fatal(err)
		}
	}
	if p.createdMessages != 1 {
		t.Fatalf("messages=%d, want one retry and one duplicate caught", p.createdMessages)
	}
	if p.messagesByKey[failedKey] != nil {
		t.Fatal("the retry reused the failed message's key")
	}
}

func TestMergeKeepsOptOutSpamAndExternalRefs(t *testing.T) {
	ctx := auditCtx(t)
	db := ctx.AppDB()
	loser, winner := auditEmailContact(t, ctx, "L", "l@x.test"), auditEmailContact(t, ctx, "W", "w@x.test")
	if err := saveExternalRef(db, "test-proj", refContact, loser.ID, externalRef{Source: "pipedrive", ExternalID: "person:1", Imported: map[string]string{"company": "Old"}}); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(dbSetAttribute(db, "test-proj", loser.ID, "do_not_contact", true, "human"), dbSetAttribute(db, "test-proj", winner.ID, "do_not_contact", false, "human")); err != nil {
		t.Fatal(err)
	}
	auditExec(t, ctx, `UPDATE contacts SET status='spam' WHERE id=?`, loser.ID)
	if err := dbMerge(db, "test-proj", loser.ID, winner.ID, "", "test"); err != nil {
		t.Fatal(err)
	}
	if auditValue[int](t, ctx, `SELECT value_bool FROM contact_attributes a JOIN contact_attribute_defs d ON d.id=a.def_id WHERE a.contact_id=? AND d.key='do_not_contact'`, winner.ID) != 1 {
		t.Error("the merge dropped do_not_contact")
	}
	if got := auditValue[string](t, ctx, `SELECT status FROM contacts WHERE id=?`, winner.ID); got != "spam" {
		t.Errorf("winner status = %s", got)
	}
	if got := auditValue[int64](t, ctx, `SELECT local_id FROM crm_external_refs WHERE external_id='person:1'`); got != winner.ID {
		t.Errorf("external ref stays on %d", got)
	}
}

func TestPipedriveReimportRelinksContactAndPipeline(t *testing.T) {
	f := pipedriveFixture()
	f.pipedrive["list_notes"] = append(f.pipedrive["list_notes"], map[string]any{"id": 901, "content": "deal only note", "deal_id": f.pipedrive["list_deals"][0]["id"], "active_flag": true},
		map[string]any{"id": 902, "content": "person note", "person_id": 1, "active_flag": true})
	ctx := newImportCtx(t, f)
	runCRMImport(t, ctx, "pipedrive", false)
	where := func() string {
		return auditValue[string](t, ctx, `SELECT c.first_name||'/'||p.name||'/'||s.name FROM crm_opportunities o JOIN contacts c ON c.id=o.contact_id JOIN crm_pipelines p ON p.id=o.pipeline_id JOIN crm_pipeline_stages s ON s.id=o.stage_id WHERE o.title='Acme website'`)
	}
	before := where()
	f.pipedrive["list_deals"][0]["person_id"] = 2
	f.pipedrive["list_pipelines"] = append(f.pipedrive["list_pipelines"], map[string]any{"id": 2, "name": "Other", "active": true})
	f.pipedrive["list_stages"] = append(f.pipedrive["list_stages"], map[string]any{"id": 20, "name": "X", "pipeline_id": 2, "order_nr": 1, "active_flag": true})
	f.pipedrive["list_deals"][0]["pipeline_id"], f.pipedrive["list_deals"][0]["stage_id"] = 2, 20
	notes := f.pipedrive["list_notes"]
	notes[len(notes)-1]["person_id"] = 2
	if s := runCRMImport(t, ctx, "pipedrive", false); s.Failed != 0 {
		t.Fatalf("failed: %v", s.FailedItems)
	}
	if got := where(); got != "Ben/Other/X" {
		t.Fatalf("deal is at %s (was %s)", got, before)
	}
	for _, body := range []string{"deal only note", "person note"} {
		if got := auditValue[string](t, ctx, `SELECT c.first_name FROM contact_activities a JOIN contacts c ON c.id=a.contact_id WHERE a.body=?`, body); got != "Ben" {
			t.Errorf("%q belongs to %s", body, got)
		}
	}
}

func TestImportSkipsOnlyInvalidChannel(t *testing.T) {
	f := pipedriveFixture()
	f.pipedrive["list_persons"][0]["email"] = []map[string]any{{"value": "ana at x", "primary": true}, {"value": "ana@x.test"}}
	f.pipedrive["list_persons"][0]["phone"] = []map[string]any{{"value": "call office", "primary": true}}
	ctx := newImportCtx(t, f)
	s := runCRMImport(t, ctx, "pipedrive", false)
	if s.Failed != 0 {
		t.Fatalf("failed: %v", s.FailedItems)
	}
	if got := auditValue[string](t, ctx, `SELECT primary_email FROM contacts WHERE first_name='Ana'`); got != "ana@x.test" {
		t.Fatalf("primary email = %s", got)
	}
	if auditValue[int](t, ctx, `SELECT COUNT(*) FROM crm_opportunities o JOIN contacts c ON c.id=o.contact_id WHERE c.first_name='Ana'`) == 0 {
		t.Fatal("the person's deal was dropped")
	}
	noted := false
	for _, item := range s.SkippedItems {
		noted = noted || strings.Contains(item.Reason, `email "ana at x"`) && strings.Contains(item.Reason, `phone "call office"`)
	}
	if !noted {
		t.Fatalf("no note about the skipped channels: %v", s.SkippedItems)
	}
}

func TestPossibleMatchIgnoresPublicMailDomains(t *testing.T) {
	ctx := auditCtx(t)
	auditEmailContact(t, ctx, "A", "a@gmail.com")
	company := auditEmailContact(t, ctx, "B", "b@acme.test")
	if _, fuzzy, err := matchInboundContact(ctx.AppDB(), "test-proj", "email", "z@gmail.com"); err != nil || len(fuzzy) != 0 {
		t.Fatalf("gmail matches %v err=%v", fuzzy, err)
	}
	if _, fuzzy, _ := matchInboundContact(ctx.AppDB(), "test-proj", "email", "z@acme.test"); len(fuzzy) != 1 || fuzzy[0] != company.ID {
		t.Fatalf("company matches %v", fuzzy)
	}
}

func TestListMessageablePagesThroughEveryContact(t *testing.T) {
	ctx := auditCtx(t)
	for i := 0; i < 5; i++ {
		auditEmailContact(t, ctx, fmt.Sprint(i), fmt.Sprintf("p%d@x.test", i))
	}
	seen, cursor := map[int64]bool{}, ""
	for page := 0; page < 10; page++ {
		out, err := (&App{}).toolListMessageable(ctx, map[string]any{"channel": "email", "limit": 2, "cursor": cursor})
		if err != nil {
			t.Fatal(err)
		}
		result := out.(map[string]any)
		for _, c := range result["contacts"].([]MessageableContact) {
			if seen[c.ID] {
				t.Fatalf("contact %d repeated", c.ID)
			}
			seen[c.ID] = true
		}
		// An edit between pages must not hide a contact not seen yet.
		auditExec(t, ctx, `UPDATE contacts SET updated_at=datetime('now','+1 hour')`)
		if result["has_more"] != true {
			break
		}
		cursor = result["next_cursor"].(string)
	}
	if len(seen) != 5 {
		t.Fatalf("saw %d of 5 contacts", len(seen))
	}
}

func TestEncodedContactNamesAreDecoded(t *testing.T) {
	for raw, want := range map[string]string{
		`=?utf-8?q?Pinterest?= <x@y.test>`:                        "Pinterest",
		`"=?UTF-8?B?Wm/DqQ==?=" <x@y.test>`:                       "Zoé",
		`=?windows-1252?Q?Ren=E9?= =?windows-1252?Q?e?= <x@y.te>`: "Renée",
		`Plain Name <x@y.test>`:                                   "Plain Name",
	} {
		if got := parseFromName("x@y.test", map[string]any{"from": raw}); got != want {
			t.Errorf("%s: %q, want %q", raw, got, want)
		}
	}
	ctx := auditCtx(t)
	encoded, plain := auditEmailContact(t, ctx, "a", "a@x.test"), auditEmailContact(t, ctx, "Bo =? odd", "b@x.test")
	auditExec(t, ctx, `UPDATE contacts SET display_name='=?utf-8?q?Pinterest?=' WHERE id=?`, encoded.ID)
	if err := decodeStoredNames(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if got := auditValue[string](t, ctx, `SELECT display_name FROM contacts WHERE id=?`, encoded.ID); got != "Pinterest" {
		t.Fatalf("stored name = %q", got)
	}
	if got := auditValue[string](t, ctx, `SELECT display_name FROM contacts WHERE id=?`, plain.ID); got != "Bo =? odd" {
		t.Fatalf("plain name changed to %q", got)
	}
	// It runs once: a later encoded-looking name is the operator's own.
	auditExec(t, ctx, `UPDATE contacts SET display_name='=?utf-8?q?Kept?=' WHERE id=?`, encoded.ID)
	if err := decodeStoredNames(context.Background(), ctx); err != nil {
		t.Fatal(err)
	}
	if got := auditValue[string](t, ctx, `SELECT display_name FROM contacts WHERE id=?`, encoded.ID); got != "=?utf-8?q?Kept?=" {
		t.Fatalf("clean-up ran twice: %q", got)
	}
}

func TestDeliverabilityEventOnlyOnChange(t *testing.T) {
	ctx := auditCtx(t, tk.WithPlatform(newIdempotentMessagingPlatform()))
	auditEmailContact(t, ctx, "A", "o@x.test")
	count := func() int {
		return auditValue[int](t, ctx, `SELECT COUNT(*) FROM crm_event_outbox WHERE topic='contact.channel.deliverability.changed'`)
	}
	send := func(id, kind string, permanent bool) {
		t.Helper()
		if err := (&App{}).handleMessagingDeliveryEvent(ctx, sdk.Event{ProjectID: "test-proj", SourceInstallID: 42, Data: map[string]any{
			"event_id": id, "channel": "email", "kind": kind, "permanent": permanent, "recipient": "o@x.test", "occurred_at": time.Now().UTC().Format(time.RFC3339Nano)}}); err != nil {
			t.Fatal(err)
		}
	}
	start := count()
	send("1", "opened", false)
	send("2", "clicked", false)
	send("3", "delivered", false)
	if got := count() - start; got != 0 {
		t.Fatalf("%d events without a change", got)
	}
	send("4", "bounced", true)
	send("5", "opened", false)
	if got := count() - start; got != 1 {
		t.Fatalf("%d events for one hard bounce", got)
	}
}

func TestSegmentCountUsesFreshCache(t *testing.T) {
	ctx := auditCtx(t)
	db := ctx.AppDB()
	s, err := dbSegmentCreate(db, "test-proj", &Segment{Name: "all", Kind: "dynamic", Definition: json.RawMessage(`[]`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbSegmentCount(db, "test-proj", s); err != nil {
		t.Fatal(err)
	}
	auditEmailContact(t, ctx, "new", "n@x.test")
	read := func() int64 {
		cached, err := dbSegmentGet(db, "test-proj", s.ID)
		if err != nil {
			t.Fatal(err)
		}
		n, err := dbSegmentCount(db, "test-proj", cached)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := read(); n != 0 {
		t.Fatalf("count=%d: the fresh cache was ignored", n)
	}
	auditExec(t, ctx, `UPDATE contact_segments SET cached_at=datetime('now','-10 minutes')`)
	if n := read(); n != 1 {
		t.Fatalf("count=%d: the stale cache was used", n)
	}
}

func TestConversationReadIsSmallByDefault(t *testing.T) {
	ctx := auditCtx(t)
	c := auditEmailContact(t, ctx, "R", "r@x.test")
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	convo, err := dbConversationCreate(tx, "test-proj", c.ID, "email", "S", "", "2026-12-01T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 25; i++ {
		if _, err := logMessageActivity(ctx.AppDB(), logMessageActivityInput{ProjectID: "test-proj", ContactID: c.ID, Kind: ActivityKindEmailReceived, Body: strings.Repeat("é", 5000), ConversationID: convo, OccurredAt: fmt.Sprintf("2026-12-01T00:00:%02dZ", i)}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(extra map[string]any) (map[string]any, []*Activity) {
		args := map[string]any{"conversation_id": convo}
		for k, v := range extra {
			args[k] = v
		}
		out, err := (&App{}).toolGetConversation(ctx, args)
		if err != nil {
			t.Fatal(err)
		}
		result := out.(map[string]any)
		return result, result["activities"].([]*Activity)
	}
	out, acts := read(nil)
	if len(acts) != 20 || out["has_more"] != true || out["next_activity_offset"] != 20 || !acts[0].BodyTruncated || acts[0].BodyLength != 5000 || len([]rune(acts[0].Body)) != conversationBodyLimit+1 {
		t.Fatalf("default read: %d activities, more=%v next=%v truncated=%v", len(acts), out["has_more"], out["next_activity_offset"], acts[0].BodyTruncated)
	}
	if out, acts = read(map[string]any{"activity_offset": 20, "full_bodies": true}); len(acts) != 5 || out["has_more"] != false || acts[0].BodyTruncated {
		t.Fatalf("second page: %d activities more=%v", len(acts), out["has_more"])
	}
	// Other apps pass activity_limit and rely on whole bodies.
	if _, acts = read(map[string]any{"activity_limit": 100}); len(acts) != 25 || acts[0].BodyTruncated {
		t.Fatalf("explicit limit: %d activities truncated=%v", len(acts), acts[0].BodyTruncated)
	}
}

func TestStatsReadBothTimestampFormatsAtPeriodEdges(t *testing.T) {
	ctx := auditCtx(t)
	c := auditEmailContact(t, ctx, "T", "t@x.test")
	auditExec(t, ctx, `DELETE FROM contact_activities`)
	for _, at := range []string{"2026-12-18T00:00:00Z", "2026-12-18 00:00:00", "2026-12-24T23:59:59Z", "2026-12-17T23:59:59Z", "2026-12-11 00:00:00", "2026-12-10T23:59:59Z", "2026-12-25T00:00:00Z", "2026-12-18T01:00:00+02:00"} {
		auditExec(t, ctx, `INSERT INTO contact_activities(project_id,contact_id,kind,body,occurred_at) VALUES('test-proj',?,'email_received','x',?)`, c.ID, at)
	}
	stats, err := dbActivityStats(ctx.AppDB(), []string{"test-proj"}, 7, false, time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if stats.Totals.MessagesReceived != 3 || stats.Previous.MessagesReceived != 3 || stats.Daily[0].MessagesReceived != 2 || stats.Daily[6].MessagesReceived != 1 {
		t.Fatalf("current=%d previous=%d daily=%+v", stats.Totals.MessagesReceived, stats.Previous.MessagesReceived, stats.Daily)
	}
}

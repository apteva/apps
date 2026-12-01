package main

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

const aptevaMailConn = int64(5)

// fakeAptevaMail stands in for the hosted Apteva Mail API behind connection 5.
type fakeAptevaMail struct {
	*stubPlatform
	mu        sync.Mutex
	domain    string
	inbox     []map[string]any // ordered by id
	sent      []map[string]any
	sendReply *sdk.ExecuteResult // overrides the next send answers when set
	sendErr   error
	listErr   *sdk.ExecuteResult
	nextID    int
}

func newFakeAptevaMail() *fakeAptevaMail {
	return &fakeAptevaMail{
		stubPlatform: &stubPlatform{
			connectionSlugs:  map[int64]string{aptevaMailConn: aptevaMailSlug},
			bindingsOverride: map[string]any{"email_provider": map[string]any{"ids": []any{float64(aptevaMailConn)}, "default_id": float64(aptevaMailConn)}},
		},
		domain: "demo.apteva.dev",
		nextID: 100,
	}
}

func (f *fakeAptevaMail) receive(from, to, subject, messageID, inReplyTo string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	f.inbox = append(f.inbox, map[string]any{
		"id": f.nextID, "direction": "in", "from": from, "to": []string{to}, "subject": subject,
		"text": "body " + subject, "message_id": messageID, "in_reply_to": inReplyTo,
		"references": []string{}, "delivered_to": []string{to}, "created_at": "2026-12-01T10:00:00Z",
	})
	return f.nextID
}

func reply(status int, v any) *sdk.ExecuteResult {
	b, _ := json.Marshal(v)
	return &sdk.ExecuteResult{Success: status < 300, Status: status, Data: b}
}

func (f *fakeAptevaMail) ExecuteIntegrationTool(connID int64, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
	f.stubPlatform.mu.Lock()
	f.stubPlatform.executeCalls = append(f.stubPlatform.executeCalls, executeCall{ConnID: connID, Tool: tool, Input: input})
	f.stubPlatform.mu.Unlock()
	if connID != aptevaMailConn {
		return nil, errors.New("unexpected connection")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch tool {
	case "get_domain":
		return reply(200, map[string]any{"domain": f.domain, "account_id": "sac_test"}), nil
	case "send_email":
		if f.sendErr != nil {
			return nil, f.sendErr
		}
		if f.sendReply != nil {
			return f.sendReply, nil
		}
		f.nextID++
		f.sent = append(f.sent, input)
		return reply(201, map[string]any{"message": map[string]any{"id": f.nextID, "status": "sent", "message_id_header": "<sent-" + itoa(f.nextID) + "@eu-west-1.amazonses.com>"}}), nil
	case "list_messages":
		if f.listErr != nil {
			return f.listErr, nil
		}
		limit := 50
		if n, ok := input["limit"].(int); ok {
			limit = n
		}
		after, cursor := input["after_id"]
		if !cursor {
			var out []map[string]any
			for i := len(f.inbox) - 1; i >= 0 && len(out) < limit; i-- {
				out = append(out, f.inbox[i])
			}
			return reply(200, map[string]any{"messages": out, "has_more": len(f.inbox) > limit}), nil
		}
		afterID := toInt(after)
		var out []map[string]any
		next := afterID
		more := false
		for _, m := range f.inbox {
			if toInt(m["id"]) <= afterID {
				continue
			}
			if len(out) == limit {
				more = true
				break
			}
			out = append(out, m)
			next = toInt(m["id"])
		}
		return reply(200, map[string]any{"messages": out, "has_more": more, "next_after_id": next}), nil
	case "get_message":
		id := toInt(input["message_id"])
		for _, m := range f.inbox {
			if toInt(m["id"]) == id {
				return reply(200, map[string]any{"message": m}), nil
			}
		}
		return reply(404, map[string]any{"error": map[string]any{"code": "not_found", "message": "message not found"}}), nil
	}
	return reply(404, map[string]any{"error": map[string]any{"code": "not_found"}}), nil
}

func toInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	}
	return 0
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func newAptevaMailCtx(t *testing.T, f *fakeAptevaMail) *sdk.AppCtx {
	t.Helper()
	ctx := tk.NewAppCtx(t, "apteva.yaml",
		tk.WithProjectID("test-proj"),
		tk.WithConfig(map[string]string{"webhook_signing_secret": testSNSSecret, "ses_bounce_topic_arn": testSNSTopicARN, "ses_inbound_topic_arn": testSNSTopicARN}),
		tk.WithPlatform(f))
	globalCtx = ctx
	return ctx
}

func (f *fakeAptevaMail) toolsCalled() []string {
	f.stubPlatform.mu.Lock()
	defer f.stubPlatform.mu.Unlock()
	var out []string
	for _, c := range f.stubPlatform.executeCalls {
		out = append(out, c.Tool)
	}
	return out
}

func TestAptevaMailSendersAcceptOnlyTheAccountDomain(t *testing.T) {
	f := newFakeAptevaMail()
	ctx := newAptevaMailCtx(t, f)
	app := &App{}
	for _, bad := range []string{"someone@gmail.com", "gmail.com", "hello@other.apteva.dev", "other.apteva.dev", "x@sub.demo.apteva.dev"} {
		_, err := app.toolSendersCreate(ctx, map[string]any{"address": bad})
		if err == nil || !strings.Contains(err.Error(), "demo.apteva.dev") {
			t.Fatalf("%s: err=%v, want refusal naming the domain", bad, err)
		}
	}
	if _, err := app.toolSendersCreate(ctx, map[string]any{"address": "demo.apteva.dev"}); err != nil {
		t.Fatal(err)
	}
	ident, err := dbFindIdentity(ctx.AppDB(), "test-proj", "email_domain", "demo.apteva.dev")
	if err != nil || ident == nil || ident.Provider != aptevaMailSlug || ident.ProviderConnectionID != aptevaMailConn || !ident.Verified {
		t.Fatalf("identity=%+v err=%v", ident, err)
	}
	if _, err := app.toolSendersCreate(ctx, map[string]any{"address": "Sales@Demo.apteva.dev", "display_name": "Sales"}); err != nil {
		t.Fatal(err)
	}
	sender, _ := dbFindSender(ctx.AppDB(), "test-proj", "email", "sales@demo.apteva.dev")
	if sender == nil || sender.Provider != aptevaMailSlug || !sender.Verified || !sender.SendingEnabled {
		t.Fatalf("sender=%+v", sender)
	}
	for _, tool := range f.toolsCalled() {
		if tool != "get_domain" && tool != "list_messages" {
			t.Fatalf("binding/sender setup called %s; only get_domain and the read-only list_messages cursor probe are allowed (no AWS or DNS)", tool)
		}
	}
	if err := app.refreshSendersFromProviders(ctx, "test-proj"); err != nil {
		t.Fatal(err)
	}
}

func TestAptevaMailSendStoresHeaderAndMapsFields(t *testing.T) {
	f := newFakeAptevaMail()
	ctx := newAptevaMailCtx(t, f)
	app := &App{}
	if _, err := app.toolSendersCreate(ctx, map[string]any{"address": "demo.apteva.dev"}); err != nil {
		t.Fatal(err)
	}
	// Any address on the registered domain can send.
	out, err := app.toolSendMessage(ctx, map[string]any{
		"channel": "email", "from": "hello@demo.apteva.dev", "from_name": "Demo Team", "to": "person@gmail.com",
		"cc": "cc@example.org", "bcc": "audit@example.org", "subject": "Hi", "body": "Hello", "body_html": "<p>Hello</p>",
		"reply_to": "replies@demo.apteva.dev", "in_reply_to": "<orig@x>", "references": []any{"<a@x>", "<orig@x>"},
	})
	if err != nil {
		t.Fatal(err)
	}
	res := out.(map[string]any)
	if res["status"] != "sent" || res["provider_message_id"] != "101" || res["message_id_header"] != "<sent-101@eu-west-1.amazonses.com>" {
		t.Fatalf("send result=%v", res)
	}
	got := f.sent[0]
	if got["from"] != "hello@demo.apteva.dev" || got["from_name"] != "Demo Team" || got["text"] != "Hello" || got["html"] != "<p>Hello</p>" ||
		got["reply_to"] != "replies@demo.apteva.dev" || got["in_reply_to"] != "<orig@x>" || got["references"] != "<a@x> <orig@x>" || got["subject"] != "Hi" {
		t.Fatalf("send_email input=%v", got)
	}
	if key, _ := got["idempotency_key"].(string); key != "messaging-test-proj-1" {
		t.Fatalf("idempotency_key=%q", key)
	}
	var stored struct{ slug, header string }
	if err := ctx.AppDB().QueryRow(`SELECT provider_slug, message_id_header FROM messages WHERE id=1`).Scan(&stored.slug, &stored.header); err != nil || stored.slug != aptevaMailSlug || stored.header != "<sent-101@eu-west-1.amazonses.com>" {
		t.Fatalf("stored=%+v err=%v", stored, err)
	}
	// Addresses off the domain are refused before anything is stored.
	if _, err := app.toolSendMessage(ctx, map[string]any{"channel": "email", "from": "me@gmail.com", "to": "x@example.org", "body": "x"}); err == nil {
		t.Fatal("expected refusal for an address off the domain")
	}
}

func TestAptevaMailSendErrors(t *testing.T) {
	cases := []struct {
		name       string
		reply      *sdk.ExecuteResult
		transport  error
		wantStatus string
		wantReason string
	}{
		{"allowance", reply(429, map[string]any{"error": map[string]any{"code": "included_exhausted", "message": "used up"}}), nil, "failed", "allowance used up"},
		{"too large", reply(413, map[string]any{"error": map[string]any{"code": "too_large", "message": "message is too large (512 KB max)"}}), nil, "failed", "512 KB"},
		{"bad request", reply(400, map[string]any{"error": map[string]any{"code": "invalid_request", "message": "to is required"}}), nil, "failed", "to is required"},
		{"delivery failed", reply(502, map[string]any{"error": map[string]any{"code": "delivery_failed", "message": "not sent"}}), nil, "failed", "could not deliver"},
		{"unavailable", reply(503, map[string]any{"error": map[string]any{"code": "unavailable"}}), nil, "pending", "outcome unknown"},
		{"bare 500", &sdk.ExecuteResult{Status: 500}, nil, "pending", "outcome unknown"},
		{"network", nil, errors.New("connection reset"), "pending", "outcome unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAptevaMail()
			f.sendReply, f.sendErr = tc.reply, tc.transport
			ctx := newAptevaMailCtx(t, f)
			app := &App{}
			if _, err := app.toolSendersCreate(ctx, map[string]any{"address": "hello@demo.apteva.dev"}); err != nil {
				t.Fatal(err)
			}
			out, err := app.toolSendMessage(ctx, map[string]any{"channel": "email", "from": "hello@demo.apteva.dev", "to": "x@example.org", "subject": "s", "body": "b"})
			if err != nil {
				t.Fatal(err)
			}
			res := out.(map[string]any)
			if res["status"] != tc.wantStatus || !strings.Contains(strings.ToLower(res["status_reason"].(string)), strings.ToLower(tc.wantReason)) {
				t.Fatalf("result=%v", res)
			}
			var sent int
			_ = ctx.AppDB().QueryRow(`SELECT count(*) FROM messages WHERE status='sent'`).Scan(&sent)
			if sent != 0 {
				t.Fatal("a failed send was stored as sent")
			}
		})
	}
}

func TestAptevaMailRefusesAttachments(t *testing.T) {
	f := newFakeAptevaMail()
	ctx := newAptevaMailCtx(t, f)
	app := &App{}
	if _, err := app.toolSendersCreate(ctx, map[string]any{"address": "hello@demo.apteva.dev"}); err != nil {
		t.Fatal(err)
	}
	_, err := app.toolSendMessage(ctx, map[string]any{"channel": "email", "from": "hello@demo.apteva.dev", "to": "x@example.org", "body": "b",
		"attachments": []any{map[string]any{"content_base64": "aGVsbG8=", "filename": "a.txt", "content_type": "text/plain"}}})
	if err == nil || !strings.Contains(err.Error(), "attachments") {
		t.Fatalf("err=%v", err)
	}
	var n int
	_ = ctx.AppDB().QueryRow(`SELECT count(*) FROM messages`).Scan(&n)
	if n != 0 || len(f.sent) != 0 {
		t.Fatalf("stored=%d sent=%d", n, len(f.sent))
	}
}

func TestAptevaMailSyncStartsAtNewestThenImportsOnce(t *testing.T) {
	f := newFakeAptevaMail()
	ctx := newAptevaMailCtx(t, f)
	app := &App{}
	old := f.receive("old@example.org", "hello@demo.apteva.dev", "Old", "<old@x>", "")
	if _, err := app.toolSendersCreate(ctx, map[string]any{"address": "demo.apteva.dev"}); err != nil { // places the cursor at the newest message
		t.Fatal(err)
	}
	var cursor int
	if err := ctx.AppDB().QueryRow(`SELECT after_id FROM apteva_mail_sync_state WHERE project_id='test-proj' AND connection_id=?`, aptevaMailConn).Scan(&cursor); err != nil || cursor != old {
		t.Fatalf("cursor=%d want %d err=%v", cursor, old, err)
	}
	// 60 new messages: more than one page.
	for i := 0; i < 60; i++ {
		f.receive("person@gmail.com", "hello@demo.apteva.dev", "Re: Hi", "<reply-"+itoa(i)+"@gmail.com>", "<sent-101@eu-west-1.amazonses.com>")
	}
	for i := 0; i < 3; i++ { // later ticks and a "restart" find nothing new
		if err := app.syncAptevaMailboxes(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var n, oldN int
	_ = ctx.AppDB().QueryRow(`SELECT count(*) FROM messages WHERE direction='in' AND provider_slug=?`, aptevaMailSlug).Scan(&n)
	_ = ctx.AppDB().QueryRow(`SELECT count(*) FROM messages WHERE provider_message_id=?`, itoa(old)).Scan(&oldN)
	if n != 60 || oldN != 0 {
		t.Fatalf("imported=%d (want 60) old imported=%d", n, oldN)
	}
	var identity, inReplyTo, envelope, route string
	if err := ctx.AppDB().QueryRow(`SELECT receiving_identity, in_reply_to, envelope_recipients, route_status FROM messages WHERE direction='in' ORDER BY id LIMIT 1`).Scan(&identity, &inReplyTo, &envelope, &route); err != nil {
		t.Fatal(err)
	}
	if route == "quarantined" || route == "pending" {
		t.Fatalf("inbound message did not go through routing: route_status=%q", route)
	}
	if identity != "hello@demo.apteva.dev" || inReplyTo != "<sent-101@eu-west-1.amazonses.com>" || !strings.Contains(envelope, "hello@demo.apteva.dev") {
		t.Fatalf("identity=%q in_reply_to=%q envelope=%s", identity, inReplyTo, envelope)
	}
	// Re-walking from an older cursor (e.g. a restart before the cursor was
	// saved) never duplicates.
	if _, err := ctx.AppDB().Exec(`UPDATE apteva_mail_sync_state SET after_id=?`, old); err != nil {
		t.Fatal(err)
	}
	if err := app.syncAptevaMailboxes(ctx); err != nil {
		t.Fatal(err)
	}
	_ = ctx.AppDB().QueryRow(`SELECT count(*) FROM messages WHERE direction='in' AND provider_slug=?`, aptevaMailSlug).Scan(&n)
	if n != 60 {
		t.Fatalf("after re-walk imported=%d", n)
	}
}

func TestAptevaMailSyncKeepsCursorWhenUnavailable(t *testing.T) {
	f := newFakeAptevaMail()
	ctx := newAptevaMailCtx(t, f)
	app := &App{}
	if _, err := app.toolSendersCreate(ctx, map[string]any{"address": "hello@demo.apteva.dev"}); err != nil {
		t.Fatal(err)
	}
	if err := app.syncAptevaMailboxes(ctx); err != nil {
		t.Fatal(err)
	}
	f.receive("person@gmail.com", "hello@demo.apteva.dev", "One", "<one@x>", "")
	f.listErr = reply(503, map[string]any{"error": map[string]any{"code": "unavailable"}})
	if err := app.syncAptevaMailboxes(ctx); err == nil {
		t.Fatal("expected the 503 to surface")
	}
	var cursor int
	var lastErr string
	_ = ctx.AppDB().QueryRow(`SELECT after_id, last_error FROM apteva_mail_sync_state`).Scan(&cursor, &lastErr)
	if cursor != 0 || !strings.Contains(lastErr, "503") {
		t.Fatalf("cursor=%d last_error=%q", cursor, lastErr)
	}
	f.listErr = nil
	if err := app.syncAptevaMailboxes(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = ctx.AppDB().QueryRow(`SELECT count(*) FROM messages WHERE direction='in'`).Scan(&n)
	if n != 1 {
		t.Fatalf("imported=%d", n)
	}
}

func TestAptevaMailInboundOnlyForRegisteredAddresses(t *testing.T) {
	f := newFakeAptevaMail()
	ctx := newAptevaMailCtx(t, f)
	app := &App{}
	if _, err := app.toolSendersCreate(ctx, map[string]any{"address": "sales@demo.apteva.dev"}); err != nil {
		t.Fatal(err)
	}
	if err := app.syncAptevaMailboxes(ctx); err != nil {
		t.Fatal(err)
	}
	f.receive("a@example.org", "support@demo.apteva.dev", "Not ours", "<a@x>", "")
	f.receive("b@example.org", "sales@demo.apteva.dev", "Ours", "<b@x>", "")
	if err := app.syncAptevaMailboxes(ctx); err != nil {
		t.Fatal(err)
	}
	var subjects []string
	rows, _ := ctx.AppDB().Query(`SELECT subject FROM messages WHERE direction='in'`)
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		subjects = append(subjects, s)
	}
	rows.Close()
	if len(subjects) != 1 || subjects[0] != "Ours" {
		t.Fatalf("imported=%v", subjects)
	}
	// An address another project already holds is refused.
	if _, err := ctx.AppDB().Exec(`INSERT INTO senders(project_id,channel,address,kind,provider,provider_connection_id,verified,sending_enabled) VALUES('other-proj','email','support@demo.apteva.dev','email_mailbox',?,?,1,1)`, aptevaMailSlug, aptevaMailConn); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolSendersCreate(ctx, map[string]any{"address": "support@demo.apteva.dev"}); err == nil || !strings.Contains(err.Error(), "another project") {
		t.Fatalf("err=%v", err)
	}
}

func TestAptevaMailSenderDeleteIsLocal(t *testing.T) {
	f := newFakeAptevaMail()
	ctx := newAptevaMailCtx(t, f)
	app := &App{}
	if _, err := app.toolSendersCreate(ctx, map[string]any{"address": "demo.apteva.dev"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolSendersDelete(ctx, map[string]any{"address": "demo.apteva.dev"}); err != nil {
		t.Fatal(err)
	}
	if ident, _ := dbFindIdentity(ctx.AppDB(), "test-proj", "email_domain", "demo.apteva.dev"); ident == nil || ident.DeletedAt == nil {
		t.Fatalf("identity not removed: %+v", ident)
	}
	for _, tool := range f.toolsCalled() {
		if tool != "get_domain" && tool != "list_messages" {
			t.Fatalf("delete called %s", tool)
		}
	}
}

func TestAptevaMailReplyFromRegisteredDomain(t *testing.T) {
	f := newFakeAptevaMail()
	ctx := newAptevaMailCtx(t, f)
	app := &App{}
	if _, err := app.toolSendersCreate(ctx, map[string]any{"address": "demo.apteva.dev"}); err != nil {
		t.Fatal(err)
	}
	if err := app.syncAptevaMailboxes(ctx); err != nil {
		t.Fatal(err)
	}
	f.receive("person@gmail.com", "hello@demo.apteva.dev", "Question", "<q1@gmail.com>", "")
	f.mu.Lock()
	f.inbox[len(f.inbox)-1]["to"] = []string{"hello@demo.apteva.dev", "team@demo.apteva.dev"}
	f.inbox[len(f.inbox)-1]["cc"] = []string{"friend@example.org"}
	f.mu.Unlock()
	if err := app.syncAptevaMailboxes(ctx); err != nil {
		t.Fatal(err)
	}
	var inID int64
	if err := ctx.AppDB().QueryRow(`SELECT id FROM messages WHERE direction='in'`).Scan(&inID); err != nil {
		t.Fatal(err)
	}
	out, err := app.toolSendMessage(ctx, map[string]any{"reply_to_message_id": inID, "reply_all": true, "body": "Answer"})
	if err != nil {
		t.Fatal(err)
	}
	if out.(map[string]any)["status"] != "sent" {
		t.Fatalf("reply=%v", out)
	}
	got := f.sent[len(f.sent)-1]
	if got["from"] != "hello@demo.apteva.dev" || got["in_reply_to"] != "<q1@gmail.com>" || got["references"] != "<q1@gmail.com>" || got["subject"] != "Re: Question" {
		t.Fatalf("reply input=%v", got)
	}
	for _, field := range []string{"to", "cc"} {
		list, _ := got[field].([]string)
		for _, address := range list {
			if strings.HasSuffix(address, "@demo.apteva.dev") {
				t.Fatalf("reply-all mailed our own address %s in %s", address, field)
			}
		}
	}
}

func TestAptevaMailRegistrationPlacesCursor(t *testing.T) {
	f := newFakeAptevaMail()
	ctx := newAptevaMailCtx(t, f)
	app := &App{}
	old := f.receive("old@example.org", "hello@demo.apteva.dev", "Old", "<old@x>", "")
	if _, err := app.toolSendersCreate(ctx, map[string]any{"address": "demo.apteva.dev"}); err != nil {
		t.Fatal(err)
	}
	var cursor int
	if err := ctx.AppDB().QueryRow(`SELECT after_id FROM apteva_mail_sync_state WHERE project_id='test-proj' AND connection_id=?`, aptevaMailConn).Scan(&cursor); err != nil || cursor != old {
		t.Fatalf("cursor=%d want %d err=%v", cursor, old, err)
	}
	// Mail arriving before the first sync tick is imported by that tick.
	early := f.receive("person@gmail.com", "hello@demo.apteva.dev", "Early", "<early@x>", "")
	if err := app.syncAptevaMailboxes(ctx); err != nil {
		t.Fatal(err)
	}
	var subjects []string
	rows, _ := ctx.AppDB().Query(`SELECT subject FROM messages WHERE direction='in'`)
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		subjects = append(subjects, s)
	}
	rows.Close()
	if len(subjects) != 1 || subjects[0] != "Early" {
		t.Fatalf("imported=%v (want only the message after registration, id %d)", subjects, early)
	}
	// Registering another address keeps the existing cursor.
	if _, err := app.toolSendersCreate(ctx, map[string]any{"address": "sales@demo.apteva.dev"}); err != nil {
		t.Fatal(err)
	}
	if err := ctx.AppDB().QueryRow(`SELECT after_id FROM apteva_mail_sync_state`).Scan(&cursor); err != nil || cursor != early {
		t.Fatalf("cursor after second registration=%d want %d", cursor, early)
	}
}

func TestAptevaMailRegistrationFailsWhenInboxUnreachable(t *testing.T) {
	f := newFakeAptevaMail()
	f.listErr = reply(503, map[string]any{"error": map[string]any{"code": "unavailable"}})
	ctx := newAptevaMailCtx(t, f)
	app := &App{}
	if _, err := app.toolSendersCreate(ctx, map[string]any{"address": "demo.apteva.dev"}); err == nil || !strings.Contains(err.Error(), "cursor") {
		t.Fatalf("err=%v", err)
	}
	if ident, _ := dbFindIdentity(ctx.AppDB(), "test-proj", "email_domain", "demo.apteva.dev"); ident != nil {
		t.Fatal("domain registered without an inbox cursor")
	}
}

package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

// Regressions for the 0.22.0 audit.

const auditHeaders = "From: customer@example.net\r\nTo: support@acme.com\r\nSubject: Help\r\nMIME-Version: 1.0\r\n"

// storageDownPlatform fails only the Storage app; routing targets still work.
type storageDownPlatform struct {
	*stubPlatform
	storageErr error
}

func (p *storageDownPlatform) CallAppResult(app, tool string, input map[string]any, out any) error {
	if app == "storage" && p.storageErr != nil {
		return p.storageErr
	}
	return p.stubPlatform.CallAppResult(app, tool, input, out)
}

func routedInbound(t *testing.T, ctx *sdk.AppCtx, id, raw string) *Message {
	t.Helper()
	seedSESRecipient(t, ctx, "support@acme.com")
	if _, err := dbInboundRouteUpsert(ctx.AppDB(), "test-proj", "email", "*", "crm", "/inbound", 0); err != nil {
		t.Fatal(err)
	}
	w := postOwnershipSES(t, ownershipEmail(id, raw, []string{"support@acme.com"}), "sns-"+id, "")
	if w.Code != 200 {
		t.Fatalf("webhook %d %s", w.Code, w.Body.String())
	}
	auditRunJobs(t, ctx)
	return auditMessage(t, ctx, id)
}

func auditRunJobs(t *testing.T, ctx *sdk.AppCtx) {
	t.Helper()
	if _, err := ctx.AppDB().Exec(`UPDATE inbound_jobs SET next_attempt=0,lease_until=0`); err != nil {
		t.Fatal(err)
	}
	if err := (&App{}).retryMessagingWork(ctx); err != nil {
		t.Fatal(err)
	}
}

func auditMessage(t *testing.T, ctx *sdk.AppCtx, providerID string) *Message {
	t.Helper()
	m, err := dbMessageByProviderID(ctx.AppDB(), "", providerID)
	if err != nil || m == nil {
		t.Fatalf("message %s: %v %v", providerID, m, err)
	}
	return m
}

func crmCalls(p *stubPlatform) int {
	n := 0
	for _, c := range p.callAppCalls {
		if c.App == "crm" {
			n++
		}
	}
	return n
}

func TestMalformedSESEmailIsStoredAndRouted(t *testing.T) {
	p := &stubPlatform{}
	m := routedInbound(t, newTestCtx(t, p), "bad", "From: a@b.co\r\nbroken header line\r\nTo: support@acme.com\r\nSubject: Still readable\r\n\r\nHi there")
	if m.From != "a@b.co" || m.Subject != "Still readable" || !strings.Contains(m.BodyText, "Hi there") || m.RouteStatus != "ok" || crmCalls(p) != 1 {
		t.Fatalf("message=%+v crm=%d", m, crmCalls(p))
	}
	if !strings.Contains(string(m.Headers), inboundParseErrorHeader) {
		t.Fatalf("headers=%s", m.Headers)
	}
}

func TestSalvagedEmailDropsReceivedEvidence(t *testing.T) {
	p := parseInboundEml([]byte("Received: from x by inbound-smtp.eu-west-1.amazonaws.com for <victim@acme.com>; date\r\nbroken line\r\n\r\nHi"), "id")
	if len(p.EnvelopeRecipients) != 0 || p.Headers["Received"] != "" {
		t.Fatalf("salvaged email kept delivery evidence: %+v", p)
	}
	if p := parseInboundEml(nil, "id"); p.MessageID != "id" || p.Subject == "" {
		t.Fatalf("empty email=%+v", p)
	}
}

func auditGmailPlatform(address, raw string) *stubPlatform {
	p := gmailTestPlatform()
	p.replyByTool["list_send_as"] = gmailTestReply(map[string]any{"sendAs": []map[string]any{{"sendAsEmail": address, "verificationStatus": "accepted"}}})
	p.replyByTool["get_raw_message"] = gmailTestReply(map[string]any{"raw": base64.RawURLEncoding.EncodeToString([]byte(raw)), "labelIds": []string{"INBOX"}})
	return p
}

func gmailCursor(t *testing.T, ctx *sdk.AppCtx) (cursor, lastError string) {
	t.Helper()
	if err := ctx.AppDB().QueryRow(`SELECT history_id,last_error FROM gmail_sync_state`).Scan(&cursor, &lastError); err != nil {
		t.Fatal(err)
	}
	return
}

func TestMalformedGmailMessagesDoNotBlockTheMailbox(t *testing.T) {
	for name, reply := range map[string]map[string]any{
		"bad header": {"raw": base64.RawURLEncoding.EncodeToString([]byte("From: a@b.co\r\nbroken line\r\n\r\nHi")), "labelIds": []string{"INBOX"}},
		"no raw":     {"labelIds": []string{"INBOX"}},
		"bad base64": {"raw": "%%%", "labelIds": []string{"INBOX"}},
	} {
		t.Run(name, func(t *testing.T) {
			p := auditGmailPlatform("support@example.com", "")
			p.replyByTool["get_raw_message"] = gmailTestReply(reply)
			ctx := newTestCtx(t, p)
			createGmailTestSender(t, ctx)
			if err := (&App{}).syncGmailMailboxes(ctx); err != nil {
				t.Fatal(err)
			}
			if cursor, lastError := gmailCursor(t, ctx); cursor != "11" || lastError != "" {
				t.Fatalf("cursor=%s error=%q", cursor, lastError)
			}
			auditMessage(t, ctx, "gmail-in-1")
		})
	}
}

func TestGmailAliasOnlyMailboxIsImported(t *testing.T) {
	p := auditGmailPlatform("sales@example.com", "From: a@b.co\r\nTo: Sales <sales@example.com>\r\n\r\nHi")
	ctx := newTestCtx(t, p)
	if _, err := (&App{}).toolSendersCreate(ctx, map[string]any{"address": "sales@example.com", "connection_id": int64(3)}); err != nil {
		t.Fatal(err)
	}
	if _, err := dbInboundRouteUpsert(ctx.AppDB(), "test-proj", "email", "sales@example.com", "crm", "/inbound", 0); err != nil {
		t.Fatal(err)
	}
	if err := (&App{}).syncGmailMailboxes(ctx); err != nil {
		t.Fatal(err)
	}
	m := auditMessage(t, ctx, "gmail-in-1")
	if m.ReceivingIdentity != "sales@example.com" || m.RouteStatus != "ok" || crmCalls(p) != 1 {
		t.Fatalf("message=%+v", m)
	}
}

func TestGmailAmbiguousAliasesKeepTheCursor(t *testing.T) {
	ctx := newTestCtx(t, auditGmailPlatform("sales@example.com", "From: a@b.co\r\nTo: sales@example.com\r\n\r\nHi"))
	for project, address := range map[string]string{"test-proj": "sales@example.com", "other-project": "help@example.com"} {
		if _, err := dbUpsertSender(ctx.AppDB(), &senderUpsert{ProjectID: project, Channel: "email", Address: address, Kind: "email_mailbox", Provider: "gmail", ProviderConnectionID: 3, Verified: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := (&App{}).syncGmailMailboxes(ctx); err == nil {
		t.Fatal("ambiguous ownership was silent")
	}
	if cursor, lastError := gmailCursor(t, ctx); cursor != "10" || !strings.Contains(lastError, "several projects") {
		t.Fatalf("cursor=%s error=%q", cursor, lastError)
	}
}

func TestGmailExpiredCursorResumesFromLastSync(t *testing.T) {
	p := gmailTestPlatform()
	ctx := newTestCtx(t, p)
	createGmailTestSender(t, ctx)
	last := time.Now().Add(-30 * 24 * time.Hour).UTC().Truncate(time.Second)
	if _, err := ctx.AppDB().Exec(`INSERT INTO gmail_sync_state(project_id,connection_id,mailbox,history_id,last_synced_at,backfill_complete) VALUES('test-proj',3,'support@example.com','5',?,1)`, last.Format(time.DateTime)); err != nil {
		t.Fatal(err)
	}
	p.replyByTool["list_history"] = &sdk.ExecuteResult{Status: 404, Data: json.RawMessage(`{}`)}
	if err := (&App{}).syncGmailMailboxes(ctx); err != nil {
		t.Fatal(err)
	}
	p.replyByTool["list_history"] = gmailTestReply(map[string]any{"historyId": "11"})
	p.replyByTool["list_messages"] = gmailTestReply(map[string]any{"messages": []any{}, "nextPageToken": "p2"})
	if err := (&App{}).syncGmailMailboxes(ctx); err != nil {
		t.Fatal(err)
	}
	p.replyByTool["list_messages"] = gmailTestReply(map[string]any{"messages": []any{}})
	if err := (&App{}).syncGmailMailboxes(ctx); err != nil {
		t.Fatal(err)
	}
	want, pages := fmt.Sprintf("after:%d ", last.Add(-gmailResyncOverlap).Unix()), 0
	for _, c := range p.executeCalls {
		if c.Tool == "list_messages" {
			pages++
			if !strings.HasPrefix(c.Input["q"].(string), want) {
				t.Fatalf("query=%v want %s", c.Input["q"], want)
			}
		}
	}
	if pages != 2 {
		t.Fatalf("pages=%d", pages)
	}
}

const emptyAttachmentBody = "Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nhello\r\n--b\r\nContent-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=e.bin\r\n\r\n%s\r\n--b--\r\n"

func TestUnusableAttachmentsDoNotHoldTheEmail(t *testing.T) {
	t.Run("empty file", func(t *testing.T) {
		p := &stubPlatform{}
		m := routedInbound(t, newTestCtx(t, p), "empty", auditHeaders+fmt.Sprintf(emptyAttachmentBody, ""))
		if m.RouteStatus != "ok" || crmCalls(p) != 1 || len(m.Attachments) != 1 || m.Attachments[0].ProcessingStatus != "unavailable" {
			t.Fatalf("message=%+v", m)
		}
	})
	t.Run("storage not bound", func(t *testing.T) {
		p := &stubPlatform{}
		m := routedInbound(t, newTestCtx(t, p), "unbound", auditHeaders+fmt.Sprintf(emptyAttachmentBody, "data"))
		if m.RouteStatus != "ok" || crmCalls(p) != 1 || m.Attachments[0].ProcessingStatus != "unavailable" {
			t.Fatalf("message=%+v", m)
		}
	})
	t.Run("storage outage retries, then dispatches", func(t *testing.T) {
		p := &storageDownPlatform{storageErr: errors.New("storage offline"), stubPlatform: &stubPlatform{
			bindingsOverride: map[string]any{"email_provider": float64(1), "storage": float64(2)}}}
		ctx := newTestCtx(t, nil, tk.WithPlatform(p))
		m := routedInbound(t, ctx, "outage", auditHeaders+fmt.Sprintf(emptyAttachmentBody, "data"))
		if m.RouteStatus != "target_failed" || crmCalls(p.stubPlatform) != 0 {
			t.Fatalf("transient failure was not retried: %+v", m)
		}
		for i := 1; i < maxInboundAttempts; i++ {
			auditRunJobs(t, ctx)
		}
		m = auditMessage(t, ctx, "outage")
		if m.RouteStatus != "ok" || crmCalls(p.stubPlatform) != 1 || m.Attachments[0].ProcessingStatus != "failed" {
			t.Fatalf("message lost with its attachment: %+v", m)
		}
	})
}

func TestTransientMediaErrors(t *testing.T) {
	for text, want := range map[string]bool{
		"fetch Twilio media: status 404": false, "fetch Twilio media: status 429": true, "fetch Twilio media: status 503": true,
		"fetch Twilio media: connection reset": true, "Twilio media exceeds 5 bytes": false, "invalid Twilio media URL": false,
	} {
		if got := transientMediaError(errors.New(text)); got != want {
			t.Errorf("%s: %v", text, got)
		}
	}
}

func TestTextPartsWithContentIDAreTheBody(t *testing.T) {
	alternative := "--b\r\nContent-Type: text/plain\r\nContent-ID: <A1@prod.outlook.com>\r\n\r\nhello body\r\n--b\r\nContent-Type: text/x-amp-html\r\n\r\n<html amp4email></html>\r\n--b\r\nContent-Type: text/html\r\nContent-ID: <A2@prod.outlook.com>\r\n\r\n<p>hello body</p>\r\n--b--\r\n"
	for name, raw := range map[string]string{
		"alternative": "Content-Type: multipart/alternative; boundary=b\r\n\r\n" + alternative,
		"related": "Content-Type: multipart/related; boundary=r\r\n\r\n--r\r\nContent-Type: multipart/alternative; boundary=b\r\n\r\n" + alternative +
			"\r\n--r\r\nContent-Type: image/png\r\nContent-ID: <logo>\r\n\r\npng\r\n--r--\r\n",
	} {
		p, err := parseRawEml([]byte(auditHeaders+raw), "x")
		if err != nil {
			t.Fatal(err)
		}
		files := map[string]int{"alternative": 0, "related": 1}[name]
		if strings.TrimSpace(p.BodyText) != "hello body" || !strings.Contains(p.BodyHTML, "<p>hello body</p>") || len(p.Attachments) != files {
			t.Fatalf("%s: text=%q html=%q files=%d", name, p.BodyText, p.BodyHTML, len(p.Attachments))
		}
	}
	p, _ := parseRawEml([]byte(auditHeaders+"Content-Type: multipart/related; boundary=r\r\n\r\n--r\r\nContent-Type: text/html\r\n\r\n<p>main</p>\r\n--r\r\nContent-Type: text/html\r\nContent-ID: <frame>\r\n\r\n<p>frame</p>\r\n--r--\r\n"), "x")
	if !strings.Contains(p.BodyHTML, "main") || len(p.Attachments) != 1 {
		t.Fatalf("second identified part lost: %+v", p)
	}
}

func auditSESEvent(id int64, project, configSet, providerID, kind string) string {
	return string(mustJSON(map[string]any{"eventType": kind, "delivery": map[string]any{"recipients": []string{"c@example.net"}},
		"mail": map[string]any{"messageId": providerID, "destination": []string{"c@example.net"}, "tags": map[string]any{
			"apteva_message_id": []string{fmt.Sprint(id)}, "project_id": []string{project}, "ses:configuration-set": []string{configSet}}}}))
}

func postSESEvent(t *testing.T, snsID, event string) map[string]any {
	t.Helper()
	body := mustJSON(map[string]any{"Type": "Notification", "TopicArn": testSNSTopicARN, "MessageId": snsID, "Message": event})
	r := httptest.NewRequest("POST", "/webhooks/ses-bounces", bytes.NewReader(body))
	signTestSNSRequest(r, body)
	w := httptest.NewRecorder()
	(&App{}).handleBounceWebhook(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != 200 {
		t.Fatalf("webhook %d %s", w.Code, w.Body.String())
	}
	return out
}

func TestSESTimeoutStaysPendingAndIsMatchedByTag(t *testing.T) {
	for _, raw := range []bool{false, true} {
		t.Run(fmt.Sprintf("raw=%v", raw), func(t *testing.T) {
			p := &stubPlatform{executeErr: errors.New("context deadline exceeded")}
			ctx := newTestCtx(t, p)
			args := map[string]any{"channel": "email", "from": fromAcme, "to": "c@example.net", "body": "hi"}
			if raw {
				args["in_reply_to"] = "<a@b.co>"
			}
			out, err := (&App{}).toolSendMessage(ctx, args)
			if err != nil {
				t.Fatal(err)
			}
			r := out.(map[string]any)
			id := r["id"].(int64)
			if r["status"] != "pending" {
				t.Fatalf("status=%v", r["status"])
			}
			call := p.executeCalls[len(p.executeCalls)-1]
			if !strings.Contains(string(mustJSON(call.Input["EmailTags"])), fmt.Sprint(id)) {
				t.Fatalf("no tracking tag on %s: %v", call.Tool, call.Input["EmailTags"])
			}
			set := sesEventConfigurationSetName
			for i, event := range []string{
				auditSESEvent(id, "other-project", set, "ses-late", "Delivery"),
				auditSESEvent(id, "test-proj", "someone-else", "ses-late", "Delivery"),
				auditSESEvent(id+99, "test-proj", set, "ses-late", "Delivery"),
			} {
				if got := postSESEvent(t, fmt.Sprintf("bad-%d", i), event); got["matched"] != false {
					t.Fatalf("event %d matched: %v", i, got)
				}
			}
			if got := postSESEvent(t, "good", auditSESEvent(id, "test-proj", set, "ses-late", "Delivery")); got["matched"] != true {
				t.Fatalf("not matched: %v", got)
			}
			m := auditMessage(t, ctx, "ses-late")
			if m.ID != id || m.Status != "delivered" {
				t.Fatalf("message=%+v", m)
			}
		})
	}
}

func TestSendTransportErrors(t *testing.T) {
	for text, ambiguous := range map[string]bool{
		"context deadline exceeded": true, "platform /x: http 502: bad gateway": true, "platform /x: http 408: timeout": true,
		"platform /x: http 404: connection not found": false, "platform /x: http 403: denied": false,
	} {
		var target *ambiguousSendError
		if got := errors.As(sendTransportError(errors.New(text)), &target); got != ambiguous {
			t.Errorf("%s: ambiguous=%v", text, got)
		}
	}
	ctx := newTestCtx(t, &stubPlatform{executeErr: errors.New("connection reset"), bindingsOverride: map[string]any{"phone_provider": float64(2)}})
	_, err := sendViaTwilio(ctx, providerSendInput{Channel: channelSMS, From: "+15551112222", To: []string{"+15553334444"}, BodyText: "hi"})
	var target *ambiguousSendError
	if !errors.As(err, &target) {
		t.Fatalf("Twilio timeout reported as a definite failure: %v", err)
	}
}

func TestSESRealEventNames(t *testing.T) {
	events, err := parseSESProviderEvents(`{"eventType":"Rendering Failure","mail":{"messageId":"m1","destination":["a@b.co"]},"failure":{"errorMessage":"Attribute 'x' is not present","templateName":"T"}}`)
	if err != nil || len(events) != 1 || events[0].Kind != "rendering_failed" || !strings.Contains(events[0].Reason, "not present") {
		t.Fatalf("rendering=%+v err=%v", events, err)
	}
	events, err = parseSESProviderEvents(`{"eventType":"DeliveryDelay","mail":{"messageId":"m1","timestamp":"2020-06-16T00:15:40.641Z","destination":["a@b.co","c@d.co"]},"deliveryDelay":{"timestamp":"2020-06-16T00:25:40.095Z","delayType":"TransientCommunicationFailure","expirationTime":"2020-06-16T00:25:40.914Z","delayedRecipients":[{"emailAddress":"a@b.co","status":"4.4.1","diagnosticCode":"smtp; 421 busy"}]}}`)
	if err != nil || len(events) != 1 {
		t.Fatalf("delay=%+v err=%v", events, err)
	}
	if ev := events[0]; ev.Kind != "delivery_delayed" || ev.Recipient != "a@b.co" || ev.OccurredAt != "2020-06-16T00:25:40.095Z" || !strings.Contains(ev.Reason, "421 busy") {
		t.Fatalf("delay=%+v", ev)
	}
}

func TestReplyLeavesOutInvalidThreadingIDs(t *testing.T) {
	for name, tc := range map[string]struct {
		anchor      Message
		inReplyTo   string
		wantRefs    string
		forbiddenIn string
	}{
		"provider id as Message-ID": {anchor: Message{MessageIDHeader: "opaque-provider-id", References: []string{"<good@example.net>"}}, wantRefs: "<good@example.net>"},
		"bad reference":             {anchor: Message{MessageIDHeader: "<original@example.net>", References: []string{"<good@example.net>", "<bad@example.net>\r\nX-Evil: yes", "junk"}}, inReplyTo: "<original@example.net>", wantRefs: "<good@example.net> <original@example.net>"},
	} {
		t.Run(name, func(t *testing.T) {
			p := &stubPlatform{}
			ctx := newTestCtx(t, p)
			seedReplySender(t, ctx, channelEmail, fromAcme)
			sentReply(t, ctx, map[string]any{"reply_to_message_id": seedReplyAnchor(t, ctx, tc.anchor), "body": "Hello"})
			h := replyWireHeaders(t, p)
			if h.Get("In-Reply-To") != tc.inReplyTo || h.Get("References") != tc.wantRefs || h.Get("X-Evil") != "" {
				t.Fatalf("headers=%v", h)
			}
		})
	}
}

func TestSenderNameIsEncodedOnTheWireOnly(t *testing.T) {
	from := formatFriendlyAddress("Équipe Café, Paris", "team@acme.com")
	encoded := encodeMailbox(from)
	for _, r := range encoded {
		if r > 126 {
			t.Fatalf("raw UTF-8 on the wire: %q", encoded)
		}
	}
	if got := normaliseEmailFromHeader(encoded); got != "team@acme.com" || decodeMIMEHeader(encoded) == encoded {
		t.Fatalf("encoded=%q address=%q", encoded, got)
	}
	if plain := formatFriendlyAddress("Acme, Inc", "team@acme.com"); encodeMailbox(plain) != plain {
		t.Fatal("ASCII name changed")
	}
	raw, err := buildRawEmail(providerSendInput{From: from, To: []string{"c@d.co"}, Subject: "x", BodyText: "x"})
	if err != nil || !bytes.Contains(raw, []byte("From: "+encoded+"\r\n")) {
		t.Fatalf("raw=%s err=%v", raw, err)
	}
}

func TestMessageOrderAcrossStoredTimeFormats(t *testing.T) {
	ctx := newTestCtx(t, &stubPlatform{})
	for i, at := range []string{"2026-12-01T01:00:00Z", "2026-12-01 23:00:00", "2026-12-01T12:00:00.5Z"} {
		if _, err := ctx.AppDB().Exec(`INSERT INTO messages(id,project_id,channel,direction,from_addr,to_addrs,status,created_at) VALUES(?,'test-proj','email','out','a@b.co','["x@y.co"]','sent',?)`, i+1, at); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(since string) string {
		rows, err := dbMessageList(ctx.AppDB(), "test-proj", messageListOpts{Limit: 10, Since: since})
		if err != nil {
			t.Fatal(err)
		}
		out := []int64{}
		for _, m := range rows {
			out = append(out, m.ID)
		}
		return fmt.Sprint(out)
	}
	for since, want := range map[string]string{"": "[2 3 1]", "2026-12-01T12:00:00Z": "[2 3]", "2026-12-01T14:00:00+02:00": "[2 3]", "2026-12-02": "[]"} {
		if got := ids(since); got != want {
			t.Errorf("since %q: %s want %s", since, got, want)
		}
	}
}

func TestMessageListToolReturnsSummariesByDefault(t *testing.T) {
	ctx := newTestCtx(t, &stubPlatform{})
	if _, err := ctx.AppDB().Exec(`INSERT INTO messages(project_id,channel,direction,from_addr,to_addrs,status,route_status,body_text,body_html) VALUES('test-proj','email','in','a@b.co','["x@y.co"]','received','no_match',?,'<p>x</p>')`, strings.Repeat("a", 5000)); err != nil {
		t.Fatal(err)
	}
	list := func(args map[string]any) []*Message {
		out, err := (&App{}).toolMessageList(ctx, args)
		if err != nil {
			t.Fatal(err)
		}
		return out.(map[string]any)["messages"].([]*Message)
	}
	if m := list(map[string]any{})[0]; len(m.BodyText) != 300 || m.BodyHTML != "" {
		t.Fatalf("default is not a summary: %d", len(m.BodyText))
	}
	if m := list(map[string]any{"include_bodies": true})[0]; len(m.BodyText) != 5000 || m.BodyHTML == "" {
		t.Fatal("include_bodies did not return bodies")
	}
	if len(list(map[string]any{"route_status": "failed,no_match"})) != 1 || len(list(map[string]any{"route_status": "failed"})) != 0 {
		t.Fatal("route_status filter")
	}
}

func TestMessageGetTrimsProviderPayloads(t *testing.T) {
	ctx := newTestCtx(t, &stubPlatform{})
	id := insertJob(t, ctx, []providerAttachment{})
	big := string(mustJSON(map[string]any{"raw": strings.Repeat("x", 9000), "metadata": map[string]any{"link": "https://a.example"}}))
	for i := 0; i < maxDeliveryEventsPerRead+5; i++ {
		if _, err := ctx.AppDB().Exec(`INSERT INTO delivery_events(message_id,provider_event_id,kind,raw,occurred_at) VALUES(?,?,'clicked',?,'2026-12-01T00:00:00Z')`, id, fmt.Sprint("e", i), big); err != nil {
			t.Fatal(err)
		}
	}
	get := func(args map[string]any) ([]*DeliveryEvent, int) {
		args["id"] = id
		out, err := (&App{}).toolMessageGet(ctx, args)
		if err != nil {
			t.Fatal(err)
		}
		r := out.(map[string]any)
		return r["events"].([]*DeliveryEvent), r["events_total"].(int)
	}
	events, total := get(map[string]any{})
	if len(events) != maxDeliveryEventsPerRead || total != maxDeliveryEventsPerRead+5 || events[len(events)-1].ProviderEventID != fmt.Sprint("e", total-1) {
		t.Fatalf("events=%d total=%d", len(events), total)
	}
	if raw := string(events[0].Raw); len(raw) > 300 || !strings.Contains(raw, "https://a.example") {
		t.Fatalf("raw=%s", raw)
	}
	if events, _ := get(map[string]any{"include_raw": true}); len(events[0].Raw) != len(big) {
		t.Fatal("include_raw did not return the payload")
	}
}

func TestUnappliableEventsDoNotStarveLaterOnes(t *testing.T) {
	ctx := newTestCtx(t, &stubPlatform{})
	if _, err := ctx.AppDB().Exec(`INSERT INTO messages(project_id,channel,direction,from_addr,to_addrs,status,provider_message_id,provider_slug) VALUES('test-proj','email','out','a@b.co','["x@y.co"]','sent','known','aws-ses')`); err != nil {
		t.Fatal(err)
	}
	blocked := []providerEvent{}
	for i := 0; i < 205; i++ {
		blocked = append(blocked, providerEvent{Provider: "aws-ses", ProviderMessageID: "known", ProviderEventID: fmt.Sprint("blocked-", i), Kind: "opened"})
	}
	if err := queueProviderEvents(ctx, "test-proj", "arn:aws:sns:eu-west-1:1:unauthorized", blocked); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.AppDB().Exec(`INSERT INTO unmatched_provider_events(project_id,provider_id,event_id,payload) VALUES('test-proj','known','corrupt','{')`); err != nil {
		t.Fatal(err)
	}
	if err := queueProviderEvents(ctx, "test-proj", "", []providerEvent{{Provider: "aws-ses", ProviderMessageID: "known", ProviderEventID: "good", Kind: "delivered", Recipient: "x@y.co"}}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := replayProviderEvents(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if m := auditMessage(t, ctx, "known"); m.Status != "delivered" {
		t.Fatalf("status=%s", m.Status)
	}
}

func TestRetentionDropsOnlyFinishedPayloads(t *testing.T) {
	ctx := newTestCtx(t, &stubPlatform{})
	id := insertJob(t, ctx, []providerAttachment{{Data: []byte("payload")}})
	source := func() (s string) {
		_ = ctx.AppDB().QueryRow(`SELECT source FROM inbound_jobs WHERE message_id=?`, id).Scan(&s)
		return
	}
	set := func(status string, age time.Duration) {
		if _, err := ctx.AppDB().Exec(`UPDATE inbound_jobs SET status=?,next_attempt=?`, status, time.Now().Add(-age).Unix()); err != nil {
			t.Fatal(err)
		}
		if err := pruneProcessedWork(ctx); err != nil {
			t.Fatal(err)
		}
	}
	set("pending", 60*24*time.Hour)
	set("failed", 24*time.Hour)
	if source() == "{}" {
		t.Fatal("payload still needed was dropped")
	}
	set("failed", 15*24*time.Hour)
	if source() != "{}" {
		t.Fatal("old failed payload kept")
	}

	old, recent := time.Now().Add(-100*24*time.Hour).UTC().Format(time.RFC3339), time.Now().UTC().Format(time.RFC3339)
	for _, e := range [][2]string{{"opened", old}, {"bounced", old}, {"opened", recent}, {"opened", old}} {
		if _, err := ctx.AppDB().Exec(`INSERT INTO delivery_events(message_id,kind,raw,occurred_at) VALUES(?,?,'{"a":1}',?)`, id, e[0], e[1]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ctx.AppDB().Exec(`INSERT INTO unmatched_provider_events(project_id,provider_id,event_id,payload,created_at) VALUES('test-proj','x','old','{}',datetime('now','-31 days')),('test-proj','x','new','{}',datetime('now'))`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := pruneProcessedWork(ctx); err != nil {
			t.Fatal(err)
		}
	}
	events, _ := dbDeliveryEvents(ctx.AppDB(), id)
	got := ""
	for _, e := range events {
		got += string(e.Raw) + " "
	}
	// The last one waits behind a recent event: arrival order bounds the walk.
	if got != `{} {"a":1} {"a":1} {"a":1} ` {
		t.Fatalf("raw=%s", got)
	}
	var left string
	if err := ctx.AppDB().QueryRow(`SELECT group_concat(event_id) FROM unmatched_provider_events`).Scan(&left); err != nil || left != "new" {
		t.Fatalf("unmatched=%s err=%v", left, err)
	}
}

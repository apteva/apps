package main

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// testClock pins nowFunc for a test and lets it move forward.
type testClock struct{ now time.Time }

func useTestClock(t *testing.T, start time.Time) *testClock {
	t.Helper()
	c := &testClock{now: start.UTC()}
	prev := nowFunc
	nowFunc = func() time.Time { return c.now }
	t.Cleanup(func() { nowFunc = prev })
	return c
}

func createEmailType(t *testing.T, app *App, ctx *sdk.AppCtx, extra map[string]any) *BookingType {
	t.Helper()
	bt := createTestType(t, app, ctx, false)
	if len(extra) == 0 {
		return bt
	}
	args := map[string]any{"_project_id": "test-proj", "id": bt.ID}
	for k, v := range extra {
		args[k] = v
	}
	out, err := app.toolBookingTypesUpdate(ctx, args)
	if err != nil {
		t.Fatalf("update booking type: %v", err)
	}
	return out.(map[string]any)["booking_type"].(*BookingType)
}

func notificationsFor(t *testing.T, ctx *sdk.AppCtx, bookingID int64) map[string][]bookingNotification {
	t.Helper()
	list, err := listBookingNotifications(ctx, "test-proj", bookingID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]bookingNotification{}
	for _, n := range list {
		out[n.Kind] = append(out[n.Kind], n)
	}
	return out
}

func icsOf(t *testing.T, msg map[string]any) string {
	t.Helper()
	atts, _ := msg["attachments"].([]map[string]any)
	if len(atts) != 1 {
		t.Fatalf("want one attachment, got %+v", msg["attachments"])
	}
	raw, err := base64.StdEncoding.DecodeString(atts[0]["content_base64"].(string))
	if err != nil {
		t.Fatal(err)
	}
	// Unfold (RFC 5545 §3.1) so checks can match whole properties.
	return strings.ReplaceAll(string(raw), "\r\n ", "")
}

func TestInviteeEmailLifecycle(t *testing.T) {
	platform := newBookingPlatform()
	app, ctx := newBookingsTest(t, platform)
	clock := useTestClock(t, time.Now())
	bt := createEmailType(t, app, ctx, map[string]any{
		"email_sender": "hello@brand.test", "email_from_name": "Brand Studio",
		"email_reply_to": "team@brand.test", "email_language": "fr",
	})
	if !bt.EmailEnabled {
		t.Fatal("new booking types should have invitee emails on")
	}
	start := futureSlot().Add(48 * time.Hour)
	args := bookingArgs(bt, start, "life-1")
	args["invitee_timezone"] = "America/New_York"
	out, err := app.toolBookingsCreate(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	b := out.(map[string]any)["booking"].(*Booking)

	// Confirmation: sent at once, from the type's sender, with a REQUEST invite.
	if len(platform.messages) != 1 {
		t.Fatalf("messages after create=%d, want 1", len(platform.messages))
	}
	confirm := platform.messages[0]
	if confirm["to"] != "alice@example.com" || confirm["from"] != "hello@brand.test" || confirm["from_name"] != "Brand Studio" || confirm["reply_to"] != "team@brand.test" {
		t.Fatalf("confirmation addressing=%+v", confirm)
	}
	if subject := confirm["subject"].(string); !strings.HasPrefix(subject, "Confirmé : Client call le ") {
		t.Fatalf("subject=%q", subject)
	}
	ny, _ := time.LoadLocation("America/New_York")
	wantClock := start.In(ny).Format("15:04")
	if body := confirm["body"].(string); !strings.Contains(body, "Bonjour Alice,") || !strings.Contains(body, wantClock+" (America/New_York)") || !strings.Contains(body, "https://meet.test/client") || !strings.Contains(body, "/b/") {
		t.Fatalf("confirmation body=%q", body)
	}
	ics := icsOf(t, confirm)
	for _, want := range []string{"METHOD:REQUEST", "SEQUENCE:0", "STATUS:CONFIRMED", "ORGANIZER;CN=\"Brand Studio\":mailto:hello@brand.test", "mailto:alice@example.com", "DTSTART:" + start.UTC().Format("20060102T150405Z")} {
		if !strings.Contains(ics, want) {
			t.Fatalf("invite missing %q:\n%s", want, ics)
		}
	}
	if !strings.HasSuffix(ics, "END:VCALENDAR\r\n") {
		t.Fatal("invite lines must end with CRLF")
	}
	if confirm["idempotency_key"] == "" {
		t.Fatal("send must carry an idempotency key")
	}

	n := notificationsFor(t, ctx, b.ID)
	if n[notifyConfirmation][0].Status != "sent" || n[notifyConfirmation][0].MessageID == 0 {
		t.Fatalf("confirmation row=%+v", n[notifyConfirmation])
	}
	if n[notifyReminder24h][0].ScheduledFor != notifyTime(start.Add(-24*time.Hour)) || n[notifyReminder1h][0].ScheduledFor != notifyTime(start.Add(-time.Hour)) {
		t.Fatalf("reminders=%+v", n)
	}

	// Nothing is due yet.
	if settled, err := app.dispatchDueNotifications(ctx, 50, 0); err != nil || settled != 0 {
		t.Fatalf("early dispatch settled=%d err=%v", settled, err)
	}
	// The 24-hour reminder goes out when due, without an invite.
	clock.now = start.Add(-24*time.Hour + time.Minute)
	if settled, err := app.dispatchDueNotifications(ctx, 50, 0); err != nil || settled != 1 {
		t.Fatalf("reminder dispatch settled=%d err=%v", settled, err)
	}
	reminder := platform.messages[1]
	if !strings.HasPrefix(reminder["subject"].(string), "Rappel : Client call le ") || reminder["attachments"] != nil {
		t.Fatalf("reminder=%+v", reminder)
	}

	// Reschedule: the pending 1-hour reminder is replaced, the invite is
	// re-sent with SEQUENCE 1, and new reminders follow the new time.
	newStart := start.Add(24 * time.Hour)
	if _, err := app.toolBookingsReschedule(ctx, map[string]any{"_project_id": "test-proj", "id": b.ID, "start_at": newStart.Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	moved := platform.messages[2]
	if !strings.HasPrefix(moved["subject"].(string), "Nouvel horaire : Client call le ") || !strings.Contains(icsOf(t, moved), "SEQUENCE:1") {
		t.Fatalf("reschedule notice=%+v", moved)
	}
	n = notificationsFor(t, ctx, b.ID)
	if n[notifyReminder1h][0].Status != "superseded" || n[notifyReminder1h][1].ScheduledFor != notifyTime(newStart.Add(-time.Hour)) {
		t.Fatalf("1h reminders after reschedule=%+v", n[notifyReminder1h])
	}

	// Cancel: pending reminders stop and a CANCEL invite goes out.
	if _, err := app.toolBookingsCancel(ctx, map[string]any{"_project_id": "test-proj", "id": b.ID}); err != nil {
		t.Fatal(err)
	}
	cancelled := platform.messages[3]
	cancelICS := icsOf(t, cancelled)
	if !strings.HasPrefix(cancelled["subject"].(string), "Annulé : Client call du ") || !strings.Contains(cancelICS, "METHOD:CANCEL") || !strings.Contains(cancelICS, "SEQUENCE:2") || !strings.Contains(cancelICS, "STATUS:CANCELLED") {
		t.Fatalf("cancel notice=%+v\n%s", cancelled, cancelICS)
	}
	if body := cancelled["body"].(string); !strings.Contains(body, "/b/client-call?") && !strings.Contains(body, "client-call") {
		t.Fatalf("cancel notice should offer to book again: %q", body)
	}
	for _, row := range notificationsFor(t, ctx, b.ID)[notifyReminder24h] {
		if row.Status == "pending" {
			t.Fatalf("reminder still pending after cancel: %+v", row)
		}
	}
	clock.now = newStart.Add(-30 * time.Minute)
	if _, err := app.dispatchDueNotifications(ctx, 50, 0); err != nil {
		t.Fatal(err)
	}
	if len(platform.messages) != 4 {
		t.Fatalf("emails sent after cancel: %d", len(platform.messages))
	}
	got, err := app.toolBookingsGet(ctx, map[string]any{"_project_id": "test-proj", "id": b.ID})
	if err != nil || len(got.(map[string]any)["notifications"].([]bookingNotification)) == 0 {
		t.Fatalf("bookings_get should list notifications: %v", err)
	}
}

func TestShortNoticeBookingGetsNoReminders(t *testing.T) {
	platform := newBookingPlatform()
	app, ctx := newBookingsTest(t, platform)
	bt := createEmailType(t, app, ctx, nil)
	// futureSlot is about a day ahead: the 24-hour reminder would be due at
	// once, so only the 1-hour one is scheduled. A start 50 minutes away
	// gets neither.
	start := time.Now().UTC().Add(50 * time.Minute).Truncate(15 * time.Minute).Add(15 * time.Minute)
	clock := useTestClock(t, start.Add(-50*time.Minute))
	_ = clock
	out, err := app.toolBookingsCreate(ctx, bookingArgs(bt, start, "short-1"))
	if err != nil {
		t.Fatal(err)
	}
	n := notificationsFor(t, ctx, out.(map[string]any)["booking"].(*Booking).ID)
	if len(n[notifyReminder24h]) != 0 || len(n[notifyReminder1h]) != 0 || len(n[notifyConfirmation]) != 1 {
		t.Fatalf("short-notice notifications=%+v", n)
	}
	if !strings.HasPrefix(platform.messages[0]["subject"].(string), "Confirmed: Client call on ") {
		t.Fatalf("english subject=%q", platform.messages[0]["subject"])
	}
	if _, ok := platform.messages[0]["from"]; ok {
		t.Fatal("no sender set: Messaging's project default must be used")
	}
	if !strings.Contains(icsOf(t, platform.messages[0]), "METHOD:PUBLISH") {
		t.Fatal("without an organizer address the invite must be PUBLISH")
	}
}

func TestEmailsOffSendsNothing(t *testing.T) {
	platform := newBookingPlatform()
	app, ctx := newBookingsTest(t, platform)
	bt := createEmailType(t, app, ctx, map[string]any{"email_enabled": false})
	out, err := app.toolBookingsCreate(ctx, bookingArgs(bt, futureSlot().Add(48*time.Hour), "off-1"))
	if err != nil {
		t.Fatal(err)
	}
	id := out.(map[string]any)["booking"].(*Booking).ID
	if _, err := app.toolBookingsCancel(ctx, map[string]any{"_project_id": "test-proj", "id": id}); err != nil {
		t.Fatal(err)
	}
	if len(platform.messages) != 0 || len(notificationsFor(t, ctx, id)) != 0 {
		t.Fatalf("emails off: messages=%d rows=%+v", len(platform.messages), notificationsFor(t, ctx, id))
	}
}

func TestTurningEmailsOffStopsPendingReminders(t *testing.T) {
	platform := newBookingPlatform()
	app, ctx := newBookingsTest(t, platform)
	clock := useTestClock(t, time.Now())
	bt := createEmailType(t, app, ctx, nil)
	start := futureSlot().Add(48 * time.Hour)
	out, err := app.toolBookingsCreate(ctx, bookingArgs(bt, start, "toggle-1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolBookingTypesUpdate(ctx, map[string]any{"_project_id": "test-proj", "id": bt.ID, "email_enabled": false}); err != nil {
		t.Fatal(err)
	}
	clock.now = start.Add(-time.Hour + time.Minute)
	if _, err := app.dispatchDueNotifications(ctx, 50, 0); err != nil {
		t.Fatal(err)
	}
	if len(platform.messages) != 1 {
		t.Fatalf("only the confirmation should have gone out, got %d", len(platform.messages))
	}
	for _, kind := range []string{notifyReminder24h, notifyReminder1h} {
		row := notificationsFor(t, ctx, out.(map[string]any)["booking"].(*Booking).ID)[kind][0]
		if row.Status != "skipped" {
			t.Fatalf("%s=%+v, want skipped", kind, row)
		}
	}
}

func TestMessagingFailureRetriesThenNotConnectedSkips(t *testing.T) {
	platform := newBookingPlatform()
	platform.messagingErr = errors.New("smtp timeout")
	app, ctx := newBookingsTest(t, platform)
	clock := useTestClock(t, time.Now())
	prevBound := messagingBound
	bound := true
	messagingBound = func(*sdk.AppCtx) bool { return bound }
	t.Cleanup(func() { messagingBound = prevBound })

	bt := createEmailType(t, app, ctx, nil)
	out, err := app.toolBookingsCreate(ctx, bookingArgs(bt, futureSlot().Add(48*time.Hour), "retry-1"))
	if err != nil {
		t.Fatalf("a failed email must not fail the booking: %v", err)
	}
	id := out.(map[string]any)["booking"].(*Booking).ID
	row := notificationsFor(t, ctx, id)[notifyConfirmation][0]
	if row.Status != "pending" || row.Attempts != 1 || !strings.Contains(row.Error, "smtp timeout") {
		t.Fatalf("after failure=%+v", row)
	}
	// Not retried before its backoff...
	if settled, _ := app.dispatchDueNotifications(ctx, 50, id); settled != 0 {
		t.Fatal("retried before backoff")
	}
	// ...then sent once Messaging recovers.
	platform.messagingErr = nil
	clock.now = clock.now.Add(2 * time.Minute)
	if settled, _ := app.dispatchDueNotifications(ctx, 50, id); settled != 1 || len(platform.messages) != 1 {
		t.Fatalf("retry settled=%d messages=%d", settled, len(platform.messages))
	}

	// Without Messaging connected the email is skipped, not retried.
	platform.messagingErr = errors.New("app messaging not installed")
	bound = false
	out, err = app.toolBookingsCreate(ctx, bookingArgs(bt, futureSlot().Add(72*time.Hour), "retry-2"))
	if err != nil {
		t.Fatal(err)
	}
	row = notificationsFor(t, ctx, out.(map[string]any)["booking"].(*Booking).ID)[notifyConfirmation][0]
	if row.Status != "skipped" || !strings.Contains(row.Error, "not connected") {
		t.Fatalf("unbound=%+v", row)
	}
}

func TestICSFoldingKeepsUTF8Intact(t *testing.T) {
	line := "SUMMARY:" + strings.Repeat("é", 60)
	folded := icsFold(line)
	for i, part := range strings.Split(folded, "\r\n") {
		if len(part) > 75 {
			t.Fatalf("part %d is %d octets", i, len(part))
		}
		if !strings.HasPrefix(part, "SUMMARY") && !strings.HasPrefix(part, " ") {
			t.Fatalf("continuation %d must start with a space", i)
		}
	}
	if strings.ReplaceAll(folded, "\r\n ", "") != line {
		t.Fatal("unfolding must give back the original line")
	}
	if got := icsText("a,b;c\\d\ne"); got != `a\,b\;c\\d\ne` {
		t.Fatalf("escaped=%q", got)
	}
}

func TestIntakeSchemaValidation(t *testing.T) {
	app, ctx := newBookingsTest(t, newBookingPlatform())
	bt := createTestType(t, app, ctx, false)
	update := func(schema any) error {
		_, err := app.toolBookingTypesUpdate(ctx, map[string]any{"_project_id": "test-proj", "id": bt.ID, "intake_schema": schema})
		return err
	}
	for name, schema := range map[string]any{
		"bad key":        []any{map[string]any{"key": "Bad Key", "label": "x"}},
		"reserved key":   []any{map[string]any{"key": "invitee_email", "label": "x"}},
		"duplicate":      []any{map[string]any{"key": "a", "label": "x"}, map[string]any{"key": "a", "label": "y"}},
		"no label":       []any{map[string]any{"key": "a"}},
		"bad type":       []any{map[string]any{"key": "a", "label": "x", "type": "date"}},
		"select no opts": []any{map[string]any{"key": "a", "label": "x", "type": "select"}},
		"not an array":   "company",
	} {
		if err := update(schema); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if err := update([]any{
		map[string]any{"key": "company", "label": " Company ", "required": true},
		map[string]any{"key": "website", "label": "Website", "type": "url"},
		map[string]any{"key": "size", "label": "Team size", "type": "select", "options": []any{"1-10", "11-50"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := update(nil); err != nil {
		t.Fatalf("clearing questions: %v", err)
	}
}

func TestIntakeAnswersAreChecked(t *testing.T) {
	app, ctx := newBookingsTest(t, newBookingPlatform())
	bt := createEmailType(t, app, ctx, map[string]any{"email_enabled": false, "intake_schema": []any{
		map[string]any{"key": "company", "label": "Company", "required": true},
		map[string]any{"key": "website", "label": "Website", "type": "url"},
		map[string]any{"key": "size", "label": "Team size", "type": "select", "options": []any{"1-10", "11-50"}},
	}})
	book := func(key string, answers map[string]any) (*Booking, error) {
		args := bookingArgs(bt, futureSlot().Add(time.Duration(len(key))*time.Hour), key)
		args["intake_answers"] = answers
		out, err := app.toolBookingsCreate(ctx, args)
		if err != nil {
			return nil, err
		}
		return out.(map[string]any)["booking"].(*Booking), nil
	}
	if _, err := book("a", map[string]any{"website": "acme.test"}); err == nil || !strings.Contains(err.Error(), "Company is required") {
		t.Fatalf("missing required: %v", err)
	}
	if _, err := book("bb", map[string]any{"company": "Acme", "size": "500+"}); err == nil || !strings.Contains(err.Error(), "listed options") {
		t.Fatalf("bad option: %v", err)
	}
	if _, err := book("ccc", map[string]any{"company": "Acme", "website": "not a site"}); err == nil || !strings.Contains(err.Error(), "valid web address") {
		t.Fatalf("bad url: %v", err)
	}
	b, err := book("dddd", map[string]any{"company": "  Acme  ", "website": "acme.test", "size": "11-50", "notes": "hi"})
	if err != nil {
		t.Fatal(err)
	}
	answers := string(b.IntakeAnswers)
	for _, want := range []string{`"company":"Acme"`, `"website":"https://acme.test"`, `"size":"11-50"`, `"notes":"hi"`} {
		if !strings.Contains(answers, want) {
			t.Fatalf("answers %s missing %s", answers, want)
		}
	}
}

func TestPublicPageRendersQuestionsAndSendsTimezone(t *testing.T) {
	platform := newBookingPlatform()
	app, ctx := newBookingsTest(t, platform)
	bt := createEmailType(t, app, ctx, map[string]any{"intake_schema": []any{
		map[string]any{"key": "company", "label": "Company <Inc>", "required": true},
		map[string]any{"key": "notes", "label": "Anything else?", "type": "textarea"},
	}})
	page := publicPageHTML("test-proj", bt.Slug, bt)
	for _, want := range []string{`data-intake="company" required`, "Company &lt;Inc&gt;", `data-intake="notes"`, "invitee_timezone:browserZone", "intakeAnswers()"} {
		if !strings.Contains(page, want) {
			t.Fatalf("page missing %q", want)
		}
	}
	if strings.Contains(page, "<label>Notes<textarea") {
		t.Fatal("a notes question replaces the built-in Notes field")
	}
	if !strings.Contains(publicPageHTML("test-proj", "x", &BookingType{Title: "x"}), "<label>Notes<textarea") {
		t.Fatal("without questions the page keeps its Notes field")
	}

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/public/client-call/book?project_id=test-proj", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		rec := httptest.NewRecorder()
		app.handlePublic(rec, req)
		return rec
	}
	start := futureSlot().Add(48 * time.Hour).Format(time.RFC3339)
	rec := post(`{"start_at":"` + start + `","invitee_name":"Bo","invitee_email":"bo@example.com","intake_answers":{},"invitee_timezone":"Asia/Tokyo"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "is required") {
		t.Fatalf("missing answer: %d %s", rec.Code, rec.Body.String())
	}
	rec = post(`{"start_at":"` + start + `","invitee_name":"Bo","invitee_email":"bo@example.com","intake_answers":{"company":"Acme"},"invitee_timezone":"Asia/Tokyo"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("book: %d %s", rec.Code, rec.Body.String())
	}
	if body := platform.messages[0]["body"].(string); !strings.Contains(body, "(Asia/Tokyo)") {
		t.Fatalf("email should use the visitor's timezone: %q", body)
	}
}

func TestEmailSettingsValidation(t *testing.T) {
	app, ctx := newBookingsTest(t, newBookingPlatform())
	bt := createTestType(t, app, ctx, false)
	for name, args := range map[string]map[string]any{
		"sender with name": {"email_sender": "Brand <hello@brand.test>"},
		"bad reply-to":     {"email_reply_to": "nope"},
		"language":         {"email_language": "de"},
		"name injection":   {"email_from_name": "Brand\r\nBcc: x@y.z"},
	} {
		args["_project_id"], args["id"] = "test-proj", bt.ID
		if _, err := app.toolBookingTypesUpdate(ctx, args); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestManifestsDeclareMessagingAndAgree(t *testing.T) {
	embedded := (&App{}).Manifest()
	raw, err := os.ReadFile("apteva.yaml")
	if err != nil {
		t.Fatal(err)
	}
	source, err := sdk.ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if embedded.Version != source.Version {
		t.Fatalf("embedded version %s != apteva.yaml %s", embedded.Version, source.Version)
	}
	for _, m := range []*sdk.Manifest{&embedded, source} {
		found := false
		for _, integration := range m.Requires.Integrations {
			if integration.Role == "messaging" {
				found = !integration.Required && len(integration.Capabilities) == 1 && integration.Capabilities[0] == "message.send"
			}
		}
		if !found {
			t.Fatalf("manifest %s must declare an optional messaging integration with message.send", m.Version)
		}
	}
	if len((&App{}).Workers()) != 1 {
		t.Fatal("the invitee-emails worker must be registered")
	}
}

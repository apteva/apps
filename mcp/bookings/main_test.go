package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

type bookingPlatform struct {
	tk.BasePlatformClient
	mu          sync.Mutex
	calls       []string
	events      []map[string]any
	nextEventID int64
	nextRoomID  int64
	// crmActivities records every contacts_log_activity input.
	crmActivities []map[string]any
	crmUpserts    int
	// messages records every messaging.send_message input; messagingErr,
	// when set, fails those calls.
	messages      []map[string]any
	messagingErr  error
	nextMessageID int64
}

func newBookingPlatform() *bookingPlatform {
	return &bookingPlatform{nextEventID: 100, nextRoomID: 200}
}

func (p *bookingPlatform) CallAppResult(appName, tool string, input map[string]any, out any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, appName+":"+tool)
	var response any = map[string]any{}
	switch appName + ":" + tool {
	case "calendar:events_list":
		response = map[string]any{"events": append([]map[string]any(nil), p.events...)}
	case "calendar:events_create":
		p.nextEventID++
		id := p.nextEventID
		p.events = append(p.events, map[string]any{
			"id": id, "event_id": id, "start_at": input["start_at"], "end_at": input["end_at"],
		})
		response = map[string]any{"id": id}
	case "calendar:events_update":
		id := int64FromAny(input["event_id"])
		for _, event := range p.events {
			if int64FromAny(event["id"]) == id {
				event["start_at"], event["end_at"] = input["start_at"], input["end_at"]
			}
		}
	case "calendar:events_delete":
		id := int64FromAny(input["event_id"])
		kept := p.events[:0]
		for _, event := range p.events {
			if int64FromAny(event["id"]) != id {
				kept = append(kept, event)
			}
		}
		p.events = kept
	case "calendar:calendars_list":
		response = map[string]any{"calendars": []map[string]any{{"id": 5, "name": "Work", "enabled": true}}}
	case "calendar:calendars_create":
		response = map[string]any{"id": 6}
	case "calendar:calendars_update":
		response = map[string]any{"updated": true}
	case "calls:calls_create_room":
		p.nextRoomID++
		response = map[string]any{"room": map[string]any{"id": p.nextRoomID}, "host_join_url": "https://calls.test/host-secret"}
	case "calls:calls_create_join_token":
		response = map[string]any{"join_url": "https://calls.test/guest"}
	case "calls:calls_end_room":
		response = map[string]any{"ended": true}
	case "crm:contacts_upsert_by_channel":
		p.crmUpserts++
		response = map[string]any{"contact": map[string]any{"id": 300}}
	case "messaging:send_message":
		if p.messagingErr != nil {
			return p.messagingErr
		}
		p.messages = append(p.messages, input)
		p.nextMessageID++
		response = map[string]any{"id": 900 + p.nextMessageID, "status": "queued"}
	case "crm:contacts_log_activity":
		p.crmActivities = append(p.crmActivities, input)
		response = map[string]any{"activity": map[string]any{"id": len(p.crmActivities)}}
	}
	data, err := json.Marshal(response)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func int64FromAny(value any) int64 {
	switch value := value.(type) {
	case int64:
		return value
	case int:
		return int64(value)
	case float64:
		return int64(value)
	}
	return 0
}

func newBookingsTest(t *testing.T, platform sdk.PlatformClient) (*App, *sdk.AppCtx) {
	t.Helper()
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("test-proj"), tk.WithPlatform(platform))
	app := &App{}
	globalCtx = ctx
	publicRateLimit = newRequestLimiter()
	notifyInline = true
	t.Cleanup(func() { notifyInline = false })
	return app, ctx
}

func TestManifestDeclaresPublicGatewayRoutes(t *testing.T) {
	manifest := (&App{}).Manifest()
	public := map[string]bool{}
	for _, route := range manifest.Provides.HTTPRoutes {
		if route.NoAuth {
			public[route.Prefix] = true
		}
	}
	for _, prefix := range []string{"/public/", "/b/"} {
		if !public[prefix] {
			t.Fatalf("manifest route %q must declare no_auth for the server proxy", prefix)
		}
	}
}

func TestManifestDeclaresHomeBookedCallsWidget(t *testing.T) {
	manifest := (&App{}).Manifest()
	if len(manifest.Provides.UIComponents) != 1 {
		t.Fatalf("ui components=%+v", manifest.Provides.UIComponents)
	}
	component := manifest.Provides.UIComponents[0]
	if component.Name != "booked-calls" || component.Entry != "/ui/BookedCallsWidget.mjs" {
		t.Fatalf("component identity=%+v", component)
	}
	if !component.Suggested || component.Visibility != "project" || component.DefaultSize != "half" {
		t.Fatalf("component placement=%+v", component)
	}
	if len(component.Slots) != 1 || component.Slots[0] != "dashboard.home" {
		t.Fatalf("component slots=%+v", component.Slots)
	}
	if len(component.SupportedSizes) != 2 || component.SupportedSizes[0] != "half" || component.SupportedSizes[1] != "full" {
		t.Fatalf("component sizes=%+v", component.SupportedSizes)
	}
	if len(component.RefreshTopics) != 5 {
		t.Fatalf("component refresh topics=%+v", component.RefreshTopics)
	}
	if component.SettingsSchema["type"] != "object" {
		t.Fatalf("component settings schema=%+v", component.SettingsSchema)
	}
}

func TestPublicManagementURLsRetainProjectScope(t *testing.T) {
	_, ctx := newBookingsTest(t, newBookingPlatform())
	manageURL := publicManageURL(ctx, "project with spaces", "manage-token")
	if !strings.Contains(manageURL, "/b/manage-token?project_id=project+with+spaces") {
		t.Fatalf("manage URL lost project scope: %s", manageURL)
	}

	booking := &Booking{
		ProjectID:         "test-proj",
		Status:            "confirmed",
		StartAt:           futureSlot().Format(time.RFC3339),
		CancellationToken: "cancel-token",
		RescheduleToken:   "reschedule-token",
	}
	bookingType := &BookingType{Title: "Client call", Slug: "client-call"}
	page := managePageHTML(booking, bookingType)
	for _, action := range []string{
		"/b/reschedule-token/reschedule?project_id=test-proj",
		"/b/cancel-token/cancel?project_id=test-proj",
	} {
		if !strings.Contains(page, action) {
			t.Fatalf("manage page action lost project scope %q", action)
		}
	}
	reschedulePage := reschedulePageHTML("test-proj", "reschedule-token", bookingType)
	if !strings.Contains(reschedulePage, "/reschedule?project_id='+encodeURIComponent(PID)") {
		t.Fatal("reschedule submission lost project scope")
	}
}

func createTestType(t *testing.T, app *App, ctx *sdk.AppCtx, calls bool) *BookingType {
	t.Helper()
	location := "external_url"
	if calls {
		location = "calls"
	}
	out, err := app.toolBookingTypesCreate(ctx, map[string]any{
		"_project_id":             "test-proj",
		"title":                   "Client call",
		"slug":                    "client-call",
		"duration_minutes":        30,
		"timezone":                "UTC",
		"location_kind":           location,
		"location_value":          "https://meet.test/client",
		"calls_enabled":           calls,
		"crm_enabled":             false,
		"destination_calendar_id": 5,
		"calendar_ids":            []any{float64(5)},
		"availability_rules": map[string]any{
			"minimum_notice_minutes": 0,
			"booking_horizon_days":   30,
			"working_hours": map[string]any{
				"mon": map[string]any{"start": "00:00", "end": "23:59"},
				"tue": map[string]any{"start": "00:00", "end": "23:59"},
				"wed": map[string]any{"start": "00:00", "end": "23:59"},
				"thu": map[string]any{"start": "00:00", "end": "23:59"},
				"fri": map[string]any{"start": "00:00", "end": "23:59"},
				"sat": map[string]any{"start": "00:00", "end": "23:59"},
				"sun": map[string]any{"start": "00:00", "end": "23:59"},
			},
		},
	})
	if err != nil {
		t.Fatalf("create booking type: %v", err)
	}
	return out.(map[string]any)["booking_type"].(*BookingType)
}

func futureSlot() time.Time {
	now := time.Now().UTC().Add(24 * time.Hour)
	return time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, time.UTC)
}

func bookingArgs(bt *BookingType, start time.Time, key string) map[string]any {
	return map[string]any{
		"_project_id": "test-proj", "booking_type_id": bt.ID,
		"start_at": start.Format(time.RFC3339), "invitee_name": "Alice",
		"invitee_email": "alice@example.com", "idempotency_key": key,
	}
}

func TestBookingCreateRevalidatesAndIsIdempotent(t *testing.T) {
	platform := newBookingPlatform()
	app, ctx := newBookingsTest(t, platform)
	bt := createTestType(t, app, ctx, false)
	start := futureSlot()
	first, err := app.toolBookingsCreate(ctx, bookingArgs(bt, start, "request-1"))
	if err != nil {
		t.Fatalf("create booking: %v", err)
	}
	booking := first.(map[string]any)["booking"].(*Booking)
	if booking.CalendarEventID == 0 {
		t.Fatal("calendar event was not persisted")
	}
	second, err := app.toolBookingsCreate(ctx, bookingArgs(bt, start, "request-1"))
	if err != nil {
		t.Fatalf("idempotent replay: %v", err)
	}
	if second.(map[string]any)["booking"].(*Booking).ID != booking.ID {
		t.Fatal("idempotent replay created another booking")
	}
	if _, err := app.toolBookingsCreate(ctx, bookingArgs(bt, start, "request-2")); err == nil || !strings.Contains(err.Error(), "no longer available") {
		t.Fatalf("expected conflict, got %v", err)
	}
}

func TestPublicBookingResponseDoesNotLeakHostURLOrTokens(t *testing.T) {
	platform := newBookingPlatform()
	app, ctx := newBookingsTest(t, platform)
	_ = createTestType(t, app, ctx, true)
	body := fmt.Sprintf(`{"start_at":%q,"invitee_name":"Alice","invitee_email":"alice@example.com","idempotency_key":"public-1"}`, futureSlot().Format(time.RFC3339))
	req := httptest.NewRequest(http.MethodPost, "/public/client-call/book?project_id=test-proj", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	app.handlePublic(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	response := rec.Body.String()
	for _, secret := range []string{"host_join_url", "host-secret", "cancellation_token", "reschedule_token"} {
		if strings.Contains(response, secret) {
			t.Fatalf("public response leaked %q: %s", secret, response)
		}
	}
	if !strings.Contains(response, "calls_guest_join_url") || !strings.Contains(response, "public_manage_url") {
		t.Fatalf("public response missing guest fields: %s", response)
	}
}

func TestBookingActionsRejectGET(t *testing.T) {
	app, _ := newBookingsTest(t, newBookingPlatform())
	req := httptest.NewRequest(http.MethodGet, "/bookings/1/cancel?project_id=test-proj", nil)
	rec := httptest.NewRecorder()
	app.handleBookingItem(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status=%d, want 405", rec.Code)
	}
}

func TestCancellationEndsCallsAndDeletesCalendarEvent(t *testing.T) {
	platform := newBookingPlatform()
	app, ctx := newBookingsTest(t, platform)
	bt := createTestType(t, app, ctx, true)
	out, err := app.toolBookingsCreate(ctx, bookingArgs(bt, futureSlot(), "cancel-1"))
	if err != nil {
		t.Fatal(err)
	}
	b := out.(map[string]any)["booking"].(*Booking)
	if _, err := app.toolBookingsCancel(ctx, map[string]any{"_project_id": "test-proj", "id": b.ID}); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadBookingByID(ctx, "test-proj", b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != "cancelled" || loaded.CalendarEventID != 0 || loaded.CallsRoomID != 0 || loaded.CallsHostJoinURL != "" {
		t.Fatalf("resources were not cleared: %+v", loaded)
	}
	joined := strings.Join(platform.calls, ",")
	if !strings.Contains(joined, "calendar:events_delete") || !strings.Contains(joined, "calls:calls_end_room") {
		t.Fatalf("cleanup calls missing: %s", joined)
	}
}

func TestCallsRoomIsEndedWhenPersistenceFails(t *testing.T) {
	platform := newBookingPlatform()
	app, ctx := newBookingsTest(t, platform)
	bt := createTestType(t, app, ctx, true)
	if _, err := ctx.AppDB().Exec(`
		CREATE TRIGGER fail_calls_persistence
		BEFORE UPDATE OF calls_room_id ON bookings
		BEGIN SELECT RAISE(FAIL, 'forced calls persistence failure'); END;
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolBookingsCreate(ctx, bookingArgs(bt, futureSlot(), "calls-failure")); err == nil {
		t.Fatal("expected the forced persistence failure")
	}
	if !strings.Contains(strings.Join(platform.calls, ","), "calls:calls_end_room") {
		t.Fatalf("created Calls room was not ended: %v", platform.calls)
	}
	var count int
	if err := ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM bookings`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("failed booking was retained: count=%d", count)
	}
}

func TestDefaultDestinationCalendarIsIncludedInConflictChecks(t *testing.T) {
	platform := newBookingPlatform()
	app, ctx := newBookingsTest(t, platform)
	bt := createTestType(t, app, ctx, false)
	bt.DestinationCalendarID = 0
	if _, err := ctx.AppDB().Exec(`UPDATE booking_types SET destination_calendar_id=0 WHERE id=?`, bt.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolBookingsFindSlots(ctx, map[string]any{
		"_project_id": "test-proj", "booking_type_id": bt.ID, "limit": 1,
	}); err != nil {
		t.Fatal(err)
	}
	reloaded, err := loadBookingTypeByID(ctx, "test-proj", bt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.DestinationCalendarID != 6 {
		t.Fatalf("default destination was not resolved and persisted: %d", reloaded.DestinationCalendarID)
	}
	joined := strings.Join(platform.calls, ",")
	if !strings.Contains(joined, "calendar:calendars_create") || !strings.Contains(joined, "calendar:events_list") {
		t.Fatalf("expected destination setup and conflict check: %s", joined)
	}
}

func TestTimezoneAndZeroNoticeRules(t *testing.T) {
	rules := parseRules(json.RawMessage(`{"minimum_notice_minutes":0,"booking_horizon_days":7,"working_hours":{"mon":{"start":"09:00","end":"17:00"}}}`))
	if rules.MinimumNoticeMins != 0 {
		t.Fatalf("zero notice became %d", rules.MinimumNoticeMins)
	}
	loc, err := time.LoadLocation("Europe/Madrid")
	if err != nil {
		t.Fatal(err)
	}
	// 08:00 UTC is 09:00 in Madrid during winter.
	start := time.Date(2026, time.January, 5, 8, 0, 0, 0, time.UTC)
	if !withinWorkingHours(start, start.Add(30*time.Minute), loc, rules.WorkingHours) {
		t.Fatal("timezone-aware working hours rejected a valid Madrid slot")
	}
}

func TestBookingsListCanSelectUpcomingCallsForWidget(t *testing.T) {
	app, ctx := newBookingsTest(t, newBookingPlatform())
	bookingType := createTestType(t, app, ctx, true)
	now := time.Now().UTC().Truncate(time.Second)

	type fixture struct {
		status string
		start  time.Time
		end    time.Time
		room   any
	}
	fixtures := []fixture{
		{status: "confirmed", start: now.Add(2 * time.Hour), end: now.Add(150 * time.Minute), room: 12},
		{status: "rescheduled", start: now.Add(time.Hour), end: now.Add(90 * time.Minute), room: 11},
		{status: "cancelled", start: now.Add(30 * time.Minute), end: now.Add(time.Hour), room: 10},
		{status: "confirmed", start: now.Add(45 * time.Minute), end: now.Add(75 * time.Minute), room: nil},
		{status: "confirmed", start: now.Add(-time.Hour), end: now.Add(-30 * time.Minute), room: 9},
	}
	for index, item := range fixtures {
		if _, err := ctx.AppDB().Exec(`INSERT INTO bookings (
			project_id, booking_type_id, status, start_at, end_at, timezone,
			invitee_name, invitee_email, calls_room_id, cancellation_token,
			reschedule_token, idempotency_key
		) VALUES (?, ?, ?, ?, ?, 'UTC', ?, ?, ?, ?, ?, ?)`,
			"test-proj", bookingType.ID, item.status, item.start.Format(time.RFC3339), item.end.Format(time.RFC3339),
			fmt.Sprintf("Guest %d", index), fmt.Sprintf("guest-%d@example.com", index), item.room,
			fmt.Sprintf("cancel-%d", index), fmt.Sprintf("reschedule-%d", index), fmt.Sprintf("widget-%d", index),
		); err != nil {
			t.Fatalf("insert fixture %d: %v", index, err)
		}
	}

	result, err := app.toolBookingsList(ctx, map[string]any{
		"_project_id": "test-proj",
		"active":      true,
		"calls_only":  true,
		"ends_after":  now.Format(time.RFC3339),
		"order":       "asc",
	})
	if err != nil {
		t.Fatal(err)
	}
	bookings := result.(map[string]any)["bookings"].([]*Booking)
	if len(bookings) != 2 {
		t.Fatalf("bookings=%+v, want two upcoming active Calls bookings", bookings)
	}
	if bookings[0].Status != "rescheduled" || bookings[1].Status != "confirmed" || bookings[0].StartAt >= bookings[1].StartAt {
		t.Fatalf("bookings not in ascending widget order: %+v", bookings)
	}
}

func TestManifestPublishesBookingLifecycleEvents(t *testing.T) {
	embedded := (&App{}).Manifest()
	raw, err := os.ReadFile("apteva.yaml")
	if err != nil {
		t.Fatal(err)
	}
	source, err := sdk.ParseManifest(raw)
	if err != nil {
		t.Fatalf("parse apteva.yaml: %v", err)
	}
	if !reflect.DeepEqual(embedded.Provides.Publishes, source.Provides.Publishes) {
		t.Fatalf("embedded and apteva.yaml publishes differ:\nembedded=%+v\nsource=%+v", embedded.Provides.Publishes, source.Provides.Publishes)
	}
	want := []string{"booking.created", "booking.rescheduled", "booking.cancelled", "booking.completed", "booking.no_show"}
	if len(embedded.Provides.Publishes) != len(want) {
		t.Fatalf("publishes=%+v", embedded.Provides.Publishes)
	}
	// Every declared field must be in the runtime payload, and the reverse.
	payload := bookingEventPayload("p", &BookingType{Slug: "s"}, &Booking{})
	for i, decl := range embedded.Provides.Publishes {
		if decl.Name != want[i] || decl.Description == "" {
			t.Fatalf("event %d=%+v, want %s with description", i, decl, want[i])
		}
		if len(decl.Payload) != len(payload) {
			t.Fatalf("%s declares %d fields, payload has %d", decl.Name, len(decl.Payload), len(payload))
		}
		for field := range payload {
			if _, ok := decl.Payload[field]; !ok {
				t.Fatalf("%s does not declare payload field %q", decl.Name, field)
			}
		}
	}
	widget := embedded.Provides.UIComponents[0].RefreshTopics
	if !reflect.DeepEqual(widget, want) {
		t.Fatalf("widget refresh topics %v drifted from published events %v", widget, want)
	}
}

func newBookingsTestWithEvents(t *testing.T, platform sdk.PlatformClient) (*App, *sdk.AppCtx, *tk.EmitRecorder) {
	t.Helper()
	rec := tk.NewEmitRecorder()
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("test-proj"), tk.WithPlatform(platform), tk.WithEmitter(rec))
	globalCtx = ctx
	publicRateLimit = newRequestLimiter()
	notifyInline = true
	t.Cleanup(func() { notifyInline = false })
	return &App{}, ctx, rec
}

func enableCRM(t *testing.T, app *App, ctx *sdk.AppCtx, bt *BookingType) {
	t.Helper()
	if _, err := app.toolBookingTypesUpdate(ctx, map[string]any{"_project_id": "test-proj", "id": bt.ID, "crm_enabled": true}); err != nil {
		t.Fatalf("enable CRM: %v", err)
	}
}

func lastEvent(t *testing.T, rec *tk.EmitRecorder, topic string) map[string]any {
	t.Helper()
	events := rec.EventsByTopic(topic)
	if len(events) == 0 {
		t.Fatalf("no %s event; got %+v", topic, rec.Events())
	}
	data, ok := events[len(events)-1].Data.(map[string]any)
	if !ok {
		t.Fatalf("%s data is %T", topic, events[len(events)-1].Data)
	}
	return data
}

func TestBookingLifecycleEventsCarrySlugAndSourceAndLogCRM(t *testing.T) {
	platform := newBookingPlatform()
	app, ctx, rec := newBookingsTestWithEvents(t, platform)
	bt := createTestType(t, app, ctx, false)
	enableCRM(t, app, ctx, bt)

	args := bookingArgs(bt, futureSlot(), "lifecycle-1")
	args["source"] = "public"
	out, err := app.toolBookingsCreate(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	b := out.(map[string]any)["booking"].(*Booking)
	created := lastEvent(t, rec, "booking.created")
	if created["booking_type_slug"] != "client-call" || created["source"] != "public" || created["crm_contact_id"] != int64(300) {
		t.Fatalf("created payload=%+v", created)
	}

	newStart := futureSlot().Add(2 * time.Hour)
	if _, err := app.toolBookingsReschedule(ctx, map[string]any{"_project_id": "test-proj", "id": b.ID, "start_at": newStart.Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	rescheduled := lastEvent(t, rec, "booking.rescheduled")
	if rescheduled["booking_type_slug"] != "client-call" || rescheduled["source"] != "public" || rescheduled["start_at"] != newStart.Format(time.RFC3339) {
		t.Fatalf("rescheduled payload=%+v", rescheduled)
	}

	if _, err := app.toolBookingsCancel(ctx, map[string]any{"_project_id": "test-proj", "id": b.ID, "reason": "client asked"}); err != nil {
		t.Fatal(err)
	}
	cancelled := lastEvent(t, rec, "booking.cancelled")
	if cancelled["booking_type_slug"] != "client-call" || cancelled["status"] != "cancelled" {
		t.Fatalf("cancelled payload=%+v", cancelled)
	}

	if platform.crmUpserts != 1 {
		t.Fatalf("contact upserted %d times, want once", platform.crmUpserts)
	}
	wantPrefixes := []string{"Booked Client call for ", "Rescheduled Client call from " + futureSlot().Format(time.RFC3339) + " to " + newStart.Format(time.RFC3339), "Cancelled Client call for " + newStart.Format(time.RFC3339) + ": client asked"}
	if len(platform.crmActivities) != len(wantPrefixes) {
		t.Fatalf("crm activities=%+v", platform.crmActivities)
	}
	for i, prefix := range wantPrefixes {
		activity := platform.crmActivities[i]
		body, _ := activity["body"].(string)
		if !strings.HasPrefix(body, prefix) || int64FromAny(activity["contact_id"]) != 300 || activity["source"] != "bookings" {
			t.Fatalf("activity %d=%+v, want body starting %q", i, activity, prefix)
		}
	}
}

func TestCompletedAndNoShowLogCRMAndEmitSlug(t *testing.T) {
	platform := newBookingPlatform()
	app, ctx, rec := newBookingsTestWithEvents(t, platform)
	bt := createTestType(t, app, ctx, false)
	first, err := app.toolBookingsCreate(ctx, bookingArgs(bt, futureSlot(), "status-1"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := app.toolBookingsCreate(ctx, bookingArgs(bt, futureSlot().Add(time.Hour), "status-2"))
	if err != nil {
		t.Fatal(err)
	}
	// CRM turned on after booking: the contact is created on the next change.
	enableCRM(t, app, ctx, bt)
	if _, err := app.toolBookingsMarkCompleted(ctx, map[string]any{"_project_id": "test-proj", "id": first.(map[string]any)["booking"].(*Booking).ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolBookingsMarkNoShow(ctx, map[string]any{"_project_id": "test-proj", "id": second.(map[string]any)["booking"].(*Booking).ID}); err != nil {
		t.Fatal(err)
	}
	for _, topic := range []string{"booking.completed", "booking.no_show"} {
		payload := lastEvent(t, rec, topic)
		if payload["booking_type_slug"] != "client-call" || payload["source"] != "manual" || payload["crm_contact_id"] != int64(300) {
			t.Fatalf("%s payload=%+v", topic, payload)
		}
	}
	if len(platform.crmActivities) != 2 {
		t.Fatalf("crm activities=%+v", platform.crmActivities)
	}
	if body := platform.crmActivities[0]["body"].(string); !strings.HasPrefix(body, "Completed Client call on ") {
		t.Fatalf("completed body=%q", body)
	}
	if body := platform.crmActivities[1]["body"].(string); !strings.HasPrefix(body, "No-show for Client call on ") {
		t.Fatalf("no-show body=%q", body)
	}
}

func TestCRMDisabledLogsNothing(t *testing.T) {
	platform := newBookingPlatform()
	app, ctx := newBookingsTest(t, platform)
	bt := createTestType(t, app, ctx, false)
	out, err := app.toolBookingsCreate(ctx, bookingArgs(bt, futureSlot(), "no-crm-1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.toolBookingsCancel(ctx, map[string]any{"_project_id": "test-proj", "id": out.(map[string]any)["booking"].(*Booking).ID}); err != nil {
		t.Fatal(err)
	}
	if platform.crmUpserts != 0 || len(platform.crmActivities) != 0 {
		t.Fatalf("CRM called with CRM disabled: upserts=%d activities=%+v", platform.crmUpserts, platform.crmActivities)
	}
}

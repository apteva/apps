package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	waAdv "go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	goproto "google.golang.org/protobuf/proto"
)

func newTestApp(t *testing.T) (*App, *sdk.AppCtx, *tk.EmitRecorder) {
	t.Helper()
	rec := tk.NewEmitRecorder()
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithProjectID("project-1"), tk.WithEmitter(rec))
	return &App{ctx: ctx, status: statusDisconnected}, ctx, rec
}

// newTestClient builds an offline whatsmeow client whose store claims the
// given own JID (nil for an unpaired device).
func newTestClient(t *testing.T, own *types.JID) (*whatsmeow.Client, *sqlstore.Container) {
	t.Helper()
	dsn := "file:" + filepath.Join(t.TempDir(), "wa.db") + "?_pragma=foreign_keys(1)"
	container, err := sqlstore.New(context.Background(), "sqlite", dsn, waLog.Noop)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = container.Close() })
	device := container.NewDevice()
	device.ID = own
	return whatsmeow.NewClient(device, waLog.Noop), container
}

func countMessages(t *testing.T, ctx *sdk.AppCtx) int {
	t.Helper()
	var n int
	if err := ctx.AppDB().QueryRow(`SELECT COUNT(*) FROM messages`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestManifestIsProjectScoped(t *testing.T) {
	m := (&App{}).Manifest()
	if m.Version != "0.5.0" {
		t.Fatalf("version=%q", m.Version)
	}
	if len(m.Scopes) != 1 || m.Scopes[0] != "project" {
		t.Fatalf("scopes=%v, want [project]: one sidecar holds one linked device", m.Scopes)
	}
}

func TestNormalizePhone(t *testing.T) {
	cases := map[string]string{
		"whatsapp:+14155550123":         "+14155550123",
		"tel:+14155550123":              "+14155550123",
		"+1 (415) 555-0123":             "+14155550123",
		"0033 6 12 34 56 78":            "+33612345678",
		"33612345678":                   "+33612345678",
		"14155550123@s.whatsapp.net":    "+14155550123",
		"14155550123:12@s.whatsapp.net": "+14155550123",
		"0612345678":                    "", // national format: refuse, don't guess
		"+0612345678":                   "",
		"+1234567890123456":             "", // > 15 digits
		"not-a-phone@s.whatsapp.net":    "",
		"12345@lid":                     "",
		"whatsapp:not-a-phone":          "",
		"short":                         "",
	}
	for in, want := range cases {
		if got := normalizePhone(in); got != want {
			t.Errorf("normalizePhone(%q)=%q, want %q", in, got, want)
		}
	}
}

func TestMessageTextSkipsControlTraffic(t *testing.T) {
	if _, ok := messageText(&waProto.Message{ReactionMessage: &waProto.ReactionMessage{Text: goproto.String("👍")}}); ok {
		t.Fatal("reaction must not be stored as a message")
	}
	if _, ok := messageText(&waProto.Message{ProtocolMessage: &waProto.ProtocolMessage{}}); ok {
		t.Fatal("protocol message must not be stored")
	}
	if got, ok := messageText(&waProto.Message{ImageMessage: &waProto.ImageMessage{}}); !ok || got != "[image]" {
		t.Fatalf("image without caption = %q, %v", got, ok)
	}
	if got, _ := messageText(&waProto.Message{Conversation: goproto.String("hi")}); got != "hi" {
		t.Fatalf("conversation = %q", got)
	}
}

func TestSendWhatsAppRejectsBadNumberBeforeConnection(t *testing.T) {
	app, ctx, _ := newTestApp(t)
	_, err := app.toolSendWhatsApp(ctx, map[string]any{"To": "0612345678", "Body": "hello"})
	if err == nil || !strings.Contains(err.Error(), "international format") {
		t.Fatalf("unexpected error: %v", err)
	}
	_, err = app.toolSendWhatsApp(ctx, map[string]any{"To": "+14155550123", "Body": "hello"})
	if err == nil || err.Error() != "WhatsApp Web is not connected" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func inbound(chat, sender, senderAlt types.JID, id, text string) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: sender, SenderAlt: senderAlt},
			ID:            types.MessageID(id),
			Timestamp:     time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC),
		},
		Message: &waProto.Message{Conversation: goproto.String(text)},
	}
}

func TestInboundDirectMessageAddressing(t *testing.T) {
	app, ctx, rec := newTestApp(t)
	own := types.NewJID("33600000001", types.DefaultUserServer)
	client, _ := newTestClient(t, &own)
	app.client = client

	// Phone-addressed sender.
	pn := types.NewJID("14155550123", types.DefaultUserServer)
	app.handleWAEvent(client, inbound(pn, pn, types.EmptyJID, "m1", "hello"))
	// LID-addressed sender with the phone as alternate address.
	lid := types.NewJID("987654321", types.HiddenUserServer)
	alt := types.NewJID("447700900123", types.DefaultUserServer)
	app.handleWAEvent(client, inbound(lid, lid, alt, "m2", "from lid"))

	msgs := app.recentMessages(messageFilter{Limit: 10})
	if len(msgs) != 2 {
		t.Fatalf("got %d messages", len(msgs))
	}
	byID := map[string]messageRow{}
	for _, m := range msgs {
		byID[m.MessageID] = m
	}
	if m := byID["m1"]; m.From != "+14155550123" || m.To != "+33600000001" || m.Direction != "in" {
		t.Fatalf("m1 = %+v", m)
	}
	if m := byID["m2"]; m.From != "+447700900123" || m.To != "+33600000001" {
		t.Fatalf("m2 (LID) = %+v", m)
	}
	if n := len(rec.EventsByTopic("message.received")); n != 2 {
		t.Fatalf("message.received emitted %d times", n)
	}
	_ = ctx
}

func TestInboundSkipsStatusAndDuplicates(t *testing.T) {
	app, ctx, rec := newTestApp(t)
	own := types.NewJID("33600000001", types.DefaultUserServer)
	client, _ := newTestClient(t, &own)
	app.client = client
	pn := types.NewJID("14155550123", types.DefaultUserServer)

	app.handleWAEvent(client, inbound(types.StatusBroadcastJID, pn, types.EmptyJID, "s1", "status update"))
	app.handleWAEvent(client, inbound(types.NewJID("123", types.BroadcastServer), pn, types.EmptyJID, "b1", "broadcast list"))
	app.handleWAEvent(client, inbound(types.NewJID("456", types.NewsletterServer), pn, types.EmptyJID, "n1", "channel post"))
	if n := countMessages(t, ctx); n != 0 {
		t.Fatalf("stored %d status/broadcast/channel messages", n)
	}

	dm := inbound(pn, pn, types.EmptyJID, "d1", "hello")
	app.handleWAEvent(client, dm)
	app.handleWAEvent(client, dm) // redelivery
	if n := countMessages(t, ctx); n != 1 {
		t.Fatalf("stored %d rows for one message", n)
	}
	if n := len(rec.EventsByTopic("message.received")); n != 1 {
		t.Fatalf("redelivered message announced %d times", n)
	}
}

func groupMessage(group, sender, senderAlt types.JID, id, text string, mentions ...string) *events.Message {
	evt := inbound(group, sender, senderAlt, id, "")
	evt.Info.IsGroup = true
	evt.Info.PushName = "Alice"
	evt.Message = &waProto.Message{ExtendedTextMessage: &waProto.ExtendedTextMessage{
		Text:        goproto.String(text),
		ContextInfo: &waProto.ContextInfo{MentionedJID: mentions},
	}}
	return evt
}

func TestGroupMessagesStoredAndAnnouncedSeparately(t *testing.T) {
	app, ctx, rec := newTestApp(t)
	own := types.NewJID("33600000001", types.DefaultUserServer)
	client, _ := newTestClient(t, &own)
	client.Store.LID = types.NewJID("555000111", types.HiddenUserServer)
	app.client = client
	group := types.NewJID("120363000000000001", types.GroupServer)
	app.setGroupName(group, "Sales team")

	lid := types.NewJID("987654321", types.HiddenUserServer)
	alt := types.NewJID("447700900123", types.DefaultUserServer)
	app.handleWAEvent(client, groupMessage(group, lid, alt, "g1", "morning all"))
	app.handleWAEvent(client, groupMessage(group, lid, alt, "g2", "@you can you check?", "555000111@lid"))
	app.handleWAEvent(client, groupMessage(group, lid, alt, "g2", "@you can you check?", "555000111@lid")) // redelivery

	if n := len(rec.EventsByTopic("message.received")); n != 0 {
		t.Fatalf("group chatter announced as direct message %d times", n)
	}
	evts := rec.EventsByTopic("group_message.received")
	if len(evts) != 2 {
		t.Fatalf("group_message.received emitted %d times", len(evts))
	}
	data, _ := json.Marshal(evts[1].Data)
	var got map[string]any
	_ = json.Unmarshal(data, &got)
	if got["group_jid"] != group.String() || got["group_name"] != "Sales team" || got["from"] != "+447700900123" ||
		got["sender_name"] != "Alice" || got["mentions_me"] != true {
		t.Fatalf("event payload = %v", got)
	}

	msgs := app.recentMessages(messageFilter{Limit: 10, ChatType: "group"})
	if len(msgs) != 2 {
		t.Fatalf("group filter returned %d", len(msgs))
	}
	m := msgs[0]
	if m.ChatType != "group" || m.ChatName != "Sales team" || m.ChatJID != group.String() || m.To != group.String() || !m.MentionsMe {
		t.Fatalf("stored group message = %+v", m)
	}
	if n := countMessages(t, ctx); n != 2 {
		t.Fatalf("stored %d rows", n)
	}
}

func TestMessageFilters(t *testing.T) {
	app, ctx, _ := newTestApp(t)
	_, err := ctx.AppDB().Exec(
		`INSERT INTO messages (project_id, direction, from_addr, to_addr, chat_jid, chat_type, message_id, body_text, occurred_at, thread_id) VALUES
			('project-1', 'in',  '+14155550111', '+999', '111@s.whatsapp.net', 'direct', 'd1', 'dm from 111', '2026-12-09T10:00:00Z', '+14155550111'),
			('project-1', 'out', '+999', '+14155550111', '111@s.whatsapp.net', 'direct', 'd2', 'dm to 111',   '2026-12-09T10:01:00Z', '+14155550111'),
			('project-1', 'in',  '+14155550222', '+999', '222@s.whatsapp.net', 'direct', 'd3', 'dm from 222', '2026-12-09T10:02:00Z', '+14155550222'),
			('project-1', 'in',  '+14155550111', '1203@g.us', '1203@g.us',     'group',  'g1', 'in group',    '2026-12-09T10:03:00Z', '1203@g.us')`,
	)
	if err != nil {
		t.Fatal(err)
	}
	ids := func(f messageFilter) string {
		var out []string
		for _, m := range app.recentMessages(f) {
			out = append(out, m.MessageID)
		}
		return strings.Join(out, ",")
	}
	if got := ids(messageFilter{ChatType: "direct"}); got != "d3,d2,d1" {
		t.Fatalf("direct = %s", got)
	}
	if got := ids(messageFilter{Chat: "+14155550111"}); got != "d2,d1" {
		t.Fatalf("chat +14155550111 = %s (group message from the same person must not appear)", got)
	}
	if got := ids(messageFilter{Chat: "1203@g.us"}); got != "g1" {
		t.Fatalf("chat group = %s", got)
	}
	if got := ids(messageFilter{Chat: "nonsense"}); got != "" {
		t.Fatalf("bad chat = %s", got)
	}
}

func TestParseGroupJID(t *testing.T) {
	for in, want := range map[string]bool{
		"120363000000000001@g.us":          true,
		"whatsapp:120363000000000001@g.us": true,
		"group:120363000000000001@g.us":    true,
		"+33612345678":                     false,
		"33612345678@s.whatsapp.net":       false,
		"@g.us":                            false,
	} {
		if _, ok := parseGroupJID(in); ok != want {
			t.Errorf("parseGroupJID(%q) = %v, want %v", in, ok, want)
		}
	}
}

func TestSendToGroupNeedsConnection(t *testing.T) {
	app, ctx, _ := newTestApp(t)
	_, err := app.toolSendWhatsApp(ctx, map[string]any{"To": "120363000000000001@g.us", "Body": "hi"})
	if err == nil || err.Error() != "WhatsApp Web is not connected" {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := app.toolGroups(ctx, nil); err == nil {
		t.Fatal("listing groups while disconnected should fail")
	}
}

func TestEventsFromStaleClientAreIgnored(t *testing.T) {
	app, ctx, _ := newTestApp(t)
	own := types.NewJID("33600000001", types.DefaultUserServer)
	stale, _ := newTestClient(t, &own)
	current, _ := newTestClient(t, &own)
	app.client = current
	app.status = statusConnected

	app.handleWAEvent(stale, &events.Disconnected{})
	pn := types.NewJID("14155550123", types.DefaultUserServer)
	app.handleWAEvent(stale, inbound(pn, pn, types.EmptyJID, "x1", "late"))
	if app.status != statusConnected {
		t.Fatalf("stale client changed status to %q", app.status)
	}
	if n := countMessages(t, ctx); n != 0 {
		t.Fatalf("stale client stored %d messages", n)
	}
}

func TestReceiptsNeverMoveStatusBackwards(t *testing.T) {
	app, ctx, _ := newTestApp(t)
	if _, err := ctx.AppDB().Exec(
		`INSERT INTO messages (project_id, direction, message_id, status) VALUES ('project-1', 'out', 'o1', 'sent')`,
	); err != nil {
		t.Fatal(err)
	}
	status := func() string {
		var s string
		_ = ctx.AppDB().QueryRow(`SELECT status FROM messages WHERE message_id = 'o1'`).Scan(&s)
		return s
	}
	app.persistReceipt(&events.Receipt{MessageIDs: []types.MessageID{"o1"}, Type: types.ReceiptTypeRead})
	if s := status(); s != "read" {
		t.Fatalf("after read: %q", s)
	}
	app.persistReceipt(&events.Receipt{MessageIDs: []types.MessageID{"o1"}, Type: types.ReceiptTypeDelivered})
	if s := status(); s != "read" {
		t.Fatalf("late delivered receipt moved status to %q", s)
	}
}

func TestQRVersionAdvancesOnEveryCode(t *testing.T) {
	app, _, _ := newTestApp(t)
	client, _ := newTestClient(t, nil)
	app.client = client
	ch := make(chan whatsmeow.QRChannelItem, 3)
	ch <- whatsmeow.QRChannelItem{Event: "code", Code: "first"}
	ch <- whatsmeow.QRChannelItem{Event: "code", Code: "second"}
	close(ch)
	app.consumeQR(client, ch)
	acc := app.accountSnapshot()
	if acc.QRVersion != 2 || !acc.HasQR || acc.Status != statusPairing {
		t.Fatalf("after two codes: %+v", acc)
	}
	if app.qrCode != "second" {
		t.Fatalf("qr code = %q", app.qrCode)
	}

	ch2 := make(chan whatsmeow.QRChannelItem, 1)
	ch2 <- whatsmeow.QRChannelItem{Event: "timeout"}
	close(ch2)
	app.consumeQR(client, ch2)
	acc = app.accountSnapshot()
	if acc.HasQR || acc.Status != statusQRTimeout {
		t.Fatalf("after timeout: %+v", acc)
	}
}

func TestQRPNGIsNotCached(t *testing.T) {
	app, _, _ := newTestApp(t)
	app.qrCode = "2@abc,def,ghi"
	rec := httptest.NewRecorder()
	app.handleQRPNG(rec, httptest.NewRequest(http.MethodGet, "/qr.png", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("code=%d cache=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}
}

func TestLogoutWithoutClientDeletesStoredDevice(t *testing.T) {
	app, ctx, _ := newTestApp(t)
	own := types.NewJID("33600000001", types.DefaultUserServer)
	own.Device = 7
	client, container := newTestClient(t, &own)
	client.Store.Account = &waAdv.ADVSignedDeviceIdentity{Details: []byte{1}, AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64)}
	if err := client.Store.Save(context.Background()); err != nil {
		t.Fatal(err)
	}
	app.container = container // no running client: boot reconnect failed
	if _, err := ctx.AppDB().Exec(
		`INSERT INTO accounts (project_id, jid, phone, status) VALUES ('project-1', '33600000001@s.whatsapp.net', '+33600000001', 'connected'),
		                                                    ('other', 'x@s.whatsapp.net', '+1', 'connected')`,
	); err != nil {
		t.Fatal(err)
	}
	if err := app.logout(); err != nil {
		t.Fatal(err)
	}
	devices, err := container.GetAllDevices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 0 {
		t.Fatalf("%d devices left after logout", len(devices))
	}
	var other string
	_ = ctx.AppDB().QueryRow(`SELECT status FROM accounts WHERE project_id = 'other'`).Scan(&other)
	if other != "connected" {
		t.Fatalf("logout touched another project's account: %q", other)
	}
	if app.accountSnapshot().Status != statusLoggedOut {
		t.Fatalf("status = %q", app.accountSnapshot().Status)
	}
}

func TestMessagesHTTPListsOnlyThisProject(t *testing.T) {
	app, ctx, _ := newTestApp(t)
	_, err := ctx.AppDB().Exec(
		`INSERT INTO messages
			(project_id, direction, from_addr, to_addr, message_id, body_text, status, occurred_at)
		 VALUES
			('project-1', 'in', '+111', '+222', 'm1', 'first', 'received', '2026-06-08T10:00:00Z'),
			('other', 'in', '+333', '+444', 'm2', 'hidden', 'received', '2026-06-08T10:01:00Z'),
			('project-1', 'out', '+222', '+111', 'm3', 'second', 'sent', '2026-06-08T10:02:00Z')`,
	)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	app.handleMessages(rec, httptest.NewRequest(http.MethodGet, "/messages?limit=10", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "second") || !strings.Contains(body, "first") || strings.Contains(body, "hidden") {
		t.Fatalf("unexpected body: %s", body)
	}
	if strings.Index(body, "second") > strings.Index(body, "first") {
		t.Fatalf("messages not newest first: %s", body)
	}
}

// newSavedClient is a test client whose device row exists, so the contact
// store (keyed to the device) accepts writes.
func newSavedClient(t *testing.T, own types.JID) *whatsmeow.Client {
	t.Helper()
	client, _ := newTestClient(t, &own)
	client.Store.Account = &waAdv.ADVSignedDeviceIdentity{Details: []byte{1}, AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64)}
	if err := client.Store.Save(context.Background()); err != nil {
		t.Fatal(err)
	}
	return client
}

func webMsg(chat string, fromMe bool, id, text string, ts int64, participant string) *waHistorySync.HistorySyncMsg {
	key := &waCommon.MessageKey{RemoteJID: goproto.String(chat), FromMe: goproto.Bool(fromMe), ID: goproto.String(id)}
	if participant != "" {
		key.Participant = goproto.String(participant)
	}
	w := &waWeb.WebMessageInfo{
		Key:              key,
		Message:          &waProto.Message{Conversation: goproto.String(text)},
		MessageTimestamp: goproto.Uint64(uint64(ts)),
	}
	if fromMe {
		w.Status = waWeb.WebMessageInfo_READ.Enum()
	} else {
		w.PushName = goproto.String("Bob (profile)")
	}
	return &waHistorySync.HistorySyncMsg{Message: w}
}

func TestHistoryImportBuildsThreadsWithoutEvents(t *testing.T) {
	app, ctx, rec := newTestApp(t)
	own := types.NewJID("33600000001", types.DefaultUserServer)
	client := newSavedClient(t, own)
	app.client = client
	bob := types.NewJID("14155550123", types.DefaultUserServer)
	// sqlstore takes (first, full), whatever the interface names them.
	if err := client.Store.Contacts.PutContactName(context.Background(), bob, "Bob", "Bob Martin"); err != nil {
		t.Fatal(err)
	}

	data := &waHistorySync.HistorySync{
		SyncType: waHistorySync.HistorySync_INITIAL_BOOTSTRAP.Enum(),
		Conversations: []*waHistorySync.Conversation{
			{
				ID: goproto.String(bob.String()),
				Messages: []*waHistorySync.HistorySyncMsg{
					webMsg(bob.String(), false, "h1", "are we still on?", 1765270000, ""),
					webMsg(bob.String(), true, "h2", "yes, 10am", 1765270100, ""),
				},
			},
			{
				ID:   goproto.String("120363000000000009@g.us"),
				Name: goproto.String("Family"),
				Messages: []*waHistorySync.HistorySyncMsg{
					webMsg("120363000000000009@g.us", false, "h3", "dinner sunday", 1765280000, "447700900123@s.whatsapp.net"),
				},
			},
			{
				ID:       goproto.String("status@broadcast"),
				Messages: []*waHistorySync.HistorySyncMsg{webMsg("status@broadcast", false, "s1", "story", 1765280001, "447700900123@s.whatsapp.net")},
			},
		},
	}
	app.handleWAEvent(client, &events.HistorySync{Data: data})
	app.handleWAEvent(client, &events.HistorySync{Data: data}) // the phone can resend a chunk

	if n := countMessages(t, ctx); n != 3 {
		t.Fatalf("stored %d messages, want 3 (status skipped, resend ignored)", n)
	}
	if n := len(rec.Events()); n != 0 {
		t.Fatalf("history import emitted %d events; old chats must not trigger agents", n)
	}

	chats := app.listChats(chatFilter{})
	if len(chats) != 2 {
		t.Fatalf("chats = %+v", chats)
	}
	if c := chats[0]; c.ThreadID != "120363000000000009@g.us" || c.Name != "Family" || c.ChatType != "group" || c.LastBody != "dinner sunday" {
		t.Fatalf("newest chat = %+v", c)
	}
	if c := chats[1]; c.ThreadID != "+14155550123" || c.Name != "Bob Martin" || c.LastBody != "yes, 10am" || c.LastDirection != "out" || c.Messages != 2 {
		t.Fatalf("direct chat = %+v (address-book name should beat the profile name)", c)
	}
	thread := app.recentMessages(messageFilter{Chat: chats[1].ThreadID})
	if len(thread) != 2 || thread[0].MessageID != "h2" || thread[0].Status != "read" || thread[1].From != "+14155550123" {
		t.Fatalf("thread = %+v", thread)
	}
	if got := app.listChats(chatFilter{Query: "bob"}); len(got) != 1 || got[0].ThreadID != "+14155550123" {
		t.Fatalf("search bob = %+v", got)
	}
	if got := app.listChats(chatFilter{ChatType: "group"}); len(got) != 1 {
		t.Fatalf("group filter = %+v", got)
	}
}

func TestSamePersonByLIDAndPhoneIsOneThread(t *testing.T) {
	app, _, _ := newTestApp(t)
	own := types.NewJID("33600000001", types.DefaultUserServer)
	client := newSavedClient(t, own)
	app.client = client
	lid := types.NewJID("987654321", types.HiddenUserServer)
	pn := types.NewJID("447700900123", types.DefaultUserServer)

	in := inbound(lid, lid, pn, "l1", "hi from lid")
	in.Info.PushName = "Alice"
	app.handleWAEvent(client, in)
	out := inbound(pn, own, types.EmptyJID, "p1", "hi back")
	out.Info.IsFromMe = true
	app.handleWAEvent(client, out)

	chats := app.listChats(chatFilter{})
	if len(chats) != 1 || chats[0].ThreadID != "+447700900123" || chats[0].Messages != 2 || chats[0].Name != "Alice" {
		t.Fatalf("chats = %+v", chats)
	}
}

func TestContactSyncRenamesThread(t *testing.T) {
	app, _, _ := newTestApp(t)
	own := types.NewJID("33600000001", types.DefaultUserServer)
	client := newSavedClient(t, own)
	app.client = client
	pn := types.NewJID("447700900123", types.DefaultUserServer)
	in := inbound(pn, pn, types.EmptyJID, "c1", "hello")
	in.Info.PushName = "al"
	app.handleWAEvent(client, in)

	app.handleWAEvent(client, &events.Contact{JID: pn, Action: &waSyncAction.ContactAction{FullName: goproto.String("Alice Smith")}})
	app.handleWAEvent(client, &events.PushName{JID: pn, NewPushName: "al2"}) // weaker: must not win
	if c := app.listChats(chatFilter{}); len(c) != 1 || c[0].Name != "Alice Smith" {
		t.Fatalf("chats = %+v", c)
	}
}

func TestThreadIDFor(t *testing.T) {
	for in, want := range map[string]string{
		"+33 6 12 34 56 78":          "+33612345678",
		"whatsapp:+33612345678":      "+33612345678",
		"120363000000000001@g.us":    "120363000000000001@g.us",
		"987654321@lid":              "987654321@lid",
		"33612345678@s.whatsapp.net": "+33612345678",
		"nonsense":                   "",
	} {
		if got := threadIDFor(in); got != want {
			t.Errorf("threadIDFor(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNamesAndMentionsResolvedFromContacts(t *testing.T) {
	app, ctx, rec := newTestApp(t)
	own := types.NewJID("34648257793", types.DefaultUserServer)
	client := newSavedClient(t, own)
	client.Store.LID = types.NewJID("49160464122020", types.HiddenUserServer)
	client.Store.PushName = "Marco"
	app.client = client
	bg := context.Background()
	lorenzo := types.NewJID("33615100517", types.DefaultUserServer)
	if _, _, err := client.Store.Contacts.PutPushName(bg, lorenzo, "Lorenzo"); err != nil {
		t.Fatal(err)
	}
	thibautLID := types.NewJID("11122233344455", types.HiddenUserServer)
	thibautPN := types.NewJID("33700000002", types.DefaultUserServer)
	if err := client.Store.LIDs.PutLIDMapping(bg, thibautLID, thibautPN); err != nil {
		t.Fatal(err)
	}
	strangerLID := types.NewJID("99988877766655", types.HiddenUserServer)
	strangerPN := types.NewJID("447700900999", types.DefaultUserServer)
	if err := client.Store.LIDs.PutLIDMapping(bg, strangerLID, strangerPN); err != nil {
		t.Fatal(err)
	}
	if err := client.Store.Contacts.PutContactName(bg, thibautPN, "Thibaut", "Thibaut Leroy"); err != nil {
		t.Fatal(err)
	}

	group := types.NewJID("120363425085980570", types.GroupServer)
	app.setGroupName(group, "Agents IA")
	// History-style rows: no sender name stored.
	now := time.Now().UTC()
	_, err := ctx.AppDB().Exec(
		`INSERT INTO messages (project_id, direction, from_addr, to_addr, chat_jid, chat_type, thread_id, message_id, body_text, mentions_me, occurred_at) VALUES
		 ('project-1', 'in', '+33615100517', ?, ?, 'group', ?, 'old', '@49160464122020 old ping', 1, ?),
		 ('project-1', 'in', '+33615100517', ?, ?, 'group', ?, 'new', '@49160464122020 @11122233344455 @99988877766655 @123456789012 mail a@123456789 ok', 1, ?)`,
		group.String(), group.String(), group.String(), now.Add(-30*24*time.Hour).Format(time.RFC3339),
		group.String(), group.String(), group.String(), now.Add(-time.Hour).Format(time.RFC3339),
	)
	if err != nil {
		t.Fatal(err)
	}
	msgs := app.recentMessages(messageFilter{Chat: group.String()})
	if len(msgs) != 2 {
		t.Fatalf("got %d", len(msgs))
	}
	if msgs[0].SenderName != "Lorenzo" {
		t.Fatalf("sender name = %q, want Lorenzo from the contact store", msgs[0].SenderName)
	}
	want := "@Marco @Thibaut Leroy @+447700900999 @123456789012 mail a@123456789 ok"
	if msgs[0].BodyText != want {
		t.Fatalf("body = %q\nwant  %q", msgs[0].BodyText, want)
	}
	chats := app.listChats(chatFilter{})
	if len(chats) != 1 || chats[0].Mentions != 1 || chats[0].LastSender != "Lorenzo" || !strings.HasPrefix(chats[0].LastBody, "@Marco ") {
		t.Fatalf("chat = %+v (mentions should count only the last 7 days)", chats)
	}

	// Live group message: event carries resolved names too.
	evt := groupMessage(group, lorenzo, types.EmptyJID, "live1", "@49160464122020 check this", "49160464122020@lid")
	evt.Info.PushName = ""
	app.handleWAEvent(client, evt)
	evts := rec.EventsByTopic("group_message.received")
	if len(evts) != 1 {
		t.Fatalf("events = %d", len(evts))
	}
	data, _ := json.Marshal(evts[0].Data)
	var got map[string]any
	_ = json.Unmarshal(data, &got)
	if got["body_text"] != "@Marco check this" || got["sender_name"] != "Lorenzo" || got["mentions_me"] != true {
		t.Fatalf("event = %v", got)
	}
}

func TestSendRouteValidates(t *testing.T) {
	app, _, _ := newTestApp(t)
	for _, tc := range []struct {
		method, body, want string
		code               int
	}{
		{http.MethodGet, ``, "method not allowed", http.StatusMethodNotAllowed},
		{http.MethodPost, `not json`, "invalid JSON body", http.StatusBadRequest},
		{http.MethodPost, `{"to":"+33612345678","body":"  "}`, "message is empty", http.StatusBadRequest},
		{http.MethodPost, `{"to":"+33612345678","body":"hi"}`, "not connected", http.StatusBadRequest},
		{http.MethodPost, `{"to":"123456789012345@lid","body":"hi"}`, "not connected", http.StatusBadRequest},
	} {
		rec := httptest.NewRecorder()
		app.handleSend(rec, httptest.NewRequest(tc.method, "/send", strings.NewReader(tc.body)))
		if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("%s %q: %d %s, want %d %q", tc.method, tc.body, rec.Code, rec.Body.String(), tc.code, tc.want)
		}
	}
}

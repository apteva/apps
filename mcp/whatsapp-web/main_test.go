package main

import (
	"context"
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
	if m.Version != "0.2.0" {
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

	msgs := app.recentMessages(10)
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

func TestInboundSkipsGroupsStatusAndDuplicates(t *testing.T) {
	app, ctx, rec := newTestApp(t)
	own := types.NewJID("33600000001", types.DefaultUserServer)
	client, _ := newTestClient(t, &own)
	app.client = client
	pn := types.NewJID("14155550123", types.DefaultUserServer)

	group := inbound(types.NewJID("120363000000000000", types.GroupServer), pn, types.EmptyJID, "g1", "group chat")
	group.Info.IsGroup = true
	app.handleWAEvent(client, group)
	app.handleWAEvent(client, inbound(types.StatusBroadcastJID, pn, types.EmptyJID, "s1", "status update"))
	if n := countMessages(t, ctx); n != 0 {
		t.Fatalf("stored %d group/status messages", n)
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

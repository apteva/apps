// WhatsApp Web app — linked-device WhatsApp provider.
//
// This app intentionally keeps WhatsApp Web session/runtime concerns out of
// Messaging. It owns QR pairing, the websocket, and WhatsMeow persistence, then
// exposes provider-shaped tools that Messaging can call later.
//
// One sidecar holds exactly one linked device, so the app is project-scoped:
// every row it writes belongs to the install's project.
//
// One-to-one chats and groups are stored. Status updates (stories), broadcast
// lists and channels are not: they are not conversations an agent answers.
package main

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/skip2/go-qrcode"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	goproto "google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"
)

//go:embed apteva.yaml
var manifestYAML []byte

const (
	sendTimeout  = 30 * time.Second
	checkTimeout = 15 * time.Second
)

// Runtime states reported in account.status.
const (
	statusDisconnected = "disconnected"
	statusConnecting   = "connecting"
	statusPairing      = "pairing"
	statusConnected    = "connected"
	statusLoggedOut    = "logged_out"
	statusQRTimeout    = "qr_timeout"
	statusError        = "error"
)

type App struct {
	// connectMu serialises connect/disconnect/logout so two clicks can never
	// leave two live clients behind.
	connectMu sync.Mutex

	mu         sync.Mutex
	ctx        *sdk.AppCtx
	container  *sqlstore.Container
	client     *whatsmeow.Client
	connCancel context.CancelFunc
	qrCode     string
	qrVersion  int
	qrEvent    string
	status     string
	lastErr    string

	groupMu    sync.Mutex
	groupNames map[string]string // group JID -> subject
}

func main() { sdk.Run(&App{}) }

func (a *App) Manifest() sdk.Manifest {
	m, err := sdk.ParseManifest(manifestYAML)
	if err != nil {
		panic("invalid embedded manifest: " + err.Error())
	}
	return *m
}

func (a *App) OnMount(ctx *sdk.AppCtx) error {
	if ctx.AppDB() == nil {
		return errors.New("whatsapp-web requires a db block")
	}
	dataDir := ctx.DataDir()
	if dataDir == "" {
		return errors.New("whatsapp-web needs a writable data dir (APTEVA_DATA_DIR or DB_PATH)")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	dsn := "file:" + filepath.Join(dataDir, "whatsmeow-session.db") + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
	container, err := sqlstore.New(context.Background(), "sqlite", dsn, waLog.Noop)
	if err != nil {
		return fmt.Errorf("open whatsmeow store: %w", err)
	}
	a.mu.Lock()
	a.ctx = ctx
	a.container = container
	a.status = statusDisconnected
	a.mu.Unlock()
	ctx.Logger().Info("whatsapp-web mounted")
	go a.autoConnectExisting()
	return nil
}

func (a *App) OnUnmount(*sdk.AppCtx) error {
	a.connectMu.Lock()
	defer a.connectMu.Unlock()
	a.teardownClient()
	a.mu.Lock()
	container := a.container
	a.mu.Unlock()
	if container != nil {
		_ = container.Close()
	}
	return nil
}

func (a *App) Channels() []sdk.ChannelFactory    { return nil }
func (a *App) Workers() []sdk.Worker             { return nil }
func (a *App) EventHandlers() []sdk.EventHandler { return nil }

func (a *App) HTTPRoutes() []sdk.Route {
	return []sdk.Route{
		{Pattern: "/status", Handler: a.handleStatus},
		{Pattern: "/connect", Handler: a.handleConnect},
		{Pattern: "/disconnect", Handler: a.handleDisconnect},
		{Pattern: "/logout", Handler: a.handleLogout},
		{Pattern: "/qr.png", Handler: a.handleQRPNG},
		{Pattern: "/messages", Handler: a.handleMessages},
		{Pattern: "/senders", Handler: a.handleSenders},
		{Pattern: "/groups", Handler: a.handleGroups},
	}
}

func (a *App) MCPTools() []sdk.Tool {
	return []sdk.Tool{
		{
			Name:        "whatsapp_web_connect",
			Description: "Start WhatsApp Web linked-device pairing, or reconnect an existing pairing. If no session exists, scan the QR from the WhatsApp Web panel. Args: force? (bool, rebuild the client).",
			InputSchema: schemaObject(map[string]any{"force": map[string]any{"type": "boolean"}}, nil),
			Handler:     a.toolConnect,
		},
		{
			Name:        "whatsapp_web_status",
			Description: "Read current WhatsApp Web connection state, QR state, linked account, and last error.",
			InputSchema: schemaObject(map[string]any{}, nil),
			Handler:     a.toolStatus,
		},
		{
			Name:        "whatsapp_web_disconnect",
			Description: "Disconnect the WhatsApp Web websocket (or cancel pairing) without deleting the pairing/session.",
			InputSchema: schemaObject(map[string]any{}, nil),
			Handler:     a.toolDisconnect,
		},
		{
			Name:        "whatsapp_web_logout",
			Description: "Log out/unpair WhatsApp Web and remove the local linked-device session.",
			InputSchema: schemaObject(map[string]any{}, nil),
			Handler:     a.toolLogout,
		},
		{
			Name:        "whatsapp_web_messages",
			Description: "List recent WhatsApp messages (one-to-one and group). Args: limit? (default 50, max 200), chat_type? (direct|group), chat? (a group JID like 1203...@g.us or a phone number, to read one conversation).",
			InputSchema: schemaObject(map[string]any{
				"limit":     map[string]any{"type": "integer"},
				"chat_type": map[string]any{"type": "string", "enum": []string{"direct", "group"}},
				"chat":      map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolMessages,
		},
		{
			Name:        "whatsapp_web_groups",
			Description: "List the WhatsApp groups the linked account is in: jid (use it as To in send_whatsapp), name, participant count, whether only admins can post, and whether the linked account is an admin.",
			InputSchema: schemaObject(map[string]any{}, nil),
			Handler:     a.toolGroups,
		},
		{
			Name:        "list_whatsapp_senders",
			Description: "Provider-compatible sender list for Messaging. Returns the linked WhatsApp account when paired.",
			InputSchema: schemaObject(map[string]any{"PageSize": map[string]any{"type": "integer"}}, nil),
			Handler:     a.toolListWhatsAppSenders,
		},
		{
			Name:        "send_whatsapp",
			Description: "Provider-compatible WhatsApp text send. Args: To (required: a phone number in international format e.g. +33612345678, or a group JID from whatsapp_web_groups e.g. 120363...@g.us), Body (required), From? (must match the linked account if given). Fails if the number is not on WhatsApp or the account cannot post in the group.",
			InputSchema: schemaObject(map[string]any{
				"To":   map[string]any{"type": "string"},
				"Body": map[string]any{"type": "string"},
				"From": map[string]any{"type": "string"},
			}, []string{"To", "Body"}),
			Handler: a.toolSendWhatsApp,
		},
	}
}

// ─── Connection lifecycle ──────────────────────────────────────────────

func (a *App) autoConnectExisting() {
	a.mu.Lock()
	container := a.container
	a.mu.Unlock()
	if container == nil {
		return
	}
	device, err := container.GetFirstDevice(context.Background())
	if err != nil || device == nil || device.ID == nil {
		return
	}
	if err := a.startConnect(false); err != nil {
		a.setRuntimeStatus(statusError, err.Error())
	}
}

// startConnect builds a client and connects it in the background. The
// connection lives on its own context, never the caller's: an HTTP request
// context ends when the response is written, which used to kill the socket
// and the QR feed the moment the panel's Connect call returned.
func (a *App) startConnect(force bool) error {
	a.connectMu.Lock()
	defer a.connectMu.Unlock()

	a.mu.Lock()
	container := a.container
	existing := a.client
	status := a.status
	a.mu.Unlock()
	if container == nil {
		return errors.New("whatsmeow store not ready")
	}
	if existing != nil && !force {
		if existing.IsConnected() || status == statusConnecting || status == statusPairing {
			return nil
		}
	}
	a.teardownClient()

	device, err := container.GetFirstDevice(context.Background())
	if err != nil {
		return fmt.Errorf("get device: %w", err)
	}
	if device == nil {
		device = container.NewDevice()
	}
	client := whatsmeow.NewClient(device, waLog.Noop)
	client.EnableAutoReconnect = true
	client.AddEventHandler(func(evt any) { a.handleWAEvent(client, evt) })

	connCtx, cancel := context.WithCancel(context.Background())
	var qrChan <-chan whatsmeow.QRChannelItem
	if client.Store.ID == nil {
		qrChan, err = client.GetQRChannel(connCtx)
		if err != nil {
			cancel()
			a.setRuntimeStatus(statusError, err.Error())
			return fmt.Errorf("get qr channel: %w", err)
		}
	}

	a.mu.Lock()
	a.client = client
	a.connCancel = cancel
	a.status = statusConnecting
	a.lastErr = ""
	a.qrCode = ""
	a.qrEvent = ""
	a.mu.Unlock()

	if qrChan != nil {
		go a.consumeQR(client, qrChan)
	}
	go func() {
		if err := client.ConnectContext(connCtx); err != nil && connCtx.Err() == nil {
			a.setClientStatus(client, statusError, err.Error())
		}
	}()
	return nil
}

// teardownClient disconnects and forgets the current client. Its event
// handlers are removed first so late events cannot overwrite the state of a
// newer client. Callers must hold connectMu.
func (a *App) teardownClient() {
	a.mu.Lock()
	client := a.client
	cancel := a.connCancel
	a.client = nil
	a.connCancel = nil
	a.qrCode = ""
	a.qrEvent = ""
	a.mu.Unlock()
	if client != nil {
		client.RemoveEventHandlers()
		client.Disconnect()
	}
	if cancel != nil {
		cancel()
	}
}

func (a *App) consumeQR(client *whatsmeow.Client, qrChan <-chan whatsmeow.QRChannelItem) {
	for item := range qrChan {
		a.mu.Lock()
		if a.client != client {
			a.mu.Unlock()
			continue
		}
		a.qrEvent = item.Event
		switch {
		case item.Event == "code":
			a.qrCode = item.Code
			a.qrVersion++
			a.status = statusPairing
			a.lastErr = ""
		case item.Event == "success":
			a.qrCode = ""
			a.status = statusConnecting
			a.lastErr = ""
		case item.Event == "timeout":
			a.qrCode = ""
			a.status = statusQRTimeout
			a.lastErr = "QR code expired before it was scanned. Connect again for a new code."
		default:
			a.qrCode = ""
			a.status = statusError
			if item.Error != nil {
				a.lastErr = item.Error.Error()
			} else {
				a.lastErr = "pairing failed: " + item.Event
			}
		}
		a.mu.Unlock()
	}
}

func (a *App) isCurrent(client *whatsmeow.Client) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.client == client
}

func (a *App) handleWAEvent(client *whatsmeow.Client, evt any) {
	if !a.isCurrent(client) {
		return
	}
	switch v := evt.(type) {
	case *events.Connected:
		was := a.setClientStatus(client, statusConnected, "")
		a.upsertAccount(client, was != statusConnected)
	case *events.Disconnected:
		was := a.setClientStatus(client, statusDisconnected, "")
		if was == statusConnected {
			a.markAccountDisconnected(client, "", "disconnected")
		}
	case *events.LoggedOut:
		// whatsmeow deletes the device store itself on a remote logout, so the
		// next connect starts a fresh pairing.
		reason := v.PermanentDisconnectDescription()
		a.setClientStatus(client, statusLoggedOut, reason)
		a.markAccountDisconnected(client, reason, statusLoggedOut)
		a.mu.Lock()
		if a.client == client {
			a.client = nil
			if a.connCancel != nil {
				a.connCancel()
				a.connCancel = nil
			}
		}
		a.mu.Unlock()
	case *events.Message:
		a.persistWAEvent(client, v)
	case *events.Receipt:
		a.persistReceipt(v)
	case *events.GroupInfo:
		if v.Name != nil {
			a.setGroupName(v.JID, v.Name.Name)
		}
	}
}

// setClientStatus updates the runtime status only if client is still the
// current one, and returns the previous status.
func (a *App) setClientStatus(client *whatsmeow.Client, status, lastErr string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	was := a.status
	if a.client != client {
		return was
	}
	a.status = status
	a.lastErr = lastErr
	if status == statusConnected {
		a.qrCode = ""
		a.qrEvent = ""
	}
	return was
}

func (a *App) setRuntimeStatus(status, lastErr string) {
	a.mu.Lock()
	a.status = status
	a.lastErr = lastErr
	a.mu.Unlock()
}

// projectID is the install's project. One sidecar holds one linked device,
// so every stored row and emitted event belongs to it.
func (a *App) projectID() string {
	if a.ctx != nil {
		if p := a.ctx.CurrentProject(); p != "" {
			return p
		}
	}
	return "default"
}

func (a *App) accountSnapshot() accountInfo {
	a.mu.Lock()
	client := a.client
	out := accountInfo{
		Status:    a.status,
		LastError: a.lastErr,
		QREvent:   a.qrEvent,
		HasQR:     a.qrCode != "",
		QRVersion: a.qrVersion,
	}
	a.mu.Unlock()
	if out.Status == "" {
		out.Status = statusDisconnected
	}
	if client != nil {
		out.Connected = client.IsConnected()
		out.LoggedIn = client.IsLoggedIn()
		if client.Store != nil && client.Store.ID != nil {
			out.JID = client.Store.ID.ToNonAD().String()
			out.Phone = phoneFromJID(*client.Store.ID)
			out.PushName = client.Store.PushName
			out.BusinessName = client.Store.BusinessName
			out.Platform = client.Store.Platform
		}
	}
	return out
}

func (a *App) db() *sql.DB {
	if a.ctx == nil {
		return nil
	}
	return a.ctx.AppDB()
}

func (a *App) upsertAccount(client *whatsmeow.Client, emit bool) {
	db := a.db()
	if db == nil || client == nil || client.Store == nil || client.Store.ID == nil {
		return
	}
	jid := client.Store.ID.ToNonAD().String()
	phone := phoneFromJID(*client.Store.ID)
	pid := a.projectID()
	_, _ = db.Exec(
		`INSERT INTO accounts
			(project_id, jid, phone, push_name, business_name, platform, status, last_error, connected_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, 'connected', '', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
		 ON CONFLICT(project_id, jid) DO UPDATE SET
		   phone = excluded.phone,
		   push_name = excluded.push_name,
		   business_name = excluded.business_name,
		   platform = excluded.platform,
		   status = 'connected',
		   last_error = '',
		   connected_at = CURRENT_TIMESTAMP,
		   updated_at = CURRENT_TIMESTAMP`,
		pid, jid, phone, client.Store.PushName, client.Store.BusinessName, client.Store.Platform,
	)
	if emit {
		a.ctx.EmitWithProject("account.connected", pid, map[string]any{"phone": phone, "jid": jid})
	}
}

func (a *App) markAccountDisconnected(client *whatsmeow.Client, reason, status string) {
	db := a.db()
	if db == nil {
		return
	}
	jid := accountJID(client)
	if jid.IsEmpty() {
		return
	}
	pid := a.projectID()
	_, _ = db.Exec(
		`UPDATE accounts
		    SET status = ?, last_error = ?, disconnected_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
		  WHERE project_id = ? AND jid = ?`,
		status, reason, pid, jid.ToNonAD().String(),
	)
	a.ctx.EmitWithProject("account.disconnected", pid, map[string]any{"phone": phoneFromJID(jid), "jid": jid.ToNonAD().String()})
}

// ─── Messages ──────────────────────────────────────────────────────────

// chatKind classifies a chat: "direct" for one-to-one chats, "group" for
// groups, "" for everything that is not stored (status updates on
// status@broadcast, broadcast lists, channels/newsletters).
func chatKind(jid types.JID) string {
	switch jid.Server {
	case types.DefaultUserServer, types.HiddenUserServer:
		return "direct"
	case types.GroupServer:
		return "group"
	}
	return ""
}

func (a *App) cachedGroupName(jid types.JID) (string, bool) {
	a.groupMu.Lock()
	defer a.groupMu.Unlock()
	name, ok := a.groupNames[jid.String()]
	return name, ok
}

func (a *App) setGroupName(jid types.JID, name string) {
	a.groupMu.Lock()
	defer a.groupMu.Unlock()
	if a.groupNames == nil {
		a.groupNames = map[string]string{}
	}
	a.groupNames[jid.String()] = name
}

// groupName returns a group's subject, asking WhatsApp once per group and
// caching the answer. Name changes arrive as GroupInfo events.
func (a *App) groupName(client *whatsmeow.Client, jid types.JID) string {
	if name, ok := a.cachedGroupName(jid); ok {
		return name
	}
	if client == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	info, err := client.GetGroupInfo(ctx, jid)
	if err != nil || info == nil {
		return ""
	}
	a.setGroupName(jid, info.Name)
	return info.Name
}

// mentionsAccount reports whether a message @mentions the linked account,
// whether WhatsApp addressed it by phone number or by LID.
func mentionsAccount(client *whatsmeow.Client, msg *waProto.Message) bool {
	if client == nil || client.Store == nil || client.Store.ID == nil || msg == nil {
		return false
	}
	own := map[string]bool{client.Store.ID.ToNonAD().String(): true}
	if !client.Store.LID.IsEmpty() {
		own[client.Store.LID.ToNonAD().String()] = true
	}
	var ci *waProto.ContextInfo
	switch {
	case msg.GetExtendedTextMessage() != nil:
		ci = msg.GetExtendedTextMessage().GetContextInfo()
	case msg.GetImageMessage() != nil:
		ci = msg.GetImageMessage().GetContextInfo()
	case msg.GetVideoMessage() != nil:
		ci = msg.GetVideoMessage().GetContextInfo()
	case msg.GetDocumentMessage() != nil:
		ci = msg.GetDocumentMessage().GetContextInfo()
	}
	for _, m := range ci.GetMentionedJID() {
		if jid, err := types.ParseJID(m); err == nil && own[jid.ToNonAD().String()] {
			return true
		}
	}
	return false
}

// resolvePhone turns a JID into an E.164 phone. Newer WhatsApp traffic
// addresses users by LID (@lid); the phone then comes from the alternate
// address on the message, or from the LID→phone map whatsmeow keeps.
func resolvePhone(client *whatsmeow.Client, jid, alt types.JID) string {
	if p := phoneFromJID(jid); p != "" {
		return p
	}
	if p := phoneFromJID(alt); p != "" {
		return p
	}
	if jid.Server == types.HiddenUserServer && client != nil && client.Store != nil && client.Store.LIDs != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if pn, err := client.Store.LIDs.GetPNForLID(ctx, jid.ToNonAD()); err == nil {
			if p := phoneFromJID(pn); p != "" {
				return p
			}
		}
	}
	if jid.IsEmpty() {
		return ""
	}
	return jid.ToNonAD().String()
}

func (a *App) persistWAEvent(client *whatsmeow.Client, evt *events.Message) {
	db := a.db()
	if db == nil || evt == nil || evt.Message == nil {
		return
	}
	kind := chatKind(evt.Info.Chat)
	if kind == "" {
		return
	}
	body, ok := messageText(evt.Message)
	if !ok {
		return // reactions, edits, deletes, poll votes, key shares, …
	}
	pid := a.projectID()
	self := phoneFromJID(accountJID(client))
	direction, status := "in", "received"
	from := resolvePhone(client, evt.Info.Sender, evt.Info.SenderAlt)
	to := self
	chatName := ""
	senderName := evt.Info.PushName
	if kind == "group" {
		to = evt.Info.Chat.String()
		chatName = a.groupName(client, evt.Info.Chat)
	}
	if evt.Info.IsFromMe {
		// Sent from the phone (or another linked device).
		direction, status = "out", "sent"
		from = self
		senderName = ""
		if kind == "direct" {
			to = resolvePhone(client, evt.Info.Chat, evt.Info.RecipientAlt)
		}
	}
	mentionsMe := kind == "group" && !evt.Info.IsFromMe && mentionsAccount(client, evt.Message)
	raw, _ := json.Marshal(evt.RawMessage)
	occurred := evt.Info.Timestamp
	if occurred.IsZero() {
		occurred = time.Now()
	}
	res, err := db.Exec(
		`INSERT OR IGNORE INTO messages
			(project_id, direction, from_addr, to_addr, chat_jid, sender_jid, message_id, body_text, status, raw_json, occurred_at,
			 chat_type, chat_name, sender_name, mentions_me)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		pid, direction, from, to, evt.Info.Chat.String(), evt.Info.Sender.String(), string(evt.Info.ID), body, status, string(raw), occurred.UTC().Format(time.RFC3339),
		kind, chatName, senderName, boolInt(mentionsMe),
	)
	if err != nil {
		return
	}
	// A redelivered message hits the unique index and inserts nothing: do
	// not announce it twice.
	if n, _ := res.RowsAffected(); n == 0 {
		return
	}
	if direction != "in" {
		return
	}
	if kind == "group" {
		// Its own topic, so listeners for direct messages never mistake group
		// chatter for someone writing to the account.
		a.ctx.EmitWithProject("group_message.received", pid, map[string]any{
			"group_jid": evt.Info.Chat.String(), "group_name": chatName,
			"from": from, "sender_name": senderName,
			"body_text": body, "message_id": string(evt.Info.ID), "mentions_me": mentionsMe,
		})
		return
	}
	a.ctx.EmitWithProject("message.received", pid, map[string]any{
		"from": from, "to": to, "body_text": body, "message_id": string(evt.Info.ID),
	})
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// statusRankSQL ranks message statuses so a late receipt never moves a
// message backwards (read → delivered).
const statusRankSQL = `CASE status WHEN 'played' THEN 4 WHEN 'read' THEN 3 WHEN 'delivered' THEN 2 WHEN 'sent' THEN 1 ELSE 0 END`

func statusRank(s string) int {
	switch s {
	case "played":
		return 4
	case "read":
		return 3
	case "delivered":
		return 2
	case "sent":
		return 1
	}
	return 0
}

func (a *App) persistReceipt(evt *events.Receipt) {
	db := a.db()
	if db == nil || evt == nil {
		return
	}
	status := receiptStatus(evt.Type)
	if status == "" {
		return
	}
	pid := a.projectID()
	for _, id := range evt.MessageIDs {
		_, _ = db.Exec(
			`UPDATE messages SET status = ?
			  WHERE project_id = ? AND message_id = ? AND `+statusRankSQL+` < ?`,
			status, pid, string(id), statusRank(status),
		)
	}
}

func (a *App) sendText(ctx *sdk.AppCtx, args map[string]any) (map[string]any, error) {
	toRaw := firstNonEmpty(strArg(args, "To"), strArg(args, "to"))
	body := firstNonEmpty(strArg(args, "Body"), strArg(args, "body"), strArg(args, "body_text"))
	fromRaw := firstNonEmpty(strArg(args, "From"), strArg(args, "from"))
	if toRaw == "" {
		return nil, errors.New("To required")
	}
	if body == "" {
		return nil, errors.New("Body required")
	}
	groupJID, isGroup := parseGroupJID(toRaw)
	toPhone := ""
	if !isGroup {
		toPhone = normalizePhone(toRaw)
		if toPhone == "" {
			return nil, fmt.Errorf("invalid WhatsApp number %q: use international format, e.g. +33612345678, or a group JID from whatsapp_web_groups", toRaw)
		}
	}

	acc := a.accountSnapshot()
	if !acc.Connected || !acc.LoggedIn {
		return nil, errors.New("WhatsApp Web is not connected")
	}
	if fromRaw != "" {
		from := normalizePhone(fromRaw)
		if from != "" && acc.Phone != "" && from != acc.Phone {
			return nil, fmt.Errorf("From %s does not match linked WhatsApp account %s", from, acc.Phone)
		}
	}
	a.mu.Lock()
	client := a.client
	a.mu.Unlock()
	if client == nil {
		return nil, errors.New("WhatsApp Web client not ready")
	}

	var jid types.JID
	chatType, chatName, toAddr := "direct", "", toPhone
	if isGroup {
		info, err := a.checkGroupPostable(client, groupJID)
		if err != nil {
			return nil, err
		}
		jid, chatType, chatName, toAddr = groupJID, "group", info.Name, groupJID.String()
	} else {
		checkCtx, cancelCheck := context.WithTimeout(context.Background(), checkTimeout)
		found, err := client.IsOnWhatsApp(checkCtx, []string{toPhone})
		cancelCheck()
		if err != nil {
			return nil, fmt.Errorf("check %s on WhatsApp: %w", toPhone, err)
		}
		if len(found) == 0 || !found[0].IsIn {
			return nil, fmt.Errorf("%s is not on WhatsApp", toPhone)
		}
		jid = found[0].JID
		if jid.IsEmpty() {
			jid = types.NewJID(strings.TrimPrefix(toPhone, "+"), types.DefaultUserServer)
		}
	}

	sendCtx, cancelSend := context.WithTimeout(context.Background(), sendTimeout)
	resp, err := client.SendMessage(sendCtx, jid, &waProto.Message{Conversation: goproto.String(body)})
	cancelSend()
	if err != nil {
		return nil, err
	}
	pid := a.projectID()
	sentAt := resp.Timestamp
	if sentAt.IsZero() {
		sentAt = time.Now()
	}
	if db := a.db(); db != nil {
		_, _ = db.Exec(
			`INSERT OR IGNORE INTO messages
				(project_id, direction, from_addr, to_addr, chat_jid, sender_jid, message_id, body_text, status, raw_json, occurred_at, chat_type, chat_name)
			 VALUES (?, 'out', ?, ?, ?, ?, ?, ?, 'sent', '{}', ?, ?, ?)`,
			pid, acc.Phone, toAddr, jid.String(), acc.JID, string(resp.ID), body, sentAt.UTC().Format(time.RFC3339), chatType, chatName,
		)
	}
	if a.ctx != nil {
		payload := map[string]any{
			"from": acc.Phone, "to": toAddr, "body_text": body, "message_id": string(resp.ID), "chat_type": chatType,
		}
		if chatType == "group" {
			payload["group_name"] = chatName
		}
		a.ctx.EmitWithProject("message.sent", pid, payload)
	}
	out := map[string]any{
		"sid":         string(resp.ID),
		"id":          string(resp.ID),
		"from":        acc.Phone,
		"to":          toAddr,
		"chat_type":   chatType,
		"status":      "sent",
		"timestamp":   sentAt.UTC().Format(time.RFC3339),
		"provider":    "whatsapp-web",
		"session_jid": acc.JID,
	}
	if chatType == "group" {
		out["group_name"] = chatName
	}
	return out, nil
}

// checkGroupPostable confirms the linked account is in the group and may post
// there (announcement groups only accept admins).
func (a *App) checkGroupPostable(client *whatsmeow.Client, jid types.JID) (*types.GroupInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	info, err := client.GetGroupInfo(ctx, jid)
	if err != nil || info == nil {
		return nil, fmt.Errorf("group %s not found, or the linked account is not a member: %v", jid, err)
	}
	a.setGroupName(jid, info.Name)
	if info.IsAnnounce && !isGroupAdmin(client, info) {
		return nil, fmt.Errorf("only admins can post in %q", info.Name)
	}
	return info, nil
}

func isGroupAdmin(client *whatsmeow.Client, info *types.GroupInfo) bool {
	if client == nil || client.Store == nil || client.Store.ID == nil || info == nil {
		return false
	}
	own := client.Store.ID.ToNonAD().User
	lid := client.Store.LID.ToNonAD().User
	for _, p := range info.Participants {
		if !p.IsAdmin && !p.IsSuperAdmin {
			continue
		}
		if p.JID.User == own || (lid != "" && p.JID.User == lid) || p.PhoneNumber.User == own || (lid != "" && p.LID.User == lid) {
			return true
		}
	}
	return false
}

type groupRow struct {
	JID          string `json:"jid"`
	Name         string `json:"name"`
	Participants int    `json:"participants"`
	AdminsOnly   bool   `json:"admins_only"`
	IsAdmin      bool   `json:"is_admin"`
}

func (a *App) listGroups() ([]groupRow, error) {
	acc := a.accountSnapshot()
	if !acc.Connected || !acc.LoggedIn {
		return nil, errors.New("WhatsApp Web is not connected")
	}
	a.mu.Lock()
	client := a.client
	a.mu.Unlock()
	if client == nil {
		return nil, errors.New("WhatsApp Web client not ready")
	}
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	groups, err := client.GetJoinedGroups(ctx)
	if err != nil {
		return nil, fmt.Errorf("list groups: %w", err)
	}
	out := make([]groupRow, 0, len(groups))
	for _, g := range groups {
		if g == nil {
			continue
		}
		a.setGroupName(g.JID, g.Name)
		out = append(out, groupRow{
			JID: g.JID.String(), Name: g.Name, Participants: len(g.Participants),
			AdminsOnly: g.IsAnnounce, IsAdmin: isGroupAdmin(client, g),
		})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

func (a *App) listSenders() map[string]any {
	acc := a.accountSnapshot()
	senders := []map[string]any{}
	if acc.JID != "" {
		status := "offline"
		if acc.Connected && acc.LoggedIn {
			status = "online"
		}
		label := firstNonEmpty(acc.BusinessName, acc.PushName, acc.Phone)
		senders = append(senders, map[string]any{
			"sid":           acc.JID,
			"sender_id":     "whatsapp:" + acc.Phone,
			"phone_number":  acc.Phone,
			"friendly_name": label,
			"status":        status,
			"provider":      "whatsapp-web",
		})
	}
	return map[string]any{"senders": senders}
}

func (a *App) disconnect() {
	a.connectMu.Lock()
	defer a.connectMu.Unlock()
	a.mu.Lock()
	client := a.client
	a.mu.Unlock()
	a.teardownClient()
	a.setRuntimeStatus(statusDisconnected, "")
	if client != nil && client.Store != nil && client.Store.ID != nil {
		a.markAccountDisconnected(client, "", statusDisconnected)
	}
}

// logout unpairs the device. It also works when no client is running (for
// example the boot-time reconnect failed): the stored device is then
// deleted directly so the next connect starts a fresh pairing.
func (a *App) logout() error {
	a.connectMu.Lock()
	defer a.connectMu.Unlock()
	a.mu.Lock()
	client := a.client
	container := a.container
	a.client = nil
	cancel := a.connCancel
	a.connCancel = nil
	a.qrCode = ""
	a.qrEvent = ""
	a.mu.Unlock()

	var logoutErr error
	if client != nil {
		client.RemoveEventHandlers()
		if client.IsConnected() && client.IsLoggedIn() {
			ctx, c := context.WithTimeout(context.Background(), checkTimeout)
			logoutErr = client.Logout(ctx)
			c()
		}
		client.Disconnect()
		if client.Store != nil && client.Store.ID != nil {
			_ = client.Store.Delete(context.Background())
		}
	}
	if cancel != nil {
		cancel()
	}
	if container != nil {
		ctx := context.Background()
		if devices, err := container.GetAllDevices(ctx); err == nil {
			for _, d := range devices {
				_ = container.DeleteDevice(ctx, d)
			}
		}
	}
	if db := a.db(); db != nil {
		_, _ = db.Exec(
			`UPDATE accounts SET status = 'logged_out', disconnected_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
			  WHERE project_id = ?`,
			a.projectID(),
		)
	}
	a.setRuntimeStatus(statusLoggedOut, "")
	if logoutErr != nil {
		// The local session is gone either way; the phone may still list the
		// device until the user removes it there.
		a.setRuntimeStatus(statusLoggedOut, "Unlinked locally, but WhatsApp did not confirm: "+logoutErr.Error()+". Remove the device from Linked Devices on the phone if it is still listed.")
	}
	return nil
}

// ─── MCP tools ─────────────────────────────────────────────────────────

func (a *App) toolConnect(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	if err := a.startConnect(boolArg(args, "force", false)); err != nil {
		return nil, err
	}
	return a.toolStatus(ctx, args)
}

func (a *App) toolStatus(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return map[string]any{"account": a.accountSnapshot()}, nil
}

func (a *App) toolDisconnect(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	a.disconnect()
	return a.toolStatus(ctx, args)
}

func (a *App) toolLogout(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	if err := a.logout(); err != nil {
		return nil, err
	}
	return a.toolStatus(ctx, args)
}

func (a *App) toolMessages(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return map[string]any{"messages": a.recentMessages(messageFilter{
		Limit:    intArg(args, "limit", 50),
		ChatType: strArg(args, "chat_type"),
		Chat:     strArg(args, "chat"),
	})}, nil
}

func (a *App) toolGroups(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	groups, err := a.listGroups()
	if err != nil {
		return nil, err
	}
	return map[string]any{"groups": groups}, nil
}

func (a *App) toolListWhatsAppSenders(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return a.listSenders(), nil
}

func (a *App) toolSendWhatsApp(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return a.sendText(ctx, args)
}

// ─── HTTP routes ───────────────────────────────────────────────────────

func (a *App) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"account": a.accountSnapshot()})
}

func (a *App) handleConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if err := a.startConnect(r.URL.Query().Get("force") == "1"); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": a.accountSnapshot()})
}

func (a *App) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	a.disconnect()
	writeJSON(w, http.StatusOK, map[string]any{"account": a.accountSnapshot()})
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if err := a.logout(); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": a.accountSnapshot()})
}

func (a *App) handleQRPNG(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	code := a.qrCode
	a.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	if code == "" {
		writeError(w, http.StatusNotFound, "no QR code available")
		return
	}
	png, err := qrcode.Encode(code, qrcode.Medium, 320)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(png)
}

func (a *App) handleMessages(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	writeJSON(w, http.StatusOK, map[string]any{"messages": a.recentMessages(messageFilter{
		Limit: limit, ChatType: q.Get("chat_type"), Chat: q.Get("chat"),
	})})
}

func (a *App) handleGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := a.listGroups()
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
}

func (a *App) handleSenders(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.listSenders())
}

type messageFilter struct {
	Limit    int
	ChatType string // "", "direct" or "group"
	Chat     string // group JID or phone number
}

func (a *App) recentMessages(f messageFilter) []messageRow {
	out := []messageRow{}
	db := a.db()
	if db == nil {
		return out
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	where := []string{"project_id = ?"}
	args := []any{a.projectID()}
	switch f.ChatType {
	case "direct", "group":
		where = append(where, "chat_type = ?")
		args = append(args, f.ChatType)
	}
	if chat := strings.TrimSpace(f.Chat); chat != "" {
		if g, ok := parseGroupJID(chat); ok {
			where = append(where, "chat_jid = ?")
			args = append(args, g.String())
		} else if p := normalizePhone(chat); p != "" {
			where = append(where, "chat_type = 'direct' AND ((direction = 'in' AND from_addr = ?) OR (direction = 'out' AND to_addr = ?))")
			args = append(args, p, p)
		} else {
			return out
		}
	}
	args = append(args, limit)
	rows, err := db.Query(
		`SELECT id, direction, from_addr, to_addr, chat_jid, chat_type, chat_name, sender_name, mentions_me,
		        message_id, body_text, status, occurred_at
		   FROM messages
		  WHERE `+strings.Join(where, " AND ")+`
		  ORDER BY occurred_at DESC, id DESC
		  LIMIT ?`,
		args...,
	)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var m messageRow
		var mentions int
		if err := rows.Scan(&m.ID, &m.Direction, &m.From, &m.To, &m.ChatJID, &m.ChatType, &m.ChatName, &m.SenderName, &mentions,
			&m.MessageID, &m.BodyText, &m.Status, &m.OccurredAt); err != nil {
			continue
		}
		m.MentionsMe = mentions == 1
		out = append(out, m)
	}
	return out
}

// ─── Types + helpers ───────────────────────────────────────────────────

type accountInfo struct {
	Status       string `json:"status"`
	Connected    bool   `json:"connected"`
	LoggedIn     bool   `json:"logged_in"`
	JID          string `json:"jid,omitempty"`
	Phone        string `json:"phone,omitempty"`
	PushName     string `json:"push_name,omitempty"`
	BusinessName string `json:"business_name,omitempty"`
	Platform     string `json:"platform,omitempty"`
	QREvent      string `json:"qr_event,omitempty"`
	HasQR        bool   `json:"has_qr"`
	QRVersion    int    `json:"qr_version"`
	LastError    string `json:"last_error,omitempty"`
}

type messageRow struct {
	ID         int64  `json:"id"`
	Direction  string `json:"direction"`
	From       string `json:"from"`
	To         string `json:"to"`
	ChatJID    string `json:"chat_jid"`
	ChatType   string `json:"chat_type"`
	ChatName   string `json:"chat_name,omitempty"`
	SenderName string `json:"sender_name,omitempty"`
	MentionsMe bool   `json:"mentions_me,omitempty"`
	MessageID  string `json:"message_id"`
	BodyText   string `json:"body_text"`
	Status     string `json:"status"`
	OccurredAt string `json:"occurred_at"`
}

// messageText returns a displayable body for user-visible messages and
// ok=false for control traffic (reactions, edits, deletes, poll votes, key
// distribution) that must not be stored as a new message.
func messageText(msg *waProto.Message) (string, bool) {
	if msg == nil {
		return "", false
	}
	if s := msg.GetConversation(); s != "" {
		return s, true
	}
	if ext := msg.GetExtendedTextMessage(); ext != nil && ext.GetText() != "" {
		return ext.GetText(), true
	}
	withCaption := func(kind, caption string) (string, bool) {
		if strings.TrimSpace(caption) != "" {
			return caption, true
		}
		return "[" + kind + "]", true
	}
	if m := msg.GetImageMessage(); m != nil {
		return withCaption("image", m.GetCaption())
	}
	if m := msg.GetVideoMessage(); m != nil {
		return withCaption("video", m.GetCaption())
	}
	if m := msg.GetDocumentMessage(); m != nil {
		name := m.GetFileName()
		if name == "" {
			name = "document"
		}
		return withCaption(name, m.GetCaption())
	}
	if msg.GetAudioMessage() != nil {
		return "[audio]", true
	}
	if msg.GetStickerMessage() != nil {
		return "[sticker]", true
	}
	if msg.GetLocationMessage() != nil {
		return "[location]", true
	}
	if m := msg.GetContactMessage(); m != nil {
		return withCaption("contact", m.GetDisplayName())
	}
	if m := msg.GetPollCreationMessage(); m != nil {
		return withCaption("poll", m.GetName())
	}
	return "", false
}

func receiptStatus(t types.ReceiptType) string {
	switch t {
	case types.ReceiptTypeDelivered:
		return "delivered"
	case types.ReceiptTypeRead, types.ReceiptTypeReadSelf:
		return "read"
	case types.ReceiptTypePlayed:
		return "played"
	default:
		return ""
	}
}

func accountJID(client *whatsmeow.Client) types.JID {
	if client == nil || client.Store == nil || client.Store.ID == nil {
		return types.EmptyJID
	}
	return *client.Store.ID
}

// phoneFromJID returns "+<digits>" for phone-number JIDs and "" otherwise.
func phoneFromJID(jid types.JID) string {
	if jid.IsEmpty() || jid.Server != types.DefaultUserServer || jid.User == "" {
		return ""
	}
	for _, r := range jid.User {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return "+" + jid.User
}

// parseGroupJID accepts a group JID ("120363…@g.us", optionally prefixed with
// "whatsapp:" or "group:").
func parseGroupJID(raw string) (types.JID, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "whatsapp:")
	s = strings.TrimPrefix(s, "group:")
	if !strings.HasSuffix(s, "@"+types.GroupServer) {
		return types.EmptyJID, false
	}
	jid, err := types.ParseJID(s)
	if err != nil || jid.User == "" {
		return types.EmptyJID, false
	}
	return jid, true
}

// normalizePhone returns an E.164 number ("+" and 8–15 digits, no leading
// zero) or "" if raw is not one. National formats like 0612345678 are
// rejected rather than guessed: "+0612345678" is not a real number.
func normalizePhone(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "whatsapp:")
	s = strings.TrimPrefix(s, "tel:")
	if strings.Contains(s, "@") {
		jid, err := types.ParseJID(s)
		if err != nil {
			return ""
		}
		return phoneFromJID(jid.ToNonAD())
	}
	s = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "", ".", "").Replace(s)
	switch {
	case strings.HasPrefix(s, "+"):
		s = s[1:]
	case strings.HasPrefix(s, "00"):
		s = s[2:]
	case strings.HasPrefix(s, "0"):
		return ""
	}
	if len(s) < 8 || len(s) > 15 || s[0] == '0' {
		return ""
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return "+" + s
}

func schemaObject(props map[string]any, required []string) map[string]any {
	out := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func strArg(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case fmt.Stringer:
		return strings.TrimSpace(x.String())
	default:
		return strings.TrimSpace(fmt.Sprint(x))
	}
}

func intArg(args map[string]any, key string, def int) int {
	if args == nil {
		return def
	}
	switch v := args[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func boolArg(args map[string]any, key string, def bool) bool {
	if args == nil {
		return def
	}
	switch v := args[key].(type) {
	case bool:
		return v
	case string:
		if v == "" {
			return def
		}
		return v == "true" || v == "1" || v == "yes"
	default:
		return def
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

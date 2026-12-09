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
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/skip2/go-qrcode"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waWeb"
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
	go a.backfillMediaFromRaw()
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
		{Pattern: "/chats", Handler: a.handleChats},
		{Pattern: "/send", Handler: a.handleSend},
		{Pattern: "/send-media", Handler: a.handleSendMedia},
		{Pattern: "/media", Handler: a.handleMedia},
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
			Description: "List recent WhatsApp messages (one-to-one and group), newest first. Args: limit? (default 50, max 200), chat_type? (direct|group), chat? (one conversation: a thread_id from whatsapp_web_chats, a group JID like 1203...@g.us, or a phone number), before? (message id, to page further back).",
			InputSchema: schemaObject(map[string]any{
				"limit":     map[string]any{"type": "integer"},
				"chat_type": map[string]any{"type": "string", "enum": []string{"direct", "group"}},
				"chat":      map[string]any{"type": "string"},
				"before":    map[string]any{"type": "integer"},
			}, nil),
			Handler: a.toolMessages,
		},
		{
			Name:        "whatsapp_web_chats",
			Description: "List WhatsApp conversations (one-to-one and group), most recent first, with name, last message and message count. Includes chat history imported when the phone was linked. Pass a chat's thread_id as chat to whatsapp_web_messages to read it. Args: limit? (default 100, max 500), chat_type? (direct|group), query? (name or number contains).",
			InputSchema: schemaObject(map[string]any{
				"limit":     map[string]any{"type": "integer"},
				"chat_type": map[string]any{"type": "string", "enum": []string{"direct", "group"}},
				"query":     map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolChats,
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
			Description: "Provider-compatible WhatsApp send, text or file. Args: To (required: a phone number in international format e.g. +33612345678, or a group JID from whatsapp_web_groups e.g. 120363...@g.us, or a thread_id from whatsapp_web_chats), Body (the text, or the caption of a file; required unless a file is given), MediaUrl? (http(s) URL of a file to send, Twilio-style), media_base64? (file content instead of a URL), filename?, mime_type?, From? (must match the linked account if given). JPEG/PNG go as photos, MP4 as video, OGG/MP3/M4A as audio, anything else as a document; up to 100 MB. Fails if the number is not on WhatsApp or the account cannot post in the group.",
			InputSchema: schemaObject(map[string]any{
				"To":           map[string]any{"type": "string"},
				"Body":         map[string]any{"type": "string"},
				"MediaUrl":     map[string]any{"type": "string"},
				"media_base64": map[string]any{"type": "string"},
				"filename":     map[string]any{"type": "string"},
				"mime_type":    map[string]any{"type": "string"},
				"From":         map[string]any{"type": "string"},
			}, []string{"To"}),
			Handler: a.toolSendWhatsApp,
		},
		{
			Name:        "whatsapp_web_media",
			Description: "Download the attachment of a WhatsApp message (photo, video, voice note, document, sticker) as base64, up to 10 MB. Messages from whatsapp_web_messages carry a media object when they have one. Args: id (the message's id) or message_id (its WhatsApp id). Old files WhatsApp has expired are requested again from the phone, which must be online.",
			InputSchema: schemaObject(map[string]any{
				"id":         map[string]any{"type": "integer"},
				"message_id": map[string]any{"type": "string"},
			}, nil),
			Handler: a.toolMedia,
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
			if db := a.db(); db != nil {
				setChatName(db, a.projectID(), v.JID.String(), "group", v.JID.String(), v.Name.Name, "group")
			}
		}
	case *events.MediaRetry:
		a.handleMediaRetry(v)
	case *events.HistorySync:
		a.importHistory(client, v)
	case *events.Contact:
		if v.Action != nil {
			a.updateContactName(client, v.JID, firstNonEmpty(v.Action.GetFullName(), v.Action.GetFirstName()), "contact")
		}
	case *events.PushName:
		a.updateContactName(client, v.JID, v.NewPushName, "push")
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

// execer is *sql.DB or *sql.Tx.
type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// storedMessage is one message row as it is written.
type storedMessage struct {
	Kind, ThreadID, ChatJID, ChatName      string
	Direction, Status, From, To            string
	SenderJID, SenderName, MessageID, Body string
	Raw                                    string
	MentionsMe                             bool
	Media                                  *mediaInfo
	OccurredAt                             time.Time
}

// buildMessage turns a WhatsApp message into a row, or ok=false for traffic
// that is not stored. groupName supplies the group subject (a network lookup
// for live messages, the conversation name for history).
func buildMessage(client *whatsmeow.Client, evt *events.Message, groupName func(types.JID) string) (*storedMessage, bool) {
	if evt == nil || evt.Message == nil {
		return nil, false
	}
	kind := chatKind(evt.Info.Chat)
	if kind == "" {
		return nil, false
	}
	body, ok := messageText(evt.Message)
	if !ok {
		return nil, false // reactions, edits, deletes, poll votes, key shares, …
	}
	self := phoneFromJID(accountJID(client))
	m := &storedMessage{
		Kind: kind, ChatJID: evt.Info.Chat.String(), Direction: "in", Status: "received",
		From: resolvePhone(client, evt.Info.Sender, evt.Info.SenderAlt), To: self,
		SenderJID: evt.Info.Sender.String(), SenderName: evt.Info.PushName,
		MessageID: string(evt.Info.ID), Body: body, Raw: "{}", OccurredAt: evt.Info.Timestamp,
	}
	if kind == "group" {
		m.To = m.ChatJID
		if groupName != nil {
			m.ChatName = groupName(evt.Info.Chat)
		}
	}
	if evt.Info.IsFromMe {
		// Sent from the phone (or another linked device).
		m.Direction, m.Status, m.From, m.SenderName = "out", "sent", self, ""
		if kind == "direct" {
			m.To = resolvePhone(client, evt.Info.Chat, evt.Info.RecipientAlt)
		}
	}
	m.MentionsMe = kind == "group" && !evt.Info.IsFromMe && mentionsAccount(client, evt.Message)
	m.Media = mediaOf(evt.Message)
	switch {
	case kind == "group":
		m.ThreadID = m.ChatJID
	case m.Direction == "in":
		m.ThreadID = m.From
	default:
		m.ThreadID = m.To
	}
	if m.OccurredAt.IsZero() {
		m.OccurredAt = time.Now()
	}
	return m, true
}

func insertMessage(x execer, pid string, m *storedMessage) bool {
	mi := mediaInfo{Proto: []byte{}}
	if m.Media != nil {
		mi = *m.Media
	}
	res, err := x.Exec(
		`INSERT OR IGNORE INTO messages
			(project_id, direction, from_addr, to_addr, chat_jid, sender_jid, message_id, body_text, status, raw_json, occurred_at,
			 chat_type, chat_name, sender_name, mentions_me, thread_id,
			 media_type, media_mime, media_name, media_size, media_proto)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		pid, m.Direction, m.From, m.To, m.ChatJID, m.SenderJID, m.MessageID, m.Body, m.Status, m.Raw, m.OccurredAt.UTC().Format(time.RFC3339),
		m.Kind, m.ChatName, m.SenderName, boolInt(m.MentionsMe), m.ThreadID,
		mi.Type, mi.Mime, mi.Name, mi.Size, mi.Proto,
	)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		fillMedia(x, pid, m)
	}
	return n > 0
}

// Name sources, strongest first. A weaker source never replaces a stronger one.
var nameRank = map[string]int{"": 0, "push": 1, "history": 2, "group": 3, "contact": 3}

// setChatName records a thread's display name. Address-book names and group
// subjects win over WhatsApp profile (push) names.
func setChatName(x execer, pid, threadID, kind, chatJID, name, source string) {
	name = strings.TrimSpace(name)
	if threadID == "" {
		return
	}
	_, _ = x.Exec(
		`INSERT INTO chats (project_id, thread_id, chat_type, chat_jid, name, name_source, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(project_id, thread_id) DO UPDATE SET
		   chat_jid = CASE WHEN excluded.chat_jid <> '' THEN excluded.chat_jid ELSE chats.chat_jid END,
		   name = CASE WHEN excluded.name <> '' AND ? >= (CASE chats.name_source WHEN 'contact' THEN 3 WHEN 'group' THEN 3 WHEN 'history' THEN 2 WHEN 'push' THEN 1 ELSE 0 END)
		               THEN excluded.name ELSE chats.name END,
		   name_source = CASE WHEN excluded.name <> '' AND ? >= (CASE chats.name_source WHEN 'contact' THEN 3 WHEN 'group' THEN 3 WHEN 'history' THEN 2 WHEN 'push' THEN 1 ELSE 0 END)
		               THEN excluded.name_source ELSE chats.name_source END,
		   updated_at = CURRENT_TIMESTAMP`,
		pid, threadID, kind, chatJID, name, source, nameRank[source], nameRank[source],
	)
}

// contactName returns the address-book (or business, or profile) name
// WhatsApp synced for a contact, trying the phone JID and the LID.
func contactName(client *whatsmeow.Client, jids ...types.JID) (string, string) {
	if client == nil || client.Store == nil || client.Store.Contacts == nil {
		return "", ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, jid := range jids {
		if jid.IsEmpty() {
			continue
		}
		info, err := client.Store.Contacts.GetContact(ctx, jid.ToNonAD())
		if err != nil || !info.Found {
			continue
		}
		if n := firstNonEmpty(info.FullName, info.FirstName, info.BusinessName); n != "" {
			return n, "contact"
		}
		if info.PushName != "" {
			return info.PushName, "push"
		}
	}
	return "", ""
}

// nameResolver turns WhatsApp identifiers into the names the phone shows:
// address-book name, then business name, then the WhatsApp profile name.
// History messages carry no sender name and message text carries mentions as
// "@<number or LID>", so both are resolved when read. One resolver serves one
// request and caches its lookups.
type nameResolver struct {
	client *whatsmeow.Client
	ctx    context.Context
	cache  map[string]string
}

func (a *App) newResolver(ctx context.Context) *nameResolver {
	a.mu.Lock()
	client := a.client
	a.mu.Unlock()
	return &nameResolver{client: client, ctx: ctx, cache: map[string]string{}}
}

func (r *nameResolver) usable() bool {
	return r != nil && r.client != nil && r.client.Store != nil && r.client.Store.Contacts != nil
}

// contact returns the display name for a user JID (phone or LID), or "".
func (r *nameResolver) contact(jid types.JID) string {
	if !r.usable() || jid.IsEmpty() {
		return ""
	}
	jid = jid.ToNonAD()
	key := jid.String()
	if v, ok := r.cache[key]; ok {
		return v
	}
	name := ""
	if info, err := r.client.Store.Contacts.GetContact(r.ctx, jid); err == nil && info.Found {
		name = firstNonEmpty(info.FullName, info.FirstName, info.BusinessName, info.PushName)
	}
	if name == "" && jid.Server == types.HiddenUserServer && r.client.Store.LIDs != nil {
		if pn, err := r.client.Store.LIDs.GetPNForLID(r.ctx, jid); err == nil && !pn.IsEmpty() {
			name = r.contact(pn)
		}
	}
	if name == "" && r.client.Store.ID != nil {
		own := r.client.Store.ID.ToNonAD().User
		if jid.User == own || jid.User == r.client.Store.LID.ToNonAD().User {
			name = r.client.Store.PushName
		}
	}
	r.cache[key] = name
	return name
}

// person names a stored address: a phone ("+33…") or a raw LID JID.
func (r *nameResolver) person(addr string) string {
	if p := normalizePhone(addr); p != "" {
		return r.contact(types.NewJID(strings.TrimPrefix(p, "+"), types.DefaultUserServer))
	}
	if jid, err := types.ParseJID(addr); err == nil && jid.Server == types.HiddenUserServer {
		return r.contact(jid)
	}
	return ""
}

var mentionRe = regexp.MustCompile(`(^|[^\w@.+])@(\d{6,20})\b`)

// mentions rewrites "@<number>" and "@<LID>" in message text to "@Name", the
// way WhatsApp displays them. Unknown LIDs become the phone number when
// WhatsApp shared it; anything unresolved is left as written.
func (r *nameResolver) mentions(body string) string {
	if !r.usable() || !strings.Contains(body, "@") {
		return body
	}
	return mentionRe.ReplaceAllStringFunc(body, func(match string) string {
		sub := mentionRe.FindStringSubmatch(match)
		prefix, digits := sub[1], sub[2]
		lid := types.NewJID(digits, types.HiddenUserServer)
		if name := r.contact(lid); name != "" {
			return prefix + "@" + name
		}
		if name := r.contact(types.NewJID(digits, types.DefaultUserServer)); name != "" {
			return prefix + "@" + name
		}
		if r.client.Store.LIDs != nil {
			if pn, err := r.client.Store.LIDs.GetPNForLID(r.ctx, lid); err == nil && !pn.IsEmpty() {
				return prefix + "@+" + pn.User
			}
		}
		return match
	})
}

// nameDirectThread names a one-to-one thread from the contact store, falling
// back to the sender's profile name on the message.
func (a *App) nameDirectThread(x execer, client *whatsmeow.Client, pid string, m *storedMessage, chat, alt types.JID) {
	var jids []types.JID
	if p := normalizePhone(m.ThreadID); p != "" {
		jids = append(jids, types.NewJID(strings.TrimPrefix(p, "+"), types.DefaultUserServer))
	}
	jids = append(jids, chat, alt)
	if name, src := contactName(client, jids...); name != "" {
		setChatName(x, pid, m.ThreadID, "direct", m.ChatJID, name, src)
		return
	}
	if m.Direction == "in" && m.SenderName != "" {
		setChatName(x, pid, m.ThreadID, "direct", m.ChatJID, m.SenderName, "push")
		return
	}
	setChatName(x, pid, m.ThreadID, "direct", m.ChatJID, "", "")
}

func (a *App) persistWAEvent(client *whatsmeow.Client, evt *events.Message) {
	db := a.db()
	if db == nil {
		return
	}
	m, ok := buildMessage(client, evt, func(j types.JID) string { return a.groupName(client, j) })
	if !ok {
		return
	}
	pid := a.projectID()
	raw, _ := json.Marshal(evt.RawMessage)
	m.Raw = string(raw)
	inserted := insertMessage(db, pid, m)
	if m.Kind == "group" {
		setChatName(db, pid, m.ThreadID, "group", m.ChatJID, m.ChatName, "group")
	} else {
		alt := evt.Info.SenderAlt
		if evt.Info.IsFromMe {
			alt = evt.Info.RecipientAlt
		}
		a.nameDirectThread(db, client, pid, m, evt.Info.Chat, alt)
	}
	// A redelivered message hits the unique index and inserts nothing: do
	// not announce it twice.
	if !inserted || m.Direction != "in" {
		return
	}
	names := a.newResolver(context.Background())
	m.Body = names.mentions(m.Body)
	if n := names.person(m.From); n != "" {
		m.SenderName = n
	}
	if m.Kind == "group" {
		// Its own topic, so listeners for direct messages never mistake group
		// chatter for someone writing to the account.
		a.ctx.EmitWithProject("group_message.received", pid, map[string]any{
			"group_jid": m.ChatJID, "group_name": m.ChatName,
			"from": m.From, "sender_name": m.SenderName,
			"body_text": m.Body, "message_id": m.MessageID, "mentions_me": m.MentionsMe,
			"media_type": mediaField(m.Media, "type"), "media_mime": mediaField(m.Media, "mime"), "media_name": mediaField(m.Media, "name"),
		})
		return
	}
	a.ctx.EmitWithProject("message.received", pid, map[string]any{
		"from": m.From, "to": m.To, "body_text": m.Body, "message_id": m.MessageID, "sender_name": m.SenderName,
		"media_type": mediaField(m.Media, "type"), "media_mime": mediaField(m.Media, "mime"), "media_name": mediaField(m.Media, "name"),
	})
}

func historyStatus(s waWeb.WebMessageInfo_Status) string {
	switch s {
	case waWeb.WebMessageInfo_PLAYED:
		return "played"
	case waWeb.WebMessageInfo_READ:
		return "read"
	case waWeb.WebMessageInfo_DELIVERY_ACK:
		return "delivered"
	}
	return "sent"
}

// importHistory stores the chat history the phone sends after pairing. These
// are past messages: nothing is announced, so agents never answer old chats.
func (a *App) importHistory(client *whatsmeow.Client, evt *events.HistorySync) {
	db := a.db()
	if db == nil || evt == nil || evt.Data == nil {
		return
	}
	pid := a.projectID()
	tx, err := db.Begin()
	if err != nil {
		return
	}
	imported := 0
	for _, conv := range evt.Data.GetConversations() {
		chat, err := types.ParseJID(conv.GetID())
		if err != nil {
			continue
		}
		kind := chatKind(chat)
		if kind == "" {
			continue
		}
		convName := firstNonEmpty(conv.GetName(), conv.GetDisplayName())
		if kind == "group" && convName != "" {
			a.setGroupName(chat, convName)
		}
		named := false
		for _, hm := range conv.GetMessages() {
			web := hm.GetMessage()
			if web == nil {
				continue
			}
			msgEvt, err := client.ParseWebMessage(chat, web)
			if err != nil {
				continue
			}
			m, ok := buildMessage(client, msgEvt, func(types.JID) string { return convName })
			if !ok {
				continue
			}
			if m.Direction == "out" {
				m.Status = historyStatus(web.GetStatus())
			}
			if insertMessage(tx, pid, m) {
				imported++
			}
			if named {
				continue
			}
			named = true
			if kind == "group" {
				setChatName(tx, pid, m.ThreadID, "group", m.ChatJID, convName, "group")
				continue
			}
			alt, _ := types.ParseJID(firstNonEmpty(conv.GetPnJID(), conv.GetLidJID()))
			a.nameDirectThread(tx, client, pid, m, chat, alt)
			if convName != "" {
				setChatName(tx, pid, m.ThreadID, "direct", m.ChatJID, convName, "history")
			}
		}
	}
	for _, pn := range evt.Data.GetPushnames() {
		jid, err := types.ParseJID(pn.GetID())
		if err != nil || pn.GetPushname() == "" {
			continue
		}
		if p := resolvePhone(client, jid, types.EmptyJID); p != "" {
			_, _ = tx.Exec(`UPDATE chats SET name = ?, name_source = 'push', updated_at = CURRENT_TIMESTAMP
			                 WHERE project_id = ? AND thread_id = ? AND name = ''`, pn.GetPushname(), pid, p)
		}
	}
	if err := tx.Commit(); err != nil {
		return
	}
	if a.ctx != nil && imported > 0 {
		a.ctx.Logger().Info("whatsapp-web imported history", "messages", imported, "sync_type", evt.Data.GetSyncType().String())
	}
}

// updateContactName applies an address-book name change synced from the phone.
func (a *App) updateContactName(client *whatsmeow.Client, jid types.JID, name, source string) {
	db := a.db()
	if db == nil || name == "" {
		return
	}
	p := resolvePhone(client, jid, types.EmptyJID)
	if normalizePhone(p) == "" {
		return
	}
	var exists int
	_ = db.QueryRow(`SELECT COUNT(*) FROM chats WHERE project_id = ? AND thread_id = ?`, a.projectID(), p).Scan(&exists)
	if exists == 0 {
		return
	}
	setChatName(db, a.projectID(), p, "direct", "", name, source)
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
	mediaData, mediaMime, mediaName, err := mediaFromArgs(args)
	if err != nil {
		return nil, err
	}
	if body == "" && mediaData == nil {
		return nil, errors.New("Body required (or a file: MediaUrl / media_base64)")
	}
	groupJID, isGroup := parseGroupJID(toRaw)
	toPhone := ""
	// A one-to-one chat WhatsApp only identifies by LID (no phone shared):
	// reply to it by that LID, keeping the reply in the same thread.
	var lid types.JID
	if !isGroup {
		if j, err := types.ParseJID(strings.TrimSpace(toRaw)); err == nil && j.Server == types.HiddenUserServer && j.User != "" {
			lid = j.ToNonAD()
		}
	}
	if !isGroup && lid.IsEmpty() {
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
	if !lid.IsEmpty() && client.Store != nil && client.Store.LIDs != nil {
		if pn, err := client.Store.LIDs.GetPNForLID(context.Background(), lid); err == nil && !pn.IsEmpty() {
			toPhone, toAddr, lid = "+"+pn.User, "+"+pn.User, types.EmptyJID
		}
	}
	if !lid.IsEmpty() {
		jid, toAddr = lid, lid.String()
	} else if isGroup {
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

	outMsg := &waProto.Message{Conversation: goproto.String(body)}
	var media *mediaInfo
	if mediaData != nil {
		upCtx, cancelUp := context.WithTimeout(context.Background(), mediaDownloadLimit)
		outMsg, err = outgoingMedia(upCtx, client, mediaData, mediaMime, mediaName, body)
		cancelUp()
		if err != nil {
			return nil, err
		}
		media = mediaOf(outMsg)
		body, _ = messageText(outMsg)
	}
	sendCtx, cancelSend := context.WithTimeout(context.Background(), sendTimeout)
	resp, err := client.SendMessage(sendCtx, jid, outMsg)
	cancelSend()
	if err != nil {
		return nil, err
	}
	if media != nil {
		a.cacheMedia(a.projectID(), string(resp.ID), mediaData)
	}
	pid := a.projectID()
	sentAt := resp.Timestamp
	if sentAt.IsZero() {
		sentAt = time.Now()
	}
	if db := a.db(); db != nil {
		insertMessage(db, pid, &storedMessage{
			Kind: chatType, ThreadID: toAddr, ChatJID: jid.String(), ChatName: chatName,
			Direction: "out", Status: "sent", From: acc.Phone, To: toAddr, SenderJID: acc.JID,
			MessageID: string(resp.ID), Body: body, Raw: "{}", OccurredAt: sentAt, Media: media,
		})
		if chatType == "group" {
			setChatName(db, pid, toAddr, "group", jid.String(), chatName, "group")
		} else if name, src := contactName(client, jid); name != "" {
			setChatName(db, pid, toAddr, "direct", jid.String(), name, src)
		} else {
			setChatName(db, pid, toAddr, "direct", jid.String(), "", "")
		}
	}
	if a.ctx != nil {
		payload := map[string]any{
			"from": acc.Phone, "to": toAddr, "body_text": body, "message_id": string(resp.ID), "chat_type": chatType,
			"media_type": mediaField(media, "type"), "media_mime": mediaField(media, "mime"), "media_name": mediaField(media, "name"),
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
	if media != nil {
		out["media_type"], out["media_mime"], out["media_name"], out["media_size"] = media.Type, media.Mime, media.Name, media.Size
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
		Before:   int64(intArg(args, "before", 0)),
	})}, nil
}

func (a *App) toolChats(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	return map[string]any{"chats": a.listChats(chatFilter{
		Limit: intArg(args, "limit", 100), ChatType: strArg(args, "chat_type"), Query: strArg(args, "query"),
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
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	writeJSON(w, http.StatusOK, map[string]any{"messages": a.recentMessages(messageFilter{
		Limit: limit, ChatType: q.Get("chat_type"), Chat: q.Get("chat"), Before: before,
	})})
}

// handleSend is the panel's reply box: POST {"to": thread_id, "body": text}.
// "to" is what /chats returns as thread_id (phone, group JID or LID).
func (a *App) handleSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var in struct {
		To   string `json:"to"`
		Body string `json:"body"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if strings.TrimSpace(in.Body) == "" {
		writeError(w, http.StatusBadRequest, "message is empty")
		return
	}
	out, err := a.sendText(a.ctx, map[string]any{"to": in.To, "body": in.Body})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleChats(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	writeJSON(w, http.StatusOK, map[string]any{"chats": a.listChats(chatFilter{
		Limit: limit, ChatType: q.Get("chat_type"), Query: q.Get("q"),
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
	Chat     string // thread: group JID, phone number, or thread_id from whatsapp_web_chats
	Before   int64  // only messages with a smaller id (paging back through a thread)
}

// threadIDFor maps what a caller passes as "chat" to a thread_id.
func threadIDFor(chat string) string {
	chat = strings.TrimSpace(chat)
	if g, ok := parseGroupJID(chat); ok {
		return g.String()
	}
	if p := normalizePhone(chat); p != "" {
		return p
	}
	if jid, err := types.ParseJID(chat); err == nil && jid.Server == types.HiddenUserServer && jid.User != "" {
		return jid.ToNonAD().String() // a contact WhatsApp never gave a phone for
	}
	return ""
}

type chatRow struct {
	ThreadID      string `json:"thread_id"`
	ChatType      string `json:"chat_type"`
	ChatJID       string `json:"chat_jid"`
	Name          string `json:"name"`
	LastBody      string `json:"last_body"`
	LastDirection string `json:"last_direction"`
	LastSender    string `json:"last_sender,omitempty"`
	LastAt        string `json:"last_at"`
	Messages      int    `json:"messages"`
	Mentions      int    `json:"mentions,omitempty"` // mentions of the account in the last 7 days
}

// mentionWindow is how far back the chat list counts mentions of the account.
const mentionWindow = 7 * 24 * time.Hour

type chatFilter struct {
	Limit    int
	ChatType string
	Query    string
}

// listChats returns conversations, newest activity first, with their last
// message. SQLite returns the bare columns of the MAX(occurred_at) row.
func (a *App) listChats(f chatFilter) []chatRow {
	out := []chatRow{}
	db := a.db()
	if db == nil {
		return out
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	where := []string{"m.project_id = ?", "m.thread_id <> ''"}
	// The first placeholder is the mention window in the SELECT list.
	args := []any{time.Now().Add(-mentionWindow).UTC().Format(time.RFC3339), a.projectID()}
	switch f.ChatType {
	case "direct", "group":
		where = append(where, "m.chat_type = ?")
		args = append(args, f.ChatType)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		where = append(where, "(lower(COALESCE(c.name, '')) LIKE ? OR lower(m.thread_id) LIKE ? OR lower(m.chat_name) LIKE ?)")
		args = append(args, like, like, like)
	}
	args = append(args, limit)
	rows, err := db.Query(
		`SELECT m.thread_id, m.chat_type, m.chat_jid, COALESCE(NULLIF(c.name, ''), NULLIF(m.chat_name, ''), ''),
		        MAX(m.occurred_at), m.body_text, m.direction, CASE WHEN m.sender_name <> '' THEN m.sender_name ELSE m.from_addr END,
		        COUNT(*), SUM(CASE WHEN m.mentions_me = 1 AND m.occurred_at >= ? THEN 1 ELSE 0 END)
		   FROM messages m
		   LEFT JOIN chats c ON c.project_id = m.project_id AND c.thread_id = m.thread_id
		  WHERE `+strings.Join(where, " AND ")+`
		  GROUP BY m.thread_id
		  ORDER BY MAX(m.occurred_at) DESC
		  LIMIT ?`,
		args...,
	)
	if err != nil {
		return out
	}
	defer rows.Close()
	names := a.newResolver(context.Background())
	for rows.Next() {
		var c chatRow
		if err := rows.Scan(&c.ThreadID, &c.ChatType, &c.ChatJID, &c.Name, &c.LastAt, &c.LastBody, &c.LastDirection, &c.LastSender, &c.Messages, &c.Mentions); err != nil {
			continue
		}
		if c.Name == "" {
			if c.ChatType == "group" {
				c.Name = "Group"
			} else {
				c.Name = c.ThreadID
			}
		}
		if c.ChatType != "group" || c.LastDirection == "out" {
			c.LastSender = ""
		} else if n := names.person(c.LastSender); n != "" {
			c.LastSender = n
		}
		c.LastBody = names.mentions(c.LastBody)
		out = append(out, c)
	}
	return out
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
		thread := threadIDFor(chat)
		if thread == "" {
			return out
		}
		where = append(where, "thread_id = ?")
		args = append(args, thread)
	}
	if f.Before > 0 {
		where = append(where, "id < ?")
		args = append(args, f.Before)
	}
	args = append(args, limit)
	rows, err := db.Query(
		`SELECT id, direction, from_addr, to_addr, chat_jid, chat_type, chat_name, sender_name, mentions_me,
		        message_id, body_text, status, occurred_at, thread_id,
		        media_type, media_mime, media_name, media_size, media_proto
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
	names := a.newResolver(context.Background())
	for rows.Next() {
		var m messageRow
		var mentions int
		var mi mediaInfo
		if err := rows.Scan(&m.ID, &m.Direction, &m.From, &m.To, &m.ChatJID, &m.ChatType, &m.ChatName, &m.SenderName, &mentions,
			&m.MessageID, &m.BodyText, &m.Status, &m.OccurredAt, &m.ThreadID,
			&mi.Type, &mi.Mime, &mi.Name, &mi.Size, &mi.Proto); err != nil {
			continue
		}
		if mi.Type != "" {
			m.Media = &mediaRow{
				Type: mi.Type, Mime: mi.Mime, Name: mi.Name, Size: mi.Size,
				URL:   "/media?id=" + strconv.FormatInt(m.ID, 10),
				Thumb: len(thumbnailOf(mi.Type, mi.Proto)) > 0,
			}
			if !mediaPlaceholder(m.BodyText, &mi) {
				m.Media.Caption = names.mentions(m.BodyText)
			}
		}
		m.MentionsMe = mentions == 1
		if m.Direction == "in" {
			if n := names.person(m.From); n != "" {
				m.SenderName = n
			}
		}
		m.BodyText = names.mentions(m.BodyText)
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
	ID         int64     `json:"id"`
	Direction  string    `json:"direction"`
	From       string    `json:"from"`
	To         string    `json:"to"`
	ChatJID    string    `json:"chat_jid"`
	ThreadID   string    `json:"thread_id"`
	ChatType   string    `json:"chat_type"`
	ChatName   string    `json:"chat_name,omitempty"`
	SenderName string    `json:"sender_name,omitempty"`
	MentionsMe bool      `json:"mentions_me,omitempty"`
	MessageID  string    `json:"message_id"`
	BodyText   string    `json:"body_text"`
	Status     string    `json:"status"`
	OccurredAt string    `json:"occurred_at"`
	Media      *mediaRow `json:"media,omitempty"`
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

func mediaField(m *mediaInfo, field string) string {
	if m == nil {
		return ""
	}
	switch field {
	case "type":
		return m.Type
	case "mime":
		return m.Mime
	}
	return m.Name
}

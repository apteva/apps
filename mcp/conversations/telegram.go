package main

// telegram.go — Telegram is a Conversations transport, not a second chat
// store. Bot credentials stay in platform-managed integration connections;
// this app owns only webhook routing metadata, transcript rows, and the
// delivery/action ledger.

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const telegramIntegrationRole = "telegram_bot"

const (
	telegramFeedbackLive   = "live"
	telegramFeedbackTyping = "typing"
	telegramFeedbackOff    = "off"
)

func normalizeTelegramFeedback(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", telegramFeedbackLive:
		return telegramFeedbackLive, nil
	case telegramFeedbackTyping:
		return telegramFeedbackTyping, nil
	case telegramFeedbackOff:
		return telegramFeedbackOff, nil
	default:
		return "", errors.New("response_feedback must be live, typing, or off")
	}
}

type TelegramConnectionConfig struct {
	ConnectionID     int64  `json:"connection_id"`
	WebhookKey       string `json:"-"`
	WebhookSecret    string `json:"-"`
	WebhookURL       string `json:"webhook_url"`
	BotID            string `json:"bot_id"`
	BotUsername      string `json:"bot_username"`
	OriginalBotName  string `json:"original_bot_name,omitempty"`
	AutoNameEnabled  bool   `json:"auto_name_enabled"`
	SyncedAgentID    int64  `json:"synced_agent_id,omitempty"`
	SyncedBotName    string `json:"synced_bot_name,omitempty"`
	NameSyncError    string `json:"name_sync_error,omitempty"`
	ResponseFeedback string `json:"response_feedback"`
	CreatedByUser    int64  `json:"-"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
}

type TelegramBinding struct {
	ID                string  `json:"id"`
	ConnectionID      int64   `json:"connection_id"`
	ProjectID         string  `json:"project_id"`
	ConversationID    string  `json:"conversation_id"`
	ConversationTitle string  `json:"conversation_title,omitempty"`
	Audience          string  `json:"audience,omitempty"`
	ChatID            string  `json:"chat_id"`
	ChatType          string  `json:"chat_type,omitempty"`
	ChatTitle         string  `json:"chat_title,omitempty"`
	ChatUsername      string  `json:"chat_username,omitempty"`
	RequireMention    bool    `json:"require_mention"`
	AccessMode        string  `json:"access_mode"`
	AllowedUserIDs    []int64 `json:"allowed_user_ids"`
	CreatedByUser     int64   `json:"-"`
	CreatedAt         string  `json:"created_at"`
	UpdatedAt         string  `json:"updated_at"`
}

type TelegramMessageLink struct {
	BindingID         string
	MessageID         int64
	TelegramMessageID int64
}

type TelegramActionToken struct {
	Token     string
	BindingID string
	MessageID int64
	ActionID  string
	ExpiresAt time.Time
}

func randomTelegramSecret(bytes int) (string, error) {
	if bytes <= 0 {
		bytes = 24
	}
	raw := make([]byte, bytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func encodeInt64s(values []int64) string {
	if values == nil {
		values = []int64{}
	}
	raw, _ := json.Marshal(values)
	return string(raw)
}

func decodeInt64s(raw string) []int64 {
	out := []int64{}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func normalizeTelegramUserIDs(values []int64) []int64 {
	seen := map[int64]bool{}
	out := make([]int64, 0, len(values))
	for _, id := range values {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func (s *store) GetTelegramConnection(connectionID int64) (*TelegramConnectionConfig, error) {
	var cfg TelegramConnectionConfig
	err := s.db.QueryRow(`
		SELECT connection_id,webhook_key,webhook_secret,webhook_url,bot_id,bot_username,
		       original_bot_name,auto_name_enabled,synced_agent_id,synced_bot_name,name_sync_error,response_feedback,
		       created_by_user_id,created_at,updated_at
		FROM telegram_connections WHERE connection_id=?`, connectionID).Scan(
		&cfg.ConnectionID, &cfg.WebhookKey, &cfg.WebhookSecret, &cfg.WebhookURL,
		&cfg.BotID, &cfg.BotUsername, &cfg.OriginalBotName, &cfg.AutoNameEnabled,
		&cfg.SyncedAgentID, &cfg.SyncedBotName, &cfg.NameSyncError,
		&cfg.ResponseFeedback,
		&cfg.CreatedByUser, &cfg.CreatedAt, &cfg.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (s *store) GetTelegramConnectionByWebhookKey(key string) (*TelegramConnectionConfig, error) {
	var cfg TelegramConnectionConfig
	err := s.db.QueryRow(`
		SELECT connection_id,webhook_key,webhook_secret,webhook_url,bot_id,bot_username,
		       original_bot_name,auto_name_enabled,synced_agent_id,synced_bot_name,name_sync_error,response_feedback,
		       created_by_user_id,created_at,updated_at
		FROM telegram_connections WHERE webhook_key=?`, key).Scan(
		&cfg.ConnectionID, &cfg.WebhookKey, &cfg.WebhookSecret, &cfg.WebhookURL,
		&cfg.BotID, &cfg.BotUsername, &cfg.OriginalBotName, &cfg.AutoNameEnabled,
		&cfg.SyncedAgentID, &cfg.SyncedBotName, &cfg.NameSyncError,
		&cfg.ResponseFeedback,
		&cfg.CreatedByUser, &cfg.CreatedAt, &cfg.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (s *store) UpsertTelegramConnection(cfg TelegramConnectionConfig) error {
	_, err := s.db.Exec(`
		INSERT INTO telegram_connections
		(connection_id,webhook_key,webhook_secret,webhook_url,bot_id,bot_username,original_bot_name,
		 auto_name_enabled,synced_agent_id,synced_bot_name,name_sync_error,response_feedback,created_by_user_id,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,CURRENT_TIMESTAMP)
		ON CONFLICT(connection_id) DO UPDATE SET
			webhook_key=excluded.webhook_key,
			webhook_secret=excluded.webhook_secret,
			webhook_url=excluded.webhook_url,
			bot_id=excluded.bot_id,
			bot_username=excluded.bot_username,
			original_bot_name=CASE WHEN telegram_connections.original_bot_name='' THEN excluded.original_bot_name ELSE telegram_connections.original_bot_name END,
			auto_name_enabled=excluded.auto_name_enabled,
			synced_agent_id=excluded.synced_agent_id,
			synced_bot_name=excluded.synced_bot_name,
			name_sync_error=excluded.name_sync_error,
			response_feedback=excluded.response_feedback,
			updated_at=CURRENT_TIMESTAMP`,
		cfg.ConnectionID, cfg.WebhookKey, cfg.WebhookSecret, cfg.WebhookURL,
		cfg.BotID, cfg.BotUsername, cfg.OriginalBotName, cfg.AutoNameEnabled,
		cfg.SyncedAgentID, cfg.SyncedBotName, cfg.NameSyncError, cfg.ResponseFeedback, cfg.CreatedByUser)
	return err
}

func (s *store) SetTelegramAutoName(connectionID int64, enabled bool) error {
	_, err := s.db.Exec(`UPDATE telegram_connections SET auto_name_enabled=?,updated_at=CURRENT_TIMESTAMP WHERE connection_id=?`, enabled, connectionID)
	return err
}

func (s *store) SetTelegramResponseFeedback(connectionID int64, mode string) error {
	_, err := s.db.Exec(`UPDATE telegram_connections SET response_feedback=?,updated_at=CURRENT_TIMESTAMP WHERE connection_id=?`, mode, connectionID)
	return err
}

func (s *store) SetTelegramOriginalName(connectionID int64, name string) error {
	_, err := s.db.Exec(`UPDATE telegram_connections
		SET original_bot_name=CASE WHEN original_bot_name='' THEN ? ELSE original_bot_name END,
		    updated_at=CURRENT_TIMESTAMP WHERE connection_id=?`, name, connectionID)
	return err
}

func (s *store) SetTelegramNameState(connectionID, agentID int64, name, syncError string) error {
	_, err := s.db.Exec(`UPDATE telegram_connections
		SET synced_agent_id=?,synced_bot_name=?,name_sync_error=?,updated_at=CURRENT_TIMESTAMP
		WHERE connection_id=?`, agentID, name, syncError, connectionID)
	return err
}

func (s *store) TelegramRoutedAgentIDs(connectionID int64) ([]int64, error) {
	rows, err := s.db.Query(`
		SELECT DISTINCT agent_id FROM (
			SELECT default_agent_id AS agent_id
			FROM transport_intake_policies
			WHERE transport=? AND connection_id=?
			UNION ALL
			SELECT c.lead_agent_id AS agent_id
			FROM telegram_bindings b
			JOIN conversations c ON c.id=b.conversation_id
			WHERE b.connection_id=? AND c.archived_at IS NULL
			UNION ALL
			SELECT CASE WHEN i.conversation_id='' THEN i.default_agent_id ELSE c.lead_agent_id END AS agent_id
			FROM transport_invites i
			LEFT JOIN conversations c ON c.id=i.conversation_id AND c.archived_at IS NULL
			WHERE i.transport=? AND i.connection_id=? AND i.used_at IS NULL AND i.expires_at>CURRENT_TIMESTAMP
		) WHERE agent_id>0 ORDER BY agent_id`, telegramTransport, connectionID, connectionID,
		telegramTransport, connectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *store) CreateTelegramBinding(binding TelegramBinding) (*TelegramBinding, error) {
	if binding.AccessMode == "" {
		binding.AccessMode = "manual"
	}
	_, err := s.db.Exec(`
		INSERT INTO telegram_bindings
		(id,connection_id,project_id,conversation_id,chat_id,allowed_user_ids_json,created_by_user_id,
		 chat_type,chat_title,chat_username,require_mention,access_mode)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, binding.ID, binding.ConnectionID, binding.ProjectID,
		binding.ConversationID, binding.ChatID, encodeInt64s(binding.AllowedUserIDs), binding.CreatedByUser,
		binding.ChatType, binding.ChatTitle, binding.ChatUsername, binding.RequireMention, binding.AccessMode)
	if err != nil {
		return nil, err
	}
	return s.GetTelegramBinding(binding.ID)
}

func scanTelegramBinding(scanner interface{ Scan(...any) error }) (*TelegramBinding, error) {
	var binding TelegramBinding
	var allowed string
	err := scanner.Scan(&binding.ID, &binding.ConnectionID, &binding.ProjectID,
		&binding.ConversationID, &binding.ConversationTitle, &binding.Audience,
		&binding.ChatID, &allowed, &binding.ChatType, &binding.ChatTitle, &binding.ChatUsername,
		&binding.RequireMention, &binding.AccessMode, &binding.CreatedByUser, &binding.CreatedAt, &binding.UpdatedAt)
	if err != nil {
		return nil, err
	}
	binding.AllowedUserIDs = decodeInt64s(allowed)
	return &binding, nil
}

const telegramBindingColumns = `
	b.id,b.connection_id,b.project_id,b.conversation_id,c.title,c.audience,
	b.chat_id,b.allowed_user_ids_json,b.chat_type,b.chat_title,b.chat_username,
	b.require_mention,b.access_mode,b.created_by_user_id,b.created_at,b.updated_at`

func (s *store) GetTelegramBinding(id string) (*TelegramBinding, error) {
	return scanTelegramBinding(s.db.QueryRow(`SELECT `+telegramBindingColumns+`
		FROM telegram_bindings b JOIN conversations c ON c.id=b.conversation_id
		WHERE b.id=?`, id))
}

func (s *store) GetTelegramBindingByChat(connectionID int64, chatID string) (*TelegramBinding, error) {
	return scanTelegramBinding(s.db.QueryRow(`SELECT `+telegramBindingColumns+`
		FROM telegram_bindings b JOIN conversations c ON c.id=b.conversation_id
		WHERE b.connection_id=? AND b.chat_id=?`, connectionID, chatID))
}

func (s *store) ListTelegramBindings(projectID string) ([]TelegramBinding, error) {
	rows, err := s.db.Query(`SELECT `+telegramBindingColumns+`
		FROM telegram_bindings b JOIN conversations c ON c.id=b.conversation_id
		WHERE b.project_id=? ORDER BY b.created_at DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TelegramBinding{}
	for rows.Next() {
		binding, err := scanTelegramBinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *binding)
	}
	return out, rows.Err()
}

func (s *store) TelegramBindingsForConversation(conversationID string) ([]TelegramBinding, error) {
	rows, err := s.db.Query(`SELECT `+telegramBindingColumns+`
		FROM telegram_bindings b JOIN conversations c ON c.id=b.conversation_id
		WHERE b.conversation_id=? ORDER BY b.created_at`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TelegramBinding{}
	for rows.Next() {
		binding, err := scanTelegramBinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *binding)
	}
	return out, rows.Err()
}

func (s *store) DeleteTelegramBinding(projectID, id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM deliveries WHERE target=?`, "telegram:"+id); err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM telegram_bindings WHERE id=? AND project_id=?`, id, projectID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

func (s *store) ClaimTelegramUpdate(connectionID, updateID int64) (bool, error) {
	res, err := s.db.Exec(`INSERT OR IGNORE INTO telegram_updates(connection_id,update_id) VALUES (?,?)`, connectionID, updateID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *store) ReleaseTelegramUpdate(connectionID, updateID int64) {
	_, _ = s.db.Exec(`DELETE FROM telegram_updates WHERE connection_id=? AND update_id=?`, connectionID, updateID)
}

func (s *store) EnsureExternalParticipant(conversationID, identity, displayName string) error {
	_, err := s.db.Exec(`
		INSERT OR IGNORE INTO participants(conversation_id,external_identity,display_name)
		VALUES (?,?,?)`, conversationID, identity, displayName)
	return err
}

func (s *store) GetTelegramMessageLink(bindingID string, messageID int64) (*TelegramMessageLink, error) {
	var link TelegramMessageLink
	err := s.db.QueryRow(`SELECT binding_id,message_id,telegram_message_id
		FROM telegram_message_links WHERE binding_id=? AND message_id=?`, bindingID, messageID).
		Scan(&link.BindingID, &link.MessageID, &link.TelegramMessageID)
	if err != nil {
		return nil, err
	}
	return &link, nil
}

func (s *store) SaveTelegramMessageLink(bindingID string, messageID, telegramMessageID int64) error {
	_, err := s.db.Exec(`
		INSERT INTO telegram_message_links(binding_id,message_id,telegram_message_id,updated_at)
		VALUES (?,?,?,CURRENT_TIMESTAMP)
		ON CONFLICT(binding_id,message_id) DO UPDATE SET
			telegram_message_id=excluded.telegram_message_id,updated_at=CURRENT_TIMESTAMP`,
		bindingID, messageID, telegramMessageID)
	return err
}

func (s *store) EnsureTelegramActionToken(bindingID string, messageID int64, actionID string) (string, error) {
	var token string
	var expires time.Time
	err := s.db.QueryRow(`SELECT token,expires_at FROM telegram_action_tokens
		WHERE binding_id=? AND message_id=? AND action_id=?`, bindingID, messageID, actionID).Scan(&token, &expires)
	if err == nil && expires.After(time.Now().UTC()) {
		return token, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	_, _ = s.db.Exec(`DELETE FROM telegram_action_tokens
		WHERE binding_id=? AND message_id=? AND action_id=?`, bindingID, messageID, actionID)
	token, err = randomTelegramSecret(16)
	if err != nil {
		return "", err
	}
	_, err = s.db.Exec(`INSERT INTO telegram_action_tokens
		(token,binding_id,message_id,action_id,expires_at) VALUES (?,?,?,?,?)`,
		token, bindingID, messageID, actionID, time.Now().UTC().Add(30*24*time.Hour))
	return token, err
}

func (s *store) GetTelegramActionToken(token string) (*TelegramActionToken, error) {
	var action TelegramActionToken
	var used sql.NullTime
	err := s.db.QueryRow(`SELECT token,binding_id,message_id,action_id,expires_at,used_at
		FROM telegram_action_tokens WHERE token=?`, token).Scan(
		&action.Token, &action.BindingID, &action.MessageID, &action.ActionID, &action.ExpiresAt, &used)
	if err != nil {
		return nil, err
	}
	if used.Valid {
		return nil, errors.New("Telegram action already used")
	}
	if !action.ExpiresAt.After(time.Now().UTC()) {
		return nil, errors.New("Telegram action expired")
	}
	return &action, nil
}

func (s *store) MarkTelegramActionUsed(token string) {
	_, _ = s.db.Exec(`UPDATE telegram_action_tokens SET used_at=CURRENT_TIMESTAMP WHERE token=? AND used_at IS NULL`, token)
}

func (s *store) PruneTelegramState() error {
	cutoff := time.Now().UTC().Add(-7 * 24 * time.Hour)
	if _, err := s.db.Exec(`DELETE FROM telegram_command_receipts WHERE julianday(created_at)<julianday(?)`, cutoff.Format(time.RFC3339)); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM telegram_updates WHERE completed=1 AND julianday(received_at) < julianday(?)`, cutoff.Format(time.RFC3339)); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM telegram_action_tokens
		WHERE julianday(expires_at) < julianday(?) OR (used_at IS NOT NULL AND julianday(used_at) < julianday(?))`, time.Now().UTC().Format(time.RFC3339), cutoff.Format(time.RFC3339))
	return err
}

// ─── platform connection + setup HTTP ───────────────────────────────

type telegramConnectionView struct {
	ConnectionID       int64  `json:"connection_id"`
	Name               string `json:"name"`
	Status             string `json:"status"`
	ProjectID          string `json:"project_id"`
	Enabled            bool   `json:"enabled"`
	BotID              string `json:"bot_id,omitempty"`
	BotUsername        string `json:"bot_username,omitempty"`
	WebhookURL         string `json:"webhook_url,omitempty"`
	WebhookStatus      string `json:"webhook_status,omitempty"` // healthy | drifted | error
	PendingUpdateCount int64  `json:"pending_update_count,omitempty"`
	LastWebhookError   string `json:"last_webhook_error,omitempty"`
	OriginalBotName    string `json:"original_bot_name,omitempty"`
	AutoNameEnabled    bool   `json:"auto_name_enabled"`
	SyncedAgentID      int64  `json:"synced_agent_id,omitempty"`
	SyncedBotName      string `json:"synced_bot_name,omitempty"`
	NameSyncError      string `json:"name_sync_error,omitempty"`
	RoutedAgentCount   int    `json:"routed_agent_count"`
	ResponseFeedback   string `json:"response_feedback"`
}

func telegramName(name string) string {
	name = strings.TrimSpace(name)
	runes := []rune(name)
	if len(runes) > 64 {
		name = strings.TrimSpace(string(runes[:64]))
	}
	return name
}

// syncTelegramBotName changes Telegram's global bot display name only when
// every active or pending route resolves to one agent. Telegram does not offer
// a per-chat bot name, so a shared bot must retain its original identity.
func (a *App) syncTelegramBotName(app *sdk.AppCtx, connectionID int64) error {
	cfg, err := a.store.GetTelegramConnection(connectionID)
	if err != nil {
		return err
	}
	if cfg.OriginalBotName == "" {
		profile, profileErr := a.executeTelegram(app, connectionID, "get_me", map[string]any{})
		if profileErr != nil {
			_ = a.store.SetTelegramNameState(connectionID, cfg.SyncedAgentID, cfg.SyncedBotName, profileErr.Error())
			return profileErr
		}
		var me struct {
			Result struct {
				FirstName string `json:"first_name"`
			} `json:"result"`
		}
		if json.Unmarshal(profile.Data, &me) != nil || telegramName(me.Result.FirstName) == "" {
			err = errors.New("Telegram get_me returned no bot display name")
			_ = a.store.SetTelegramNameState(connectionID, cfg.SyncedAgentID, cfg.SyncedBotName, err.Error())
			return err
		}
		cfg.OriginalBotName = telegramName(me.Result.FirstName)
		if err := a.store.SetTelegramOriginalName(connectionID, cfg.OriginalBotName); err != nil {
			return err
		}
	}
	agentIDs, err := a.store.TelegramRoutedAgentIDs(connectionID)
	if err != nil {
		_ = a.store.SetTelegramNameState(connectionID, cfg.SyncedAgentID, cfg.SyncedBotName, err.Error())
		return err
	}
	targetName := telegramName(cfg.OriginalBotName)
	targetAgentID := int64(0)
	if cfg.AutoNameEnabled && len(agentIDs) == 1 {
		agent, agentErr := app.PlatformAPI().GetAgent(agentIDs[0])
		if agentErr != nil || agent == nil {
			if agentErr == nil {
				agentErr = errors.New("agent not found")
			}
			err = fmt.Errorf("read sole routed agent: %w", agentErr)
			_ = a.store.SetTelegramNameState(connectionID, cfg.SyncedAgentID, cfg.SyncedBotName, err.Error())
			return err
		}
		targetName = telegramName(agent.Name)
		if targetName == "" {
			err = errors.New("sole routed agent has no display name")
			_ = a.store.SetTelegramNameState(connectionID, cfg.SyncedAgentID, cfg.SyncedBotName, err.Error())
			return err
		}
		targetAgentID = agent.ID
	}
	if targetName == "" {
		err = errors.New("Telegram bot's original display name is unavailable")
		_ = a.store.SetTelegramNameState(connectionID, cfg.SyncedAgentID, cfg.SyncedBotName, err.Error())
		return err
	}
	if cfg.NameSyncError == "" && cfg.SyncedAgentID == targetAgentID &&
		((targetAgentID == 0 && cfg.SyncedBotName == "") || cfg.SyncedBotName == targetName) {
		return nil
	}
	if _, err := a.executeTelegram(app, connectionID, "set_my_name", map[string]any{"name": targetName}); err != nil {
		_ = a.store.SetTelegramNameState(connectionID, cfg.SyncedAgentID, cfg.SyncedBotName, err.Error())
		return err
	}
	storedName := targetName
	if targetAgentID == 0 {
		storedName = ""
	}
	return a.store.SetTelegramNameState(connectionID, targetAgentID, storedName, "")
}

func (a *App) syncTelegramBotNameBestEffort(app *sdk.AppCtx, connectionID int64) {
	if err := a.syncTelegramBotName(app, connectionID); err != nil && app != nil {
		app.Logger().Warn("Telegram bot name sync failed", "connection_id", connectionID, "err", err)
	}
}

func (a *App) telegramConnectionView(app *sdk.AppCtx, conn sdk.PlatformConnection, cfg *TelegramConnectionConfig) telegramConnectionView {
	view := telegramConnectionView{ConnectionID: conn.ID, Name: conn.Name, Status: conn.Status, ProjectID: conn.ProjectID}
	if cfg == nil {
		return view
	}
	view.Enabled = true
	view.BotID = cfg.BotID
	view.BotUsername = cfg.BotUsername
	view.WebhookURL = cfg.WebhookURL
	view.OriginalBotName = cfg.OriginalBotName
	view.AutoNameEnabled = cfg.AutoNameEnabled
	view.SyncedAgentID = cfg.SyncedAgentID
	view.SyncedBotName = cfg.SyncedBotName
	view.NameSyncError = cfg.NameSyncError
	view.ResponseFeedback = cfg.ResponseFeedback
	if ids, err := a.store.TelegramRoutedAgentIDs(conn.ID); err == nil {
		view.RoutedAgentCount = len(ids)
	}
	view.WebhookStatus, view.PendingUpdateCount, view.LastWebhookError = a.telegramWebhookHealth(app, cfg)
	return view
}

func (a *App) boundTelegramConnections(app *sdk.AppCtx, projectID string) ([]sdk.PlatformConnection, error) {
	if app == nil || app.PlatformAPI() == nil {
		return nil, errors.New("platform unavailable")
	}
	out := []sdk.PlatformConnection{}
	seen := map[int64]bool{}
	for _, bound := range app.IntegrationsFor(telegramIntegrationRole) {
		if bound == nil || bound.ConnectionID <= 0 || seen[bound.ConnectionID] {
			continue
		}
		seen[bound.ConnectionID] = true
		conn, err := app.PlatformAPI().GetConnection(bound.ConnectionID)
		if err != nil || conn == nil {
			continue
		}
		if conn.AppSlug != "telegram" || conn.Status != "active" {
			continue
		}
		if conn.ProjectID != "" && conn.ProjectID != projectID {
			continue
		}
		out = append(out, *conn)
	}
	return out, nil
}

func (a *App) boundTelegramConnection(app *sdk.AppCtx, projectID string, connectionID int64) (*sdk.PlatformConnection, error) {
	if app == nil || app.PlatformAPI() == nil {
		return nil, errors.New("platform unavailable")
	}
	for _, bound := range app.IntegrationsFor(telegramIntegrationRole) {
		if bound == nil || bound.ConnectionID != connectionID {
			continue
		}
		conn, err := app.PlatformAPI().GetConnection(connectionID)
		if err != nil {
			return nil, err
		}
		if conn != nil && conn.AppSlug == "telegram" && conn.Status == "active" && (conn.ProjectID == "" || conn.ProjectID == projectID) {
			return conn, nil
		}
		break
	}
	return nil, errors.New("Telegram connection is not active and bound to Conversations in this project")
}

func (a *App) executeTelegram(app *sdk.AppCtx, connectionID int64, tool string, input map[string]any) (*sdk.ExecuteResult, error) {
	if app == nil || app.PlatformAPI() == nil {
		return nil, errors.New("Telegram integration is unavailable")
	}
	result, err := app.PlatformAPI().ExecuteIntegrationTool(connectionID, tool, input)
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.New("Telegram integration returned no result")
	}
	if !result.Success || result.Status < 200 || result.Status >= 300 {
		message := strings.TrimSpace(string(result.Data))
		if len(message) > 512 {
			message = message[:512]
		}
		return nil, fmt.Errorf("Telegram integration returned %d: %s", result.Status, message)
	}
	var envelope struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if len(result.Data) != 0 && json.Unmarshal(result.Data, &envelope) == nil && !envelope.OK {
		if envelope.Description == "" {
			envelope.Description = "Telegram rejected the request"
		}
		return nil, errors.New(envelope.Description)
	}
	return result, nil
}

func telegramPublicURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" {
		return "", errors.New("a public server URL is required before enabling Telegram")
	}
	if parsed.Scheme != "https" {
		if parsed.Scheme != "http" || (parsed.Hostname() != "localhost" && parsed.Hostname() != "127.0.0.1") {
			return "", errors.New("Telegram requires a public HTTPS server URL")
		}
	}
	return raw, nil
}

func (a *App) handleTelegramConnections(w http.ResponseWriter, r *http.Request) {
	userID, projectID, identityErr := requestIdentity(r)
	if identityErr != nil {
		http.Error(w, identityErr.Error(), http.StatusUnauthorized)
		return
	}
	app := a.appCtx(r)
	switch r.Method {
	case http.MethodGet:
		connections, err := a.boundTelegramConnections(app, projectID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		out := make([]telegramConnectionView, 0, len(connections))
		for _, conn := range connections {
			view := a.telegramConnectionView(app.WithProject(projectID), conn, nil)
			if cfg, err := a.store.GetTelegramConnection(conn.ID); err == nil {
				a.syncTelegramBotNameBestEffort(app.WithProject(projectID), conn.ID)
				cfg, _ = a.store.GetTelegramConnection(conn.ID)
				view = a.telegramConnectionView(app.WithProject(projectID), conn, cfg)
			}
			out = append(out, view)
		}
		writeJSON(w, map[string]any{"connections": out})
	case http.MethodPost:
		var body struct {
			ConnectionID int64 `json:"connection_id"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&body); err != nil || body.ConnectionID <= 0 {
			http.Error(w, "connection_id required", http.StatusBadRequest)
			return
		}
		conn, err := a.boundTelegramConnection(app, projectID, body.ConnectionID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		cfg, err := a.enableTelegramConnection(app.WithProject(projectID), conn.ID, userID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		a.syncTelegramBotNameBestEffort(app.WithProject(projectID), conn.ID)
		cfg, _ = a.store.GetTelegramConnection(conn.ID)
		writeJSON(w, a.telegramConnectionView(app.WithProject(projectID), *conn, cfg))
	case http.MethodPatch:
		var body struct {
			ConnectionID     int64   `json:"connection_id"`
			AutoNameEnabled  *bool   `json:"auto_name_enabled"`
			ResponseFeedback *string `json:"response_feedback"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&body); err != nil || body.ConnectionID <= 0 || (body.AutoNameEnabled == nil && body.ResponseFeedback == nil) {
			http.Error(w, "connection_id and a setting are required", http.StatusBadRequest)
			return
		}
		conn, err := a.boundTelegramConnection(app, projectID, body.ConnectionID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		cfg, err := a.store.GetTelegramConnection(body.ConnectionID)
		if err != nil {
			http.Error(w, "Telegram bot is not active", http.StatusNotFound)
			return
		}
		feedbackMode := ""
		if body.ResponseFeedback != nil {
			feedbackMode, err = normalizeTelegramFeedback(*body.ResponseFeedback)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if body.AutoNameEnabled != nil {
			if err := a.store.SetTelegramAutoName(body.ConnectionID, *body.AutoNameEnabled); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if err := a.syncTelegramBotName(app.WithProject(projectID), body.ConnectionID); err != nil {
				_ = a.store.SetTelegramAutoName(body.ConnectionID, cfg.AutoNameEnabled)
				http.Error(w, "update Telegram bot name: "+err.Error(), http.StatusBadGateway)
				return
			}
		}
		if body.ResponseFeedback != nil {
			if err := a.store.SetTelegramResponseFeedback(body.ConnectionID, feedbackMode); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		cfg, _ = a.store.GetTelegramConnection(body.ConnectionID)
		writeJSON(w, a.telegramConnectionView(app.WithProject(projectID), *conn, cfg))
	case http.MethodDelete:
		connectionID, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("id")), 10, 64)
		if err != nil || connectionID <= 0 {
			http.Error(w, "connection id required", http.StatusBadRequest)
			return
		}
		if _, err := a.boundTelegramConnection(app, projectID, connectionID); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		cfg, err := a.store.GetTelegramConnection(connectionID)
		if err != nil {
			http.Error(w, "Telegram bot is not active", http.StatusNotFound)
			return
		}
		if cfg.SyncedAgentID != 0 || cfg.SyncedBotName != "" {
			if err := a.store.SetTelegramAutoName(connectionID, false); err != nil {
				http.Error(w, "restore Telegram bot name", http.StatusInternalServerError)
				return
			}
			if err := a.syncTelegramBotName(app.WithProject(projectID), connectionID); err != nil {
				http.Error(w, "restore Telegram bot name: "+err.Error(), http.StatusBadGateway)
				return
			}
		}
		currentURL, _, _, _ := a.telegramWebhookInfo(app.WithProject(projectID), connectionID)
		if currentURL == cfg.WebhookURL {
			if _, err := a.executeTelegram(app.WithProject(projectID), connectionID, "delete_webhook", map[string]any{}); err != nil {
				http.Error(w, "remove Telegram webhook: "+err.Error(), http.StatusBadGateway)
				return
			}
		}
		tx, err := a.store.db.Begin()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer tx.Rollback()
		if _, err = tx.Exec(`DELETE FROM transport_intake_policies WHERE transport=? AND connection_id=?`, telegramTransport, connectionID); err == nil {
			_, err = tx.Exec(`DELETE FROM transport_access_requests WHERE transport=? AND connection_id=?`, telegramTransport, connectionID)
		}
		if err == nil {
			_, err = tx.Exec(`DELETE FROM transport_invites WHERE transport=? AND connection_id=?`, telegramTransport, connectionID)
		}
		if err == nil {
			_, err = tx.Exec(`DELETE FROM deliveries WHERE target IN (
				SELECT 'telegram:' || id FROM telegram_bindings WHERE connection_id=?)`, connectionID)
		}
		if err == nil {
			_, err = tx.Exec(`DELETE FROM telegram_connections WHERE connection_id=?`, connectionID)
		}
		if err != nil {
			http.Error(w, "disable Telegram bot", http.StatusInternalServerError)
			return
		}
		if err := tx.Commit(); err != nil {
			http.Error(w, "disable Telegram bot", http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"disabled": true})
	default:
		http.Error(w, "GET, POST, PATCH or DELETE", http.StatusMethodNotAllowed)
	}
}

func (a *App) telegramWebhookInfo(app *sdk.AppCtx, connectionID int64) (string, int64, string, error) {
	result, err := a.executeTelegram(app, connectionID, "get_webhook_info", map[string]any{})
	if err != nil {
		return "", 0, "", err
	}
	var envelope struct {
		Result struct {
			URL                string `json:"url"`
			PendingUpdateCount int64  `json:"pending_update_count"`
			LastErrorMessage   string `json:"last_error_message"`
		} `json:"result"`
	}
	if err := json.Unmarshal(result.Data, &envelope); err != nil {
		return "", 0, "", err
	}
	return envelope.Result.URL, envelope.Result.PendingUpdateCount, strings.TrimSpace(envelope.Result.LastErrorMessage), nil
}

func (a *App) telegramWebhookHealth(app *sdk.AppCtx, cfg *TelegramConnectionConfig) (string, int64, string) {
	currentURL, pending, lastError, err := a.telegramWebhookInfo(app, cfg.ConnectionID)
	if err != nil {
		return "error", 0, err.Error()
	}
	if currentURL != cfg.WebhookURL {
		return "drifted", pending, lastError
	}
	return "healthy", pending, lastError
}

func (a *App) enableTelegramConnection(app *sdk.AppCtx, connectionID, userID int64) (*TelegramConnectionConfig, error) {
	identity, err := app.PlatformAPI().WhoAmI()
	if err != nil || identity == nil {
		return nil, errors.New("could not read the Conversations install identity")
	}
	publicURL, err := telegramPublicURL(identity.PublicURL)
	if err != nil {
		return nil, err
	}
	cfg, getErr := a.store.GetTelegramConnection(connectionID)
	if getErr != nil && !errors.Is(getErr, sql.ErrNoRows) {
		return nil, getErr
	}
	if cfg == nil {
		key, err := randomTelegramSecret(18)
		if err != nil {
			return nil, err
		}
		secret, err := randomTelegramSecret(32)
		if err != nil {
			return nil, err
		}
		cfg = &TelegramConnectionConfig{ConnectionID: connectionID, WebhookKey: key, WebhookSecret: secret, ResponseFeedback: telegramFeedbackLive, CreatedByUser: userID}
	}
	if cfg.ResponseFeedback == "" {
		cfg.ResponseFeedback = telegramFeedbackLive
	}
	cfg.WebhookURL = publicURL + "/api/apps/conversations/telegram-webhook/" + url.PathEscape(cfg.WebhookKey)
	profile, err := a.executeTelegram(app, connectionID, "get_me", map[string]any{})
	if err != nil {
		return nil, fmt.Errorf("verify Telegram bot: %w", err)
	}
	var me struct {
		Result struct {
			ID        json.Number `json:"id"`
			Username  string      `json:"username"`
			FirstName string      `json:"first_name"`
		} `json:"result"`
	}
	if err := json.Unmarshal(profile.Data, &me); err != nil || me.Result.ID.String() == "" {
		return nil, errors.New("Telegram get_me returned an invalid bot profile")
	}
	cfg.BotID = me.Result.ID.String()
	cfg.BotUsername = strings.TrimSpace(me.Result.Username)
	currentName := telegramName(me.Result.FirstName)
	if cfg.OriginalBotName == "" {
		cfg.OriginalBotName = currentName
	}
	if cfg.SyncedBotName != "" && currentName != "" && currentName != cfg.SyncedBotName {
		cfg.SyncedAgentID = 0
		cfg.SyncedBotName = ""
		cfg.NameSyncError = ""
	}
	if getErr != nil {
		cfg.AutoNameEnabled = true
	}
	if _, err := a.executeTelegram(app, connectionID, "set_webhook", map[string]any{
		"url": cfg.WebhookURL, "secret_token": cfg.WebhookSecret,
		"allowed_updates": []string{"message", "callback_query"},
	}); err != nil {
		return nil, fmt.Errorf("set Telegram webhook: %w", err)
	}
	if err := a.store.UpsertTelegramConnection(*cfg); err != nil {
		return nil, err
	}
	return a.store.GetTelegramConnection(connectionID)
}

func (a *App) handleTelegramBindings(w http.ResponseWriter, r *http.Request) {
	userID, projectID, identityErr := requestIdentity(r)
	if identityErr != nil {
		http.Error(w, identityErr.Error(), http.StatusUnauthorized)
		return
	}
	switch r.Method {
	case http.MethodGet:
		bindings, err := a.store.ListTelegramBindings(projectID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		visible := bindings[:0]
		for _, b := range bindings {
			ok, err := a.store.UserCanAccessConversation(b.ConversationID, projectID, userID)
			if err != nil {
				http.Error(w, "authorization unavailable", 500)
				return
			}
			if ok {
				visible = append(visible, b)
			}
		}
		writeJSON(w, map[string]any{"bindings": visible})
	case http.MethodPost:
		var body struct {
			ConnectionID   int64   `json:"connection_id"`
			ConversationID string  `json:"conversation_id"`
			ChatID         string  `json:"chat_id"`
			ChatType       string  `json:"chat_type"`
			ChatTitle      string  `json:"chat_title"`
			ChatUsername   string  `json:"chat_username"`
			RequireMention bool    `json:"require_mention"`
			AllowedUserIDs []int64 `json:"allowed_user_ids"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		chatID, err := strconv.ParseInt(strings.TrimSpace(body.ChatID), 10, 64)
		if body.ConnectionID <= 0 || body.ConversationID == "" || err != nil || chatID == 0 {
			http.Error(w, "connection_id, conversation_id, and numeric chat_id are required", http.StatusBadRequest)
			return
		}
		conv, err := a.authorizeConversation(r, body.ConversationID)
		if err != nil {
			http.Error(w, "conversation not found", http.StatusNotFound)
			return
		}
		if _, err := a.boundTelegramConnection(a.appCtx(r), projectID, body.ConnectionID); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if _, err := a.store.GetTelegramConnection(body.ConnectionID); err != nil {
			http.Error(w, "enable the Telegram bot webhook before binding a chat", http.StatusConflict)
			return
		}
		allowed := normalizeTelegramUserIDs(body.AllowedUserIDs)
		if conv.Audience == "operator" && len(allowed) == 0 {
			if chatID > 0 {
				allowed = []int64{chatID}
			} else {
				http.Error(w, "operator group chats require at least one allowed Telegram user id", http.StatusBadRequest)
				return
			}
		}
		id, err := randomTelegramSecret(12)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		binding, err := a.store.CreateTelegramBinding(TelegramBinding{
			ID: "tgb-" + id, ConnectionID: body.ConnectionID, ProjectID: projectID,
			ConversationID: conv.ID, ChatID: strconv.FormatInt(chatID, 10),
			ChatType: strings.TrimSpace(body.ChatType), ChatTitle: strings.TrimSpace(body.ChatTitle),
			ChatUsername:   strings.TrimPrefix(strings.TrimSpace(body.ChatUsername), "@"),
			RequireMention: body.RequireMention, AccessMode: "manual",
			AllowedUserIDs: allowed, CreatedByUser: userID,
		})
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				http.Error(w, "this Telegram chat is already bound", http.StatusConflict)
			} else {
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
			return
		}
		a.syncTelegramBotNameBestEffort(a.appCtx(r).WithProject(projectID), body.ConnectionID)
		writeJSON(w, binding)
	case http.MethodDelete:
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		binding, err := a.store.GetTelegramBinding(id)
		if err != nil || binding.ProjectID != projectID {
			http.Error(w, "Telegram binding not found", http.StatusNotFound)
			return
		}
		if _, err := a.authorizeConversation(r, binding.ConversationID); err != nil {
			http.Error(w, "Telegram binding not found", http.StatusNotFound)
			return
		}
		if err := a.store.DeleteTelegramBinding(projectID, id); err != nil {
			http.Error(w, "Telegram binding not found", http.StatusNotFound)
			return
		}
		a.syncTelegramBotNameBestEffort(a.appCtx(r).WithProject(projectID), binding.ConnectionID)
		writeJSON(w, map[string]any{"deleted": true})
	default:
		http.Error(w, "GET, POST or DELETE", http.StatusMethodNotAllowed)
	}
}

// ─── inbound webhook ────────────────────────────────────────────────

type telegramUpdate struct {
	UpdateID      int64                  `json:"update_id"`
	Message       *telegramMessage       `json:"message"`
	CallbackQuery *telegramCallbackQuery `json:"callback_query"`
}

type telegramMessage struct {
	MessageID      int64            `json:"message_id"`
	From           telegramUser     `json:"from"`
	Chat           telegramChat     `json:"chat"`
	Text           string           `json:"text"`
	Caption        string           `json:"caption"`
	ReplyToMessage *telegramMessage `json:"reply_to_message,omitempty"`
}

type telegramCallbackQuery struct {
	ID      string           `json:"id"`
	From    telegramUser     `json:"from"`
	Message *telegramMessage `json:"message"`
	Data    string           `json:"data"`
}

type telegramUser struct {
	ID        int64  `json:"id"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
}

type telegramChat struct {
	ID        int64  `json:"id"`
	Type      string `json:"type"`
	Title     string `json:"title"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
}

func telegramDisplayName(user telegramUser) string {
	name := strings.TrimSpace(strings.TrimSpace(user.FirstName) + " " + strings.TrimSpace(user.LastName))
	if name == "" && user.Username != "" {
		name = "@" + strings.TrimPrefix(user.Username, "@")
	}
	if name == "" {
		name = "Telegram user " + strconv.FormatInt(user.ID, 10)
	}
	return name
}

func telegramChatDisplayName(chat telegramChat, user telegramUser) string {
	if title := strings.TrimSpace(chat.Title); title != "" {
		return title
	}
	name := strings.TrimSpace(strings.TrimSpace(chat.FirstName) + " " + strings.TrimSpace(chat.LastName))
	if name != "" {
		return name
	}
	return telegramDisplayName(user)
}

func telegramSenderAllowed(binding *TelegramBinding, userID int64) bool {
	if binding == nil || userID <= 0 {
		return false
	}
	// Pairing and invitation approve a Telegram group as a room. Once the
	// operator approves that room, its members may address the bot there; the
	// mention gate still prevents ambient group chatter from entering it.
	if binding.ChatType != "" && binding.ChatType != "private" && len(binding.AllowedUserIDs) == 0 &&
		(binding.AccessMode == "pairing" || binding.AccessMode == "invite") {
		return true
	}
	if binding.Audience == "public" && len(binding.AllowedUserIDs) == 0 {
		return true
	}
	for _, allowed := range binding.AllowedUserIDs {
		if allowed == userID {
			return true
		}
	}
	return false
}

func (a *App) handleTelegramWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	key := strings.Trim(strings.TrimPrefix(r.URL.Path, "/telegram-webhook/"), "/")
	if key == "" || strings.Contains(key, "/") {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	cfg, err := a.store.GetTelegramConnectionByWebhookKey(key)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	provided := r.Header.Get("X-Telegram-Bot-Api-Secret-Token")
	if subtle.ConstantTimeCompare([]byte(provided), []byte(cfg.WebhookSecret)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var update telegramUpdate
	if err := json.NewDecoder(r.Body).Decode(&update); err != nil || update.UpdateID <= 0 {
		http.Error(w, "invalid Telegram update", http.StatusBadRequest)
		return
	}
	claim, completed, err := a.store.ClaimTelegramProcessing(cfg.ConnectionID, update.UpdateID)
	if err != nil {
		http.Error(w, "could not claim Telegram update", http.StatusInternalServerError)
		return
	}
	if completed {
		writeJSON(w, map[string]any{"ok": true, "duplicate": true})
		return
	}
	if claim == "" {
		http.Error(w, "Telegram update is still processing; retry", http.StatusServiceUnavailable)
		return
	}
	stopLease := a.maintainTelegramLease(cfg.ConnectionID, update.UpdateID, claim)
	defer stopLease()
	if err := a.processTelegramUpdate(cfg, update); err != nil {
		_, _ = a.store.db.Exec(`UPDATE telegram_updates SET lease_until=0,lease_token='' WHERE connection_id=? AND update_id=? AND lease_token=?`, cfg.ConnectionID, update.UpdateID, claim)
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	res, err := a.store.db.Exec(`UPDATE telegram_updates SET completed=1,lease_until=0,lease_token='' WHERE connection_id=? AND update_id=? AND lease_token=?`, cfg.ConnectionID, update.UpdateID, claim)
	if err != nil {
		http.Error(w, "could not record completion", 500)
		return
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		http.Error(w, "Telegram update completion lost its lease; retry", 503)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (a *App) processTelegramUpdate(cfg *TelegramConnectionConfig, update telegramUpdate) error {
	switch {
	case update.CallbackQuery != nil:
		return a.processTelegramCallback(cfg, *update.CallbackQuery)
	case update.Message != nil:
		return a.processTelegramMessage(cfg, update.UpdateID, *update.Message)
	default:
		return nil
	}
}

func (a *App) processTelegramMessage(cfg *TelegramConnectionConfig, updateID int64, incoming telegramMessage) error {
	if telegramCommandForOtherBot(cfg, incoming.Text) {
		return nil
	}
	binding, err := a.store.GetTelegramBindingByChat(cfg.ConnectionID, strconv.FormatInt(incoming.Chat.ID, 10))
	if errors.Is(err, sql.ErrNoRows) {
		return a.processUnknownTelegramMessage(cfg, updateID, incoming)
	}
	if err != nil {
		return err
	}
	if _, err := a.boundTelegramConnection(mountedCtx, binding.ProjectID, cfg.ConnectionID); err != nil {
		return nil
	}
	if !telegramSenderAllowed(binding, incoming.From.ID) {
		return nil
	}
	if handled, err := a.processTelegramCommand(cfg, binding, incoming, updateID); handled || err != nil {
		return err
	}
	if binding.RequireMention && incoming.Chat.Type != "private" && !telegramMessageAddressesBot(cfg, incoming) {
		return nil
	}
	return a.processBoundTelegramMessage(cfg, binding, updateID, incoming)
}

func (a *App) processBoundTelegramMessage(cfg *TelegramConnectionConfig, binding *TelegramBinding, updateID int64, incoming telegramMessage) error {
	content := strings.TrimSpace(incoming.Text)
	if content == "" {
		content = strings.TrimSpace(incoming.Caption)
	}
	if content == "" {
		return a.sendTelegramSystem(mountedCtx, cfg.ConnectionID, binding.ChatID, "This conversation accepts text and captions. Please describe the attachment in a message.")
	}
	conv, err := a.store.GetConversation(binding.ConversationID)
	if err != nil || conv.ProjectID != binding.ProjectID {
		return errors.New("Telegram conversation binding is invalid")
	}
	externalID := fmt.Sprintf("telegram:%d:%d", cfg.ConnectionID, incoming.From.ID)
	if err := a.store.EnsureExternalParticipant(conv.ID, externalID, telegramDisplayName(incoming.From)); err != nil {
		return err
	}
	app := mountedCtx
	if app != nil {
		app = app.WithProject(binding.ProjectID)
	}
	targets, routeErr := a.resolveAgentTargetsFromText(app, conv, content, nil)
	if routeErr != nil {
		return routeErr
	}
	if a.telegramFeedback != nil {
		a.telegramFeedback.Start(app, cfg, binding)
	}
	msg, inserted, err := a.appendAndDeliver(app, conv, &Message{
		ConversationID: conv.ID,
		Role:           "user",
		Content:        content,
		ExternalSender: externalID,
		ClientID:       fmt.Sprintf("telegram:%d:%d", cfg.ConnectionID, updateID),
		Metadata: map[string]any{
			"transport": "telegram", "telegram_connection_id": cfg.ConnectionID,
			"telegram_chat_id": incoming.Chat.ID, "telegram_message_id": incoming.MessageID,
			"telegram_user_id": incoming.From.ID, "telegram_username": incoming.From.Username,
			"target_agent_ids": targets,
		},
	})
	if err != nil {
		if a.telegramFeedback != nil {
			a.telegramFeedback.CompleteBinding(binding.ID)
		}
		return err
	}
	if !inserted && a.telegramFeedback != nil {
		a.telegramFeedback.CompleteBinding(binding.ID)
	}
	_ = msg
	return nil
}

func (a *App) processTelegramCallback(cfg *TelegramConnectionConfig, callback telegramCallbackQuery) error {
	if callback.Message == nil {
		return nil
	}
	binding, err := a.store.GetTelegramBindingByChat(cfg.ConnectionID, strconv.FormatInt(callback.Message.Chat.ID, 10))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := a.boundTelegramConnection(mountedCtx, binding.ProjectID, cfg.ConnectionID); err != nil {
		return nil
	}
	if !telegramSenderAllowed(binding, callback.From.ID) {
		return nil
	}
	tokenText, ok := strings.CutPrefix(strings.TrimSpace(callback.Data), "cv:")
	if !ok || tokenText == "" {
		return nil
	}
	action, err := a.store.GetTelegramActionToken(tokenText)
	if err != nil || action.BindingID != binding.ID {
		a.answerTelegramCallback(cfg.ConnectionID, callback.ID, "This action is no longer available")
		return nil
	}
	link, err := a.store.GetTelegramMessageLink(binding.ID, action.MessageID)
	if err != nil || link.TelegramMessageID != callback.Message.MessageID {
		return nil
	}
	msg, err := a.store.GetMessage(action.MessageID)
	if err != nil || msg.ConversationID != binding.ConversationID {
		return nil
	}
	app := mountedCtx
	if app != nil {
		app = app.WithProject(binding.ProjectID)
	}
	actor := fmt.Sprintf("telegram:%d:%d", cfg.ConnectionID, callback.From.ID)
	if _, err := a.resolveApprovalExternal(app, msg, action.ActionID, "", actor); err != nil {
		a.answerTelegramCallback(cfg.ConnectionID, callback.ID, err.Error())
		return nil
	}
	a.store.MarkTelegramActionUsed(tokenText)
	a.answerTelegramCallback(cfg.ConnectionID, callback.ID, "Recorded: "+action.ActionID)
	return nil
}

func (a *App) answerTelegramCallback(connectionID int64, callbackID, text string) {
	if strings.TrimSpace(callbackID) == "" || mountedCtx == nil {
		return
	}
	if len([]rune(text)) > 180 {
		text = string([]rune(text)[:180])
	}
	_, _ = a.executeTelegram(mountedCtx, connectionID, "answer_callback_query", map[string]any{
		"callback_query_id": callbackID, "text": text,
	})
}

// ─── outbound adapter ───────────────────────────────────────────────

type telegramAdapter struct{ app *App }

func (*telegramAdapter) ID() string { return "telegram" }

func (t *telegramAdapter) Deliver(app *sdk.AppCtx, target string, conv *Conversation, msg *Message) error {
	if t == nil || t.app == nil {
		return errors.New("Telegram adapter unavailable")
	}
	binding, err := t.app.store.GetTelegramBinding(target)
	if err != nil {
		return fmt.Errorf("Telegram binding not found: %w", err)
	}
	if binding.ConversationID != conv.ID || binding.ProjectID != conv.ProjectID {
		return errors.New("Telegram binding does not match the conversation")
	}
	if strings.HasPrefix(msg.ExternalSender, "telegram:") {
		return nil
	}
	if len(msg.Attachments) != len(pastedItems(msg)) {
		return errors.New("unsupported Telegram attachments: open the complete message in Conversations")
	}
	if app == nil {
		return errors.New("platform unavailable")
	}
	app = app.WithProject(binding.ProjectID)
	if _, err := t.app.boundTelegramConnection(app, binding.ProjectID, binding.ConnectionID); err != nil {
		return err
	}
	if t.app.telegramFeedback != nil {
		t.app.telegramFeedback.CompleteBinding(binding.ID)
	}
	plain, err := t.app.withPastedInline(context.Background(), msg)
	if err != nil {
		return err
	}
	text, markup, err := t.app.telegramRenderMessage(binding, plain)
	if err != nil {
		return err
	}
	return t.deliverParts(app, binding, msg, text, markup)
}

func telegramTextLimit(text string) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= 4096 {
		return string(runes)
	}
	return string(runes[:4093]) + "..."
}

func componentString(component Component, key string) string {
	value, _ := component.Props[key].(string)
	return strings.TrimSpace(value)
}

func approvalActions(component Component) []approvalAction {
	if typed, ok := component.Props["actions"].([]approvalAction); ok {
		return typed
	}
	raw, _ := component.Props["actions"].([]any)
	out := make([]approvalAction, 0, len(raw))
	for _, item := range raw {
		entry, _ := item.(map[string]any)
		id, _ := entry["id"].(string)
		label, _ := entry["label"].(string)
		if id == "" {
			continue
		}
		if label == "" {
			label = id
		}
		out = append(out, approvalAction{ID: id, Label: label})
	}
	return out
}

func (a *App) telegramRenderMessage(binding *TelegramBinding, msg *Message) (string, map[string]any, error) {
	text := strings.TrimSpace(msg.Content)
	var markup map[string]any
	for _, component := range msg.Components {
		switch component.Name {
		case "approval-card":
			title, body, status := componentString(component, "title"), componentString(component, "body"), componentString(component, "status")
			if status == "" {
				status = cardStatus(msg)
			}
			parts := []string{"Approval required"}
			if status != "" && status != "pending" {
				parts[0] = "Approval resolved: " + status
			}
			if title != "" {
				parts = append(parts, title)
			}
			if body != "" && body != title {
				parts = append(parts, body)
			}
			text = strings.Join(parts, "\n\n")
			if status == "pending" {
				row := []map[string]string{}
				for _, action := range approvalActions(component) {
					token, err := a.store.EnsureTelegramActionToken(binding.ID, msg.ID, action.ID)
					if err != nil {
						return "", nil, err
					}
					row = append(row, map[string]string{"text": action.Label, "callback_data": "cv:" + token})
				}
				if len(row) != 0 {
					markup = map[string]any{"inline_keyboard": [][]map[string]string{row}}
				}
			}
		case "report-card":
			title, summary := componentString(component, "title"), componentString(component, "summary")
			text = strings.TrimSpace("Report: " + title + "\n\n" + summary)
			if sections, ok := component.Props["sections"]; ok {
				raw, _ := json.Marshal(sections)
				var entries []map[string]any
				if json.Unmarshal(raw, &entries) == nil {
					for _, entry := range entries {
						for _, key := range []string{"title", "heading", "body", "text", "content"} {
							if v, ok := entry[key]; ok {
								text += "\n\n" + fmt.Sprint(v)
								delete(entry, key)
							}
						}
						if len(entry) > 0 {
							extra, _ := json.MarshalIndent(entry, "", "  ")
							text += "\n\n" + string(extra)
						}
					}
				}
			}
		case "alert-card":
			severity, alertText := componentString(component, "severity"), componentString(component, "text")
			if severity == "" {
				severity = "info"
			}
			text = strings.TrimSpace("Alert (" + severity + "): " + alertText)
		}
	}
	if text == "" {
		text = "Conversation updated"
	}
	return text, markup, nil
}

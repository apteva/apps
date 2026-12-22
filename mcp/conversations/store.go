package main

// store.go — the one message store every surface reads.
//
// The transcript, the inbox, dashboard stream, and unread counts are all
// views over `messages`. That single-store rule is what makes the
// approval round-trip trustworthy: acting on a card mutates one row and
// every surface agrees instantly.

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const appName = "conversations"

const (
	kindApproval = "approval"
	kindReport   = "report"
	kindAlert    = "alert"
	kindStatus   = "status"
)

type Conversation struct {
	ID              string `json:"id"`
	ProjectID       string `json:"project_id"`
	LeadAgentID     int64  `json:"lead_agent_id"`
	Title           string `json:"title"`
	Kind            string `json:"kind"`   // direct | room
	Origin          string `json:"origin"` // web | agent | app; transports are separate bindings
	ConversationKey string `json:"conversation_key,omitempty"`
	// Audience: "operator" (dashboard, agent topics, operator channels)
	// or "public" (end users behind a gateway). Inbox-kind tools refuse
	// public conversations.
	Audience    string    `json:"audience"`
	Directive   string    `json:"directive,omitempty"`
	ThreadID    string    `json:"thread_id,omitempty"`
	OwnerUserID int64     `json:"owner_user_id,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	// TitleSource is who named it: default, agent, operator or fixed
	// (migration 023). Agents may rename only default and agent titles.
	TitleSource string `json:"title_source,omitempty"`
	// ActivityDisplay overrides the install's activity_display for this
	// conversation: "" (follow the install), detailed or compact (migration 025).
	ActivityDisplay string `json:"activity_display,omitempty"`
}

// Component mirrors the typed cards the dashboard renders (approval-card,
// report-card, alert-card, status-card). Kept schema-compatible with
// channel-chat's shape so the dashboard's existing renderers port over.
type Component struct {
	Resource    *sdk.AppResourceRef   `json:"resource,omitempty"`
	ID          string                `json:"id,omitempty"`
	Version     int                   `json:"version,omitempty"`
	Interaction *ComponentInteraction `json:"interaction,omitempty"`
	// Workspace is the agent's request to show this app view beside the chat.
	// It is a hint: each reader's client decides, and their own choice wins.
	Workspace *ComponentWorkspace `json:"workspace,omitempty"`
	App       string              `json:"app"`
	Name      string              `json:"name"`
	Props     map[string]any      `json:"props"`
}

// ComponentWorkspace asks the host to open an app view as a workspace tab.
type ComponentWorkspace struct {
	Open  bool   `json:"open,omitempty"`
	Focus bool   `json:"focus,omitempty"`
	Title string `json:"title,omitempty"`
}

type Message struct {
	// Only trusted tool handlers set this. Provider call IDs can be reused;
	// the store scopes automatic retry identity to the input and payload.
	toolCallID string
	// Private delivery metadata. Never part of the transcript or retry identity.
	activityTrace string
	// generatedBy is the model that produced an agent message. It is stored
	// in its own column, outside the retry fingerprint: a retried send must
	// not become "a different request" because a later call used another
	// model.
	generatedBy    *ModelUse
	Revision       int64          `json:"revision,omitempty"`
	ID             int64          `json:"id"`
	ConversationID string         `json:"conversation_id"`
	Role           string         `json:"role"`
	Content        string         `json:"content"`
	AgentID        int64          `json:"agent_id,omitempty"`
	UserID         int64          `json:"user_id,omitempty"`
	ExternalSender string         `json:"external_sender,omitempty"`
	ThreadID       string         `json:"thread_id,omitempty"`
	Status         string         `json:"status"`
	Phase          string         `json:"phase"`
	ActionStatus   string         `json:"action_status,omitempty"`
	ComponentKind  string         `json:"component_kind,omitempty"`
	Severity       string         `json:"severity,omitempty"`
	InboxOnly      bool           `json:"inbox_only,omitempty"`
	Components     []Component    `json:"components"`
	Attachments    []Attachment   `json:"attachments"`
	Metadata       map[string]any `json:"metadata,omitempty"`
	ClientID       string         `json:"client_message_id,omitempty"`
	SourceApp      string         `json:"source_app,omitempty"`
	CallbackTool   string         `json:"callback_tool,omitempty"`
	QueueBehavior  string         `json:"queue_behavior,omitempty"`
	QueueState     string         `json:"queue_state,omitempty"`
	QueuePosition  int64          `json:"queue_position,omitempty"`
	// PlacedAfter is set when a queued message is released or steered: the
	// message belongs right after this id in the transcript, not at its own.
	PlacedAfter int64     `json:"placed_after,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type Attachment struct {
	FileID     int64  `json:"file_id,omitempty"`
	StorageApp string `json:"storage_app,omitempty"`
	ID         string `json:"id,omitempty"`
	Type       string `json:"type"`
	DataURL    string `json:"data_url,omitempty"`
	Name       string `json:"name,omitempty"`
	MimeType   string `json:"mime_type,omitempty"`
	Size       int64  `json:"size,omitempty"`
	Ephemeral  bool   `json:"ephemeral,omitempty"`
	File       bool   `json:"_file,omitempty"`
	Ref        string `json:"ref,omitempty"`
	// Pasted marks text the person pasted (pasted_text.go): part of the message,
	// shown as a block. Type stays "file" so older clients still offer it.
	Pasted  bool   `json:"pasted,omitempty"`
	Lines   int    `json:"lines,omitempty"`
	Preview string `json:"preview,omitempty"`
}

type store struct {
	db     *sql.DB
	outbox *sdk.EventOutbox
}

func newStore(ctx *sdk.AppCtx) *store {
	return &store{db: ctx.AppDB(), outbox: ctx.EventOutbox()}
}

func newConversationID() string {
	buf := make([]byte, 12)
	_, _ = rand.Read(buf)
	return "conv-" + hex.EncodeToString(buf)
}

// ─── conversations ───────────────────────────────────────────────────

type CreateConversationInput struct {
	ProjectID       string
	LeadAgentID     int64
	Title           string
	Origin          string // '' → web
	ConversationKey string
	OwnerUserID     int64
	// ExternalIdentity optionally adds a gateway- or transport-supplied
	// participant at creation time.
	ExternalIdentity string
	ExternalName     string
	// Audience: '' → operator. See Conversation.Audience.
	Audience  string
	Directive string
	AgentIDs  []int64
	// NoMainRouting keeps the lead agent's main thread from answering this
	// conversation; its messages always go to a chat-* thread. Set for lead
	// agents without a project (the Apteva Helper), whose main thread is not
	// a chat thread.
	NoMainRouting bool
	// TitleSource records who named it (see migration 023). Left empty, it
	// is derived from the title and origin.
	TitleSource string
}

// Title sources (migration 023). An agent may rename only the first two.
const (
	titleSourceDefault  = "default"
	titleSourceAgent    = "agent"
	titleSourceOperator = "operator"
	titleSourceFixed    = "fixed"
)

// defaultConversationTitle names a conversation nobody has named yet.
const defaultConversationTitle = "Chat"

func (s *store) CreateConversation(in CreateConversationInput) (*Conversation, error) {
	in.ProjectID = strings.TrimSpace(in.ProjectID)
	if in.ProjectID == "" {
		return nil, fmt.Errorf("project_id required")
	}
	if in.LeadAgentID == 0 && in.Origin != "app" {
		return nil, fmt.Errorf("lead_agent_id required")
	}
	if in.Origin == "" {
		in.Origin = "web"
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.TitleSource == "" {
		switch {
		case in.Origin != "agent" && (in.Title == "" || in.Title == defaultConversationTitle):
			in.TitleSource = titleSourceDefault
		case in.Origin == "web":
			in.TitleSource = titleSourceOperator
		default:
			in.TitleSource = titleSourceFixed
		}
	}
	if in.Title == "" {
		in.Title = defaultConversationTitle
	}
	if in.Audience == "" {
		in.Audience = "operator"
	}
	if in.Origin == "agent" && in.ConversationKey == "" {
		in.ConversationKey = fmt.Sprintf("topic:%d:%x", in.LeadAgentID, sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(in.Title)))))
	}
	if len(in.ConversationKey) > 512 {
		return nil, fmt.Errorf("conversation key too long")
	}
	if len([]rune(in.Title)) > 120 || len([]rune(in.Directive)) > 8000 {
		return nil, fmt.Errorf("title or directive too long")
	}
	if in.Audience != "operator" && in.Audience != "public" {
		return nil, fmt.Errorf("invalid audience")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if in.ConversationKey != "" {
		existing, lookupErr := scanConversation(tx.QueryRow(`SELECT `+conversationCols+` FROM conversations WHERE project_id=? AND conversation_key=?`, in.ProjectID, in.ConversationKey))
		if lookupErr == nil {
			var archived bool
			if err := tx.QueryRow(`SELECT archived_at IS NOT NULL FROM conversations WHERE id=?`, existing.ID).Scan(&archived); err != nil {
				return nil, err
			}
			if archived {
				return nil, fmt.Errorf("conversation key belongs to an archived conversation; unarchive it first")
			}
			if in.OwnerUserID != 0 && (existing.OwnerUserID != 0 || in.OwnerUserID < 0) && existing.OwnerUserID != in.OwnerUserID {
				var count int
				if err := tx.QueryRow(`SELECT COUNT(*) FROM participants WHERE conversation_id=? AND user_id=?`, existing.ID, in.OwnerUserID).Scan(&count); err != nil {
					return nil, err
				}
				if count == 0 {
					return nil, fmt.Errorf("conversation not found")
				}
			}
			return existing, nil
		}
		if lookupErr != sql.ErrNoRows {
			return nil, lookupErr
		}
	}
	id, err := insertConversationTx(tx, in)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetConversation(id)
}

func insertConversationTx(tx *sql.Tx, in CreateConversationInput) (string, error) {
	id := newConversationID()
	_, err := tx.Exec(`INSERT INTO conversations(id,project_id,lead_agent_id,title,kind,origin,conversation_key,audience,directive,owner_user_id,main_routing,title_source) VALUES(?,?,?,?,'direct',?,?,?,?,?,?,?)`, id, in.ProjectID, in.LeadAgentID, in.Title, in.Origin, in.ConversationKey, in.Audience, in.Directive, in.OwnerUserID, boolToInt(!in.NoMainRouting), in.TitleSource)
	if err != nil {
		return "", err
	}
	agents := map[int64]bool{}
	if in.LeadAgentID > 0 {
		agents[in.LeadAgentID] = true
	}
	for _, v := range in.AgentIDs {
		if v <= 0 {
			return "", fmt.Errorf("invalid agent id")
		}
		agents[v] = true
	}
	if len(agents) > 8 {
		return "", fmt.Errorf("at most 8 agents allowed")
	}
	for v := range agents {
		if _, err := tx.Exec(`INSERT INTO participants(conversation_id,agent_id) VALUES(?,?)`, id, v); err != nil {
			return "", err
		}
	}
	if len(agents) > 1 {
		if _, err := tx.Exec(`UPDATE conversations SET kind='room' WHERE id=?`, id); err != nil {
			return "", err
		}
	}
	if in.OwnerUserID != 0 {
		if _, err := tx.Exec(`INSERT INTO participants(conversation_id,user_id) VALUES(?,?)`, id, in.OwnerUserID); err != nil {
			return "", err
		}
	}
	if in.ExternalIdentity != "" {
		if _, err := tx.Exec(`INSERT INTO participants(conversation_id,external_identity,display_name) VALUES(?,?,?)`, id, in.ExternalIdentity, in.ExternalName); err != nil {
			return "", err
		}
	}
	return id, nil
}

const conversationCols = `id, project_id, lead_agent_id, title, kind, origin, conversation_key, audience, directive, thread_id, owner_user_id, created_at, updated_at, title_source, activity_display`

func scanConversation(row interface{ Scan(...any) error }) (*Conversation, error) {
	var c Conversation
	var created, updated string
	if err := row.Scan(&c.ID, &c.ProjectID, &c.LeadAgentID, &c.Title, &c.Kind, &c.Origin,
		&c.ConversationKey, &c.Audience, &c.Directive, &c.ThreadID, &c.OwnerUserID, &created, &updated, &c.TitleSource, &c.ActivityDisplay); err != nil {
		return nil, err
	}
	c.CreatedAt, _ = parseSQLiteTime(created)
	c.UpdatedAt, _ = parseSQLiteTime(updated)
	return &c, nil
}

func (s *store) GetConversation(id string) (*Conversation, error) {
	return scanConversation(s.db.QueryRow(
		`SELECT `+conversationCols+` FROM conversations WHERE id = ? AND archived_at IS NULL`, id))
}

func (s *store) ConversationByKey(projectID, key string) (*Conversation, error) {
	return scanConversation(s.db.QueryRow(
		`SELECT `+conversationCols+` FROM conversations
		 WHERE project_id = ? AND conversation_key = ? AND archived_at IS NULL`, projectID, key))
}

func (s *store) ListConversationsForAgent(projectID string, agentID int64, limit int) ([]Conversation, error) {
	return s.SearchConversationsForAgent(projectID, agentID, "", limit)
}

func (s *store) SearchConversationsForAgent(projectID string, agentID int64, query string, limit int) ([]Conversation, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`
		SELECT `+prefixCols("c.", conversationCols)+`
		FROM conversations c
		JOIN participants p ON p.conversation_id = c.id AND p.agent_id = ?
		WHERE c.project_id = ? AND c.archived_at IS NULL AND instr(lower(c.title), lower(?)) > 0
		ORDER BY c.updated_at DESC, c.id DESC LIMIT ?`, agentID, projectID, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

func (s *store) ListConversationsForUser(projectID string, userID int64, limit int) ([]Conversation, error) {
	return s.listConversationsForUser(projectID, userID, 0, false, limit)
}

// ListConversationsForUserAndAgent applies the panel's optional agent scope
// after the ordinary user/project visibility check. Participation is the
// authority here, deliberately not lead_agent_id: rooms include every agent
// participant, and a stale lead value cannot keep a removed agent visible.
func (s *store) ListConversationsForUserAndAgent(projectID string, userID, agentID int64, limit int) ([]Conversation, error) {
	return s.listConversationsForUser(projectID, userID, agentID, false, limit)
}

// ListConversationsForUserAndLeadAgent is the focused-chat projection. A
// matching lead id is not sufficient by itself: the agent must remain an
// explicit participant so a stale lead value cannot keep a removed agent's
// conversation visible.
func (s *store) ListConversationsForUserAndLeadAgent(projectID string, userID, leadAgentID int64, limit int) ([]Conversation, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`
		SELECT DISTINCT `+prefixCols("c.", conversationCols)+`
		FROM conversations c
		LEFT JOIN participants p ON p.conversation_id = c.id
		WHERE c.project_id = ? AND c.archived_at IS NULL
		  AND c.lead_agent_id = ?
		  AND EXISTS (
		      SELECT 1 FROM participants ap
		      WHERE ap.conversation_id = c.id AND ap.agent_id = ?
		  )
		  AND (c.owner_user_id = ? OR p.user_id = ? OR (c.owner_user_id = 0 AND ? > 0))
		ORDER BY c.updated_at DESC, c.id DESC LIMIT ?`,
		projectID, leadAgentID, leadAgentID, userID, userID, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

func (s *store) listConversationsForUser(projectID string, userID, agentID int64, archived bool, limit int) ([]Conversation, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	archivePredicate := "c.archived_at IS NULL"
	if archived {
		archivePredicate = "c.archived_at IS NOT NULL"
	}
	// Owner OR explicit participant. External-origin conversations have
	// owner 0 and surface to every project member through the dashboard
	// list endpoint (authz there is the platform's, not ours).
	rows, err := s.db.Query(`
		SELECT DISTINCT `+prefixCols("c.", conversationCols)+`
		FROM conversations c
		LEFT JOIN participants p ON p.conversation_id = c.id
		WHERE c.project_id = ? AND `+archivePredicate+`
		  AND (c.owner_user_id = ? OR p.user_id = ? OR (c.owner_user_id = 0 AND ? > 0))
		  AND (? = 0 OR EXISTS (
		      SELECT 1 FROM participants ap
		      WHERE ap.conversation_id = c.id AND ap.agent_id = ?
		  ))
		ORDER BY c.updated_at DESC LIMIT ?`, projectID, userID, userID, userID, agentID, agentID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// FindAgentConversationByTitle backs conversations_create's title
// idempotency: an exact (case-insensitive) title match among the
// agent's unarchived conversations, newest activity first. Nil when
// none matches — that is not an error.
func (s *store) FindAgentConversationByTitle(projectID string, agentID int64, title string) (*Conversation, error) {
	c, err := scanConversation(s.db.QueryRow(`
		SELECT DISTINCT `+prefixCols("c.", conversationCols)+`
		FROM conversations c
		JOIN participants p ON p.conversation_id = c.id
		WHERE c.project_id = ? AND c.archived_at IS NULL AND p.agent_id = ? AND lower(c.title) = lower(?)
		ORDER BY c.updated_at DESC LIMIT 1`, projectID, agentID, title))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return c, nil
}

// ConversationForAgentThread resolves the conversation that owns an opaque
// Core thread for one agent. The relationship is app data, not a platform
// thread role: room participants each have their own row, while the legacy
// conversations.thread_id fallback keeps pre-v0.14 lead-agent threads bound.
// Archived conversations remain authoritative owners until they are deleted,
// so an old live thread cannot silently become an unbound global caller.
func (s *store) ConversationForAgentThread(projectID string, agentID int64, threadID string) (*Conversation, error) {
	threadID = strings.TrimSpace(threadID)
	projectID = strings.TrimSpace(projectID)
	if agentID <= 0 || threadID == "" {
		return nil, nil
	}
	// An empty project is an agent without one (such as the Apteva Helper):
	// its conversation threads stay bound to their conversation in any project.
	conv, err := scanConversation(s.db.QueryRow(`
		SELECT `+prefixCols("c.", conversationCols)+`
		FROM conversation_agent_threads t
		JOIN conversations c ON c.id = t.conversation_id
		WHERE (? = '' OR c.project_id = ?) AND t.agent_id = ? AND t.thread_id = ?
		LIMIT 1`, projectID, projectID, agentID, threadID))
	if err == nil {
		return conv, nil
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	conv, err = scanConversation(s.db.QueryRow(`SELECT `+prefixCols("c.", conversationCols)+`
		FROM conversation_voice_sessions v JOIN conversations c ON c.id=v.conversation_id
		WHERE (?='' OR c.project_id=?) AND v.agent_id=? AND v.thread_id=? AND v.status IN ('starting','active')
		LIMIT 1`, projectID, projectID, agentID, threadID))
	if err == nil {
		return conv, nil
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	conv, err = scanConversation(s.db.QueryRow(`
		SELECT `+conversationCols+`
		FROM conversations
		WHERE project_id = ? AND lead_agent_id = ? AND thread_id = ?
		LIMIT 1`, projectID, agentID, threadID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return conv, nil
}

func (s *store) IsParticipantAgent(conversationID string, agentID int64) (bool, error) {
	var one int
	err := s.db.QueryRow(`
		SELECT 1 FROM participants WHERE conversation_id = ? AND agent_id = ?`,
		conversationID, agentID).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

func (s *store) changeAgentParticipant(id string, agent int64, remove bool) error {
	if agent <= 0 {
		return fmt.Errorf("invalid agent id")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var lead int64
	var archived bool
	if err := tx.QueryRow(`SELECT lead_agent_id,archived_at IS NOT NULL FROM conversations WHERE id=?`, id).Scan(&lead, &archived); err != nil {
		return err
	}
	if archived {
		return fmt.Errorf("conversation is archived")
	}
	if remove {
		if lead == agent {
			return fmt.Errorf("cannot remove the lead agent")
		}
		if _, err := tx.Exec(`DELETE FROM participants WHERE conversation_id=? AND agent_id=?`, id, agent); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE deliveries SET status='cancelled',lease_token='',last_error='Agent removed from conversation' WHERE target=? AND message_id IN(SELECT id FROM messages WHERE conversation_id=?) AND status IN('pending','processing')`, fmt.Sprintf("agent-inbound:%d", agent), id); err != nil {
			return err
		}
	} else {
		var count int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM participants WHERE conversation_id=? AND agent_id>0 AND agent_id!=?`, id, agent).Scan(&count); err != nil {
			return err
		}
		if count >= 8 {
			return fmt.Errorf("at most 8 agents allowed")
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO participants(conversation_id,agent_id) VALUES(?,?)`, id, agent); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE conversations SET kind=CASE WHEN (SELECT COUNT(*) FROM participants WHERE conversation_id=? AND agent_id>0)>1 THEN 'room' ELSE 'direct' END,updated_at=CURRENT_TIMESTAMP WHERE id=?`, id, id); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *store) AddAgentParticipant(id string, agent int64) error {
	return s.changeAgentParticipant(id, agent, false)
}
func (s *store) RemoveAgentParticipant(id string, agent int64) error {
	return s.changeAgentParticipant(id, agent, true)
}

func (s *store) AgentParticipants(conversationID string) ([]int64, error) {
	rows, err := s.db.Query(`
		SELECT agent_id FROM participants
		WHERE conversation_id = ? AND agent_id != 0 ORDER BY added_at, agent_id`,
		conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// getConversationAny fetches regardless of archive state — the
// unarchive path has to be able to see the row GetConversation hides.
func (s *store) getConversationAny(id string) (*Conversation, error) {
	return scanConversation(s.db.QueryRow(
		`SELECT `+conversationCols+` FROM conversations WHERE id = ?`, id))
}

// UpdateConversationTitle is a person renaming the conversation: from then
// on its agents never rename it.
func (s *store) UpdateConversationTitle(id, title string) (*Conversation, error) {
	if len([]rune(title)) > 120 {
		return nil, fmt.Errorf("title is too long")
	}
	res, err := s.db.Exec(`
		UPDATE conversations SET title = ?, title_source = 'operator', updated_at = CURRENT_TIMESTAMP WHERE id = ? AND archived_at IS NULL`,
		title, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, fmt.Errorf("conversation not found")
	}
	return s.getConversationAny(id)
}

// RenameByAgent sets a title the lead agent chose, only while nobody else
// named the conversation. The source check is in the UPDATE itself, so a
// person renaming it at the same moment always wins. renamed is false, with
// the conversation as it is, when the title was not the agent's to change.
func (s *store) RenameByAgent(id, title string) (conv *Conversation, renamed bool, err error) {
	res, err := s.db.Exec(`
		UPDATE conversations SET title = ?, title_source = 'agent', updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND archived_at IS NULL AND title_source IN ('default', 'agent') AND title <> ?`,
		title, id, title)
	if err != nil {
		return nil, false, err
	}
	n, _ := res.RowsAffected()
	conv, err = s.GetConversation(id)
	if err != nil {
		return nil, false, fmt.Errorf("conversation not found")
	}
	return conv, n > 0, nil
}

func (s *store) UpdateConversationDirective(id, directive string) (*Conversation, error) {
	if len([]rune(directive)) > 8000 {
		return nil, fmt.Errorf("directive is too long")
	}
	res, err := s.db.Exec(`UPDATE conversations SET directive=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND archived_at IS NULL`, directive, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, fmt.Errorf("conversation not found")
	}
	return s.getConversationAny(id)
}

// UpdateConversationActivityDisplay sets how this conversation shows agents'
// work; "" returns it to the install's setting.
func (s *store) UpdateConversationActivityDisplay(id, mode string) (*Conversation, error) {
	if mode != "" && mode != activityDetailed && mode != activityCompact {
		return nil, fmt.Errorf("activity_display must be detailed, compact or empty")
	}
	res, err := s.db.Exec(`UPDATE conversations SET activity_display=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND archived_at IS NULL`, mode, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, fmt.Errorf("conversation not found")
	}
	return s.getConversationAny(id)
}

func (s *store) SetConversationArchived(id string, archived bool) (*Conversation, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE conversations
		SET archived_at=CASE WHEN ? THEN CURRENT_TIMESTAMP ELSE NULL END, updated_at=CURRENT_TIMESTAMP
		WHERE id=? AND (archived_at IS NOT NULL) != ?`, archived, id, archived)
	if err != nil {
		return nil, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	conv, err := scanConversation(tx.QueryRow(`SELECT `+conversationCols+` FROM conversations WHERE id=?`, id))
	if err != nil {
		return nil, err
	}
	if archived && changed == 1 && activityConversation(conv) {
		if err := s.stageActivity(tx, conv, "conversation.closed", "", map[string]any{
			"agent_id": conv.LeadAgentID,
		}, "Conversation closed"); err != nil {
			return nil, err
		}
	}
	return conv, tx.Commit()
}

// TransferLead changes the default destination of future messages. Existing
// deliveries, thread ownership and approval callbacks stay with their agents.
func (s *store) TransferLead(id string, agentID int64) (*Conversation, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	conv, err := scanConversation(tx.QueryRow(`SELECT `+conversationCols+` FROM conversations WHERE id=? AND archived_at IS NULL`, id))
	if err != nil {
		return nil, err
	}
	if !activityConversation(conv) || agentID <= 0 {
		return nil, fmt.Errorf("transfer requires an active operator conversation and a lead agent")
	}
	if conv.LeadAgentID == agentID {
		return conv, nil
	}
	previous := conv.LeadAgentID
	conv, err = scanConversation(tx.QueryRow(`UPDATE conversations SET lead_agent_id=?2, main_routing=1,
		thread_id=COALESCE((SELECT thread_id FROM conversation_agent_threads WHERE conversation_id=?1 AND agent_id=?2),''),
		updated_at=CURRENT_TIMESTAMP
		WHERE id=?1 AND EXISTS(SELECT 1 FROM participants WHERE conversation_id=?1 AND agent_id=?2)
		AND NOT EXISTS(SELECT 1 FROM conversation_voice_sessions WHERE conversation_id=?1 AND status IN ('starting','active'))
		RETURNING `+conversationCols, id, agentID))
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("transfer requires an existing participant and no active voice session")
	}
	if err != nil {
		return nil, err
	}
	if err := s.stageActivity(tx, conv, "conversation.escalated", "", map[string]any{
		"previous_agent_id": previous, "agent_id": agentID,
	}, "Conversation transferred"); err != nil {
		return nil, err
	}
	return conv, tx.Commit()
}

func (s *store) ListArchivedForUser(projectID string, userID int64, limit int) ([]Conversation, error) {
	return s.listConversationsForUser(projectID, userID, 0, true, limit)
}

func (s *store) ListArchivedForUserAndAgent(projectID string, userID, agentID int64, limit int) ([]Conversation, error) {
	return s.listConversationsForUser(projectID, userID, agentID, true, limit)
}

// UserCanAccessConversation is the resource-level authorization check used by
// every HTTP read and mutation. The platform proxy has already established
// project membership; this narrows access to the selected project and either
// the owning user, an explicit user participant, or a project-visible system
// conversation (owner 0).
func (s *store) UserCanAccessConversation(conversationID, projectID string, userID int64) (bool, error) {
	if strings.TrimSpace(projectID) == "" || userID == 0 {
		return false, nil
	}
	var one int
	err := s.db.QueryRow(`
		SELECT 1
		FROM conversations c
		LEFT JOIN participants p ON p.conversation_id = c.id AND p.user_id = ?
		WHERE c.id = ? AND c.project_id = ?
		  AND (c.owner_user_id = ? OR p.user_id = ? OR (c.owner_user_id = 0 AND ? > 0))
		LIMIT 1`, userID, conversationID, projectID, userID, userID, userID).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// DeleteConversation removes the conversation and every dependent row.
// Children go explicitly — FK cascade depends on a pragma the SDK's DB
// open may not set.
func (s *store) DeleteConversation(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`
		DELETE FROM deliveries WHERE message_id IN
			(SELECT id FROM messages WHERE conversation_id = ?)`, id); err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM conversation_voice_sessions WHERE conversation_id = ?`,
		`DELETE FROM messages WHERE conversation_id = ?`,
		`DELETE FROM participants WHERE conversation_id = ?`,
		`DELETE FROM read_marks WHERE conversation_id = ?`,
		`DELETE FROM conversation_workspaces WHERE conversation_id = ?`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	res, err := tx.Exec(`DELETE FROM conversations WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("conversation not found")
	}
	// The delete trigger has already retired these threads. Remove the
	// bindings explicitly so a main binding cannot outlive its conversation.
	if _, err := tx.Exec(`DELETE FROM conversation_agent_threads WHERE conversation_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// ─── messages ────────────────────────────────────────────────────────

// AppendMessage inserts a message. When ClientID is set and a row with
// the same (conversation, client id) exists, the existing row is
// returned with inserted=false — idempotent sends survive retries and
// remounts.
func (s *store) AppendMessage(m *Message) (*Message, error) {
	msg, _, err := s.AppendMessageIdempotent(m)
	return msg, err
}

func (s *store) AppendMessageIdempotent(m *Message) (*Message, bool, error) {
	return s.AppendMessageWithDeliveries(m, nil)
}

func normalizeMessage(m *Message) {
	if m.Status == "" {
		m.Status = "final"
	}
	if m.Phase == "" {
		m.Phase = "final"
	}
	if m.ComponentKind == kindApproval && m.ActionStatus == "" {
		m.ActionStatus = "pending"
	}
	if m.Components == nil {
		m.Components = []Component{}
	}
	if m.Attachments == nil {
		m.Attachments = []Attachment{}
	}
	if m.Metadata == nil {
		m.Metadata = map[string]any{}
	}
	if m.QueueBehavior == "" {
		m.QueueBehavior = "legacy"
	}
	if m.QueueState == "" {
		m.QueueState = "released"
	}
}

// AppendMessageWithDeliveries commits the durable message and every initial
// outbox row in one transaction. There is therefore no state in which a
// message exists but a crash recovery scan has nothing to replay.
func (s *store) AppendMessageWithDeliveries(m *Message, targets []string) (*Message, bool, error) {
	// Do not turn a generated key into an explicit key if a caller retries
	// using the same Message value.
	requestMessage := *m
	m = &requestMessage
	normalizeMessage(m)
	for _, item := range m.Attachments {
		if item.ID != "" {
			var meta string
			var owner int64
			var linked bool
			err := s.db.QueryRow(`SELECT metadata,user_id,`+attachmentLinkedSQL()+` FROM conversation_attachments WHERE id=? AND conversation_id=?`, item.ID, m.ConversationID).Scan(&meta, &owner, &linked)
			if err != nil || (m.Role == "user" && owner != m.UserID) || (m.Role != "user" && !linked) {
				return nil, false, refuseMessage("attachment not available to sender")
			}
			canonical, _ := json.Marshal(item)
			if string(canonical) != meta {
				return nil, false, refuseMessage("attachment metadata differs from upload")
			}
		}
	}
	if err := validateMessageSize(m); err != nil {
		return nil, false, err
	}
	request := *m
	request.ID = 0
	request.CreatedAt = time.Time{}
	request.Revision = 0
	// Queue placement is runtime state. A retry with the same client key may
	// arrive after the response has started, so it must hash the requested
	// behavior rather than the transient queued/released state or FIFO slot.
	request.QueueState = ""
	request.QueuePosition = 0
	fingerprint, _ := json.Marshal(&request)
	requestHash := fmt.Sprintf("%x", sha256.Sum256(fingerprint))
	componentsJSON, err := json.Marshal(m.Components)
	if err != nil {
		return nil, false, err
	}
	attachmentsJSON, err := json.Marshal(m.Attachments)
	if err != nil {
		return nil, false, err
	}
	metadataJSON, err := json.Marshal(m.Metadata)
	if err != nil {
		return nil, false, err
	}
	generatedBy := ""
	if m.generatedBy != nil && m.Role == "agent" {
		raw, _ := json.Marshal(m.generatedBy)
		generatedBy = string(raw)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	if m.ClientID == "" && strings.TrimSpace(m.toolCallID) != "" {
		// A provider may return call_0 for every invocation. Different payloads
		// must not collide, and an identical reply to a later user turn is new
		// work. Include accepted queued input too: sending a final reply can
		// release it, and that state transition must not change retry identity.
		// Resolve the anchor in the append transaction.
		var inputID int64
		if err := tx.QueryRow(`SELECT COALESCE(MAX(id),0) FROM messages
			WHERE conversation_id=? AND role='user'`, m.ConversationID).Scan(&inputID); err != nil {
			return nil, false, err
		}
		identity, _ := json.Marshal([]any{strings.TrimSpace(m.toolCallID), inputID, requestHash})
		m.ClientID = fmt.Sprintf("tool-call:v2:%x", sha256.Sum256(identity))
	}
	if m.ClientID != "" {
		var existingID int64
		var existingHash string
		if err := tx.QueryRow(`SELECT id,request_hash FROM messages WHERE conversation_id=? AND client_message_id=?`, m.ConversationID, m.ClientID).Scan(&existingID, &existingHash); err == nil {
			if existingHash != "" && existingHash != requestHash {
				return nil, false, &messageRefusal{http.StatusConflict, "client_message_id already belongs to a different request"}
			}
			_ = tx.Rollback()
			existing, lookupErr := s.GetMessage(existingID)
			if lookupErr == nil {
				lookupErr = validateDuplicateMessage(existing, m)
			}
			return existing, false, lookupErr
		} else if err != sql.ErrNoRows {
			return nil, false, err
		}
	}
	var active int
	if err := tx.QueryRow(`SELECT 1 FROM conversations WHERE id=? AND archived_at IS NULL`, m.ConversationID).Scan(&active); err == sql.ErrNoRows {
		return nil, false, &messageRefusal{http.StatusConflict, "conversation is archived or unavailable"}
	} else if err != nil {
		return nil, false, err
	}
	if m.Role == "user" && m.QueueBehavior == "queue" && m.QueueState == "queued" && m.QueuePosition == 0 {
		if err := tx.QueryRow(`SELECT COALESCE(MAX(queue_position),0)+1 FROM messages WHERE conversation_id=?`, m.ConversationID).Scan(&m.QueuePosition); err != nil {
			return nil, false, err
		}
	}
	res, err := tx.Exec(`
		INSERT INTO messages (conversation_id, role, content, agent_id, user_id, external_sender,
			thread_id, status, phase, action_status, component_kind, severity, inbox_only, components_json,
		attachments_json, metadata_json, client_message_id, source_app, callback_tool, queue_behavior, queue_state, queue_position, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ConversationID, m.Role, m.Content, m.AgentID, m.UserID, m.ExternalSender,
		m.ThreadID, m.Status, m.Phase, m.ActionStatus, m.ComponentKind, m.Severity, boolToInt(m.InboxOnly),
		string(componentsJSON), string(attachmentsJSON), string(metadataJSON), m.ClientID, m.SourceApp, m.CallbackTool,
		m.QueueBehavior, m.QueueState, m.QueuePosition,
		time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		if m.ClientID != "" && strings.Contains(err.Error(), "UNIQUE") {
			_ = tx.Rollback()
			existing, lookupErr := s.messageByClientID(m.ConversationID, m.ClientID)
			return existing, false, lookupErr
		}
		return nil, false, err
	}
	id, _ := res.LastInsertId()
	if _, err := tx.Exec(`UPDATE messages SET request_hash=?,generated_by=?,activity_trace=? WHERE id=?`, requestHash, generatedBy, m.activityTrace, id); err != nil {
		return nil, false, err
	}
	if _, err := tx.Exec(`UPDATE conversations SET updated_at=CURRENT_TIMESTAMP WHERE id=?`, m.ConversationID); err != nil {
		return nil, false, err
	}
	seen := map[string]bool{}
	for _, target := range targets {
		target = strings.TrimSpace(target)
		if target == "" || seen[target] {
			continue
		}
		seen[target] = true
		// Ownership commits with the inbound job, before any async execution.
		if raw, ok := strings.CutPrefix(target, "agent-inbound:"); ok {
			agentID, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || agentID <= 0 {
				return nil, false, fmt.Errorf("invalid inbound agent")
			}
			if err := bindInboundAgentTx(tx, m.ConversationID, agentID); err != nil {
				return nil, false, err
			}
		}
		if _, err := tx.Exec(`INSERT INTO deliveries (message_id,target,next_attempt_at,updated_at)
			VALUES (?,?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, id, target); err != nil {
			return nil, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	stored, err := s.GetMessage(id)
	return stored, true, err
}

const messageCols = `id, conversation_id, role, content, agent_id, user_id, external_sender, thread_id,
	status, phase, action_status, component_kind, severity, inbox_only, components_json, attachments_json,
	metadata_json, client_message_id, source_app, callback_tool, queue_behavior, queue_state, queue_position, created_at, revision, placed_after`

func scanMessage(row interface{ Scan(...any) error }) (*Message, error) {
	var m Message
	var inboxOnly int
	var componentsJSON, attachmentsJSON, metadataJSON, created string
	if err := row.Scan(&m.ID, &m.ConversationID, &m.Role, &m.Content, &m.AgentID, &m.UserID,
		&m.ExternalSender, &m.ThreadID, &m.Status, &m.Phase, &m.ActionStatus, &m.ComponentKind, &m.Severity, &inboxOnly,
		&componentsJSON, &attachmentsJSON, &metadataJSON, &m.ClientID, &m.SourceApp, &m.CallbackTool, &m.QueueBehavior, &m.QueueState, &m.QueuePosition, &created, &m.Revision, &m.PlacedAfter); err != nil {
		return nil, err
	}
	m.InboxOnly = inboxOnly != 0
	m.Components = []Component{}
	_ = json.Unmarshal([]byte(componentsJSON), &m.Components)
	m.Attachments = []Attachment{}
	_ = json.Unmarshal([]byte(attachmentsJSON), &m.Attachments)
	m.Metadata = map[string]any{}
	_ = json.Unmarshal([]byte(metadataJSON), &m.Metadata)
	// Keep the wire format quiet for ordinary messages; only queued or
	// explicitly steered rows need queue controls in clients.
	if m.QueueBehavior == "legacy" {
		m.QueueBehavior = ""
	}
	if m.QueueState == "released" {
		m.QueueState = ""
	}
	m.CreatedAt, _ = parseSQLiteTime(created)
	return &m, nil
}

func (s *store) nextQueuePosition(conversationID string) (int64, error) {
	var position int64
	err := s.db.QueryRow(`SELECT COALESCE(MAX(queue_position),0)+1 FROM messages WHERE conversation_id=?`, conversationID).Scan(&position)
	return position, err
}

func (s *store) markQueueState(messageID int64, state string) (*Message, error) {
	if state != "queued" && state != "released" && state != "steered" && state != "cancelled" {
		return nil, fmt.Errorf("invalid queue state")
	}
	// A released or steered message reaches the agent now, so it is shown
	// after everything already visible, not where it was typed: the reply it
	// waited behind was saved after it was queued. The change is logged so
	// open chats and the changes feed pick up the new state and place.
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE messages SET queue_state=?,
		placed_after=CASE WHEN ? IN ('released','steered') AND queue_state='queued' THEN COALESCE((
			SELECT CASE WHEN MAX(o.id)>messages.id THEN MAX(o.id) ELSE 0 END FROM messages o
			WHERE o.conversation_id=messages.conversation_id AND o.id<>messages.id AND o.queue_state<>'queued'),0)
		ELSE placed_after END
		WHERE id=? AND role='user' AND queue_state<>?`, state, state, messageID, state)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		if _, err := tx.Exec(`INSERT INTO message_changes(message_id,conversation_id) SELECT id,conversation_id FROM messages WHERE id=?`, messageID); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`UPDATE messages SET revision=last_insert_rowid() WHERE id=?`, messageID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetMessage(messageID)
}

func (s *store) queuedMessages(conversationID string, agentID int64) ([]*Message, error) {
	rows, err := s.db.Query(`SELECT `+messageCols+` FROM messages WHERE conversation_id=? AND role='user' AND queue_state='queued' AND (metadata_json LIKE ? OR metadata_json LIKE ?) ORDER BY queue_position,id`, conversationID, `%"`+fmt.Sprint(agentID)+`"%`, `%`+fmt.Sprint(agentID)+`%`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Message
	for rows.Next() {
		m, e := scanMessage(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// undeliveredTurn reports a message already sent to agent whose delivery is
// still pending or in flight. Queued and removed rows share the ledger but have
// not been sent, so they are excluded.
func (s *store) undeliveredTurn(conversationID string, agentID int64) (bool, error) {
	var pending int
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM deliveries d JOIN messages m ON m.id=d.message_id
		WHERE d.target=? AND d.status IN ('pending','processing') AND m.conversation_id=? AND m.queue_state NOT IN ('queued','cancelled'))`,
		fmt.Sprintf("agent-inbound:%d", agentID), conversationID).Scan(&pending)
	return pending == 1, err
}

func (s *store) updateQueuedMessage(id int64, conversationID, content string) (*Message, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil, fmt.Errorf("content required")
	}
	res, err := s.db.Exec(`UPDATE messages SET content=? WHERE id=? AND conversation_id=? AND role='user' AND queue_state='queued'`, content, id, conversationID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, fmt.Errorf("message is no longer queued")
	}
	return s.GetMessage(id)
}

func (s *store) cancelQueuedMessage(id int64, conversationID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE messages SET queue_state='cancelled' WHERE id=? AND conversation_id=? AND role='user' AND queue_state='queued'`, id, conversationID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("message is no longer queued")
	}
	if _, err := tx.Exec(`UPDATE deliveries SET status='cancelled', last_error='Message removed from queue', updated_at=CURRENT_TIMESTAMP WHERE message_id=? AND target LIKE 'agent-inbound:%' AND status IN ('pending','failed')`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) GetMessage(id int64) (*Message, error) {
	return scanMessage(s.db.QueryRow(`SELECT `+messageCols+` FROM messages WHERE id = ?`, id))
}

func (s *store) messageByClientID(conversationID, clientID string) (*Message, error) {
	return scanMessage(s.db.QueryRow(`
		SELECT `+messageCols+` FROM messages
		WHERE conversation_id = ? AND client_message_id = ?`, conversationID, clientID))
}

// Transcript excludes inbox-only rows. Since 0.5.1 nothing new sets
// the flag — items are visible in the conversation they live in — but
// the filter stays so legacy inbox-only rows keep their old behavior.
func (s *store) Transcript(conversationID string, sinceID int64, limit int) ([]Message, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(`
		SELECT `+messageCols+` FROM messages
		WHERE conversation_id = ? AND id > ? AND inbox_only = 0
		ORDER BY id ASC LIMIT ?`, conversationID, sinceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

func (s *store) UpdateMessageComponents(id int64, components []Component) (*Message, error) {
	encoded, err := json.Marshal(components)
	if err != nil {
		return nil, err
	}
	res, err := s.db.Exec(`UPDATE messages SET components_json = ? WHERE id = ? AND conversation_id IN (SELECT id FROM conversations WHERE archived_at IS NULL)`, string(encoded), id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, fmt.Errorf("conversation unavailable or archived")
	}
	return s.GetMessage(id)
}

// ResolveApproval atomically performs the pending -> verdict transition and
// enqueues the result delivery. A competing click can never overwrite the
// first verdict or notify the requester twice.
func (s *store) ResolveApproval(id int64, components []Component, verdict, resultTarget string) (*Message, error) {
	encoded, err := json.Marshal(components)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`
		UPDATE messages
		SET components_json=?, action_status=?
		WHERE id=? AND component_kind=? AND action_status='pending' AND conversation_id IN (SELECT id FROM conversations WHERE archived_at IS NULL)`, string(encoded), verdict, id, kindApproval)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, fmt.Errorf("approval already resolved")
	}
	if resultTarget != "" {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO deliveries (message_id,target,next_attempt_at,updated_at)
			VALUES (?,?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, id, resultTarget); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetMessage(id)
}

// ─── read marks ──────────────────────────────────────────────────────

func (s *store) MarkSeen(userID int64, conversationID string, lastSeenID int64) error {
	_, err := s.db.Exec(`
		INSERT INTO read_marks (user_id, conversation_id, last_seen_id)
		SELECT ?, ?, CASE
			WHEN ? <= 0 THEN COALESCE(MAX(id), 0)
			ELSE MIN(?, COALESCE(MAX(id), 0))
		END
		FROM messages WHERE conversation_id = ? AND inbox_only = 0
		ON CONFLICT (user_id, conversation_id) DO UPDATE SET
			last_seen_id = MAX(read_marks.last_seen_id, excluded.last_seen_id)`,
		userID, conversationID, lastSeenID, lastSeenID, conversationID)
	return err
}

type UnreadEntry struct {
	ConversationID string `json:"conversation_id"`
	LatestID       int64  `json:"latest_id"`
	LastSeenID     int64  `json:"last_seen_id"`
	Unread         int64  `json:"unread"`
}

func (s *store) UnreadSummary(projectID string, userID int64) ([]UnreadEntry, error) {
	return s.UnreadSummaryForAgent(projectID, userID, 0)
}

func (s *store) UnreadSummaryForAgent(projectID string, userID, agentID int64, allowedAgents ...int64) ([]UnreadEntry, error) {
	rows, err := s.db.Query(`
		SELECT c.id,
		       COALESCE((SELECT MAX(m.id) FROM messages m
		                 WHERE m.conversation_id = c.id AND m.inbox_only = 0), 0),
		       COALESCE(r.last_seen_id, 0),
		       (SELECT COUNT(*) FROM messages m
		        WHERE m.conversation_id = c.id AND m.inbox_only = 0
		          AND m.id > COALESCE(r.last_seen_id, 0) AND m.role != 'user')
		FROM conversations c
		LEFT JOIN read_marks r ON r.conversation_id = c.id AND r.user_id = ?
		LEFT JOIN participants p ON p.conversation_id = c.id AND p.user_id = ?
		WHERE c.project_id = ? AND c.archived_at IS NULL
		  AND (c.owner_user_id = ? OR p.user_id = ? OR (c.owner_user_id = 0 AND ? > 0))
		  AND (? = 0 OR EXISTS (
		      SELECT 1 FROM participants ap
		      WHERE ap.conversation_id = c.id AND ap.agent_id = ?
		  ))`+allowedConversationSQL(allowedAgents),
		userID, userID, projectID, userID, userID, userID, agentID, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UnreadEntry
	for rows.Next() {
		var e UnreadEntry
		if err := rows.Scan(&e.ConversationID, &e.LatestID, &e.LastSeenID, &e.Unread); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ─── helpers ─────────────────────────────────────────────────────────

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func prefixCols(prefix, cols string) string {
	parts := strings.Split(cols, ",")
	for i, p := range parts {
		parts[i] = prefix + strings.TrimSpace(p)
	}
	return strings.Join(parts, ", ")
}

func parseSQLiteTime(raw string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unparseable time %q", raw)
}

// SetConversationThread only caches the current lead's thread. A response
// from the previous lead can finish after a transfer.
func (s *store) SetConversationThread(conversationID string, agentID int64, threadID string) error {
	_, err := s.db.Exec(`UPDATE conversations SET thread_id = ? WHERE id = ? AND lead_agent_id = ?`, threadID, conversationID, agentID)
	return err
}

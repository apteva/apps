package main

// db_senders.go — local CRUD for the senders table (migration 005).
//
// The provider (SES / Twilio) is still the source of truth for
// "can this identity actually send mail / sms" at execute time.
// This table mirrors provider state for fast reads + persists local-
// only state the provider has no concept of (per-project default
// sender, inbound bootstrap config, operator notes, compliance
// metadata).
//
// Reconciliation happens via senders_refresh — a full provider
// list + per-identity sync — or via TTL-on-read inside senders_list.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// senderRow mirrors the senders table 1:1. Pointers + sql.Null* for
// fields the DB allows NULL on so we can distinguish "unknown" from
// "empty string".
type senderRow struct {
	OutboundEnabled      bool
	ID                   int64
	ProjectID            string
	Channel              string
	Address              string
	Kind                 string
	DisplayName          string
	Provider             string
	ProviderConnectionID int64
	ProviderIdentityID   string
	Verified             bool
	VerificationStatus   string
	SendingEnabled       bool
	DkimStatus           string
	InboundBootstrapped  bool
	InboundConfig        string // JSON
	IsDefault            bool
	Notes                string
	Metadata             string // JSON
	// ParentIdentityID is the inheritance edge: a mailbox whose parent
	// domain is verified at SES gets this set on senders_create. Used
	// by refresh to keep inheritance mailboxes alive even though SES
	// doesn't list them, and by delete to skip the bogus SES call.
	ParentIdentityID *int64
	// CreatedBy* record who created the row (migration 024):
	// type agent|app|user|system, plus the caller's id and a label.
	// Empty when the row predates 0.21.0 or nobody was recorded.
	CreatedByType string
	CreatedByID   string
	CreatedByName string
	LastSyncedAt  *time.Time
	LastSyncError string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	DeletedAt     *time.Time
}

// senderUpsert is the input shape for upsertSender — leaves the
// id/timestamps/synced fields to the helper itself.
type senderUpsert struct {
	ProjectID            string
	Channel              string
	Address              string
	Kind                 string
	DisplayName          string
	Provider             string
	ProviderConnectionID int64
	ProviderIdentityID   string
	Verified             bool
	VerificationStatus   string
	SendingEnabled       bool
	DkimStatus           string
	InboundBootstrapped  bool
	InboundConfig        string
	Metadata             string
	// ParentIdentityID points to the anchor identity this sender
	// inherits from (mailbox → email_domain in identities table).
	// Zero means standalone.
	ParentIdentityID int64
	// MarkSyncedNow toggles last_synced_at = CURRENT_TIMESTAMP on the
	// upsert — set true when the row comes from the provider; false
	// when it's a local-only edit (e.g. set_default).
	MarkSyncedNow bool
	SyncError     string
}

const senderColumns = `id, project_id, channel, address, kind,
	COALESCE(display_name,''),
	provider, COALESCE(provider_connection_id,0), COALESCE(provider_identity_id,''),
	verified, COALESCE(verification_status,''), sending_enabled, outbound_enabled,
	COALESCE(dkim_status,''),
	inbound_bootstrapped, COALESCE(inbound_config,''),
	is_default, COALESCE(notes,''), COALESCE(metadata,''),
	parent_identity_id,
	COALESCE(created_by_type,''), COALESCE(created_by_id,''), COALESCE(created_by_name,''),
	last_synced_at, COALESCE(last_sync_error,''),
	created_at, updated_at, deleted_at`

func scanSender(row interface {
	Scan(dest ...any) error
}) (*senderRow, error) {
	var s senderRow
	var lastSynced sql.NullTime
	var deletedAt sql.NullTime
	var parentIdentityID sql.NullInt64
	err := row.Scan(
		&s.ID, &s.ProjectID, &s.Channel, &s.Address, &s.Kind,
		&s.DisplayName,
		&s.Provider, &s.ProviderConnectionID, &s.ProviderIdentityID,
		&s.Verified, &s.VerificationStatus, &s.SendingEnabled, &s.OutboundEnabled,
		&s.DkimStatus,
		&s.InboundBootstrapped, &s.InboundConfig,
		&s.IsDefault, &s.Notes, &s.Metadata,
		&parentIdentityID,
		&s.CreatedByType, &s.CreatedByID, &s.CreatedByName,
		&lastSynced, &s.LastSyncError,
		&s.CreatedAt, &s.UpdatedAt, &deletedAt,
	)
	if err != nil {
		return nil, err
	}
	if parentIdentityID.Valid {
		s.ParentIdentityID = &parentIdentityID.Int64
	}
	if lastSynced.Valid {
		s.LastSyncedAt = &lastSynced.Time
	}
	if deletedAt.Valid {
		s.DeletedAt = &deletedAt.Time
	}
	return &s, nil
}

// dbUpsertSender inserts or updates a sender row by (project_id,
// channel, address). Returns the row id.
//
// Update strategy: provider-mirrored fields always overwrite (the
// caller is feeding the latest from SES/Twilio); local-only fields
// (is_default, notes, display_name when blank from provider) are
// preserved on update — pass them explicitly to overwrite.
func dbUpsertSender(db *sql.DB, u *senderUpsert) (int64, error) {
	if u.ProjectID == "" || u.Channel == "" || u.Address == "" {
		return 0, errors.New("project_id + channel + address required")
	}
	addr := strings.ToLower(strings.TrimSpace(u.Address))
	// A sender address belongs to exactly one upstream connection. Never let a
	// second binding silently steal it through the address upsert constraint.
	var existingProvider string
	var existingConnection int64
	err := db.QueryRow(`SELECT provider, provider_connection_id FROM senders WHERE project_id=? AND channel=? AND address=? AND deleted_at IS NULL`, u.ProjectID, u.Channel, addr).Scan(&existingProvider, &existingConnection)
	if err != nil && err != sql.ErrNoRows {
		return 0, err
	}
	if err == nil && (existingProvider != u.Provider || (existingConnection != 0 && u.ProviderConnectionID != 0 && existingConnection != u.ProviderConnectionID)) {
		return 0, fmt.Errorf("sender %s already belongs to %s connection %d; remove it before assigning another provider", addr, existingProvider, existingConnection)
	}
	if u.ParentIdentityID != 0 {
		if err := dbCheckParentIdentity(db, u.ProjectID, u.ParentIdentityID); err != nil {
			return 0, fmt.Errorf("sender %s: %w", addr, err)
		}
	}
	syncedClause := ""
	if u.MarkSyncedNow {
		syncedClause = ", last_synced_at = CURRENT_TIMESTAMP, last_sync_error = ?"
	}

	// NULLIF(?, 0) for parent_identity_id so a caller passing 0 (the
	// zero value of int64) means "no parent" without us tripping the
	// FK on a row that never had one.
	result, err := db.Exec(
		`INSERT INTO senders (
			project_id, channel, address, kind, display_name,
			provider, provider_connection_id, provider_identity_id,
			verified, verification_status, sending_enabled, dkim_status,
			inbound_bootstrapped, inbound_config,
			metadata,
			parent_identity_id,
			last_synced_at, last_sync_error
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, 0), `+
			conditionalTS(u.MarkSyncedNow)+`, ?)
		ON CONFLICT (project_id, channel, address) DO UPDATE SET
			kind = excluded.kind,
			display_name = COALESCE(NULLIF(excluded.display_name,''), display_name),
			provider = excluded.provider,
			provider_connection_id = CASE WHEN excluded.provider_connection_id=0 THEN senders.provider_connection_id ELSE excluded.provider_connection_id END,
			provider_identity_id = excluded.provider_identity_id,
			verified = excluded.verified,
			verification_status = excluded.verification_status,
			sending_enabled = excluded.sending_enabled,
			dkim_status = excluded.dkim_status,
			inbound_bootstrapped = excluded.inbound_bootstrapped,
			inbound_config = COALESCE(NULLIF(excluded.inbound_config,''), inbound_config),
			metadata = COALESCE(NULLIF(excluded.metadata,''), metadata),
			parent_identity_id = CASE
				WHEN senders.deleted_at IS NOT NULL THEN excluded.parent_identity_id
				ELSE COALESCE(excluded.parent_identity_id, senders.parent_identity_id)
			END,
			created_by_type = CASE WHEN senders.deleted_at IS NOT NULL THEN NULL ELSE senders.created_by_type END,
			created_by_id = CASE WHEN senders.deleted_at IS NOT NULL THEN NULL ELSE senders.created_by_id END,
			created_by_name = CASE WHEN senders.deleted_at IS NOT NULL THEN NULL ELSE senders.created_by_name END,
			last_synced_at = excluded.last_synced_at,
			last_sync_error = excluded.last_sync_error,
			updated_at = CURRENT_TIMESTAMP,
			deleted_at = NULL
		WHERE senders.deleted_at IS NOT NULL OR
			(senders.provider = excluded.provider AND
			 (senders.provider_connection_id = 0 OR excluded.provider_connection_id = 0 OR senders.provider_connection_id = excluded.provider_connection_id))`,
		u.ProjectID, u.Channel, addr, u.Kind, u.DisplayName,
		u.Provider, u.ProviderConnectionID, u.ProviderIdentityID,
		boolInt(u.Verified), u.VerificationStatus, boolInt(u.SendingEnabled), u.DkimStatus,
		boolInt(u.InboundBootstrapped), u.InboundConfig,
		u.Metadata,
		u.ParentIdentityID,
		u.SyncError,
	)
	if err != nil {
		return 0, fmt.Errorf("upsert sender: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return 0, fmt.Errorf("sender %s already belongs to a different provider connection", addr)
	}
	_ = syncedClause // already inlined via conditionalTS
	// Fetch the id (rowid changes between INSERT and UPDATE paths).
	var id int64
	err = db.QueryRow(`SELECT id FROM senders WHERE project_id = ? AND channel = ? AND address = ?`,
		u.ProjectID, u.Channel, addr,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("upsert sender: fetch id: %w", err)
	}
	return id, nil
}

// dbCheckParentIdentity refuses a parent link that points at a
// missing, deleted, non-domain or other-project identity. A mailbox
// must never hang off an anchor the project can't see.
func dbCheckParentIdentity(db *sql.DB, projectID string, parentID int64) error {
	var pid, kind string
	var deleted sql.NullTime
	err := db.QueryRow(`SELECT project_id, kind, deleted_at FROM identities WHERE id = ?`, parentID).Scan(&pid, &kind, &deleted)
	if err == sql.ErrNoRows {
		return fmt.Errorf("parent identity %d does not exist", parentID)
	}
	if err != nil {
		return err
	}
	if pid != projectID {
		return fmt.Errorf("parent identity %d belongs to another project", parentID)
	}
	if deleted.Valid {
		return fmt.Errorf("parent identity %d was deleted", parentID)
	}
	if kind != "email_domain" {
		return fmt.Errorf("parent identity %d is a %s, not an email domain", parentID, kind)
	}
	return nil
}

// dbStampSenderCreator records the creator on a sender row that has
// none yet. Rows already attributed keep their original creator.
func dbStampSenderCreator(db *sql.DB, id int64, c creator) error {
	if id == 0 || c.Type == "" {
		return nil
	}
	_, err := db.Exec(`UPDATE senders SET created_by_type=?, created_by_id=?, created_by_name=? WHERE id=? AND created_by_type IS NULL`, c.Type, c.ID, c.Name, id)
	return err
}

// conditionalTS returns a SQL fragment that's CURRENT_TIMESTAMP when
// markNow is true and NULL otherwise. Lets dbUpsertSender keep a
// single INSERT statement instead of branching at the Go level.
func conditionalTS(markNow bool) string {
	if markNow {
		return "CURRENT_TIMESTAMP"
	}
	return "NULL"
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func dbFindSender(db *sql.DB, projectID, channel, address string) (*senderRow, error) {
	addr := strings.ToLower(strings.TrimSpace(address))
	row := db.QueryRow(
		`SELECT `+senderColumns+` FROM senders
		 WHERE project_id = ? AND channel = ? AND address = ?`,
		projectID, channel, addr,
	)
	s, err := scanSender(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

// dbListSenders returns active rows (deleted_at IS NULL) for a
// project, optionally filtered by channel and verified-only.
func dbListSenders(db *sql.DB, projectID, channel string, verifiedOnly bool) ([]*senderRow, error) {
	q := `SELECT ` + senderColumns + ` FROM senders WHERE project_id = ? AND deleted_at IS NULL`
	args := []any{projectID}
	if channel != "" {
		q += ` AND channel = ?`
		args = append(args, channel)
	}
	if verifiedOnly {
		q += ` AND verified = 1`
	}
	q += ` ORDER BY is_default DESC, channel, address`
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*senderRow{}
	for rows.Next() {
		s, err := scanSender(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// dbSoftDeleteSender flips deleted_at = now. Idempotent — re-running
// against a soft-deleted row is a no-op (deleted_at not overwritten
// for the same reason a closed support ticket isn't re-closed).
// dbFindSenderByAddress finds the first matching sender row across
// ALL projects, scoped by channel + address. Companion of
// dbFindIdentityByAddress for the inbound-webhook fallback: when an
// inbound SMS / WhatsApp arrives without project_id in the URL, look
// up which sender row owns the destination phone number to derive
// the owning project.
func dbFindSenderByAddress(db *sql.DB, channel, address string) (*senderRow, error) {
	addr := strings.ToLower(strings.TrimSpace(address))
	row := db.QueryRow(
		`SELECT `+senderColumns+` FROM senders
		 WHERE channel = ? AND address = ? AND deleted_at IS NULL
		 LIMIT 1`,
		channel, addr,
	)
	s, err := scanSender(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

func dbResolveSenderProjectByAddress(db *sql.DB, channel, address string) (string, error) {
	rows, err := db.Query(
		`SELECT DISTINCT project_id FROM senders
		 WHERE channel = ? AND address = ? AND deleted_at IS NULL
		 ORDER BY project_id LIMIT 2`,
		channel, strings.ToLower(strings.TrimSpace(address)),
	)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	projects := []string{}
	for rows.Next() {
		var projectID string
		if err := rows.Scan(&projectID); err != nil {
			return "", err
		}
		projects = append(projects, projectID)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(projects) == 0 {
		return "", nil
	}
	if len(projects) > 1 {
		return "", fmt.Errorf("sender %s is assigned to multiple projects", address)
	}
	return projects[0], nil
}

// dbUpdateSenderLocal updates only fields the operator owns locally
// (no provider round-trip). Currently scoped to display_name + notes;
// add more fields here as inline-edit surfaces them. Empty strings
// preserve existing values (use NULL/explicit clear via a different
// path if you ever need real "blank it out" semantics).
func dbUpdateSenderLocal(db *sql.DB, projectID, channel, address, displayName, notes string) error {
	addr := strings.ToLower(strings.TrimSpace(address))
	_, err := db.Exec(
		`UPDATE senders
		 SET display_name = COALESCE(NULLIF(?, ''), display_name),
		     notes        = COALESCE(NULLIF(?, ''), notes),
		     updated_at   = CURRENT_TIMESTAMP
		 WHERE project_id = ? AND channel = ? AND address = ?
		   AND deleted_at IS NULL`,
		displayName, notes, projectID, channel, addr,
	)
	return err
}

func dbSoftDeleteSender(db *sql.DB, projectID, channel, address string) error {
	addr := strings.ToLower(strings.TrimSpace(address))
	_, err := db.Exec(
		`UPDATE senders SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP, is_default = 0
		 WHERE project_id = ? AND channel = ? AND address = ? AND deleted_at IS NULL`,
		projectID, channel, addr,
	)
	return err
}

// dbSetDefaultSender atomically flips is_default = 1 on the named
// (project, channel, address) and clears it on every other row in
// the same cohort. Two statements in a tx; the partial unique index
// keeps two writers from both winning.
func dbSetDefaultSender(db *sql.DB, projectID, channel, address string) error {
	addr := strings.ToLower(strings.TrimSpace(address))
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(
		`UPDATE senders SET is_default = 0, updated_at = CURRENT_TIMESTAMP
		 WHERE project_id = ? AND channel = ? AND is_default = 1 AND deleted_at IS NULL`,
		projectID, channel,
	); err != nil {
		return err
	}
	res, err := tx.Exec(
		`UPDATE senders SET is_default = 1, updated_at = CURRENT_TIMESTAMP
		 WHERE project_id = ? AND channel = ? AND address = ? AND deleted_at IS NULL`,
		projectID, channel, addr,
	)
	if err != nil {
		return err
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("no active sender at (%s, %s, %s)", projectID, channel, address)
	}
	return tx.Commit()
}

// dbDefaultSender returns the (project, channel) default, or nil if
// none is set. Used by send_message when the caller leaves "from"
// blank.
func dbDefaultSender(db *sql.DB, projectID, channel string) (*senderRow, error) {
	row := db.QueryRow(
		`SELECT `+senderColumns+` FROM senders
		 WHERE project_id = ? AND channel = ? AND is_default = 1 AND deleted_at IS NULL`,
		projectID, channel,
	)
	s, err := scanSender(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

// senderStaleThreshold is the read-side TTL: rows last synced more
// than this long ago trigger a background refresh from the provider.
const senderStaleThreshold = 5 * time.Minute

// dbHasStaleSenders returns true if any non-deleted row in the cohort
// is older than the staleness threshold (or never synced). Cheap —
// one SELECT with LIMIT 1.
func dbHasStaleSenders(db *sql.DB, projectID, channel string) (bool, error) {
	q := `SELECT 1 FROM senders
		WHERE project_id = ? AND deleted_at IS NULL
		AND (last_synced_at IS NULL OR last_synced_at < datetime('now', ?))`
	args := []any{projectID, fmt.Sprintf("-%d seconds", int(senderStaleThreshold.Seconds()))}
	if channel != "" {
		q += ` AND channel = ?`
		args = append(args, channel)
	}
	q += ` LIMIT 1`
	var probe int
	err := db.QueryRow(q, args...).Scan(&probe)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// dbProjectsWithNonTerminalVerifications returns the distinct project
// ids that have at least one sender OR identity still in a non-terminal
// verification state (anything other than 'verified'/'failed') younger
// than maxAge. Drives the background poller: an empty result means no
// provider calls this tick, and the maxAge floor stops a permanently-
// stuck identity from polling forever.
func dbProjectsWithNonTerminalVerifications(db *sql.DB, maxAge time.Duration) ([]string, error) {
	cutoff := fmt.Sprintf("-%d seconds", int(maxAge.Seconds()))
	const nonTerminal = `COALESCE(verification_status,'pending') NOT IN ('verified','failed')`
	rows, err := db.Query(
		`SELECT DISTINCT project_id FROM (
			SELECT project_id FROM senders
			WHERE deleted_at IS NULL AND `+nonTerminal+`
			  AND created_at > datetime('now', ?)
			UNION
			SELECT project_id FROM identities
			WHERE deleted_at IS NULL AND `+nonTerminal+`
			  AND created_at > datetime('now', ?)
		 )`,
		cutoff, cutoff,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var pid string
		if err := rows.Scan(&pid); err != nil {
			return nil, err
		}
		if pid != "" {
			out = append(out, pid)
		}
	}
	return out, rows.Err()
}

// senderRowToMap renders a senderRow as the panel-friendly JSON
// shape used by tools — pruning sql.Null wrappers and inlining
// inbound_config / metadata as nested objects when present.
func senderRowToMap(s *senderRow) map[string]any {
	out := map[string]any{
		"id":                     s.ID,
		"channel":                s.Channel,
		"address":                s.Address,
		"kind":                   s.Kind,
		"display_name":           s.DisplayName,
		"provider":               s.Provider,
		"provider_connection_id": s.ProviderConnectionID,
		"provider_identity_id":   s.ProviderIdentityID,
		"verified":               s.Verified,
		"verification_status":    s.VerificationStatus,
		"outbound_enabled":       s.OutboundEnabled,
		"sending_enabled":        s.SendingEnabled,
		"dkim_status":            s.DkimStatus,
		"inbound_bootstrapped":   s.InboundBootstrapped,
		"is_default":             s.IsDefault,
		"notes":                  s.Notes,
	}
	if s.ParentIdentityID != nil {
		out["parent_identity_id"] = *s.ParentIdentityID
	}
	if by := creatorFields(s.CreatedByType, s.CreatedByID, s.CreatedByName); by != nil {
		out["created_by"] = by
	}
	if s.LastSyncedAt != nil {
		out["last_synced_at"] = s.LastSyncedAt.Format(time.RFC3339)
	}
	if s.LastSyncError != "" {
		out["last_sync_error"] = s.LastSyncError
	}
	if s.InboundConfig != "" {
		var inb map[string]any
		if json.Unmarshal([]byte(s.InboundConfig), &inb) == nil {
			out["inbound_config"] = redactCallbackCredentials(inb)
		}
	}
	if s.Metadata != "" {
		var meta map[string]any
		if json.Unmarshal([]byte(s.Metadata), &meta) == nil {
			out["metadata"] = redactCallbackCredentials(meta)
		}
	}
	return out
}

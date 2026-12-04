package main

// db_identities.go — local CRUD for the identities table (migration
// 006). Mirrors db_senders.go's shape but for authentication anchors
// rather than sendable addresses.
//
// What lives here vs. senders:
//   - senders     → kind in (email_mailbox, phone, …). Always a valid
//                   From value. Has parent_identity_id pointing here.
//   - identities  → kind in (email_domain, whatsapp_business_account).
//                   Verify-once anchors. Hold per-anchor state (DKIM
//                   tokens, inbound bootstrap config) that has no
//                   analog on the sendable side. Never a From value.
//
// The cross-app lookup ("is alice@example.org's parent domain
// verified?") used to walk the senders table via string-suffix match;
// now it's a single indexed FK on senders.parent_identity_id.

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type identityRow struct {
	ID                   int64
	ProjectID            string
	Kind                 string
	Address              string
	Provider             string
	ProviderConnectionID int64
	ProviderIdentityID   string
	Verified             bool
	VerificationStatus   string
	DkimStatus           string
	InboundBootstrapped  bool
	InboundConfig        string // JSON
	Notes                string
	Metadata             string // JSON
	CreatedByType        string
	CreatedByID          string
	CreatedByName        string
	LastSyncedAt         *time.Time
	LastSyncError        string
	CreatedAt            time.Time
	UpdatedAt            time.Time
	DeletedAt            *time.Time
}

type identityUpsert struct {
	ProjectID            string
	Kind                 string
	Address              string
	Provider             string
	ProviderConnectionID int64
	ProviderIdentityID   string
	Verified             bool
	VerificationStatus   string
	DkimStatus           string
	InboundBootstrapped  bool
	InboundConfig        string
	Metadata             string
	MarkSyncedNow        bool
	SyncError            string
}

const identityColumns = `id, project_id, kind, address,
	provider, COALESCE(provider_connection_id,0), COALESCE(provider_identity_id,''),
	verified, COALESCE(verification_status,''),
	COALESCE(dkim_status,''),
	inbound_bootstrapped, COALESCE(inbound_config,''),
	COALESCE(notes,''), COALESCE(metadata,''),
	COALESCE(created_by_type,''), COALESCE(created_by_id,''), COALESCE(created_by_name,''),
	last_synced_at, COALESCE(last_sync_error,''),
	created_at, updated_at, deleted_at`

func scanIdentity(row interface {
	Scan(dest ...any) error
}) (*identityRow, error) {
	var i identityRow
	var lastSynced sql.NullTime
	var deletedAt sql.NullTime
	err := row.Scan(
		&i.ID, &i.ProjectID, &i.Kind, &i.Address,
		&i.Provider, &i.ProviderConnectionID, &i.ProviderIdentityID,
		&i.Verified, &i.VerificationStatus,
		&i.DkimStatus,
		&i.InboundBootstrapped, &i.InboundConfig,
		&i.Notes, &i.Metadata,
		&i.CreatedByType, &i.CreatedByID, &i.CreatedByName,
		&lastSynced, &i.LastSyncError,
		&i.CreatedAt, &i.UpdatedAt, &deletedAt,
	)
	if err != nil {
		return nil, err
	}
	if lastSynced.Valid {
		i.LastSyncedAt = &lastSynced.Time
	}
	if deletedAt.Valid {
		i.DeletedAt = &deletedAt.Time
	}
	return &i, nil
}

// dbUpsertIdentity inserts or updates by (project_id, kind, address).
// Provider-mirrored fields always overwrite on conflict; local-only
// (notes, metadata when blank from provider) preserved.
func dbUpsertIdentity(db *sql.DB, u *identityUpsert) (int64, error) {
	if u.ProjectID == "" || u.Kind == "" || u.Address == "" {
		return 0, errors.New("project_id + kind + address required")
	}
	addr := strings.ToLower(strings.TrimSpace(u.Address))
	result, err := db.Exec(
		`INSERT INTO identities (
			project_id, kind, address,
			provider, provider_connection_id, provider_identity_id,
			verified, verification_status, dkim_status,
			inbound_bootstrapped, inbound_config,
			metadata,
			last_synced_at, last_sync_error
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, `+
			conditionalTS(u.MarkSyncedNow)+`, ?)
		ON CONFLICT (project_id, kind, address) DO UPDATE SET
			provider = excluded.provider,
			provider_connection_id = CASE WHEN excluded.provider_connection_id=0 THEN identities.provider_connection_id ELSE excluded.provider_connection_id END,
			provider_identity_id = excluded.provider_identity_id,
			verified = excluded.verified,
			verification_status = excluded.verification_status,
			dkim_status = excluded.dkim_status,
			inbound_bootstrapped = CASE
				WHEN excluded.inbound_bootstrapped = 1 THEN 1
				ELSE identities.inbound_bootstrapped
			END,
			inbound_config = COALESCE(NULLIF(excluded.inbound_config,''), inbound_config),
			metadata = COALESCE(NULLIF(excluded.metadata,''), metadata),
			created_by_type = CASE WHEN identities.deleted_at IS NOT NULL THEN NULL ELSE identities.created_by_type END,
			created_by_id = CASE WHEN identities.deleted_at IS NOT NULL THEN NULL ELSE identities.created_by_id END,
			created_by_name = CASE WHEN identities.deleted_at IS NOT NULL THEN NULL ELSE identities.created_by_name END,
			last_synced_at = excluded.last_synced_at,
			last_sync_error = excluded.last_sync_error,
			updated_at = CURRENT_TIMESTAMP,
			deleted_at = NULL
		WHERE identities.deleted_at IS NOT NULL OR
			(identities.provider = excluded.provider AND
			 (identities.provider_connection_id = 0 OR excluded.provider_connection_id = 0 OR identities.provider_connection_id = excluded.provider_connection_id))`,
		u.ProjectID, u.Kind, addr,
		u.Provider, u.ProviderConnectionID, u.ProviderIdentityID,
		boolInt(u.Verified), u.VerificationStatus, u.DkimStatus,
		boolInt(u.InboundBootstrapped), u.InboundConfig,
		u.Metadata,
		u.SyncError,
	)
	if err != nil {
		return 0, fmt.Errorf("upsert identity: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return 0, fmt.Errorf("identity %s already belongs to another provider connection", addr)
	}
	var id int64
	err = db.QueryRow(
		`SELECT id FROM identities WHERE project_id = ? AND kind = ? AND address = ?`,
		u.ProjectID, u.Kind, addr,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("upsert identity: fetch id: %w", err)
	}
	return id, nil
}

// dbStampIdentityCreator records the creator on an identity row that
// has none yet.
func dbStampIdentityCreator(db *sql.DB, id int64, c creator) error {
	if id == 0 || c.Type == "" {
		return nil
	}
	_, err := db.Exec(`UPDATE identities SET created_by_type=?, created_by_id=?, created_by_name=? WHERE id=? AND created_by_type IS NULL`, c.Type, c.ID, c.Name, id)
	return err
}

func dbFindIdentity(db *sql.DB, projectID, kind, address string) (*identityRow, error) {
	addr := strings.ToLower(strings.TrimSpace(address))
	row := db.QueryRow(
		`SELECT `+identityColumns+` FROM identities
		 WHERE project_id = ? AND kind = ? AND address = ?`,
		projectID, kind, addr,
	)
	i, err := scanIdentity(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return i, nil
}

// dbGetIdentity is the by-id lookup — used to walk a sender's
// parent_identity_id FK.
func dbGetIdentity(db *sql.DB, id int64) (*identityRow, error) {
	row := db.QueryRow(`SELECT `+identityColumns+` FROM identities WHERE id = ?`, id)
	i, err := scanIdentity(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return i, nil
}

// dbListIdentities returns active rows for a project, optionally
// filtered by kind. Sorted by kind then address for stable display.
func dbListIdentities(db *sql.DB, projectID, kind string) ([]*identityRow, error) {
	q := `SELECT ` + identityColumns + ` FROM identities WHERE project_id = ? AND deleted_at IS NULL`
	args := []any{projectID}
	if kind != "" {
		q += ` AND kind = ?`
		args = append(args, kind)
	}
	q += ` ORDER BY kind, address`
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*identityRow{}
	for rows.Next() {
		i, err := scanIdentity(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func dbSoftDeleteIdentity(db *sql.DB, projectID, kind, address string) error {
	addr := strings.ToLower(strings.TrimSpace(address))
	_, err := db.Exec(
		`UPDATE identities
		 SET deleted_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
		 WHERE project_id = ? AND kind = ? AND address = ?
		   AND deleted_at IS NULL`,
		projectID, kind, addr,
	)
	return err
}

// dbFindIdentityByAddress finds the first matching identity row
// across ALL projects. Used by the inbound webhook to derive the
// owning project from a recipient domain when the URL didn't carry
// project_id (the v0.12.6 fallback path for global-scope installs
// where SNS subscription URLs can't safely stamp project_id).
//
// Cross-project lookup is intentional: the SNS topic is per-install
// and may carry inbound for multiple projects, so we look up by the
// addressed-to domain to figure out which project owns it. Domains
// are unique across projects in practice (one DKIM identity per
// domain at SES); if a future setup somehow shares a domain across
// projects, this returns the first hit and the operator can refine
// via the project_id query param.
func dbFindIdentityByAddress(db *sql.DB, kind, address string) (*identityRow, error) {
	addr := strings.ToLower(strings.TrimSpace(address))
	row := db.QueryRow(
		`SELECT `+identityColumns+` FROM identities
		 WHERE kind = ? AND address = ? AND deleted_at IS NULL
		 LIMIT 1`,
		kind, addr,
	)
	i, err := scanIdentity(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return i, nil
}

func dbResolveIdentityProjectByAddress(db *sql.DB, kind, address string) (string, error) {
	rows, err := db.Query(
		`SELECT DISTINCT project_id FROM identities
		 WHERE kind = ? AND address = ? AND deleted_at IS NULL
		 ORDER BY project_id LIMIT 2`,
		kind, strings.ToLower(strings.TrimSpace(address)),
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
		return "", fmt.Errorf("identity %s is assigned to multiple projects", address)
	}
	return projects[0], nil
}

// dbCountSendersForIdentity returns how many active senders inherit
// from a given identity. Used by the soft-delete safety check: don't
// drop an identity if mailboxes still point at it.
func dbCountSendersForIdentity(db *sql.DB, identityID int64) (int, error) {
	var n int
	err := db.QueryRow(
		`SELECT COUNT(*) FROM senders
		 WHERE parent_identity_id = ? AND deleted_at IS NULL`,
		identityID,
	).Scan(&n)
	return n, err
}

package main

// v0.21.0: one activity feed for the panel and for agents.
//
// SaaS keeps what happens in four tables (saas_events, saas_fulfillment_runs,
// saas_checkouts, saas_plan_changes) and had no way to read them together.
// saas_activity_list merges them newest first, optionally for one account,
// one kind, or only what went wrong.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// ActivityItem is one row of the feed.
type ActivityItem struct {
	At          string          `json:"at"`
	Kind        string          `json:"kind"` // event, fulfillment, checkout, plan_change
	ID          string          `json:"id"`
	AccountID   string          `json:"account_id,omitempty"`
	AccountSlug string          `json:"account_slug,omitempty"`
	Type        string          `json:"type"`
	Status      string          `json:"status,omitempty"`
	Title       string          `json:"title"`
	Error       string          `json:"error,omitempty"`
	Detail      json.RawMessage `json:"detail,omitempty"`
}

var activityKinds = map[string]string{
	"event": `SELECT e.created_at AS at, 'event' AS kind, CAST(e.id AS TEXT) AS id, e.account_id AS account_id,
		e.event_type AS type, '' AS status, e.event_type AS title, '' AS error, e.payload_json AS detail
		FROM saas_events e WHERE e.project_id=?`,
	"fulfillment": `SELECT COALESCE(r.completed_at, r.updated_at, r.created_at) AS at, 'fulfillment' AS kind, CAST(r.id AS TEXT) AS id,
		r.account_id AS account_id, r.event AS type, r.status AS status, r.app_name || '.' || r.tool_name AS title,
		r.error AS error, '{}' AS detail
		FROM saas_fulfillment_runs r WHERE r.project_id=?`,
	"checkout": `SELECT c.updated_at AS at, 'checkout' AS kind, c.id AS id, COALESCE(c.account_id, '') AS account_id,
		'checkout' AS type, c.status AS status, c.slug || ' on ' || c.plan_key AS title, c.last_error AS error,
		json_object('plan_key', c.plan_key, 'slug', c.slug, 'owner_email', c.owner_email, 'stage', c.stage, 'payment_mode', c.payment_mode) AS detail
		FROM saas_checkouts c WHERE c.project_id=?`,
	"plan_change": `SELECT p.updated_at AS at, 'plan_change' AS kind, p.id AS id, p.account_id AS account_id,
		p.change_kind AS type, p.status AS status, p.from_plan_key || ' to ' || p.target_plan_key AS title, p.last_error AS error,
		json_object('from_plan_key', p.from_plan_key, 'target_plan_key', p.target_plan_key, 'effective_mode', p.effective_mode, 'stage', p.stage) AS detail
		FROM saas_plan_changes p WHERE p.project_id=?`,
}

var activityAlias = map[string]string{"event": "e", "fulfillment": "r", "checkout": "c", "plan_change": "p"}

var activityKindOrder = []string{"event", "fulfillment", "checkout", "plan_change"}

// activityProblem limits each kind to rows that went wrong.
var activityProblem = map[string]string{
	"fulfillment": ` AND r.status='failed'`,
	"checkout":    ` AND c.status='failed'`,
	"plan_change": ` AND p.status='failed'`,
}

func (a *App) toolActivityList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := requireProject(ctx, args)
	if err != nil {
		return nil, err
	}
	kinds := activityKindOrder
	if kind := strings.TrimSpace(strArg(args, "kind")); kind != "" {
		if _, ok := activityKinds[kind]; !ok {
			return nil, fmt.Errorf("kind must be one of %s", strings.Join(activityKindOrder, ", "))
		}
		kinds = []string{kind}
	}
	problems := boolArg(args, "problems")
	accountID := strings.TrimSpace(strArg(args, "account_id"))
	limit := int(int64Arg(args, "limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := int(int64Arg(args, "offset"))
	if offset < 0 {
		return nil, errors.New("offset must be non-negative")
	}
	var parts []string
	var params []any
	for _, kind := range kinds {
		q := activityKinds[kind]
		if problems {
			extra, ok := activityProblem[kind]
			if !ok {
				continue // events are never problems
			}
			q += extra
		}
		params = append(params, pid)
		if accountID != "" {
			q += ` AND ` + activityAlias[kind] + `.account_id=?`
			params = append(params, accountID)
		}
		parts = append(parts, q)
	}
	page := map[string]any{"items": []*ActivityItem{}, "count": 0, "limit": limit, "offset": offset, "has_more": false}
	if len(parts) == 0 {
		return page, nil
	}
	union := strings.Join(parts, "\nUNION ALL\n")
	q := `SELECT f.at, f.kind, f.id, f.account_id, COALESCE(a.slug, ''), f.type, f.status, f.title, f.error, f.detail
		FROM (` + union + `) f
		LEFT JOIN saas_accounts a ON a.project_id=? AND a.id=f.account_id
		ORDER BY replace(f.at, ' ', 'T') DESC, f.id DESC LIMIT ? OFFSET ?`
	params = append(params, pid, limit+1, offset)
	rows, err := ctx.AppDB().Query(q, params...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []*ActivityItem{}
	for rows.Next() {
		var it ActivityItem
		var at, detail sql.NullString
		if err := rows.Scan(&at, &it.Kind, &it.ID, &it.AccountID, &it.AccountSlug, &it.Type, &it.Status, &it.Title, &it.Error, &detail); err != nil {
			return nil, err
		}
		it.At = normalizeActivityTime(at.String)
		if d := strings.TrimSpace(detail.String); d != "" && d != "{}" && json.Valid([]byte(d)) {
			it.Detail = json.RawMessage(d)
		}
		items = append(items, &it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	page["items"], page["count"], page["has_more"] = items, len(items), hasMore
	return page, nil
}

// normalizeActivityTime turns SQLite's "2026-12-02 14:11:45" into RFC3339 so
// browsers parse it the same way everywhere.
func normalizeActivityTime(s string) string {
	s = strings.TrimSpace(s)
	if len(s) == 19 && s[10] == ' ' {
		return s[:10] + "T" + s[11:] + "Z"
	}
	return s
}

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	callListLimit    = 100
	callListMaxLimit = 200
	callListMaxQuery = 100
	callListTimeout  = 5 * time.Second
)

// callListFilter is what an operator's call list asks for beyond the latest
// calls. The zero value, with the default limit, is that plain list.
type callListFilter struct {
	Limit                     int
	Query, Direction, Outcome string
	Cursor                    callListCursor
}

// callListCursor is the last call of a page; the next page starts below it.
type callListCursor struct{ PlacedAt, ID string }

func (c callListCursor) String() string {
	if c.ID == "" {
		return ""
	}
	raw, _ := json.Marshal([]string{c.PlacedAt, c.ID})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func parseCallListCursor(value string) (callListCursor, error) {
	if value == "" {
		return callListCursor{}, nil
	}
	var parts []string
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || json.Unmarshal(raw, &parts) != nil || len(parts) != 2 || parts[1] == "" {
		return callListCursor{}, errors.New("cursor is not valid")
	}
	return callListCursor{parts[0], parts[1]}, nil
}

func parseCallListFilter(q url.Values) (callListFilter, error) {
	f := callListFilter{Limit: callListLimit, Query: strings.TrimSpace(q.Get("q")), Direction: q.Get("direction"), Outcome: q.Get("outcome")}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > callListMaxLimit {
			return f, errors.New("limit must be between 1 and 200")
		}
		f.Limit = n
	}
	if len([]rune(f.Query)) > callListMaxQuery {
		return f, errors.New("q must be at most 100 characters")
	}
	switch f.Direction {
	case "", "inbound", "outbound":
	default:
		return f, errors.New("direction must be inbound or outbound")
	}
	switch f.Outcome {
	case "", "live", "answered", "missed", "failed":
	default:
		return f, errors.New("outcome must be live, answered, missed or failed")
	}
	var err error
	f.Cursor, err = parseCallListCursor(q.Get("cursor"))
	return f, err
}

func (f callListFilter) plain() bool { return f == callListFilter{Limit: callListLimit} }

// callReached says whether somebody, a person or an AI agent, was on the call.
// A line is also answered to play a queue's or a menu's audio, so an inbound
// call needs a connected audio path as well. callReachedSQL is the same.
func callReached(r *callRow) bool {
	return r.AnsweredAt != "" && (r.Direction != "inbound" || r.MediaConnectedAt != "")
}

const callReachedSQL = `(COALESCE(answered_at,'')<>'' AND (direction<>'inbound' OR media_connected_at<>''))`
const callEndedSQL = `status IN ('completed','failed','no-answer','busy','canceled')`

// Every call has exactly one outcome.
var callOutcomeSQL = map[string]string{
	"live":     `status NOT IN ('completed','failed','no-answer','busy','canceled')`,
	"answered": callEndedSQL + ` AND ` + callReachedSQL,
	"failed":   `status='failed' AND NOT ` + callReachedSQL,
	"missed":   callEndedSQL + ` AND status<>'failed' AND NOT ` + callReachedSQL,
}

// phoneSearchDigits returns the part of a stored number that text typed as a
// number stands for. Numbers are stored as +33612345678, and people also write
// 06 12 34 56 78 or 0033 6 12 34 56 78, so leading zeros are left out.
func phoneSearchDigits(text string) string {
	digits := strings.Map(func(r rune) rune {
		if strings.ContainsRune(" .-()/\u00a0\u202f", r) {
			return -1
		}
		return r
	}, text)
	international := strings.HasPrefix(digits, "+")
	digits = strings.TrimPrefix(digits, "+")
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return ""
	}
	if international {
		return "+" + digits
	}
	if short := strings.TrimLeft(digits, "0"); short != "" {
		return short
	}
	return digits
}

// searchCallIDs finds one page of calls, newest first, and the cursor of the
// next. It reads idx_calls_log alone, which holds every column tested here, or
// for live calls the index of those.
func (c *callsDB) searchCallIDs(ctx context.Context, project string, f callListFilter) ([]callRow, string, error) {
	index := `idx_calls_log`
	if f.Outcome == "live" {
		index = `idx_calls_live_lifecycle`
	}
	where, args := `project_id=? AND ingress_path<>'ring_group'`, []any{project}
	if f.Cursor.ID != "" {
		where += ` AND (placed_at,id)<(?,?)`
		args = append(args, f.Cursor.PlacedAt, f.Cursor.ID)
	}
	if f.Direction != "" {
		where += ` AND direction=?`
		args = append(args, f.Direction)
	}
	if f.Outcome != "" {
		where += ` AND ` + callOutcomeSQL[f.Outcome]
	}
	if f.Query != "" {
		any := []string{`id=?`}
		args = append(args, f.Query)
		if digits := phoneSearchDigits(f.Query); digits != "" {
			any = append(any, `instr(from_number,?)>0`, `instr(to_number,?)>0`)
			args = append(args, digits, digits)
		}
		destinations, err := c.destinationsNamed(ctx, project, f.Query)
		if err != nil {
			return nil, "", err
		}
		if len(destinations) > 0 {
			named, _ := json.Marshal(destinations)
			any = append(any, `routing_destination_id IN (SELECT value FROM json_each(?))`,
				`EXISTS(SELECT 1 FROM telephony_call_owners o WHERE o.call_id=calls.id AND o.destination_id IN (SELECT value FROM json_each(?)))`)
			args = append(args, string(named), string(named))
		}
		where += ` AND (` + strings.Join(any, ` OR `) + `)`
	}
	rows, err := c.db.QueryContext(ctx, `SELECT id,placed_at FROM calls INDEXED BY `+index+` WHERE `+where+` ORDER BY placed_at DESC,id DESC LIMIT ?`, append(args, f.Limit+1)...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	page := []callRow{}
	for rows.Next() {
		row := callRow{ProjectID: project}
		if err := rows.Scan(&row.ID, &row.PlacedAt); err != nil {
			return nil, "", err
		}
		page = append(page, row)
	}
	if err := rows.Err(); err != nil || len(page) <= f.Limit {
		return page, "", err
	}
	page = page[:f.Limit]
	last := page[len(page)-1]
	return page, callListCursor{last.PlacedAt, last.ID}.String(), nil
}

// destinationsNamed matches names here because SQLite ignores case only for
// unaccented letters.
func (c *callsDB) destinationsNamed(ctx context.Context, project, text string) ([]string, error) {
	rows, err := c.db.QueryContext(ctx, `SELECT id,name FROM routing_destinations WHERE project_id=?`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	text = strings.ToLower(text)
	var ids []string
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		if strings.Contains(strings.ToLower(name), text) {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

// operatorCallList is GET /calls for an operator. The plain list is the shared
// read model that live screens reload; the rest is read for this request.
func (a *App) operatorCallList(r *http.Request, project string, f callListFilter) ([]callRow, string, error) {
	db := a.readDB()
	if f.plain() {
		model, _, err := a.phoneCallRead(r, project, callListLimit, false)
		if err != nil || len(model.rows) < callListLimit {
			return model.rows, "", err
		}
		last := model.rows[len(model.rows)-1]
		cursor := callListCursor{last.PlacedAt, last.ID}
		var more bool
		err = db.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM calls INDEXED BY idx_calls_log WHERE project_id=? AND ingress_path<>'ring_group' AND (placed_at,id)<(?,?))`, project, cursor.PlacedAt, cursor.ID).Scan(&more)
		if err != nil || !more {
			return model.rows, "", err
		}
		return model.rows, cursor.String(), nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), callListTimeout)
	defer cancel()
	page, next, err := db.searchCallIDs(ctx, project, f)
	if err != nil {
		return nil, "", err
	}
	if err = a.attachTransfers(project, page); err != nil {
		return nil, "", err
	}
	permissions, err := a.loadPhoneReadPermissions(project, page, nil)
	if err != nil {
		return nil, "", err
	}
	model, err := a.upgradePhoneCallRead(r, project, callReadModel{project: project, rows: page, permissions: permissions})
	return model.rows, next, err
}

// attachHandledBy tells an operator who has or had each call: a person, an AI
// agent or an outside number. A call that nobody took has no entry.
func (a *App) attachHandledBy(project string, rows []callRow, out []map[string]any) {
	index := map[string]int{}
	args := []any{project}
	for i := range rows {
		// Whoever placed an outbound call has it from the start.
		if rows[i].Direction != "inbound" || callReached(&rows[i]) {
			index[rows[i].ID] = i
			args = append(args, rows[i].ID)
		}
	}
	if len(index) == 0 {
		return
	}
	result, err := a.readDB().db.Query(`SELECT c.id,COALESCE(c.agent_id,0),COALESCE(o.principal,''),COALESCE(o.destination_id,''),COALESCE(od.name,''),COALESCE(c.routing_destination_id,''),COALESCE(d.name,'')
		FROM calls c LEFT JOIN telephony_call_owners o ON o.call_id=c.id
		LEFT JOIN routing_destinations od ON od.id=o.destination_id AND od.project_id=c.project_id
		LEFT JOIN routing_destinations d ON d.id=c.routing_destination_id AND d.project_id=c.project_id
		WHERE +c.project_id=? AND c.id IN (`+phonePlaceholders(len(args)-1)+`)`, args...)
	if err != nil {
		return
	}
	defer result.Close()
	for result.Next() {
		var call, principal, ownerDestination, ownerName, destination, name string
		var agent int64
		if err = result.Scan(&call, &agent, &principal, &ownerDestination, &ownerName, &destination, &name); err != nil {
			return
		}
		i := index[call]
		by := map[string]string{"id": destination, "name": name}
		switch rows[i].PeerKind {
		case peerKindHuman:
			by["kind"] = "person"
			var user phoneIdentity
			if principal != "" && json.Unmarshal([]byte(principal), &user) == nil {
				by["id"], by["name"] = firstNonEmpty(ownerDestination, user.SubjectID), firstNonEmpty(ownerName, "User "+user.SubjectID)
			} else if name == "" {
				by["name"] = "Operator"
			}
		case peerKindExternal:
			by["kind"] = "outside_number"
			by["name"] = firstNonEmpty(name, "Outside number")
		default:
			by["kind"] = "ai"
			if name == "" {
				by["name"] = "AI agent"
				if agent > 0 {
					by["id"] = strconv.FormatInt(agent, 10)
					by["name"] += " #" + by["id"]
				}
			}
		}
		out[i]["handled_by"] = by
	}
}

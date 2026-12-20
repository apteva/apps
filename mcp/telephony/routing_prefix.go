package main

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

func validLinePrefix(s string) bool {
	return len(s) >= 2 && len(s) < 128 && strings.HasSuffix(s, "-") && routingIDPattern.MatchString(s)
}

func validateLinePrefixes(prefixes []string) error {
	if len(prefixes) > 100 {
		return errors.New("at most 100 destination_prefixes")
	}
	seen := map[string]bool{}
	for _, p := range prefixes {
		if !validLinePrefix(p) || seen[p] {
			return errors.New("destination_prefixes must be unique 2–127 character ID prefixes ending in '-'")
		}
		seen[p] = true
	}
	return nil
}

func matchesLinePrefix(prefixes []string, id string) bool {
	if !routingIDPattern.MatchString(id) {
		return false
	}
	for _, p := range prefixes {
		if validLinePrefix(p) && len(id) > len(p) && strings.HasPrefix(id, p) {
			return true
		}
	}
	return false
}

// A shared queue may contain callers on different published versions. Match
// their pinned steps, then wake just those pending rounds. Keep the advisory
// hint on each decision so one centre never receives another centre's ID.
func (a *App) wakeMatchingRounds(project string, lines []string, reason string) (int, error) {
	if len(lines) == 0 {
		return 0, nil
	}
	rows, err := a.db().db.Query(`SELECT d.id,d.node_id,e.context_json FROM routing_decisions d JOIN call_route_executions e ON e.call_id=d.call_id WHERE d.project_id=? AND d.queue_id<>'' AND d.status='pending'`, project)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type hit struct{ decision, line, queue string }
	var hits []hit
	for rows.Next() {
		var id, node, raw string
		if err = rows.Scan(&id, &node, &raw); err != nil {
			return 0, err
		}
		var ex routingExecutionContext
		if err = json.Unmarshal([]byte(raw), &ex); err != nil {
			return 0, err
		}
		n, e := decisionNode(ex, node)
		if e != nil || n.Type != "queue" {
			continue
		}
		q, c, e := parseQueueNode(n)
		if e != nil {
			continue
		}
		for _, line := range lines {
			allowed := containsString(c.Destinations, line) || matchesLinePrefix(c.Prefixes, line)
			if q.Selection == "ring_group" {
				for _, m := range ex.Definition.Groups[q.RingGroupID].Members {
					if m.Enabled && m.DestinationID == line {
						allowed = true
						break
					}
				}
			}
			if allowed {
				hits = append(hits, hit{id, line, q.QueueID})
				break
			}
		}
	}
	if err = rows.Err(); err != nil || len(hits) == 0 {
		return 0, err
	}
	tx, err := a.db().db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := ringTime(time.Now())
	count := 0
	summaries := map[string]string{}
	for _, h := range hits {
		res, e := tx.Exec(`UPDATE routing_decisions SET not_before='',line_wake_id=?,line_wake_reason=?,line_wake_at=? WHERE project_id=? AND id=? AND status='pending'`, h.line, reason, now, project, h.decision)
		if e != nil {
			return 0, e
		}
		n, _ := res.RowsAffected()
		count += int(n)
		if n > 0 {
			summaries[h.queue] = h.line
		}
	}
	// Preserve the queue's last-wake summary for operators. A Function only
	// receives the hint stored on its own decision.
	for queue, line := range summaries {
		if _, err = tx.Exec(`UPDATE call_queues SET wake_destination_id=?,wake_reason=?,woken_at=? WHERE project_id=? AND id=?`, line, reason, now, project, queue); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	if count > 0 {
		a.wakeRouting(project)
	}
	return count, nil
}

func (ex routingExecutionContext) callDestination(id string) (routingDestinationRow, bool) {
	if ex.AcceptedLine != nil && ex.AcceptedLine.ID == id {
		return *ex.AcceptedLine, true
	}
	d, ok := ex.Definition.Destinations[id]
	return d, ok
}

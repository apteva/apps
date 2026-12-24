package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/apteva/apps/mcp/database/enginehost/engine"
)

// The slow-query log keeps, per scope, the most recent operations that took
// at least the configured threshold. It lives in memory only: a restart
// empties it. It records the shape of a query (fields and operators, never
// values) so the panel can show what was slow without exposing data.
const slowLogSize = 300

type slowPlan struct {
	Index   string   `json:"index,omitempty"`
	Indexed bool     `json:"indexed"`
	Sort    bool     `json:"sort,omitempty"`
	Steps   []string `json:"steps,omitempty"`
}

type slowEntry struct {
	ID         int64     `json:"id"`
	At         time.Time `json:"at"`
	Op         string    `json:"op"`
	Database   string    `json:"database"`
	Collection string    `json:"collection,omitempty"`
	Caller     string    `json:"caller"`
	TotalMS    int64     `json:"totalMs"`
	WaitMS     int64     `json:"waitMs"`
	Forwarded  bool      `json:"forwarded,omitempty"`
	Failed     bool      `json:"failed,omitempty"`
	Error      string    `json:"error,omitempty"`
	Where      []string  `json:"where,omitempty"`
	OrderBy    []string  `json:"orderBy,omitempty"`
	GroupBy    []string  `json:"groupBy,omitempty"`
	Limit      int       `json:"limit,omitempty"`
	Joins      int       `json:"joins,omitempty"`
	Pipeline   bool      `json:"pipeline,omitempty"`
	Rows       *int      `json:"rows,omitempty"`
	Plan       *slowPlan `json:"plan,omitempty"`
}

type slowLog struct {
	mu        sync.Mutex
	threshold time.Duration
	next      int64
	byScope   map[string][]*slowEntry
	explain   func(ctx context.Context, scope string, r engine.Request) (any, error)
}

func newSlowLog(threshold time.Duration, explain func(context.Context, string, engine.Request) (any, error)) *slowLog {
	return &slowLog{threshold: threshold, byScope: map[string][]*slowEntry{}, explain: explain}
}

func slowThresholdFrom(config map[string]string) (time.Duration, error) {
	v := strings.TrimSpace(config["slow_query_ms"])
	if v == "" {
		return slowOperation, nil
	}
	n, e := strconv.Atoi(v)
	if e != nil || n < 50 || n > 60000 {
		return 0, fmt.Errorf("slow_query_ms must be 50 to 60000")
	}
	return time.Duration(n) * time.Millisecond, nil
}

// slowOps are the operations worth logging: reads and record writes. Schema,
// backup and placement operations are slow by nature and are left out.
var slowOps = map[string]bool{"find": true, "get": true, "count": true, "aggregate": true, "batch": true, "related_read": true, "joined_page": true, "joined_aggregate": true, "query": true, "insert": true, "update": true, "delete": true, "upsert": true}

func callerLabel(ctx context.Context) string {
	c := sdk.CallerFrom(ctx)
	switch {
	case c == nil:
		return "dashboard"
	case c.AppName != "":
		return "app " + c.AppName
	case c.AgentID > 0:
		return fmt.Sprintf("agent %d", c.AgentID)
	}
	return "platform"
}

// record adds an operation to the log when it was slow enough.
func (l *slowLog) record(ctx context.Context, scope, op string, r engine.Request, total, wait time.Duration, forwarded bool, out any, failure error) {
	if l == nil || !slowOps[op] || total < l.threshold {
		return
	}
	db := r.Database
	if db == "" {
		db = "default"
	}
	entry := &slowEntry{At: time.Now().UTC().Add(-total), Op: op, Database: db, Collection: r.Collection, Caller: callerLabel(ctx),
		TotalMS: total.Milliseconds(), WaitMS: wait.Milliseconds(), Forwarded: forwarded, Failed: failure != nil,
		Where: filterShape(r.Where), Limit: r.Limit, Joins: len(r.Joins), Pipeline: r.Pipeline != nil || len(r.Nodes) > 0, GroupBy: append([]string(nil), r.GroupBy...)}
	if failure != nil {
		var known *engine.Error
		if errors.As(failure, &known) {
			entry.Error = known.Code
		} else {
			entry.Error = "storage_error"
		}
	}
	for _, o := range r.OrderBy {
		d := o.Direction
		if d == "" {
			d = "asc"
		}
		entry.OrderBy = append(entry.OrderBy, o.Field+" "+d)
	}
	if m, ok := out.(map[string]any); ok {
		if recs, ok := m["records"].([]engine.Record); ok {
			n := len(recs)
			entry.Rows = &n
		}
	}
	l.mu.Lock()
	l.next++
	entry.ID = l.next
	list := append(l.byScope[scope], entry)
	if len(list) > slowLogSize {
		list = append([]*slowEntry(nil), list[len(list)-slowLogSize:]...)
	}
	l.byScope[scope] = list
	l.mu.Unlock()
	// The plan is looked up afterwards, so a slow call is not made slower.
	// Only plain collection reads and writes have one to show.
	if l.explain != nil && r.Collection != "" && !forwarded && len(r.Joins) == 0 && r.Pipeline == nil && (op == "find" || op == "count" || op == "update" || op == "delete" || op == "aggregate") {
		q := engine.Request{Database: db, Collection: r.Collection}
		q.Where, q.OrderBy = r.Where, r.OrderBy
		go func() {
			explainCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			raw, e := l.explain(explainCtx, scope, q)
			if e != nil {
				return
			}
			if p := normalizePlan(raw); p != nil {
				l.mu.Lock()
				entry.Plan = p
				l.mu.Unlock()
			}
		}()
	}
}

// list returns the scope's entries, slowest or newest first, optionally for
// one database and collection.
func (l *slowLog) list(scope, database, collection, order string, limit int) map[string]any {
	if l == nil {
		return map[string]any{"entries": []slowEntry{}, "total": 0, "thresholdMs": slowOperation.Milliseconds(), "kept": slowLogSize}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []slowEntry{}
	for _, e := range l.byScope[scope] {
		if database != "" && e.Database != database || collection != "" && e.Collection != collection {
			continue
		}
		c := *e
		if e.Plan != nil {
			p := *e.Plan
			c.Plan = &p
		}
		out = append(out, c)
	}
	if order == "slowest" {
		sort.SliceStable(out, func(i, j int) bool { return out[i].TotalMS > out[j].TotalMS })
	} else {
		sort.SliceStable(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	}
	total := len(out)
	if limit <= 0 || limit > slowLogSize {
		limit = 100
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return map[string]any{"entries": out, "total": total, "thresholdMs": l.threshold.Milliseconds(), "kept": slowLogSize}
}

func (l *slowLog) clear(scope string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	delete(l.byScope, scope)
	l.mu.Unlock()
}

// filterShape writes a filter as "field op" terms, without values.
func filterShape(f *engine.Filter) []string {
	if f == nil {
		return nil
	}
	var out []string
	var walk func(f engine.Filter, depth int)
	walk = func(f engine.Filter, depth int) {
		if len(out) >= 12 || depth > 4 {
			return
		}
		switch {
		case len(f.And) > 0:
			for _, x := range f.And {
				walk(x, depth+1)
			}
		case len(f.Or) > 0:
			parts := []string{}
			for _, x := range f.Or {
				for _, s := range filterShape(&x) {
					parts = append(parts, s)
				}
			}
			out = append(out, "("+strings.Join(parts, " or ")+")")
		case f.Exists != nil:
			out = append(out, "exists "+f.Exists.Collection)
		case f.NotExists != nil:
			out = append(out, "not exists "+f.NotExists.Collection)
		case f.Field != "" || len(f.Fields) > 0:
			name := f.Field
			if name == "" {
				name = strings.Join(f.Fields, "|")
			}
			op := f.Op
			if op == "" {
				op = "eq"
			}
			out = append(out, name+" "+op)
		}
	}
	walk(*f, 0)
	return out
}

// normalizePlan turns each adapter's explain output into one small shape.
func normalizePlan(raw any) *slowPlan {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	p := &slowPlan{}
	if steps, ok := m["steps"].([]string); ok {
		p.Steps = steps
		p.Indexed, _ = m["indexedLookup"].(bool)
		for _, s := range steps {
			p.Sort = p.Sort || strings.Contains(s, "TEMP B-TREE")
			if i := strings.Index(s, " INDEX "); i >= 0 {
				name := strings.Fields(s[i+7:])
				if len(name) > 0 {
					p.Index = strings.Trim(name[0], `"`)
				}
			}
		}
		return p
	}
	if v, ok := m["plan"]; ok {
		if b, e := jsonRoundTrip(v); e == nil {
			if s, ok := b["index"].(string); ok {
				p.Index = s
			}
			p.Indexed, _ = b["indexedLookup"].(bool)
			p.Sort, _ = b["sort"].(bool)
		}
		return p
	}
	return nil
}

package main

// Home widget endpoints (0.18.0): traffic, needs attention and recent
// requests. Each one answers for the request's project, or with scope=global
// for every project the platform lists for the signed-in viewer, optionally
// narrowed to one project_id from that list.

import (
	"database/sql"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type widgetProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type widgetScope struct {
	ids      []string
	names    map[string]string
	list     []widgetProject
	selected string
	global   bool
}

func requestUserID(r *http.Request) int64 {
	raw := strings.TrimSpace(r.Header.Get("X-User-ID"))
	if raw == "" {
		raw = strings.TrimSpace(r.Header.Get("X-Apteva-User-ID"))
	}
	id, _ := strconv.ParseInt(raw, 10, 64)
	return id
}

// resolveWidgetScope writes the error itself and returns ok=false on failure.
// All projects comes only from the platform's list for the viewer's session,
// never from the browser; a project-pinned install sees only its project.
func (a *App) resolveWidgetScope(w http.ResponseWriter, r *http.Request) (*widgetScope, bool) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET only")
		return nil, false
	}
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	if scope != "" && scope != "global" {
		httpErr(w, http.StatusBadRequest, "scope must be global when provided")
		return nil, false
	}
	if scope == "" {
		pid, err := a.projectFromRequest(r)
		if err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return nil, false
		}
		return &widgetScope{ids: []string{pid}, names: map[string]string{}, list: []widgetProject{}}, true
	}
	if strings.TrimSpace(r.Header.Get("X-Apteva-Issuer-App")) != "" || strings.TrimSpace(r.Header.Get("X-Apteva-Issuer-Install-ID")) != "" {
		httpErr(w, http.StatusForbidden, "All projects views are unavailable to delegated application users")
		return nil, false
	}
	if requestUserID(r) <= 0 {
		httpErr(w, http.StatusUnauthorized, "authenticated user required")
		return nil, false
	}
	ctx := a.ctx.WithUserSession(r)
	if ctx == nil || ctx.PlatformAPI() == nil {
		httpErr(w, http.StatusServiceUnavailable, "platform unavailable")
		return nil, false
	}
	projects, err := ctx.PlatformAPI().ListProjects()
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "unable to list projects")
		return nil, false
	}
	pinned := strings.TrimSpace(a.ctx.CurrentProject())
	out := &widgetScope{names: map[string]string{}, ids: []string{}, list: []widgetProject{}, global: true}
	for _, p := range projects {
		id := strings.TrimSpace(p.ID)
		if id == "" || (pinned != "" && id != pinned) {
			continue
		}
		if _, seen := out.names[id]; seen {
			continue
		}
		out.names[id] = p.Name
		out.ids = append(out.ids, id)
		out.list = append(out.list, widgetProject{ID: id, Name: p.Name})
	}
	out.selected = strings.TrimSpace(r.URL.Query().Get("project_id"))
	if out.selected != "" {
		if _, ok := out.names[out.selected]; !ok {
			httpErr(w, http.StatusForbidden, "project is not visible to this user")
			return nil, false
		}
		out.ids = []string{out.selected}
	}
	return out, true
}

func (s *widgetScope) envelope(body map[string]any) map[string]any {
	if s.global {
		body["projects"] = s.list
		body["selected_project_id"] = s.selected
	}
	return body
}

func inClause(ids []string) (string, []any) {
	marks := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		marks[i], args[i] = "?", id
	}
	return "(" + strings.Join(marks, ",") + ")", args
}

const sqlTime = "2006-01-02 15:04:05"

func isRefusal(status int) bool { return status == 401 || status == 403 || status == 429 }

func p95(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	idx := (len(values)*95+99)/100 - 1
	if idx < 0 {
		idx = 0
	}
	return values[idx]
}

type widgetAPI struct {
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name,omitempty"`
	APIID       int64  `json:"api_id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
}

// widgetAPIs maps api id to the API's display fields for the scope.
func widgetAPIs(db *sql.DB, s *widgetScope) (map[int64]*widgetAPI, []*API, error) {
	byID := map[int64]*widgetAPI{}
	var all []*API
	for _, pid := range s.ids {
		rows, err := dbListAPIs(db, pid)
		if err != nil {
			return nil, nil, err
		}
		for _, api := range rows {
			byID[api.ID] = &widgetAPI{ProjectID: pid, ProjectName: s.names[pid], APIID: api.ID, Name: api.Name, Slug: api.Slug}
			all = append(all, api)
		}
	}
	return byID, all, nil
}

type trafficTotals struct {
	Requests int64 `json:"requests"`
	Errors   int64 `json:"errors"`
	Refused  int64 `json:"refused"`
	P95MS    int64 `json:"p95_ms"`
}

type trafficHour struct {
	Hour     string `json:"hour"`
	Requests int64  `json:"requests"`
	Errors   int64  `json:"errors"`
	Refused  int64  `json:"refused"`
}

type trafficAPI struct {
	widgetAPI
	trafficTotals
}

// GET /widgets/traffic — the last 24 hours against the 24 before, per hour
// and per API.
func (a *App) handleWidgetTraffic(w http.ResponseWriter, r *http.Request) {
	s, ok := a.resolveWidgetScope(w, r)
	if !ok {
		return
	}
	db := a.ctx.AppDB()
	out, err := widgetTraffic(db, s, time.Now().UTC())
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, s.envelope(out))
}

func widgetTraffic(db *sql.DB, s *widgetScope, now time.Time) (map[string]any, error) {
	flushRequestLogs(db)
	apis, _, err := widgetAPIs(db, s)
	if err != nil {
		return nil, err
	}
	end := now.Truncate(time.Hour).Add(time.Hour)
	start := end.Add(-24 * time.Hour)
	prevStart := start.Add(-24 * time.Hour)
	hours := make([]*trafficHour, 24)
	hourIndex := map[string]int{}
	for i := range hours {
		h := start.Add(time.Duration(i) * time.Hour)
		hours[i] = &trafficHour{Hour: h.Format(time.RFC3339)}
		hourIndex[h.Format("2006-01-02 15")] = i
	}
	totals, previous := trafficTotals{}, trafficTotals{}
	var durations, prevDurations []int64
	perAPI := map[int64]*trafficAPI{}
	perAPIDurations := map[int64][]int64{}
	if len(s.ids) > 0 {
		in, args := inClause(s.ids)
		args = append(args, prevStart.Format(sqlTime))
		rows, err := db.Query(`SELECT COALESCE(api_id,0), status_code, duration_ms, created_at FROM api_request_logs
			WHERE project_id IN `+in+` AND created_at >= ?`, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		startText := start.Format(sqlTime)
		for rows.Next() {
			var apiID, duration int64
			var status int
			var created string
			if err := rows.Scan(&apiID, &status, &duration, &created); err != nil {
				return nil, err
			}
			current := created >= startText
			t := &previous
			if current {
				t = &totals
			}
			t.Requests++
			if status >= 500 {
				t.Errors++
			}
			if isRefusal(status) {
				t.Refused++
			}
			if status != 101 {
				if current {
					durations = append(durations, duration)
				} else {
					prevDurations = append(prevDurations, duration)
				}
			}
			if !current {
				continue
			}
			if len(created) >= 13 {
				if i, ok := hourIndex[created[:13]]; ok {
					hours[i].Requests++
					if status >= 500 {
						hours[i].Errors++
					}
					if isRefusal(status) {
						hours[i].Refused++
					}
				}
			}
			info, ok := apis[apiID]
			if !ok {
				continue
			}
			row := perAPI[apiID]
			if row == nil {
				row = &trafficAPI{widgetAPI: *info}
				perAPI[apiID] = row
			}
			row.Requests++
			if status >= 500 {
				row.Errors++
			}
			if isRefusal(status) {
				row.Refused++
			}
			if status != 101 {
				perAPIDurations[apiID] = append(perAPIDurations[apiID], duration)
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	totals.P95MS, previous.P95MS = p95(durations), p95(prevDurations)
	list := make([]*trafficAPI, 0, len(apis))
	for id, info := range apis {
		row := perAPI[id]
		if row == nil {
			row = &trafficAPI{widgetAPI: *info}
		}
		row.P95MS = p95(perAPIDurations[id])
		list = append(list, row)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Requests != list[j].Requests {
			return list[i].Requests > list[j].Requests
		}
		return list[i].Name < list[j].Name
	})
	return map[string]any{
		"window_hours": 24, "from": start.Format(time.RFC3339), "to": end.Format(time.RFC3339),
		"totals": totals, "previous": previous, "hourly": hours, "apis": list,
	}, nil
}

type attentionItem struct {
	Kind        string `json:"kind"`
	Severity    string `json:"severity"` // error, warn, info
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name,omitempty"`
	APIID       int64  `json:"api_id"`
	APIName     string `json:"api_name"`
	Title       string `json:"title"`
	Detail      string `json:"detail,omitempty"`
	Tab         string `json:"tab"`
}

var refusalCodePattern = regexp.MustCompile(`^\[([A-Za-z0-9_.:-]+)\]`)

func refusalReason(status int, errText string) string {
	if m := refusalCodePattern.FindStringSubmatch(strings.TrimSpace(errText)); m != nil {
		return m[1]
	}
	switch status {
	case 401:
		return "unauthorized"
	case 403:
		return "forbidden"
	default:
		return "rate_limited"
	}
}

// GET /widgets/attention — what someone should act on, worst first.
func (a *App) handleWidgetAttention(w http.ResponseWriter, r *http.Request) {
	s, ok := a.resolveWidgetScope(w, r)
	if !ok {
		return
	}
	items, err := widgetAttention(a.ctx.AppDB(), s, time.Now().UTC())
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, s.envelope(map[string]any{"items": items, "count": len(items)}))
}

func widgetAttention(db *sql.DB, s *widgetScope, now time.Time) ([]*attentionItem, error) {
	flushRequestLogs(db)
	apis, all, err := widgetAPIs(db, s)
	if err != nil {
		return nil, err
	}
	items := []*attentionItem{}
	add := func(api *widgetAPI, kind, severity, title, detail, tab string) {
		items = append(items, &attentionItem{Kind: kind, Severity: severity, ProjectID: api.ProjectID, ProjectName: api.ProjectName,
			APIID: api.APIID, APIName: api.Name, Title: title, Detail: detail, Tab: tab})
	}

	if len(s.ids) > 0 {
		since := now.Add(-24 * time.Hour).Format(sqlTime)
		in, args := inClause(s.ids)
		args = append(args, since)
		// Server errors per route in the last 24 hours.
		rows, err := db.Query(`SELECT COALESCE(l.api_id,0), COALESCE(l.route_id,0), COALESCE(r.method,l.method), COALESCE(r.path_pattern,''),
			COUNT(*), SUM(CASE WHEN l.status_code>=500 THEN 1 ELSE 0 END), MAX(CASE WHEN l.status_code>=500 THEN l.created_at ELSE '' END)
			FROM api_request_logs l LEFT JOIN api_routes r ON r.id=l.route_id
			WHERE l.project_id IN `+in+` AND l.created_at >= ?
			GROUP BY l.api_id, l.route_id HAVING SUM(CASE WHEN l.status_code>=500 THEN 1 ELSE 0 END) > 0
			ORDER BY 6 DESC LIMIT 20`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var apiID, routeID, total, errs int64
			var method, pattern, last string
			if err := rows.Scan(&apiID, &routeID, &method, &pattern, &total, &errs, &last); err != nil {
				rows.Close()
				return nil, err
			}
			api, ok := apis[apiID]
			if !ok {
				continue
			}
			target := strings.TrimSpace(method + " " + pattern)
			if pattern == "" {
				target = "Unmatched requests"
			}
			add(api, "server_errors", "error", fmt.Sprintf("%s: %d server error%s", target, errs, plural(errs)),
				fmt.Sprintf("%d%% of %d requests in the last 24 hours", errs*100/max64(total, 1), total), "logs")
		}
		rows.Close()

		// Refusals per API and reason in the last 24 hours: flagged from 10
		// refusals and at least 5% of that API's requests.
		apiTotals := map[int64]int64{}
		trows, err := db.Query(`SELECT COALESCE(api_id,0), COUNT(*) FROM api_request_logs WHERE project_id IN `+in+` AND created_at >= ? GROUP BY api_id`, args...)
		if err != nil {
			return nil, err
		}
		for trows.Next() {
			var id, n int64
			if err := trows.Scan(&id, &n); err != nil {
				trows.Close()
				return nil, err
			}
			apiTotals[id] = n
		}
		trows.Close()
		rrows, err := db.Query(`SELECT COALESCE(api_id,0), status_code, error FROM api_request_logs
			WHERE project_id IN `+in+` AND created_at >= ? AND status_code IN (401,403,429)`, args...)
		if err != nil {
			return nil, err
		}
		type key struct {
			api    int64
			reason string
		}
		counts := map[key]int64{}
		for rrows.Next() {
			var id int64
			var status int
			var errText string
			if err := rrows.Scan(&id, &status, &errText); err != nil {
				rrows.Close()
				return nil, err
			}
			counts[key{id, refusalReason(status, errText)}]++
		}
		rrows.Close()
		keys := make([]key, 0, len(counts))
		for k := range counts {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return counts[keys[i]] > counts[keys[j]] })
		for _, k := range keys {
			n := counts[k]
			api, ok := apis[k.api]
			if !ok || n < 10 || n*20 < apiTotals[k.api] {
				continue
			}
			add(api, "refusals", "warn", fmt.Sprintf("%d request%s refused: %s", n, plural(n), k.reason),
				fmt.Sprintf("%d%% of %d requests in the last 24 hours", n*100/max64(apiTotals[k.api], 1), apiTotals[k.api]), "logs")
		}
	}

	for _, api := range all {
		info := apis[api.ID]
		if api.Status == "active" && api.Hostname != "" {
			switch {
			case strings.HasPrefix(api.DNSStatus, "error:") || strings.HasPrefix(api.IngressStatus, "error:"):
				reason := strings.TrimPrefix(firstNonEmpty(api.DNSStatus, api.IngressStatus), "error:")
				if strings.HasPrefix(api.IngressStatus, "error:") && !strings.HasPrefix(api.DNSStatus, "error:") {
					reason = strings.TrimPrefix(api.IngressStatus, "error:")
				}
				add(info, "address", "error", api.Hostname+": address setup failed", strings.TrimSpace(reason), "settings")
			case api.IngressStatus == "":
				add(info, "address", "info", api.Hostname+": DNS and TLS still pending", "Calls to this hostname may fail until setup finishes.", "settings")
			}
		}
		stages, err := dbListStages(db, info.ProjectID, api.ID)
		if err != nil {
			return nil, err
		}
		if len(stages) > 0 {
			configs, err := dbListConfigurations(db, info.ProjectID, api.ID)
			if err != nil {
				return nil, err
			}
			var latest *APIConfiguration
			versions := map[int64]int64{}
			for _, c := range configs {
				versions[c.ID] = c.Version
				if latest == nil || c.ID > latest.ID {
					latest = c
				}
			}
			for _, st := range stages {
				if st.Status != "active" || latest == nil || st.ConfigurationID == latest.ID {
					continue
				}
				add(info, "stage_behind", "info", fmt.Sprintf("Stage %s runs v%d; v%d is available", st.Name, versions[st.ConfigurationID], latest.Version),
					"Promote it when the newer configuration is ready.", "stages")
			}
		}
		keys, err := dbListAPIKeys(db, info.ProjectID, api.ID)
		if err != nil {
			return nil, err
		}
		for _, k := range keys {
			if k.Status != "active" || k.ExpiresAt == "" {
				continue
			}
			exp, ok := parseWidgetTime(k.ExpiresAt)
			if !ok || exp.Before(now) || exp.After(now.Add(7*24*time.Hour)) {
				continue
			}
			days := int(exp.Sub(now).Hours() / 24)
			when := "today"
			if days == 1 {
				when = "tomorrow"
			} else if days > 1 {
				when = fmt.Sprintf("in %d days", days)
			}
			add(info, "key_expiring", "warn", fmt.Sprintf("Key %s expires %s", firstNonEmpty(k.Name, k.KeyPrefix), when),
				"Callers using it are refused after "+exp.Format("Jan 2, 15:04 UTC")+".", "keys")
		}
	}
	rank := map[string]int{"error": 0, "warn": 1, "info": 2}
	sort.SliceStable(items, func(i, j int) bool { return rank[items[i].Severity] < rank[items[j].Severity] })
	return items, nil
}

func parseWidgetTime(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, sqlTime, "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, strings.TrimSpace(s)); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

type recentRequest struct {
	*RequestLog
	APIName     string `json:"api_name"`
	APISlug     string `json:"api_slug"`
	ProjectName string `json:"project_name,omitempty"`
}

// GET /widgets/recent?limit=20 — the newest requests across APIs.
func (a *App) handleWidgetRecent(w http.ResponseWriter, r *http.Request) {
	s, ok := a.resolveWidgetScope(w, r)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	rows, err := widgetRecent(a.ctx.AppDB(), s, limit)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, s.envelope(map[string]any{"requests": rows, "count": len(rows)}))
}

func widgetRecent(db *sql.DB, s *widgetScope, limit int) ([]*recentRequest, error) {
	flushRequestLogs(db)
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	out := []*recentRequest{}
	if len(s.ids) == 0 {
		return out, nil
	}
	apis, _, err := widgetAPIs(db, s)
	if err != nil {
		return nil, err
	}
	in, args := inClause(s.ids)
	args = append(args, limit)
	rows, err := db.Query(`SELECT id, project_id, COALESCE(api_id,0), COALESCE(route_id,0), hostname, method, path,
		status_code, target_kind, target_ref, auth_kind, subject, duration_ms, error, request_id, created_at
		FROM api_request_logs WHERE project_id IN `+in+` ORDER BY id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var l RequestLog
		if err := rows.Scan(&l.ID, &l.ProjectID, &l.APIID, &l.RouteID, &l.Hostname, &l.Method, &l.Path,
			&l.StatusCode, &l.TargetKind, &l.TargetRef, &l.AuthKind, &l.Subject, &l.DurationMS, &l.Error, &l.RequestID, &l.CreatedAt); err != nil {
			return nil, err
		}
		row := &recentRequest{RequestLog: &l, ProjectName: s.names[l.ProjectID]}
		if api, ok := apis[l.APIID]; ok {
			row.APIName, row.APISlug = api.Name, api.Slug
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func plural(n int64) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

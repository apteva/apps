package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

type MetricDefinition struct {
	ID          int64          `json:"id"`
	ProjectID   string         `json:"project_id"`
	Key         string         `json:"key"`
	Label       string         `json:"label"`
	Description string         `json:"description,omitempty"`
	Expression  map[string]any `json:"expression"`
	Unit        string         `json:"unit"`
	Format      string         `json:"format"`
	Currency    string         `json:"currency,omitempty"`
	CreatedAt   int64          `json:"created_at"`
	UpdatedAt   int64          `json:"updated_at"`
}

func (a *App) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if !requireUser(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	// No project context at all means the install-wide catalog that global
	// widgets read. Decide that before writing anything, so the request gets
	// one answer, not an error followed by a body.
	project := globalMetricProject
	if r.URL.Query().Get("scope") == "global" {
		if _, ok := requestScope(w, r); !ok {
			return
		}
	} else if requestHasProjectContext(r) && r.URL.Query().Get("project_id") != globalMetricProject {
		var ok bool
		if project, ok = requireRequestProject(w, r); !ok {
			return
		}
	}
	switch r.Method {
	case http.MethodGet:
		rows, err := listMetricDefinitions(requestReadDB(r), project)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, map[string]any{"metrics": rows})
	case http.MethodPost, http.MethodPut:
		var in MetricDefinition
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&in); err != nil {
			http.Error(w, "invalid JSON", 400)
			return
		}
		in.ProjectID = project
		in.Currency = strings.ToUpper(strings.TrimSpace(in.Currency))
		if strings.TrimSpace(in.Label) == "" {
			in.Label = in.Key
		}
		if err := validateMetricDefinition(in); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if err := validateMetricMoney(requestReadDB(r), in); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		out, err := upsertMetricDefinition(requestWriteDB(r), in)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, out)
	case http.MethodDelete:
		key := r.URL.Query().Get("key")
		user, err := metricUser(requestReadDB(r), project, key)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		if user != "" {
			http.Error(w, "still used by "+user, http.StatusConflict)
			return
		}
		result, err := requestWriteDB(r).Exec(`DELETE FROM metric_definitions WHERE project_id=? AND key=?`, project, key)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		if n, _ := result.RowsAffected(); n == 0 {
			http.Error(w, "metric not found", 404)
			return
		}
		writeJSON(w, map[string]any{"deleted": key})
	default:
		http.Error(w, "GET, POST, PUT or DELETE only", http.StatusMethodNotAllowed)
	}
}

// handleGlobalMetric evaluates one global metric definition over the projects
// visible to this global install. It never accepts a caller-supplied project
// list, so the platform remains the authority for visibility.
func (a *App) handleGlobalMetric(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	key := strings.TrimSpace(r.URL.Query().Get("metric"))
	if key == "" {
		http.Error(w, "metric is required", 400)
		return
	}
	projects, ok := globalViewerProjects(w, r)
	if !ok {
		return
	}
	ids, ok := globalProjectIDs(w, projects, r.URL.Query().Get("project_id"))
	if !ok {
		return
	}
	metric, err := getMetricDefinition(requestReadDB(r), "__global__", key)
	if err != nil {
		http.Error(w, "global metric not found", 404)
		return
	}
	f := Filter{ProjectIDs: ids, Since: parseInt64(r.URL.Query().Get("since")), Until: parseInt64(r.URL.Query().Get("until"))}
	value, err := evaluateMetric(requestReadDB(r), "__global__", metric, f, map[string]bool{})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeJSON(w, map[string]any{"metric": metric.Key, "value": value, "unit": metric.Unit, "format": metric.Format, "currency": metric.Currency, "projects": projects})
}

func (a *App) handleGlobalQueryWidget(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	projects, ok := globalViewerProjects(w, r)
	if !ok {
		return
	}
	var body struct {
		Widget    DashboardWidget `json:"widget"`
		ProjectID string          `json:"project_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024)).Decode(&body); err != nil {
		http.Error(w, "invalid JSON", 400)
		return
	}
	ids, ok := globalProjectIDs(w, projects, body.ProjectID)
	if !ok {
		return
	}
	db := requestReadDB(r)
	cfg, err := globalMetricWidgetConfig(db, body.Widget)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	data, err := evaluateWidgetAcrossProjects(db, ids, DashboardWidget{Type: body.Widget.Type, Title: body.Widget.Title, Config: cfg}, nil)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if rows, ok := data["rows"].([]map[string]any); ok && stringConfig(cfg, "by", "") == "project_id" {
		names := map[string]string{}
		for _, p := range projects {
			names[p.ID] = p.Name
		}
		for _, row := range rows {
			if name := names[fmt.Sprint(row["group"])]; name != "" {
				row["label"] = name
			}
		}
	}
	writeJSON(w, data)
}

// globalMetricWidgetConfig checks a global Home widget and fills its
// defaults. Global widgets read saved metrics only: a stat, timeseries or
// table names one metric of the global catalog, or a timeseries lists
// series that each name one. Windows, timezone, month buckets and the
// previous-period comparison work as on a project dashboard.
func globalMetricWidgetConfig(db sqlRunner, w DashboardWidget) (map[string]any, error) {
	if w.Type != "stat" && w.Type != "timeseries" && w.Type != "table" {
		return nil, errors.New("global widgets support stat, timeseries, and table")
	}
	cfg := map[string]any{}
	for k, v := range w.Config {
		cfg[k] = v
	}
	if entries, ok := widgetSeriesEntries(cfg); ok {
		if w.Type != "timeseries" {
			return nil, errors.New("series are only supported on timeseries widgets")
		}
		for i, entry := range entries {
			key, _ := entry["metric"].(string)
			if strings.TrimSpace(key) == "" {
				return nil, fmt.Errorf("series %d: global widgets must reference a calculated metric", i+1)
			}
			if _, err := getMetricDefinition(db, globalMetricProject, key); err != nil {
				return nil, fmt.Errorf("series %q: no global metric with this key", key)
			}
		}
	} else {
		key, _ := cfg["metric"].(string)
		if strings.TrimSpace(key) == "" {
			return nil, errors.New("global widgets must reference a calculated metric")
		}
		if _, err := getMetricDefinition(db, globalMetricProject, key); err != nil {
			return nil, fmt.Errorf("no global metric %q", key)
		}
	}
	if _, ok := cfg["window"]; !ok {
		cfg["window"] = "all"
	}
	if w.Type == "timeseries" {
		if _, ok := cfg["interval"]; !ok {
			cfg["interval"] = "day"
		}
	}
	if w.Type == "table" {
		if _, ok := cfg["by"]; !ok {
			cfg["by"] = "project_id"
		}
		if _, ok := cfg["limit"]; !ok {
			cfg["limit"] = 25
		}
	}
	return cfg, nil
}

func listMetricDefinitions(db sqlRunner, project string) ([]MetricDefinition, error) {
	rows, err := db.Query(`SELECT id,project_id,key,label,description,expression_json,unit,format,currency,created_at,updated_at FROM metric_definitions WHERE project_id=? ORDER BY key`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MetricDefinition{}
	for rows.Next() {
		var m MetricDefinition
		var raw string
		if err := rows.Scan(&m.ID, &m.ProjectID, &m.Key, &m.Label, &m.Description, &raw, &m.Unit, &m.Format, &m.Currency, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &m.Expression); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// metricUser names one thing in the project that reads a metric, or "".
func metricUser(db sqlRunner, project, key string) (string, error) {
	var user string
	err := db.QueryRow(`SELECT 'the metric '||m.label FROM metric_definitions m, json_tree(m.expression_json) j
		 WHERE m.project_id=? AND m.key!=? AND j.key='metric' AND j.value=?
		UNION ALL SELECT 'the widget '||w.title||' on '||d.name FROM dashboard_widgets w JOIN dashboards d ON d.id=w.dashboard_id, json_tree(w.config_json) j
		 WHERE d.project_id=? AND j.key='metric' AND j.value=?
		UNION ALL SELECT 'the goal '||t.name||' of '||o.name FROM objective_targets t JOIN objectives o ON o.id=t.objective_id
		 WHERE o.project_id=? AND o.status!='archived' AND t.retired_at IS NULL AND json_extract(t.query_json,'$.metric')=? LIMIT 1`, project, key, key, project, key, project, key).Scan(&user)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return user, err
}

func getMetricDefinition(db sqlRunner, project, key string) (MetricDefinition, error) {
	var m MetricDefinition
	var raw string
	err := db.QueryRow(`SELECT id,project_id,key,label,description,expression_json,unit,format,currency,created_at,updated_at FROM metric_definitions WHERE project_id=? AND key=?`, project, key).Scan(&m.ID, &m.ProjectID, &m.Key, &m.Label, &m.Description, &raw, &m.Unit, &m.Format, &m.Currency, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal([]byte(raw), &m.Expression); err != nil {
		return m, err
	}
	return m, nil
}

func upsertMetricDefinition(db sqlRunner, m MetricDefinition) (MetricDefinition, error) {
	now := time.Now().UnixMilli()
	raw, _ := json.Marshal(m.Expression)
	_, err := db.Exec(`INSERT INTO metric_definitions(project_id,key,label,description,expression_json,unit,format,currency,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(project_id,key) DO UPDATE SET label=excluded.label,description=excluded.description,expression_json=excluded.expression_json,unit=excluded.unit,format=excluded.format,currency=excluded.currency,updated_at=excluded.updated_at`, m.ProjectID, m.Key, m.Label, m.Description, string(raw), m.Unit, m.Format, m.Currency, now, now)
	if err != nil {
		return m, err
	}
	return getMetricDefinition(db, m.ProjectID, m.Key)
}

func validateMetricDefinition(m MetricDefinition) error {
	if strings.TrimSpace(m.Key) == "" || strings.ContainsAny(m.Key, " /") {
		return errors.New("metric key must be a non-empty identifier")
	}
	if len(m.Expression) == 0 {
		return errors.New("metric expression is required")
	}
	if err := validateMetricExpr(m.Expression, map[string]bool{}); err != nil {
		return err
	}
	if m.Currency != "" && !validCurrencyCode(m.Currency) {
		return errors.New("metric currency must be a three-letter ISO currency code")
	}
	return nil
}
func validateMetricExpr(expr map[string]any, stack map[string]bool) error {
	if key, ok := expr["metric"].(string); ok {
		if key == "" {
			return errors.New("metric reference cannot be empty")
		}
		if stack[key] {
			return fmt.Errorf("metric dependency cycle at %q", key)
		}
		return nil
	}
	if name, ok := expr["context"].(string); ok {
		if name != "elapsed_days" && name != "days_in_period" {
			return fmt.Errorf("unsupported metric context %q; use elapsed_days or days_in_period", name)
		}
		return nil
	}
	if _, ok := expr["source"].(map[string]any); ok {
		return nil
	}
	op, _ := expr["op"].(string)
	supported := map[string]bool{"add": true, "subtract": true, "multiply": true, "divide": true, "safe_divide": true}
	if !supported[op] {
		return fmt.Errorf("unsupported metric operator %q", op)
	}
	left, lok := expr["left"].(map[string]any)
	right, rok := expr["right"].(map[string]any)
	if !lok || !rok {
		return errors.New("metric operators require left and right expressions")
	}
	if err := validateMetricExpr(left, stack); err != nil {
		return err
	}
	return validateMetricExpr(right, stack)
}

func evaluateMetric(db sqlRunner, project string, metric MetricDefinition, f Filter, stack map[string]bool) (float64, error) {
	if stack[metric.Key] {
		return 0, fmt.Errorf("metric dependency cycle at %q", metric.Key)
	}
	stack[metric.Key] = true
	defer delete(stack, metric.Key)
	return evaluateMetricExpr(db, project, metric.Expression, f, stack, metric.Currency)
}

// evaluateMetricExpr evaluates one expression node. currency is the
// reporting currency of the metric being evaluated; money sources convert
// into it.
func evaluateMetricExpr(db sqlRunner, project string, expr map[string]any, f Filter, stack map[string]bool, currency string) (float64, error) {
	if name, ok := expr["context"].(string); ok {
		return metricContextValue(name, filterPeriod(f))
	}
	if key, ok := expr["metric"].(string); ok {
		m, err := getMetricDefinition(db, project, key)
		if err != nil {
			return 0, err
		}
		return evaluateMetric(db, project, m, f, stack)
	}
	if source, ok := expr["source"].(map[string]any); ok {
		sf := metricSourceFilter(f, source)
		value, _ := source["value"].(string)
		agg := metricSourceAggregation(source)
		if agg == "sum_money" {
			return moneySourceSum(db, sf, source, currency)
		}
		if agg == "weighted_sum" {
			weight, _ := source["weight"].(string)
			return weightedSourceSum(db, sf, value, weight)
		}
		if value == "" && agg != "count" {
			return 0, errors.New("metric source value is required")
		}
		if agg == "count" {
			n, err := countEvents(db, sf)
			return float64(n), err
		}
		out, err := numericScalarForWidget(db, sf, value, agg)
		if err != nil {
			return 0, err
		}
		n, ok := numericMapValue(out["value"])
		if !ok {
			return 0, errNoMetricValue
		}
		return n, nil
	}
	leftRaw, _ := expr["left"].(map[string]any)
	rightRaw, _ := expr["right"].(map[string]any)
	left, err := evaluateMetricExpr(db, project, leftRaw, f, stack, currency)
	if err != nil {
		return 0, err
	}
	right, err := evaluateMetricExpr(db, project, rightRaw, f, stack, currency)
	if err != nil {
		return 0, err
	}
	op, _ := expr["op"].(string)
	return applyMetricOp(op, left, right)
}

func weightedSourceSum(db sqlRunner, f Filter, valueKey, weightKey string) (float64, error) {
	valueExpr, valuePredicate, ok := numericValueExtract(valueKey)
	if !ok {
		return 0, errors.New("weighted source value must be numeric")
	}
	weightExpr, weightPredicate, ok := numericValueExtract(weightKey)
	if !ok {
		return 0, errors.New("weighted source weight must be numeric")
	}
	where, args, err := f.buildWhere()
	if err != nil {
		return 0, err
	}
	q := "SELECT COALESCE(SUM(CASE WHEN " + valuePredicate + " AND " + weightPredicate + " THEN CAST(" + valueExpr + " AS REAL) * CAST(" + weightExpr + " AS REAL) END),0) FROM events"
	if where != "" {
		q += " WHERE " + where
	}
	var out float64
	if err := db.QueryRow(q, args...).Scan(&out); err != nil {
		return 0, err
	}
	return out, nil
}

func metricFromConfig(db sqlRunner, project string, cfg map[string]any) (MetricDefinition, bool, error) {
	key, _ := cfg["metric"].(string)
	if strings.TrimSpace(key) == "" {
		return MetricDefinition{}, false, nil
	}
	m, err := getMetricDefinition(db, project, key)
	return m, true, err
}

// sortMetricRows ranks rows by value, largest first, then by name.
func sortMetricRows(rows []map[string]any) {
	sort.SliceStable(rows, func(i, j int) bool {
		left, _ := numericMapValue(rows[i]["value"])
		right, _ := numericMapValue(rows[j]["value"])
		if left != right {
			return left > right
		}
		return fmt.Sprint(rows[i]["group"]) < fmt.Sprint(rows[j]["group"])
	})
}

package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// The In / Out / Net template. It knows no app: the operator (or an agent)
// names the view and lists the topics that bring money in and send it out,
// with the fields that hold the amount, currency, id and date. Applying it
// sets up capture, one upsert spec per topic, three money metrics and a
// dashboard, all of which can be edited by hand afterwards.

const flowTemplateKind = "in_out_net"

type FlowSource struct {
	App           string `json:"app"`
	Topic         string `json:"topic"`
	AmountField   string `json:"amount_field"`
	AmountUnit    string `json:"amount_unit"`
	CurrencyField string `json:"currency_field"`
	IDField       string `json:"id_field"`
	DateField     string `json:"date_field"`
}

type FlowTemplate struct {
	Name     string       `json:"name"`
	Label    string       `json:"label"`
	Currency string       `json:"currency"`
	Timezone string       `json:"timezone"`
	In       []FlowSource `json:"in"`
	Out      []FlowSource `json:"out"`
	DryRun   bool         `json:"dry_run"`
	// LoadHistory also loads each topic's past events from its app, when the
	// app offers them, so totals start from the beginning.
	LoadHistory bool `json:"load_history"`
}

var flowNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

func (t *FlowTemplate) normalize() error {
	t.Name = strings.TrimSpace(t.Name)
	t.Label = strings.TrimSpace(t.Label)
	t.Currency = strings.ToUpper(strings.TrimSpace(t.Currency))
	t.Timezone = strings.TrimSpace(t.Timezone)
	if !flowNamePattern.MatchString(t.Name) {
		return errors.New("name must be lower case letters, digits and _ (for example cash_flow)")
	}
	if t.Label == "" {
		t.Label = strings.ReplaceAll(strings.ToUpper(t.Name[:1])+t.Name[1:], "_", " ")
	}
	if !validCurrencyCode(t.Currency) {
		return errors.New("currency must be a three-letter ISO currency code")
	}
	if t.Timezone != "" {
		if _, err := time.LoadLocation(t.Timezone); err != nil {
			return fmt.Errorf("timezone %q: %w", t.Timezone, err)
		}
	}
	if len(t.In) == 0 || len(t.Out) == 0 {
		return errors.New("at least one in source and one out source are required")
	}
	if len(t.In)+len(t.Out) > 20 {
		return errors.New("at most 20 sources")
	}
	seen := map[string]string{}
	for side, list := range map[string][]FlowSource{"in": t.In, "out": t.Out} {
		for i := range list {
			s := &list[i]
			if err := s.normalize(); err != nil {
				return fmt.Errorf("%s source %d: %w", side, i+1, err)
			}
			key := s.App + "/" + s.Topic
			if other, dup := seen[key]; dup {
				return fmt.Errorf("%s is listed twice (%s and %s)", key, other, side)
			}
			seen[key] = side
		}
	}
	return nil
}

func (s *FlowSource) normalize() error {
	s.App, s.Topic = strings.TrimSpace(s.App), strings.TrimSpace(s.Topic)
	if s.App == "" || s.Topic == "" {
		return errors.New("app and topic are required")
	}
	if s.App == "analytics" {
		return errors.New("Analytics does not capture its own events")
	}
	s.AmountUnit = strings.ToLower(strings.TrimSpace(s.AmountUnit))
	if s.AmountUnit == "" {
		s.AmountUnit = "minor"
	}
	for _, f := range []*string{&s.AmountField, &s.CurrencyField, &s.IDField, &s.DateField} {
		*f = strings.TrimSpace(*f)
		if *f != "" && !strings.HasPrefix(*f, "props.") {
			*f = "props." + *f
		}
	}
	if s.IDField == "" || s.DateField == "" {
		return errors.New("id_field and date_field are required so each item counts once on its own date")
	}
	if !validEventPropertyKey(s.IDField) || !validEventPropertyKey(s.DateField) {
		return errors.New("id_field and date_field must be props.X")
	}
	_, err := moneyQueryFromConfig(s.moneyConfig("EUR"))
	return err
}

func (s FlowSource) moneyConfig(currency string) map[string]any {
	return map[string]any{"app": s.App, "topic": s.Topic, "aggregation": "sum_money", "value": s.AmountField,
		"currency_field": s.CurrencyField, "amount_unit": s.AmountUnit, "rate_date_field": s.DateField, "reporting_currency": currency}
}

func (s FlowSource) metricSource() map[string]any {
	cfg := s.moneyConfig("")
	delete(cfg, "reporting_currency")
	return map[string]any{"source": cfg}
}

// sumExpression adds every source of one side.
func sumExpression(sources []FlowSource) map[string]any {
	expr := sources[0].metricSource()
	for _, s := range sources[1:] {
		expr = map[string]any{"op": "add", "left": expr, "right": s.metricSource()}
	}
	return expr
}

func (t FlowTemplate) metrics(projectID string) []MetricDefinition {
	return []MetricDefinition{
		{ProjectID: projectID, Key: t.Name + "_in", Label: t.Label + ": in", Format: "currency", Currency: t.Currency, Expression: sumExpression(t.In)},
		{ProjectID: projectID, Key: t.Name + "_out", Label: t.Label + ": out", Format: "currency", Currency: t.Currency, Expression: sumExpression(t.Out)},
		{ProjectID: projectID, Key: t.Name + "_net", Label: t.Label + ": net", Format: "currency", Currency: t.Currency,
			Expression: map[string]any{"op": "subtract", "left": map[string]any{"metric": t.Name + "_in"}, "right": map[string]any{"metric": t.Name + "_out"}}},
	}
}

func (t FlowTemplate) widgets() []DashboardWidget {
	shared := func(extra map[string]any) map[string]any {
		cfg := map[string]any{"format": "currency", "currency": t.Currency}
		if t.Timezone != "" {
			cfg["timezone"] = t.Timezone
		}
		for k, v := range extra {
			cfg[k] = v
		}
		return cfg
	}
	// The dashboard's Period filter overrides every widget; left on its
	// default, stats show this month and the chart the last 12 months.
	stat := func(title, metric string) DashboardWidget {
		return DashboardWidget{Type: "stat", Title: title, Config: shared(map[string]any{"metric": metric, "window": "$filters.period|this_month", "comparison": "previous_period"})}
	}
	return []DashboardWidget{
		stat("In", t.Name+"_in"),
		stat("Out", t.Name+"_out"),
		stat("Net", t.Name+"_net"),
		{Type: "timeseries", Title: t.Label, Config: shared(map[string]any{"window": "$filters.period|12mo", "interval": "auto", "series": []any{
			map[string]any{"metric": t.Name + "_in", "label": "In", "style": "bar"},
			map[string]any{"metric": t.Name + "_out", "label": "Out", "style": "bar"},
			map[string]any{"metric": t.Name + "_net", "label": "Net", "style": "line"},
		}})},
	}
}

func (t FlowTemplate) sources() []FlowSource {
	return append(append([]FlowSource{}, t.In...), t.Out...)
}

func (t FlowTemplate) specs(projectID string) []EventSpec {
	out := []EventSpec{}
	for _, s := range t.sources() {
		out = append(out, EventSpec{ProjectID: projectID, App: s.App, Topic: s.Topic, Status: "active", IngestMode: "upsert",
			UpsertPolicy: &EventIngestPolicy{Bucket: "none", Operation: "replace", Dimensions: []string{s.IDField}, TimestampProperty: s.DateField}})
	}
	return out
}

// flowCapturePlan works out the project's capture settings after the
// template: capture on, and every source topic recorded.
func flowCapturePlan(current captureConfig, topics []string) (captureConfig, []string, error) {
	next := current
	next.Topics = append([]string{}, current.Topics...)
	var changes []string
	if next.SampleRate == 0 && !current.Enabled {
		next.SampleRate = 1
	}
	if !current.Enabled {
		// Capture was off, so nothing else was being recorded: switch it on
		// for these topics only, never for every topic.
		next.Enabled = true
		if current.Mode != "allowlist" {
			next.Mode = "allowlist"
			next.Topics = nil
		}
		changes = append(changes, "switch capture on for the listed topics only")
	}
	if next.SampleRate < 1 {
		return current, nil, fmt.Errorf("capture keeps %.0f%% of events; money needs every event, so set the sample rate to 100%% first", next.SampleRate*100)
	}
	for _, topic := range topics {
		switch next.Mode {
		case "allowlist":
			if !shouldCapture(topic, next) {
				next.Topics = append(next.Topics, topic)
				changes = append(changes, "record "+topic)
			}
		case "denylist":
			if !shouldCapture(topic, next) {
				return current, nil, fmt.Errorf("topic %s is excluded by the capture deny list; remove that pattern first", topic)
			}
		}
	}
	if len(next.Topics) > 100 {
		return current, nil, errors.New("capture would list more than 100 topic patterns")
	}
	return next, changes, nil
}

// applyFlowTemplate sets everything up, or with DryRun only reports what
// it would change. Running it again with the same input changes nothing.
func applyFlowTemplate(db sqlDatabase, projectID string, t FlowTemplate) (map[string]any, error) {
	if strings.TrimSpace(projectID) == "" || projectID == globalMetricProject {
		return nil, errors.New("apply the template in a project")
	}
	if err := t.normalize(); err != nil {
		return nil, err
	}
	var topics []string
	for _, s := range t.sources() {
		topics = append(topics, s.Topic)
	}
	sort.Strings(topics)
	currentCapture := projectCaptureConfigFromDB(db, projectID)
	nextCapture, captureChanges, err := flowCapturePlan(currentCapture, topics)
	if err != nil {
		return nil, err
	}
	for _, s := range t.sources() {
		if existing, err := getEventSpec(db, projectID, s.App, s.Topic); err == nil && existing.IngestMode == "raw_plus_rollup" {
			return nil, fmt.Errorf("%s/%s keeps rollups; change its spec by hand", s.App, s.Topic)
		}
	}
	metrics := t.metrics(projectID)
	for _, m := range metrics[:2] {
		if err := validateMetricDefinition(m); err != nil {
			return nil, err
		}
	}
	retention, _ := getRetention(db, projectID)
	plan := map[string]any{
		"template": flowTemplateKind, "name": t.Name, "label": t.Label, "currency": t.Currency, "dry_run": t.DryRun,
		"capture": map[string]any{"before": currentCapture, "after": nextCapture, "changes": captureChanges},
		"specs":   t.specs(projectID), "metrics": []string{metrics[0].Key, metrics[1].Key, metrics[2].Key},
		"dashboard": map[string]any{"name": t.Label, "widgets": len(t.widgets())},
	}
	if retention.EventDays > 0 {
		plan["warning"] = fmt.Sprintf("This project deletes events after %d days, so older amounts will drop out of these totals.", retention.EventDays)
	}
	if t.LoadHistory {
		var topics []string
		for _, s := range t.sources() {
			topics = append(topics, s.App+"/"+s.Topic)
		}
		plan["history"] = topics
	}
	if t.DryRun {
		return plan, nil
	}

	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if len(captureChanges) > 0 {
		raw, _ := json.Marshal(nextCapture)
		if _, err := tx.Exec(`INSERT INTO capture_projects VALUES(?,?) ON CONFLICT(project_id) DO UPDATE SET config=excluded.config`, projectID, string(raw)); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for _, spec := range t.specs(projectID) {
		if existing, err := getEventSpec(db, projectID, spec.App, spec.Topic); err == nil {
			if existing.IngestMode == "upsert" && mustJSON(existing.UpsertPolicy) == mustJSON(spec.UpsertPolicy) {
				continue // already set up
			}
			// Patch: keep the spec's properties, status and validation;
			// change only how rows are keyed and dated.
			patched := *existing
			patched.IngestMode, patched.UpsertPolicy, patched.Properties = spec.IngestMode, spec.UpsertPolicy, nil
			spec = patched
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if _, err := upsertEventSpec(db, spec, false); err != nil {
			return nil, fmt.Errorf("spec %s/%s: %w", spec.App, spec.Topic, err)
		}
	}
	for _, m := range metrics {
		if _, err := upsertMetricDefinition(db, m); err != nil {
			return nil, err
		}
	}
	for _, m := range metrics {
		if err := validateMetricMoney(db, m); err != nil {
			return nil, err
		}
	}
	dashboard, err := upsertFlowDashboard(db, projectID, t)
	if err != nil {
		return nil, err
	}
	loadCaptureProjects(db)
	plan["dashboard"] = map[string]any{"id": dashboard.ID, "name": dashboard.Name, "widgets": len(dashboard.Widgets)}
	if t.LoadHistory {
		// History is best effort: the setup above stands even when an app
		// offers no history or has not been seen yet.
		var loads []map[string]any
		seen := map[string]bool{}
		for _, s := range t.sources() {
			if seen[s.App+"/"+s.Topic] {
				continue
			}
			seen[s.App+"/"+s.Topic] = true
			entry := map[string]any{"app": s.App, "topic": s.Topic}
			if load, err := startHistoryLoad(db, projectID, s.App, s.Topic, 0); err != nil {
				entry["error"] = err.Error()
			} else {
				entry["status"], entry["id"] = load.Status, load.ID
			}
			loads = append(loads, entry)
		}
		plan["history"] = loads
		kickHistory()
	}
	return plan, nil
}

func projectCaptureConfigFromDB(db sqlRunner, projectID string) captureConfig {
	var raw string
	if err := db.QueryRow(`SELECT config FROM capture_projects WHERE project_id=?`, projectID).Scan(&raw); err == nil {
		var c captureConfig
		if json.Unmarshal([]byte(raw), &c) == nil {
			return c
		}
	}
	return projectCaptureConfig(projectID)
}

// upsertFlowDashboard creates the template's dashboard, or replaces the
// widgets of the one it created before (found by its config marker).
// flowPeriodFilter is the dashboard's one date filter. "default" keeps each
// widget's own period.
func flowPeriodFilter() map[string]any {
	options := []map[string]any{{"value": "default", "label": "This month, 12-month chart"}}
	for _, w := range []struct{ v, l string }{
		{"this_month", "This month"}, {"last_month", "Last month"}, {"this_week", "This week"}, {"last_week", "Last week"},
		{"7d", "Last 7 days"}, {"30d", "Last 30 days"}, {"90d", "Last 90 days"},
		{"6mo", "Last 6 months"}, {"12mo", "Last 12 months"}, {"24mo", "Last 24 months"}, {"all", "All time"},
	} {
		options = append(options, map[string]any{"value": w.v, "label": w.l})
	}
	return map[string]any{"key": "period", "label": "Period", "type": "date_window", "default": "default", "options": options}
}

func upsertFlowDashboard(db sqlDatabase, projectID string, t FlowTemplate) (*Dashboard, error) {
	cfg := map[string]any{"template": flowTemplateKind, "template_name": t.Name, "filters": []map[string]any{flowPeriodFilter()}}
	var id int64
	err := db.QueryRow(`SELECT id FROM dashboards WHERE project_id=? AND json_extract(config_json,'$.template')=? AND json_extract(config_json,'$.template_name')=? ORDER BY id LIMIT 1`, projectID, flowTemplateKind, t.Name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return createDashboard(db, projectID, t.Label, "Money in, out and net by month.", cfg, t.widgets())
	}
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	cfgJSON, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE dashboards SET name=?, config_json=?, updated_at=? WHERE id=?`, t.Label, string(cfgJSON), now, id); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM dashboard_widgets WHERE dashboard_id=?`, id); err != nil {
		return nil, err
	}
	for i, w := range t.widgets() {
		w.Position = i
		if err := insertWidgetTx(tx, id, w, now); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return getDashboard(db, id)
}

// POST /templates/in-out-net — operator-only; dry_run previews.
func (a *App) handleFlowTemplate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if !requireUser(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	projectID, ok := requireRequestProject(w, r)
	if !ok {
		return
	}
	var t FlowTemplate
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&t); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	plan, err := applyFlowTemplate(requestWriteDB(r), projectID, t)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, plan)
}

func (a *App) toolFlowTemplateApply(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	projectID, err := scopedProject(ctx, args)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(args)
	var t FlowTemplate
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, err
	}
	return applyFlowTemplate(toolWriter(ctx), projectID, t)
}

var flowSourceSchema = map[string]any{"type": "object", "required": []string{"app", "topic", "amount_field", "currency_field", "id_field", "date_field"}, "properties": map[string]any{
	"app":            map[string]any{"type": "string"},
	"topic":          map[string]any{"type": "string"},
	"amount_field":   map[string]any{"type": "string", "description": "props.X holding the signed amount (refunds negative)."},
	"amount_unit":    map[string]any{"type": "string", "enum": []string{"minor", "major"}, "description": "minor = cents (default)."},
	"currency_field": map[string]any{"type": "string", "description": "props.X holding the ISO currency."},
	"id_field":       map[string]any{"type": "string", "description": "props.X unique per item, so replays count once."},
	"date_field":     map[string]any{"type": "string", "description": "props.X date the money moved."},
}}

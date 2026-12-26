package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

type allProjects struct {
	*testing.T
	app      *sdk.AppCtx
	platform *viewerPlatform
	now      time.Time
}

func proj(id string) sdk.PlatformProject {
	return sdk.PlatformProject{ID: id, Name: strings.ToUpper(id)}
}

// allFixture has a shop with euro income, a studio with dollar income and an
// office that only has bills.
func allFixture(t *testing.T) *allProjects {
	t.Helper()
	platform := &viewerPlatform{projects: []sdk.PlatformProject{proj("shop"), proj("studio"), proj("office")}}
	app := tk.NewAppCtx(t, "apteva.yaml", tk.WithPlatform(platform))
	old := globalCtx
	globalCtx = app
	t.Cleanup(func() { globalCtx = old })
	f := &allProjects{T: t, app: app, platform: platform, now: time.Now().UTC()}
	for _, r := range []struct {
		project string
		rate    float64
	}{{"studio", 0.5}, {"shop", 0.9}, {"office", 0.5}} {
		if _, err := app.AppDB().Exec(`INSERT INTO fx_rates(project_id,base_currency,quote_currency,as_of,rate,source,created_at,updated_at) VALUES(?,'USD','EUR',1000,?,'manual',1,1)`, r.project, r.rate); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range []MetricDefinition{
		{Key: "money_in", Label: "Money in", Currency: "EUR", Format: "currency", Expression: booksMoney("payment")},
		{Key: "money_out", Label: "Money out", Currency: "EUR", Format: "currency", Expression: booksMoney("bill")},
		{Key: "expense_share", Label: "Expenses", Currency: "EUR", Format: "percent", Expression: map[string]any{"op": "safe_divide",
			"left": map[string]any{"metric": "money_out"}, "right": map[string]any{"metric": "money_in"}}},
	} {
		m.ProjectID = globalMetricProject
		if _, err := upsertMetricDefinition(app.AppDB(), m); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func booksMoney(topic string) map[string]any {
	return map[string]any{"source": map[string]any{"aggregation": "sum_money", "app": "books", "topic": topic, "value": "props.cents",
		"currency_field": "props.currency", "amount_unit": "minor"}}
}

func (f *allProjects) event(project, topic string, at time.Time, cents int, currency string) {
	f.Helper()
	if _, err := f.app.AppDB().Exec(`INSERT INTO events(ts,project_id,app,topic,source,props) VALUES(?,?,'books',?,'bus',?)`,
		at.UnixMilli(), project, topic, fmt.Sprintf(`{"cents":%d,"currency":%q}`, cents, currency)); err != nil {
		f.Fatal(err)
	}
}

func (f *allProjects) call(method, target, body string, headers map[string]string) (int, map[string]any) {
	f.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	a := &App{}
	switch path := r.URL.Path; {
	case path == "/objectives":
		a.handleObjectives(rr, r)
	case strings.HasPrefix(path, "/objectives/"):
		a.handleObjectiveItem(rr, r)
	case path == "/summary":
		a.handleSummary(rr, r)
	case path == "/feed":
		a.handleEvents(rr, r)
	case path == "/dimensions":
		a.handleDimensions(rr, r)
	case path == "/projects":
		a.handleProjects(rr, r)
	case path == "/metrics":
		a.handleMetrics(rr, r)
	default:
		f.Fatal("no route", path)
	}
	out := map[string]any{}
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	if rr.Code >= 400 {
		out["error"] = rr.Body.String()
	}
	return rr.Code, out
}

func (f *allProjects) goal(in ObjectiveWrite) *Objective {
	f.Helper()
	raw, _ := json.Marshal(in)
	code, out := f.call("POST", "/objectives?scope=global", string(raw), viewer)
	if code != 200 {
		f.Fatal(code, out)
	}
	return f.reload(int64(out["objective"].(map[string]any)["id"].(float64)))
}

func (f *allProjects) reload(id int64) *Objective {
	f.Helper()
	o, err := getObjective(f.app.AppDB(), globalMetricProject, id)
	if err != nil {
		f.Fatal(err)
	}
	return o
}

// round is one minute of the refresh worker.
func (f *allProjects) round() {
	f.Helper()
	refreshTurn.db, platformSync.db = nil, nil
	for _, p := range f.platform.projects {
		if err := (&App{}).financialRefreshWorker(context.Background(), f.app.WithProject(p.ID)); err != nil {
			f.Fatal(p.ID, err)
		}
	}
}

func (f *allProjects) want(o *Objective, value float64) TargetProgress {
	f.Helper()
	p := f.reload(o.ID).Targets[0].LastProgress
	if p == nil || p.ActualValue == nil || math.Abs(*p.ActualValue-value) > 1e-6 {
		f.Fatalf("progress %+v, want %v", p, value)
	}
	return *p
}

func moneyIn(value float64, repeat string) ObjectiveTarget {
	return ObjectiveTarget{Name: "Income", TargetValue: value, Unit: "money", Currency: "EUR", Direction: "at_least", Repeat: repeat,
		Query: ObjectiveMetricQuery{Metric: "money_in", Aggregation: "metric"}}
}

func TestAllProjectsGoalAddsUpEveryProjectWithItsOwnRates(t *testing.T) {
	f := allFixture(t)
	f.event("shop", "payment", f.now, 10000, "EUR")
	f.event("shop", "payment", f.now, 10000, "USD")   // 90
	f.event("studio", "payment", f.now, 10000, "USD") // 50
	f.event("office", "bill", f.now, 6000, "EUR")
	o := f.goal(ObjectiveWrite{Name: "Year", Targets: []ObjectiveTarget{moneyIn(1000, "year")}})
	if o.Scope != "global" || o.ProjectIDs != nil && len(o.ProjectIDs) > 0 {
		t.Fatalf("scope %q projects %v", o.Scope, o.ProjectIDs)
	}
	f.want(o, 240)

	// The same money read without a saved metric.
	raw := moneyIn(1000, "year")
	raw.Query = ObjectiveMetricQuery{Aggregation: "sum_money", App: "books", Topic: "payment", Value: "props.cents", CurrencyField: "props.currency", ReportingCurrency: "EUR", AmountUnit: "minor"}
	f.want(f.goal(ObjectiveWrite{Name: "Raw", Targets: []ObjectiveTarget{raw}}), 240)

	share := ObjectiveTarget{Name: "Costs", TargetValue: 25, Unit: "percent", Direction: "at_most", Repeat: "year", Query: ObjectiveMetricQuery{Metric: "expense_share"}}
	costs := f.goal(ObjectiveWrite{Name: "Costs", Targets: []ObjectiveTarget{share}})
	p := f.want(costs, 25)
	if p.Health != "met" || p.PerMonth != nil {
		t.Fatalf("a share has no monthly need: %+v", p)
	}

	// Only some projects.
	some := f.goal(ObjectiveWrite{Name: "Some", ProjectIDs: []string{"studio", "studio"}, Targets: []ObjectiveTarget{moneyIn(1000, "year")}})
	f.want(some, 50)
	// Other projects: a new measurement, also with the targets left alone.
	if code, out := f.call("PUT", fmt.Sprintf("/objectives/%d?scope=global", some.ID), `{"name":"Some","status":"active","project_ids":["shop"]}`, viewer); code != 200 {
		t.Fatal(code, out)
	}
	if p := f.reload(some.ID).Targets[0].LastProgress; p != nil {
		t.Fatalf("kept the result of other projects: %+v", p)
	}
	f.round()
	f.want(some, 190)
}

func TestAllProjectsGoalRefreshesFromAnyProject(t *testing.T) {
	f := allFixture(t)
	f.event("shop", "payment", f.now, 10000, "EUR")
	all := f.goal(ObjectiveWrite{Name: "All", Targets: []ObjectiveTarget{moneyIn(1000, "year")}})
	some := f.goal(ObjectiveWrite{Name: "Some", ProjectIDs: []string{"shop"}, Targets: []ObjectiveTarget{moneyIn(1000, "year")}})
	f.round()
	f.event("office", "payment", f.now, 5000, "EUR")
	f.round()
	f.want(all, 150)
	f.want(some, 100)

	// A project added later belongs to "all projects" and not to a chosen list.
	f.platform.projects = append(f.platform.projects, proj("new"))
	f.event("new", "payment", f.now, 100, "EUR")
	f.round()
	p := f.want(all, 151)
	f.want(some, 100)
	if p.Freshness != "current" {
		t.Fatalf("freshness %q", p.Freshness)
	}
	// An empty answer from the platform is not "no projects".
	keep := f.platform.projects
	f.platform.projects = nil
	platformSync.db = nil
	if err := syncPlatformProjects(f.app); err != nil {
		t.Fatal(err)
	}
	if known, _ := platformProjects(f.app.AppDB()); len(known) != 4 {
		t.Fatalf("known projects %v", known)
	}
	f.platform.projects = keep

	// Nothing changed: the round leaves the goal alone.
	var before, after int64
	read := func(out *int64) {
		if err := f.app.AppDB().QueryRow(`SELECT last_attempt FROM financial_targets WHERE target_id=?`, all.Targets[0].ID).Scan(out); err != nil {
			t.Fatal(err)
		}
	}
	read(&before)
	time.Sleep(3 * time.Millisecond)
	f.round()
	if read(&after); before != after {
		t.Fatal("measured again without a change")
	}
}

func TestAllProjectsGoalIsOnlyForThoseWhoSeeItsProjects(t *testing.T) {
	f := allFixture(t)
	body := func(projects string) string {
		return `{"name":"G"` + projects + `,"targets":[{"name":"Income","target_value":5,"unit":"money","currency":"EUR","direction":"at_least","repeat":"year","query":{"metric":"money_in"}}]}`
	}
	all := f.goal(ObjectiveWrite{Name: "All", Targets: []ObjectiveTarget{moneyIn(1000, "year")}})
	shop := f.goal(ObjectiveWrite{Name: "Shop", ProjectIDs: []string{"shop"}, Targets: []ObjectiveTarget{moneyIn(1000, "year")}})
	allPath, shopPath := fmt.Sprintf("/objectives/%d", all.ID), fmt.Sprintf("/objectives/%d", shop.ID)

	// Someone who sees only the shop. The project list itself stays known.
	f.platform.projects = []sdk.PlatformProject{proj("shop")}
	_, out := f.call("GET", "/objectives?scope=global", "", viewer)
	if rows := out["objectives"].([]any); len(rows) != 1 || rows[0].(map[string]any)["name"] != "Shop" {
		t.Fatalf("listed %v", rows)
	}
	for _, c := range []struct {
		method, path, body string
		code               int
	}{
		{"GET", allPath + "?scope=global", "", 404},
		{"GET", allPath + "/progress?scope=global", "", 404},
		{"PUT", allPath + "?scope=global", body(""), 404},
		{"DELETE", allPath + "?scope=global", "", 404},
		{"GET", shopPath + "?scope=global", "", 200},
		{"PUT", shopPath + "?scope=global", body(`,"project_ids":["studio"]`), 403},
		{"PUT", shopPath + "?scope=global", body(`,"project_ids":[]`), 403},
		{"POST", "/objectives?scope=global", body(""), 403},
		{"POST", "/objectives?scope=global", body(`,"project_ids":["office"]`), 403},
		{"POST", "/objectives?scope=global", body(`,"project_ids":["shop"]`), 200},
		// Never through a project, and not by naming the shared one.
		{"GET", allPath + "?project_id=shop", "", 404},
		{"GET", "/objectives?project_id=__global__", "", 400},
		{"GET", allPath + "?project_id=__global__", "", 400},
		{"GET", "/objectives?scope=everything", "", 400},
		{"POST", "/objectives?project_id=shop", body(`,"project_ids":["shop"]`), 400},
	} {
		headers := map[string]string{"X-User-ID": "1"}
		if strings.Contains(c.path, "project_id=shop") {
			headers[trustedProjectHeader] = "shop"
		}
		if code, out := f.call(c.method, c.path, c.body, headers); code != c.code {
			t.Errorf("%s %s %s: %d, want %d (%v)", c.method, c.path, c.body, code, c.code, out["error"])
		}
	}
	for _, header := range []string{"X-Apteva-Issuer-App", "X-Apteva-Caller-Agent", "X-Apteva-Bound-Caller-Install-ID"} {
		if code, _ := f.call("GET", "/objectives?scope=global", "", map[string]string{"X-User-ID": "1", header: "7"}); code != 403 {
			t.Errorf("%s: %d", header, code)
		}
	}
	if code, _ := f.call("GET", "/objectives?scope=global", "", nil); code != 401 {
		t.Errorf("nobody signed in: %d", code)
	}
	if _, err := (&App{}).toolObjectiveSearch(f.app.WithProject(globalMetricProject), nil); err == nil {
		t.Error("an agent reached the goals across projects")
	}
}

func TestAllProjectsReadsFollowTheViewer(t *testing.T) {
	f := allFixture(t)
	f.event("shop", "payment", f.now, 1, "EUR")
	f.event("studio", "payment", f.now, 1, "EUR")
	f.event("office", "secret", f.now, 1, "EUR")
	f.platform.projects = []sdk.PlatformProject{proj("shop"), proj("studio")}
	_, out := f.call("GET", "/summary?scope=global", "", viewer)
	if out["total"].(float64) != 2 {
		t.Fatalf("summary %v", out)
	}
	_, out = f.call("GET", "/summary?scope=global&project_id=studio", "", viewer)
	if out["total"].(float64) != 1 {
		t.Fatalf("one project %v", out)
	}
	if code, _ := f.call("GET", "/summary?scope=global&project_id=office", "", viewer); code != 403 {
		t.Fatalf("hidden project: %d", code)
	}
	_, out = f.call("GET", "/feed?scope=global", "", viewer)
	if n := len(out["events"].([]any)); n != 2 {
		t.Fatalf("feed has %d events", n)
	}
	_, out = f.call("GET", "/dimensions?scope=global", "", viewer)
	if got := fmt.Sprint(out["topics"]); got != "[payment]" {
		t.Fatalf("topics %s", got)
	}
	_, out = f.call("GET", "/metrics?scope=global", "", viewer)
	if n := len(out["metrics"].([]any)); n != 3 {
		t.Fatalf("%d shared metrics", n)
	}
	_, out = f.call("GET", "/projects", "", viewer)
	if n := len(out["projects"].([]any)); n != 2 {
		t.Fatalf("%d projects", n)
	}
	f.platform.projects = nil
	if _, out = f.call("GET", "/summary?scope=global", "", viewer); out["total"].(float64) != 0 {
		t.Fatalf("someone without projects sees %v", out)
	}
}

func TestGoalDetailsShowPartsMonthsAndQuietSources(t *testing.T) {
	f := allFixture(t)
	for i := 0; i < 3; i++ {
		f.event("office", "bill", f.now.AddDate(0, 0, -45-i), 1000, "EUR") // stopped
		f.event("shop", "payment", f.now.Add(-time.Duration(i)*time.Hour), 2000, "EUR")
	}
	f.event("studio", "payment", f.now.AddDate(0, 0, -100), 1000, "EUR") // one payment is no habit
	first := f.now.AddDate(0, 0, -120)
	target := ObjectiveTarget{Name: "Income", TargetValue: 1000, Unit: "money", Currency: "EUR", Direction: "at_least",
		FirstDay: first.Format("2006-01-02"), LastDay: f.now.AddDate(0, 0, 120).Format("2006-01-02"), Query: ObjectiveMetricQuery{Metric: "money_in"}}
	costs := target
	costs.Name, costs.Unit, costs.Currency, costs.Direction, costs.TargetValue, costs.Query.Metric = "Costs", "percent", "", "at_most", 25, "expense_share"
	o := f.goal(ObjectiveWrite{Name: "G", Targets: []ObjectiveTarget{target, costs}})

	details := func(p *TargetProgress, key string, out any) {
		t.Helper()
		raw, _ := json.Marshal(p.Details[key])
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatal(key, err)
		}
	}
	income, share := o.Targets[0].LastProgress, o.Targets[1].LastProgress
	var parts []GoalProjectPart
	details(income, "projects", &parts)
	if len(parts) != 2 || parts[0].Name != "SHOP" || *parts[0].Value != 60 || *parts[1].Value != 10 {
		t.Fatalf("parts %+v", parts)
	}
	var months []GoalMonth
	details(income, "months", &months)
	sum := 0.0
	for i, m := range months {
		sum += m.Value
		if i > 0 && m.Start != months[i-1].End {
			t.Fatalf("months are not consecutive: %+v", months)
		}
	}
	if len(months) < 4 || sum != 70 || months[0].Start != o.Targets[0].PeriodStart {
		t.Fatalf("months %+v", months)
	}
	if income.PerMonth == nil || math.Abs(*income.PerMonth**income.MonthsLeft-930) > 1e-6 {
		t.Fatalf("monthly need %v over %v", income.PerMonth, income.MonthsLeft)
	}
	if _, found := income.Details["quiet"]; found {
		t.Fatalf("income is not quiet: %v", income.Details["quiet"])
	}

	var quiet []GoalQuietSource
	details(share, "quiet", &quiet)
	if len(quiet) != 1 || quiet[0].Name != "OFFICE" || quiet[0].Topic != "bill" {
		t.Fatalf("quiet %+v", quiet)
	}
	details(share, "projects", &parts)
	for _, p := range parts {
		if p.ProjectID == "office" && p.Value != nil {
			t.Fatalf("a share of nothing: %+v", p)
		}
	}
	if _, found := share.Details["months"]; found {
		t.Fatal("months of a share do not add up")
	}
}

func TestMonthlyNeedOfAYear(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	start, end := ms(t, "2027-01-01 00:00", paris), ms(t, "2028-01-01 00:00", paris)
	at := func(day string, actual *float64, direction string) TargetProgress {
		now := ms(t, day, paris)
		p := TargetProgress{TargetValue: 45000, Direction: direction, PeriodStart: start, PeriodEnd: end, Timezone: "Europe/Paris", Status: "ok", ActualValue: actual, UpdatedAt: now}
		if now < start {
			p.PeriodState = "upcoming"
		}
		setMonthlyNeed(&p, true)
		return p
	}
	v := func(n float64) *float64 { return &n }
	if p := at("2026-12-26 10:00", v(0), "at_least"); p.PerMonth == nil || *p.PerMonth != 3750 || *p.MonthsLeft != 12 {
		t.Fatalf("before the year: %+v", p)
	}
	if p := at("2027-07-02 12:00", v(9000), "at_least"); p.PerMonth == nil || math.Abs(*p.PerMonth-6000) > 10 {
		t.Fatalf("half way: %v", *p.PerMonth)
	}
	for name, p := range map[string]TargetProgress{
		"reached":        at("2027-07-02 12:00", v(45001), "at_least"),
		"the last weeks": at("2027-12-10 12:00", v(1), "at_least"),
	} {
		if p.PerMonth != nil {
			t.Errorf("%s: %v a month", name, *p.PerMonth)
		}
	}
	month := TargetProgress{TargetValue: 5, PeriodStart: ms(t, "2027-01-01 00:00", paris), PeriodEnd: ms(t, "2027-02-01 00:00", paris), Timezone: "Europe/Paris", Status: "ok"}
	if setMonthlyNeed(&month, true); month.PerMonth != nil {
		t.Error("a month has no months")
	}
}

func TestAllProjectsGoalKeepsFinishedPeriods(t *testing.T) {
	f := allFixture(t)
	last := startOfMonth(f.now).AddDate(0, 0, -5)
	f.event("shop", "payment", last, 3000, "EUR")
	f.event("studio", "payment", last, 3000, "USD") // 15
	// A finished period needs a rate of its own days.
	for d := 0; d < 5; d++ {
		if _, err := f.app.AppDB().Exec(`INSERT INTO fx_rates(project_id,base_currency,quote_currency,as_of,rate,source,created_at,updated_at) VALUES('studio','USD','EUR',?,0.5,'manual',1,1)`,
			last.Truncate(24*time.Hour).AddDate(0, 0, -d).UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	target := moneyIn(40, "month")
	target.FirstDay = last.AddDate(0, 0, -1).Format("2006-01-02")
	o := f.goal(ObjectiveWrite{Name: "Monthly", Targets: []ObjectiveTarget{target}})
	if err := (&App{}).goalPeriodsWorker(context.Background(), f.app.WithProject("shop")); err != nil {
		t.Fatal(err)
	}
	history := f.reload(o.ID).Targets[0].History
	if len(history) != 1 || history[0].ActualValue == nil {
		t.Fatalf("history %+v", history)
	}
	if h := history[0]; h.Status != "ok" || *h.ActualValue != 45 || !h.Achieved {
		t.Fatalf("result %+v", h)
	}
}

func TestAllProjectsGoalAsksEachProjectForItsRates(t *testing.T) {
	f := allFixture(t)
	f.event("studio", "payment", f.now.AddDate(0, 0, -1), 1000, "USD")
	f.event("shop", "payment", f.now.AddDate(0, 0, -1), 1000, "GBP")
	o := f.goal(ObjectiveWrite{Name: "All", Targets: []ObjectiveTarget{moneyIn(1000, "year")}})
	refreshTurn.db = nil
	_ = (&App{}).financialRefreshWorker(context.Background(), f.app.WithProject("office"))
	rows, err := f.app.AppDB().Query(`SELECT project_id||' '||base FROM financial_fx_requests ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := []string{}
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		got = append(got, s)
	}
	if strings.Join(got, ",") != "shop GBP,studio USD" {
		t.Fatalf("asked for %v", got)
	}
	_ = o
}

func TestMoneyWidgetAcrossProjectsUsesEachProjectsRates(t *testing.T) {
	f := allFixture(t)
	f.event("shop", "payment", f.now, 10000, "USD")
	f.event("studio", "payment", f.now, 10000, "USD")
	rr, out := widgetQuery(t, "/query-widget?scope=global", `{"widget":{"type":"stat","config":{"app":"books","topic":"payment","aggregation":"sum_money","window":"all","value":"props.cents","currency_field":"props.currency","reporting_currency":"EUR","amount_unit":"minor"}}}`, viewer)
	if rr.Code != http.StatusOK || out["value"].(float64) != 140 {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
}

package main

// Event history: fill in what a producing app recorded before Analytics
// captured a topic. The platform asks the producer, which rebuilds past
// events from its own tables with the ids it publishes them with; Analytics
// stores them like live events, so a topic's spec keys and dates them the
// same way and an event already captured live counts once.
//
// A load is one row in history_loads. The analytics-history worker reads a
// few pages per run and keeps the cursor, so a long history survives
// restarts. Analytics names no app: the operator (or a template) says which
// app and topic to load.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type historyLoad struct {
	ID              int64  `json:"id"`
	ProjectID       string `json:"project_id"`
	App             string `json:"app"`
	Topic           string `json:"topic"`
	SourceInstallID int64  `json:"source_install_id"`
	Status          string `json:"status"`
	Loaded          int64  `json:"loaded"`
	Skipped         int64  `json:"skipped"`
	Error           string `json:"error,omitempty"`
	StartedAt       int64  `json:"started_at"`
	UpdatedAt       int64  `json:"updated_at"`
	cursor          string
	until           int64
}

const (
	historyPagesPerRun = 10
	historyPageLimit   = sdk.EventHistoryMaxLimit
	historyCallTimeout = 30 * time.Second
)

var errNoEventHistory = errors.New("this platform does not offer event history yet; update apteva-server")

// historyAPI is swapped in tests.
var historyAPI = func() sdk.EventHistoryClient {
	if globalCtx == nil {
		return nil
	}
	return globalCtx.EventHistoryAPI()
}

var historyRun sync.Mutex

const historyColumns = `id,project_id,app,topic,source_install_id,status,cursor,until_ms,loaded,skipped,error,started_at,updated_at`

func scanHistoryLoad(row interface{ Scan(...any) error }) (*historyLoad, error) {
	var h historyLoad
	err := row.Scan(&h.ID, &h.ProjectID, &h.App, &h.Topic, &h.SourceInstallID, &h.Status, &h.cursor, &h.until, &h.Loaded, &h.Skipped, &h.Error, &h.StartedAt, &h.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &h, nil
}

func listHistoryLoads(db sqlRunner, projectID string) ([]historyLoad, error) {
	rows, err := db.Query(`SELECT `+historyColumns+` FROM history_loads WHERE project_id=? ORDER BY app,topic`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []historyLoad{}
	for rows.Next() {
		h, err := scanHistoryLoad(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *h)
	}
	return out, rows.Err()
}

// resolveSourceInstall finds the producer's installation from events already
// captured from it: first one that sent events to this project (an app may
// have a project install beside its global one), then any.
func resolveSourceInstall(db sqlRunner, projectID, app, topic string) (int64, error) {
	queries := []struct {
		sql  string
		args []any
	}{
		{`SELECT install_id FROM events WHERE app=? AND topic=? AND project_id=? AND install_id>0 LIMIT 1`, []any{app, topic, projectID}},
		{`SELECT install_id FROM events WHERE project_id=? AND app=? AND install_id>0 LIMIT 1`, []any{projectID, app}},
		{`SELECT install_id FROM events WHERE app=? AND topic=? AND install_id>0 LIMIT 1`, []any{app, topic}},
		{`SELECT install_id FROM events WHERE app=? AND install_id>0 LIMIT 1`, []any{app}},
	}
	for _, q := range queries {
		var id int64
		err := db.QueryRow(q.sql, q.args...).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
	}
	return 0, fmt.Errorf("no events from %s yet, so its installation is unknown; pass source_install_id", app)
}

// startHistoryLoad creates or restarts the load of one topic into a project.
// Restarting reads the history again from the start; events already stored
// count once.
func startHistoryLoad(db sqlRunner, projectID, app, topic string, installID int64) (*historyLoad, error) {
	app, topic = strings.TrimSpace(app), strings.TrimSpace(topic)
	if strings.TrimSpace(projectID) == "" || projectID == globalMetricProject {
		return nil, errors.New("load history in a project")
	}
	if app == "" || topic == "" || strings.Contains(topic, "*") {
		return nil, errors.New("app and an exact topic are required")
	}
	if installID <= 0 {
		var err error
		if installID, err = resolveSourceInstall(db, projectID, app, topic); err != nil {
			return nil, err
		}
	}
	now := time.Now().UnixMilli()
	_, err := db.Exec(`INSERT INTO history_loads(project_id,app,topic,source_install_id,status,cursor,until_ms,loaded,skipped,error,started_at,updated_at)
		VALUES(?,?,?,?,'running','',?,0,0,'',?,?)
		ON CONFLICT(project_id,app,topic) DO UPDATE SET source_install_id=excluded.source_install_id, status='running', cursor='',
		  until_ms=excluded.until_ms, loaded=0, skipped=0, error='', started_at=excluded.started_at, updated_at=excluded.updated_at`,
		projectID, app, topic, installID, now, now, now)
	if err != nil {
		return nil, err
	}
	return scanHistoryLoad(db.QueryRow(`SELECT `+historyColumns+` FROM history_loads WHERE project_id=? AND app=? AND topic=?`, projectID, app, topic))
}

// runHistoryLoads advances every running load by a few pages.
func runHistoryLoads(ctx context.Context, db sqlDatabase, api sdk.EventHistoryClient) error {
	if !historyRun.TryLock() {
		return nil
	}
	defer historyRun.Unlock()
	rows, err := db.Query(`SELECT ` + historyColumns + ` FROM history_loads WHERE status='running' ORDER BY updated_at`)
	if err != nil {
		return err
	}
	var loads []*historyLoad
	for rows.Next() {
		h, err := scanHistoryLoad(rows)
		if err != nil {
			rows.Close()
			return err
		}
		loads = append(loads, h)
	}
	rows.Close()
	for _, h := range loads {
		if err := advanceHistoryLoad(ctx, db, api, h); err != nil {
			return err
		}
	}
	return nil
}

func advanceHistoryLoad(ctx context.Context, db sqlDatabase, api sdk.EventHistoryClient, h *historyLoad) error {
	finish := func(status, message string) error {
		h.Status, h.Error = status, message
		_, err := db.Exec(`UPDATE history_loads SET status=?,error=?,cursor=?,loaded=?,skipped=?,updated_at=? WHERE id=?`,
			status, message, h.cursor, h.Loaded, h.Skipped, time.Now().UnixMilli(), h.ID)
		return err
	}
	if api == nil {
		return finish("failed", errNoEventHistory.Error())
	}
	stored := int64(0)
	for page := 0; page < historyPagesPerRun; page++ {
		c, cancel := context.WithTimeout(ctx, historyCallTimeout)
		result, err := api.AppEventHistory(c, sdk.EventHistoryQuery{
			SourceInstallID: h.SourceInstallID,
			EventHistoryRequest: sdk.EventHistoryRequest{
				Topic: h.Topic, ProjectID: h.ProjectID, Until: time.UnixMilli(h.until), Cursor: h.cursor, Limit: historyPageLimit,
			},
		})
		cancel()
		if errors.Is(err, sdk.ErrEventHistoryUnsupported) {
			return finish("unsupported", fmt.Sprintf("%s does not offer the history of %s", h.App, h.Topic))
		}
		if err != nil {
			return finish("failed", err.Error())
		}
		for _, ev := range result.Events {
			ts := ev.RecordedAt.UnixMilli()
			if ev.RecordedAt.IsZero() {
				ts = time.Now().UnixMilli()
			}
			_, err := insertEvent(db, EventInsert{
				DeliveryID: fmt.Sprintf("history:%d:%s", h.SourceInstallID, ev.EventID),
				TS:         ts, App: h.App, Topic: h.Topic, ProjectID: h.ProjectID, InstallID: h.SourceInstallID,
				Source: "history", Props: normalizeBusProps(ev.Data),
			})
			var rejected *rejectedEventError
			switch {
			case err == nil:
				h.Loaded++
				stored++
			case errors.As(err, &rejected), errors.Is(err, errDeliveryReused):
				h.Skipped++
			case retryableStoreError(err):
				return finish("failed", err.Error())
			default:
				// One event the topic's spec cannot store does not cost the rest
				// of the history; the reason is listed with the spec's issues.
				h.Skipped++
				if err := recordEventSpecViolations(db, 0, []EventSpecViolation{{
					ProjectID: h.ProjectID, App: h.App, Topic: h.Topic, ViolationType: "history_skipped", Message: err.Error(), SeenAt: time.Now().UnixMilli(),
				}}); err != nil {
					return err
				}
			}
		}
		h.cursor = result.NextCursor
		if h.cursor == "" {
			break
		}
		if _, err := db.Exec(`UPDATE history_loads SET cursor=?,loaded=?,skipped=?,updated_at=? WHERE id=?`, h.cursor, h.Loaded, h.Skipped, time.Now().UnixMilli(), h.ID); err != nil {
			return err
		}
	}
	if stored > 0 && globalCtx != nil {
		emitCaptureInvalidation(globalCtx, h.ProjectID)
	}
	if h.cursor == "" {
		return finish("done", "")
	}
	return nil
}

func (a *App) historyWorker(ctx context.Context, app *sdk.AppCtx) error {
	return runHistoryLoads(ctx, contextualDB{db: app.AppDB(), ctx: ctx}, historyAPI())
}

// kickHistory runs loads now instead of waiting for the worker.
func kickHistory() {
	if globalCtx == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if err := runHistoryLoads(ctx, contextualDB{db: globalCtx.AppDB(), ctx: ctx}, historyAPI()); err != nil {
			globalCtx.Logger().Warn("history load", "err", err.Error())
		}
	}()
}

// GET /history lists the project's loads; POST /history {app, topic,
// source_install_id?} starts or restarts one.
func (a *App) handleHistory(w http.ResponseWriter, r *http.Request) {
	if !requireUser(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	projectID, ok := requireRequestProject(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		loads, err := listHistoryLoads(requestWriteDB(r), projectID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"loads": loads})
	case http.MethodPost:
		var body struct {
			App             string `json:"app"`
			Topic           string `json:"topic"`
			SourceInstallID int64  `json:"source_install_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&body); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		load, err := startHistoryLoad(requestWriteDB(r), projectID, body.App, body.Topic, body.SourceInstallID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		kickHistory()
		writeJSON(w, map[string]any{"load": load})
	default:
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
	}
}

func (a *App) toolHistoryLoad(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	projectID, err := scopedProject(ctx, args)
	if err != nil {
		return nil, err
	}
	app, _ := args["app"].(string)
	topic, _ := args["topic"].(string)
	var installID int64
	if n, ok := args["source_install_id"].(float64); ok {
		installID = int64(n)
	}
	if app == "" && topic == "" {
		loads, err := listHistoryLoads(toolWriter(ctx), projectID)
		return map[string]any{"loads": loads}, err
	}
	load, err := startHistoryLoad(toolWriter(ctx), projectID, app, topic, installID)
	if err != nil {
		return nil, err
	}
	kickHistory()
	return map[string]any{"load": load}, nil
}

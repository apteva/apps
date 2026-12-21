package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	sdk "github.com/apteva/app-sdk"
	api "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/remote"
)

// No proxy credentials, file paths or captured content belong in this record.
// The handle is scoped to the owner installation and caller project at the worker.
type remoteCheckpoint struct {
	Handle                               string
	Owner                                sessionOwner
	Diagnostics, ExtractionOnly, Persist bool
	Presentation                         api.PresentationOptions
	SOMRevision                          int
}

func forgetRemote(db *sql.DB, id string) error {
	_, err := db.Exec("DELETE FROM computer_remote_resume WHERE session_id=?", id)
	return err
}
func rememberRemote(db *sql.DB, id string, s *session) error {
	c, ok := s.comp.(*remote.Computer)
	if !ok || s.inputUncertain || s.navigationBlocked || c.Handle() == "" {
		return nil
	}
	payload, err := json.Marshal(remoteCheckpoint{Handle: c.Handle(), Owner: s.owner, Diagnostics: s.diagnostics, ExtractionOnly: s.extractionOnly, Persist: s.persist, Presentation: s.presentation, SOMRevision: s.somRevision})
	if err != nil {
		return err
	}
	_, err = db.Exec("INSERT OR REPLACE INTO computer_remote_resume(session_id,checkpoint) VALUES(?,?)", id, string(payload))
	return err
}

func (a *App) reconnectRemote(caller context.Context, app *sdk.AppCtx, id string) (any, error) {
	unavailable := fmt.Errorf("session_not_active: app session %s is no longer active; open a new browser session with context_id or context_name instead of resuming session_id", id)
	if app == nil || app.AppDB() == nil {
		return nil, unavailable
	}
	a.reconnectMu.Lock()
	defer a.reconnectMu.Unlock()
	if _, ok := a.reg.peek(id); ok {
		return nil, errors.New("session already reconnected; use browser_session status")
	}
	db := app.AppDB()
	row, err := dbGetSessionMetadata(db, id)
	if err != nil || row.Backend != "remote" || row.ProjectID != app.CurrentProject() || row.Status != "interrupted" || row.CloseReason != "app_restart" {
		return nil, unavailable
	}
	if _, err = a.resolveBackend(app, map[string]any{"backend": "remote"}); err != nil {
		return nil, err
	}
	var raw string
	var cp remoteCheckpoint
	if db.QueryRow("SELECT checkpoint FROM computer_remote_resume WHERE session_id=?", id).Scan(&raw) != nil || json.Unmarshal([]byte(raw), &cp) != nil {
		return nil, unavailable
	}
	owner, _ := sessionOwnerFromCaller(caller, app)
	if cp.Owner != (sessionOwner{}) && !cp.Owner.matches(owner) {
		return nil, unavailable
	}
	opened, err := time.Parse(time.RFC3339Nano, row.OpenedAt)
	if err != nil {
		return nil, unavailable
	}
	ctx, cancel := context.WithTimeout(caller, 15*time.Second)
	defer cancel()
	c, err := remote.Reconnect(ctx, app.WithProject(row.ProjectID).Components().Call, cp.Handle, api.DisplaySize{Width: row.Width, Height: row.Height})
	if errors.Is(err, api.ErrSessionExpired) {
		_ = forgetRemote(db, id)
		return nil, unavailable
	}
	if err != nil {
		return nil, err
	}
	defer c.BindRequest(ctx)()
	s := &session{comp: c, backend: "remote", owner: cp.Owner, projectID: row.ProjectID, initialURL: row.InitialURL,
		appContextID: row.AppContextID, contextName: row.ContextName, openedAt: opened, lastUsed: time.Now(),
		diagnostics: cp.Diagnostics, extractionOnly: cp.ExtractionOnly, persist: cp.Persist, presentation: cp.Presentation,
		environment: row.Environment, somDirty: true, somRevision: cp.SOMRevision + 1,
		proxy: SessionProxyState{Mode: row.ProxyMode, Provider: row.ProxyProvider, ProfileID: row.ProxyProfileID, ProfileName: row.ProxyProfileName, Country: row.ProxyCountry, StickyScope: row.ProxyStickyScope}}
	s.actionMu.Lock()
	defer s.actionMu.Unlock()
	if err = dbPutSession(db, sessionRecord(id, s, "active", "", nil)); err != nil {
		return nil, err
	}
	a.reg.put(id, s)
	out := a.sessionOutput(id, s)
	out["reconnected"] = true
	out["next_step"] = "Inspect the current page with a fresh screenshot before continuing. Never replay previous inputs."
	return out, nil
}

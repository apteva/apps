package main

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Existing installations can keep reading legacy rows. Verify every encrypted
// row before converting any other row, so a wrong key cannot split a database.
func migrateCredentials(db *sql.DB) error {
	if _, err := secretKey(); err != nil {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query("SELECT id,password_enc FROM cameras")
	if err != nil {
		return err
	}
	defer rows.Close()
	updates := map[int64]string{}
	for rows.Next() {
		var id int64
		var pass string
		if err := rows.Scan(&id, &pass); err != nil {
			return err
		}
		if strings.HasPrefix(pass, "enc::") {
			if _, err := decryptPassword(pass); err != nil {
				return errors.New("camera secret cannot read existing credentials, restore the previous key")
			}
			continue
		}
		enc, err := encryptPassword(pass)
		if err != nil {
			return err
		}
		updates[id] = enc
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for id, enc := range updates {
		if _, err := tx.Exec("UPDATE cameras SET password_enc=? WHERE id=?", enc, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

var checking sync.Map
var healthSlots = make(chan struct{}, 4)

func checkHealth(app *sdk.AppCtx, cam Camera) {
	if _, busy := checking.LoadOrStore(cam.ID, true); busy {
		return
	}
	go func() {
		defer checking.Delete(cam.ID)
		healthSlots <- struct{}{}
		defer func() { <-healthSlots }()
		if isCameraPaused(app.AppDB(), cam.ProjectID, cam.ID) {
			return
		}
		cli, err := clientFor(&cam)
		if err != nil {
			return
		}
		// Capability probing sends a motor stop command. Never run it on a timer.
		_, err = cli.GetDeviceInfo()
		if err != nil {
			_, _ = app.AppDB().Exec("UPDATE cameras SET online=0,last_error='Connection failed' WHERE id=? AND paused=0", cam.ID)
			return
		}
		_, _ = app.AppDB().Exec("UPDATE cameras SET online=1,last_seen_at=?,last_error='' WHERE id=? AND paused=0", time.Now().UTC().Format(time.RFC3339), cam.ID)
	}()
}

var captureSlots = make(chan struct{}, 4)

func markCapture(app *sdk.AppCtx, id int64, status string, file int64) {
	_, err := app.AppDB().Exec("UPDATE motion_events SET capture_status=?,snapshot_file_id=NULLIF(?,0) WHERE id=?", status, file, id)
	if err != nil {
		app.Logger().Warn("capture update failed", "event", id)
	}
}
func queueCapture(app *sdk.AppCtx, cam Camera, id int64) {
	select {
	case captureSlots <- struct{}{}:
	default:
		markCapture(app, id, "busy", 0)
		return
	}
	go func() {
		defer func() { <-captureSlots }()
		status := "capture failed"
		var file int64
		defer func() {
			markCapture(app, id, status, file)
			app.Emit("tapo.capture", map[string]any{"camera_id": cam.ID, "event_id": id, "capture_status": status, "snapshot_file_id": file})
		}()
		data, err := capture(app, &cam, "hd")
		if err != nil {
			return
		}
		if isCameraPaused(app.AppDB(), cam.ProjectID, cam.ID) {
			status = "cancelled"
			return
		}
		status = "storage failed"
		file, err = pushToStorage(app, "/cameras/"+cam.Name, cam.Name, data)
		if err == nil {
			status = "saved"
		}
	}()
}

func (a *App) handleControl(w http.ResponseWriter, r *http.Request, id int64) {
	var body struct {
		Action, Name, Mode, Sensitivity string
		Preset                          string `json:"preset_id"`
		Enabled                         *bool
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		http.Error(w, "invalid command", 400)
		return
	}
	cli, err := clientForID(globalCtx.AppDB(), projectScope(globalCtx), id)
	if err != nil {
		http.Error(w, "camera unavailable", 404)
		return
	}
	var out any = map[string]bool{"ok": true}
	switch body.Action {
	case "presets":
		out, err = cli.PresetList()
	case "save":
		if strings.TrimSpace(body.Name) == "" {
			http.Error(w, "preset name required", 400)
			return
		}
		_, err = cli.PresetSave(body.Name)
	case "recall", "delete":
		if body.Preset == "" {
			http.Error(w, "preset required", 400)
			return
		}
		if body.Action == "recall" {
			err = cli.PresetRecall(body.Preset)
		} else {
			err = cli.PresetDelete(body.Preset)
		}
	case "night":
		err = cli.NightModeSet(body.Mode)
	case "motion", "privacy", "led":
		if body.Enabled == nil {
			http.Error(w, "enabled required", 400)
			return
		}
		switch body.Action {
		case "motion":
			err = cli.MotionDetectionSet(*body.Enabled, body.Sensitivity)
		case "privacy":
			err = cli.PrivacySet(*body.Enabled)
			if err == nil && *body.Enabled {
				stopFeeds(id)
			}
		case "led":
			err = cli.LEDSet(*body.Enabled)
		}
	default:
		http.Error(w, "unknown command", 400)
		return
	}
	if err != nil {
		http.Error(w, "Camera did not confirm the requested change. Check connectivity and model support.", 502)
		return
	}
	writeJSON(w, out)
}

// Resolve the file from the project-scoped event, then read via the bound
// Storage install. Never accept arbitrary Storage file IDs from the panel.
func (a *App) handleEventImage(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	var id int64
	if err := globalCtx.AppDB().QueryRow("SELECT snapshot_file_id FROM motion_events WHERE project_id=? AND id=?", projectScope(globalCtx), pathInt(r.URL.Path, "/event-images/")).Scan(&id); err != nil || id <= 0 {
		w.WriteHeader(404)
		return
	}
	var result struct {
		Data string `json:"content_base64"`
	}
	api := globalCtx.PlatformAPI()
	if api == nil || api.CallAppResult("storage", "files_get_content", map[string]any{"id": id}, &result) != nil {
		w.WriteHeader(502)
		return
	}
	data, err := base64.StdEncoding.DecodeString(result.Data)
	if err != nil || len(data) < 3 || data[0] != 255 || data[1] != 216 {
		w.WriteHeader(502)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}

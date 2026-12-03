package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type Destination struct {
	ID           int64   `json:"id"`
	StreamID     int64   `json:"stream_id"`
	Label        string  `json:"label"`
	Endpoint     string  `json:"origin"`
	KeyHint      string  `json:"key_hint"`
	Enabled      bool    `json:"enabled"`
	Status       string  `json:"status"`
	Failures     int     `json:"consecutive_failures"`
	LastError    string  `json:"last_error,omitempty"`
	Bitrate      int     `json:"current_bitrate_kbps"`
	FPS          float64 `json:"current_fps"`
	LastProgress string  `json:"last_progress_at,omitempty"`
}

const destinationColumns = "id,stream_id,label,endpoint,key_hint,enabled,status,consecutive_failures,last_error,current_bitrate_kbps,current_fps,last_progress_at"

func scanDestination(row rowScanner) (Destination, error) {
	var d Destination
	err := row.Scan(&d.ID, &d.StreamID, &d.Label, &d.Endpoint, &d.KeyHint, &d.Enabled, &d.Status, &d.Failures, &d.LastError, &d.Bitrate, &d.FPS, &d.LastProgress)
	return d, err
}

func listDestinations(ctx *sdk.AppCtx, pid string, id int64) ([]Destination, error) {
	rows, err := ctx.AppDB().Query("SELECT "+destinationColumns+" FROM stream_destinations WHERE project_id=? AND stream_id=? ORDER BY id", pid, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	dests := []Destination{}
	for rows.Next() {
		d, err := scanDestination(rows)
		if err != nil {
			return nil, err
		}
		dests = append(dests, d)
	}
	return dests, rows.Err()
}

type relaySecret struct {
	URL string
	Key string
}

func destinationCipher(ctx *sdk.AppCtx, create bool) (cipher.AEAD, error) {
	path := filepath.Join(ctx.DataDir(), "streaming-destinations.key")
	key, err := os.ReadFile(path)
	if os.IsNotExist(err) && create {
		var count int
		if err = ctx.AppDB().QueryRow("SELECT COUNT(*) FROM stream_destinations").Scan(&count); err != nil {
			return nil, err
		}
		if count != 0 {
			return nil, errors.New("restore streaming-destinations.key from backup")
		}
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		// Publish a complete key atomically before committing any ciphertext.
		f, e := os.CreateTemp(ctx.DataDir(), ".destinations-key-*")
		if e != nil {
			return nil, e
		}
		defer os.Remove(f.Name())
		_, err = f.Write(key)
		if err == nil {
			err = f.Sync()
		}
		if e = f.Close(); err == nil {
			err = e
		}
		if err == nil {
			err = os.Link(f.Name(), path)
		}
		if err == nil {
			dir, e := os.Open(ctx.DataDir())
			if e != nil {
				return nil, e
			}
			err = dir.Sync()
			dir.Close()
		}

	}
	if err != nil || len(key) != 32 {
		return nil, errors.New("destination encryption key unavailable")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func associatedData(pid string, stream, id int64) []byte {
	return []byte(fmt.Sprintf("%s/%d/%d", pid, stream, id))
}
func readSecret(ctx *sdk.AppCtx, pid string, stream, id int64) (relaySecret, error) {
	var secret relaySecret
	var encrypted []byte
	err := ctx.AppDB().QueryRow("SELECT sealed_key FROM stream_destinations WHERE project_id=? AND stream_id=? AND id=?", pid, stream, id).Scan(&encrypted)
	if err != nil {
		return secret, err
	}
	g, err := destinationCipher(ctx, false)
	if err != nil {
		return secret, err
	}
	if len(encrypted) < g.Overhead() {
		return secret, errors.New("invalid destination credential")
	}
	plain, err := g.Open(nil, nil, encrypted, associatedData(pid, stream, id))
	if err != nil {
		return secret, errors.New("cannot open destination credential")
	}
	err = json.Unmarshal(plain, &secret)
	return secret, err
}

func (a *App) destinationTools() []sdk.Tool {
	var out []sdk.Tool
	for _, action := range []string{"add", "update", "remove", "list"} {
		props := map[string]any{"id": map[string]any{"type": "integer", "description": "Stream ID"}}
		required := []string{"id"}
		if action == "remove" || action == "update" {
			props["destination_id"] = map[string]any{"type": "integer"}
			required = append(required, "destination_id")
		}
		if action == "add" || action == "update" {
			props["label"] = map[string]any{"type": "string"}
			props["url"] = map[string]any{"type": "string", "description": "Provider RTMP(S) server URL, separate from the stream key."}
			props["stream_key"] = map[string]any{"type": "string", "writeOnly": true}
			props["enabled"] = map[string]any{"type": "boolean"}
		}
		if action == "add" {
			required = append(required, "label", "url", "stream_key")
		}
		out = append(out, sdk.Tool{
			Name:        "streams_destination_" + action,
			Description: "Manage an outbound RTMP(S) destination: " + action + ".",
			InputSchema: schemaObject(props, required),
			Handler:     func(ctx *sdk.AppCtx, args map[string]any) (any, error) { return a.destinationTool(ctx, args, action) },
		})
	}
	return out
}

func (a *App) destinationTool(ctx *sdk.AppCtx, args map[string]any, action string) (any, error) {
	pid, err := resolveProjectFromArgs(args)
	if err != nil {
		return nil, err
	}
	stream, id := int64Arg(args, "id"), int64Arg(args, "destination_id")
	// Resolve outside the lifecycle lock so a DNS timeout cannot delay ingest.
	if _, ok := args["url"]; ok && (action == "add" || action == "update") {
		check, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := resolveTarget(check, strArg(args, "url"), allowPrivate(ctx)); err != nil {
			return nil, err
		}
	}
	a.lifecycle.Lock()
	defer a.lifecycle.Unlock()
	if a.closing || a.standby {
		return nil, errors.New("streaming handoff in progress")
	}
	s, err := a.dbGet(ctx, pid, stream)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, errors.New("stream not found")
	}
	if action == "list" {
		rows, e := listDestinations(ctx, pid, stream)
		return map[string]any{"destinations": rows}, e
	}
	if action == "remove" {
		_, e := scanDestination(ctx.AppDB().QueryRow("SELECT "+destinationColumns+" FROM stream_destinations WHERE project_id=? AND stream_id=? AND id=?", pid, stream, id))
		if errors.Is(e, sql.ErrNoRows) {
			return map[string]any{"removed": true}, nil
		}
		if e != nil {
			return nil, e
		}
		a.stopRelay(id)
		res, e := ctx.AppDB().Exec("DELETE FROM stream_destinations WHERE project_id=? AND stream_id=? AND id=?", pid, stream, id)
		if e != nil {
			return nil, e
		}
		n, _ := res.RowsAffected()
		if n > 0 {
			destinationEvent(ctx, s, id, "removed")
		}
		return map[string]any{"removed": true}, nil
	}
	if s.Status == "ended" || s.Status == "errored" {
		return nil, errors.New("stream is terminal")
	}
	var d Destination
	var secret relaySecret
	if action == "update" {
		d, err = scanDestination(ctx.AppDB().QueryRow("SELECT "+destinationColumns+" FROM stream_destinations WHERE project_id=? AND stream_id=? AND id=?", pid, stream, id))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("destination not found")
		}
		if err != nil {
			return nil, err
		}
		secret, err = readSecret(ctx, pid, stream, id)
		if err != nil {
			return nil, err
		}
	} else {
		d.Enabled = true
	}
	if v, ok := args["url"]; ok {
		secret.URL, _ = v.(string)
	}
	if v, ok := args["stream_key"]; ok {
		secret.Key, _ = v.(string)
	}
	if v, ok := args["label"]; ok {
		d.Label, _ = v.(string)
		d.Label = strings.TrimSpace(d.Label)
	}
	if v, ok := args["enabled"]; ok {
		d.Enabled, ok = v.(bool)
		if !ok {
			return nil, errors.New("enabled must be boolean")
		}
	}
	if d.Label == "" || len(d.Label) > 128 || secret.Key == "" || len(secret.Key) > 4096 || strings.ContainsAny(secret.Key, "\x00\r\n") {
		return nil, errors.New("valid label and stream key required")
	}
	u, err := parseTarget(secret.URL)
	if err != nil {
		return nil, err
	}
	d.Endpoint = u.Scheme + "://" + u.Host
	d.KeyHint = "••••"
	if len(secret.Key) >= 12 {
		d.KeyHint += secret.Key[len(secret.Key)-4:]
	}
	g, err := destinationCipher(ctx, action == "add")
	if err != nil {
		return nil, err
	}
	// Join the old writer before changing its configuration. It may require
	// the single DB connection to acknowledge cancellation.
	if action == "update" {
		a.stopRelay(id)
	}
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if action == "add" {
		cap := configPositive(ctx, "max_destinations_per_stream", 5)
		result, e := tx.Exec(`INSERT INTO stream_destinations(project_id,stream_id,label,endpoint,key_hint,sealed_key,enabled)
     SELECT ?,?,?,?,?,X'',? WHERE (SELECT COUNT(*) FROM stream_destinations WHERE project_id=? AND stream_id=?)<?`, pid, stream, d.Label, d.Endpoint, d.KeyHint, d.Enabled, pid, stream, cap)
		if e != nil {
			return nil, e
		}
		n, _ := result.RowsAffected()
		if n == 0 {
			return nil, errors.New("destination limit reached")
		}
		id, err = result.LastInsertId()
		if err != nil {
			return nil, err
		}
	}
	plain, err := json.Marshal(secret)
	if err != nil {
		return nil, err
	}
	sealed := g.Seal(nil, nil, plain, associatedData(pid, stream, id))
	_, err = tx.Exec("UPDATE stream_destinations SET label=?,endpoint=?,key_hint=?,sealed_key=?,enabled=?,status='idle',last_error='',consecutive_failures=0,current_bitrate_kbps=0,current_fps=0 WHERE project_id=? AND stream_id=? AND id=?", d.Label, d.Endpoint, d.KeyHint, sealed, d.Enabled, pid, stream, id)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	kind := "added"
	if action == "update" {
		kind = "updated"
	}
	destinationEvent(ctx, s, id, kind)
	d, err = scanDestination(ctx.AppDB().QueryRow("SELECT "+destinationColumns+" FROM stream_destinations WHERE project_id=? AND stream_id=? AND id=?", pid, stream, id))
	return map[string]any{"destination": d}, err
}

func destinationEvent(ctx *sdk.AppCtx, s *Stream, id int64, kind string) {
	emitStreamEvent(ctx, s, "destination_"+kind, "", map[string]any{"destination_id": id})
}
func configPositive(ctx *sdk.AppCtx, key string, fallback int) int {
	v, e := strconv.Atoi(ctx.Config().Get(key))
	if e == nil && v > 0 && v <= 86400 {
		return v
	}
	return fallback
}

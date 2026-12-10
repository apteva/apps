package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
)

// Prompts and replies must never reach the database, an event, or a log.
// Provider error text can quote either, so only these codes are recorded;
// the text itself lives in memory for retries and the caller's response.
const (
	codeProviderError   = "provider_error"
	codeRateLimited     = "rate_limited"
	codeTimeout         = "timeout"
	codeCancelled       = "cancelled"
	codeAuthFailed      = "auth_failed"
	codeInvalidRequest  = "invalid_request"
	codeInvalidResponse = "invalid_response"
	codeUnavailable     = "unavailable"
	codeUnknown         = "unknown"
)

var storedErrorCodes = []string{codeProviderError, codeRateLimited, codeTimeout, codeCancelled, codeAuthFailed,
	codeInvalidRequest, codeInvalidResponse, codeUnavailable, codeUnknown}

type storedErr struct {
	Code       string
	HTTPStatus int // the provider's status; 0 when it did not send one
}

// storedError describes an error using its type and HTTP status only. It
// never looks at the message.
func storedError(err error) storedErr {
	if err == nil {
		return storedErr{}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, errClientGone) {
		return storedErr{Code: codeCancelled}
	}
	var te typedErr
	if errors.As(err, &te) {
		if te.recordAs != "" {
			return storedErr{Code: te.recordAs}
		}
		if te.typ != "provider_error" {
			if te.status >= 400 && te.status < 500 {
				return storedErr{Code: codeInvalidRequest}
			}
			return storedErr{Code: codeUnknown}
		}
		code := codeProviderError
		switch te.status {
		case http.StatusUnauthorized, http.StatusForbidden:
			code = codeAuthFailed
		case http.StatusTooManyRequests:
			code = codeRateLimited
		case http.StatusRequestTimeout, http.StatusGatewayTimeout:
			code = codeTimeout
		case http.StatusBadGateway, http.StatusServiceUnavailable, 529:
			code = codeUnavailable
		default:
			if te.status >= 400 && te.status < 500 {
				code = codeInvalidRequest
			}
		}
		return storedErr{Code: code, HTTPStatus: te.status}
	}
	var ne net.Error
	if errors.As(err, &ne) {
		if ne.Timeout() {
			return storedErr{Code: codeTimeout}
		}
		return storedErr{Code: codeUnavailable}
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return storedErr{Code: codeTimeout}
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return storedErr{Code: codeUnavailable}
	}
	return storedErr{Code: codeUnknown}
}

// addTo puts the error in a record in place of its text.
func (e storedErr) addTo(record map[string]any) map[string]any {
	record["error"] = e.Code
	if e.HTTPStatus > 0 {
		record["http_status"] = e.HTTPStatus
	}
	return record
}

var providerRequestIDFormat = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,199}$`)

// failedRequestID is the id a provider gave a failed call, or "" when the
// gateway made the id up or the value does not look like an id.
func failedRequestID(result *chatResult) string {
	if result == nil || strings.HasPrefix(result.RequestID, "llm_") || !providerRequestIDFormat.MatchString(result.RequestID) {
		return ""
	}
	return result.RequestID
}

// scrubStoredText removes error text and prompts saved before v0.9.0. It is
// safe to repeat: current rows hold codes and are left alone.
func scrubStoredText(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS gateway_state (key TEXT PRIMARY KEY, value TEXT NOT NULL DEFAULT '')`); err != nil {
		return err
	}
	codes := "'" + strings.Join(storedErrorCodes, "','") + "'"
	var changed int64
	for _, stmt := range []string{
		`UPDATE audit_logs SET message='' WHERE action IN ('provider.failed','request.failed') AND message NOT IN ('',` + codes + `)`,
		`UPDATE compute_requests SET input_json=X'' WHERE length(input_json) > 0`,
	} {
		res, err := tx.Exec(stmt)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		changed += n
	}
	for _, col := range []struct{ table, key, name, empty string }{
		{"usage_events", "id", "usage_details_json", "{}"},
		{"compute_requests", "usage_id", "prior_attempts", "[]"},
	} {
		n, err := scrubErrorText(tx, col.table, col.key, col.name, col.empty)
		if err != nil {
			return fmt.Errorf("%s: %w", col.table, err)
		}
		changed += n
	}
	// The old bytes stay in the file until compactStoredText has run.
	if changed > 0 {
		if _, err := tx.Exec(`DELETE FROM gateway_state WHERE key=?`, textRemovedKey); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func scrubErrorText(tx *sql.Tx, table, key, column, empty string) (int64, error) {
	type row struct {
		id  int64
		raw []byte
	}
	var changed, after int64
	for {
		rows, err := tx.Query(`SELECT `+key+`, CAST(`+column+` AS BLOB) FROM `+table+`
			WHERE `+key+`>? AND CAST(`+column+` AS TEXT) LIKE '%"error"%' ORDER BY `+key+` LIMIT 50`, after)
		if err != nil {
			return changed, err
		}
		var batch []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.raw); err != nil {
				rows.Close()
				return changed, err
			}
			batch = append(batch, r)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return changed, err
		}
		if len(batch) == 0 {
			return changed, nil
		}
		for _, r := range batch {
			after = r.id
			var value any
			dec := json.NewDecoder(strings.NewReader(string(r.raw)))
			dec.UseNumber()
			out := []byte(empty)
			if dec.Decode(&value) == nil {
				if !dropErrorText(value) {
					continue
				}
				if out, err = json.Marshal(value); err != nil {
					return changed, err
				}
			}
			if _, err := tx.Exec(`UPDATE `+table+` SET `+column+`=? WHERE `+key+`=?`, string(out), r.id); err != nil {
				return changed, err
			}
			changed++
		}
	}
}

// dropErrorText removes "error" values that are not codes from usage
// details ({error, attempts: [{error}]}) or a bare attempts list.
func dropErrorText(value any) bool {
	changed := false
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			if dropErrorText(item) {
				changed = true
			}
		}
	case map[string]any:
		if text, ok := v["error"]; ok && !isStoredErrorCode(text) {
			delete(v, "error")
			changed = true
		}
		if attempts, ok := v["attempts"]; ok && dropErrorText(attempts) {
			changed = true
		}
	}
	return changed
}

func isStoredErrorCode(v any) bool {
	for _, code := range storedErrorCodes {
		if v == code {
			return true
		}
	}
	return false
}

const textRemovedKey = "removed_text_compacted"

// compactStoredText rewrites the database file once after a scrub. SQLite
// keeps the bytes of changed and deleted rows in free pages and the WAL, and
// secure_delete does not reach pages freed before it was turned on.
func compactStoredText(ctx context.Context, db *sql.DB) error {
	var done int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM gateway_state WHERE key=?`, textRemovedKey).Scan(&done); err != nil || done > 0 {
		return err
	}
	if _, err := db.ExecContext(ctx, `VACUUM`); err != nil {
		return fmt.Errorf("remove old text from the database file: %w", err)
	}
	var busy, logged, moved int
	if err := db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logged, &moved); err != nil {
		return err
	}
	if busy != 0 {
		return errors.New("remove old text from the database log: database is busy, will retry")
	}
	_, err := db.ExecContext(ctx, `INSERT OR REPLACE INTO gateway_state(key,value) VALUES(?,datetime('now'))`, textRemovedKey)
	return err
}

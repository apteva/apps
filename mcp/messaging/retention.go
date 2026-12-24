package main

import (
	"database/sql"
	"strconv"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	failedJobSourceRetention  = 14 * 24 * time.Hour
	unmatchedEventRetention   = 30 * 24 * time.Hour
	deliveryEventRawRetention = 90 * 24 * time.Hour
	retentionBatch            = 200
	eventRawCursorSetting     = "retention:delivery_event_raw"
)

// pruneProcessedWork drops payloads nothing will read again. It runs with the
// recovery worker, so each step is one small batch on the single write
// connection.
func pruneProcessedWork(ctx *sdk.AppCtx) error {
	now := time.Now()
	// next_attempt of a failed job is set when it fails, a few hours ahead. The
	// job itself stays: a later redispatch still routes the stored message.
	if _, err := ctx.AppDB().Exec(`UPDATE inbound_jobs SET source='{}' WHERE message_id IN (
		SELECT message_id FROM inbound_jobs WHERE status='failed' AND next_attempt<? AND source<>'{}' LIMIT ?)`,
		now.Add(-failedJobSourceRetention).Unix(), retentionBatch); err != nil {
		return err
	}
	if _, err := ctx.AppDB().Exec(`DELETE FROM unmatched_provider_events WHERE id IN (
		SELECT id FROM (SELECT id,created_at FROM unmatched_provider_events ORDER BY id LIMIT ?) WHERE created_at<?)`,
		retentionBatch, now.Add(-unmatchedEventRetention).UTC().Format(time.DateTime)); err != nil {
		return err
	}
	return pruneDeliveryEventPayloads(ctx, now.Add(-deliveryEventRawRetention))
}

// pruneDeliveryEventPayloads walks delivery_events once in id order and clears
// old raw payloads. The event itself (kind, recipient, reason, time) stays.
// Bounces and complaints keep their payload as evidence for suppressions and
// auto-reply detection.
func pruneDeliveryEventPayloads(ctx *sdk.AppCtx, cutoff time.Time) error {
	var saved string
	if err := ctx.AppDB().QueryRow(`SELECT value FROM messaging_settings WHERE name=?`, eventRawCursorSetting).Scan(&saved); err != nil && err != sql.ErrNoRows {
		return err
	}
	cursor, _ := strconv.ParseInt(saved, 10, 64)
	var last sql.NullInt64
	// Stop at the first event that is still recent; ids follow arrival order.
	if err := ctx.AppDB().QueryRow(`WITH batch AS (SELECT id,occurred_at FROM delivery_events WHERE id>? ORDER BY id LIMIT ?)
		SELECT max(id) FROM batch WHERE id < COALESCE((SELECT min(id) FROM batch WHERE julianday(occurred_at)>=julianday(?)), 9223372036854775807)`,
		cursor, retentionBatch, cutoff.UTC().Format(time.RFC3339)).Scan(&last); err != nil || !last.Valid {
		return err
	}
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE delivery_events SET raw='{}' WHERE id>? AND id<=? AND kind NOT IN ('bounced','complained') AND raw<>'{}'`, cursor, last.Int64); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO messaging_settings(name,value) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value`, eventRawCursorSetting, strconv.FormatInt(last.Int64, 10)); err != nil {
		return err
	}
	return tx.Commit()
}

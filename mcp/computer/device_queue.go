package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/apteva/apps/mcp/computer/internal/browser/mobile"
)

// deviceWaiterTTL is how long a waiter stays in line without checking in.
// Waiters check in at least every few seconds, and the head of the line also
// spends up to 30 s in one Mobile open, so this leaves room for both while
// letting the line move on soon after a caller gives up or crashes.
const deviceWaiterTTL = 45 * time.Second

// deviceQueue is the waiting list for busy phones, kept in Computer's own
// database. On a global install that database is shared by every project, so
// the line is first come, first served across projects. Callers only learn
// their own place in line, never who is ahead of them.
type deviceQueue struct {
	db        *sql.DB
	projectID string
	now       func() time.Time
}

func newDeviceQueue(ctx *sdk.AppCtx) mobile.Queue {
	if ctx == nil || ctx.AppDB() == nil {
		return nil
	}
	return &deviceQueue{db: ctx.AppDB(), projectID: ctx.CurrentProject(), now: time.Now}
}

func (q *deviceQueue) live() int64 { return q.now().Add(-deviceWaiterTTL).UnixNano() }

func (q *deviceQueue) Join(ctx context.Context, device string) (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	ticket := "wt_" + hex.EncodeToString(b)
	now := q.now().UnixNano()
	// Drop waiters that stopped checking in so the table stays small.
	if _, err := q.db.ExecContext(ctx, `DELETE FROM computer_device_waiters WHERE last_seen_at<?`, q.live()); err != nil {
		return "", err
	}
	_, err := q.db.ExecContext(ctx, `INSERT INTO computer_device_waiters(ticket,device_id,project_id,created_at,last_seen_at) VALUES(?,?,?,?,?)`, ticket, device, q.projectID, now, now)
	if err != nil {
		return "", err
	}
	return ticket, nil
}

func (q *deviceQueue) Position(ctx context.Context, device, ticket string) (int, error) {
	// A ticket that stopped checking in has lost its place; the caller must
	// join again at the back instead of reclaiming its old position.
	res, err := q.db.ExecContext(ctx, `UPDATE computer_device_waiters SET last_seen_at=? WHERE ticket=? AND device_id=? AND last_seen_at>=?`, q.now().UnixNano(), ticket, device, q.live())
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return 0, mobile.ErrTicketLapsed
	}
	var ahead int
	err = q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM computer_device_waiters AS other, computer_device_waiters AS mine
		WHERE mine.ticket=? AND other.device_id=mine.device_id AND other.last_seen_at>=?
		AND (other.created_at<mine.created_at OR (other.created_at=mine.created_at AND other.ticket<mine.ticket))`, ticket, q.live()).Scan(&ahead)
	return ahead, err
}

func (q *deviceQueue) Waiting(ctx context.Context, device string) (int, error) {
	var n int
	err := q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM computer_device_waiters WHERE device_id=? AND last_seen_at>=?`, device, q.live()).Scan(&n)
	return n, err
}

func (q *deviceQueue) Leave(ctx context.Context, device, ticket string) {
	_, _ = q.db.ExecContext(ctx, `DELETE FROM computer_device_waiters WHERE ticket=? AND device_id=?`, ticket, device)
}

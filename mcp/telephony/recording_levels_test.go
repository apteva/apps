package main

import (
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestRecordingBalanceHistory(t *testing.T) {
	for hour := 0; hour < 24; hour++ {
		if balanceWindow(time.Date(2026, 1, 1, hour, 0, 0, 0, time.UTC)) != (hour >= 1 && hour < 5) {
			t.Fatal(hour)
		}
	}
	app, ctx := withTelephonyTestContext(t, &answerPlatform{})
	rec, _ := captureAcceleratedRecording(t, app, "inbound", 1)
	fixture := newRecordingStorageFixture(t)
	server := httptest.NewServer(fixture)
	defer server.Close()
	t.Setenv("APTEVA_GATEWAY_URL", server.URL)
	t.Setenv("APTEVA_OUTBOUND_TOKEN", "test")
	claim, err := app.db().claimRecordingImport("project-a")
	if err != nil || claim == nil {
		t.Fatal(claim, err)
	}
	if err = app.importRecording(t.Context(), ctx, claim); err != nil {
		t.Fatal(err)
	}
	stored, err := app.db().findRecording(rec.ID)
	if err != nil || stored.LevelVersion != 1 || stored.BalancedFileID != 0 {
		t.Fatal(stored, err)
	}
	original := stored.StorageFileID
	checkPlayback := func(query string, file int64) {
		t.Helper()
		w := httptest.NewRecorder()
		app.serveRecordingContent(w, httptest.NewRequest("GET", "/"+query, nil), ctx, stored)
		if w.Code != 307 || w.Header().Get("Location") != storagePlaybackURL(stored.ProjectID, file) {
			t.Fatalf("expected direct playback %d got %d %v", file, w.Code, w.Header())
		}
	}
	checkPlayback("", original)
	hash, err := fileSHA256(fixture.files[original])
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an existing 0.39 installation, then a worker restart during a lease.
	now := time.Now()
	if _, err = ctx.AppDB().Exec("UPDATE recordings SET level_version=0,level_retry_at=? WHERE id=?", now.Add(time.Hour).Unix(), rec.ID); err != nil {
		t.Fatal(err)
	}
	run := func(at time.Time) {
		t.Helper()
		if err := app.balanceOneRecording(t.Context(), ctx, at); err != nil {
			t.Fatal(err)
		}
		stored, err = app.db().findRecording(rec.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	run(now)
	if stored.LevelVersion != 0 {
		t.Fatal("overrode an unexpired lease")
	}
	later := now.Add(2 * time.Hour)
	app.recordingWriters.Add(1)
	run(later)
	app.recordingWriters.Add(-1)
	if stored.LevelVersion != 0 {
		t.Fatal("started while recording")
	}
	if err = app.runRecordingBalance(t.Context(), ctx); err != nil {
		t.Fatal(err)
	}
	run(later)
	if stored.LevelVersion != 1 || stored.StorageFileID != original || stored.BalancedFileID == 0 || stored.BalancedFileID == original {
		t.Fatal(stored)
	}
	copyID := stored.BalancedFileID
	checkPlayback("", copyID)
	checkPlayback("?variant=original", original)
	if got, err := fileSHA256(fixture.files[original]); err != nil || got != hash {
		t.Fatal("original changed", err)
	}
	if _, err = os.Stat(fixture.files[copyID]); err != nil {
		t.Fatal(err)
	}
	run(later.Add(time.Hour * 24))
	if stored.BalancedFileID != copyID || len(fixture.files) != 2 {
		t.Fatal("duplicate copy")
	}
	if _, err = ctx.AppDB().Exec("UPDATE recordings SET deleted_at='deleted' WHERE id=?", rec.ID); err != nil {
		t.Fatal(err)
	}
	var orphan int64
	if err = ctx.AppDB().QueryRow("SELECT file_id FROM recording_orphan_files WHERE project_id=?", stored.ProjectID).Scan(&orphan); err != nil || orphan != copyID {
		t.Fatal(err, orphan)
	}
}

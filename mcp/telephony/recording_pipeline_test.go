package main

import (
	"context"
	"net/http/httptest"
	"os"
	"runtime"
	"testing"
	"time"
)

func TestRecordingPipeline(t *testing.T) {
	a, app := withTelephonyTestContext(t, &answerPlatform{})
	old := runtime.GOMAXPROCS(4)
	defer runtime.GOMAXPROCS(old)
	fixture := newRecordingStorageFixture(t)
	server := httptest.NewServer(fixture)
	defer server.Close()
	t.Setenv("APTEVA_GATEWAY_URL", server.URL)
	t.Setenv("APTEVA_OUTBOUND_TOKEN", "test")
	var originals []string
	for range 3 {
		_, path := captureAcceleratedRecording(t, a, "outbound", 1)
		originals = append(originals, path)
	}
	ctx := t.Context()
	if got := a.recordingParallelism(ctx); got != 2 {
		t.Fatal(got)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := a.drainRecordings(cancelled, app); err != nil {
		t.Fatal(err)
	}
	if q, err := a.recordingQueue(ctx, "project-a"); err != nil || q.Pending != 3 {
		t.Fatal(q, err)
	}
	if err := a.drainRecordings(ctx, app); err != nil {
		t.Fatal(err)
	}
	if q, err := a.recordingQueue(ctx, "project-a"); err != nil || q.Pending+q.Importing+q.Failed != 0 || q.Metrics.Stored != 3 || q.Metrics.LastEncoder == "" || q.Metrics.TotalMS <= 0 {
		t.Fatal(q, err)
	}
	for _, path := range originals {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.db().insertCall(testCall("active", "in-progress")); err != nil {
		t.Fatal(err)
	}
	if got := a.recordingParallelism(ctx); got != 1 {
		t.Fatal(got)
	}
	fixture.badHash = true
	_, original := captureAcceleratedRecording(t, a, "outbound", 1)
	if err := a.drainRecordings(ctx, app); err != nil {
		t.Fatal(err)
	}
	if q, err := a.recordingQueue(ctx, "project-a"); err != nil || q.Failed != 1 || q.Metrics.Failures != 1 {
		t.Fatal(q, err)
	}
	if _, err := os.Stat(original); err != nil {
		t.Fatal(err)
	}
	if q, err := a.recordingQueue(ctx, "other"); err != nil || q.Failed+q.Pending != 0 || q.Metrics.Stored != 0 {
		t.Fatal(q, err)
	}
}

func TestRecordingQueueProgress(t *testing.T) {
	a, _ := withTelephonyTestContext(t, &answerPlatform{})
	path := recordingWorkerDest(t)
	if err := os.Truncate(path, 16000); err != nil {
		t.Fatal(err)
	}
	job := &recordingJob{started: time.Now(), durationMS: 2000}
	recordingStage(context.WithValue(t.Context(), recordingJobKey{}, job), "encoding", path, "")
	a.recordingPipeline.projects = map[string]*recordingCounters{"a": {active: map[string]*recordingJob{"item": job}}}
	q, err := a.recordingQueue(t.Context(), "a")
	if err != nil || len(q.Running) != 1 || q.Running[0].Percent != 50 {
		t.Fatal(q, err)
	}
	if q, err = a.recordingQueue(t.Context(), "b"); err != nil || len(q.Running) != 0 {
		t.Fatal(q, err)
	}
}

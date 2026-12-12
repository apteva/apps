package main

import (
	"context"
	"errors"
	"os"
	"runtime"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// The scheduler serializes project ticks. Admit each import independently so
// the SDK can enforce smaller operator limits and give other work a turn.
type recordingPipeline struct {
	claim    sync.Mutex
	mu       sync.Mutex
	projects map[string]*recordingCounters
}
type recordingCounters struct {
	Stored      int64  `json:"stored"`
	Failures    int64  `json:"failures"`
	LastMS      int64  `json:"last_ms"`
	TotalMS     int64  `json:"total_ms"`
	LastEncoder string `json:"last_encoder,omitempty"`
	active      map[string]*recordingJob
}
type recordingJob struct {
	mu                   sync.Mutex
	started              time.Time
	durationMS           int64
	stage, path, encoder string
}
type recordingJobKey struct{}

func recordingStage(ctx context.Context, stage, path, encoder string) {
	job, _ := ctx.Value(recordingJobKey{}).(*recordingJob)
	if job == nil {
		return
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	job.stage, job.path = stage, path
	if encoder != "" {
		job.encoder = encoder
	}
}

type recordingProgress struct {
	ID      string `json:"id"`
	Stage   string `json:"stage"`
	Elapsed int64  `json:"elapsed_ms"`
	Percent int64  `json:"percent,omitempty"`
}

func (job *recordingJob) progress(id string) recordingProgress {
	job.mu.Lock()
	stage, path, duration := job.stage, job.path, job.durationMS
	job.mu.Unlock()
	p := recordingProgress{ID: id, Stage: stage, Elapsed: time.Since(job.started).Milliseconds()}
	// Both encoders write 128 kbit/s CBR. Until upload verification the estimate
	// stays below 100%, including the seek tag and encoder padding.
	if path != "" && duration > 0 {
		if f, err := os.Stat(path); err == nil {
			p.Percent = min(99, f.Size()*100/16/duration)
		}
	}
	return p
}

func (a *App) recordingParallelism(ctx context.Context) int {
	if runtime.GOMAXPROCS(0) < 3 || a.recordingWriters.Load() > 0 {
		return 1
	}
	var live bool
	if err := a.db().db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM calls INDEXED BY idx_calls_live_lifecycle
 WHERE status NOT IN ('completed','failed','no-answer','busy','canceled'))`).Scan(&live); err != nil || live {
		return 1
	}
	return 2
}

func (a *App) processRecording(c context.Context, app *sdk.AppCtx, row *recordingRow) error {
	p := &a.recordingPipeline
	job := &recordingJob{started: time.Now(), stage: "preparing", durationMS: row.DurationMS}
	p.mu.Lock()
	if p.projects == nil {
		p.projects = make(map[string]*recordingCounters)
	}
	counters := p.projects[row.ProjectID]
	if counters == nil {
		counters = &recordingCounters{active: map[string]*recordingJob{}}
		p.projects[row.ProjectID] = counters
	}
	counters.active[row.ID] = job
	p.mu.Unlock()
	err := a.importRecording(context.WithValue(c, recordingJobKey{}, job), app, row)
	unavailable := errors.Is(err, errRecordingStorageUnbound)
	if unavailable {
		a.db().markRecordingProviderOnly(row.ID, row.ImportStartedAt)
	} else if err != nil {
		a.db().failRecordingImport(row.ID, err, row.ImportStartedAt)
		app.Logger().Warn("recording import", "recording", row.ID, "call", row.CallID, "err", err)
	}
	p.mu.Lock()
	delete(counters.active, row.ID)
	if !unavailable {
		counters.LastMS = time.Since(job.started).Milliseconds()
		counters.TotalMS += counters.LastMS
		if job.encoder != "" {
			counters.LastEncoder = job.encoder
		}
		if err == nil {
			counters.Stored++
		} else {
			counters.Failures++
		}
	}
	p.mu.Unlock()
	return err
}

// Bound each turn so maintenance and other projects still get serviced.
// The window controls new claims only. Never cancel a slow upload on rotation.
func (a *App) drainRecordings(c context.Context, app *sdk.AppCtx) error {
	deadline := time.Now().Add(20 * time.Second)
	project := currentProject(app)
	workers := a.recordingParallelism(c)
	errorsByWorker := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 32 && time.Now().Before(deadline) && c.Err() == nil; n++ {
				again := false
				err := app.WithWorkload(c, "recording_import", func(admitted context.Context) error {
					if i > 0 && (a.recordingParallelism(admitted) < 2 || len(playbackCache.slots) > 1) {
						return nil
					}
					end, err := a.runtimeBegin(true)
					if err != nil {
						return nil
					}
					defer end()
					// Serialize only the short SELECT/UPDATE transaction, never file work.
					a.recordingPipeline.claim.Lock()
					row, err := a.db().claimRecordingImport(project)
					a.recordingPipeline.claim.Unlock()
					if err != nil || row == nil {
						return err
					}
					again = a.processRecording(admitted, app, row) == nil
					return nil
				})
				if err != nil || !again {
					errorsByWorker[i] = err
					return
				}
			}
		}()
	}
	wg.Wait()
	return errors.Join(errorsByWorker...)
}

type recordingQueueSnapshot struct {
	Pending   int                 `json:"pending"`
	Failed    int                 `json:"failed"`
	Importing int                 `json:"importing"`
	Running   []recordingProgress `json:"running"`
	Metrics   recordingCounters   `json:"metrics"`
}

func (a *App) recordingQueue(ctx context.Context, project string) (recordingQueueSnapshot, error) {
	q := recordingQueueSnapshot{Running: []recordingProgress{}}
	err := a.db().db.QueryRowContext(ctx, `SELECT COUNT(*) FILTER(WHERE storage_status='pending'),COUNT(*) FILTER(WHERE storage_status='failed'),
 (SELECT COUNT(*) FROM recordings INDEXED BY idx_recordings_importing WHERE project_id=? AND storage_status='importing' AND deleted_at='')
 FROM recordings INDEXED BY idx_recordings_import_candidates WHERE project_id=? AND deleted_at='' AND provider_status='completed' AND storage_status IN ('pending','failed','provider_only')`, project, project).Scan(&q.Pending, &q.Failed, &q.Importing)
	if err != nil {
		return q, err
	}
	p := &a.recordingPipeline
	p.mu.Lock()
	jobs := map[string]*recordingJob{}
	if counters := p.projects[project]; counters != nil {
		q.Metrics = *counters
		q.Metrics.active = nil
		for id, j := range counters.active {
			jobs[id] = j
		}
	}
	p.mu.Unlock()
	for id, j := range jobs {
		q.Running = append(q.Running, j.progress(id))
	}
	return q, nil
}

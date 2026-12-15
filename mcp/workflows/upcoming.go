package main

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Jobs redacts input and URLs. Keep the public schedule name and dispatch
// time. Only app_tool targets positively identify a Workflows invocation.
type upcomingJob struct {
	ID      int64     `json:"id"`
	Name    string    `json:"name"`
	Project string    `json:"project_id"`
	Next    time.Time `json:"next_run_at"`
	Retry   bool      `json:"retry"`
}

type jobSummary struct {
	ID      int64                            `json:"id"`
	Project string                           `json:"project_id"`
	Name    string                           `json:"name"`
	Status  string                           `json:"status"`
	Paused  bool                             `json:"paused"`
	Attempt int                              `json:"attempt"`
	Next    string                           `json:"next_run_at"`
	Target  struct{ Kind, App, Tool string } `json:"target"`
}
type jobsPage struct {
	Jobs   []jobSummary `json:"jobs"`
	More   bool         `json:"has_more"`
	Cursor int64        `json:"next_cursor"`
}

func (j jobSummary) candidate(pid string) (upcomingJob, bool) {
	at, err := time.Parse(time.RFC3339Nano, j.Next)
	if err != nil || j.ID < 1 || j.Project != "" && j.Project != pid || j.Status != "pending" || j.Paused || j.Target.Kind != "app_tool" {
		return upcomingJob{}, false
	}
	return upcomingJob{j.ID, j.Name, pid, at.UTC(), j.Attempt > 0}, true
}

func scheduledJobs(ctx context.Context, app *sdk.AppCtx, pid string) ([]upcomingJob, bool) {
	client := app.WithProject(pid).PlatformAPI()
	if client == nil {
		return nil, false
	}
	args := map[string]any{"status": "pending", "limit": 200, "_project_id": pid}
	var out, candidates []upcomingJob
	var before int64
	complete := false
	for page := 0; page < 10; page++ {
		var data jobsPage
		if ctx.Err() != nil || sdk.CallAppResultContext(ctx, client, "jobs", "jobs_list", args, &data) != nil {
			break
		}
		for _, j := range data.Jobs {
			row, ok := j.candidate(pid)
			if !ok {
				continue
			}
			if j.Target.App == "" || j.Target.Tool == "" {
				candidates = append(candidates, row)
			} else if j.workflowCall() {
				out = append(out, row)
			}
		}
		if !data.More {
			complete = true
			break
		}
		if data.Cursor <= 0 || before > 0 && data.Cursor >= before {
			break
		}
		before = data.Cursor
		args["before"] = before
	}
	// Jobs 0.2.0 projects only target.kind in lists. Resolve the soonest
	// calls first using public job details. Never infer a target from its name.
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Next.Before(candidates[j].Next) })
	for offset := 0; offset < len(candidates); offset += 8 {
		if offset >= 64 || ctx.Err() != nil {
			return out, false
		}
		batch := candidates[offset:min(offset+8, len(candidates))]
		details, ok := jobDetails(ctx, client, batch)
		complete = complete && ok
		for _, j := range details {
			if row, valid := j.candidate(pid); valid && j.workflowCall() {
				out = append(out, row)
			}
		}
		if len(out) >= 10 && offset+8 < len(candidates) {
			sort.Slice(out, func(i, j int) bool { return out[i].Next.Before(out[j].Next) })
			if !out[9].Next.After(candidates[offset+8].Next) {
				break
			}
		}
	}
	return out, complete
}

func (j jobSummary) workflowCall() bool {
	return strings.TrimSpace(j.Target.App) == "workflows" && strings.TrimSpace(j.Target.Tool) == "workflows_run"
}

func jobDetails(ctx context.Context, client sdk.PlatformClient, batch []upcomingJob) ([]jobSummary, bool) {
	calls := make([]sdk.AppCall, len(batch))
	for i, j := range batch {
		calls[i] = sdk.AppCall{ID: strconv.FormatInt(j.ID, 10), Tool: "jobs_get", Input: map[string]any{"id": j.ID, "_project_id": j.Project}}
	}
	var results []sdk.AppCallResult
	if len(batch) > 1 {
		results, _ = sdk.CallAppBatchContext(ctx, client, "jobs", calls, sdk.AppBatchOptions{Execution: sdk.ParallelIndependent, Concurrency: 2, ResultMode: "json"})
	}
	var rows []jobSummary
	complete := true
	for i, call := range calls {
		if ctx.Err() != nil {
			return rows, false
		}
		var data struct {
			Job *jobSummary `json:"job"`
		}
		var err error
		if len(results) == len(batch) && results[i].ID == call.ID {
			err = results[i].Decode(&data)
		} else {
			// Single candidate or a platform without batch support.
			err = sdk.CallAppResultContext(ctx, client, "jobs", call.Tool, call.Input, &data)
		}
		if err != nil {
			complete = false
			continue
		}
		if data.Job != nil && data.Job.ID == batch[i].ID {
			rows = append(rows, *data.Job)
		}
	}
	return rows, complete
}

// Bound fan-out and keep schedule failures independent of the live feed.
func widgetUpcoming(parent context.Context, app *sdk.AppCtx, s *widgetScope) map[string]any {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	jobs := []upcomingJob{}
	missing := 0
	queue := make(chan string, len(s.ids))
	for _, pid := range s.ids {
		queue <- pid
	}
	close(queue)
	for range min(4, len(s.ids)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for pid := range queue {
				rows, ok := scheduledJobs(ctx, app, pid)
				mu.Lock()
				if !ok {
					missing++
				}
				jobs = append(jobs, rows...)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	sort.Slice(jobs, func(i, j int) bool {
		a, b := jobs[i], jobs[j]
		if !a.Next.Equal(b.Next) {
			return a.Next.Before(b.Next)
		}
		if a.Project != b.Project {
			return a.Project < b.Project
		}
		return a.ID < b.ID
	})
	return map[string]any{"upcoming": jobs[:min(len(jobs), 10)], "unavailable": missing}
}

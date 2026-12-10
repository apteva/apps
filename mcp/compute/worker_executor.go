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
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const phaseWorkerSent = "http_request_sent"

func (a *App) advanceWorkerInvocation(app *sdk.AppCtx, id int64) error {
	db := app.AppDB()
	job, err := a.invocation(db, id)
	if err != nil || !activeJob(job.status) {
		return err
	}
	if job.phase == phaseWorkerSent {
		return finishInvocation(app, job, statusOutcomeUnknown, "Compute restarted after the worker request may have been sent.", nil)
	}
	if job.status == statusCancelling {
		return finishInvocation(app, job, statusCancelled, "", nil)
	}
	if time.Now().UnixMilli() >= job.queueDeadline {
		return finishInvocation(app, job, statusFailed, "Job expired before Compute could contact the worker.", nil)
	}
	if job.phase != phasePreparing {
		return nil
	}
	if job.missingInput() {
		return finishInvocation(app, job, statusFailed, "The private input is no longer in memory.", nil)
	}
	return a.runWorkerInvocation(app, job)
}

func (a *App) runWorkerInvocation(app *sdk.AppCtx, job invocation) error {
	token, err := resolveWorkerCredential(app, job.project, job.credentialRef)
	if err != nil {
		return finishInvocation(app, job, statusFailed, err.Error(), nil)
	}
	queueCtx, stopQueue := context.WithDeadline(a.lifecycle, time.UnixMilli(job.queueDeadline))
	address, err := workerURL(queueCtx, app, job)
	stopQueue()
	if a.lifecycle.Err() != nil {
		return nil
	}
	if err != nil {
		return finishInvocation(app, job, statusFailed, "Compute could not open the configured Instances tunnel.", nil)
	}
	if time.Now().UnixMilli() >= job.queueDeadline {
		return finishInvocation(app, job, statusFailed, "Job expired before Compute could contact the worker.", nil)
	}
	deadline := time.Now().Add(time.Duration(job.timeout) * time.Second)
	armed, err := armDirectInvocation(app.AppDB(), job.id, deadline.UnixMilli())
	if err != nil || !armed {
		return err
	}
	if err := emitInvocationStarted(app, job); err != nil {
		app.Logger().Warn("Could not publish worker start", "job", job.id, "error", err)
	}

	ctx, cancel := context.WithDeadline(a.lifecycle, deadline)
	defer cancel()
	result := requestWorker(ctx, address, job, token, deadline)
	// Only a connection failure during dial proves the first POST never reached
	// a worker. Refresh an Instances tunnel in that case, using the same ID.
	if result.dialFailed && job.executor == instancesExecutor && ctx.Err() == nil {
		address, err = workerURL(ctx, app, job)
		if err != nil {
			return finishInvocation(app, job, statusFailed, "Compute could not re-establish the Instances tunnel.", nil)
		}
		result = requestWorker(ctx, address, job, token, deadline)
	}
	return finishInvocation(app, job, result.status, result.message, result.output)
}

func armDirectInvocation(db *sql.DB, id, deadline int64) (bool, error) {
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now := timestamp()
	armed, err := changed(tx.Exec(`UPDATE compute_jobs SET phase=?,started_at=?,updated_at=?
		WHERE id=? AND status='running' AND phase='preparing_submission'`, phaseWorkerSent, now, now, id))
	if err != nil || !armed {
		return false, err
	}
	if _, err := tx.Exec(`UPDATE compute_invocations SET upstream_expiry_ms=? WHERE job_id=?`, deadline, id); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func workerURL(ctx context.Context, app *sdk.AppCtx, job invocation) (string, error) {
	if job.executor == httpExecutor {
		return job.origin + job.path, nil
	}
	bound := false
	for _, binding := range app.IntegrationsFor("instances") {
		if binding.InstallID == job.instancesInstallID && binding.InstallID > 0 {
			bound = true
			break
		}
	}
	if !bound {
		return "", errors.New("snapshotted Instances installation is no longer bound")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Select the stored installation explicitly. Never fall back to a newly
	// selected binding, even if the operator has rebound the Instances role.
	ctx = sdk.WithAppInstallation(ctx, job.instancesInstallID)
	var tunnel struct {
		ID         int64  `json:"id"`
		TargetPort int    `json:"target_port"`
		LocalHost  string `json:"local_host"`
		LocalPort  int    `json:"local_port"`
	}
	if err := sdk.CallAppResultContext(ctx, app.PlatformAPI(), "instances", "instance_open_tunnel",
		map[string]any{"id": job.instanceID, "target_port": job.targetPort}, &tunnel); err != nil {
		return "", err
	}
	if tunnel.ID != job.instanceID || tunnel.TargetPort != job.targetPort || tunnel.LocalHost != "127.0.0.1" || tunnel.LocalPort < 1 || tunnel.LocalPort > 65535 {
		return "", errors.New("Instances returned an invalid tunnel destination")
	}
	return "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(tunnel.LocalPort)) + job.path, nil
}

type workerResult struct {
	status, message string
	output          json.RawMessage
	dialFailed      bool
}

func requestWorker(ctx context.Context, address string, job invocation, token string, deadline time.Time) workerResult {
	const resultLimit = 256 << 10
	if ctx.Err() != nil {
		return workerResult{status: statusFailed, message: "The worker deadline elapsed before the HTTP request was sent."}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(job.input))
	if err != nil {
		return workerResult{status: statusFailed, message: "The configured worker address is invalid."}
	}
	// net/http uses GetBody with Idempotency-Key to retry replayable requests.
	// Plain workers may use these headers for correlation without deduplicating.
	request.GetBody = nil
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-Apteva-Invocation-ID", job.invocationID)
	request.Header.Set("Idempotency-Key", job.invocationID)
	request.Header.Set("X-Apteva-Deadline-Ms", strconv.FormatInt(deadline.UnixMilli(), 10))
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	transport := &http.Transport{
		DialContext:       (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		DisableKeepAlives: true, TLSHandshakeTimeout: 10 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return workerResult{status: statusFailed, message: "Compute could not connect to the worker before sending the request.", dialFailed: true}
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return workerResult{status: statusOutcomeUnknown, message: "The worker deadline elapsed before Compute received a result."}
		}
		return workerResult{status: statusOutcomeUnknown, message: "The connection ended before Compute could confirm the worker outcome."}
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusAccepted || response.StatusCode >= 500 {
		return workerResult{status: statusOutcomeUnknown, message: fmt.Sprintf("Worker returned HTTP %d without a terminal result.", response.StatusCode)}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return workerResult{status: statusFailed, message: fmt.Sprintf("Worker returned HTTP %d.", response.StatusCode)}
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, resultLimit+1))
	if err != nil {
		return workerResult{status: statusOutcomeUnknown, message: "Compute could not read the full worker result."}
	}
	if len(body) > resultLimit {
		return workerResult{status: statusFailed, message: "Worker result exceeded 256 KiB. Return an artifact reference for larger results."}
	}
	if !json.Valid(body) {
		return workerResult{status: statusFailed, message: "Worker did not return a valid JSON result."}
	}
	return workerResult{status: statusOK, output: json.RawMessage(body)}
}

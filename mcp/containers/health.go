package main

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	// healthUnreachable means Docker or the host did not answer. The workload
	// keeps its last known status, because nothing is known to have changed.
	healthUnreachable = "unreachable"

	maxInspectBatch = 50
	// slowHealthInterval spaces out checks that need a helper container or an
	// SSH command. Checks over plain HTTP run on every poll.
	slowHealthInterval = 2 * time.Minute
	healthCheckTimeout = 10 * time.Second
	maxHostBackoff     = 5 * time.Minute
)

type retryState struct {
	until time.Time
	fails int
}

// pollTracker holds in-memory poll pacing. Losing it on restart is harmless.
type pollTracker struct {
	mu         sync.Mutex
	hosts      map[string]retryState
	nextHealth map[string]time.Time
	cleanup    map[string]time.Time
	running    map[string]bool
	lastPrune  time.Time
}

func (t *pollTracker) begin(project string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.running[project] {
		return false
	}
	if t.running == nil {
		t.running = map[string]bool{}
	}
	t.running[project] = true
	return true
}

func (t *pollTracker) end(project string) {
	t.mu.Lock()
	delete(t.running, project)
	t.mu.Unlock()
}

func (t *pollTracker) hostReady(key string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !time.Now().Before(t.hosts[key].until)
}

func (t *pollTracker) hostResult(key string, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err == nil {
		delete(t.hosts, key)
		return
	}
	if t.hosts == nil {
		t.hosts = map[string]retryState{}
	}
	s := t.hosts[key]
	s.fails++
	wait := maxHostBackoff
	if s.fails <= 4 {
		wait = min(30*time.Second<<(s.fails-1), maxHostBackoff)
	}
	s.until = time.Now().Add(wait - 5*time.Second)
	t.hosts[key] = s
}

func (t *pollTracker) healthDue(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !time.Now().Before(t.nextHealth[id])
}

func (t *pollTracker) delayHealth(id string, d time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if d <= 0 {
		delete(t.nextHealth, id)
		return
	}
	if t.nextHealth == nil {
		t.nextHealth = map[string]time.Time{}
	}
	t.nextHealth[id] = time.Now().Add(d)
}

// inspectFormat keeps only what a probe needs, one JSON object per line.
const inspectFormat = `{"Id":{{json .Id}},"Name":{{json .Name}},"State":{{json .State}},"NetworkSettings":{"Ports":{{json .NetworkSettings.Ports}},"Networks":{{json .NetworkSettings.Networks}}}}`

type inspectedContainer struct {
	ID    string `json:"Id"`
	Name  string `json:"Name"`
	State struct {
		Status   string `json:"Status"`
		Running  bool   `json:"Running"`
		ExitCode int    `json:"ExitCode"`
		Health   *struct {
			Status string `json:"Status"`
		} `json:"Health"`
	} `json:"State"`
	NetworkSettings struct {
		Ports    json.RawMessage `json:"Ports"`
		Networks map[string]struct {
			IPAddress string `json:"IPAddress"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

func (c inspectedContainer) state() *ContainerState {
	st := &ContainerState{ID: c.ID, Status: c.State.Status, Running: c.State.Running, ExitCode: c.State.ExitCode, portsJSON: c.NetworkSettings.Ports}
	if c.State.Health != nil {
		st.Health = c.State.Health.Status
	}
	for _, n := range c.NetworkSettings.Networks {
		if n.IPAddress != "" {
			st.addresses = append(st.addresses, n.IPAddress)
		}
	}
	return st
}

// inspectResult separates what Docker said about each container: its state,
// or that it does not exist. A name in neither set got no answer.
type inspectResult struct {
	states  map[string]*ContainerState
	missing map[string]bool
}

type batchInspector interface {
	InspectMany(ctx context.Context, names []string) (inspectResult, error)
}

func parseInspectLines(out string, names []string) inspectResult {
	res := inspectResult{states: map[string]*ContainerState{}, missing: map[string]bool{}}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "{") {
			var c inspectedContainer
			if json.Unmarshal([]byte(line), &c) == nil && c.ID != "" {
				res.states[strings.TrimPrefix(c.Name, "/")] = c.state()
			}
			continue
		}
		if !strings.Contains(strings.ToLower(line), "no such") {
			continue
		}
		for _, name := range names {
			if strings.HasSuffix(line, " "+name) {
				res.missing[name] = true
			}
		}
	}
	return res
}

func (d LocalDocker) InspectMany(ctx context.Context, names []string) (inspectResult, error) {
	out, err := dockerCombined(ctx, append([]string{"container", "inspect", "--format", inspectFormat}, names...)...)
	res := parseInspectLines(out, names)
	if err != nil && len(res.states)+len(res.missing) == 0 {
		return res, err
	}
	return res, nil
}

func (d *RemoteDocker) InspectMany(ctx context.Context, names []string) (inspectResult, error) {
	if err := d.ensureDocker(ctx); err != nil {
		return inspectResult{}, err
	}
	cmd := shellJoin(append([]string{"docker", "container", "inspect", "--format", inspectFormat}, names...)...) + " 2>&1 || true"
	out, _, err := d.runRemote(ctx, cmd, 30)
	if err != nil {
		return inspectResult{}, err
	}
	res := parseInspectLines(out, names)
	if len(res.states)+len(res.missing) == 0 {
		return res, fmt.Errorf("docker container inspect: %s", truncateOutput(strings.TrimSpace(out), 500))
	}
	return res, nil
}

func (a *App) pollHealth(ctx context.Context, appCtx *sdk.AppCtx, db *sql.DB) error {
	project := ""
	if appCtx != nil {
		project = appCtx.CurrentProject()
	}
	if !a.polls.begin(project) {
		return nil // the previous poll is still waiting on a slow host
	}
	defer a.polls.end(project)
	rows, err := queryWorkloads(db, "", &project, nil, 0, 0)
	if err != nil {
		return err
	}
	byTarget := map[int64][]*Workload{}
	for _, w := range rows {
		if w.Status == StatusDestroyed || w.Status == StatusDestroying || w.Status == StatusCreating {
			continue
		}
		byTarget[workloadTargetID(w)] = append(byTarget[workloadTargetID(w)], w)
	}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for target, workloads := range byTarget {
		wg.Add(1)
		go func(target int64, workloads []*Workload) {
			defer wg.Done()
			a.pollTarget(ctx, appCtx, db, project, target, workloads, sem)
		}(target, workloads)
	}
	wg.Wait()
	return ctx.Err()
}

// pollTarget checks one host's workloads. States come from as few inspect
// calls as possible; a host that does not answer is retried with a growing
// delay instead of once per workload per poll.
func (a *App) pollTarget(ctx context.Context, appCtx *sdk.AppCtx, db *sql.DB, project string, target int64, workloads []*Workload, sem chan struct{}) {
	each := func(list []*Workload, fn func(*Workload)) {
		var wg sync.WaitGroup
		for _, w := range list {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				wg.Wait()
				return
			}
			wg.Add(1)
			go func(w *Workload) {
				defer wg.Done()
				defer func() { <-sem }()
				fn(w)
			}(w)
		}
		wg.Wait()
	}
	backend, err := a.backendForTarget(appCtx, target)
	batch, ok := backend.(batchInspector)
	if err != nil || !ok {
		each(workloads, func(w *Workload) { _ = a.probeWorkload(ctx, appCtx, db, w.ID) })
		return
	}
	hostKey := project + "/" + strconv.FormatInt(target, 10)
	if !a.polls.hostReady(hostKey) {
		return
	}
	for start := 0; start < len(workloads); start += maxInspectBatch {
		group := workloads[start:min(start+maxInspectBatch, len(workloads))]
		names := make([]string, len(group))
		for i, w := range group {
			names[i] = w.ContainerName
		}
		inspectCtx, cancel := context.WithTimeout(ctx, time.Minute)
		res, err := batch.InspectMany(inspectCtx, names)
		cancel()
		if ctx.Err() != nil {
			return
		}
		a.polls.hostResult(hostKey, err)
		if err != nil {
			for _, w := range workloads[start:] {
				markUnreachable(db, w.ID, err)
			}
			return
		}
		each(group, func(w *Workload) {
			p := probeInput{background: true, seen: w}
			switch {
			case res.states[w.ContainerName] != nil:
				p.state = res.states[w.ContainerName]
			case res.missing[w.ContainerName]:
				p.err = fmt.Errorf("No such container: %s", w.ContainerName)
			default:
				return // no answer for this one; ask again next poll
			}
			lockCtx, unlock, err := a.lockWorkload(ctx, w.ID, false)
			if err != nil {
				return
			}
			defer unlock()
			_ = a.applyProbe(lockCtx, appCtx, db, w.ID, p)
		})
	}
}

// markUnreachable records that the host did not answer without changing the
// workload's status, so one dropped connection cannot block commands.
func markUnreachable(db *sql.DB, id string, cause error) {
	_, _ = db.Exec(`UPDATE containers_workloads SET health_status=?, last_health_at=?, last_error=?, updated_at=? WHERE id=? AND status NOT IN ('destroyed','destroying','creating')`,
		healthUnreachable, nowUTC(), "Could not reach Docker on this host: "+cause.Error(), nowUTC(), id)
}

func (a *App) probeWorkload(ctx context.Context, appCtx *sdk.AppCtx, db *sql.DB, id string) error {
	ctx, unlock, err := a.lockWorkload(ctx, id, false)
	if err != nil {
		return err
	}
	defer unlock()
	return a.probeWorkloadUnlocked(ctx, appCtx, db, id)
}

func (a *App) probeWorkloadUnlocked(ctx context.Context, appCtx *sdk.AppCtx, db *sql.DB, id string) error {
	return a.applyProbe(ctx, appCtx, db, id, probeInput{})
}

// probeInput carries a batch inspect result. Without one, applyProbe inspects
// the container itself.
type probeInput struct {
	state      *ContainerState
	err        error
	background bool
	// seen is the row the batch was built from; if it changed since, the
	// batch result may be older than a start or stop and is dropped.
	seen *Workload
}

func (a *App) applyProbe(ctx context.Context, appCtx *sdk.AppCtx, db *sql.DB, id string, in probeInput) error {
	var pending int
	if err := db.QueryRow(`SELECT COUNT(*) FROM containers_runtime_cleanup WHERE workload_id=?`, id).Scan(&pending); err != nil {
		return err
	}
	if pending > 0 {
		return errConflict
	}
	w, err := requireWorkload(db, id)
	if err != nil {
		return err
	}
	if w.Status == StatusDestroyed || w.Status == StatusDestroying || w.Status == StatusCreating {
		return errConflict
	}
	if in.seen != nil && (in.seen.Status != w.Status || in.seen.UpdatedAt != w.UpdatedAt || in.seen.DesiredStatus != w.DesiredStatus) {
		return nil
	}
	backend, err := a.backendForWorkload(appCtx, w)
	if err != nil {
		markUnreachable(db, id, err)
		return err
	}
	state, err := in.state, in.err
	if state == nil && err == nil {
		state, err = backend.Inspect(ctx, w.ContainerName)
	}
	if err != nil {
		if isDockerMissingResourceError(err, "container") {
			_ = updateWorkload(db, id, map[string]any{"status": StatusError, "health_status": "error", "last_health_at": nowUTC(),
				"last_error": "The container no longer exists on this host. (" + err.Error() + ")", "updated_at": nowUTC()})
		} else {
			markUnreachable(db, id, err)
		}
		return err
	}
	status := StatusStopped
	if state.Running {
		status = StatusRunning
	}
	if state.Running && len(w.Ports) > 0 && len(state.portsJSON) > 0 {
		a.refreshPortsFromInspect(appCtx, db, w, state)
	}
	fields := map[string]any{"status": status, "container_id": state.ID, "last_health_at": nowUTC(), "updated_at": nowUTC()}
	var spec RunSpec
	_ = json.Unmarshal([]byte(w.ConfigJSON), &spec)
	switch {
	case !state.Running:
		a.polls.delayHealth(id, 0)
		fields["health_status"] = "stopped"
		if w.Status == StatusStopped && w.HealthStatus == "stopped" {
			break // keep why it stopped, or why a start failed
		}
		fields["last_error"] = ""
		if w.DesiredStatus == StatusRunning && state.ExitCode != 0 {
			fields["last_error"] = fmt.Sprintf("The container exited with code %d. Check its logs.", state.ExitCode)
		}
	case state.Health != "":
		fields["health_status"], fields["last_error"] = state.Health, ""
	case spec.DisableHealthCheck || (spec.HealthPath == "" && w.HealthURL == ""):
		fields["health_status"], fields["last_error"] = "running", ""
	default:
		known := w.HealthStatus == "healthy" || w.HealthStatus == "unhealthy"
		if in.background && known && w.Status == StatusRunning && w.ContainerID == state.ID && !a.polls.healthDue(id) {
			break
		}
		health, slow, healthErr := a.checkHealth(ctx, backend, w, spec, state)
		if slow && (health == "healthy" || health == w.HealthStatus) {
			a.polls.delayHealth(id, slowHealthInterval)
		} else {
			a.polls.delayHealth(id, 0)
		}
		fields["health_status"], fields["last_error"] = health, ""
		if healthErr != nil {
			fields["last_error"] = "Health check failed: " + healthErr.Error()
		}
	}
	return updateWorkload(db, id, fields)
}

// checkHealth asks the service over HTTP. It connects directly when it can,
// and only starts a helper container when nothing answers that way (for
// example a service listening on its own loopback, or Docker Desktop with an
// unpublished port). slow reports that the expensive path was used.
func (a *App) checkHealth(ctx context.Context, backend DockerBackend, w *Workload, spec RunSpec, state *ContainerState) (health string, slow bool, err error) {
	if workloadTargetID(w) == 0 {
		for _, target := range directHealthURLs(w, spec, state) {
			code, reqErr := directHTTPStatus(ctx, target)
			if reqErr != nil {
				continue
			}
			if code >= 400 {
				return "unhealthy", false, fmt.Errorf("HTTP %d", code)
			}
			return "healthy", false, nil
		}
	}
	prober, ok := backend.(workloadHealthProber)
	if !ok || spec.HealthPath == "" {
		if w.HealthURL == "" {
			return "unknown", false, nil
		}
		return "unhealthy", false, errors.New("the service did not answer")
	}
	hctx, cancel := context.WithTimeout(ctx, healthCheckTimeout)
	defer cancel()
	err = prober.ProbeService(hctx, w, spec)
	if err == nil {
		return "healthy", true, nil
	}
	if hctx.Err() != nil {
		// The request itself is limited to 3 s, so the time went into Docker.
		return "unknown", true, errors.New("Docker took too long to run the check")
	}
	return "unhealthy", true, err
}

func directHealthURLs(w *Workload, spec RunSpec, state *ContainerState) []string {
	var out []string
	_, published := workloadURLs(false, "", w.Ports, spec)
	if published != "" {
		out = append(out, published)
	} else if w.HealthURL != "" && len(w.Ports) == 0 {
		out = append(out, w.HealthURL)
	}
	// Bridge addresses are reachable from a Linux host, not from Docker Desktop.
	if runtime.GOOS == "linux" {
		if inside, err := url.Parse(healthTarget(w, spec)); err == nil && inside.Port() != "" {
			for _, ip := range state.addresses {
				target := *inside
				target.Host = net.JoinHostPort(ip, inside.Port())
				out = append(out, target.String())
			}
		}
	}
	return out
}

// directHealthClient does not follow redirects (a redirect is an answer, and
// its target is chosen by the workload) or verify certificates, matching the
// helper check.
var directHealthClient = &http.Client{
	Transport: &http.Transport{
		Proxy:             nil,
		DialContext:       (&net.Dialer{Timeout: time.Second}).DialContext,
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
		DisableKeepAlives: true,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func directHTTPStatus(ctx context.Context, target string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	resp, err := directHealthClient.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

// recordActionFailure stores why a start, stop or restart failed next to the
// container's real state, instead of guessing that it is broken.
func (a *App) recordActionFailure(appCtx *sdk.AppCtx, db *sql.DB, id string, cause error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = a.probeWorkloadUnlocked(ctx, appCtx, db, id)
	_ = updateWorkload(db, id, map[string]any{"last_error": cause.Error(), "updated_at": nowUTC()})
}

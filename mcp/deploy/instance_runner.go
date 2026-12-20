package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

const instanceRunnerVersion = "0.35.0"

var instanceRunnerHashes = map[string]string{}
var instanceRunnerLocks sync.Map

type runnerInstance struct {
	ID        int64  `json:"id"`
	Platform  string `json:"platform"`
	Status    string `json:"status"`
	Connected *bool  `json:"connected"`
	Provider  string `json:"provider"`
	SSHUser   string `json:"ssh_user"`
}

func instanceApproved(grants, project string, id int64) bool {
	if project == "" || strings.ContainsAny(project, ",:") || id <= 0 {
		return false
	}
	for _, grant := range strings.Split(grants, ",") {
		if strings.TrimSpace(grant) == project+":"+strconv.FormatInt(id, 10) {
			return true
		}
	}
	return false
}

func (a *App) reconnectInstanceRunner(ctx context.Context, cfg *cloudBuildConfig, b *Build) error {
	if cfg.InstanceID == 0 {
		return nil
	}
	d, err := dbGetDeploymentByID(globalCtx.AppDB(), b.DeploymentID)
	if err != nil || d == nil {
		return errors.New("instance runner project unavailable")
	}
	return a.connectInstanceRunner(ctx, cfg, d.ProjectID, b.Framework)
}

func (a *App) connectInstanceRunner(ctx context.Context, cfg *cloudBuildConfig, project, target string) error {
	id := cfg.InstanceID
	if globalCtx == nil || !instanceApproved(configOr(globalCtx, "runner_instance_grants", ""), project, id) {
		return fmt.Errorf("approve %s:%d in Deploy runner_instance_grants before running builds on this host", project, id)
	}
	lock, _ := instanceRunnerLocks.LoadOrStore(id, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	var result struct {
		Instance runnerInstance `json:"instance"`
	}
	if err := globalCtx.PlatformAPI().CallAppResult("instances", "instance_get", map[string]any{"id": id}, &result); err != nil {
		return fmt.Errorf("instance_get: %w", err)
	}
	host := result.Instance
	if host.ID != id || host.Provider == "" || host.Provider == "local" || host.Status != "ready" || (host.Connected != nil && !*host.Connected) || (host.Provider == "external" && host.Connected == nil) {
		return errors.New("expected a ready, connected remote instance")
	}
	if host.SSHUser == "" || host.SSHUser == "root" {
		return errors.New("builds require a dedicated non-root SSH account")
	}
	if isApplePlatform(target) && host.Platform != "macos" {
		return errors.New("Apple builds require a macOS instance")
	}
	key, err := a.sourceCapsuleSigningKey()
	if err != nil {
		return err
	}
	// Domain-separated per-installation host credential. Never persist the port or
	// credential in build records. A new tunnel can have a different local port.
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "deploy-instance-runner/v1:%d", id)
	secret := mac.Sum(nil)
	cfg.instanceToken = hex.EncodeToString(secret)
	port := 32000 + (int(secret[0])*256+int(secret[1]))%9000
	var tunnel struct {
		Host string `json:"local_host"`
		Port int    `json:"local_port"`
	}
	if err = globalCtx.PlatformAPI().CallAppResult("instances", "instance_open_tunnel", map[string]any{"id": id, "target_port": port}, &tunnel); err != nil {
		return fmt.Errorf("open runner tunnel: %w", err)
	}
	if (tunnel.Host != "127.0.0.1" && tunnel.Host != "localhost") || tunnel.Port < 1 || tunnel.Port > 65535 {
		return errors.New("invalid loopback tunnel from Instances")
	}
	cfg.RunnerURL = fmt.Sprintf("http://127.0.0.1:%d", tunnel.Port)
	info, err := probeInstanceRunner(ctx, *cfg)
	if err == nil && info.Version == instanceRunnerVersion {
		return info.check(target)
	}
	if err == nil && info.Active > 0 {
		return errors.New("previous runner version still has active jobs")
	}
	if errors.Is(err, errRunnerIdentity) {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	namespace := sha256.Sum256(secret)
	if err = bootstrapInstanceRunner(host, fmt.Sprintf("%x", namespace[:10]), port, cfg.instanceToken, err == nil); err != nil {
		return err
	}
	wait, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		info, err = probeInstanceRunner(wait, *cfg)
		if err == nil && info.Version == instanceRunnerVersion {
			return info.check(target)
		}
		select {
		case <-wait.Done():
			return fmt.Errorf("runner %s failed to start (last probe: %v)", instanceRunnerVersion, err)
		case <-time.After(400 * time.Millisecond):
		}
	}
}

type runnerHealth struct {
	Protocol string `json:"protocol"`
	Version  string `json:"version"`
	OS       string `json:"os"`
	Xcode    bool   `json:"xcode"`
	Active   int    `json:"active_jobs"`
	Proof    string `json:"proof"`
}

func (h runnerHealth) check(target string) error {
	if isApplePlatform(target) && (h.OS != "darwin" || !h.Xcode) {
		return errors.New("macOS runner requires Xcode for Apple builds")
	}
	return nil
}

var errRunnerIdentity = errors.New("runner identity check failed, refusing to send build credentials")

func runnerProof(hash [32]byte, nonce, version string) string {
	m := hmac.New(sha256.New, hash[:])
	fmt.Fprintf(m, "runner-health:%s:%s", nonce, version)
	return hex.EncodeToString(m.Sum(nil))
}
func probeInstanceRunner(ctx context.Context, cfg cloudBuildConfig) (runnerHealth, error) {
	var info runnerHealth
	nonce, err := randomRunnerJobID()
	if err != nil {
		return info, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", cfg.RunnerURL+"/health?challenge="+nonce, nil)
	if err != nil {
		return info, err
	}
	client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return info, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&info) != nil || info.Protocol != runnerProtocolVersion ||
		!hmac.Equal([]byte(info.Proof), []byte(runnerProof(sha256.Sum256([]byte(cfg.instanceToken)), nonce, info.Version))) {
		return info, errRunnerIdentity
	}
	return info, nil
}

func runnerCommand(id int64, cmd string, timeout int) (string, error) {
	var out struct {
		Output string `json:"output"`
		Exit   int    `json:"exit_code"`
		Error  string `json:"error"`
	}
	if err := globalCtx.PlatformAPI().CallAppResult("instances", "instance_run_command", map[string]any{"id": id, "cmd": cmd, "timeout_s": timeout}, &out); err != nil {
		return "", err
	}
	if out.Exit != 0 || out.Error != "" {
		return "", fmt.Errorf("runner setup exited %d: %.500s", out.Exit, out.Error+" "+out.Output)
	}
	return strings.TrimSpace(out.Output), nil
}

func bootstrapInstanceRunner(host runnerInstance, namespace string, port int, token string, replaceIdle bool) error {
	facts, err := runnerCommand(host.ID, `set -eu; uname -s; uname -m; id -u; printf '%s\n' "$HOME"`, 15)
	if err != nil {
		return err
	}
	lines := strings.Split(facts, "\n")
	if len(lines) != 4 || !path.IsAbs(lines[3]) || strings.ContainsAny(lines[3], "\r\x00") {
		return errors.New("invalid runner host facts")
	}
	uid, err := strconv.Atoi(lines[2])
	if err != nil || uid <= 0 {
		return errors.New("runner cannot run as root")
	}
	osName := strings.ToLower(lines[0])
	if !(osName == "darwin" && host.Platform == "macos" || osName == "linux" && (host.Platform == "linux" || host.Platform == "")) {
		return errors.New("runner OS does not match Instances platform")
	}
	arch := map[string]string{"arm64": "arm64", "aarch64": "arm64", "x86_64": "amd64", "amd64": "amd64"}[lines[1]]
	asset := "deploy-" + osName + "-" + arch
	want := instanceRunnerHashes[asset]
	if b, e := hex.DecodeString(want); e != nil || len(b) != 32 {
		return fmt.Errorf("no release checksum for %s", asset)
	}
	// Use only generated path components in the shell. HOME comes from the
	// login shell, never interpolated into a command by Deploy.
	rel := ".apteva/deploy-runners/" + namespace
	prefix := `set -eu; umask 077; base="$HOME/` + rel + `"; `
	url := "https://github.com/apteva/apps/releases/download/deploy%2Fv" + instanceRunnerVersion + "/" + asset
	if _, err = runnerCommand(host.ID, prefix+`mkdir -p "$base"; chmod 700 "$base"; cd "$base"
want=`+want+`
digest() {
 if command -v shasum >/dev/null 2>&1; then shasum -a 256 "$1" | awk '{print $1}'; else sha256sum "$1" | awk '{print $1}'; fi
}
if [ ! -x ./deploy ] || [ "$(digest ./deploy)" != "$want" ]; then
 tmp=$(mktemp ./deploy.XXXXXX)
 trap 'rm -f "$tmp"' EXIT
 curl --fail --silent --show-error --location --proto '=https' --max-time 75 -o "$tmp" '`+url+`'
 [ "$(digest "$tmp")" = "$want" ] || { echo "runner SHA-256 mismatch"; exit 1; }
 chmod 700 "$tmp"
 mv -f "$tmp" ./deploy
fi`, 90); err != nil {
		return fmt.Errorf("install verified %s: %w", asset, err)
	}
	var out struct {
		Written int `json:"bytes_written"`
	}
	err = globalCtx.PlatformAPI().CallAppResult("instances", "instance_upload_file", map[string]any{"id": host.ID, "path": path.Join(lines[3], rel, "token"), "content_b64": base64.StdEncoding.EncodeToString([]byte(token))}, &out)
	if err != nil || out.Written != len(token) {
		return errors.New("could not provision private runner token")
	}
	_, err = runnerCommand(host.ID, prefix+`cd "$base"; chmod 600 token
if [ -f runner.pid ]; then
 pid=$(cat runner.pid)
 case "$pid" in ''|*[!0-9]*) pid=0;; esac
 if [ "$pid" -gt 1 ] && kill -0 "$pid" 2>/dev/null; then
  case "$(ps -ww -p "$pid" -o args=)" in
   "$base/deploy --capsule-runner "*"$base/token") [ "`+strconv.FormatBool(replaceIdle)+`" = true ] || { echo "existing runner unavailable"; exit 1; }; kill "$pid"; sleep 1;;
  esac
 fi
fi
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
nohup "$base/deploy" --capsule-runner --listen 127.0.0.1:`+strconv.Itoa(port)+` --data-dir "$base/data" --token-file "$base/token" >runner.log 2>&1 </dev/null &
echo $! >runner.pid`, 15)
	return err
}

// Retain the terminal log tail with the build before the host expires the job.
func saveInstanceLog(ctx context.Context, cfg cloudBuildConfig, b *Build) {
	if cfg.InstanceID == 0 || b.LogPath == "" {
		return
	}
	req, err := http.NewRequestWithContext(ctx, "GET", cfg.RunnerURL+"/v1/jobs/"+b.ExternalJobID+"/log", nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+cfg.instanceToken)
	req.Header.Set("Range", fmt.Sprintf("bytes=-%d", maxCodemagicLogBytes))
	client := http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 && res.StatusCode != 206 {
		return
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxCodemagicLogBytes))
	if err == nil && len(body) > 0 {
		_ = appendCloudBuildLog(b.LogPath, "runner output\n"+string(body))
	}
}

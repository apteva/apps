package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

var workerHashes = map[string]string{}
var workerHTTP = &http.Client{Timeout: 90 * time.Second}

func workerAsset(osName, arch, platform string) (string, error) {
	osName = strings.ToLower(osName)
	switch osName {
	case "darwin", "linux":
	default:
		return "", fmt.Errorf("unsupported worker OS %q", osName)
	}
	if platform != "" && platform != osName && !(platform == "macos" && osName == "darwin") {
		return "", fmt.Errorf("Instances platform %q disagrees with worker OS %q", platform, osName)
	}
	switch arch {
	case "x86_64", "amd64":
		arch = "amd64"
	case "arm64", "aarch64":
		arch = "arm64"
	default:
		return "", fmt.Errorf("unsupported worker architecture %q", arch)
	}
	return "simulator-" + osName + "-" + arch, nil
}

func downloadWorker(asset string) ([]byte, error) {
	want := workerHashes[asset]
	if len(want) != 64 {
		return nil, fmt.Errorf("missing SHA-256 pin for %s", asset)
	}
	endpoint := "https://github.com/apteva/apps/releases/download/" + url.PathEscape("simulator/v"+simulatorVersion) + "/" + asset
	resp, err := workerHTTP.Get(endpoint)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", asset, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s v%s: HTTP %d", asset, simulatorVersion, resp.StatusCode)
	}
	const maxWorkerBytes = 48 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxWorkerBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxWorkerBytes || fmt.Sprintf("%x", sha256.Sum256(body)) != want {
		return nil, fmt.Errorf("%s failed SHA-256 verification", asset)
	}
	return body, nil
}

func uploadWorkerFile(ctx *sdk.AppCtx, id int64, filename string, body []byte) error {
	var out struct {
		BytesWritten int `json:"bytes_written"`
	}
	if err := ctx.PlatformAPI().CallAppResult("instances", "instance_upload_file", map[string]any{
		"id": id, "path": filename, "content_b64": base64.StdEncoding.EncodeToString(body),
	}, &out); err != nil {
		return fmt.Errorf("upload %s: %w", path.Base(filename), err)
	}
	if out.BytesWritten != len(body) {
		return fmt.Errorf("upload %s wrote %d of %d bytes", path.Base(filename), out.BytesWritten, len(body))
	}
	return nil
}

// Instances creates files as 0644. Restrict the directory before sending
// any credentials. The worker always runs as the existing SSH account.
func (a *App) bootstrapRemoteWorker(ctx *sdk.AppCtx, host *SimulatorHost, inst *instanceSummary) error {
	id := host.InstanceID
	facts, err := runInstanceCommand(ctx, id, `set -eu; uname -s; uname -m; printf '%s\n' "$HOME"; id -u`, 15)
	if err != nil {
		return fmt.Errorf("probe runner: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(facts), "\n")
	if len(lines) != 4 || !path.IsAbs(lines[2]) || strings.ContainsAny(lines[2], "\r\x00") {
		return errors.New("invalid remote account or HOME")
	}
	if strings.EqualFold(strings.TrimSpace(inst.Provider), "external") && lines[3] == "0" {
		return errors.New("external worker cannot run as root")
	}
	asset, err := workerAsset(lines[0], lines[1], strings.ToLower(strings.TrimSpace(inst.Platform)))
	if err != nil {
		return err
	}
	base := path.Join(lines[2], ".apteva", "simulator-workers", workerNamespace())
	bin := strings.TrimSpace(ctx.Config().Get("remote_worker_binary_path"))
	if bin != "" && (!path.IsAbs(bin) || strings.ContainsAny(bin, "\r\n\x00")) {
		return errors.New("remote_worker_binary_path must be absolute")
	}
	prefix := "set -eu; umask 077; base=" + shellQuote(base) + "; "
	if _, err = runInstanceCommand(ctx, id, prefix+`mkdir -p "$base/bin" "$base/data"; chmod 700 "$base" "$base/bin" "$base/data"`, 15); err != nil {
		return fmt.Errorf("prepare worker directory: %w", err)
	}
	if bin == "" {
		bin = path.Join(base, "bin", "simulator")
		ref := strings.TrimSpace(ctx.Config().Get("remote_worker_module_ref"))
		// Older manifests defaulted to a release tag, including on upgrade.
		if ref == "" || strings.HasPrefix(ref, "simulator/v") {
			err = installReleaseWorker(ctx, id, base, asset)
		} else if validWorkerModuleRef(ref) {
			_, err = runInstanceCommand(ctx, id, prefix+`GOBIN="$base/bin" go install `+shellQuote("github.com/apteva/apps/mcp/simulator@"+ref), 180)
		} else {
			return errors.New("invalid remote_worker_module_ref")
		}
		if err != nil {
			return fmt.Errorf("install worker: %w", err)
		}
	}
	cfg := workerConfig{
		Listen: fmt.Sprintf("127.0.0.1:%d", host.WorkerPort), Token: host.WorkerToken,
		DataDir: path.Join(base, "data"), Version: simulatorVersion, MaxSims: configuredMaxSims(ctx), Idle: configuredIdlePolicy(ctx),
	}
	body, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if err = uploadWorkerFile(ctx, id, path.Join(base, "config.json"), body); err != nil {
		return err
	}
	_, err = runInstanceCommand(ctx, id, prefix+"bin="+shellQuote(bin)+"; "+startWorkerScript, 30)
	return err
}

const hashWorkerScript = `
hash_worker() {
 if command -v sha256sum >/dev/null 2>&1; then
  sha256sum "$1" | awk '{print $1}'
 else
  shasum -a 256 "$1" | awk '{print $1}'
 fi
}
`

func installReleaseWorker(ctx *sdk.AppCtx, id int64, base, asset string) error {
	want := workerHashes[asset]
	if len(want) != 64 {
		return fmt.Errorf("no released binary for %s", asset)
	}
	prefix := "set -eu; umask 077; cd " + shellQuote(path.Join(base, "bin")) + "; want=" + shellQuote(want) + "; " + hashWorkerScript
	cached, err := runInstanceCommand(ctx, id, prefix+`
if [ -x ./simulator ] && [ "$(hash_worker ./simulator)" = "$want" ]; then echo verified; fi`, 15)
	if err != nil {
		return err
	}
	if strings.TrimSpace(cached) == "verified" {
		return nil
	}
	data, err := downloadWorker(asset)
	if err != nil {
		return err
	}
	// Compress for the Instances transfer cap and base64 JSON overhead.
	var buf bytes.Buffer
	writer := gzip.NewWriter(&buf)
	if _, err = writer.Write(data); err != nil {
		return err
	}
	if err = writer.Close(); err != nil {
		return err
	}
	if buf.Len() > 16<<20 {
		return errors.New("compressed worker exceeds Instances file transfer limit")
	}
	if err = uploadWorkerFile(ctx, id, path.Join(base, "bin", "worker.gz"), buf.Bytes()); err != nil {
		return err
	}
	_, err = runInstanceCommand(ctx, id, prefix+`
tmp=$(mktemp ./simulator.XXXXXX)
trap 'rm -f "$tmp" worker.gz' EXIT
gzip -dc worker.gz > "$tmp"
[ "$(hash_worker "$tmp")" = "$want" ] || { echo "remote worker SHA-256 mismatch"; exit 1; }
chmod 700 "$tmp"
mv -f "$tmp" ./simulator`, 45)
	return err
}

// Only replace our own worker. A stale PID may belong to another process.
const startWorkerScript = `
config="$base/config.json"
pidfile="$base/worker.pid"
chmod 600 "$config"
test -x "$bin" || { echo "worker is not executable"; exit 1; }
if [ -f "$pidfile" ]; then
 oldpid=$(cat "$pidfile")
 case "$oldpid" in ''|*[!0-9]*) oldpid=0;; esac
 if [ "$oldpid" -gt 1 ] && kill -0 "$oldpid" 2>/dev/null; then
  case "$(ps -ww -p "$oldpid" -o args=)" in
   *" --worker $config") kill "$oldpid"; sleep 1;;
  esac
 fi
fi
nohup "$bin" --worker "$config" >"$base/worker.log" 2>&1 </dev/null &
echo $! > "$pidfile"
`

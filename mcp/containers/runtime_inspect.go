package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	sdk "github.com/apteva/app-sdk"
	"net"
	neturl "net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

type publishedPortReader interface {
	PublishedPorts(context.Context, string, []PortSpec) ([]PortSpec, error)
}

func parsePublishedPorts(raw string, ports []PortSpec) ([]PortSpec, error) {
	var bindings map[string][]struct {
		HostIP   string
		HostPort string
	}
	if err := json.Unmarshal([]byte(raw), &bindings); err != nil {
		return nil, err
	}
	out := append([]PortSpec(nil), ports...)
	for i, p := range out {
		values := bindings[fmt.Sprintf("%d/%s", p.ContainerPort, p.Protocol)]
		if len(values) == 0 {
			return nil, fmt.Errorf("published port %d missing", p.ContainerPort)
		}
		chosen := values[0]
		for _, v := range values {
			if strings.Trim(v.HostIP, "[]") == strings.Trim(p.BindAddr, "[]") {
				chosen = v
				break
			}
		}
		n, err := strconv.Atoi(chosen.HostPort)
		if err != nil {
			return nil, err
		}
		out[i].HostPort = n
	}
	return out, nil
}
func (d LocalDocker) PublishedPorts(ctx context.Context, name string, ports []PortSpec) ([]PortSpec, error) {
	raw, err := docker(ctx, "inspect", "--format", "{{json .NetworkSettings.Ports}}", name)
	if err != nil {
		return nil, err
	}
	return parsePublishedPorts(raw, ports)
}
func (d *RemoteDocker) PublishedPorts(ctx context.Context, name string, ports []PortSpec) ([]PortSpec, error) {
	raw, err := d.remoteDocker(ctx, 30, "inspect", "--format", "{{json .NetworkSettings.Ports}}", name)
	if err != nil {
		return nil, err
	}
	return parsePublishedPorts(raw, ports)
}
func savePublishedPorts(db *sql.DB, id string, ports []PortSpec) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, p := range ports {
		if _, err := tx.Exec(`UPDATE containers_ports SET host_port=? WHERE workload_id=? AND container_port=? AND protocol=?`, p.HostPort, id, p.ContainerPort, p.Protocol); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// reportedHost is the address a port is reported at. A port bound to one
// specific address (for example a private or WireGuard IP) is reported at that
// address, where it listens; only wildcard binds use the remote machine's
// public address. Loopback ports on a remote machine are not reachable from
// here and get no address. remoteHost is empty for local workloads.
func reportedHost(remote bool, remoteHost string, port PortSpec) string {
	bind := strings.Trim(port.BindAddr, "[]")
	ip := net.ParseIP(bind)
	switch {
	case ip != nil && ip.IsUnspecified():
		if remote {
			return strings.Trim(remoteHost, "[]")
		}
		return "127.0.0.1"
	case remote && ip != nil && ip.IsLoopback():
		return ""
	default:
		return bind
	}
}

// workloadURLs returns public_url and health_url for a workload's ports: the
// first published TCP port, or the published port of health_port when set.
func workloadURLs(remote bool, remoteHost string, ports []PortSpec, spec RunSpec) (publicURL, healthURL string) {
	var first *PortSpec
	for i := range ports {
		if ports[i].Protocol == "tcp" && ports[i].HostPort > 0 {
			first = &ports[i]
			break
		}
	}
	if first == nil {
		return "", ""
	}
	if host := reportedHost(remote, remoteHost, *first); host != "" {
		publicURL = "http://" + net.JoinHostPort(host, strconv.Itoa(first.HostPort))
	}
	if spec.HealthPath == "" || spec.DisableHealthCheck {
		return publicURL, ""
	}
	health := first
	if spec.HealthPort > 0 {
		health = nil
		for i := range ports {
			if ports[i].Protocol == "tcp" && ports[i].ContainerPort == spec.HealthPort && ports[i].HostPort > 0 {
				health = &ports[i]
			}
		}
	}
	if health == nil {
		return publicURL, ""
	}
	if host := reportedHost(remote, remoteHost, *health); host != "" {
		scheme := spec.HealthScheme
		if scheme == "" {
			scheme = "http"
		}
		healthURL = scheme + "://" + net.JoinHostPort(host, strconv.Itoa(health.HostPort)) + spec.HealthPath
	}
	return publicURL, healthURL
}

func publicWorkloadURL(host string, port PortSpec) string {
	url, _ := workloadURLs(host != "", host, []PortSpec{port}, RunSpec{})
	return url
}

func portsChanged(old, current []PortSpec) bool {
	if len(old) != len(current) {
		return true
	}
	for i := range old {
		if old[i].HostPort != current[i].HostPort {
			return true
		}
	}
	return false
}

// refreshWorkloadPorts saves the host ports Docker actually published and the
// URLs that follow from them. Docker picks a new host port for an automatic
// (host_port 0) binding on every start and restart, so the stored values
// must follow it.
func refreshWorkloadPorts(appCtx *sdk.AppCtx, db *sql.DB, id string, targetID int64, spec RunSpec, ports []PortSpec) error {
	if err := savePublishedPorts(db, id, ports); err != nil {
		return err
	}
	host := ""
	if targetID > 0 {
		host = remotePublicHost(appCtx, targetID)
	}
	publicURL, healthURL := workloadURLs(targetID > 0, host, ports, spec)
	return updateWorkload(db, id, map[string]any{"public_url": publicURL, "health_url": healthURL})
}

type workloadHealthProber interface {
	ProbeService(context.Context, *Workload, RunSpec) error
}

func healthTarget(w *Workload, s RunSpec) string {
	port := s.HealthPort
	if port == 0 {
		for _, p := range w.Ports {
			if p.Protocol == "tcp" {
				port = p.ContainerPort
				break
			}
		}
	}
	if port == 0 {
		return ""
	}
	scheme := s.HealthScheme
	if scheme == "" {
		scheme = "http"
	}
	return fmt.Sprintf("%s://127.0.0.1:%d%s", scheme, port, s.HealthPath)
}
func (d LocalDocker) ProbeService(ctx context.Context, w *Workload, s RunSpec) error {
	url := healthTarget(w, s)
	if url == "" {
		return fmt.Errorf("HTTP health check requires a TCP health port")
	}
	_, err := helperContainer(ctx, nil, 1024, "--network", "container:"+w.ContainerName, "alpine:3.20", "wget", "-q", "-T", "3", "-O", "/dev/null", url)
	return err
}
func (d *RemoteDocker) ProbeService(ctx context.Context, w *Workload, s RunSpec) error {
	url := healthTarget(w, s)
	if url == "" {
		return fmt.Errorf("HTTP health check requires a TCP health port")
	}
	name := "containers-health-" + newExecutionID()
	helper := "trap " + shellQuote("docker rm -f "+shellQuote(name)+" >/dev/null 2>&1 || true") + " EXIT; " + shellJoin("docker", "run", "--rm", "--name", name, "--network", "container:"+w.ContainerName, "--memory", "32m", "--cpus", "0.25", "--pids-limit", "16", "alpine:3.20", "wget", "-q", "-T", "3", "-O", "/dev/null", url)
	// The host can reach the container's bridge address itself. Only start a
	// helper when that gets no HTTP answer.
	parsed, err := neturl.Parse(url)
	if err != nil {
		return err
	}
	direct := `if command -v curl >/dev/null 2>&1; then
 for ip in $(` + shellJoin("docker", "container", "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}", w.ContainerName) + ` 2>/dev/null); do
  code=$(curl -gsk -o /dev/null --noproxy '*' --connect-timeout 1 -m 3 -w '%{http_code}' ` + shellQuote(parsed.Scheme+"://") + `"$ip"` + shellQuote(":"+parsed.Port()+s.HealthPath) + ` 2>/dev/null || true)
  case "$code" in [23][0-9][0-9]) exit 0;; [45][0-9][0-9]) echo "HTTP $code"; exit 22;; esac
 done
fi
`
	_, _, err = d.runRemote(ctx, direct+helper, 15)
	return err
}

var remoteCapabilities struct {
	mu    sync.Mutex
	ready map[string]time.Time
}

package main

import (
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"

	"github.com/apteva/apps/mcp/instances/internal/history"
	"github.com/apteva/apps/mcp/instances/internal/monitor"
)

// Home widgets read what the collectors already stored: no SSH, and no
// "watch", so showing a widget never speeds up sampling on every machine.

const (
	widgetWarnPct     = 80.0
	widgetCriticalPct = 95.0
	// Older samples are not shown as current or checked against thresholds.
	widgetStaleSampleMS = 2 * 60 * 1000
)

// Mounts that are not where data lives: device and kernel filesystems,
// read-only snap images, boot partitions, macOS system and simulator volumes.
var widgetSkippedMounts = []string{"/dev", "/proc", "/sys", "/run", "/snap/", "/boot", "/System/", "/Volumes/Recovery", "/private/var/vm"}

// The disk that matters at a glance: the fullest real data volume. On macOS
// "/" is the sealed system snapshot and data lives on /System/Volumes/Data.
func widgetDisk(disks []monitor.DiskMetrics) (monitor.DiskMetrics, bool) {
	var best monitor.DiskMetrics
	found, macData := false, false
	for _, d := range disks {
		macData = macData || d.Mount == "/System/Volumes/Data"
	}
	for _, d := range disks {
		data := d.Mount == "/System/Volumes/Data"
		if macData && d.Mount == "/" {
			continue
		}
		if !data {
			if d.TotalBytes < 1<<30 || strings.Contains(d.Mount, "/Library/Developer/") {
				continue
			}
			skip := false
			for _, prefix := range widgetSkippedMounts {
				if d.Mount == strings.TrimSuffix(prefix, "/") || strings.HasPrefix(d.Mount, strings.TrimSuffix(prefix, "/")+"/") {
					skip = true
					break
				}
			}
			if skip {
				continue
			}
		}
		if !found || d.UsedPct > best.UsedPct {
			best, found = d, true
		}
	}
	return best, found
}

type widgetMetrics struct {
	Timestamp   string  `json:"timestamp,omitempty"`
	CPUPct      float64 `json:"cpu_pct"`
	Cores       int     `json:"cores,omitempty"`
	MemUsed     uint64  `json:"mem_used_bytes"`
	MemTotal    uint64  `json:"mem_total_bytes"`
	MemPct      float64 `json:"mem_pct"`
	DiskUsed    uint64  `json:"disk_used_bytes"`
	DiskTotal   uint64  `json:"disk_total_bytes"`
	DiskPct     float64 `json:"disk_pct"`
	DiskMount   string  `json:"disk_mount,omitempty"`
	Load1       float64 `json:"load_1"`
	UptimeSec   uint64  `json:"uptime_s"`
	RxBPS       float64 `json:"rx_bps"`
	TxBPS       float64 `json:"tx_bps"`
	SampleAgeMS int64   `json:"sample_age_ms,omitempty"`
}

type widgetInstance struct {
	ID          int64          `json:"id"`
	Name        string         `json:"name"`
	Provider    string         `json:"provider"`
	Platform    string         `json:"platform,omitempty"`
	Region      string         `json:"region,omitempty"`
	Size        string         `json:"size,omitempty"`
	Status      string         `json:"status"`
	ConnectMode string         `json:"connect_mode,omitempty"`
	Local       bool           `json:"local"`
	Connected   bool           `json:"connected"`
	LastSeenAt  string         `json:"last_seen_at,omitempty"`
	Error       string         `json:"error,omitempty"`
	Monitoring  string         `json:"monitoring"`
	Metrics     *widgetMetrics `json:"metrics,omitempty"`
	OpenSpike   bool           `json:"open_spike"`
	// Health is ok, warning, critical, offline, error or pending; Reasons say why.
	Health  string   `json:"health"`
	Reasons []string `json:"reasons,omitempty"`
}

var widgetHealthRank = map[string]int{"error": 0, "offline": 1, "critical": 2, "warning": 3, "pending": 4, "ok": 5}

func widgetMetricsFrom(m *monitor.Metrics, now time.Time) *widgetMetrics {
	if m == nil {
		return nil
	}
	out := &widgetMetrics{Timestamp: m.Timestamp, CPUPct: m.CPU.TotalPct, Cores: m.CPU.Cores, MemUsed: m.Mem.UsedBytes, MemTotal: m.Mem.TotalBytes, Load1: m.Load.L1, UptimeSec: m.UptimeSec}
	if m.Mem.TotalBytes > 0 {
		out.MemPct = float64(m.Mem.UsedBytes) / float64(m.Mem.TotalBytes) * 100
	}
	if d, ok := widgetDisk(m.Disk); ok {
		out.DiskPct, out.DiskUsed, out.DiskTotal, out.DiskMount = d.UsedPct, d.UsedBytes, d.TotalBytes, d.Mount
	}
	for _, n := range m.Net {
		out.RxBPS += n.RxBPS
		out.TxBPS += n.TxBPS
	}
	if t, err := time.Parse(time.RFC3339Nano, m.Timestamp); err == nil {
		out.SampleAgeMS = now.Sub(t).Milliseconds()
	}
	return out
}

func widgetHealth(w *widgetInstance) {
	add := func(health, reason string) {
		if widgetHealthRank[health] < widgetHealthRank[w.Health] {
			w.Health = health
		}
		w.Reasons = append(w.Reasons, reason)
	}
	w.Health = "ok"
	switch w.Status {
	case "error":
		add("error", "Error")
		return
	case "ready":
	default:
		add("pending", statusLabel(w.Status))
		return
	}
	if !w.Local && !w.Connected {
		add("offline", "Offline")
		return
	}
	stale := w.Metrics != nil && w.Metrics.SampleAgeMS > widgetStaleSampleMS
	switch {
	case w.Monitoring == "error":
		add("warning", "Monitoring error")
	case w.Monitoring == "stale" || stale:
		add("warning", "Metrics stale")
	}
	if w.Metrics != nil && !stale {
		for _, v := range []struct {
			label string
			pct   float64
		}{{"CPU", w.Metrics.CPUPct}, {"Memory", w.Metrics.MemPct}, {"Disk", w.Metrics.DiskPct}} {
			switch {
			case v.pct >= widgetCriticalPct:
				add("critical", v.label+" "+strconv.Itoa(int(math.Round(v.pct)))+"%")
			case v.pct >= widgetWarnPct:
				add("warning", v.label+" "+strconv.Itoa(int(math.Round(v.pct)))+"%")
			}
		}
	}
	if w.OpenSpike {
		add("warning", "CPU spike")
	}
}

func statusLabel(status string) string {
	switch status {
	case "":
		return "Pending"
	case "provisioning":
		return "Provisioning"
	case "upgrading":
		return "Upgrading"
	case "pending":
		return "Pending"
	case "starting", "creating":
		return "Starting"
	}
	return status
}

func instancesSummary(ctx *sdk.AppCtx, now time.Time) (map[string]any, error) {
	rows, err := dbListInstances(ctx.AppDB(), "", "")
	if err != nil {
		return nil, err
	}
	m, monitorErr := monitoringFor(ctx)
	open := map[int64]bool{}
	if monitorErr == nil {
		recent, err := m.store.RecentIncidents(now.Add(-time.Hour).UnixMilli(), 200)
		if err == nil {
			for _, ev := range recent {
				// Whole-machine CPU only: single-core bursts are too frequent
				// on desktops to flag a machine.
				if ev.End == 0 && strings.HasPrefix(ev.Reason, "CPU") {
					open[ev.Host] = true
				}
			}
		}
	}
	out := []widgetInstance{}
	counts := map[string]int{"total": 0, "online": 0, "offline": 0, "problems": 0, "removing": 0}
	for _, inst := range rows {
		switch inst.Status {
		case "destroyed":
			continue
		case "destroying", "rolling_back":
			// On their way out: counted, not listed.
			counts["removing"]++
			continue
		}
		w := widgetInstance{ID: inst.ID, Name: inst.Name, Provider: inst.Provider, Platform: inst.Platform, Region: inst.Region, Size: inst.Size, Status: inst.Status, ConnectMode: inst.ConnectMode, Local: inst.IsLocal(), Connected: inst.Connected || inst.IsLocal(), LastSeenAt: inst.LastSeenAt, Error: truncate(firstNonEmpty(inst.PrimaryError, inst.ErrorMessage), 200), Monitoring: "unavailable", OpenSpike: open[inst.ID]}
		if monitorErr == nil {
			if status, err := m.store.Status(inst.ID); err == nil {
				w.Monitoring = status.State
			}
			if latest, err := m.store.Latest(inst.ID); err == nil {
				w.Metrics = widgetMetricsFrom(latest, now)
			}
		}
		widgetHealth(&w)
		counts["total"]++
		switch w.Health {
		case "offline":
			counts["offline"]++
		case "pending":
		default:
			counts["online"]++
		}
		if w.Health != "ok" && w.Health != "pending" {
			counts["problems"]++
		}
		out = append(out, w)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := widgetHealthRank[out[i].Health], widgetHealthRank[out[j].Health]; a != b {
			return a < b
		}
		return out[i].Name < out[j].Name
	})
	return map[string]any{"instances": out, "counts": counts, "generated_at": now.UTC().Format(time.RFC3339), "warn_pct": widgetWarnPct, "critical_pct": widgetCriticalPct}, nil
}

type widgetIncident struct {
	history.HostIncident
	InstanceName string  `json:"instance_name"`
	Open         bool    `json:"open"`
	DurationMS   int64   `json:"duration_ms"`
	TopProcess   string  `json:"top_process,omitempty"`
	TopCPU       float64 `json:"top_process_cpu,omitempty"`
}

func instancesIncidents(ctx *sdk.AppCtx, now time.Time, hours, limit int) (map[string]any, error) {
	m, err := monitoringFor(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := dbListInstances(ctx.AppDB(), "", "")
	if err != nil {
		return nil, err
	}
	names := map[int64]string{}
	for _, inst := range rows {
		if inst.Status != "destroyed" {
			names[inst.ID] = inst.Name
		}
	}
	since := now.Add(-time.Duration(hours) * time.Hour).UnixMilli()
	recent, err := m.store.RecentIncidents(since, limit)
	if err != nil {
		return nil, err
	}
	// The whole window's count, not just the rows returned (machines removed
	// since are included).
	total, err := m.store.RecentIncidentCount(since)
	if err != nil {
		return nil, err
	}
	out := []widgetIncident{}
	open := 0
	for _, ev := range recent {
		name, ok := names[ev.Host]
		if !ok {
			continue
		}
		w := widgetIncident{HostIncident: ev, InstanceName: name, Open: ev.End == 0}
		end := ev.End
		if end == 0 {
			end = ev.Updated
		}
		if end > ev.Start {
			w.DurationMS = end - ev.Start
		}
		for _, p := range ev.Processes {
			if p.CPU > w.TopCPU {
				w.TopProcess, w.TopCPU = p.Name, p.CPU
			}
		}
		w.Processes = nil
		if w.Open {
			open++
		}
		out = append(out, w)
	}
	return map[string]any{"incidents": out, "count": len(out), "total": total, "open": open, "hours": hours, "generated_at": now.UTC().Format(time.RFC3339)}, nil
}

func (a *App) handleWidgetSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	ctx := appCtxForRequest(r)
	if ctx == nil {
		httpErr(w, http.StatusServiceUnavailable, "app unavailable")
		return
	}
	out, err := instancesSummary(ctx, time.Now())
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpJSON(w, out)
}

func (a *App) handleWidgetIncidents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	ctx := appCtxForRequest(r)
	if ctx == nil {
		httpErr(w, http.StatusServiceUnavailable, "app unavailable")
		return
	}
	hours, limit := 24, 50
	for key, target := range map[string]*int{"hours": &hours, "limit": &limit} {
		if raw := r.URL.Query().Get(key); raw != "" {
			v, err := strconv.Atoi(raw)
			if err != nil {
				httpErr(w, http.StatusBadRequest, "invalid "+key)
				return
			}
			*target = v
		}
	}
	if hours < 1 || hours > 24*30 || limit < 1 || limit > 200 {
		httpErr(w, http.StatusBadRequest, "hours must be 1–720 and limit 1–200")
		return
	}
	out, err := instancesIncidents(ctx, time.Now(), hours, limit)
	if err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpJSON(w, out)
}

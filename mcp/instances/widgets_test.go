package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apteva/apps/mcp/instances/internal/monitor"
)

func widgetTestMachines(t *testing.T) (*monitoringManager, map[string]int64) {
	t.Helper()
	t.Setenv("APTEVA_DATA_DIR", t.TempDir())
	ctx := newInstancesTestCtx(t, "apteva.yaml")
	old := globalCtx
	globalCtx = ctx
	t.Cleanup(func() { globalCtx = old; stopMonitoring(ctx) })
	if err := ensureLocalInstance(ctx.AppDB()); err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{"local": 0}
	for _, c := range []struct{ name, status, host string }{{"pi", "ready", "10.0.0.2"}, {"web", "ready", "10.0.0.3"}, {"broken", "error", "10.0.0.4"}, {"gone", "destroyed", "10.0.0.5"}, {"new", "provisioning", "10.0.0.6"}, {"leaving", "destroying", "10.0.0.7"}} {
		inst, err := dbCreateInstance(ctx.AppDB(), CreateInstanceInput{Name: c.name, Provider: "external", ProviderID: c.host + ":22", Status: c.status, SSHHost: c.host, SSHPort: 22, SSHUser: "root"})
		if err != nil {
			t.Fatal(err)
		}
		ids[c.name] = inst.ID
	}
	if _, err := ctx.AppDB().Exec(`UPDATE instances SET connected=1, presence_known=1 WHERE id=?`, ids["web"]); err != nil {
		t.Fatal(err)
	}
	m, err := monitoringFor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	stamp := now.UTC().Format(time.RFC3339Nano)
	local := &Metrics{Timestamp: stamp, CPU: CPUMetrics{TotalPct: 42, Cores: 4}, Mem: MemMetrics{UsedBytes: 4 << 30, TotalBytes: 8 << 30},
		Disk: []monitor.DiskMetrics{{Mount: "/", UsedPct: 50, UsedBytes: 50 << 30, TotalBytes: 100 << 30}, {Mount: "/data", UsedPct: 97, UsedBytes: 97 << 30, TotalBytes: 100 << 30}, {Mount: "/snap/core20/1", UsedPct: 100, UsedBytes: 2 << 30, TotalBytes: 2 << 30}},
		Net:  []monitor.NetMetrics{{Iface: "eth0", RxBPS: 100, TxBPS: 50}, {Iface: "eth1", RxBPS: 10, TxBPS: 5}}, Load: monitor.LoadMetrics{L1: 1.5}, UptimeSec: 3600}
	spike := monitor.Incident{ID: "spike-1", Start: now.Add(-2 * time.Minute).UnixMilli(), Updated: now.UnixMilli(), Peak: 99, PeakAt: now.Add(-time.Minute).UnixMilli(), Reason: "CPU ≥90%",
		Recordings: []monitor.Reading{{Time: now.UnixMilli(), CPU: 99}}, Processes: []monitor.Process{{PID: 1, Name: "small", CPU: 3}, {PID: 2, Name: "ffmpeg", CPU: 80}}}
	if err := m.store.Ingest(0, monitor.Batch{Version: monitor.CollectorVersion, Latest: local, Incidents: []monitor.Incident{spike}}); err != nil {
		t.Fatal(err)
	}
	web := &Metrics{Timestamp: stamp, CPU: CPUMetrics{TotalPct: 85}, Mem: MemMetrics{UsedBytes: 1, TotalBytes: 10}}
	old2 := monitor.Incident{ID: "old", Start: now.Add(-50 * time.Hour).UnixMilli(), End: now.Add(-49 * time.Hour).UnixMilli(), Updated: now.Add(-49 * time.Hour).UnixMilli(), Peak: 95, Reason: "CPU ≥90%"}
	core := monitor.Incident{ID: "core-1", Start: now.Add(-time.Minute).UnixMilli(), Updated: now.UnixMilli(), Peak: 40, CorePeak: 100, Reason: "Core ≥95% for 1s"}
	if err := m.store.Ingest(ids["web"], monitor.Batch{Version: monitor.CollectorVersion, Latest: web, Incidents: []monitor.Incident{old2, core}}); err != nil {
		t.Fatal(err)
	}
	return m, ids
}

func TestWidgetSummaryRanksProblemsFirst(t *testing.T) {
	_, ids := widgetTestMachines(t)
	w := httptest.NewRecorder()
	(&App{}).handleWidgetSummary(w, httptest.NewRequest(http.MethodGet, "/api/instances-summary", nil))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var got struct {
		Instances []widgetInstance `json:"instances"`
		Counts    map[string]int   `json:"counts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	order := []string{}
	byID := map[int64]widgetInstance{}
	for _, inst := range got.Instances {
		order = append(order, inst.Name+":"+inst.Health)
		byID[inst.ID] = inst
	}
	if want := []string{"broken:error", "pi:offline", "localhost:critical", "web:warning", "new:pending"}; strings.Join(order, " ") != strings.Join(want, " ") {
		t.Fatalf("order %v, want %v", order, want)
	}
	local := byID[0]
	if local.Health != "critical" || local.Metrics == nil || local.Metrics.DiskMount != "/data" || local.Metrics.DiskPct != 97 || local.Metrics.MemPct != 50 || local.Metrics.RxBPS != 110 || local.Metrics.TxBPS != 55 || !local.OpenSpike || !local.Connected {
		t.Fatalf("local %+v %+v", local, local.Metrics)
	}
	if web := byID[ids["web"]]; web.Health != "warning" || len(web.Reasons) != 1 || web.Reasons[0] != "CPU 85%" || web.OpenSpike {
		t.Fatalf("web %+v", web)
	}
	if got.Counts["total"] != 5 || got.Counts["offline"] != 1 || got.Counts["problems"] != 4 || got.Counts["online"] != 3 || got.Counts["removing"] != 1 {
		t.Fatalf("counts %v", got.Counts)
	}
}

func TestWidgetIncidentsAcrossMachines(t *testing.T) {
	widgetTestMachines(t)
	w := httptest.NewRecorder()
	(&App{}).handleWidgetIncidents(w, httptest.NewRequest(http.MethodGet, "/api/instances-incidents?hours=24", nil))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	body := w.Body.String()
	var got struct {
		Incidents []map[string]any `json:"incidents"`
		Open      int              `json:"open"`
		Total     int              `json:"total"`
	}
	json.Unmarshal(w.Body.Bytes(), &got)
	if len(got.Incidents) != 2 || got.Open != 2 || got.Total != 2 {
		t.Fatalf("24 h window: %s", body)
	}
	ev := got.Incidents[1]
	if ev["instance_name"] != "localhost" || ev["instance_id"] != float64(0) || ev["top_process"] != "ffmpeg" || ev["open"] != true || ev["recordings"] != nil || ev["processes"] != nil || ev["duration_ms"].(float64) < 100000 {
		t.Fatalf("incident %v", ev)
	}

	w = httptest.NewRecorder()
	(&App{}).handleWidgetIncidents(w, httptest.NewRequest(http.MethodGet, "/api/instances-incidents?hours=72", nil))
	json.Unmarshal(w.Body.Bytes(), &got)
	if len(got.Incidents) != 3 || got.Incidents[2]["instance_name"] != "web" || got.Incidents[2]["open"] != false {
		t.Fatalf("72 h window: %s", w.Body.String())
	}

	w = httptest.NewRecorder()
	(&App{}).handleWidgetIncidents(w, httptest.NewRequest(http.MethodGet, "/api/instances-incidents?hours=72&limit=1", nil))
	json.Unmarshal(w.Body.Bytes(), &got)
	if len(got.Incidents) != 1 || got.Total != 3 {
		t.Fatalf("limited: %s", w.Body.String())
	}

	for _, q := range []string{"hours=0", "hours=x", "limit=500"} {
		w = httptest.NewRecorder()
		(&App{}).handleWidgetIncidents(w, httptest.NewRequest(http.MethodGet, "/api/instances-incidents?"+q, nil))
		if w.Code != 400 {
			t.Fatalf("%s: %d", q, w.Code)
		}
	}
}

// Mount lists as reported by a Mac, an Ubuntu VM with snaps and a Pi.
func TestWidgetDiskPicksTheDataVolume(t *testing.T) {
	gib := uint64(1 << 30)
	cases := []struct {
		name  string
		disks []monitor.DiskMetrics
		want  string
	}{
		{"mac", []monitor.DiskMetrics{{Mount: "/", UsedPct: 99.95, TotalBytes: 460 * gib}, {Mount: "/dev", UsedPct: 100, TotalBytes: 1 << 20}, {Mount: "/System/Volumes/VM", UsedPct: 100, TotalBytes: 460 * gib}, {Mount: "/System/Volumes/Data", UsedPct: 99, TotalBytes: 460 * gib}, {Mount: "/Volumes/Recovery", UsedPct: 100, TotalBytes: 460 * gib}, {Mount: "/Library/Developer/CoreSimulator/Volumes/iOS_23F77", UsedPct: 97, TotalBytes: 16 * gib}, {Mount: "/Users/me/Library/Developer/CoreDevice/DeviceFS", UsedPct: 0, TotalBytes: 1024 * gib}}, "/System/Volumes/Data"},
		{"ubuntu with snaps", []monitor.DiskMetrics{{Mount: "/", UsedPct: 91, TotalBytes: 9 * gib}, {Mount: "/boot/efi", UsedPct: 6, TotalBytes: gib / 2}, {Mount: "/snap/core20/2866", UsedPct: 100, TotalBytes: 2 * gib}}, "/"},
		{"data disk fuller than root", []monitor.DiskMetrics{{Mount: "/", UsedPct: 40, TotalBytes: 40 * gib}, {Mount: "/data", UsedPct: 85, TotalBytes: 500 * gib}, {Mount: "/devices", UsedPct: 90, TotalBytes: 10 * gib}}, "/devices"},
		{"pi", []monitor.DiskMetrics{{Mount: "/", UsedPct: 50, TotalBytes: 6 * gib}, {Mount: "/boot/firmware", UsedPct: 15, TotalBytes: gib / 2}}, "/"},
	}
	for _, c := range cases {
		got, ok := widgetDisk(c.disks)
		if !ok || got.Mount != c.want {
			t.Fatalf("%s: got %q (%v), want %q", c.name, got.Mount, ok, c.want)
		}
	}
	if _, ok := widgetDisk([]monitor.DiskMetrics{{Mount: "/dev", TotalBytes: 1 << 20}}); ok {
		t.Fatal("no data volume should mean no disk")
	}
}

func TestWidgetHealthIgnoresOldSamples(t *testing.T) {
	w := widgetInstance{Status: "ready", Local: true, Connected: true, Monitoring: "running", Metrics: &widgetMetrics{CPUPct: 99, DiskPct: 99, SampleAgeMS: 10 * 60 * 1000}}
	widgetHealth(&w)
	if w.Health != "warning" || len(w.Reasons) != 1 || w.Reasons[0] != "Metrics stale" {
		t.Fatalf("%s %v", w.Health, w.Reasons)
	}
}

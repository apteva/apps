package main

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

type simPlatform struct {
	tk.BasePlatformClient
	bound   bool
	old     bool // Simulator before 0.2.0: ignores the device, reports none
	runs    []map[string]any
	streams []map[string]any
}

func (p *simPlatform) WhoAmI() (*sdk.InstallIdentity, error) {
	b := map[string]any{}
	if p.bound {
		b["simulator"] = int64(99)
	}
	return &sdk.InstallIdentity{Bindings: b}, nil
}

func (p *simPlatform) CallAppResult(app, tool string, in map[string]any, out any) error {
	if app != "simulator" {
		return errors.New("unexpected app " + app)
	}
	var res map[string]any
	switch tool {
	case "sims_run":
		p.runs = append(p.runs, in)
		res = map[string]any{"sim_id": "sim-1", "stream_url": "wss://x/stream/sim-1?t=old", "status": "running"}
		if !p.old {
			dt, _ := in["device_type"].(string)
			if dt == "" {
				dt = "iPhone-17-Pro"
			}
			res["device_type"], res["family"] = dt, "iphone"
			if strings.Contains(dt, "Watch") {
				res["family"] = "watch"
			}
		}
	case "sims_shutdown":
		res = map[string]any{}
	case "sims_stream_url":
		p.streams = append(p.streams, in)
		res = map[string]any{"stream_url": "wss://x/stream/sim-1?t=new"}
	case "sims_devices":
		if p.old {
			return errors.New("tool not found")
		}
		res = map[string]any{"platforms": []any{map[string]any{"platform": in["platform"], "host_id": 8, "devices": []any{}}}}
	default:
		return errors.New("unexpected tool " + tool)
	}
	raw, _ := json.Marshal(res)
	return json.Unmarshal(raw, out)
}

func mobileApp(t *testing.T, p *simPlatform, manifest string) (*App, *sdk.AppCtx, *Repo) {
	t.Helper()
	a, old, repo := reliabilityApp(t)
	m := a.Manifest()
	ctx := sdk.NewAppCtxForTest(&m, old.AppDB(), nil, p, nil)
	if _, err := a.storeFor(repo).Write(repo.Slug, "Package.swift", []byte(manifest)); err != nil {
		t.Fatal(err)
	}
	a.dev = newDevSupervisor(a.dataDir, a.store, a, 6100, 6110)
	prev := globalCtx
	globalCtx = ctx
	t.Cleanup(func() { globalCtx = prev })
	return a, ctx, repo
}

const iosPackage = `let package = Package(platforms: [.iOS(.v18), .watchOS(.v11)])`

func TestRunUsesSavedDeviceUnlessCallerNamesOne(t *testing.T) {
	p := &simPlatform{bound: true}
	a, ctx, repo := mobileApp(t, p, iosPackage)
	start := func(args map[string]any) *DevRun {
		t.Helper()
		args["slug"], args["_project_id"] = repo.Slug, repo.ProjectID
		res, err := a.toolDevStart(ctx, args)
		if err != nil {
			t.Fatal(err)
		}
		return res.(map[string]any)["dev_run"].(*DevRun)
	}

	dr := start(map[string]any{})
	if _, sent := p.runs[0]["device_type"]; sent || dr.DeviceName != "iPhone 17 Pro" || dr.DeviceFamily != "iphone" {
		t.Fatalf("default run: sent=%v run=%+v", p.runs[0]["device_type"], dr)
	}

	if err := dbSetSimDevice(ctx.AppDB(), repo.ID, SimDevice{Platform: "ios", DeviceType: "iPhone-16e", Image: "iOS-27-3", Name: "iPhone 16e, iOS 27.3"}); err != nil {
		t.Fatal(err)
	}
	dr = start(map[string]any{})
	if p.runs[1]["device_type"] != "iPhone-16e" || p.runs[1]["image"] != "iOS-27-3" || dr.DeviceName != "iPhone 16e, iOS 27.3" {
		t.Fatalf("saved device: %v %+v", p.runs[1], dr)
	}

	dr = start(map[string]any{"device_type": "Apple-Watch-Series-11-46mm"})
	if p.runs[2]["device_type"] != "Apple-Watch-Series-11-46mm" || p.runs[2]["image"] != "" || dr.DeviceFamily != "watch" {
		t.Fatalf("explicit device: %v %+v", p.runs[2], dr)
	}
	if saved, _ := dbGetSimDevice(ctx.AppDB(), repo.ID, "ios"); saved == nil || saved.DeviceType != "iPhone-16e" {
		t.Fatalf("a one-off device replaced the saved one: %+v", saved)
	}
	if other, _ := dbGetSimDevice(ctx.AppDB(), repo.ID, "android"); other != nil {
		t.Fatalf("an iOS device applied to Android: %+v", other)
	}
}

func TestOldSimulatorReportsIgnoredDevice(t *testing.T) {
	p := &simPlatform{bound: true, old: true}
	a, ctx, repo := mobileApp(t, p, iosPackage)
	dr, err := a.dev.startDevRun(ctx, startDevInput{ProjectID: repo.ProjectID, Repo: repo, DeviceType: "iPad-mini"})
	if err != nil {
		t.Fatal(err)
	}
	if dr.Status != "live" || dr.DeviceName != "" || !strings.Contains(dr.Error, "Update Simulator") {
		t.Fatalf("run = %+v", dr)
	}
}

func TestWatchOnlyPackageNeedsADevice(t *testing.T) {
	p := &simPlatform{bound: true}
	a, ctx, repo := mobileApp(t, p, `let package = Package(platforms: [.watchOS(.v11)])`)
	in := startDevInput{ProjectID: repo.ProjectID, Repo: repo}
	if _, err := a.dev.startDevRun(ctx, in); err == nil || !strings.Contains(err.Error(), "choose a Watch") || len(p.runs) != 0 {
		t.Fatalf("err=%v runs=%d", err, len(p.runs))
	}
	in.DeviceType = "Apple-Watch-Series-11-46mm"
	if _, err := a.dev.startDevRun(ctx, in); err != nil {
		t.Fatal(err)
	}
}

func TestDeviceOnlyForMobileRepos(t *testing.T) {
	a, ctx, repo := reliabilityApp(t)
	if _, err := a.storeFor(repo).Write(repo.Slug, "index.html", []byte("<p>hi</p>")); err != nil {
		t.Fatal(err)
	}
	a.dev = newDevSupervisor(a.dataDir, a.store, a, 6100, 6110)
	if _, err := a.dev.startDevRun(ctx, startDevInput{ProjectID: repo.ProjectID, Repo: repo, DeviceType: "iPhone-16e"}); err == nil || !strings.Contains(err.Error(), "only to iOS and Android") {
		t.Fatalf("err = %v", err)
	}
}

func TestDeviceHTTP(t *testing.T) {
	p := &simPlatform{bound: true}
	a, ctx, repo := mobileApp(t, p, iosPackage)
	call := func(method, action, body string) (int, map[string]any) {
		t.Helper()
		w := httptest.NewRecorder()
		a.httpRepoDev(w, httptest.NewRequest(method, "/?project_id="+repo.ProjectID, strings.NewReader(body)), repo.Slug, action)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if code, out := call("GET", "device", ""); code != 200 || out["platform"] != "ios" || out["selected"] != nil {
		t.Fatalf("initial: %d %v", code, out)
	}
	if code, out := call("PUT", "device", `{"platform":"android","device_type":"iPhone-16e","name":"iPhone 16e"}`); code != 200 || out["selected"].(map[string]any)["platform"] != "ios" {
		t.Fatalf("save: %d %v", code, out)
	}
	if code, out := call("PUT", "device", `{"device_type":""}`); code != 200 || out["selected"] != nil {
		t.Fatalf("clear: %d %v", code, out)
	}
	if code, out := call("GET", "devices", ""); code != 200 || len(out["platforms"].([]any)) != 1 {
		t.Fatalf("devices: %d %v", code, out)
	}
	if code, _ := call("POST", "stream", ""); code != 409 {
		t.Fatalf("stream without a run: %d", code)
	}
	if _, err := a.dev.startDevRun(ctx, startDevInput{ProjectID: repo.ProjectID, Repo: repo}); err != nil {
		t.Fatal(err)
	}
	if code, out := call("POST", "stream", ""); code != 200 || !strings.HasSuffix(out["stream_url"].(string), "t=new") || p.streams[0]["sim_id"] != "sim-1" {
		t.Fatalf("stream: %d %v", code, out)
	}
	p.old = true
	if code, _ := call("GET", "devices", ""); code != 502 {
		t.Fatalf("old Simulator devices: %d", code)
	}
}

func TestSwiftPackageDetection(t *testing.T) {
	for platform, want := range map[string]string{".iOS(.v18)": "ios", ".watchOS(.v11)": "ios", ".tvOS(.v18)": "ios", ".visionOS(.v2)": "ios", ".macOS(.v15)": ""} {
		store := newMemFileStore()
		_ = store.CreateRepo("r")
		_, _ = store.Write("r", "Package.swift", []byte("platforms: ["+platform+"]"))
		if got := detectDevFramework(store, "r"); got != want {
			t.Errorf("%s: detected %q, want %q", platform, got, want)
		}
	}
}

func TestSimDeviceName(t *testing.T) {
	for in, want := range map[string]string{"iPhone-17-Pro": "iPhone 17 Pro", iosDeviceTypePrefix + "iPad-mini": "iPad mini", "pixel_8": "Pixel 8", "": ""} {
		if got := simDeviceName(in); got != want {
			t.Errorf("simDeviceName(%q) = %q, want %q", in, got, want)
		}
	}
}

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func storeFixture(t *testing.T) *nativeBackend {
	t.Helper()
	return &nativeBackend{db: openTestDB(t), root: t.TempDir(), artifactDiskFree: func(string) (int64, error) { return 20 << 30, nil }}
}

func testPackage(id string, size int64) nativeArtifact {
	return nativeArtifact{ID: id, AppName: "fixture-app", AppVersion: "1.0.0", Platform: "linux-amd64", Executable: "app", Files: []nativeArtifactFile{{Path: "app", SHA256: nativeHash(string(testELF())), Size: size}}}
}

func registerPackageHTTP(b *nativeBackend, a nativeArtifact) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	b.serveHTTP(w, httptest.NewRequest("POST", nativePrefix+"/artifacts", strings.NewReader(nativeJSON(a))))
	return w
}

func checkRejection(t *testing.T, b *nativeBackend, a nativeArtifact, status int, code string) artifactProblem {
	t.Helper()
	w := registerPackageHTTP(b, a)
	var p artifactProblem
	if w.Code != status || w.Header().Get("Content-Type") != "application/json" || json.Unmarshal(w.Body.Bytes(), &p) != nil || p.Code != code || p.Message == "" {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(b.artifactDir(a.ID)); !os.IsNotExist(err) {
		t.Fatal("unexpected staging directory", err)
	}
	var count int
	if err := b.db.QueryRow("SELECT count(*) FROM native_artifacts WHERE id=?", a.ID).Scan(&count); err != nil || count != 0 {
		t.Fatal("unexpected registration", err, count)
	}
	return p
}

func TestArtifactStoreOldBudgetAndNewDefault(t *testing.T) {
	b := storeFixture(t)
	for i := 0; i < 11; i++ {
		if err := b.registerArtifact(testPackage(fmt.Sprintf("retained-%d", i), 48000000)); err != nil {
			t.Fatal(err)
		}
	}
	a := testPackage("next", 50000000)
	b.artifactLimits = nativeArtifactLimits{512 << 20, 256 << 20}
	p := checkRejection(t, b, a, 507, "artifact_store_full")
	if p.Used != 528000000 || p.Required != 50000000 || p.Limit != 512<<20 || p.Available != 8870912 {
		t.Fatal(p)
	}
	// Reopen the same directory and database, without adding columns or changing any records.
	next := &nativeBackend{db: b.db, root: b.root, artifactDiskFree: b.artifactDiskFree}
	if w := registerPackageHTTP(next, a); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	w := httptest.NewRecorder()
	next.serveHTTP(w, httptest.NewRequest("GET", nativePrefix+"/describe", nil))
	var resp struct {
		Store nativeArtifactStore `json:"artifact_store"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	s := resp.Store
	if s.Used != 578000000 || s.MaxBytes != 2<<30 || s.ReserveBytes != 256<<20 || s.MaxPackages != 128 || s.Incomplete != 12 || s.Count != 12 || s.DiskAvailable == nil {
		t.Fatal(s)
	}
	next.artifactLimits = nativeArtifactLimits{1, 1}
	next.artifactDiskFree = func(string) (int64, error) { t.Fatal("duplicate used quota"); return 0, nil }
	if w := registerPackageHTTP(next, a); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	a.AppVersion = "2.0.0"
	if w := registerPackageHTTP(next, a); w.Code != 400 {
		t.Fatal("conflicting duplicate accepted")
	}
}

func TestArtifactStoreDiskReservationsAndUpload(t *testing.T) {
	b := storeFixture(t)
	a := testPackage("one", 64)
	free := int64(63)
	b.artifactDiskFree = func(path string) (int64, error) { return nativeDefaultArtifactReserve + free, nil }
	checkRejection(t, b, a, 507, "artifact_disk_space_low")
	free = 64
	if err := b.registerArtifact(a); err != nil {
		t.Fatal(err)
	}
	p := checkRejection(t, b, testPackage("two", 64), 507, "artifact_disk_space_low")
	if p.Outstanding != 64 || p.Available != 0 {
		t.Fatal(p)
	}
	upload := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		b.serveHTTP(w, httptest.NewRequest("PUT", nativePrefix+"/artifacts/one/files/app", bytes.NewReader(testELF())))
		return w
	}
	free = 63
	if w := upload(); w.Code != 507 || !strings.Contains(w.Body.String(), "artifact_disk_space_low") {
		t.Fatal(w.Body.String())
	}
	if files, err := os.ReadDir(b.artifactDir(a.ID)); err != nil || len(files) != 0 {
		t.Fatal("partial upload", files, err)
	}
	free = 64
	if w := upload(); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	// The completed file is already reflected in free space even before seal.
	if err := b.registerArtifact(testPackage("two", 64)); err != nil {
		t.Fatal(err)
	}
	if err := b.sealArtifact(a); err != nil {
		t.Fatal(err)
	}
	b.artifactDiskFree = func(path string) (int64, error) {
		if path != filepath.Join(b.root, "artifacts") {
			t.Fatal(path)
		}
		return 0, errors.New("stat failed")
	}
	checkRejection(t, b, testPackage("three", 64), 503, "artifact_disk_check_failed")
	if err := b.registerArtifact(a); err != nil {
		t.Fatal(err)
	}
	s, err := b.artifactStore(b.db)
	if err != nil || s.Sealed != 1 || s.Incomplete != 1 || s.DiskAvailable != nil {
		t.Fatal(s, err)
	}
}

func TestArtifactStoreCountAndSizeLimits(t *testing.T) {
	b := storeFixture(t)
	checkRejection(t, b, testPackage("file", 256<<20+1), 413, "artifact_too_large")
	a := testPackage("big", 256<<20)
	a.Files = append(a.Files, nativeArtifactFile{Path: "extra", Size: 256 << 20, SHA256: nativeHash("test")})
	if size, err := validateNativeArtifact(a); err != nil || size != 512<<20 {
		t.Fatal(err, size)
	}
	a.Files = append(a.Files, nativeArtifactFile{Path: "tiny", Size: 1, SHA256: nativeHash("test")})
	checkRejection(t, b, a, 413, "artifact_too_large")
	for i := 0; i < 128; i++ {
		if err := b.registerArtifact(testPackage(fmt.Sprintf("pkg-%d", i), 64)); err != nil {
			t.Fatal(err)
		}
	}
	checkRejection(t, b, testPackage("overflow", 64), 507, "artifact_count_limit")
	if err := b.registerArtifact(testPackage("pkg-0", 64)); err != nil {
		t.Fatal(err)
	}
}

func TestArtifactStoreConcurrentRegistration(t *testing.T) {
	b := storeFixture(t)
	b.artifactLimits = nativeArtifactLimits{64, 1}
	results := make(chan int, 12)
	for i := 0; i < cap(results); i++ {
		go func() { results <- registerPackageHTTP(b, testPackage(fmt.Sprintf("app-%d", i), 64)).Code }()
	}
	var ok int
	for range cap(results) {
		switch code := <-results; code {
		case 200:
			ok++
		case 507:
		default:
			t.Fatal(code)
		}
	}
	if ok != 1 {
		t.Fatal(ok)
	}
}

func TestArtifactStoreConfigAndManifests(t *testing.T) {
	for _, name := range []string{"APTEVA_NATIVE_ARTIFACT_STORE_MAX_BYTES", "APTEVA_NATIVE_ARTIFACT_STORE_RESERVE_BYTES"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	cfg := sdk.Config{"native_artifact_store_max_bytes": "4294967296", "native_artifact_store_reserve_bytes": "1024"}
	l, err := loadNativeArtifactLimits(cfg)
	if err != nil || l.MaxBytes != 4<<30 || l.ReserveBytes != 1024 {
		t.Fatal(l, err)
	}
	t.Setenv("APTEVA_NATIVE_ARTIFACT_STORE_MAX_BYTES", "12345")
	t.Setenv("APTEVA_NATIVE_ARTIFACT_STORE_RESERVE_BYTES", "999")
	if l, err = loadNativeArtifactLimits(cfg); err != nil || l.MaxBytes != 12345 || l.ReserveBytes != 999 {
		t.Fatal(l, err)
	}
	for _, bad := range []string{"", "0", "-1", "1GB", "68719476737", "999999999999999999999"} {
		t.Setenv("APTEVA_NATIVE_ARTIFACT_STORE_MAX_BYTES", bad)
		if _, err := loadNativeArtifactLimits(cfg); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	raw, err := os.ReadFile("apteva.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{raw, []byte(manifestYAML)} {
		m, err := sdk.ParseManifest(data)
		if err != nil {
			t.Fatal(err)
		}
		fields := map[string]string{}
		for _, field := range m.ConfigSchema {
			fields[field.Name] = field.Default
		}
		if fields["native_artifact_store_max_bytes"] != "2147483648" || fields["native_artifact_store_reserve_bytes"] != "268435456" || m.Runtime.Source.Ref != "instances/v"+m.Version {
			t.Fatal("invalid defaults or source pin", fields)
		}
	}
}

func TestArtifactStoreAuthenticatedReadOnlyRoute(t *testing.T) {
	t.Setenv("APTEVA_INSTALL_ID", "40")
	t.Setenv("APTEVA_DATA_DIR", t.TempDir())
	ctx := newInstancesTestCtx(t, "apteva.yaml")
	old := globalCtx
	globalCtx = ctx
	t.Cleanup(func() { stopNativeRuntime(ctx); globalCtx = old })
	for _, route := range (&App{}).HTTPRoutes() {
		if route.Pattern != artifactStorePath {
			continue
		}
		if route.NoAuth {
			t.Fatal("route bypasses authentication")
		}
		for method, expected := range map[string]int{"GET": 200, "DELETE": 405, "POST": 405} {
			w := httptest.NewRecorder()
			route.Handler(w, httptest.NewRequest(method, artifactStorePath, nil))
			if w.Code != expected {
				t.Fatal(w.Code, w.Body.String())
			}
			if method == "GET" && (!strings.Contains(w.Body.String(), `"used_bytes":0`) || w.Header().Get("Cache-Control") != "no-store") {
				t.Fatal(w.Body.String())
			}
		}
		return
	}
	t.Fatal("missing route")
}

func TestArtifactStoreSharedPackageSurvivesFirstDeletion(t *testing.T) {
	b, _, _ := newNativeTest(t)
	a, err := b.artifact("fixture", true)
	if err != nil {
		t.Fatal(err)
	}
	for i, state := range []string{"deleted", "stopped"} {
		d := nativeRecord{ID: fmt.Sprintf("dep-%d", i), InstallID: int64(100 + i), InstanceID: 1, Artifact: a, Execution: nativeExecution{State: state}}
		if _, err := b.db.Exec("INSERT INTO native_deployments(id,install_id,instance_id,record) VALUES(?,?,?,?)", d.ID, d.InstallID, d.InstanceID, nativeJSON(d)); err != nil {
			t.Fatal(err)
		}
	}
	w := httptest.NewRecorder()
	b.serveHTTP(w, httptest.NewRequest("DELETE", nativePrefix+"/artifacts/fixture", nil))
	if w.Code != 409 {
		t.Fatalf("expected shared package protection, got %d", w.Code)
	}
	if _, err := b.artifact("fixture", true); err != nil {
		t.Fatal(err)
	}
	if err := b.verifyArtifact(a); err != nil {
		t.Fatal(err)
	}
}

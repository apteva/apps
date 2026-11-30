package main

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
)

func liveWorkloadsNamed(t *testing.T, db *sql.DB, name string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM containers_workloads WHERE name=? AND status!='destroyed'`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func v082Spec(name string) RunSpec {
	return RunSpec{Name: name, Image: "alpine:3.20", UseLocal: true,
		Volumes: []VolumeSpec{{Name: "data", MountPath: "/data"}},
		Files:   []FileSpec{{Path: "/data/app.conf", Content: "x", Owner: "0:0"}}}
}

func TestFailedCreateFreesNameAfterCleanup(t *testing.T) {
	db := testDB(t)
	var removedVolumes []string
	a := &App{backend: fakeDockerBackend{writeErr: errors.New("file write failed"), removedVolumes: &removedVolumes}}
	owner := ownerIdentity{ProjectID: "p", InstallID: 3, AppName: "agent"}
	if _, err := a.createOwnedWorkload(context.Background(), nil, db, v082Spec("web"), owner); err == nil || !strings.Contains(err.Error(), "file write failed") {
		t.Fatalf("create error = %v", err)
	}
	var id, status, lastError string
	if err := db.QueryRow(`SELECT id,status,last_error FROM containers_workloads WHERE name='web'`).Scan(&id, &status, &lastError); err != nil {
		t.Fatal(err)
	}
	if status != StatusDestroyed || !strings.Contains(lastError, "file write failed") {
		t.Fatalf("failed record status=%s last_error=%q", status, lastError)
	}
	var volumeRows, retired int
	_ = db.QueryRow(`SELECT COUNT(*) FROM containers_volumes WHERE workload_id=?`, id).Scan(&volumeRows)
	_ = db.QueryRow(`SELECT COUNT(*) FROM containers_events WHERE workload_id=? AND kind='create_retired'`, id).Scan(&retired)
	if len(removedVolumes) != 1 || volumeRows != 0 || retired != 1 {
		t.Fatalf("removed=%v volume rows=%d retired events=%d", removedVolumes, volumeRows, retired)
	}

	a.backend = fakeDockerBackend{}
	w, err := a.createOwnedWorkload(context.Background(), nil, db, v082Spec("web"), owner)
	if err != nil {
		t.Fatalf("re-run with the same name: %v", err)
	}
	if w.Status != StatusRunning || w.ID == id || liveWorkloadsNamed(t, db, "web") != 1 {
		t.Fatalf("re-run workload %+v", w)
	}
}

func TestFailedRunFreesNameAndKeepsLateContainerSweep(t *testing.T) {
	db := testDB(t)
	a := &App{backend: fakeDockerBackend{runErr: errors.New("docker run timed out")}}
	if _, err := a.createOwnedWorkload(context.Background(), nil, db, RunSpec{Name: "api", Image: "alpine:3.20", UseLocal: true}, ownerIdentity{}); err == nil {
		t.Fatal("create succeeded")
	}
	var pending int
	_ = db.QueryRow(`SELECT COUNT(*) FROM containers_runtime_cleanup`).Scan(&pending)
	if pending != 1 || liveWorkloadsNamed(t, db, "api") != 0 {
		t.Fatalf("pending cleanup=%d live=%d", pending, liveWorkloadsNamed(t, db, "api"))
	}
	a.backend = fakeDockerBackend{}
	if _, err := a.createOwnedWorkload(context.Background(), nil, db, RunSpec{Name: "api", Image: "alpine:3.20", UseLocal: true}, ownerIdentity{}); err != nil {
		t.Fatalf("re-run: %v", err)
	}
}

func TestFailedCreateWithCleanupErrorKeepsRecordUntilDestroyWorks(t *testing.T) {
	db := testDB(t)
	a := &App{backend: fakeDockerBackend{runErr: errors.New("run failed"), removeErr: errors.New("daemon unreachable")}}
	owner := ownerIdentity{ProjectID: "p", InstallID: 3}
	spec := RunSpec{Name: "db", Image: "alpine:3.20", UseLocal: true}
	if _, err := a.createOwnedWorkload(context.Background(), nil, db, spec, owner); err == nil {
		t.Fatal("create succeeded")
	}
	if liveWorkloadsNamed(t, db, "db") != 1 {
		t.Fatal("record with leftovers on the host was retired")
	}
	// Destroy still cannot reach the host: the name stays taken, with a clear error.
	if _, err := a.createOwnedWorkload(context.Background(), nil, db, spec, owner); err == nil || !errors.Is(err, errConflict) || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second create = %v", err)
	}
	a.backend = fakeDockerBackend{}
	w, err := a.createOwnedWorkload(context.Background(), nil, db, spec, owner)
	if err != nil {
		t.Fatalf("create after the host is back: %v", err)
	}
	if w.Status != StatusRunning || liveWorkloadsNamed(t, db, "db") != 1 {
		t.Fatalf("workload %+v live=%d", w, liveWorkloadsNamed(t, db, "db"))
	}
}

func TestCreateClearsLegacyFailedRecordForSameOwnerOnly(t *testing.T) {
	db := testDB(t)
	a := &App{backend: fakeDockerBackend{}}
	owner := ownerIdentity{ProjectID: "p", InstallID: 3}
	legacy := testWorkload("wrk_legacy", "svc", StatusError)
	legacy.ProjectID, legacy.OwnerAppInstallID, legacy.LastError = owner.ProjectID, owner.InstallID, "set files[].owner to numeric uid:gid"
	if err := insertWorkload(db, legacy, nil, nil); err != nil {
		t.Fatal(err)
	}
	other := testWorkload("wrk_other", "svc", StatusError)
	other.ProjectID, other.OwnerAppInstallID = owner.ProjectID, 9
	if err := insertWorkload(db, other, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.createOwnedWorkload(context.Background(), nil, db, RunSpec{Name: "svc", Image: "alpine:3.20", UseLocal: true}, owner); err != nil {
		t.Fatalf("create over legacy failed record: %v", err)
	}
	for id, want := range map[string]string{"wrk_legacy": StatusDestroyed, "wrk_other": StatusError} {
		w, err := getWorkload(db, id)
		if err != nil || w.Status != want {
			t.Fatalf("%s status = %v %v, want %s", id, w, err, want)
		}
	}
	// A running workload of the same name is never touched.
	running := testWorkload("wrk_running", "busy", StatusError)
	running.ContainerID, running.ProjectID, running.OwnerAppInstallID = "cid", owner.ProjectID, owner.InstallID
	if err := insertWorkload(db, running, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.createOwnedWorkload(context.Background(), nil, db, RunSpec{Name: "busy", Image: "alpine:3.20", UseLocal: true}, owner); !errors.Is(err, errConflict) {
		t.Fatalf("create over a started workload = %v", err)
	}
}

func TestRunIdempotencyKeyReturnsOneWorkload(t *testing.T) {
	db := testDB(t)
	a := &App{backend: fakeDockerBackend{}}
	owner := ownerIdentity{ProjectID: "p", InstallID: 3}
	spec, err := parseRunSpec(map[string]any{"name": "job", "image": "alpine:3.20", "use_local": true, "idempotency_key": "call-1"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := a.createOwnedWorkload(context.Background(), nil, db, spec, owner)
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.createOwnedWorkload(context.Background(), nil, db, spec, owner)
	if err != nil || second.ID != first.ID || liveWorkloadsNamed(t, db, "job") != 1 {
		t.Fatalf("retry = %+v %v", second, err)
	}
	if strings.Contains(first.ConfigJSON, "call-1") {
		t.Fatal("idempotency key stored in config")
	}
	changed := spec
	changed.Image = "nginx:alpine"
	if _, err := a.createOwnedWorkload(context.Background(), nil, db, changed, owner); !errors.Is(err, errConflict) {
		t.Fatalf("same key, different image = %v", err)
	}
	// Another owner's key space is separate.
	if _, err := a.createOwnedWorkload(context.Background(), nil, db, RunSpec{Name: "job2", Image: "alpine:3.20", UseLocal: true, IdempotencyKey: "call-1"}, ownerIdentity{ProjectID: "p", InstallID: 4}); err != nil {
		t.Fatal(err)
	}
}

func TestRunIdempotencyKeyRetryAfterFailedCreate(t *testing.T) {
	db := testDB(t)
	a := &App{backend: fakeDockerBackend{writeErr: errors.New("write failed")}}
	owner := ownerIdentity{ProjectID: "p", InstallID: 3}
	spec := v082Spec("job")
	spec.IdempotencyKey = "call-7"
	if _, err := a.createOwnedWorkload(context.Background(), nil, db, spec, owner); err == nil {
		t.Fatal("create succeeded")
	}
	a.backend = fakeDockerBackend{}
	first, err := a.createOwnedWorkload(context.Background(), nil, db, spec, owner)
	if err != nil {
		t.Fatalf("retry after failure: %v", err)
	}
	again, err := a.createOwnedWorkload(context.Background(), nil, db, spec, owner)
	if err != nil || again.ID != first.ID || liveWorkloadsNamed(t, db, "job") != 1 {
		t.Fatalf("second retry = %+v %v", again, err)
	}
}

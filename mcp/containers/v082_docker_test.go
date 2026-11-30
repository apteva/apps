package main

import (
	"context"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
)

func dockerLeftovers(t *testing.T, ctx context.Context, prefix string) string {
	t.Helper()
	var out []string
	for _, args := range [][]string{
		{"ps", "-a", "--filter", "name=" + prefix, "--format", "{{.Names}}"},
		{"volume", "ls", "--filter", "name=" + prefix, "--format", "{{.Name}}"},
		{"network", "ls", "--filter", "name=" + prefix, "--format", "{{.Name}}"},
	} {
		got, err := docker(ctx, args...)
		if err != nil {
			t.Fatal(err)
		}
		if s := strings.TrimSpace(got); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, "\n")
}

// The bug report's case: a remote run fails while injecting files, then a
// second containers_run with the same name and owner must succeed, a retry
// with the same idempotency_key must not make a second workload, and
// nothing may be left on the host.
func TestDockerRemoteFailedFileInjectionFreesName(t *testing.T) {
	_, platform, _, ctx := remoteTestDocker(t)
	db := testDB(t)
	manifest := (&App{}).Manifest()
	app := sdk.NewAppCtxForTest(&manifest, db, sdk.Config{}, platform, nil)
	a := &App{backend: LocalDocker{}}
	owner := ownerIdentity{ProjectID: "p", InstallID: 3, AppName: "agent"}
	name := "v082-" + strings.ToLower(newExecutionID()[4:10])
	prefix := "containers-" + name
	t.Cleanup(func() {
		for _, kind := range []string{"container", "volume", "network"} {
			list, _ := docker(context.Background(), kind, "ls", "-aq", "--filter", "name="+prefix)
			if kind != "container" {
				list, _ = docker(context.Background(), kind, "ls", "-q", "--filter", "name="+prefix)
			}
			for _, id := range strings.Fields(list) {
				_, _ = docker(context.Background(), kind, "rm", "-f", id)
			}
		}
	})
	spec := RunSpec{Name: name, Image: "alpine:3.20", InstanceID: 7, RestartPolicy: "no",
		Command: []string{"sleep", "infinity"}, IdempotencyKey: "call-" + name,
		Volumes: []VolumeSpec{{Name: "data", MountPath: "/data"}},
		Files:   []FileSpec{{Path: "/data/app.conf", Content: "port=1\n"}}}
	bad := spec
	bad.User = "no-such-user-v082"
	if _, err := a.createOwnedWorkload(ctx, app, db, bad, owner); err == nil {
		t.Fatal("create with an unresolvable file owner succeeded")
	}
	if left := dockerLeftovers(t, ctx, prefix); left != "" {
		t.Fatalf("failed create left resources on the host:\n%s", left)
	}

	w, err := a.createOwnedWorkload(ctx, app, db, spec, owner)
	if err != nil {
		t.Fatalf("re-run with the same name: %v", err)
	}
	if w.Status != StatusRunning {
		t.Fatalf("re-run status %s: %s", w.Status, w.LastError)
	}
	again, err := a.createOwnedWorkload(ctx, app, db, spec, owner)
	if err != nil || again.ID != w.ID {
		t.Fatalf("retry with the same key = %+v %v", again, err)
	}
	if got, _ := docker(ctx, "ps", "-a", "--filter", "name="+prefix, "--format", "{{.Names}}"); len(strings.Fields(got)) != 1 {
		t.Fatalf("containers after retry: %q", got)
	}
	if err := a.destroyWorkload(ctx, app, db, w.ID, true); err != nil {
		t.Fatal(err)
	}
	if left := dockerLeftovers(t, ctx, prefix); left != "" {
		t.Fatalf("left on the host after destroy:\n%s", left)
	}
}

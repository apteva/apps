package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/apteva/app-sdk"
	tk "github.com/apteva/app-sdk/testkit"
)

type codeWorkspacePlatform struct {
	tk.BasePlatformClient
	archive   string
	digest    string
	paths     []string
	calls     []string
	images    []string
	names     []string
	createErr error
	status    string // lifecycle_status workspaces_get reports; "" means running
	getErr    error
	created   int
}

func (p *codeWorkspacePlatform) CallAppResult(appName, tool string, input map[string]any, out any) error {
	p.calls = append(p.calls, appName+"/"+tool)
	var response any
	switch tool {
	case "workspace_create_for_resource":
		if p.createErr != nil {
			return p.createErr
		}
		p.archive, _ = input["source_archive_base64"].(string)
		p.digest, _ = input["source_digest"].(string)
		p.paths = anyStrings(input["source_paths"])
		image, _ := input["image"].(string)
		p.images = append(p.images, image)
		name, _ := input["name"].(string)
		p.names = append(p.names, name)
		p.created++
		p.status = "running"
		id := "wsp_code"
		if p.created > 1 {
			id = fmt.Sprintf("wsp_code_%d", p.created)
		}
		response = map[string]any{"workspace": map[string]any{"id": id, "lifecycle_status": "running", "image": image, "source_digest": p.digest, "source_paths": p.paths}}
	case "workspaces_get":
		if p.getErr != nil {
			return p.getErr
		}
		status := p.status
		if status == "" {
			status = "running"
		}
		response = map[string]any{"workspace": map[string]any{"id": input["workspace_id"], "lifecycle_status": status}}
	case "workspace_extend":
		if p.status == "expired" {
			p.status = "suspended"
		}
		response = map[string]any{"workspace": map[string]any{"id": input["workspace_id"], "lifecycle_status": p.status}}
	case "workspace_resume":
		if p.status != "suspended" && p.status != "failed" {
			return fmt.Errorf("workspace cannot resume from status %q", p.status)
		}
		p.status = "running"
		response = map[string]any{"workspace": map[string]any{"id": input["workspace_id"], "lifecycle_status": p.status}}
	case "workspace_source_export":
		if p.status != "" && p.status != "running" {
			return fmt.Errorf("workspace is not readable in status %q", p.status)
		}
		response = map[string]any{"workspace_id": "wsp_code", "archive_base64": p.archive, "source_digest": p.digest}
	case "workspace_source_sync":
		p.archive, _ = input["source_archive_base64"].(string)
		p.digest, _ = input["source_digest"].(string)
		p.paths = anyStrings(input["source_paths"])
		response = map[string]any{"source_digest": p.digest, "synced_paths": len(p.paths)}
	case "workspace_source_accept":
		p.digest, _ = input["source_digest"].(string)
		p.paths = anyStrings(input["source_paths"])
		response = map[string]any{"source_digest": p.digest}
	case "workspace_command_start":
		zero := 0
		response = map[string]any{"command": map[string]any{"id": "cmd_code", "status": "succeeded", "exit_code": zero}}
	case "workspace_command_logs":
		response = map[string]any{"logs": "workspace command output\n"}
	case "workspace_destroy":
		response = map[string]any{"destroyed": true, "workspace": map[string]any{"id": "wsp_code", "lifecycle_status": "destroyed"}}
	default:
		response = map[string]any{}
	}
	raw, _ := json.Marshal(response)
	return json.Unmarshal(raw, out)
}

func TestWorkspaceImagePreferenceOverrideAndSafeReplacement(t *testing.T) {
	db := openTestDB(t)
	platform := &codeWorkspacePlatform{}
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, db, nil, platform, nil)
	local := NewLocalFileStore(t.TempDir())
	locks := newRepoLockSet()
	app := &App{store: &lockedFileStore{inner: local, locks: locks}, locks: locks, dataDir: t.TempDir()}
	imageA := "ghcr.io/apteva/workspace-dev@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	imageB := "ghcr.io/apteva/workspace-dev@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	repo, err := dbCreateRepo(db, "project-a", CreateRepoInput{Name: "Image test", Framework: "blank", WorkspaceImage: imageA})
	if err != nil {
		t.Fatal(err)
	}
	if err := local.CreateRepo(repoStoreKey(repo)); err != nil {
		t.Fatal(err)
	}
	writeTestSource(t, local.RepoPath(repoStoreKey(repo)), "hello.txt", []byte("one\n"), 0o644)
	callCtx := sdk.WithCaller(context.Background(), &sdk.Caller{ProjectID: "project-a", AgentID: 7, ThreadID: "task-image", ToolCallID: "run-a"})
	if _, err := app.toolRunCommand(callCtx, ctx, map[string]any{
		"_project_id": "project-a", "slug": repo.Slug, "runtime": "workspace", "command": "true",
	}); err != nil {
		t.Fatal(err)
	}
	if len(platform.images) != 1 || platform.images[0] != imageA {
		t.Fatalf("repository image was not forwarded: %v", platform.images)
	}
	baselineArchive, baselineDigest := platform.archive, platform.digest
	dirtyRoot := t.TempDir()
	writeTestSource(t, dirtyRoot, "hello.txt", []byte("unapplied\n"), 0o644)
	dirty, err := buildSourceSnapshot(dirtyRoot)
	if err != nil {
		t.Fatal(err)
	}
	platform.archive, platform.digest = dirty.Archive, dirty.Digest
	callCtx = sdk.WithCaller(context.Background(), &sdk.Caller{ProjectID: "project-a", AgentID: 7, ThreadID: "task-image", ToolCallID: "run-b-dirty"})
	if _, err := app.toolRunCommand(callCtx, ctx, map[string]any{
		"_project_id": "project-a", "slug": repo.Slug, "runtime": "workspace", "image": imageB, "command": "true",
	}); err == nil {
		t.Fatal("image change should not replace a workspace with unapplied source changes")
	}
	if containsCall(platform.calls, "workspaces/workspace_destroy") {
		t.Fatal("dirty workspace was destroyed")
	}
	platform.archive, platform.digest = baselineArchive, baselineDigest
	callCtx = sdk.WithCaller(context.Background(), &sdk.Caller{ProjectID: "project-a", AgentID: 7, ThreadID: "task-image", ToolCallID: "run-b-clean"})
	platform.createErr = errors.New("image pull failed")
	if _, err := app.toolRunCommand(callCtx, ctx, map[string]any{
		"_project_id": "project-a", "slug": repo.Slug, "runtime": "workspace", "image": imageB, "command": "true",
	}); err == nil {
		t.Fatal("expected provisioning failure")
	}
	previous, err := dbGetRepoWorkspace(db, "project-a", repo.ID)
	if err != nil || previous == nil || previous.Image != imageA {
		t.Fatalf("failed replacement lost the old workspace link: %+v, %v", previous, err)
	}
	platform.createErr = nil
	if _, err := app.toolRunCommand(callCtx, ctx, map[string]any{
		"_project_id": "project-a", "slug": repo.Slug, "runtime": "workspace", "image": imageB, "command": "true",
	}); err != nil {
		t.Fatal(err)
	}
	if containsCall(platform.calls, "workspaces/workspace_destroy") || len(platform.images) != 2 || platform.images[1] != imageB {
		t.Fatalf("clean workspace was not replaced with the requested image: calls=%v images=%v", platform.calls, platform.images)
	}
	link, err := dbGetRepoWorkspace(db, "project-a", repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	if link == nil || link.Image != imageB {
		t.Fatalf("linked workspace image was not recorded: %+v", link)
	}
}

func TestWorkspaceCommandSyncPreviewAndApply(t *testing.T) {
	db := openTestDB(t)
	platform := &codeWorkspacePlatform{}
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, db, nil, platform, nil)
	root := t.TempDir()
	local := NewLocalFileStore(root)
	locks := newRepoLockSet()
	app := &App{store: &lockedFileStore{inner: local, locks: locks}, locks: locks, dataDir: t.TempDir()}
	repo, err := dbCreateRepo(db, "project-a", CreateRepoInput{Name: "Apteva Apps — Books Trial", Slug: "apteva-apps-books-trial", Framework: "blank"})
	if err != nil {
		t.Fatal(err)
	}
	if err := local.CreateRepo(repoStoreKey(repo)); err != nil {
		t.Fatal(err)
	}
	repoRoot := local.RepoPath(repoStoreKey(repo))
	writeTestSource(t, repoRoot, "hello.txt", []byte("one\n"), 0o644)
	callCtx := sdk.WithCaller(context.Background(), &sdk.Caller{ProjectID: "project-a", AgentID: 7, ThreadID: "task-1"})
	result, err := app.toolRunCommand(callCtx, ctx, map[string]any{
		"_project_id": "project-a", "slug": repo.Slug, "runtime": "workspace", "command": "true",
	})
	if err != nil {
		t.Fatal(err)
	}
	command := result.(*repoCommandResult)
	if command.Status != "success" || command.WorkspaceID != "wsp_code" || command.Runtime != "workspace" {
		t.Fatalf("unexpected workspace command result: %+v", command)
	}
	if len(platform.names) != 1 || platform.names[0] != "apteva-apps-books-trial development" {
		t.Fatalf("workspace name must use the ASCII-safe repository slug: %v", platform.names)
	}
	writeTestSource(t, repoRoot, "hello.txt", []byte("two\n"), 0o644)
	if _, err := app.toolRunCommand(callCtx, ctx, map[string]any{
		"_project_id": "project-a", "slug": repo.Slug, "runtime": "workspace", "command": "true",
	}); err != nil {
		t.Fatal(err)
	}
	if !containsCall(platform.calls, "workspaces/workspace_source_sync") {
		t.Fatal("Code source change was not synchronized to the existing workspace")
	}
	workspaceRoot := t.TempDir()
	writeTestSource(t, workspaceRoot, "hello.txt", []byte("generated\n"), 0o644)
	writeTestSource(t, workspaceRoot, "generated.txt", []byte("new\n"), 0o644)
	workspaceSnapshot, err := buildSourceSnapshot(workspaceRoot)
	if err != nil {
		t.Fatal(err)
	}
	platform.archive = workspaceSnapshot.Archive
	previewAny, err := app.toolWorkspaceChanges(callCtx, ctx, map[string]any{"_project_id": "project-a", "slug": repo.Slug})
	if err != nil {
		t.Fatal(err)
	}
	preview := previewAny.(*workspaceChangesResult)
	if preview.Conflict || len(preview.Changes) != 2 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	if _, err := app.toolWorkspaceApply(callCtx, ctx, map[string]any{
		"_project_id": "project-a", "slug": repo.Slug, "expected_workspace_digest": preview.WorkspaceDigest,
	}); err != nil {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(filepath.Join(repoRoot, "hello.txt")); string(body) != "generated\n" {
		t.Fatalf("workspace change was not applied: %q", body)
	}
	if body, _ := os.ReadFile(filepath.Join(repoRoot, "generated.txt")); string(body) != "new\n" {
		t.Fatalf("workspace file was not created: %q", body)
	}
	writeTestSource(t, workspaceRoot, "generated.txt", []byte("workspace-two\n"), 0o644)
	workspaceSnapshot, err = buildSourceSnapshot(workspaceRoot)
	if err != nil {
		t.Fatal(err)
	}
	platform.archive = workspaceSnapshot.Archive
	previewAny, err = app.toolWorkspaceChanges(callCtx, ctx, map[string]any{"_project_id": "project-a", "slug": repo.Slug})
	if err != nil {
		t.Fatal(err)
	}
	preview = previewAny.(*workspaceChangesResult)
	writeTestSource(t, repoRoot, "hello.txt", []byte("concurrent Code edit\n"), 0o644)
	if _, err := app.toolWorkspaceApply(callCtx, ctx, map[string]any{
		"_project_id": "project-a", "slug": repo.Slug, "expected_workspace_digest": preview.WorkspaceDigest,
	}); err == nil {
		t.Fatal("concurrent Code edit should reject workspace apply")
	}
	if body, _ := os.ReadFile(filepath.Join(repoRoot, "hello.txt")); string(body) != "concurrent Code edit\n" {
		t.Fatalf("rejected apply overwrote Code: %q", body)
	}
	if _, err := app.toolWorkspaceDestroy(callCtx, ctx, map[string]any{
		"_project_id": "project-a", "slug": repo.Slug, "confirm": false,
	}); err == nil {
		t.Fatal("workspace destroy without confirmation should fail")
	}
	if _, err := app.toolWorkspaceDestroy(callCtx, ctx, map[string]any{
		"_project_id": "project-a", "slug": repo.Slug, "confirm": true,
	}); err != nil {
		t.Fatal(err)
	}
	if !containsCall(platform.calls, "workspaces/workspace_destroy") {
		t.Fatal("Code did not destroy the linked Workspaces environment")
	}
	link, err := dbGetRepoWorkspace(db, "project-a", repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	if link != nil {
		t.Fatalf("destroyed workspace link was retained: %+v", link)
	}
}

func TestScopedWorkspacePersistsScopeAndRejectsSupportChanges(t *testing.T) {
	db := openTestDB(t)
	platform := &codeWorkspacePlatform{}
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, db, nil, platform, nil)
	local := NewLocalFileStore(t.TempDir())
	locks := newRepoLockSet()
	app := &App{store: &lockedFileStore{inner: local, locks: locks}, locks: locks, dataDir: t.TempDir()}
	repo, err := dbCreateRepo(db, "project-a", CreateRepoInput{Name: "Monorepo", Framework: "go"})
	if err != nil {
		t.Fatal(err)
	}
	if err := local.CreateRepo(repoStoreKey(repo)); err != nil {
		t.Fatal(err)
	}
	root := local.RepoPath(repoStoreKey(repo))
	writeTestSource(t, root, "mcp/books/main.go", []byte("package main\n"), 0o644)
	writeTestSource(t, root, "mcp/other/main.go", []byte("package main\n"), 0o644)
	writeTestSource(t, root, "go.work", []byte("go 1.25\n"), 0o644)
	callCtx := sdk.WithCaller(context.Background(), &sdk.Caller{ProjectID: "project-a", AgentID: 7, ToolCallID: "scoped"})
	if _, err := app.toolRunCommand(callCtx, ctx, map[string]any{
		"_project_id": "project-a", "slug": repo.Slug, "runtime": "workspace", "command": "true",
		"workspace_paths": []any{"mcp/books/**"}, "support_paths": []any{"go.work"},
	}); err != nil {
		t.Fatal(err)
	}
	transferred, err := parseSourceArchive(platform.archive)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := transferred.Entries["mcp/other/main.go"]; ok || len(transferred.Paths) != 2 {
		t.Fatalf("unexpected scoped transfer: %v", transferred.Paths)
	}
	link, err := dbGetRepoWorkspace(db, "project-a", repo.ID)
	if err != nil || link == nil || len(link.WorkspacePaths) != 1 || len(link.SupportPaths) != 1 {
		t.Fatalf("workspace scope was not persisted: %+v, %v", link, err)
	}
	if _, err := app.toolRunCommand(callCtx, ctx, map[string]any{
		"_project_id": "project-a", "slug": repo.Slug, "runtime": "workspace", "command": "true",
	}); err != nil {
		t.Fatal(err)
	}
	if countCall(platform.calls, "workspaces/workspace_create_for_resource") != 1 {
		t.Fatalf("omitted scope should reuse the linked scoped workspace: %v", platform.calls)
	}
	transferred.Entries["go.work"] = sourceEntry{Path: "go.work", Mode: 0o644, Data: []byte("tampered\n")}
	mutated, err := finishSourceSnapshot(transferred.Entries, true)
	if err != nil {
		t.Fatal(err)
	}
	platform.archive = mutated.Archive
	previewAny, err := app.toolWorkspaceChanges(callCtx, ctx, map[string]any{"_project_id": "project-a", "slug": repo.Slug})
	if err != nil {
		t.Fatal(err)
	}
	preview := previewAny.(*workspaceChangesResult)
	if _, err := app.toolWorkspaceApply(callCtx, ctx, map[string]any{
		"_project_id": "project-a", "slug": repo.Slug, "expected_workspace_digest": preview.WorkspaceDigest,
	}); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("support file change should be rejected, got %v", err)
	}
}

func anyStrings(value any) []string {
	switch values := value.(type) {
	case []string:
		return append([]string(nil), values...)
	case []any:
		out := make([]string, 0, len(values))
		for _, value := range values {
			if text, ok := value.(string); ok {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

func containsCall(calls []string, want string) bool {
	for _, call := range calls {
		if call == want {
			return true
		}
	}
	return false
}

func countCall(calls []string, want string) int {
	count := 0
	for _, call := range calls {
		if call == want {
			count++
		}
	}
	return count
}

// newWorkspaceTestApp builds a Code app with one repository holding hello.txt.
func newWorkspaceTestApp(t *testing.T, platform *codeWorkspacePlatform) (*App, *sdk.AppCtx, *Repo) {
	t.Helper()
	db := openTestDB(t)
	manifest := (&App{}).Manifest()
	ctx := sdk.NewAppCtxForTest(&manifest, db, nil, platform, nil)
	local := NewLocalFileStore(t.TempDir())
	locks := newRepoLockSet()
	app := &App{store: &lockedFileStore{inner: local, locks: locks}, locks: locks, dataDir: t.TempDir()}
	repo, err := dbCreateRepo(db, "project-a", CreateRepoInput{Name: "Lifecycle test", Framework: "blank"})
	if err != nil {
		t.Fatal(err)
	}
	if err := local.CreateRepo(repoStoreKey(repo)); err != nil {
		t.Fatal(err)
	}
	writeTestSource(t, local.RepoPath(repoStoreKey(repo)), "hello.txt", []byte("one\n"), 0o644)
	return app, ctx, repo
}

func runWorkspaceTestCommand(t *testing.T, app *App, ctx *sdk.AppCtx, repo *Repo, callID string) (any, error) {
	t.Helper()
	callCtx := sdk.WithCaller(context.Background(), &sdk.Caller{ProjectID: "project-a", AgentID: 7, ThreadID: "task-lifecycle", ToolCallID: callID})
	return app.toolRunCommand(callCtx, ctx, map[string]any{
		"_project_id": "project-a", "slug": repo.Slug, "runtime": "workspace", "command": "true",
	})
}

func TestDestroyedLinkedWorkspaceIsReplaced(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status string
		getErr error
	}{
		{name: "destroyed", status: "destroyed"},
		{name: "destroying", status: "destroying"},
		{name: "unknown to Workspaces", getErr: errors.New("workspaces.workspaces_get: workspace not found (code=-32000)")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			platform := &codeWorkspacePlatform{}
			app, ctx, repo := newWorkspaceTestApp(t, platform)
			if _, err := runWorkspaceTestCommand(t, app, ctx, repo, "run-1"); err != nil {
				t.Fatal(err)
			}
			platform.status, platform.getErr = tc.status, tc.getErr
			if _, _, _, _, err := app.workspaceChanges(ctx, repo); err == nil || !strings.Contains(err.Error(), "no longer exists") {
				t.Fatalf("changes on a gone workspace should explain the cleared link, got %v", err)
			}
			if link, err := dbGetRepoWorkspace(ctx.AppDB(), "project-a", repo.ID); err != nil || link != nil {
				t.Fatalf("gone workspace link was not cleared: %+v, %v", link, err)
			}
			platform.getErr = nil
			if _, err := runWorkspaceTestCommand(t, app, ctx, repo, "run-2"); err != nil {
				t.Fatalf("run after the workspace was gone: %v", err)
			}
			link, err := dbGetRepoWorkspace(ctx.AppDB(), "project-a", repo.ID)
			if err != nil || link == nil || link.WorkspaceID != "wsp_code_2" || platform.created != 2 {
				t.Fatalf("expected a new linked workspace, got %+v (created=%d, err=%v)", link, platform.created, err)
			}
		})
	}
}

func TestDestroyedLinkedWorkspaceIsReplacedOnRun(t *testing.T) {
	platform := &codeWorkspacePlatform{}
	app, ctx, repo := newWorkspaceTestApp(t, platform)
	if _, err := runWorkspaceTestCommand(t, app, ctx, repo, "run-1"); err != nil {
		t.Fatal(err)
	}
	platform.status = "destroyed"
	if _, err := runWorkspaceTestCommand(t, app, ctx, repo, "run-2"); err != nil {
		t.Fatalf("a destroyed linked workspace blocked the run: %v", err)
	}
	link, err := dbGetRepoWorkspace(ctx.AppDB(), "project-a", repo.ID)
	if err != nil || link == nil || link.WorkspaceID != "wsp_code_2" {
		t.Fatalf("expected the run to relink a new workspace, got %+v, %v", link, err)
	}
}

func TestStoppedLinkedWorkspaceIsResumedNotReplaced(t *testing.T) {
	for _, status := range []string{"expired", "suspended", "failed"} {
		t.Run(status, func(t *testing.T) {
			platform := &codeWorkspacePlatform{}
			app, ctx, repo := newWorkspaceTestApp(t, platform)
			if _, err := runWorkspaceTestCommand(t, app, ctx, repo, "run-1"); err != nil {
				t.Fatal(err)
			}
			platform.status = status
			if _, err := runWorkspaceTestCommand(t, app, ctx, repo, "run-2"); err != nil {
				t.Fatalf("a %s linked workspace blocked the run: %v", status, err)
			}
			if platform.created != 1 || platform.status != "running" {
				t.Fatalf("%s workspace should be resumed in place: created=%d status=%q", status, platform.created, platform.status)
			}
			if !containsCall(platform.calls, "workspaces/workspace_extend") || !containsCall(platform.calls, "workspaces/workspace_resume") {
				t.Fatalf("expected extend and resume calls: %v", platform.calls)
			}
			link, err := dbGetRepoWorkspace(ctx.AppDB(), "project-a", repo.ID)
			if err != nil || link == nil || link.WorkspaceID != "wsp_code" {
				t.Fatalf("resumed workspace link changed: %+v, %v", link, err)
			}
		})
	}
}

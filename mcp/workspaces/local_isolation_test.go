package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func startLocal(t *testing.T, d *localDriver, id, script string) string {
	t.Helper()
	var started executionResponse
	if err := d.Call("containers_exec_start", map[string]any{"workload_id": id, "timeout_s": 60, "argv": []string{"/bin/sh", "-c", script}}, &started); err != nil {
		t.Fatal(err)
	}
	return started.ExecutionID
}

func waitFor(t *testing.T, what string, limit time.Duration, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(limit); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out: " + what)
		}
	}
}

func TestLocalWorkloadsCannotReadEachOther(t *testing.T) {
	d := requireSandbox(t)
	a, b := localRun(t, d, map[string]any{"name": "a"}), localRun(t, d, map[string]any{"name": "b"})
	localExecWait(t, d, map[string]any{"workload_id": b, "argv": []string{"/bin/sh", "-c", "echo hush-42 > /workspace/key.txt"}})
	_, logs := localExecWait(t, d, map[string]any{"workload_id": a, "argv": []string{"/bin/sh", "-c",
		"cat " + filepath.Join(d.workspaceDir(b), "key.txt") + "; ls " + d.workspaceDir(b) + "; echo x > " + filepath.Join(d.workspaceDir(b), "planted")}})
	if strings.Contains(logs, "hush-42") {
		t.Fatalf("read another workspace: %s", logs)
	}
	if _, err := os.Stat(filepath.Join(d.workspaceDir(b), "planted")); err == nil {
		t.Fatal("wrote into another workspace")
	}
}

func TestLocalCommandsCannotTouchTheDriversFiles(t *testing.T) {
	d := requireSandbox(t)
	id := localRun(t, d, map[string]any{"name": "a"})
	dir := d.workloadDir(id)
	localExecWait(t, d, map[string]any{"workload_id": id, "argv": []string{"/bin/sh", "-c", "true"}})
	before, _ := os.ReadFile(filepath.Join(dir, "workload.json"))
	for _, script := range []string{
		"echo '{}' > " + dir + "/workload.json", "rm -f " + dir + "/workload.json", "ln -s /etc/hosts " + dir + "/workload.json.tmp",
		"touch " + dir + "/exec/x", "rm -rf " + dir + "/exec", "echo x > " + dir + "/bin/pkg", "mv " + dir + "/workspace " + dir + "/w2",
	} {
		if exec, logs := localExecWait(t, d, map[string]any{"workload_id": id, "argv": []string{"/bin/sh", "-c", script}}); exec.Status == "succeeded" {
			t.Errorf("allowed: %s: %s", script, logs)
		}
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "workload.json")); string(after) != string(before) {
		t.Fatal("workload.json changed")
	}
	if exec, logs := localExecWait(t, d, map[string]any{"workload_id": id, "argv": []string{"/bin/sh", "-c", `echo a > /workspace/a && echo b > /cache/b && echo c > "$TMPDIR/c"`}}); exec.Status != "succeeded" {
		t.Fatalf("own folders not writable: %s", logs)
	}
}

func TestLocalBackgroundServerDoesNotHoldTheCommand(t *testing.T) {
	d := requireSandbox(t)
	if d.sandbox == sandboxBwrap {
		t.Skip("bubblewrap ends a command's children with the command")
	}
	id := localRun(t, d, map[string]any{"name": "a"})
	begun := time.Now()
	exec, _ := localExecWait(t, d, map[string]any{"workload_id": id, "timeout_s": 60, "argv": []string{"/bin/sh", "-c", "(sleep 1; echo later; sleep 60) & echo started"}})
	if took := time.Since(begun); exec.Status != "succeeded" || took > 5*time.Second {
		t.Fatalf("%s after %s", exec.Status, took)
	}
	var procs struct{ Processes []localProcess }
	if err := d.Call("containers_processes", map[string]any{"workload_id": id}, &procs); err != nil || len(procs.Processes) == 0 {
		t.Fatalf("background process not listed: %v %v", procs, err)
	}
	waitFor(t, "output of the background process", 5*time.Second, func() bool {
		var logs executionLogsResponse
		_ = d.Call("containers_exec_logs", map[string]any{"execution_id": exec.ID, "tail": 50}, &logs)
		return strings.Contains(logs.Logs, "later")
	})
	group := procs.Processes[0].PGID
	if err := d.Call("containers_stop", map[string]any{"workload_id": id}, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "stop to end the background process", 5*time.Second, func() bool { return !groupAlive(group) })
}

func TestLocalCommandsLeftByAnEarlierRunAreEnded(t *testing.T) {
	d := requireSandbox(t)
	id := localRun(t, d, map[string]any{"name": "a"})
	execID := startLocal(t, d, id, "sleep 60")
	statePath, _, _ := d.execPaths(execID)
	state, err := readExecState(statePath)
	if err != nil || state.PGID < 2 {
		t.Fatalf("state = %+v, %v", state, err)
	}
	// Let a second pass before the check: a reused number must not match.
	if isOwnGroup(state, []localProcess{{PID: state.PGID, PGID: state.PGID, RunningSeconds: 3600}}, time.Now()) {
		t.Fatal("an older process with the same number was taken for ours")
	}
	next := newLocalDriver(d.root, d.sandbox, "open") // Workspaces restarted
	next.recoverOrphans()
	waitFor(t, "the old process to end", 6*time.Second, func() bool { return !groupAlive(state.PGID) })
	var got executionResponse
	if err := next.Call("containers_exec_get", map[string]any{"execution_id": execID}, &got); err != nil || !commandTerminal(got.Execution.Status) {
		t.Fatalf("command = %+v, %v", got, err)
	}
}

func TestLocalFinishIsNeverReportedAsARestart(t *testing.T) {
	d := requireSandbox(t)
	id := localRun(t, d, map[string]any{"name": "a"})
	var wg sync.WaitGroup
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				var got executionResponse
				if err := d.Call("containers_exec_start", map[string]any{"workload_id": id, "argv": []string{"/bin/sh", "-c", "true"}}, &got); err != nil {
					t.Error(err)
					return
				}
				for !commandTerminal(got.Execution.Status) { // no pause: the worst case
					if err := d.Call("containers_exec_get", map[string]any{"execution_id": got.Execution.ID}, &got); err != nil {
						t.Error(err)
						return
					}
				}
				if got.Execution.Status != "succeeded" {
					t.Errorf("true ended as %s (%s)", got.Execution.Status, got.Execution.ErrorCode)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestLocalDestroyRemovesReadOnlyFolders(t *testing.T) {
	d := newLocalDriver(t.TempDir(), sandboxNone, "open")
	id := localRun(t, d, map[string]any{"name": "a"})
	deep := filepath.Join(d.cacheDir(id), "mod", "pkg@v1", "sub")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	_ = os.WriteFile(filepath.Join(deep, "f.go"), []byte("x"), 0o444)
	_ = os.Symlink(outside, filepath.Join(d.cacheDir(id), "mod", "link"))
	_ = os.Chmod(outside, 0o555)
	defer os.Chmod(outside, 0o755)
	for dir := deep; dir != d.cacheDir(id); dir = filepath.Dir(dir) {
		_ = os.Chmod(dir, 0o555)
	}
	if err := d.Call("containers_destroy", map[string]any{"workload_id": id}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.workloadDir(id)); !os.IsNotExist(err) {
		t.Fatal("folder left")
	}
	if info, err := os.Stat(outside); err != nil || info.Mode().Perm() != 0o555 {
		t.Fatalf("a linked folder was changed: %v %v", info, err)
	}
}

func TestLocalStoppedWorkloadStartsNothing(t *testing.T) {
	d := requireSandbox(t)
	id := localRun(t, d, map[string]any{"name": "a"})
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if d.Call("containers_exec_start", map[string]any{"workload_id": id, "argv": []string{"/bin/sleep", "30"}}, nil) != nil {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
	}
	time.Sleep(100 * time.Millisecond)
	if err := d.Call("containers_stop", map[string]any{"workload_id": id}, nil); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if left := d.procsOf(id); len(left) != 0 {
		t.Fatalf("%d commands survived the stop", len(left))
	}
}

func TestCommandOutputKeepsStartAndEnd(t *testing.T) {
	name := filepath.Join(t.TempDir(), "x.log")
	out, err := newCommandOutput(name, 4000)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for i := 0; i < 2000; i++ {
		n, _ := out.Write([]byte(fmt.Sprintf("line %d\n", i)))
		total += n
	}
	_, _ = out.Write([]byte("the error\n"))
	text, cut, err := readOutputTail(name, maxLogReadBytes, out.Dropped())
	if err != nil || !cut || !strings.HasPrefix(text, "line 0\n") || !strings.HasSuffix(text, "line 1999\nthe error\n") || !strings.Contains(text, "bytes of output not kept") {
		t.Fatalf("cut=%v err=%v text=%.40q...%q", cut, err, text, text[max(len(text)-40, 0):])
	}
	if len(text) > 4100 || out.Written() != total+10 {
		t.Fatalf("kept %d of %d", len(text), out.Written())
	}
	if tail, cut, _ := readOutputTail(name, 10, out.Dropped()); tail != "the error\n" || !cut {
		t.Fatalf("tail = %q", tail)
	}
}

func TestLocalExecHistoryIsPruned(t *testing.T) {
	d := newLocalDriver(t.TempDir(), sandboxNone, "open")
	id := localRun(t, d, map[string]any{"name": "a"})
	hex := strings.TrimPrefix(id, localWorkloadPrefix)
	for i := 0; i < 20; i++ {
		state := &localExec{ID: fmt.Sprintf("lex_%s_%016x", hex, i), WorkloadID: id, Status: "succeeded", CreatedAt: fmt.Sprintf("2026-01-01T00:00:%02dZ", i), IdempotencyKey: strconv.Itoa(i)}
		if i == 0 {
			state.Status = "running"
		}
		statePath, logPath, _ := d.execPaths(state.ID)
		_ = writeJSONFile(statePath, state)
		_ = os.WriteFile(logPath, make([]byte, 100), 0o600)
	}
	d.pruneExecs(id, 10, 1<<20)
	if n := len(d.execStates(id)); n != 11 { // 10 finished, and the running one
		t.Fatalf("%d kept", n)
	}
	d.pruneExecs(id, 10, 350)
	if n := len(d.execStates(id)); n != 4 {
		t.Fatalf("%d kept within the size limit", n)
	}
}

func TestLocalListingIsFastAndSurvivesPipes(t *testing.T) {
	d := newLocalDriver(t.TempDir(), sandboxNone, "open")
	id := localRun(t, d, map[string]any{"name": "a"})
	base := d.workspaceDir(id)
	for i := 0; i < 2000; i++ {
		_ = os.WriteFile(filepath.Join(base, fmt.Sprintf("f%04d.go", i)), []byte("12345"), 0o644)
	}
	_ = os.MkdirAll(filepath.Join(base, "src/deep/er"), 0o755)
	_ = os.MkdirAll(filepath.Join(base, "node_modules/x"), 0o755)
	_ = os.Symlink("/etc", filepath.Join(base, "etc"))
	if err := syscall.Mkfifo(filepath.Join(base, "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	list := func(input map[string]any) fileListing {
		t.Helper()
		input["workload_id"] = id
		var out fileListing
		if err := d.Call("local_files_list", input, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	begun := time.Now()
	all := list(map[string]any{"path": ".", "depth": 2, "limit": 5000, "excludes": defaultListExcludes})
	if took := time.Since(begun); took > 2*time.Second {
		t.Fatalf("listing took %s", took)
	}
	kinds := map[string]string{}
	for _, e := range all.Entries {
		kinds[e.Path] = e.Type
	}
	if len(all.Entries) != 2004 || kinds["pipe"] != "other" || kinds["etc"] != "symlink" || kinds["src/deep"] != "dir" || kinds["src/deep/er"] != "" || kinds["node_modules"] != "" || kinds["f0001.go"] != "file" {
		t.Fatalf("%d entries, pipe=%s etc=%s", len(all.Entries), kinds["pipe"], kinds["etc"])
	}
	if some := list(map[string]any{"path": ".", "depth": 1, "limit": 10, "pattern": "*.go"}); len(some.Entries) != 10 || !some.Truncated {
		t.Fatalf("limit: %d %v", len(some.Entries), some.Truncated)
	}
	for _, bad := range []string{"missing", "f0001.go", "etc"} {
		if err := d.Call("local_files_list", map[string]any{"workload_id": id, "path": bad}, nil); err == nil {
			t.Errorf("listed %s", bad)
		}
	}
}

// The container listing uses GNU/busybox stat; a stand-in gives macOS one.
func TestListScriptWithStat(t *testing.T) {
	bin := t.TempDir()
	if err := exec.Command("stat", "-c", "%f", "/").Run(); err != nil {
		script := "#!/bin/sh\nshift 2\nexec /usr/bin/stat -f '%Xp%t%z%t%N' \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, "stat"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "it's a.go"), []byte("12345"), 0o644)
	_ = os.Mkdir(filepath.Join(root, "dir"), 0o755)
	_ = os.Symlink("dir", filepath.Join(root, "link"))
	_ = syscall.Mkfifo(filepath.Join(root, "pipe"), 0o644)
	for _, path := range []string{bin + ":" + os.Getenv("PATH"), os.Getenv("PATH")} {
		argv := listArgv(root, 3, "", nil, 100)
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Env = append(os.Environ(), "PATH="+path)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		got := map[string]string{}
		entries, _ := parseListOutput(string(out), 100)
		for _, e := range entries {
			got[e.Path] = fmt.Sprintf("%s:%d", e.Type, e.Size)
		}
		if got["it's a.go"] != "file:5" || got["dir"] != "dir:0" || got["link"] != "symlink:0" || got["pipe"] != "other:0" {
			t.Fatalf("got %v from %s", got, out)
		}
	}
}

func TestExportRefusesOversizedFoldersEarly(t *testing.T) {
	dir := t.TempDir()
	file, _ := os.Create(filepath.Join(dir, "big"))
	src, _ := os.Open("/dev/urandom")
	buf := make([]byte, 4<<20)
	_, _ = src.Read(buf)
	_, _ = file.Write(buf)
	file.Close()
	src.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := packTarGz(root, ".", 1<<20); err == nil || !strings.Contains(err.Error(), "compressed size limit") {
		t.Fatalf("err = %v", err)
	}
}

func TestWorkloadUpdatesAreNotLost(t *testing.T) {
	d := newLocalDriver(t.TempDir(), sandboxNone, "open")
	id := localRun(t, d, map[string]any{"name": "a"})
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); d.recordPackages(id, []string{fmt.Sprintf("p%02d", i)}, nil) }()
		go func() {
			defer wg.Done()
			_ = d.Call("containers_port_set", map[string]any{"workload_id": id, "container_port": 3000 + i}, nil)
		}()
	}
	wg.Wait()
	wl, err := d.loadWorkload(map[string]any{"workload_id": id})
	if err != nil || len(wl.Packages) != 20 {
		t.Fatalf("%d packages kept, %v", len(wl.Packages), err)
	}
	leftovers, _ := filepath.Glob(filepath.Join(d.workloadDir(id), "*.tmp-*"))
	if len(leftovers) != 0 {
		t.Fatalf("temporary files left: %v", leftovers)
	}
}

func hostPids(t *testing.T, pattern string) []string {
	t.Helper()
	out, _ := exec.Command("pgrep", "-f", pattern).Output()
	return strings.Fields(string(out))
}

func TestLocalCommandsCannotSignalOthers(t *testing.T) {
	d := requireSandbox(t)
	a, b := localRun(t, d, map[string]any{"name": "a"}), localRun(t, d, map[string]any{"name": "b"})
	// Each target is found by a duration no other process uses.
	mark := strconv.Itoa(300000 + os.Getpid())
	startLocal(t, d, b, "exec sleep "+mark)
	pattern := "^sleep " + mark + "$"
	waitFor(t, "the other workspace's process", 5*time.Second, func() bool { return len(hostPids(t, pattern)) > 0 })
	mine := exec.Command("sleep", "60")
	if err := mine.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = mine.Wait(); close(exited) }()
	defer func() { _ = mine.Process.Kill(); <-exited }()

	targets := append(hostPids(t, pattern), strconv.Itoa(mine.Process.Pid))
	for _, pid := range targets {
		localExecWait(t, d, map[string]any{"workload_id": a, "argv": []string{"/bin/sh", "-c", "kill -9 " + pid + "; kill -TERM " + pid}})
	}
	select {
	case <-exited:
		t.Error("killed a process outside every workspace")
	case <-time.After(300 * time.Millisecond):
	}
	if len(hostPids(t, pattern)) == 0 {
		t.Error("killed another workspace's process")
	}
	if e, logs := localExecWait(t, d, map[string]any{"workload_id": a, "argv": []string{"/bin/sh", "-c", "sleep 60 & p=$!; kill -9 $p; wait $p; test $? = 137"}}); e.Status != "succeeded" {
		t.Errorf("a command must be able to stop its own children: %s", logs)
	}
	// Workspaces itself still can: stopping b ends its process.
	if err := d.Call("containers_stop", map[string]any{"workload_id": b}, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "stop to end the process", 10*time.Second, func() bool { return len(hostPids(t, pattern)) == 0 })
}

func TestLocalCommandsCannotReadHiddenHomeFolders(t *testing.T) {
	d := requireSandbox(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	files := []string{".neo/auth.json", ".config/gh/hosts.yml", ".config/other/token", ".ssh/id_test"}
	for _, rel := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(home, rel)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, rel), []byte("hush-42"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	id := localRun(t, d, map[string]any{"name": "a", "env": map[string]string{"HOME": "/workspace/.home"}})
	for _, rel := range files {
		if _, logs := localExecWait(t, d, map[string]any{"workload_id": id, "argv": []string{"/bin/cat", filepath.Join(home, rel)}}); strings.Contains(logs, "hush-42") {
			t.Errorf("~/%s is readable", rel)
		}
	}
	// The workspace's own ~/.config keeps working.
	if e, logs := localExecWait(t, d, map[string]any{"workload_id": id, "argv": []string{"/bin/sh", "-c", `mkdir -p ~/.config/x && echo ok > ~/.config/x/y && cat ~/.config/x/y`}}); e.Status != "succeeded" {
		t.Errorf("own ~/.config: %s", logs)
	}
}

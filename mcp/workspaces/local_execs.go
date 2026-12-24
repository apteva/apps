package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// What is kept of finished commands in each local workload.
const (
	localKeepExecs    = 500
	localKeepLogBytes = 512 << 20
	localPruneEvery   = 25 // command starts between clean-ups
)

func workloadOfExec(execID string) string {
	if m := localExecIDRe.FindStringSubmatch(execID); m != nil {
		return localWorkloadPrefix + m[1]
	}
	return ""
}

func groupAlive(pgid int) bool {
	if err := syscall.Kill(-pgid, 0); err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	return groupHasLiveProcess(pgid)
}

// followBackground keeps a finished command's leftover processes (a server
// started with &) under control: their output still goes to its log, they are
// listed with the workload's processes, and stop and destroy end them.
func (d *localDriver) followBackground(state localExec, statePath string, proc *localProc) {
	for groupAlive(proc.pgid) {
		time.Sleep(500 * time.Millisecond)
	}
	select {
	case <-proc.drained:
	case <-time.After(outputDrainGrace):
	}
	proc.close()
	state.Background = false
	state.OutputBytes, state.OutputDropped = proc.output.Written(), proc.output.Dropped()
	state.OutputTruncated = state.OutputDropped > 0
	d.stateMu.Lock()
	if _, err := os.Stat(statePath); err == nil {
		_ = writeJSONFile(statePath, &state)
	}
	d.stateMu.Unlock()
	d.mu.Lock()
	delete(d.background, state.ID)
	d.mu.Unlock()
}

// procsOf returns the running and background commands of a workload.
func (d *localDriver) procsOf(workloadID string) []*localProc {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []*localProc
	for _, set := range []map[string]*localProc{d.running, d.background} {
		for execID, proc := range set {
			if workloadOfExec(execID) == workloadID {
				out = append(out, proc)
			}
		}
	}
	return out
}

func readExecState(statePath string) (*localExec, error) {
	raw, err := os.ReadFile(statePath)
	if err != nil {
		return nil, err
	}
	var state localExec
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

func (d *localDriver) execStates(workloadID string) []*localExec {
	dir := filepath.Join(d.workloadDir(workloadID), "exec")
	entries, _ := os.ReadDir(dir)
	var out []*localExec
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || workloadOfExec(id) != workloadID {
			continue
		}
		if state, err := readExecState(filepath.Join(dir, entry.Name())); err == nil && state.ID == id {
			out = append(out, state)
		}
	}
	return out
}

// recoverOrphans runs once when the driver opens its root. Commands started
// by an earlier Workspaces process can outlive it; nobody reads their output
// or could stop them any more, so they are ended and marked as lost.
func (d *localDriver) recoverOrphans() {
	entries, _ := os.ReadDir(d.root)
	var processes []localProcess
	listed := false
	for _, entry := range entries {
		id := entry.Name()
		if !localWorkloadIDRe.MatchString(id) {
			continue
		}
		stale := false
		for _, state := range d.execStates(id) {
			unfinished := !commandTerminal(state.Status)
			if !unfinished && !state.Background {
				continue
			}
			stale = true
			if state.PGID > 1 && groupAlive(state.PGID) {
				if !listed {
					processes, _ = listProcesses()
					listed = true
				}
				if isOwnGroup(state, processes, time.Now()) {
					log.Printf("[workspaces] ending processes of command %s left by an earlier run", state.ID)
					endGroup(state.PGID)
				}
			}
			statePath, _, _ := d.execPaths(state.ID)
			state.Background = false
			if unfinished {
				markLost(state)
			}
			_ = writeJSONFile(statePath, state)
		}
		if stale {
			if wl, err := d.loadWorkload(map[string]any{"workload_id": id}); err == nil && wl.UID > 0 {
				killUID(wl.UID)
			}
		}
	}
}

// isOwnGroup guards against a process group number that was given to
// something else since: the group's leader (or, once it exited, its oldest
// member) must have started when the command did.
func isOwnGroup(state *localExec, processes []localProcess, now time.Time) bool {
	started := parseTime(state.StartedAt)
	if started.IsZero() {
		return false
	}
	var oldest time.Time
	leader := false
	for _, p := range processes {
		if p.PGID != state.PGID {
			continue
		}
		at := now.Add(-time.Duration(p.RunningSeconds) * time.Second)
		if p.PID == state.PGID {
			oldest, leader = at, true
			break
		}
		if oldest.IsZero() || at.Before(oldest) {
			oldest = at
		}
	}
	if oldest.IsZero() {
		return false
	}
	window := 3 * time.Second
	if !leader {
		window = 10 * time.Minute
	}
	return !oldest.Before(started.Add(-3*time.Second)) && !oldest.After(started.Add(window))
}

// endGroup asks a process group to stop, then forces it.
func endGroup(pgid int) {
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	deadline := time.Now().Add(localKillGrace)
	for groupAlive(pgid) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func markLost(state *localExec) {
	state.Status, state.ErrorCode = "failed", "runtime_restarted"
	state.Error = "Workspaces restarted while this command was running; its result was lost"
	state.FinishedAt, state.UpdatedAt = nowUTC(), nowUTC()
}

// execKeys returns the workload's idempotency keys, read from disk once.
// Caller holds d.stateMu.
func (d *localDriver) execKeys(workloadID string) map[string]string {
	keys := d.keys[workloadID]
	if keys == nil {
		keys = map[string]string{}
		for _, state := range d.execStates(workloadID) {
			if state.IdempotencyKey != "" {
				keys[state.IdempotencyKey] = state.ID
			}
		}
		d.keys[workloadID] = keys
	}
	return keys
}

// pruneExecs removes the oldest finished commands beyond the limits above.
func (d *localDriver) pruneExecs(workloadID string, keep int, keepBytes int64) {
	states := d.execStates(workloadID)
	sort.SliceStable(states, func(i, j int) bool { return states[i].CreatedAt > states[j].CreatedAt })
	var kept int
	var size int64
	for _, state := range states {
		if !commandTerminal(state.Status) || state.Background {
			continue
		}
		statePath, logPath, err := d.execPaths(state.ID)
		if err != nil {
			continue
		}
		kept++
		for _, suffix := range []string{"", outputNewSuffix, outputOldSuffix} {
			if info, err := os.Stat(logPath + suffix); err == nil {
				size += info.Size()
			}
		}
		if kept <= keep && size <= keepBytes {
			continue
		}
		removeOutput(logPath)
		_ = os.Remove(statePath)
		d.stateMu.Lock()
		if state.IdempotencyKey != "" {
			delete(d.execKeys(workloadID), state.IdempotencyKey)
		}
		d.stateMu.Unlock()
	}
}

// removeTree deletes dir. Some tools leave read-only folders behind (Go's
// module cache), whose contents only their owner's write bit protects.
func removeTree(dir string) error {
	// Any error: RemoveAll reports a link in a read-only folder as something
	// other than a permission error.
	err := os.RemoveAll(dir)
	if err == nil {
		return nil
	}
	root, openErr := os.OpenRoot(dir)
	if openErr != nil {
		return err
	}
	var open func(rel string)
	open = func(rel string) {
		_ = root.Chmod(rel, 0o700)
		folder, err := root.Open(rel)
		if err != nil {
			return
		}
		entries, _ := folder.ReadDir(-1)
		folder.Close()
		for _, entry := range entries {
			if entry.IsDir() {
				open(filepath.Join(rel, entry.Name()))
			}
		}
	}
	open(".")
	root.Close()
	return os.RemoveAll(dir)
}

// listFiles is workspace_file_list for local workspaces. It reads the folder
// directly: starting a process for every file made a large folder take many
// seconds, and a named pipe made it hang.
func (d *localDriver) listFiles(input map[string]any) (any, error) {
	wl, err := d.loadWorkload(input)
	if err != nil {
		return nil, err
	}
	rel, err := cleanVolumePath(stringIn(input, "path"))
	if err != nil {
		return nil, err
	}
	var excludes []string
	if err := remarshal(input["excludes"], &excludes); err != nil {
		return nil, err
	}
	depth, limit, pattern := intIn(input, "depth", 3), intIn(input, "limit", defaultListLimit), stringIn(input, "pattern")
	base, err := os.OpenRoot(d.workspaceDir(wl.ID))
	if err != nil {
		return nil, err
	}
	defer base.Close()
	info, err := base.Stat(filepath.FromSlash(rel))
	if err != nil {
		return nil, errors.New("path not found")
	}
	if !info.IsDir() {
		return nil, errors.New("path is not a directory; use workspace_file_read")
	}
	root, err := base.OpenRoot(filepath.FromSlash(rel))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	entries := []listedEntry{}
	truncated := false
	err = fs.WalkDir(root.FS(), ".", func(current string, entry fs.DirEntry, err error) error {
		if current == "." {
			return err
		}
		if err != nil {
			return fs.SkipDir // unreadable or just removed
		}
		skip := error(nil)
		if entry.IsDir() && strings.Count(current, "/")+1 >= depth {
			skip = fs.SkipDir
		}
		for _, name := range excludes {
			if globMatch(name, entry.Name()) {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
		}
		if pattern != "" && !globMatch(pattern, entry.Name()) {
			return skip
		}
		if len(entries) == limit {
			truncated = true
			return fs.SkipAll
		}
		item := listedEntry{Path: current, Type: "other"}
		switch {
		case entry.IsDir():
			item.Type = "dir"
		case entry.Type()&fs.ModeSymlink != 0:
			item.Type = "symlink"
		case entry.Type().IsRegular():
			item.Type = "file"
			if info, err := entry.Info(); err == nil {
				item.Size = info.Size()
			}
		}
		entries = append(entries, item)
		return skip
	})
	if err != nil {
		return nil, err
	}
	return fileListing{Entries: entries, Truncated: truncated}, nil
}

type fileListing struct {
	Entries   []listedEntry `json:"entries"`
	Truncated bool          `json:"truncated"`
}

// globMatch matches one name the way find -name does; a malformed pattern
// matches only itself.
func globMatch(pattern, name string) bool {
	ok, err := path.Match(strings.ReplaceAll(pattern, "[!", "[^"), name)
	if err != nil {
		return pattern == name
	}
	return ok
}

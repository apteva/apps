package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var simulatorUDID = regexp.MustCompile("(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

// Match only the per-device Unix socket companion started by the IDB CLI.
// Leave standalone servers, other users and physical devices alone.
func companionPIDs(rows, udid string) []int {
	if !simulatorUDID.MatchString(udid) {
		return nil
	}
	var pids []int
	for _, row := range strings.Split(rows, "\n") {
		f := strings.Fields(row)
		if len(f) != 9 || f[0] != strconv.Itoa(os.Geteuid()) || filepath.Base(f[2]) != "idb_companion" ||
			f[3] != "--udid" || !strings.EqualFold(f[4], udid) || f[5] != "--grpc-domain-sock" ||
			!strings.EqualFold(f[6], "/tmp/idb/"+udid+"_companion.sock") || f[7] != "--only" || f[8] != "simulator" {
			continue
		}
		if pid, err := strconv.Atoi(f[1]); err == nil && pid > 1 {
			pids = append(pids, pid)
		}
	}
	return pids
}

func findCompanions(udid string) ([]int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "/bin/ps", "-Aww", "-o", "uid=,pid=,command=").Output()
	if err != nil {
		return nil, err
	}
	var verified []int
	for _, pid := range companionPIDs(string(output), udid) {
		// On macOS comm is truncated unless it's the final column.
		comm, err := exec.CommandContext(ctx, "/bin/ps", "-ww", "-p", strconv.Itoa(pid), "-o", "comm=").Output()
		if err == nil && filepath.Base(strings.TrimSpace(string(comm))) == "idb_companion" {
			verified = append(verified, pid)
		}
	}
	return verified, ctx.Err()
}

func stopCompanions(udid string) error {
	pids, err := findCompanions(udid)
	if err != nil || len(pids) == 0 {
		return err
	}
	for _, pid := range pids {
		if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && err != syscall.ESRCH {
			return err
		}
	}
	// Recheck identity after the grace period before escalating.
	time.Sleep(time.Second)
	remaining, err := findCompanions(udid)
	if err != nil {
		return err
	}
	for _, pid := range remaining {
		for _, original := range pids {
			if pid == original {
				if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
					return fmt.Errorf("stop companion: %w", err)
				}
			}
		}
	}
	return nil
}

// Terminating the companion removes its socket but IDB retains its entry
// across boots. Ask IDB to forget only this UDID under its own state lock.
// Never use the global "idb kill" or rewrite shared state ourselves.
func cleanupCompanion(id string) error {
	if !simulatorUDID.MatchString(id) {
		return nil
	}
	if err := stopCompanions(id); err != nil {
		return err
	}
	path, err := exec.LookPath("idb")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, path, "disconnect", id).Run()
}

func (a *App) stopIOSDevice(id string) error {
	a.iosInputs.stop(id)
	if err := shutdownIOSSim(id); err != nil {
		return err
	}
	if a.idle.settings().CleanupIDB {
		if err := cleanupCompanion(id); err != nil {
			log.Printf("IDB companion cleanup for %s failed: %v", id, err)
		}
	}
	return nil
}

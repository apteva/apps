//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
)

// Instances launches system services as root with non-traversable parent
// directories. Expose only this installation's data inside a private mount
// namespace, then run the worker and sandboxed Chrome as an unprivileged uid.
// No changes to host mount points, accounts, or permissions on parent folders.
func isolate() error {
	if os.Geteuid() != 0 {
		return nil
	}
	if len(os.Args) == 2 && os.Args[1] == "--worker-namespace" {
		if err := syscall.Setgroups([]int{}); err != nil {
			return err
		}
		if err := syscall.Setgid(65534); err != nil {
			return err
		}
		if err := syscall.Setuid(65534); err != nil {
			return err
		}
		return nil
	}
	root := os.Getenv("APTEVA_DATA_DIR")
	if !filepath.IsAbs(root) || filepath.Clean(root) == "/" {
		return errors.New("a private absolute APTEVA_DATA_DIR is required for root services")
	}
	dir := filepath.Join(root, "browser")
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return errors.New("invalid worker data directory")
	}
	if err := os.Chown(dir, 65534, 65534); err != nil {
		return err
	}
	runtime.LockOSThread()
	if err := syscall.Unshare(syscall.CLONE_NEWNS); err != nil {
		return err
	}
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return err
	}
	if err := syscall.Mount(dir, "/mnt", "", syscall.MS_BIND, ""); err != nil {
		return err
	}
	if err := os.Chdir("/mnt"); err != nil {
		return err
	}
	os.Setenv("APTEVA_DATA_DIR", "/mnt")
	os.Setenv("HOME", "/mnt")
	return syscall.Exec("/proc/self/exe", []string{"computer-browser", "--worker-namespace"}, os.Environ())
}

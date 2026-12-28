//go:build darwin || linux

package main

import "golang.org/x/sys/unix"

// diskFree is the space left for files in dir. A variable for tests.
var diskFree = func(dir string) (uint64, bool) {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil {
		return 0, false
	}
	return uint64(st.Bavail) * uint64(st.Bsize), true
}

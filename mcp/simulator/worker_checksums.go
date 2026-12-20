//go:build !simulator_worker

package main

import (
	_ "embed"
	"strings"
)

// Exclude the pins from worker builds so the binaries never hash themselves.
//
//go:embed workers.sha256
var releaseChecksums string

func init() {
	for _, line := range strings.Split(releaseChecksums, "\n") {
		if fields := strings.Fields(line); len(fields) == 2 {
			workerHashes[fields[1]] = fields[0]
		}
	}
}

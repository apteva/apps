//go:build !deploy_runner

package main

import (
	_ "embed"
	"strings"
)

// Excluded when cross-compiling the release assets to avoid self hashing.
//
//go:embed runners.sha256
var instanceRunnerPins string

func init() {
	for _, line := range strings.Split(instanceRunnerPins, "\n") {
		if fields := strings.Fields(line); len(fields) == 2 {
			instanceRunnerHashes[fields[1]] = fields[0]
		}
	}
}

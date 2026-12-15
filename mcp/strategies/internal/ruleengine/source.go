package ruleengine

import (
	"embed"
	sim "github.com/apteva/apps/mcp/strategies/internal/backtest"
	"strings"
)

//go:embed schema.go market.go runtime.go schedule.go multi.go portfolio*.go generated_*.go
var sourceFiles embed.FS

func SourceHash() string {
	files := map[string]string{}
	entries, _ := sourceFiles.ReadDir(".")
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, _ := sourceFiles.ReadFile(name)
		files[name] = string(raw)
	}
	return sim.Hash(files)
}

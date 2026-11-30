package main

import (
	"github.com/apteva/apps/mcp/database/enginehost/engine"
	"github.com/apteva/apps/mcp/database/enginehost/hosting"
)

func managerOptions(config map[string]string, getenv func(string) string) (engine.ManagerOptions, error) {
	return hosting.ManagerOptions(config, getenv)
}

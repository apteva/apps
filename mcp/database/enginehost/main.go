// Command enginehost is Database's engine component: the Database engine in
// its own process, which the platform can place on any machine. Database
// (the parent) declares it under components and is its only caller.
package main

import (
	_ "embed"

	sdk "github.com/apteva/app-sdk"
	"github.com/apteva/apps/mcp/database/enginehost/hosting"
)

//go:embed apteva.yaml
var manifestYAML []byte

func main() { sdk.Run(&hosting.EngineApp{ManifestYAML: manifestYAML}) }

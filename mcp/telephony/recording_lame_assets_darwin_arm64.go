package main

import "embed"

//go:embed native/lame/assets/darwin-arm64.gz
var lameAssets embed.FS

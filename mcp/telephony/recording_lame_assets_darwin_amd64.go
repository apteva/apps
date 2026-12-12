package main

import "embed"

//go:embed native/lame/assets/darwin-amd64.gz
var lameAssets embed.FS

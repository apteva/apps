package main

import "embed"

//go:embed native/lame/assets/linux-arm64-*.gz
var lameAssets embed.FS

package main

import "embed"

//go:embed native/lame/assets/linux-amd64-*.gz
var lameAssets embed.FS

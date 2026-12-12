//go:build !((linux || darwin) && (amd64 || arm64))

package main

import (
	"embed"
	"errors"
)

var lameAssets embed.FS

func nativeMP3Encoder(info wavPCMInfo) (*mp3Encoder, error) {
	return nil, errors.New("unsupported native LAME platform")
}

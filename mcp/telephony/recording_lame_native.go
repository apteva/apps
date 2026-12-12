//go:build (linux || darwin) && (amd64 || arm64)

package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
)

//go:embed native/lame/manifest.json
var lameManifest []byte

//go:embed native/lame/COPYING
var lameLicense []byte

// Load only the verified bundled library. Keep its handle until process exit.
// Each conversion owns a separate lame_t, including in concurrent tests.
type lameAPI struct {
	init                                                              func() uintptr
	close                                                             func(uintptr) int32
	channels, inputRate, outputRate, bitrate, mode, quality, writeTag func(uintptr, int32) int32
	initParams                                                        func(uintptr) int32
	mono                                                              func(uintptr, []byte, []byte, int32, []byte, int32) int32
	stereo                                                            func(uintptr, []byte, int32, []byte, int32) int32
	flush                                                             func(uintptr, []byte, int32) int32
	tag                                                               func(uintptr, []byte, uintptr) uintptr
}

var loadLAME = sync.OnceValues(func() (lib *lameAPI, err error) {
	var m rtcOpusBundle
	if json.Unmarshal(lameManifest, &m) != nil || m.Schema != "telephony-lame/v1" || m.Version != "3.100" {
		return nil, errors.New("invalid LAME manifest")
	}
	name := "libmp3lame.so.0"
	if runtime.GOOS == "darwin" {
		name = "libmp3lame.0.dylib"
	}
	path, _, err := prepareCodecBundle(rtcOpusCacheRoot(), rtcOpusPlatform(), m, lameAssets, "lame", name, lameLicense)
	if err != nil {
		return nil, err
	}
	h, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	defer func() {
		if v := recover(); v != nil {
			_ = purego.Dlclose(h)
			lib = nil
			err = fmt.Errorf("LAME binding: %v", v)
		}
	}()
	lib = &lameAPI{}
	for symbol, fn := range map[string]any{
		"init": &lib.init, "close": &lib.close, "set_num_channels": &lib.channels,
		"set_in_samplerate": &lib.inputRate, "set_out_samplerate": &lib.outputRate, "set_brate": &lib.bitrate,
		"set_mode": &lib.mode, "set_quality": &lib.quality, "set_bWriteVbrTag": &lib.writeTag,
		"init_params": &lib.initParams, "encode_buffer": &lib.mono, "encode_buffer_interleaved": &lib.stereo,
		"encode_flush": &lib.flush, "get_lametag_frame": &lib.tag,
	} {
		purego.RegisterLibFunc(fn, h, "lame_"+symbol)
	}
	return lib, nil
})

func nativeMP3Encoder(info wavPCMInfo) (*mp3Encoder, error) {
	lib, err := loadLAME()
	if err != nil {
		return nil, err
	}
	handle := lib.init()
	if handle == 0 {
		return nil, errors.New("LAME initialization failed")
	}
	mode := int32(0) // STEREO, preserving distinct caller and agent tracks
	if info.Channels == 1 {
		mode = 3
	}
	rate := int32(info.SampleRate)
	if lib.channels(handle, int32(info.Channels)) < 0 || lib.inputRate(handle, rate) < 0 || lib.outputRate(handle, max(16000, rate)) < 0 || lib.bitrate(handle, 128) < 0 || lib.mode(handle, mode) < 0 || lib.quality(handle, 5) < 0 || lib.writeTag(handle, 1) < 0 || lib.initParams(handle) < 0 {
		lib.close(handle)
		return nil, errors.New("LAME rejected recording settings")
	}
	out := make([]byte, 65536)
	e := &mp3Encoder{output: out, close: func() { lib.close(handle) }}
	e.encode = func(pcm []byte) (int32, error) {
		frames := int32(len(pcm) / (2 * info.Channels))
		if info.Channels == 1 {
			return lib.mono(handle, pcm, pcm, frames, out, int32(len(out))), nil
		}
		return lib.stereo(handle, pcm, frames, out, int32(len(out))), nil
	}
	e.finish = func() (int32, error) { return lib.flush(handle, out, int32(len(out))), nil }
	e.tag = func() (int32, error) { return int32(lib.tag(handle, out, uintptr(len(out)))), nil }
	return e, nil
}

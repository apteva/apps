package main

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"runtime"
	"sync"

	mp3 "github.com/hajimehoshi/go-mp3"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

// LAME is bundled as a WASI reactor: no host library, network, filesystem access
// or runtime download. Each conversion has isolated memory, and normally runs in
// its own low-priority process (recording_mp3_worker.go).
//
//go:embed native/lame/encoder.wasm.gz
var recordingMP3WASM []byte

var recordingMP3Runtime struct {
	sync.Once
	runtime  wazero.Runtime
	compiled wazero.CompiledModule
	err      error
}

func recordingPlaybackFormat(r *recordingRow) string {
	if r.StorageStatus == "stored" && r.StorageFileID > 0 && r.StorageFormat != "" {
		return r.StorageFormat
	}
	return r.Format
}

// Only our own converted MP3 is known to use the decoder-compatible MPEG
// profile. Keep legacy/provider MP3 original-only (it can be MPEG-2.5).
func recordingSupportsVariants(r *recordingRow) bool {
	format := recordingPlaybackFormat(r)
	return format == "wav" || (format == "mp3" && r.Format == "wav" && r.StorageFormat == "mp3" && r.StorageStatus == "stored" && r.StorageFileID > 0)
}

func prepareRecordingStorage(ctx context.Context, path, sourceFormat, targetFormat string, channels int) (string, string, error) {
	if targetFormat == "" {
		targetFormat = "mp3"
	}
	if sourceFormat == targetFormat {
		return path, sourceFormat, nil
	}
	if sourceFormat == "wav" && targetFormat == "mp3" {
		out, err := encodeRecordingMP3(ctx, path, channels)
		return out, "mp3", err
	}
	if sourceFormat == "mp3" && targetFormat == "wav" {
		out, err := decodeRecordingMP3(ctx, path, channels)
		return out, "wav", err
	}
	return "", "", fmt.Errorf("unsupported recording conversion: %s to %s", sourceFormat, targetFormat)
}

func initRecordingMP3() {
	r := &recordingMP3Runtime
	r.runtime = wazero.NewRuntimeWithConfig(context.Background(), wazero.NewRuntimeConfig().WithMemoryLimitPages(512).WithCloseOnContextDone(true))
	if _, r.err = wasi_snapshot_preview1.Instantiate(context.Background(), r.runtime); r.err != nil {
		return
	}
	zip, err := gzip.NewReader(bytes.NewReader(recordingMP3WASM))
	if err != nil {
		r.err = err
		return
	}
	defer zip.Close()
	code, err := io.ReadAll(io.LimitReader(zip, 2<<20))
	if err != nil {
		r.err = err
		return
	}
	r.compiled, r.err = r.runtime.CompileModule(context.Background(), code)
}

func encodeRecordingMP3(ctx context.Context, path string, expectedChannels ...int) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	channels := 0
	if len(expectedChannels) > 0 {
		channels = expectedChannels[0]
	}
	dest, err := newRecordingTemporaryFile("telephony-storage-*.mp3")
	if err != nil {
		return "", err
	}
	dest.Close()
	good := false
	defer func() {
		if !good {
			os.Remove(dest.Name())
		}
	}()
	limit := recordingDownloadLimit(ctx)
	recordingStage(ctx, "encoding", dest.Name(), "")
	err = convertRecordingMP3InWorker(ctx, path, dest.Name(), channels, limit)
	if errors.Is(err, errRecordingMP3WorkerUnavailable) {
		log.Printf("recording conversion runs in the Telephony process: %v", err)
		recordingStage(ctx, "encoding", dest.Name(), "wasm")
		_, err = convertRecordingMP3(ctx, path, dest.Name(), channels, limit)
	}
	if err != nil {
		return "", err
	}
	good = true
	return dest.Name(), nil
}

// A goroutine inside LAME cannot be preempted, so each call stops at about one
// MP3 frame of input, and the loop yields between calls. Short calls alone do not
// help: without the yield the next call starts before other goroutines get a turn.
func recordingMP3BatchSamples(sampleRate int) int {
	switch {
	case sampleRate < 16000: // encoded at 16 kHz, so a frame is under 288 input samples
		return 288
	case sampleRate < 32000:
		return 576
	}
	return 1152
}

type mp3Encoder struct {
	output      []byte
	encode      func([]byte) (int32, error)
	finish, tag func() (int32, error)
	close       func()
}

func portableMP3Encoder(ctx context.Context, info wavPCMInfo) (encoder *mp3Encoder, err error) {
	recordingMP3Runtime.Do(initRecordingMP3)
	if recordingMP3Runtime.err != nil {
		return nil, recordingMP3Runtime.err
	}
	module, err := recordingMP3Runtime.runtime.InstantiateModule(ctx, recordingMP3Runtime.compiled, wazero.NewModuleConfig().WithName("").WithStartFunctions("_initialize"))
	if err != nil {
		return nil, err
	}
	defer func() {
		if encoder == nil {
			module.Close(context.Background())
		}
	}()
	call := func(name string, args ...uint64) (int32, error) {
		result, err := module.ExportedFunction(name).Call(ctx, args...)
		if err != nil {
			return 0, err
		}
		n := int32(result[0])
		if n < 0 {
			return 0, fmt.Errorf("MP3 encoder %s failed (%d)", name, n)
		}
		return n, nil
	}
	if _, err = call("start", uint64(info.SampleRate), uint64(info.Channels)); err != nil {
		return nil, err
	}
	in, err := call("input_ptr")
	if err != nil {
		return nil, err
	}
	out, err := call("output_ptr")
	if err != nil {
		return nil, err
	}

	encoder = &mp3Encoder{close: func() { module.Close(context.Background()) }}
	invoke := func(name string, args ...uint64) (int32, error) {
		n, err := call(name, args...)
		if err != nil {
			return 0, err
		}
		data, ok := module.Memory().Read(uint32(out), uint32(n))
		if !ok {
			return 0, errors.New("invalid MP3 output")
		}
		encoder.output = data
		return n, nil
	}
	encoder.encode = func(pcm []byte) (int32, error) {
		if !module.Memory().Write(uint32(in), pcm) {
			return 0, errors.New("invalid MP3 input")
		}
		return invoke("encode", uint64(len(pcm)/(info.Channels*2)), uint64(info.Channels))
	}
	encoder.finish = func() (int32, error) { return invoke("finish") }
	encoder.tag = func() (int32, error) { return invoke("tag") }
	return encoder, nil
}

type mp3Factory func(wavPCMInfo) (*mp3Encoder, error)

func convertRecordingMP3(ctx context.Context, sourcePath, destPath string, expectedChannels int, limit int64) (int64, error) {
	return convertMP3With(ctx, sourcePath, destPath, expectedChannels, limit, nil)
}

// Native code is only enabled inside the isolated worker. If loading or
// initialization fails, use WASM before writing any bytes.
func convertMP3With(ctx context.Context, sourcePath, destPath string, expectedChannels int, limit int64, factory mp3Factory) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	source, err := os.Open(sourcePath)
	if err != nil {
		return 0, err
	}
	defer source.Close()
	info, err := inspectPCM16WAV(source)
	if err != nil {
		return 0, err
	}
	if expectedChannels > 0 && info.Channels != expectedChannels {
		return 0, errors.New("recording channel metadata does not match source WAV; original retained")
	}
	stat, err := source.Stat()
	if err != nil {
		return 0, err
	}
	if info.DataOffset+info.DataSize > stat.Size() {
		return 0, io.ErrUnexpectedEOF
	}

	// Estimate both tracks independently. Rewind for the streaming pass shared
	// by native LAME and the portable encoder. Never sum the two channels.
	var gains []float64
	if info.Channels == 2 {
		gains, err = recordingChannelGains(source, info, ctx)
		if err != nil {
			return 0, err
		}
		if _, err = source.Seek(info.DataOffset, io.SeekStart); err != nil {
			return 0, err
		}
	}
	var encoder *mp3Encoder
	if factory != nil {
		encoder, err = factory(info)
	}
	native := encoder != nil && err == nil
	if !native {
		encoder, err = portableMP3Encoder(ctx, info)
	}
	if err != nil {
		return 0, err
	}
	defer encoder.close()
	dest, err := os.OpenFile(destPath, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return 0, err
	}
	defer dest.Close()
	var written int64
	write := func(n int32) error {
		if n < 0 || n > 65536 || int(n) > len(encoder.output) {
			return errors.New("MP3 encoder output exceeds buffer")
		}
		written += int64(n)
		if written > limit {
			return &recordingSizeLimitError{limit}
		}
		_, err := dest.Write(encoder.output[:n])
		return err
	}
	batch := recordingMP3BatchSamples(info.SampleRate)
	if native {
		batch *= 8
	}
	buffer := make([]byte, batch*info.Channels*2)
	for remaining := info.DataSize; remaining > 0; {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		n := min(int64(len(buffer)), remaining)
		if _, err := io.ReadFull(source, buffer[:n]); err != nil {
			return 0, err
		}
		if gains != nil {
			if n%4 != 0 {
				return 0, io.ErrUnexpectedEOF
			}
			for i := 0; i < int(n); i += 2 {
				sample := int16(binary.LittleEndian.Uint16(buffer[i:]))
				binary.LittleEndian.PutUint16(buffer[i:], uint16(compressRecordingSample(float64(sample)*gains[(i/2)%2])))
			}
		}
		produced, err := encoder.encode(buffer[:n])
		if err != nil {
			return 0, err
		}
		if err := write(produced); err != nil {
			return 0, err
		}
		remaining -= n
		runtime.Gosched()
	}
	n, err := encoder.finish()
	if err != nil {
		return 0, err
	}
	if err := write(n); err != nil {
		return 0, err
	}
	// Replace the reserved first frame with LAME's final duration/seek/delay tag.
	n, err = encoder.tag()
	if err != nil {
		return 0, err
	}
	if n > 0 {
		if int64(n) > written {
			return 0, errors.New("invalid MP3 seek tag")
		}
		if _, err := dest.Seek(0, io.SeekStart); err != nil {
			return 0, err
		}
		written -= int64(n) // tag replaces bytes; it does not grow the file
		if err := write(n); err != nil {
			return 0, err
		}
	}
	if err := dest.Sync(); err != nil {
		return 0, err
	}
	end, err := dest.Stat()
	if err != nil {
		return 0, err
	}
	if err := dest.Close(); err != nil {
		return 0, err
	}
	return end.Size(), nil
}

// Decode incrementally to disk, retaining left/right identity. go-mp3 always
// produces stereo PCM; collapse its duplicated mono only for mono recordings.
// Expanded files have an independent 2 GiB ceiling, since
// the compressed Storage limit is not a limit on decoded PCM size.
const maxDecodedRecordingBytes int64 = 2 << 30

func decodeRecordingMP3(ctx context.Context, path string, channels int) (string, error) {
	if channels != 1 && channels != 2 {
		return "", errors.New("recording channel count unavailable")
	}
	source, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer source.Close()
	decoder, err := mp3.NewDecoder(&localRecordingContextReader{ctx, source})
	if err != nil {
		return "", err
	}
	dest, err := newRecordingTemporaryFile("telephony-decoded-*.wav")
	if err != nil {
		return "", err
	}
	good := false
	defer func() {
		dest.Close()
		if !good {
			os.Remove(dest.Name())
		}
	}()
	if _, err := dest.Write(make([]byte, 44)); err != nil {
		return "", err
	}
	buffer := make([]byte, 64<<10)
	var size int64
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, readErr := io.ReadFull(decoder, buffer)
		if n%4 != 0 {
			return "", errors.New("incomplete decoded MP3 frame")
		}
		if channels == 1 {
			for i := 0; i < n/4; i++ {
				copy(buffer[i*2:i*2+2], buffer[i*4:i*4+2])
			}
			n /= 2
		}
		size += int64(n)
		if size > maxDecodedRecordingBytes {
			return "", &recordingSizeLimitError{maxDecodedRecordingBytes}
		}
		if _, err := dest.Write(buffer[:n]); err != nil {
			return "", err
		}
		if readErr == io.EOF || readErr == io.ErrUnexpectedEOF {
			break
		}
		if readErr != nil {
			return "", readErr
		}
	}
	if size == 0 {
		return "", errors.New("empty MP3 recording")
	}
	if _, err := dest.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	if channels == 2 {
		err = writeDualLocalWAVHeader(dest, decoder.SampleRate(), size)
	} else {
		err = writeMonoWAVHeader(dest, decoder.SampleRate(), size)
	}
	if err != nil {
		return "", err
	}
	if err = dest.Close(); err != nil {
		return "", err
	}
	good = true
	return dest.Name(), nil
}

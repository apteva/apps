# Telephony 0.38.0

## Recordings

- New MP3 imports use bundled LAME in a low-priority worker on macOS and Linux, including glibc and musl, on arm64 and amd64. WebAssembly handles unavailable native codecs. No codec installation is needed.
- Imports take the next eligible recording immediately within a bounded turn. Up to two jobs can run on idle hosts with at least three Go processors. While a call or recording is active, new work is limited to one lane. In-flight jobs can finish. Operator workload limits still apply.
- Open **Calls → Recording queue** to see pending, processing and failed counts, active stages and estimated encoding progress. Times, encoder and attempt counts cover the current process lifetime. Queue polling runs only while the panel is open and visible.
- Stored MP3s play directly by default. Balanced, Caller and Agent remain available for supported recordings. They share decoded audio for up to two minutes within a 768 MiB disk cache. Large files can require another decode.

## Compatibility and checks

Existing recordings and WAV settings remain unchanged. MP3 stays at 128 kbps with separate stereo tracks for dual-channel recordings. Moving a recording still requires verified storage before source deletion. No database migration is needed. The app uses SDK v0.130.0.

Local tests cover mono and stereo round trips, channel separation, fallback, cancellation, backlog processing, project isolation, storage verification, track reuse and browser playback. On an Apple Silicon test host a five-minute dual-channel speech sample encoded in 1.21–1.49 seconds versus 16.52–16.74 seconds previously. These timings exclude upload and network time.

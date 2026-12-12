# Recording MP3 encoder

LAME 3.100, LGPL-2.0-or-later (see COPYING). Unmodified upstream source is
included in lame-3.100.tar.gz; the small Telephony ABI is in encoder.c.
Source: https://downloads.sourceforge.net/project/lame/lame/3.100/lame-3.100.tar.gz
SHA-256: ddfe36cab873794038ae2c1210557ad34857a4b6bdc515785d1da9e175b1da1e

Telephony embeds per-architecture shared libraries and verifies their hashes
before loading them in the low-priority conversion worker. The worker uses
the bundled WebAssembly encoder if native initialization fails. No system
LAME installation is required.

To rebuild native libraries on macOS, install Xcode command line tools, Zig,
make and Bun, then run `bun native/lame/build-native.ts` from the app root.
To replace LAME, update the source archive and its checksum in the script,
regenerate the assets and manifest, and rebuild Telephony with Go. The
libraries are dynamically linked. The source and license accompany the app.

To rebuild the portable module from this directory, run
`WASI_SDK_PATH=/absolute/path/to/wasi-sdk-34 ./build.sh` and rebuild Telephony.
Wazero runs a 32 MiB-limited module with cancellation and bounded PCM blocks.

MP3 is 128 kbps CBR, separate stereo channels (not forced mono/joint stereo),
quality 5, with a LAME duration/seek/encoder-delay tag. MP3 is lossy and has codec
padding; keep WAV storage if exact source samples are required. Mono remains mono.

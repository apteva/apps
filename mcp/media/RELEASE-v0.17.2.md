# Media v0.17.2

Gigs can queue accepted worker uploads for indexing. Media checks the project,
file ID, upload source and SHA-256 against Storage and checks queued files
again before processing. Automatic discovery still skips hidden folders.

Update Media before connecting Gigs 0.7.0. Use the same Storage installation
for both apps. The existing Media settings control transcription and descriptions.

## Verification

The delivery tests cover checksum mismatch, project isolation, repeated
requests and hidden-folder discovery. The manifest checks, build and vet pass.
The pre-existing TestReelHEVCAndSilentSourceTimeline failure reproduces on
both 0.17.1 and 0.17.2 with FFmpeg 9.0.2. The resulting video stream lasts
1.500 seconds for a requested 1.516 seconds. This release leaves reel
rendering unchanged.

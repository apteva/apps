#!/usr/bin/env bash
# Build from mcp/simulator. Copy the resulting workers.sha256 here before tagging.
set -euo pipefail
out=${1:?pass an output directory}
mkdir -p "$out"
export GOWORK=off CGO_ENABLED=0 GOTOOLCHAIN=go1.26.8
: > "$out/workers.sha256"
for target in darwin-arm64 darwin-amd64 linux-amd64 linux-arm64; do
  name=simulator-$target
  GOOS=${target%-*} GOARCH=${target#*-} go build -mod=readonly -tags simulator_worker \
    -trimpath -buildvcs=false -ldflags="-s -w -buildid=" -o "$out/$name" .
  (cd "$out" && shasum -a 256 "$name") >> "$out/workers.sha256"
done

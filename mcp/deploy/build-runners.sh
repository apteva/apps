#!/bin/sh
# Run from mcp/deploy before tagging. Attach all four binaries to the release.
set -eu
out=${1:?pass an output directory}
mkdir -p "$out"
export CGO_ENABLED=0 GOWORK=off
for os in darwin linux; do
 for arch in arm64 amd64; do
  GOOS=$os GOARCH=$arch go build -trimpath -buildvcs=false -tags deploy_runner -ldflags="-s -w" -o "$out/deploy-$os-$arch" .
 done
done
(cd "$out" && shasum -a 256 deploy-darwin-amd64 deploy-darwin-arm64 deploy-linux-amd64 deploy-linux-arm64) > runners.sha256

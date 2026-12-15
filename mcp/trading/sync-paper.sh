#!/bin/sh
# Keep the forecasting simulator byte-identical to Trading's pure paper
# execution kernel. Each sidecar must also build in a standalone checkout.
set -eu
cd "$(dirname "$0")"
for f in hedge paper_types paper_protocol; do
  target="../strategies/internal/ruleengine/generated_$f.go"
  { echo '// Code generated from Trading by sync-paper.sh. DO NOT EDIT.'
    sed '1s/package main/package ruleengine/' "$f.go"
  } > "$target"
done

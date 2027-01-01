#!/usr/bin/env bash
set -euo pipefail

mkdir -p dist
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build \
  -trimpath \
  -ldflags="-s -w" \
  -o dist/cardputer-orca-bot \
  ./cmd/cardputer-orca-bot

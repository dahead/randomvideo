#!/usr/bin/env bash
# Build the rv binary for Linux/amd64 into dist/linux-amd64/rv.
# Standalone: works regardless of the cwd it was invoked from.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT_DIR="$REPO_ROOT/dist/linux-amd64"
OUT_BIN="$OUT_DIR/rv"

mkdir -p "$OUT_DIR"

cd "$REPO_ROOT"

GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
    go build \
        -trimpath \
        -ldflags "-s -w" \
        -o "$OUT_BIN" \
        .

echo "built: $OUT_BIN ($(du -h "$OUT_BIN" | cut -f1))"

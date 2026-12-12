#!/usr/bin/env bash
# Copy fork/ondemand into the pinned rclone checkout (no build). Used by test runs.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SRC="$ROOT/.tools/rclone-v1.76.1"
rm -rf "$SRC/cmd/ondemand" "$SRC/pcsrclone"
cp -r "$ROOT/fork/ondemand" "$SRC/cmd/ondemand"
rm -rf "$SRC/cmd/ondemand/internal/cfapi/internal/gen"
cp -r "$ROOT/fork/pcsrclone" "$SRC/pcsrclone"

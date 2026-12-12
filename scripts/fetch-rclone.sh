#!/usr/bin/env bash
# Download the official rclone.exe and verify it.
#   bash scripts/fetch-rclone.sh pinned <out.exe>     version + SHA-256 from packaging/dependencies.json
#   bash scripts/fetch-rclone.sh v1.77.0 <out.exe>    candidate (dependency canary): checked
#                                                     against rclone's published SHA256SUMS
set -euo pipefail
. "$(dirname "${BASH_SOURCE[0]}")/goenv.sh"
cd "$ROOT"
WHICH="${1:?usage: fetch-rclone.sh pinned|<version> <out.exe>}"
OUT="${2:?usage: fetch-rclone.sh pinned|<version> <out.exe>}"
mkdir -p .tools/dl "$(dirname "$OUT")"
if [ "$WHICH" = pinned ]; then
  URL="$(go run ./scripts/jsonget packaging/dependencies.json rclone.url)"
  SUM="$(go run ./scripts/jsonget packaging/dependencies.json rclone.sha256)"
else
  URL="https://downloads.rclone.org/$WHICH/rclone-$WHICH-windows-amd64.zip"
  SUM="$(curl -fsSL "https://downloads.rclone.org/$WHICH/SHA256SUMS" | grep " rclone-$WHICH-windows-amd64.zip\$" | cut -d' ' -f1)"
  [ -n "$SUM" ] || { echo "no published checksum for $WHICH"; exit 1; }
fi
ZIP=".tools/dl/$(basename "$URL")"
[ -f "$ZIP" ] || curl -fsSL -o "$ZIP" "$URL"
echo "$SUM  $ZIP" | sha256sum -c --quiet - || { echo "checksum mismatch for $ZIP"; rm -f "$ZIP"; exit 1; }
go run ./scripts/unzipone "$ZIP" rclone.exe "$OUT"
echo "$OUT: $("$OUT" version | head -1)"

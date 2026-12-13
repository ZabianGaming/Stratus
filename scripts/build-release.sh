#!/usr/bin/env bash
# Build a Stratus release (ADR-0013):
#   dist/Stratus-Setup-<version>.exe, dist/manifest.json, and
#   dist/manifest.json.sig when STRATUS_SIGNING_KEY is set (CI only).
#   bash scripts/build-release.sh <version>     e.g. 1.0.0 or 1.0.0-rc1
# Every external binary is pinned in packaging/dependencies.json and verified.
# Rollback: delete dist/, cmd/stratus-setup/payload/payload.zip and cmd/*/rsrc_windows_*.syso.
set -euo pipefail
. "$(dirname "${BASH_SOURCE[0]}")/goenv.sh"
cd "$ROOT"
VERSION="${1:?usage: build-release.sh <version>}"
VERSION="${VERSION#v}"
DEPS=packaging/dependencies.json
DIST="$ROOT/dist"
STAGE="$DIST/payload"
rm -rf "$DIST"
mkdir -p "$STAGE" "$ROOT/.tools/dl"

json() { go run ./scripts/jsonget "$DEPS" "$1"; }

# Fork source pin must match the dependency file.
grep -q "^TAG=$(json rclone_source.tag)\$" fork/build.sh || { echo "fork/build.sh TAG differs from $DEPS"; exit 1; }
grep -q "^COMMIT=$(json rclone_source.commit)\$" fork/build.sh || { echo "fork/build.sh COMMIT differs from $DEPS"; exit 1; }
bash fork/build.sh >/dev/null
FORK_VERSION="$(json rclone_source.tag)-pcs.$(git rev-list --count HEAD -- fork)"

# Official rclone: download once, verify the pinned SHA-256, extract rclone.exe.
ZIP="$ROOT/.tools/dl/$(basename "$(json rclone.url)")"
[ -f "$ZIP" ] || curl -fsSL -o "$ZIP" "$(json rclone.url)"
echo "$(json rclone.sha256)  $ZIP" | sha256sum -c --quiet - || { echo "rclone download does not match the pinned SHA-256"; rm -f "$ZIP"; exit 1; }
go run ./scripts/unzipone "$ZIP" rclone.exe "$STAGE/rclone.exe"

bash scripts/winres.sh "$VERSION"   # icon + version resources for the GUI executables
export GOOS=windows GOARCH=amd64 CGO_ENABLED=0
LD="-s -w -X main.version=$VERSION"
go build -trimpath -ldflags "$LD" -o "$STAGE/pcs-agent.exe" ./cmd/pcs-agent
go build -trimpath -ldflags "$LD -H windowsgui" -o "$STAGE/pcs-tray.exe" ./cmd/pcs-tray
go build -trimpath -ldflags "$LD -H windowsgui" -o "$STAGE/Stratus.exe" ./cmd/pcs-launch
cp "$ROOT/.tools/out/pcs-rclone.exe" "$STAGE/pcs-rclone.exe"

printf '{"go":"%s","rclone":"%s","pcs-rclone":"%s"}\n' "$(go env GOVERSION)" "$(json rclone.version)" "$FORK_VERSION" > "$DIST/deps.json"
go run ./cmd/stratus-release payload "$VERSION" "$STAGE" "$DIST/deps.json" cmd/stratus-setup/payload/payload.zip
SETUP="$DIST/Stratus-Setup-$VERSION.exe"
go build -trimpath -ldflags "$LD -H windowsgui" -o "$SETUP" ./cmd/stratus-setup
mv cmd/stratus-setup/payload/payload.zip "$DIST/payload-$VERSION.zip"   # for the install e2e test; not published
go run ./cmd/stratus-release manifest "$VERSION" "$SETUP" "$DIST/deps.json" "$DIST/manifest.json"
if [ -n "${STRATUS_SIGNING_KEY:-}" ]; then
  go run ./cmd/stratus-release sign "$DIST/manifest.json" "$DIST/manifest.json.sig"
  go run ./cmd/stratus-release verify "$DIST/manifest.json" "$DIST/manifest.json.sig"
else
  echo "STRATUS_SIGNING_KEY not set: manifest left unsigned (local build)"
fi
rm -rf "$STAGE"
echo "release $VERSION:"
( cd "$DIST" && sha256sum * )

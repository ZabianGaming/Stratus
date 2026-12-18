#!/usr/bin/env bash
# Assemble and build pcs-rclone.exe: pinned upstream rclone tag + fork/ondemand
# (as cmd/ondemand) + fork/pcsmount (as cmd/pcsmount, the drive mount, ADR-0023)
# + fork/pcsindex (as backend/pcsindex, the saved index) + fork/pcsrclone (minimal main). No tracked upstream file is
# modified, so moving to a new rclone tag is a re-pin, not a rebase.
#   bash fork/build.sh            build .tools/out/pcs-rclone.exe and print SHA256
#   bash fork/build.sh test       also run the ondemand test suite
set -euo pipefail
. "$(dirname "${BASH_SOURCE[0]}")/../scripts/goenv.sh"
TAG=v1.76.1
COMMIT=90b51bb9bccc1df9ab0edb9524b30345315ab00b
# Dependency canary only: build against a candidate rclone release.
if [ -n "${PCS_RCLONE_TAG:-}" ]; then TAG="$PCS_RCLONE_TAG"; COMMIT="$PCS_RCLONE_COMMIT"; fi
SRC="$ROOT/.tools/rclone-$TAG"
FORK_VERSION="$TAG-pcs.$(git -C "$ROOT" rev-list --count HEAD -- fork)"

if [ ! -d "$SRC/.git" ]; then
  git clone -q --depth 1 --branch "$TAG" https://github.com/rclone/rclone.git "$SRC"
fi
[ "$(git -C "$SRC" rev-parse HEAD)" = "$COMMIT" ] || { echo "rclone checkout is not $COMMIT"; exit 1; }
# Upstream tracked files must be pristine (go.mod/go.sum excepted: see below).
dirty=$(git -C "$SRC" status --porcelain --untracked-files=no | grep -vE ' (go\.mod|go\.sum)$' || true)
[ -z "$dirty" ] || { echo "upstream checkout modified:"; echo "$dirty"; exit 1; }

rm -rf "$SRC/cmd/ondemand" "$SRC/cmd/pcsmount" "$SRC/backend/pcsindex" "$SRC/pcsrclone"
cp -r "$ROOT/fork/ondemand" "$SRC/cmd/ondemand"
rm -rf "$SRC/cmd/ondemand/internal/cfapi/internal/gen"   # binding generator: needs go-winmd, not built
cp -r "$ROOT/fork/pcsmount" "$SRC/cmd/pcsmount"
cp -r "$ROOT/fork/pcsindex" "$SRC/backend/pcsindex"
cp -r "$ROOT/fork/pcsrclone" "$SRC/pcsrclone"

cd "$SRC"
mkdir -p "$ROOT/.tools/out"
GOOS=windows GOARCH=amd64 go build -trimpath -buildvcs=false \
  -ldflags "-s -w -X github.com/rclone/rclone/fs.Version=$FORK_VERSION" \
  -o "$ROOT/.tools/out/pcs-rclone.exe" ./pcsrclone
echo "built pcs-rclone $FORK_VERSION"
sha256sum "$ROOT/.tools/out/pcs-rclone.exe"
if [ "${1:-}" = test ]; then
  go test -count=1 ./cmd/ondemand/... ./cmd/pcsmount/... ./backend/pcsindex/...
fi

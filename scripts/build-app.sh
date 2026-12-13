#!/usr/bin/env bash
# Build the runnable app: Stratus.exe (launcher) at the repository root and
# its binaries in app\. Both are git-ignored build output.
#   bash scripts/build-app.sh
# Rollback: delete Stratus.exe and app\ (nothing else is written).
set -euo pipefail
. "$(dirname "${BASH_SOURCE[0]}")/goenv.sh"
cd "$ROOT"
APP="$ROOT/app"
mkdir -p "$APP"

bash fork/build.sh >/dev/null                                   # .tools/out/pcs-rclone.exe
bash scripts/winres.sh >/dev/null                               # icon + version resources
export GOOS=windows GOARCH=amd64
go build -trimpath -o "$APP/pcs-agent.exe" ./cmd/pcs-agent
go build -trimpath -ldflags "-H windowsgui" -o "$APP/pcs-tray.exe" ./cmd/pcs-tray
go build -trimpath -ldflags "-H windowsgui" -o "$ROOT/Stratus.exe" ./cmd/pcs-launch
cp "$ROOT/.tools/out/pcs-rclone.exe" "$APP/pcs-rclone.exe"

# Stock rclone (mirror mount, folder pairs, sign-in): the pinned copy from Phase 0.
RCLONE="$ROOT/.poc-fixtures/bin/rclone.exe"
if [ -f "$RCLONE" ]; then
  cp "$RCLONE" "$APP/rclone.exe"
else
  echo "warning: $RCLONE not found; mirror, pairs and sign-in need rclone.exe in app/" >&2
fi

echo "built:"
( cd "$ROOT" && sha256sum Stratus.exe app/*.exe )

#!/usr/bin/env bash
# Embed the Stratus icon and version information into the GUI executables
# (Stratus.exe, pcs-tray.exe, the installer): writes git-ignored
# cmd/<name>/rsrc_windows_amd64.syso files that "go build" links in.
#   bash scripts/winres.sh [version]        version defaults to 0.0.0
# The tool is pinned in packaging/dependencies.json (go_winres; build time
# only, not shipped) and verified by the Go checksum database.
# Rollback: delete cmd/*/rsrc_windows_*.syso.
set -euo pipefail
. "$(dirname "${BASH_SOURCE[0]}")/goenv.sh"
cd "$ROOT"
V="${1:-0.0.0}"
V="${V#v}"
NUM="${V%%-*}.0"   # 1.2.3-rc1 -> 1.2.3.0 (Windows version fields are numeric)
DEPS=packaging/dependencies.json
TOOL="$(go run ./scripts/jsonget "$DEPS" go_winres.module)@$(go run ./scripts/jsonget "$DEPS" go_winres.version)"
for c in pcs-tray pcs-launch stratus-setup; do
  GOOS= GOARCH= go run "$TOOL" make --in packaging/winres/winres.json --arch amd64 \
    --out "cmd/$c/rsrc" --product-version "$NUM" --file-version "$NUM"
done

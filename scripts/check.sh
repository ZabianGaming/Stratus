#!/usr/bin/env bash
# Full local check: format, vet, tests, Windows build, vulnerabilities, licenses.
# Live tests are opt-in: PCS_LIVE=1 (pCloud sandbox only), PCS_LIVE_TASK=1 (Task Scheduler).
set -euo pipefail
. "$(dirname "${BASH_SOURCE[0]}")/goenv.sh"
cd "$ROOT"

echo "== gofmt";  test -z "$(gofmt -l cmd internal fork scripts)" || { gofmt -l cmd internal fork scripts; exit 1; }
echo "== fork";   bash fork/build.sh test   # builds .tools/out/pcs-rclone.exe, runs the engine suite
echo "== vet";    go vet ./...
# Tests run under the race detector, as in CI. It needs a C compiler (cgo): any
# gcc on PATH, else WinLibs from winget (BrechtSanders.WinLibs.POSIX.UCRT).
GCC="$(command -v gcc || ls -d "${LOCALAPPDATA:-}"/Microsoft/WinGet/Packages/BrechtSanders.WinLibs.*/mingw64/bin/gcc.exe 2>/dev/null | head -1 || true)"
if [ -n "$GCC" ]; then
  echo "== test (race detector)"
  PATH="$(dirname "$GCC"):$PATH" CGO_ENABLED=1 go test -race -count=1 ./...
else
  echo "== test (WITHOUT the race detector: no gcc; winget install BrechtSanders.WinLibs.POSIX.UCRT)"
  go test -count=1 ./...
fi
echo "== build";  GOOS=windows GOARCH=amd64 go build -trimpath -o "$ROOT/.tools/out/pcs-agent.exe" ./cmd/pcs-agent
echo "== vuln";   command -v govulncheck >/dev/null || go install golang.org/x/vuln/cmd/govulncheck@v1.10.0
govulncheck ./...
echo "== licenses"; bash scripts/licenses.sh
echo "== all checks passed"

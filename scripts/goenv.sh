# Source this file: puts the repo-local, checksum-pinned Go toolchain on PATH.
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export PATH="$ROOT/.tools/go/bin:$ROOT/.tools/gopath/bin:$PATH"
export GOPATH="$ROOT/.tools/gopath"
export GOMODCACHE="$ROOT/.tools/gopath/pkg/mod"
export GOCACHE="$ROOT/.tools/gocache"
export GOTOOLCHAIN=local
export CGO_ENABLED=0

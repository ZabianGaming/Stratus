# ADR-0011: Agent state store and build constraints

Status: **Accepted (Phase 1, 2026-12-11)**. Deviates from `ARCHITECTURE.md`'s original
"SQLite WAL" box; recorded here per AGENTS.md.

## Context
- The agent needs a small durable store for the recovery log now, and pairs,
  policies and jobs in later phases.
- This machine has no C compiler, and the owner wants low resource use and simple
  installs. `mattn/go-sqlite3` needs cgo. `modernc.org/sqlite` is pure Go but adds
  about 10 MB to the binary and a large transitive tree.
- `go.etcd.io/bbolt` (MIT) is pure Go, small, already in the `ondemand` fork's
  dependency tree, and gives ACID transactions with one writer, which matches one
  agent core per user.

## Decision
- Use **bbolt** for agent state (`internal/journal`; later buckets for pairs and
  jobs). Open with a 2 s lock timeout, so a second core fails fast instead of hanging.
- Build with `CGO_ENABLED=0`. CI enables cgo only to run the race detector.
- The Go toolchain is repo-local in `.tools/` (git-ignored, checksum-pinned in the
  dependency inventory), activated with `scripts/goenv.sh`. `GOTOOLCHAIN=local`
  blocks silent toolchain downloads.

## Consequences
- No SQL queries; later phases use keyed buckets. If reporting needs grow, revisit
  `modernc.org/sqlite` in a new ADR.
- Rollback: the journal is diagnostic only in Phase 1. Deleting `state.db` loses
  history, not data.

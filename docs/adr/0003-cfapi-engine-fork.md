# ADR-0003: Fork and harden the `rclone ondemand` CFAPI engine

Status: **Accepted and implemented (Phase 2, 2026-12-11)**. Owner accepted maintaining the fork. Scope narrowed by ADR-0002: hybrid and on-demand devices only. Patches and evidence: `fork/PATCHES.md`, `docs/test-results/2026-12-11-phase2.md`.

## Context
`alan16742/rclone@0f02a321` passed 9/9 hybrid checks but failed fail-closed safety: a missing
or empty remote root deleted all local pinned files, and a 40/50 local mass delete propagated
to the cloud. Root cause traced to `internal/remote/remote.go` (ErrorDirNotFound → empty
listing) and absence of any deletion threshold. The upstream author does not plan to upstream
or maintain it to rclone standards.

## Decision
Create `pcs-rclone` fork: upstream rclone release tag + only the `ondemand` commit(s) (drop
`baidudrive`/`chunkstore`). Mandatory patches before any real data:
1. Missing/unreadable root (either side) → abort pass, keep state, report `degraded`.
2. Bidirectional deletion guard (count + percentage per pass; pause + review).
3. Remote root sentinel (`.pcs-root` file with account/root id) must be listed before any
   remote-absence-driven local delete.
4. Exclude `*.partial` and engine temp names.
5. Gap handling for ChangeNotify (force full reconcile after error/restart; optionally persist
   `diffid`).
6. Windows-only build tags; remove Linux FUSE code from our maintained surface.
Each patch lands with a regression test reproducing the Phase 0 failure. Offer patches to the
fork author as PRs.

## Alternatives
BUILD our own engine (Go or Rust) using the fork as reference — 3–6 months more; revisit if the
audit in Phase 2 finds structural problems (planner correctness, store corruption handling).

## Consequences
Maintenance ownership of ~10–12k lines of Windows-relevant Go. Rebase cost per rclone release.
Mitigated by keeping the fork confined to `cmd/ondemand` and by our own test suite.

## Implementation (Phase 2)
- The upstream fork is a single squashed commit of the whole tree. We keep only
  `cmd/ondemand` as `fork/ondemand/` (verbatim import commit, then our patches) and assemble
  it into a pinned rclone release checkout with `fork/build.sh`, plus a minimal `main`
  (`fork/pcsrclone`). No upstream file is modified, so new rclone releases are a re-pin.
- Patches P-01…P-06 landed, each with a regression test that fails on the import
  (`fork/PATCHES.md`). Items 1–5 of the decision are done (item 5 as a 15-minute full
  reconcile plus full retry, not a persisted `diffid`). Item 6 (remove Linux code) is
  deferred to Phase 5.
- Two bugs found beyond Phase 0: the hydration error was a stack-allocated OVERLAPPED
  (memory-safety bug), and `free` evicted pinned files.

**Phase 5 (2026-12-12):** item 6 done as P-09 (Linux-only files removed; shared code kept so the fork stays a re-pin, not a rebase). P-08 adds the cross-device write gate (ADR-0008).

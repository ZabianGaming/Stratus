# ADR-0003: Fork and harden the `rclone ondemand` CFAPI engine

Status: **Accepted** by owner 2026-12-11 (we maintain the fork; upstream author does not plan to). Scope narrowed by ADR-0002: hybrid and on-demand devices only.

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

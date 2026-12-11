# Windows Cloud Files API (CFAPI): hybrid and on-demand storage

## What was tested

Binary: `rclone ondemand` built from `alan16742/rclone@0f02a321` with Go 1.27.5,
`CGO_ENABLED=0` (121 MB unstripped). A local directory stood in for the cloud. Windows
11 Pro build 26300, NTFS volume, non-elevated user. Scripts: `poc/cfapi_ondemand.ps1`,
`poc/cfapi_offline_repro.ps1`, `poc/cfapi_driveletter.ps1`, `poc/cfapi_delete_safety.ps1`.
Raw results: `docs/test-results/2026-12-11-phase0-poc.md`.

## Results

| # | Check | Result |
|---|---|---|
| 01 | Placeholders projected without downloading bytes | ✅ |
| 02 | Open-on-demand hydration; content hash matches (32 MB in ~210 ms, local fixture) | ✅ |
| 03 | Recursive pin (`attrib +P`, same as Explorer "Always keep on this device") hydrates the whole subtree | ✅ |
| 03 | A new remote file under a pinned folder is hydrated automatically | ✅ |
| 04 | Provider **killed**: pinned files stay readable and writable, and new files can be created | ✅ |
| 04 | Provider killed: reading a dehydrated file fails fast (350–650 ms) with "cloud file provider exited unexpectedly". It does not hang. | ✅ |
| 05 | After restart, offline edits and offline-created files upload | ✅ |
| 05 | A remote edit made while stopped is projected after restart | ✅ |
| 06 | Unpinning a clean file dehydrates it; the cloud copy is intact and nothing is deleted remotely | ✅ |
| 07 | Concurrent local and remote edit → `name (conflict <ts>).ext` keeps both versions | ✅ |
| 08 | Idle provider: ~0.06 CPU-seconds per 20 s, ~50 MB working set | ✅ |
| 09 | `unregister` detaches the root without touching remote data | ✅ |
| DL-A | Sync root at a **drive root** (`subst Q:` root) | ✗ "The parameter is incorrect". CFAPI cannot use a drive root. |
| DL-B | Sync root at an NTFS folder, accessed through a `subst` letter: hydrate and write via the alias | ✅ |
| S-1 | Remote root **missing** for 12 s | ✗ **All 50 pinned local files deleted.** They re-downloaded when the root came back. |
| S-2 | Remote root present but **empty** | ✗ **All 50 local files deleted.** No guard. |
| S-3 | Local mass deletion of 40 of 50 files | ✗ **Propagated to the cloud** (cloud 50 → 10). No guard. |

Harness note: the first two runs reported false failures for checks 05 and 07. The
cause was a PowerShell 5.1 harness bug: positional `Set-Content -NoNewline <path> <value>`
did not write the target file (unchanged mtimes confirmed it); it created stray files named after the value in the working directory. After switching to
`[IO.File]::WriteAllText`, both checks pass. The engine was not at fault.

## Root cause of the safety failures (source)

- `internal/remote/remote.go` (around line 394): when listing the root returns
  `fs.ErrorDirNotFound`, the error is turned into `return nil`. The listing then
  looks *empty*, and the planner turns every local entry into `ActionDeleteLocal`.
  This is exactly the "missing root = deletion" pattern the specification forbids.
- `grep` finds no max-delete threshold, percentage check or anomaly pause anywhere in
  `cmd/ondemand/internal/engine`.
- Positive: sync-root identity is bound to the volume serial number
  (`store.go: ErrBindingMismatch`), so a replaced disk is rejected.

## Required patches before any real data (FORK scope, ADR-0003)

1. Fail closed when the remote or local root is missing or unreadable: abort the pass,
   keep the state, and report `degraded`.
2. Deletion guard: per-pass count and percentage thresholds in both directions. If
   exceeded, pause and require review. Delete through pCloud trash (the default for
   pCloud deletes; verify).
3. Never delete *hydrated or pinned* local content because of a remote absence unless
   the remote listing for that parent succeeded and a remote root sentinel was seen.
4. Exclude `*.partial` and engine temp names from sync in both directions (see the
   bisync S7 finding).
5. Persist the pCloud `diffid` cursor, or force a full reconcile after every gap
   (the upstream backend restarts from `last=0`).

## Platform constraints confirmed

- A CFAPI sync root must be a **folder**, not a volume root. A stable `P:\` therefore
  needs an alias: per-user `subst`, which isn't visible to elevated processes, or a
  machine-wide DOS device mapping (admin), pointing at `D:\pCloud`. Check that
  elevated apps and the official app's former `P:` are compatible (R-H02).
- CFAPI is per-user and works only in an interactive session. A Session 0 service
  can't host it, so **logged-out sync through CFAPI isn't possible** (R04).
- `cldflt.sys` is the inbox Windows minifilter. No third-party driver is needed.

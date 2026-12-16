# ADR-0004: Sync ownership and independent folder pairs

Status: **Accepted; implemented in Phase 3 (2026-12-11)**. Scheduling amended by ADR-0020
(2026-12-15): pCloud changes wake a sync through the change feed; the timer only ensures a
full check every 6 hours while the feed is healthy.

## Decision
- **Exactly one engine owns a remote subtree on a given device.** The CFAPI engine owns its
  configured remote scope; a folder pair may target a remote path inside that scope only if the
  agent adds that subtree to the CFAPI engine's exclusion filter on that device first (and the
  CFAPI copy of it is dehydrated/removed only after verification, never by delete propagation).
- **Folder pairs** (arbitrary existing local folders ↔ cloud folders) use upstream `rclone
  bisync` (two-way) or `rclone copy`/`sync` (upload-only, download-only, backup = copy without
  deletes; mirror = `sync`, opt-in, destructive confirmation). Mandatory flags: `--check-access`
  sentinel, `--max-delete`, `--resilient --recover`, `--max-lock`, `--conflict-resolve none`,
  `--exclude *.partial`, `--compare size,modtime` (+ `checksum` on adoption), workdir outside
  synced trees, short `alias` remote names (MAX_PATH finding).
- **Overlap rejection** before any write: canonicalize (final path via handle, volume serial +
  file ID, case-fold, resolve junctions/symlinks/subst), reject local nesting or equality between
  any two pairs or a pair and the CFAPI root; reject remote nesting between pairs on the same
  device. Never traverse reparse points.
- Pairs run serialized per pair, bounded concurrency globally; watcher (ReadDirectoryChangesW)
  triggers debounced runs; scheduled reconciliation always on.

## Consequences
Different devices may use different engines for the same remote subtree; the cloud is the
meeting point and both engines must treat remote state as concurrently changing (ADR-0008).

## Implementation (Phase 3, `internal/pairs`, `cmd/pcs-agent/pairs.go`)
- Modes: `two-way` (bisync), `upload` (copy, never deletes), `download` (copy, never
  deletes), `backup` (copy; overwritten cloud files kept under `<remote>/.pcs/backup/<pair>/<time>`),
  `mirror` (sync incl. deletes; needs `confirm_mirror`; capped at 100 deletes per run).
  The **full mirror is a two-way pair on `pcs:`** with drive letter `L:`.
- bisync flags: `--check-access --check-filename .pcs-pair --resilient --recover
  --max-lock 2m --conflict-resolve none --conflict-loser num --create-empty-src-dirs
  --compare size,modtime --max-delete 20` plus `--exclude *.partial /.pcs/** /.pcs-root`,
  `--tpslimit 10`.
- **Initial baseline is owner-driven and lossless:** `pair <name> preview` (rclone check:
  same/differ/only-local/only-remote) then `pair <name> init`, which first renames every
  differing local file to `name (conflict local <time>).ext`, copies the `.pcs-pair`
  marker to both sides, then runs `--resync`. Plain `--resync` would let one side overwrite
  the other. Deletion safety aborts wait for `pair <name> approve` (`--force`, once).
- **Every cloud-writing run holds one account-wide lease** (`/.pcs/leases/account`), so a
  full mirror and a pair inside it on another device cannot interleave. Lease loss cancels
  the run. Pairs refuse to run until `lease_root_id` is configured (owner approval for
  `/.pcs/` in production), unless the owner marks a pair `single_writer`.
- Fail-closed: missing local folder, or missing `.pcs-pair` (emptied/replaced folder), stops
  the run with nothing changed.
- MAX_PATH: deep local folders are reached through a verified short junction under the
  agent's `links\` folder, because bisync's listing file name concatenates both full paths
  (>255 characters). Removing the junction never deletes the target (tested).
- Overlap rejection uses final paths (`GetFinalPathNameByHandle`: junctions, subst, case),
  local nesting between pairs and hybrid roots, remote nesting between pairs, and a pair
  inside a hybrid root's scope unless that root excludes it.
- Scheduling: interval (default 5 min), recursive change watcher (debounced 5 s), owner
  commands; needs-init (except the automatic first sync after a clean preview, ADR-0015) and deletes-held never auto-run; failures back off 30 s → interval.


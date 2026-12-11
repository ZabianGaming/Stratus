# ADR-0004: Sync ownership and independent folder pairs

Status: Proposed.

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

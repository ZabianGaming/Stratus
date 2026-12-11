# ADR-0002: Storage backend and stable namespace

Status: Proposed — **owner decision required on "full mirror" form** (see Open questions).

## Context
V1 needs full mirror, selective hybrid and on-demand under one stable path per device, plus
offline access. Proofs: CFAPI hydrated files stay readable/writable with the provider killed;
CFAPI cannot register a drive root but works through a drive-letter alias
(`docs/research/03-cfapi-hybrid.md`).

## Decision
- **One CFAPI sync root per device** on a local NTFS folder (e.g. `D:\pCloud`), owned by the
  forked `ondemand` engine, mapping the pCloud account root (or a chosen remote root).
- **Policies are CFAPI pin states**, set per device: full mirror = recursive pin of the root;
  hybrid = pinned folders; on-demand = unpinned with bounded cache (ADR-0007); online-only =
  unpinned + immediate dehydration; excluded = engine filter (never deletes remote).
- **Stable path:** expose the root at a drive letter via an alias. Prototype per-user `subst`
  created at logon by the agent; evaluate machine-wide DOS-device mapping (admin, visible to
  elevated apps) in Phase 2 (H02). Applications see `P:\<folders>` as today.
- **Cloud-only mount** (`rclone mount` + WinFsp) remains an optional separate mode on a
  different letter; never swapped live with the CFAPI letter.

## Alternatives
- Full mirror as plain NTFS + bisync (no CFAPI): strongest "ordinary files" guarantee, proven
  guards; but full ListR + local walk of 680 GB per run, a second engine with different conflict
  naming, and no way to switch a folder to on-demand. Kept as **fallback** for full-mirror
  devices if the owner requires non-placeholder files or the fork fails safety gates.
- Dedicated volume letter with root `P:\pCloud`: changes paths (`P:\pCloud\…`).

## Open questions (owner)
1. Accept pinned CFAPI files (NTFS files with cloud reparse data, served by inbox `cldflt.sys`)
   as "full mirror", or require plain NTFS files on full-mirror PCs?
2. Keep drive letter `P:` after cutover (official client currently owns it)?

## Consequences
CFAPI requires an interactive user session → no logged-out sync for the main namespace (ADR-0006).
Backup tools that skip reparse points must be checked against pinned placeholders (Phase 5).

# ADR-0002: Storage backend and stable namespace

Status: **Accepted with owner input (2026-12-11)**. Live validation is in
`docs/test-results/2026-12-11-phase0-live.md`.

## Context
V1 needs full mirror, selective hybrid and on-demand storage, each at a stable path,
plus offline access. Owner answers:
- **Full mirror** must be plain local files on a local drive that "function exactly like
  a local drive". A pinned Cloud Files placeholder is a real local file, but it carries
  cloud metadata, so it is not plain enough.
- Library: about 350 GB and 85,000 files. A plain local copy is already being built at
  `D:\pCloud Local Backup`.
- Don't reuse `P:`. Logged-out sync isn't required.

## Decision
Each device runs **one storage mode for its main namespace**:

| Mode | Engine | On disk | Typical device |
|---|---|---|---|
| **Full mirror** | upstream `rclone bisync`, run by the agent (ADR-0004 guards plus a cross-device lease, ADR-0008) | **Plain NTFS files** in a local folder (e.g. `D:\pCloud Mirror`). No Cloud Files involvement, no driver, no reparse data. | Main PCs |
| **Hybrid** (per-folder "keep on this device") | forked `rclone ondemand` CFAPI engine (ADR-0003) | Cloud Files sync root folder. Pinned folders are fully downloaded; everything else is a placeholder. | Laptops with limited disk |
| **On-demand** | the same CFAPI engine, nothing pinned, bounded cache (ADR-0007) | Placeholders, plus clean cached files that get evicted | Low-disk devices |
| Cloud-only drive (optional) | `rclone mount` + WinFsp | Nothing durable. VFS cache only. | Occasional access |

- **Stable path:** a per-device drive letter (default **`L:`**, configurable; never `P:`;
  *ADR-0019: syncs default to no letter, and the network drive may use P: when no other pCloud
  drive is present*)
  points at the mode's root folder. The agent recreates it at logon and refuses to
  start if the letter is taken.
  - Full mirror: a plain folder can be aliased directly.
  - CFAPI: the root must be a folder, because a drive root is rejected (proven). An
    alias to that folder works (proven).
  - Mechanism: a per-user `subst` created by the agent at logon. Elevated processes
    can't see a per-user `subst`. If that matters, use a machine-wide DOS-device
    mapping, which needs admin once. That check is part of the Phase 2 H02 test.
- **Full-mirror seeding:** `D:\pCloud Local Backup` is the owner's production copy and is
  never touched (owner decision 2026-12-11). The mirror is a new folder, seeded by
  download or, with approval, a read-only local copy, then verified by a dry-run
  comparison by size and SHA1 (ADR-0010).
- Switching a device between modes is an explicit migration. Live drive letters are
  never swapped.

## Why bisync for full mirror (and not CFAPI with everything pinned)
- It matches the owner's requirement literally: ordinary files, and no running
  component or filter driver is needed to use them.
- It's mature upstream code. Its safety guards are proven in Phase 0: the mass-delete
  abort and the missing- or empty-root abort.
- At 85k files, one recursive pCloud listing plus a local walk costs seconds per run
  (measured in R10), so frequent runs are affordable.
- It can adopt the existing local copy in place.

## Consequences
- Two engines to configure: bisync for full mirror and folder pairs, CFAPI for hybrid
  and on-demand. They never share a subtree on the same device (ADR-0004). Across
  devices they meet only in pCloud, and both must tolerate concurrent remote changes
  (ADR-0008).
- On full-mirror devices, bisync reconciles on a schedule and when the local watcher
  or pCloud events trigger it. Changes made on other devices arrive with a delay of
  seconds to minutes, not instantly.

## Phase 2 implementation (2026-12-11)
- `internal/drive`: per-user DOS-device mapping (same as `subst`), created by the agent at
  start, idempotent, never takes a letter in use; `P` is refused in configuration.
- `internal/cfroot`: refuses drive roots and folders inside another provider's sync root.
- Hybrid/on-demand roots run as supervised `pcs-rclone ondemand` workers with
  `--root-sentinel .pcs-root`; folder policies via `internal/policy`.
- Optional cloud-only drive: `internal/mount` (official rclone + WinFsp, own letter).
- **Limitation found:** Windows `tar.exe` (bsdtar) rejects subst/DOS-device drives
  (`GetVolumePathName failed: 123`). PowerShell archive cmdlets and Explorer work. Users
  of tar-like tools should use the real folder path. Elevated-process visibility and
  reboot behaviour remain to be tested (H02).
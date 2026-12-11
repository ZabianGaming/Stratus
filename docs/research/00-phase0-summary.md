# Phase 0 summary: recommended architecture, blockers and next steps

Updated 2026-12-11 after the owner's answers and the live sandbox tests.

## Recommendation
A **thin Go agent** supervises three components:

| Device mode | Engine | Disk format |
|---|---|---|
| Full mirror (main PCs) | upstream **rclone bisync**, each run wrapped in an atomic pCloud **`createfolder` lease** | plain NTFS files in a new mirror folder |
| Hybrid / on-demand (laptops) | **forked `rclone ondemand`** CFAPI engine, safety-patched | Cloud Files placeholders plus pinned folders |
| Folder pairs (any PC) | rclone bisync or copy, using the same lease | plain files |
| Cloud-only drive (optional) | rclone mount + WinFsp | VFS cache |

Each PC gets a stable drive letter (default `L:`; never `P:`) that points at its root
folder. Logged-out sync isn't supported. This is personal-use distribution: WinFsp is
installed from upstream.

## Research question status
| ID | Status | Key evidence |
|---|---|---|
| R01 / H01 | ✅ Decided | audit, ADR-0001/0003 |
| R02 auth | ✅ Token survives restarts, network loss and auth errors (rclone never clears it). ⚠️ A wrong region looks like a revoked token (2094). | live results |
| R03 dirty VFS cache | ✅ survives a hard kill, uploads on restart, hash verified | live results |
| R04 service vs user | ✅ per-user only (CFAPI); owner accepted | ADR-0006 |
| R05 / H05 multi-device | ✅ race reproduced live (2/2 loss); ✅ lease fixes it (0/3). Five-PC matrix is Phase 3. | live results |
| R06 conditional writes / revisions | ✅ `createfolder` atomic 25/25; ❌ revisions not available to OAuth apps | live results, ADR-0008 |
| R07 events | ✅ `/diff` 0.13 s; events are hints only (no persisted cursor) | live results |
| R08 Explorer | ◐ The official drive emits **0** notifications for 50 remote changes; CFAPI emits precise ones. Process Monitor needs elevation. | live results |
| R09 / H07 adoption | ◐ bisync adoption works on fixtures (identical mtimes, or compare size + checksum); the real mirror is a new folder; `D:\pCloud Local Backup` is production and off-limits | ADR-0010 |
| R10 throughput | ◐ 23–29 MiB/s when healthy, but **intermittent stalls** (32 MiB took 183 s) on this connection; rerun on an idle connection | live results |
| R11, R12, R13 | deferred (Phases 2, 5, 6) | ROADMAP |
| R14 | designed (ADR-0005/0009); Phase 1 tests | — |
| R15 | ◐ trash used for deletes; revision retention can only be viewed in the web UI | — |
| H02 stable path | ◐ drive root rejected by CFAPI; alias works; reboot and elevated-app tests in Phase 2 | fixtures |
| H03 pin/unpin/evict | ✅ fixtures and live | both |
| H06 fault safety | ❌ fork: a missing or empty root wipes local files, and there's no mass-delete guard (fixture-proven, fix in Phase 2); ⚠️ hydration completion error seen live | both |

## Remaining blockers / owner items
1. ~~`D:\pCloud Local Backup`~~ answered 2026-12-11: it is the owner's production synced
   copy and is never touched. The full mirror is a new folder (ADR-0010).
2. **Elevated session** (optional) for Process Monitor traces of Explorer on `P:`.
3. **Production `/.pcs/` folder:** the lease folder must live in the real account at pilot
   time. That needs your approval when we get there.
4. **Independent backup:** sync is not backup, and pCloud history is manual-only. Do you
   have, or want, a versioned backup of the mirror?

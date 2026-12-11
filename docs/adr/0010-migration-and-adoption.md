# ADR-0010: Migration from the official client and adoption of existing data

Status: Proposed. Owner inventory 2026-12-11: ~350 GB / ~85k files, currently accessed through the official client at `P:`; a plain local copy is being built at `D:\pCloud Local Backup`.

## Decision
1. Inventory (read-only): official sync pairs, local roots, `P:` usage, region, plan, device list.
2. Pilot on disposable data, then one small non-critical folder, then staged folders.
3. Per device cutover: pause official sync → wait for idle → record manifest (path, size, SHA1)
   of local data and remote listing (`rclone lsjson --hash`) → set up the device's mode root
   (full mirror: plain folder + bisync; hybrid/on-demand: CFAPI root) → **adopt existing local
   files** with size + SHA1 comparison (no transfer for matches) → dry-run report of uploads,
   downloads, deletes, conflicts → explicit owner confirmation → enable writes → create the
   device drive letter (default `L:`; `P:` stays with the official client until retired).
4. Discrepancies (same path, different content) become conflict copies, never overwrites.
5. Never run the official client and this client against the same roots concurrently.
6. Rollback: stop workers, keep state/cache, verify pending uploads are zero, unregister root
   (leaves hydrated files), restart official client.

## Full-mirror adoption plan (owner data)
- **Owner decision 2026-12-11:** `D:\pCloud Local Backup` is the owner's live, synced production
  copy. This project never writes to it, never syncs it and never uses it as a mirror root.
- The full mirror is a **new folder** (e.g. `D:\pCloud Mirror`), seeded one of two ways, chosen at pilot:
  1. Download from pCloud (no local access; ~350 GB at the measured 23–29 MiB/s is ~4 h when healthy).
  2. Read-only local copy from `D:\pCloud Local Backup` (needs ~350 GB free and separate owner approval
     for read access; the copy is then verified against the remote by size + hash).
- Read-only dry run: `rclone bisync <new mirror> pcloud: --resync --dry-run --compare size,checksum` style comparison (exact flags fixed in Phase 3) producing a report of matches, uploads, downloads and conflicts; no transfer for matching files.
- Owner reviews and approves, then the agent performs the real resync and enables the drive letter (default `L:`).
- The official client keeps `P:` until every device has cut over; neither client syncs the same local folder.

## Open
- Where existing bytes live determines whether adoption is "local files → placeholders in place"
  (needs H07 proof that the engine can convert existing full files into in-sync placeholders
  without re-download) or "fresh hydration from cloud" (download cost).
- Official client cache (CBFS) content is not reusable.

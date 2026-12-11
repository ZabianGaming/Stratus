# ADR-0010: Migration from the official client and adoption of existing data

Status: Proposed — depends on owner inventory (where the 680 GB currently resides).

## Decision
1. Inventory (read-only): official sync pairs, local roots, `P:` usage, region, plan, device list.
2. Pilot on disposable data, then one small non-critical folder, then staged folders.
3. Per device cutover: pause official sync → wait for idle → record manifest (path, size, SHA1)
   of local data and remote listing (`rclone lsjson --hash`) → stop official client and release
   `P:` → register CFAPI root → **adopt existing local files** using the engine's resync with
   size + SHA1 comparison (no transfer for matches) → dry-run report of uploads, downloads,
   deletes, conflicts → explicit owner confirmation → enable writes → recreate `P:` alias.
4. Discrepancies (same path, different content) become conflict copies, never overwrites.
5. Never run the official client and this client against the same roots concurrently.
6. Rollback: stop workers, keep state/cache, verify pending uploads are zero, unregister root
   (leaves hydrated files), restart official client.

## Open
- Where existing bytes live determines whether adoption is "local files → placeholders in place"
  (needs H07 proof that the engine can convert existing full files into in-sync placeholders
  without re-download) or "fresh hydration from cloud" (download cost).
- Official client cache (CBFS) content is not reusable.

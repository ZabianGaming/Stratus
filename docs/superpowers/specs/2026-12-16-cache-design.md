# Cache settings and automatic Cloud Files cleanup: design

Date: 2026-12-16. Owner-approved direction (conversation of 2026-12-16). Decision record to
write during the build: ADR-0022 (amends ADR-0007 and ADR-0019).

## Intent
Files opened through Stratus should open quickly the next time, but downloaded copies must
not pile up on the PC forever. Stratus gets a size-limited cache, set by the user in
Settings, like pCloud's own cache setting. Two places hold downloaded copies today:

- **Network Drive (P:)**: rclone's file cache (`--vfs-cache-mode full`) in
  `<home>\vfs\<drive name>`, fixed at 10 GB, with rclone's default one-hour age limit, and no
  dashboard setting.
- **Cloud Files folders** (on-demand / hybrid): Windows keeps a downloaded file inside its
  placeholder in the sync folder. Nothing frees them automatically (ADR-0007: the engine's
  `--cache-max-size` only bounds transfer buffers on Windows). They grow until the user frees
  them.

## Goals
- Settings shows one **Cache** section with two parts:
  - **Network Drive cache:** size limit (default **2048 MB**), cache **location**, a usage
    bar, and **Clear cache**.
  - **Cloud Files folders:** one size limit shared by all Cloud Files folders (default **2048
    MB**, separate from the drive's), a usage bar, and **Clear cache**.
- When the Cloud Files folders exceed their limit, Stratus frees downloaded files itself,
  the ones used longest ago first. Freed files stay visible and download again when opened.
- The checks are driven by events, not a fixed timer (see Cloud Files cleanup).

## Non-goals
- No "Keep files for" (age) setting. The owner dropped it: the size limit already bounds the
  space, and the oldest files are freed first when room is needed. For the Network Drive,
  Stratus sets rclone's age limit so high that only the size decides.
- No cache for full mirrors and folder pairs: they are complete copies on purpose.
- No Stratus file previews or thumbnails: Explorer makes those, in Windows' own thumbnail
  cache. Stratus's own small data (logs, sync history, listings) is not part of this.
- No change to how Cloud Files folders store files (they stay in place; there is no separate
  cache folder for them, and no location setting for them).
- No engine-side eviction (the engine tracking opens and evicting itself): considered, kept
  for later if this proves too coarse.

## Anti-goals (a failure even if it "works")
- Freeing or clearing anything that is **pinned ("Always keep on this PC")**, **open**, has
  **changes not yet uploaded**, is in **conflict**, or is not verified. The engine's free
  (`rc ondemand/free`) already refuses pinned (fork P-06), open and dirty files; the cleanup
  must only ever go through it.
- Any change in pCloud. Freeing and clearing are local only.
- Deleting anything that is not Stratus's cache (for example the user's files in a folder
  chosen as cache location).
- Losing uploads: the Network Drive cache holds files written to P: until they upload.
- Network traffic from the checks: every check is local.

## Approaches considered (owner chose 1)
1. **Stratus decides, using Windows' last-access time.** The agent scans the Cloud Files
   folders' downloaded files, orders them by last access, and frees through the engine's
   existing free. No eviction logic in the fork; reuses tested safety. **Chosen.**
2. **The engine tracks opens (Cloud Files open/close notifications) and evicts itself.** Most
   precise, independent of the Windows setting; larger fork change and work on every open.
   Later, if needed.
3. **Windows Storage Sense** ("online-only if not opened for N days"). No code, but days
   only, set up in Windows, untested with Stratus. May be mentioned in help text only.

Also decided: separate limits for the Network Drive and the Cloud Files folders (a big file
opened on P: should not push out Cloud Files downloads; each bar shows what it controls).

## Network Drive cache
- **Size limit:** `--vfs-cache-max-size` from the setting, default 2048 MB. rclone frees the
  least recently used closed files, never open or not-yet-uploaded ones, and may exceed the
  limit while files are open.
- **No age limit:** pass `--vfs-cache-max-age` with a very large value (for example 10 years).
- **Location:** default `<home>\vfs\<drive name>` (today's). A chosen location gets a
  Stratus-owned subfolder (`Stratus cache\<drive name>`), and only that subfolder is ever
  written, cleared or deleted. Validation (agent, `settings-check`): an existing local fixed
  drive (not network, not removable, not the Network Drive itself; my call: a removable
  drive that is unplugged would take the Network Drive down with it),
  not inside any synced folder (same overlap rules as syncs), writable, and with room for
  the limit (warn if the drive has less free space than the limit).
- **Changing size or location, and Clear cache:** the drive restarts (unmount, change,
  mount). Only when nothing is waiting to upload (`vfs/stats` pending = 0); otherwise the
  change waits and applies once uploads finish (state shown on the page), and Clear cache is
  refused with the reason, like turning the drive off (ADR-0019). The page warns that files
  open on P: are closed by the restart and asks to confirm. Moving the location empties the
  cache: the new folder starts empty; the old Stratus subfolder is deleted after the drive
  is up on the new one. If the drive is off, changes just save; Clear cache deletes the
  cache folder's contents.
- **Location unavailable at start** (drive unplugged or renamed): the Network Drive does
  not start and the Network Drive page says why, with "Reset to default". It never falls
  back to another folder silently (my call).
- **Usage bar:** used bytes from `vfs/stats` while the drive runs, else the folder's size.
- **Existing settings:** a `cache_max_size` already in a mount's settings is used as the
  initial value of the new setting (migration). Without one, the new default (2 GB, down
  from 10 GB) applies; rclone then trims the cache on the next mount.

## Cloud Files cleanup
### What counts
- "Downloaded" = files in a Cloud Files folder whose content is on this PC (not cloud-only),
  measured like `internal/winfs.UsedBytes` does (it skips cloud-only placeholders).
- **Pinned files** (pinned attribute, or under a "keep" policy folder) are counted
  separately, shown on the bar as "Always keep", never part of the limit, never freed.
- All Cloud Files folders share the one limit; stopped or removed syncs are not counted.

### When it checks (no fixed short timer)
- **A file finished downloading.** Fork change: the engine's `ondemand/status` reports a
  running total of hydrated (downloaded) bytes since the engine started (`hydrated_bytes`).
  The agent compares it at each status read it already does and checks when it changed (a
  lower value means the engine restarted: also check). Regression test in the fork and a
  row in `fork/PATCHES.md`.
- **A file stops being "Always keep"** (policy change saved through Stratus).
- **The limit is changed.**
- **Disk space runs low** (the existing low-space limit, `min_free_gb`, on a drive holding a
  Cloud Files folder).
- **Stratus starts.**
- **Once a day** as the mandatory safety check (project rule: events are hints; a periodic
  full check is required).
- Checks never overlap; a trigger during a check causes one more check afterwards.

### What a check does
1. Scan each counted folder (local file information only).
2. If downloaded bytes are **above 95% of the limit**, free files **oldest last-access
   first** until at or below **90%**, through the engine's free, one file at a time.
3. A refusal (open, dirty, pinned, conflict) skips that file and moves on; it is never
   retried within the same check. If nothing more can be freed, stop and report "N MB could
   not be freed (files in use or waiting to upload)" on the page; no error state, no retry
   loop.
4. Record one Activity event per check that freed something ("Freed 412 MB in Photos (37
   files) to stay under the cache limit"), not per file.
- **Order:** NTFS last-access time. This PC has last-access updates enabled ("System
  Managed, enabled"); Windows updates it lazily (within about an hour), which is fine here.
  If a drive has last-access updates disabled, the times reflect when files were created,
  so the order is approximate: the page says so for that folder. (My call: no extra fallback
  tracking.)
- **Verify early (real Cloud Files):** that opening an already-downloaded file updates its
  last-access time as expected, and that the engine's own reads and placeholder updates do
  not (the engine already avoids touching it when reading, `cfapi/ops_windows.go`). If
  Windows does not update it for placeholders, stop and bring it back to the owner: that
  would mean approach 2.
- A file larger than the whole limit still opens; it is freed by a later check after it is
  closed (its close does not trigger a check by itself; the next trigger or the daily check
  does). Builder may add a short follow-up check after a skipped "open" file if cheap.
- The engine of a folder that is not running (starting, crashed): skip that folder this
  time; the next trigger retries.

### Clear cache (Cloud Files)
Frees every downloaded file that may be freed, through the same engine free. Shows what
stayed and why (in use, waiting to upload, always keep). Confirm dialog first.

## Settings page
- New **Cache** section in Settings (above Troubleshooting), following the dashboard's UI
  rules (flat rows, short help under each control, numbers paired with their fields):
  - Network Drive cache: Size (MB field, presets 1, 2, 5, 10, 20 GB), Location (path +
    Choose…, Reset to default), usage bar "X used of Y", **Clear cache**. When the Network
    Drive is not set up, the part says so and the controls are disabled.
  - Cloud Files folders: Size (same field and presets), usage bar with "Always keep"
    shown separately, **Clear cache**, and the last cleanup ("Freed 412 MB, today 14:02").
    With no Cloud Files folders, the part stays visible with a note, so the limit can be
    set in advance (my call).
- Wording: the buttons say **Clear cache** (owner).
- Limits: 256 MB minimum (my call), maximum the drive's size; refused values are explained.

## Agent and storage
- Settings JSON gains (names are the builder's call): `cache: { netdrive_max_mb,
  netdrive_dir, cloudfiles_max_mb }`. Unset = defaults. `settings-check` validates.
- New allow-listed methods (`cmd/pcs-tray/agent.go`): cache status (usage, limits, last
  cleanup, pending change), save cache settings, clear cache (target: netdrive or
  cloudfiles, `confirm: true`). Builder names them.
- Rollback: the previous version ignores the new keys; the Network Drive falls back to 10 GB
  in its default folder; Cloud Files folders stop being freed automatically. The fork
  counter is additive.

## Tests
- Cleanup policy (unit, fake scan and fake free): threshold 95%/90%, oldest first, pinned
  excluded and counted separately, refusals skipped once, nothing freeable stops cleanly,
  one event per check, triggers coalesce, engine restart detected from a lower counter.
- Real Cloud Files (existing `internal/ondemand` real-CFAPI tests style): an over-limit
  check frees the oldest downloaded files and never an open, dirty or pinned one; freed
  files re-download on open.
- Fork: `hydrated_bytes` grows by the hydrated size (regression test, PATCHES row).
- Network Drive: mount arguments (size, age, location), location validation (inside a sync,
  network drive, not writable, Stratus subfolder only), change and Clear cache wait for
  pending uploads, location move deletes only the old Stratus subfolder.
- Owner: Settings page look; a real P: drive with a small limit.

## Left to the builder
Names of settings keys and methods; exact scan implementation and how often the status is
read (existing reads are enough); the presets; how the "approximate order" note is
detected (`fsutil behavior query disablelastaccess` or the volume's setting through the
API); whether a skipped open file gets a short follow-up check.

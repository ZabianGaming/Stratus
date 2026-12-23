# ADR-0022: Cache settings and automatic Cloud Files cleanup

Status: **Accepted 2026-12-16 (owner request); released in v0.3.0 (2026-12-23).** Amends
ADR-0007 (Cloud Files eviction is now automatic) and ADR-0019 (the Network Drive's cache
size and folder are settings). Design: `docs/superpowers/specs/2026-12-16-cache-design.md`.
Tracks the cache item of issue #9.

## Context
Opened files should open quickly next time without piling up on the PC. Two places keep
downloaded copies: the Network Drive (rclone's file cache, fixed at 10 GB, one-hour age
limit, no setting) and Cloud Files folders (Windows keeps a downloaded file inside its
placeholder; nothing freed them automatically, ADR-0007).

## Decision
- **Settings → Cache** with two parts and separate limits, both **2048 MB** by default
  (minimum 256 MB, at most the drive's size):
  - **Network Drive:** size, **location**, usage bar, **Clear cache**. rclone frees the
    least recently used closed files; `--vfs-cache-max-age 87600h`, so only the size
    decides (no "keep files for" setting: the owner dropped it).
  - **Cloud Files folders:** one limit shared by all of them, usage bar ("Always keep"
    files shown separately, never counted or freed), **Clear cache**.
- **Cloud Files cleanup (agent, approach 1):** above 95% of the limit, free the files used
  longest ago (Windows' last-access time) down to 90%, one at a time through the engine's
  `ondemand/free`, which refuses pinned, open and unsaved files; a refusal skips that file.
  One Activity event per folder per cleanup.
- **When it checks:** only on events: the engine's download counter changed (fork P-11
  `hydrated_bytes`, read with the status the agent polls locally once a minute), Stratus
  started, disk space became low (`min_free_gb`), the limit changed, and once a day as the
  mandatory safety check. No pCloud traffic.
- **Network Drive changes** (size, location) and its Clear cache restart the drive, only
  when nothing is waiting to upload; otherwise a change waits and applies by itself once
  uploads finish, and Clear cache is refused with the reason. A Cloud Files limit change
  applies at once without a restart.
- **Location rules:** a folder on a fixed drive of this PC (not network, not removable, not
  the Network Drive), outside every sync, writable. Stratus only writes, clears or deletes
  `<chosen>\Stratus cache\<drive>` (or the default `<home>\vfs\<drive>`). Moving empties
  the cache. An unavailable location keeps the drive off with the reason; no silent
  fallback.
- **Files written to P: that are not uploaded yet are never deleted** (rclone marks them
  `Dirty` in `vfsMeta`; unreadable entries count as not uploaded). Clear cache and a move
  are refused while the drive is on but not running and such files wait. A move whose old
  folder still has them mounts on the old folder until they are uploaded, then restarts on
  the new one by itself. A deferred change is kept on disk (`cache-deferred.json`, drive
  fields only), survives restarts and expires after a day with an Activity entry.
- The location is validated against resolved paths (junctions, substituted drives) and the
  drive letters of every sync; it is checked only when it changes, so an unplugged cache
  drive holds only the Network Drive (its page says why and offers Reset to default).
- Cloud Files folders whose engine is not answering are skipped for that check.
- An existing `cache_max_size` on the drive becomes its size; otherwise the new 2 GB
  default replaces 10 GB. **Amended by ADR-0023 (2026-12-17):** the drive's default is
  5 GB; Cloud Files folders stay at 2 GB.

## Evidence
`docs/test-results/2026-12-16-cache.md`: on real Cloud Files placeholders, opening a
downloaded file updates its last-access time and an unopened one keeps it (go/no-go).

## Alternatives
- **Engine-side eviction** (the engine tracks opens through Cloud Files notifications and
  evicts itself): most precise; larger fork change and work on every open. Later, if the
  last-access order proves too coarse.
- **Windows Storage Sense:** days only, set up in Windows, untested with Stratus.
- **One shared limit** for both: rejected; a big file on P: would push out Cloud Files
  downloads.
- **A fixed timer** (every 15 minutes, or adaptive): rejected by the owner; events cover
  growth, the daily check covers the rest.

## Tests
`internal/cache` (order, 95/90 thresholds, ties, nothing freeable, scan of pinned and
cloud-only files); `cmd/pcs-agent/TestCleaner*` (checks only on counter changes, engine
restart, oldest across folders with one event each, refusals tried once, triggers
coalesce, daily, low space, Clear); real Cloud Files `internal/ondemand/TestOpeningA…`,
`TestStatusReportsHydratedBytes`, `TestOverLimitCleanup…`; fork
`TestHydratedBytesCountsCompletedHydrations`; Network Drive arguments, location rules, only
Stratus folders cleared or deleted, changes wait for uploads, unavailable location, legacy
size; unuploaded drive files kept on clear, move and restart (`TestClearCacheRefusedWhileUnuploadedFilesWait`, `TestCacheMoveRefused…`, `TestMarkersKeepUnuploadedFiles`); letter and junction aliases refused; deferred changes survive restarts and keep a later Cloud Files limit; dashboard methods (`cache-status`, `cache-save`, `cache-clear`). Owner: the page, a
real P: with a small limit, a real Cloud Files folder over its limit.

## Rollback
The previous version ignores the `cache` settings key: the Network Drive returns to 10 GB in
its default folder and Cloud Files downloads stop being freed automatically. The fork
counter is additive.

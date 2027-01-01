# ADR-0023: Network Drive speed: stable identity, smaller read-ahead, a saved index

Status: **Accepted; parts 1 and 2 released in v0.3.0 (2026-12-23).** Part 1 implemented
2026-12-17; part 2 (plan `docs/superpowers/plans/2026-12-17-drive-index.md`) 2026-12-18 to 2026-12-22.
Amends ADR-0019 (Network Drive) and ADR-0022 (the drive's default cache size). Part 2 extends
the fork beyond `ondemand` (ADR-0003); AGENTS.md changes with it.

## Context
On the owner's real library (2026-12-16/17) folders on Stratus's drive opened slowly
(about 10 s for a 118-photo folder in Details view after a restart; "Working on it…") and
previews loaded slowly; pCloud Drive has neither problem. Evidence, all read-only:
- **Identity changes every start.** WinFsp picked a new volume serial at each mount
  (`CB2A-CBC1` → `D795-7813`) and rclone gives files IDs from a counter in the order it meets
  them (`0x53`, `0x54` → `0x8e`, `0x8f` for the same photos; `vfs/vfs.go newInode`, passed
  as `st_ino` → WinFsp `FileInfo->IndexNumber`). Windows saw a new disk with new files and
  read every file again for previews and details (date taken, dimensions).
- **16 MB read past every read.** rclone's cache downloader keeps a window of
  `--buffer-size` (default 16 MiB) ahead of each read (`vfs/vfscache/downloaders`). Previews
  read small scattered parts of many files; pCloud's library reads ahead 16 KB for scattered
  reads and grows 128 KB → 16–64 MB only for sequential reads (`pclsync psettings.h`).
- **Cache trimmed once a minute** (`--vfs-cache-poll-interval` 1m): the log showed 488 MiB
  against a 256 MiB limit, cut to 250 MiB at the next check; 84 files open at once (Explorer
  building previews) cannot be removed.
- **Listings are fetched per folder and kept 5 minutes,** empty after every start. rclone's
  pCloud backend does follow pCloud's change feed (`ChangeNotify`, long-poll `diff`), but
  it starts from "now" at every start and notifies only an item's new location (a move
  leaves the old folder stale until refreshed). pCloud Drive keeps the whole account's
  metadata in a local database (`pfs.c` readdir/getattr read SQLite) and follows the feed.
- pCloud Drive registers no thumbnail handler (only overlay icons); Windows makes and keeps
  the previews on both drives.

## Decision
**Part 1 (no fork, done):**
- Fixed volume serial per Stratus home and drive: FNV-32a of `stratus-drive|<home, lower
  case>|<name>`, passed as `-o VolumeSerialNumber=<hex>` (WinFsp `fuse.c` option). A test
  home gets its own.
- `--buffer-size 1M` (rclone's minimum window) instead of 16 MiB.
- `--vfs-cache-poll-interval 15s`.
- `--vfs-cache-min-free-space` = Stratus's free-space floor (`min_free_gb`, default 20 GB).
- The drive's default cache size is **5 GB** (pCloud Drive's default); Cloud Files folders
  stay at 2 GB. A saved size (including a legacy `cache_max_size`) is kept.

**Part 2 (rclone fork, proposed), each step measured on the owner's library before the next:**
1. **Stable file IDs.** A copy of `cmd/cmount` in the fork (`fork/pcsmount`, command
   `pcsmount`) reports each item's `st_ino` from its pCloud ID (`f123` / `d123`) instead of
   the counter. Go/no-go: after a restart, a folder opened before opens fast in Details
   view. If Windows still rereads, find what else it checks before step 2.
   *Built 2026-12-17 (fork P-12, branch `drive-index`):* `pcsmount` needs no cgo on Windows;
   all drives run on `pcs-rclone.exe`, falling back to the official rclone (one
   `mount-engine-fallback` event) when it is missing. *Measured 2026-12-18*
   (`docs/test-results/2026-12-18-drive-speed.md`): IDs stay the same across a restart (go);
   listings take about 0.2 s per folder cold; the slow part is Explorer reading photo
   properties, 28 s for 118 cached photos, because every first open of a file calls pCloud's
   `checksumfile` for its MD5 to compare the cache fingerprint.
   *Built 2026-12-18 (fork P-13):* the fork's mount marks the hash slow when the drive runs
   with `--vfs-fast-fingerprint`, so cached files are checked by size and modified time (a
   file changed in pCloud with the same size and modified time would be missed; pCloud sets
   the modified time on upload). Listing a folder prefetches the start and end (64 KB each)
   of up to 300 photos and videos, 4 at a time, newest folder first, each folder at most once
   per 10 minutes. Measured: a revisited folder's details 28 s → 4 s; a first visit
   123 s → about 46 s, bounded by pCloud's download rate to the PC (about 1–1.6 MB/s;
   12 at a time gained nothing). The cache's 1 MB read-ahead brings about 420 KB per photo;
   reading only the ranges Windows asks for is the next lever for first visits.
2. **Saved index.** A fork backend `pcsindex` wraps the pCloud remote: the whole account's
   metadata in a local bbolt file, built by one recursive `listfolder` on first use, then
   kept current from pCloud's `diff` feed resuming at the saved `diffid` (a restart fetches
   only changes). Listings are served from the index; moves notify both the old and new
   folder; a feed reset rebuilds from a fresh listing; a full re-list runs daily (events are
   hints only). The drive keeps listings without a time limit.
   *Built 2026-12-18 (fork P-14, branch `drive-index`):* the first build uses the wrapped
   remote's own recursive listing (pCloud rejects `listfolder folderid=0 recursive=1`; rclone
   already works around it), so names always come out as the drive shows them. A feed batch
   never edits the index by itself: it names the folders to re-list (each event's parent
   and the item's old parent), and the feed position advances only after they are applied.
   A refused log-in stops the feed (no retries with a bad token); a rate limit pauses it an
   hour; a locked or unreadable index leaves the drive working without it; another account's
   index is wiped; signing out deletes it. Only the network drive on `pcs-rclone.exe` mounts
   it (`:pcsindex,remote='pcs:',index_path='<home>\index\pcloud.db':`, `--dir-cache-time
   8760h`). rclone's own pCloud feed (still used without the index) ignores folders the
   drive has not opened since start and does not refresh the folder a file left.
   *Sandbox live check passed 2026-12-18* (`fork/pcsindex/live_test.go`, the sandbox folder
   recreated as `/pCloud Sync Test`): built in 0.7 s; a folder and a file made directly in
   pCloud reached the index through the feed. Build time and size on the real library are
   the owner's check.
3. **Header store** (replaces "adaptive read-ahead"; measured 2026-12-18,
   `docs/test-results/2026-12-18-explorer-reads.md`). Explorer's details read 64 KB at the
   start and 64 KB at the end of a JPEG, HEIC or MP4 (only the start of a MOV with its index
   first, the whole file for PNG); Windows asks in 64 KB blocks even with direct I/O, so
   128 KB per photo is the floor (about 7.5 GB for 60,000 photos). `pcsmount` keeps these
   ranges in a store of its own, separate from the file cache and written as soon as they
   are fetched, fetches only them on a first visit (fork P-15), and fills them for the whole
   library in the background from the index (fork P-16). The 4 s revisit measured before
   was files downloaded again after a stop: the VFS cache records a file's ranges only when
   its handle closes, 5 s after use; with the records written, a revisit of 118 cached
   photos takes 0.77 s.
   *Built 2026-12-18 (P-15, P-16):* entries are written when fetched (a stop loses none:
   revisit 0.3–0.5 s whatever the stop); head and tail are fetched at the same time, files up
   to 1 MB whole; pCloud's file servers ignore a second range in one request, so a first
   visit stays bounded at about 3 photos/s (60 camera photos 38.5 s → 25.8 s with prefetch).
   The background fill (on by default, 2 requests/s, only after 2 minutes without reads,
   newest first, stops when the 4 GB store is full) made a never-opened folder of 60 photos
   show its dates in 0.76 s on the sandbox. The owner's library (about 60,000 images) needs
   about 7.5 GB and about 2 days of idle time; the size is a setting.
   *Built 2026-12-20 (P-17):* the owner's first real-library run (54,118 items indexed in
   about 13 s; 37,196 photos and videos to fill) showed older folders still slow on a
   first visit, since the newest-first fill reaches them last. The fill now takes the part
   of the library being browsed first: a listed folder with photos or videos makes its
   parent the browsed part (opening `2015/Trip` readies the rest of `2015`), filled newest
   first after only 10 s without reads, then the fill returns to the whole library;
   browsing also ends its 10-minute rest. Same requests and rate, only the order changes.
   *Changed 2026-12-21 (P-18):* on the real library the store reached its 10 GB limit at
   31,331 of 37,196 photos: the 11,444 photos up to 1 MB, kept whole, took 7.72 GB. Files
   are now kept whole only up to 256 KB (at most twice the 128 KB of ends); older whole
   entries are cut to their ends at the next start, from the bytes on disk, without
   downloads, before the fill resumes. The whole library then needs about 4.7 GB. Cost:
   a medium thumbnail of a 256 KB–1 MB photo downloads on its first view. Also: the drive
   no longer logs an error for Windows' link query at start, nor the cache's unchanged
   15-second "cleaned" line.
   *Built 2026-12-21 (P-19):* after the trim the real library's 37,196 photos and videos
   took 4.5 GB. Explorer reads PNG, GIF and BMP whole even for details, so they were not
   stored; the library's 3,964 PNGs total only 2.05 GB (GIF and BMP 0.09 GB). They are now
   kept whole up to 16 MB each (one request per file), filled like photos; the store then
   holds about 6.6 GB. Entries are written with a new magic (`PCSHDR02`) so the P-18 trim,
   which cuts only older (`PCSHDR01`) whole entries, never cuts a PNG. Office documents and
   PDFs: measure Explorer's reads in thumbnail and pane views first (next step).

The fork keeps its rule of adding packages only: no tracked rclone file is edited; the
copied `cmount` is re-copied and re-patched on each rclone re-pin.

## Amendment 2027-01-01: the drive does not wait for the header store (P-23)
**Why:** the owner's drive took 2 to 4 minutes to appear on the first start after a break, and seconds
on a restart. The store opened each of its 23,500 entries before the mount. The first open of a file
is slow (most likely the virus scanner), later ones are not.

**Decision:** mount first and read the entries in the background.
- Until an entry is read, asking for it reads that one file, so stored photo details are still served
  from this PC and never downloaded again.
- Whatever is looked up, written or removed meanwhile stands; the loader skips it.
- The size limit, the trim of old entries (P-18) and the background fill wait for the load, because they need to
  know everything stored. New entries can pass the limit until then.
- If the folder cannot be read, nothing is added to it and photo details come from pCloud.

Alternatives: one index file for the store (fastest, but a second record that can disagree with the
files after a crash); opening files in parallel (still makes the drive wait).

The agent reports the drive as `starting` until Windows has its letter; before, a running process was
enough. Turning the drive off still checks for uploads left from the last run in that time.

**Evidence** (development PC, real WinFsp mount of a local folder, 23,500 new 4 KB entries, two runs
each): first start 12.3 s before, 0.15 s after; restart 1.0 s before, 0.14 s after. The background
read took 11 s and 0.9 s. The minutes seen on the real library were not reproduced; the log now has both
times (`drive … ready`, `headers: … entries read`).

**Rollback:** call `openHeaders` instead of `newHeaders` in `newHeaderStore` and drop the load in
`startFill`. The files on disk are unchanged.

## Consequences
- The drive moves from the official rclone build to `pcs-rclone.exe`; the official
  `rclone.exe` stays for bisync and mirrors.
- New fork code to carry on each rclone update: the `cmount` copy (about 1,000 lines, one
  change) and the `pcsindex` backend.
- The index holds names and sizes of the whole account on disk under the Stratus home
  (same protection as the rest of the home; no file contents).

## Alternatives
- **rclone `vfs/refresh recursive=true` at each start with a long `--dir-cache-time`**
  (common for media servers): no fork, but every start reloads the whole account and moves
  stay stale until the daily refresh. Kept as the fallback if `pcsindex` slips.
- **Our own file system** (like pCloud's CBFS): fastest, largest effort, commercial driver
  or a new one. Not now.
- **Serving pCloud's server-side thumbnails** through an Explorer thumbnail handler:
  previews before a file is ever read, but a shell extension (AGENTS.md: optional only). Later.

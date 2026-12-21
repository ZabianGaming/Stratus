# What Explorer reads from photos and videos, and where a revisit's time goes (ADR-0023, plan Task 7)

Date: 2026-12-18. Windows 11 Pro 26H2, `pcs-rclone` from branch `drive-index` (fork P-12–P-14).

## Method
Generated samples (no owner files): a 4032×3024 JPEG with EXIF date and an embedded
160×120 thumbnail (5.6 MB), the same image as HEIC (no embedded thumbnail, 7.5 MB) and PNG
(13.5 MB), a 20 s 1080p MP4 with its index (`moov`) at the end and the same as a MOV with
the index at the start (16 MB each). No camera RAW sample. Each run mounted a fresh local
folder with `pcs-rclone mount` (`--vfs-cache-mode full`, `--buffer-size 1M`,
`--vfs-fast-fingerprint`, a new volume serial so no Windows cache applied, `--log-level
DEBUG`) and read through the shell what Explorer shows: the Details columns ("Date taken",
"Dimensions", "Media created", "Length", via `Shell.Application`), and thumbnails at 96 and
256 px (`IShellItemImageFactory`, thumbnail only). Reads were taken from the mount's log.

## What is read
| Type | Details view | Medium thumbnail (96 px) | Large thumbnail (256 px) |
|---|---|---|---|
| JPEG (EXIF + embedded thumbnail) | first 64 KB + last 64 KB | first 64 KB + last 64 KB | whole file |
| HEIC (no embedded thumbnail) | first 64 KB + last 64 KB | whole file | whole file |
| MP4 (index at the end) | first 64 KB + last 64 KB | first 192 KB + last 64 KB | same |
| MOV (index at the start) | first 64 KB | first 128 KB | first 128 KB |
| PNG | whole file | whole file | whole file |

- Windows asks in 64 KB blocks: the property readers read 64 KB buffers. With `--direct-io`
  (no Windows file cache) the reads are identical, so 64 KB at each end is the smallest
  the drive can be asked for; 16 KB is not reachable from the drive side.
- Details view opens each file 16 (JPEG) to 24 (HEIC) times: about 96 calls per photo into
  the drive (16 opens, 16 closes, 32 attribute reads, 8 reads).
- So a photo's details need about 128 KB stored; 60,000 photos about 7.5 GB. PNG needs the
  whole file and is left out of any header fill.

## Revisit after a restart
- Local folder, 118 JPEGs, cache warm, first pass after a restart: 0.59 s for "Date taken"
  (1.9 s for four columns); the same files on plain NTFS: 0.12–0.20 s. Repeated passes in
  the same mount: 0.43 s for four columns.
- Sandbox (`/pCloud Sync Test/revisit118`, 118 photos of 660 KB): empty cache 62 s; after a
  restart **4.9 s** when the drive was stopped 1 s after the previous pass, **0.77 s** when
  it was stopped 8 s after. With the short stop, 8 photos were downloaded again on every
  restart (8 `getfilelink` + 8 downloads, about 0.9 s each): the cache writes a file's
  record (which ranges it holds) only when its last handle closes, 5 s after the last use
  (`--vfs-handle-caching`), and stopping the process (the agent ends the drive's process)
  loses records not yet written. That is the 4 s measured on the owner's library.

## Consequences (ADR-0023, plan Task 8)
- Header store sizes: 64 KB at the start of every photo and video type, 64 KB at the end
  of JPEG, HEIC/HEIF, AVIF, MP4/M4V/MOV/3GP and camera RAW types (RAW unmeasured; head and
  tail assumed). PNG, GIF, BMP: not stored (whole file read).
- Header entries are written as soon as they are fetched, so a stop loses none.
- A revisit's remaining cost on cached data is the mount's per-call overhead (0.6–0.8 s
  for 118 photos), not pCloud.

## Header store measured (fork P-15, sandbox)
Sandbox `/pCloud Sync Test/large60`: 60 copies of the 5.6 MB JPEG; "Date taken" for all,
each run from an empty cache, the drive stopped 1 s after each pass.

| Setup | First visit | Revisit after a restart |
|---|---|---|
| Before (VFS cache only) | 38.5 s | (4.9 s on the 118-photo folder: re-downloads after a stop) |
| Header store | 31.6 s | |
| Header store + prefetch, 4 at a time | 27.8 s | |
| Header store + prefetch, 8 at a time | 25.8 s | **0.3 s** |

- About 3 requests per photo (a download link, then the start and the end at the same
  time); runs reached about 7 requests/s, pCloud's rate for this PC (about 9/s measured
  before). pCloud's file servers ignore a second range in one request (asked for
  `bytes=0-65535,-65536`, got only the first 64 KB), so 3 per photo is the floor: a
  first visit is bounded at about 3 photos/s; the background fill (Task 9) removes it.
- Files up to 1 MB are kept whole with one request (the 118-photo folder of 660 KB
  photos: 76 s with two ranges each, one after the other, before this rule).
- A revisit no longer depends on how the drive was stopped: entries are written when
  fetched.

## Background fill measured (fork P-16, sandbox)
The drive mounted over the saved index with `--header-fill` (2 requests/s), no folder
opened: the fill stored 177 of the sandbox's 178 photos (84.9 MB) in 9 minutes (about 0.8
requests/s in practice: each request takes about 0.4–1 s), then a folder never opened
before showed all 60 dates in **0.76 s** (31.6 s with the header store alone, 38.5 s
before). At that pace 60,000 photos take about 2 days of idle time.

## 2026-12-21: header store on the real library (owner's PC, read-only measurement)

After about 40 hours of the background fill with a 10 GB limit: 31,331 of 37,196 photos and
videos stored and the fill stopped as full (95 % of the limit). On disk: 11,444 entries
for files up to 1 MB, kept whole, used 7.72 GB; the other 19,887 entries (start and end,
128 KB each) used about 2.5 GB. Change (fork P-18): whole only up to 256 KB; older whole
entries trimmed at start. Estimated result: about 4 GB for the stored photos, about 4.7 GB
for all of them. Drive log over the same time: 6 change-feed timeouts (each retried after
2 s), one listing of Stratus's own lease folder after it was removed (retried, recovered),
the rclone link-query error at each start (now silenced) and about 9,600 unchanged
cache lines (now dropped).

# Network Drive speed: go/no-go measurement for stable file IDs (ADR-0023 part 2)

Date: 2026-12-18. Owner-approved, read-only, on the owner's real library.
Build: branch `drive-index` at `efea0ce` (`pcs-rclone` with `pcsmount`, fork P-12).

## Method
Stratus was not running. The drive alone was mounted twice in a row with `pcs-rclone mount`
(`--read-only`, the agent's Part 1 flags, a scratch cache folder, `--log-level DEBUG`), the
process stopped between runs (a restart). Each run: list each folder level down to a
118-photo folder six levels deep, read file IDs (`fsutil file queryfileid`), read the
"Date taken" column for every photo through `Shell.Application` (what Explorer's Details view
does in a photo folder), then read the first 64 KB of every photo. Run 1 had an empty cache,
run 2 the cache run 1 left.

## Results
| | Run 1 (empty cache) | Run 2 (restart, cache kept) |
|---|---|---|
| Mount ready | 0.90 s | 0.48 s |
| List each of 7 levels | 0.18–0.28 s each (1.5 s total) | 0.17–0.28 s each (1.4 s total) |
| File IDs | pCloud IDs (files `0xf…`, folder `0x4000…`) | **identical to run 1** |
| "Date taken" for 118 photos | **122.9 s** | **28.1 s** |
| First 64 KB of 118 photos | 0.49 s | 0.56 s |

- **Stable IDs work** (go for P-12): the same files and folder had the same IDs after the restart.
- **Listings are not the bottleneck:** about 0.2 s per folder from pCloud, cold.
- **Reading photo properties is.** Explorer opens each photo about 5 times (592 opens, 589
  reads for 118 files). Every open of a cached file makes the VFS cache compare the file's
  fingerprint (size, modified time, **MD5**) with pCloud's (236 checks). pCloud's listing has
  no MD5, so the first check of each file calls pCloud's `checksumfile` API
  (`backend/pcloud/pcloud.go` `Object.Hash` → `getHashes`): one round trip per photo, one
  after another, about 0.2 s each. That is the 28 s with every byte already cached.
  `--vfs-fast-fingerprint` does not skip it: rclone skips the hash only for backends that
  declare `SlowHash`, and pCloud does not.
- Run 1 adds the downloads: the property reader reads the start and the end of each photo
  (1,579 chunk reads), about 1 s per photo one after another.

## Consequence
Next: fingerprints without the MD5 call (a fork wrapper that declares `SlowHash`, mounted
with `--vfs-fast-fingerprint`, so a cached file is checked by size and modified time). See
ADR-0023.

## Second measurement: checksum fix and prefetch (fork P-13)
Same method, same folder, `pcs-rclone` built from the branch with P-13: the fork's mount
marks the hash slow, the drive mounts with `--vfs-fast-fingerprint`, and listing a folder
prefetches the start and end (64 KB each) of its photos and videos in the background.
Each "empty cache" run started from a deleted scratch cache.

| Run | Cache | Prefetch | "Date taken" for 118 photos |
|---|---|---|---|
| 1 (before P-13) | empty | – | 122.9 s |
| 2 (before P-13) | kept (restart) | – | 28.1 s |
| 8 | empty | off | 74.2 s |
| 3 | empty | 4 at a time | 50.4 s |
| 6 | empty | 4 at a time | 45.9 s |
| 5 | empty | 12 at a time | 45.4 s |
| 7 | empty | 12 at a time | 47.7 s |
| 4 | kept (restart) | 4 at a time | **4.0 s** |

File IDs and listing times as in the first measurement; no `checksumfile` call any more.

**Why a first visit stays near 45 s: pCloud's download rate to this PC.** Timed requests
(`--dump headers`, run 6, 4 at a time): `getfilelink` median 0.42 s (once per photo),
file-server GET median 0.46 s (twice per photo: start and end). With 12 at a time (run 7)
each request took three times as long (1.39 s and 1.34 s), so the total stayed at about 9
requests/s and about 1 MB/s. One stream of a large file read 1.6 MB/s from pCloud, while
the same PC downloaded 31 MB/s from a public speed test. About 50 MB came down per run
(about 420 KB per photo, the cache's read-ahead beyond the 64 KB asked for), so a first
visit is bounded by bytes, not by requests. Fewer bytes per photo would be the next lever
(reading only the ranges Windows asks for, as pCloud Drive does with its 16 KB random
read-ahead); more parallel reads would not.

Decision: keep 4 at a time (12 gained nothing and costs more requests).

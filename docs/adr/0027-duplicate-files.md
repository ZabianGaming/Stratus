# ADR-0027: Duplicate files from the drive's index

Status: **Accepted 2026-12-31 (owner asked for the implementation after the design review); checked by the owner on the real library; released in v0.4.0 (2027-01-01).**
Issue #13. Builds on ADR-0023 (the saved index) and the route of ADR-0025 and ADR-0026.

## Why
Photo libraries collect copies (re-imports, phone backups, shared folders). pCloud's listings
carry a 64-bit content `hash` for every file, so copies can be found without downloading.

## Goals
- List files with identical content anywhere in the account, most extra bytes first.
- Never call two files duplicates on the listing hash alone.
- Never delete, move or change a file. Clean-up, if it comes, needs its own ADR: pCloud's trash,
  the owner picks the copy to keep, and the existing deletion thresholds.

**Not included:** similar photos, automatic deletion.

## Where the hash comes from
rclone's pcloud objects drop the hash.
1. **List through pCloud's `listfolder` in the fork (chosen).** `fork/pcsindex/list.go` serves the
   first build, the daily listing and the refresh of folders named by the change feed. Every
   listing brings the hash with the size and time it belongs to.
2. Keep rclone's `ListR` and add a second pass for hashes: twice the requests, and hashes from one
   moment would have to be matched to sizes from another.

Classification: EXTEND (`fork/pcsindex`, `fork/pcsmount`; rclone's `backend/pcloud/api` types and
name encoding are reused; no tracked rclone file edited).

**Requests.** pCloud refuses a recursive listing of the account's top folder (rclone issue 9315),
so a full listing is one request for the top and one per top-level folder, the same as rclone's.
A scoped root takes one. Shared folders are included, as before (`noshares` is not sent).

**Failing closed.** An answer that is not the folder asked for is an error, never an empty
folder. One failed folder fails the whole listing and the old index stays. Server faults and broken
connections are tried three times; a refused login or a rate limit never is.

## The index
- A file gains an optional hash (`h`). 0 means unknown, and such files are never compared.
- **Older indexes** are listed again in full once at the next start, while the drive keeps
  serving the old one. `hashed` equals `listed` only when this version made the listing, so going
  back to an older version and forward again is noticed too.
- A write through the drive clears the file's hash, also when size and time stay the same. The
  change feed brings the new one.
- Checksums are kept in a `sums` bucket and count only while the file has the same hash and size.
  They are dropped with the index at sign-out or for another account.

## Finding duplicates
1. One pass over the index groups files by hash and size. Empty files are left out.
2. **Find duplicates** starts a scan in the drive's process: `checksumfile` for each file in a
   group of two or more, one at a time with a 250 ms pause, largest groups first.
3. Files with equal checksums (SHA-256 in Europe, SHA-1 in the US) are duplicates.

Results are worked out from the index and the saved checksums at every request, never stored. A
deleted or edited copy therefore disappears by itself, and a scan that stopped continues where it was.

| During a scan | What happens |
| --- | --- |
| The file changed or is gone, or pCloud refuses that one file | Skipped and counted |
| Rate limit | Stops; starting again sends nothing for an hour |
| Login refused | Stops; nothing is sent until the drive restarts |
| Three failures in a row | Stops; can be continued |
| Drive turned off | Stops before the index closes |

## The page
**Duplicate files**, under Folder sizes: Find duplicates / Stop, progress, the total of extra
copies, and groups with each copy's name, folder, date and Show in Explorer. 50 groups at a time, up
to 100 copies per group; an answer stays under 200 KB. The total is called extra copies, not space
that would be freed: folders shared by others do not use this account's storage.

One allow-listed agent method, `drive-duplicates` (`offset`, `scan`: start or stop) → rc
`pcs/duplicates`. Only `start` ever asks pCloud. Names are not logged.

## Evidence
2026-12-31, sandbox (182 items): built in 0.8 s; the new listing took 106 ms and rclone's 110 ms,
one request each, and both gave the same IDs, parents, names, sizes and times. Two planted copies
under different names and folders were found, and a file of the same size was not. Checking
180 files took about a minute, so 10,000 candidates take about an hour.

Generated index of 54,000 files with every file in a group (worst case): 344 ms per answer, asked every
3 s while a scan runs and the page is open. The hash adds about 25 bytes per file to the index
(1.4 MB for 54,000).

2027-01-01: the owner confirmed the page on the real library, a US account. Not measured: the first listing and the scan
time there. Not checked separately: shared folders.

On a copy of that index (81,340 items, 20,750 files left to compare): 224 ms per answer; a folder
listing took under 1 ms with five answers and checksum writes running at once; saving a full listing
took 11 s. The drive's process was killed three times that night because its health check timed out.
The agent's own timers ran up to 15 s late at those moments, so the PC was stalled; the index did
not cause it.

## Rollback
Remove the tab and the allow-listed method. To go back to rclone's listings, drop the `apiLister` line
in `newIndexFs`. Older versions ignore the extra field and bucket.

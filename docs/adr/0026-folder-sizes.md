# ADR-0026: Folder sizes from the drive's index

Status: **Accepted 2026-12-27 (owner approved the design); checked by the owner on the real library and merged to `main` 2026-12-30; released in v0.4.0 (2027-01-01).**
Issue #12. Builds on ADR-0023 (the saved index) and reuses the route of ADR-0025 (search).

## Why
Neither Explorer nor pCloud's website shows how big a folder is with everything in it without
walking it. The Network Drive's index already holds every file's size and folder on this PC.

## Goals
- See what takes space: a tree of folders and files, largest first at every level, that can
  be followed down several branches at once.
- No pCloud requests and no downloads. Works offline once the drive has its index.

**Not included:** a treemap (owner's decision), deleting or moving from the page, sync folders
on the PC, sizes in Explorer's own columns. **Must never happen:** partial totals shown as
complete, falling back to listing pCloud, folder names in a log or journal.

## The page
A **Folder sizes** tab under Network Drive.

```
Folder sizes                                                      [Refresh]
Name                    Size      Share of parent    Files
▾ My pCloud            1.4 TB                        54,210
  ▾ Photos             820 GB    ███████░░░  59%     41,900   [Show in Explorer]
    ▸ 2023             210 GB    ███░░░░░░░  26%      9,800
    ▸ 2022             185 GB    ██░░░░░░░░  23%      8,100
  ▸ Videos             430 GB    ███░░░░░░░  31%        620
    archive.zip         30 GB    ░░░░░░░░░░   2%
    1,240 smaller items  2 GB    ░░░░░░░░░░  <1%
```

- The top level is open at first. Clicking a folder opens or closes it in place; its contents
  are asked for when it is first opened.
- Folders and files are listed together, by size, then by name.
- A folder shows its 200 largest items, then one row with the number and combined size of the
  rest, so the rows always add up to the folder.
- "Show in Explorer" selects the item on the drive, as in search.
- **Refresh**, and opening the tab, read every open folder again and keep them open. The page
  does not refresh by itself while it is open, so rows do not move while they are being read.
- Folder rows are real buttons that report open or closed, so the tree works from the keyboard
  and with a screen reader. A narrow window hides the share and file count and scrolls sideways if needed.

## Approaches
1. **Tree, one level per request (chosen).** Small answers, and open branches can be compared.
2. One folder at a time with a breadcrumb (the issue's first idea): simpler, but the parent and
   the other branches disappear on every click.
3. Send the whole tree at once: instant opening, but tens of thousands of rows do not fit the
   agent's pipe (256 KB).
4. Keep running totals in the index: faster, but every change from the feed would have to
   correct all parent folders, and a mistake would stay. Only if timing shows a need.

## How it works
Page → agent (`drive-sizes`) → loopback rc `pcs/sizes` → index, in the drive's process, which
holds the index file locked. Classification: EXTEND (`fork/pcsindex`, `fork/pcsmount`; no
tracked rclone file edited; new row in `fork/PATCHES.md`).

- **Request:** a folder's pCloud ID (none for the top). IDs keep working when a folder is
  renamed or moved while the page is open.
- **Calculation:** one pass over the index in one read transaction adds up each folder's own
  files, then adds each folder to its parents. Every number in an answer is from the same
  moment. Items that do not lead back to the top folder are left out; parent links that form a
  loop end the walk instead of hanging it.
- **Answer:** the folder's size, files and subfolders; the same for its 200 largest items with
  their paths; and the number and size of the rest. It stays under 200 KB: items that do not
  fit are counted in the rest.
- **States:** those of search (`ready`, `building`, `none`, `off`, `starting`, `unavailable`).
  Anything but `ready` shows the reason and no numbers. The page asks again until it is ready.
- **A folder deleted meanwhile:** its row says it is no longer there and offers Refresh.

## Accuracy
- Sizes are of the current files. **The total can differ from the storage figure on the
  Account page:** Trash and older file versions use storage but are not in the index, and
  folders shared by other people are in the index without using this account's storage (pCloud's
  `listfolder` includes them unless `noshares` is sent, and rclone does not send it). The page
  says so in one line. The index does not record who owns a folder, so they are not marked.
- Changes arrive through pCloud's change feed, as for the drive's listings; a file still
  uploading counts once it is in pCloud. The index's `listed` time is only the daily full
  listing, not the last change, so the page does not call it "updated".
- An answer for a folder opened later can be newer than its parent's. Refresh lines them up.

## Testing
- `fork/pcsindex`: nested totals, empty folders, files at the top, the 200 limit and the rest
  row, equal sizes, items without a parent, a loop, moves and deletes from the feed, `building`
  and `none`; rows always add up to the folder. Benchmark with 54,000 items, and folder
  listings while sizes are calculated.
- `fork/pcsmount`: `pcs/sizes` needs the login. `cmd/pcs-agent`: states, bad IDs, answer size.
- Page with made-up data: open, close, refresh, long names, light, dark, narrow.
- Live, sandbox only: totals for `/pCloud Sync Test` match sizes added up from pCloud's own
  listing.
- Owner: the page on the real library.

**Speed target:** under 200 ms for any folder in a 54,000-item index (a search over that many
takes 61 ms). If it is missed, keep the calculated totals in memory until the index changes.

## Evidence
2026-12-27, development PC: the sizes for any folder in a 54,000-item generated index took
40 ms (target 200 ms; search 90 ms in the same run); listing a 100-file folder meanwhile took
0.18 ms. Live sandbox check passed: size, files and folders equal pCloud's own listing. The
page was rendered with made-up data in light, dark and narrow windows. 2026-12-30: the owner
confirmed the page on the real library. Not checked yet: shared folders in a real account.

## Rollback
Remove the tab and the allow-listed method; the index and the drive are unchanged.

## Later
"Largest files anywhere" is a small addition on the same route.

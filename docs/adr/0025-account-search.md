# ADR-0025: Account-wide search from the drive's index

Status: **Accepted 2026-12-27 (owner approved the design); merged into `main`, not released yet.**
Issue #11. Builds on ADR-0023 (the saved index).

## Why
Finding a file in a large library through Explorer walks every folder. The Network Drive's
index already holds every name, size and date on this PC.

## Goals
- A **search bar** in the header, left of the navigation button (2026-12-27, owner's request;
  it was a Search tab). Typing opens the results page from any page; Escape clears it and goes
  back. The results page is not reopened at the next start.
- Results as you type (from two characters), newest first, at most 200,
  with type, size and modified filters. A click selects the file in Explorer or opens the folder.
- Every word must be in the name; upper/lower case and composed/decomposed accents (files
  uploaded from a Mac) make no difference.
- No pCloud requests. Works offline once the drive has its index.

**Not included:** file contents, sync folders on the PC (Windows Search covers them), any
delete or rename from the results. **Must never happen:** falling back to listing pCloud,
"no matches" when the index was not available, search text in a log or journal.

## Approaches
1. **The drive answers (chosen).** The drive process holds the index file locked, so a new
   rc call `pcs/search` in the fork's mount serves it: page → agent (`drive-search`) →
   loopback rc → index. The same route as `pcs/headers`.
2. A second copy of the index for the agent: more disk, and it can be stale.
3. The agent owns the index and the drive asks it: listings would depend on a second
   process. A rework of the drive for no gain here.

Each search scans the whole index; a name index is added only if timing shows a need.
Classification: EXTEND (`fork/pcsindex`, `fork/pcsmount`; no tracked rclone file edited).

## Behavior
- **Index states:** `ready`, `building` (first listing not finished), `none` (no index: the
  official rclone fallback, a locked file). The agent adds `off`, `starting` and
  `unavailable` (the drive is held or failing). The page explains each one and retries.
- **Limits:** the agent accepts 2 to 200 characters. A reply stays under 200 KB (the
  agent's pipe takes 256 KB); results that do not fit are left out and the page says there
  are more.
- **Opening:** the drive shows characters Windows does not allow (`: ? * " < > |`) as
  private-use characters, so paths are mapped the same way. If a file cannot be reached,
  its folder opens. Opening stays limited to Stratus's own folders and drives.
- **Freshness:** as the drive's listings: pCloud's change feed. A file still uploading
  appears once it is in pCloud.

## Evidence
2026-12-27, development PC: a search over 54,000 generated items took 61 ms; listing a
100-file folder took 0.12 ms with and without searches running. Live sandbox check passed: a file added
directly to pCloud was found once the change feed brought it. A real WinFsp mount opened a
file named with `:` and `?` at its mapped path. Not measured yet: the owner's real library.

## Rollback
Remove the page and the allow-listed method; the index and the drive are unchanged.

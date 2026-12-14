# ADR-0016: Disk-space guard, mirror fit check, dashboard cleanup (issue #2)

Status: **Accepted 2026-12-13 (owner request); implementation on branch `syncs-list`.**

## Context
Owner requests (2026-12-13, issue #2): with syncing working, clean up the dashboard and take
disk space off the owner's mind.

- A sync should simply run, and stop by itself when its drive gets too full (about 20 GB
  free), instead of the owner having to think about space.
- A full mirror should be checked to fit before it starts, so a long first sync never fails
  part-way for lack of space.
- "This PC" drive details belong on the Overview, not in Add sync. The Overview should show
  how full each drive and pCloud are, with bars, and how much space Stratus uses.
- Syncs should be compact boxes like the official client's sync list (folder, pCloud folder,
  Stop), each expanding to show details (last and next run and anything added later).
- Activity wastes space (the time wraps onto two lines); Support/Setup should become one
  Settings page at the bottom of the navigation.

## Decision

### Low-space guard
- `min_free_gb` in settings (default 20). Folder pairs and the full mirror that download
  (`two-way`, `download`; `pairs.Pair.WritesLocal`) do not start a run while their drive has
  less free space; the pair shows **Low disk space** (health: paused, not an alarm) and checks
  again every minute, then continues by itself.
- A running download re-checks every 30 s and is stopped when the drive drops below the
  limit. bisync recovers on the next run (`--recover`), as after any interrupted run. Preview
  never downloads and is not held.
- Upload-only modes (`upload`, `backup`, `mirror`) are not held: they write nothing locally.
- Cloud Files folders download only what is opened or kept, through the engine, so they are
  not stopped; their box shows a low-space warning instead. (Holding hydration would need a
  fork change; not part of this decision.)

### Full-mirror fit check
- Review in Add sync measures the pCloud folder (`remote-size`: `rclone size --fast-list`,
  4 transactions/s, one at a time, in the background because a large folder takes minutes;
  the whole account uses the quota from `rclone about` instead). Saving is refused while it
  measures and when size + `min_free_gb` exceeds the free space of the chosen drive. If the
  size can't be measured, saving is allowed with a warning; the guard above still applies.

### Space shown on the Overview
- **This PC:** every fixed or removable drive with a usage bar and free space, marked with
  the space Stratus's syncs take on it. That space is measured in the background (20 s after
  start, then every 30 min, at the core's low priority) by summing files whose data is on
  this PC; Cloud Files placeholders that are only in pCloud count as zero, and reading their
  attributes never downloads them (verified on real CFAPI in
  `internal/ondemand/TestStoppedRootDetachKeepsDownloadsAndRemovesPlaceholders`).
- **pCloud:** the account's used and free space (`account-usage`: `rclone about`, cached
  10 min).

### Dashboard layout
- Navigation: Overview, Syncs, Conflicts, Activity; **Settings** at the bottom (updates, then
  account and sign-out, then a collapsed Troubleshooting section with the
  diagnostics bundle, agent details and the settings editor). Add sync opens from the Syncs
  page and has three steps (Type, Folders, Review); the "This PC" step is gone.
- Syncs: one box per sync with the folder, the pCloud folder, a status (Up to date,
  Syncing, Paused, Low disk space, Needs review, …), Pause/Resume and Stop. Clicking a box
  expands it (chevron at the bottom right) to show its type, drive letter, last and next
  run, space on this PC, drive space and per-sync actions. Anything that needs the owner
  (first-sync review, held deletions, low space, errors) is shown without expanding.
  Expanded boxes are remembered per viewer.
- Activity: one line per event (time on one line, date only when not today), details in
  the remaining width.

## Alternatives considered
- *Pause roots on low space via the write gate:* the gate holds uploads, not downloads; it
  would not save space. Rejected.
- *A percentage limit:* 20 GB is meaningful on every drive size the owner uses; a setting
  covers exceptions.
- *Measure folder sizes on every status call:* a large mirror takes seconds to walk; the
  status is polled every 3 s. Rejected in favour of the background measurement.

## Failure behavior and rollback
- Free space that can't be read never holds a sync (a full disk then fails the run cleanly,
  and nothing is deleted).
- Measurement errors leave the Overview without the Stratus figure; nothing else depends on it.
- Rollback: the previous version ignores `min_free_gb`; the dashboard is a single file.

## Open (issue #2)
- Cloud Files cache: downloaded on-demand files stay on this PC until the owner frees them;
  automatic eviction of files not opened for a while is a separate decision.
- The 20 GB limit is not shown in the dashboard (owner, 2026-12-13). A later setting may let
  the user choose it; until then `min_free_gb` in the settings file is the only way.

## Future settings (owner notes, 2026-12-13; not started)
- **Cache:** keep file lists, paths, image previews and similar data in a Stratus cache
  with a user-chosen maximum size, a **Clear cache** button next to it, and a user-chosen
  cache location. Needs its own ADR: what is cached, eviction order, never clearing data a
  sync still needs, and moving the cache safely.
- **Speed limits:** optional maximum upload and download speeds (rclone `--bwlimit`, and the
  Cloud Files engine's transfers).

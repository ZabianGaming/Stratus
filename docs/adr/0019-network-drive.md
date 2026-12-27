# ADR-0019: Network Drive page, P: by default, never a second pCloud drive; no drive letter by default for syncs

Status: **Accepted 2026-12-15 (owner request); implemented on branch `network-drive`.**
Amends ADR-0002 (P: was never taken) and ADR-0014's wizard default (letter `L:`).

> **Amended by ADR-0022 (2026-12-16):** the drive's cache size (default 2048 MB, no age
> limit) and its folder are user settings under Settings → Cache.

## Context
Owner requests (2026-12-15):
1. A sync's drive letter is rarely needed. It helps only when a path must stay the same
   while the folder moves (another disk, another mode) or across PCs (apps that store full
   paths: photo catalogs, media libraries, editing projects). The wizard pre-selected `L:`.
2. A **Network Drive** page in the sidebar to turn on and manage pCloud mounted as a drive,
   on **P:** like the official pCloud app. If pCloud is already mounted by something else,
   Stratus must hold off and warn, to protect the existing pCloud drive.

The cloud-only mount already existed (P2-7, `internal/mount`: official rclone + WinFsp,
proven in Phase 2: serves files, writes reach the remote, letter goes when the process dies)
but could be configured only by editing `settings.json`, and never on P:.

## Decision
### Sync drive letters
- Add sync defaults to **No drive letter**; the help says when one is worth it. Syncs still
  never take P: (left for pCloud drives).

### Network drive
- One drive, named `pcloud`, of the whole account (`<remote>:`), volume label
  `pCloud (Stratus)`, default letter **P:**, any free letter D–Z selectable. Turning it on
  or off rewrites only `mounts` in `settings.json` through the checked `settings-save` path
  (the core restarts to apply). Methods: `netdrive-status`, `netdrive-enable`,
  `netdrive-disable` (needs `confirm`), `netdrive-retry`.
- **Never a second pCloud drive.** Turning it on is refused, and a configured drive is
  **held** (not mounted) at every start, while:
  - the official app runs (`pCloud.exe`), whichever letter its drive uses;
  - any other drive's label contains "pcloud" (the official app's "pCloud Drive" on another
    letter, a user's own rclone mount), other than Stratus's own label;
  - the chosen letter is in use (P: is reported as "usually the pCloud app's drive");
  - WinFsp is not installed (the page links to winfsp.dev).
  A held drive starts only when the owner chooses **Try again** and nothing holds it.
- **P: is never inspected.** Stratus only sees that the letter is in use; it never reads the
  official app's drive (data-safety rule). Labels of other letters are read with a 2 s bound
  (a disconnected network drive can hang the call).
- **Boot race.** Right after Windows starts, the official app may not be running yet. Within
  3 minutes of boot the drive waits ("waiting") and decides then, so it does not take P:
  from the official app at sign-in.
- **Appears later.** If the official app or another pCloud drive appears while Stratus's
  drive is mounted, the page and the status warn ("Two pCloud drives"). Stratus does not
  unmount by itself: files written to the drive may still be uploading.
- **Turning off waits for uploads.** `vfs/stats` (`uploadsInProgress + uploadsQueued`) must
  be 0; if the running drive cannot be asked, turning off is refused. The cache folder
  (`vfs/pcloud`) is kept, so anything left there uploads when the drive is turned on again.
- Other mounts in `settings.json` (hand-edited) keep working as before, without the page.

## Alternatives considered
- Mount next to the official app on another letter: two independent caches of the same
  files on one PC can upload conflicting copies; refused.
- Unmount automatically when the official app appears: could cut off uploads in progress;
  warn instead.
- Inspect P: to tell the official app's drive from a USB stick: would touch the official
  client's drive; "in use" is enough to refuse it.

## Failure behavior and rollback
Every refusal leaves settings unchanged and names the reason and the fix. Writes through the
drive do not take the account lease (as before for mounts): like the website, they are
changes in pCloud that syncs pick up. Rollback: remove the page and the four methods; a
configured drive keeps working as an ordinary mount; the wizard's letter default can go back.

## Testing
- `cmd/pcs-agent/TestNetDriveHoldsWhilePCloudIsMountedElsewhere` (app running, pCloud drive
  on another letter, an rclone pCloud mount, P: in use, WinFsp missing; own letter; free
  letter), `TestNetDriveStartsOnlyWhenNothingHoldsIt` (held at start, Try again refused while
  held, starts once clear), `TestNetDriveWaitsAfterBootForThePCloudApp`,
  `TestNetDriveEnableRefusesADuplicateAndSavesOtherwise` (no settings change while held;
  saves P:; turning off needs confirmation).
- `internal/mount`: P allowed, A–C refused; the real WinFsp mount test still passes.
- Probes on the owner's PC (2026-12-15, read-only): WinFsp found, `pCloud.exe` running, P:
  in use and not inspected; result: held, "The pCloud app is running…".
- `TestNetDriveEnableWithoutAnySync` (2026-12-27): a new install has no `settings.json` until
  something is saved, and turning the drive on was refused with "add a sync". It now starts
  from default settings; signed out or with an unreadable file it still refuses.
- Open: the owner's check of the page; mounting P: for real (needs the official app quit).

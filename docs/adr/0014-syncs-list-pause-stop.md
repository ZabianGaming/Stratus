# ADR-0014: Syncs list, Pause/Resume, Stop and drive-letter cleanup

Status: **Accepted 2026-12-13; implementation on branch `syncs-list`.**

## Context
Up to v0.1.0 the Setup wizard **replaced** the device's sync: choosing "Full mirror" overwrote
the pair named `mirror`, choosing Hybrid or On demand overwrote the root named `main`. Three
problems followed (owner report, 2026-12-13):

1. **Stale drive letters.** The agent maps a letter for each root and pair with
   `drive.Ensure` but never removes one. `drive.Remove` existed and was never called, so a
   replaced or removed sync kept its letter (pointing at a folder nobody syncs) until sign-out.
2. **One sync at a time.** The owner wants one full mirror *and* several hybrid/on-demand
   folders, managed like the official client's sync list.
3. **No way to stop or pause** from the GUI. Removing a sync meant editing settings; pausing
   was impossible, and stopping then re-adding a sync costs a new first sync (hours for the
   365 GB library).

## Decision

### Syncs are a list
- The wizard **adds** a sync. Names are unique and generated from the local folder name for
  Cloud Files folders; the full mirror keeps the name `mirror`.
- **At most one full mirror** (the `mirror` pair). *Superseded by ADR-0018: any number of
  non-overlapping full mirrors.* Any number of Cloud Files folders (roots)
  and folder pairs.
- **No two syncs may overlap**, on this PC or in pCloud (ADR-0004), now also enforced between
  Cloud Files roots in pCloud (previously only their local folders were compared). A full
  mirror of the whole account therefore excludes every other sync; a mirror of a folder does not.
- The dashboard's **Syncs** page lists every root and pair with its type, folders, state and
  **Pause/Resume** and **Stop** actions. "Add sync" opens the wizard.

### Pause/Resume (runtime state, no restart, survives restarts)
- Stored in `%LOCALAPPDATA%\PcloudSync\agent\paused.json` (`{"pair:mirror": "<time>", ...}`),
  applied immediately over IPC (`sync-pause`), never by rewriting `settings.json`, so pausing
  never restarts the agent or the engines.
- **Folder pairs and the full mirror:** no run starts while paused (schedule, watcher and
  "Sync now"). A run already in progress finishes; cancelling bisync mid-run would only force
  a recovery run. Resume queues a run at once. The listings (history) are kept, so resuming is
  an ordinary incremental run, not a first sync.
- **Cloud Files folders:** the engine keeps running so files still open (on-demand downloads
  keep working). Changes made on this PC are **held** by the engine's write gate (fork P-08):
  nothing is uploaded, deleted, moved or created in pCloud. Changes from pCloud still appear
  on this PC. Every root now runs with `--write-gate`; without the cross-PC lease the gate
  controller opens it with a local no-op lease, so behaviour is unchanged when not paused
  (writes wait at most one 5 s poll). Holding inbound changes too would need a further fork
  change and is not part of this decision.
- Long pauses are safe but can produce more conflict copies and held deletions on resume;
  both keep the existing protections (both versions kept; large deletions wait for approval).

### Stop (remove a sync; never deletes data)
- `sync-remove {kind, name, confirm}` removes the sync from `settings.json` (keeping
  `settings.json.bak`), records the removal in `removed.json`, and restarts the core.
- **Folder pairs / full mirror:** the local folder and pCloud are untouched. The bisync
  history (`bisync\<name>`) is moved to `removed\<name>-<time>`, so re-adding the same pair
  always starts with a new first sync (preview + approval). Stale listings must never be
  reused: they would turn the gap into deletions.
- **Cloud Files folders:** refused unless the running engine confirms that nothing waits for
  pCloud (no pending changes, no held writes, no held deletions); a folder whose engine is not
  running is refused unless it never registered. After the core restart, before any engine
  starts, the agent runs the engine's `ondemand unregister --force` on the stopped folder.
  Verified on real CFAPI (`internal/ondemand/TestStoppedRootDetachKeepsDownloadsAndRemovesPlaceholders`):
  Windows turns downloaded files into ordinary files, removes the cloud-only placeholders
  (they could not be opened without a provider; the files remain in pCloud), and keeps the
  folders; the remote is not touched. `--force` only skips the engine's own unsynced check,
  which the agent made while the engine was running. A detach that fails (for example, the
  old engine still exiting) is retried and then kept in `removed.json` for the next start.
  An earlier plan for a fork `--detach` option (P-11) was dropped: Windows already does it.

### Drive letters
- The agent records every letter it maps in `letters.json` (`{letter: folder}`). At start,
  before mapping, it removes each recorded letter that no current root or pair uses, **only
  if the letter still points at the recorded folder** (`drive.Remove`). Real drives, network
  drives and anyone else's mapping are never touched.
- First run with no record: letters from `settings.json.bak` are adopted into the record, so
  the letter left behind by the last replaced sync is cleaned up once.

## Alternatives considered
- *Pause by stopping the engine:* breaks opening cloud-only files while paused. Rejected.
- *Pause as a settings field:* every pause would restart all engines. Rejected.
- *Stop with `unregister --force`:* leaves cloud-only placeholders that error when opened, and
  could lose unsynced edits. Rejected.
- *Remove letters by scanning for any mapping to a former folder:* touches mappings the agent
  did not make. Rejected in favour of the record.

## Failure behavior and rollback
- A corrupt `paused.json` reads as "nothing paused" and is reported; syncing continues as before.
- A corrupt `letters.json` means no letter is removed (fail closed).
- A file edited in the second between Stop's check and the engine stopping is not lost: it
  stays on this PC as an ordinary file; only its upload to pCloud is missed.
- Rollback: the previous version ignores `paused.json`, `letters.json` and `removed.json`;
  roots then run without `--write-gate` as before.

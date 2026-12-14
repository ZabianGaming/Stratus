# ADR-0015: Quit stops syncing, pCloud folder dialog, automatic first sync

Status: **Accepted 2026-12-13 (owner request); implementation on branch `syncs-list`.**

## Context
Owner feedback from the first hands-on check of ADR-0014 (2026-12-13):

1. The tray's **Quit tray (syncing continues)** closed only the icon; the agent kept
   syncing in the background. The owner expects Quit to stop Stratus, as the official
   client's Exit does.
2. **Choose…** for the pCloud folder opened a list inside the wizard. The owner wants a
   dialog with a folder tree, like the official client's "Choose pCloud folder", including
   **Create New Folder**.
3. Every folder pair and full mirror waited in `needs-init` for the owner to preview and
   start its first sync. Syncing is now steady enough that a sync the owner set up and
   confirmed in the wizard should start by itself, and stop for review only when something
   needs a decision.

## Decision

### Quit Stratus
- The tray item is **Quit Stratus**. It calls the agent's `quit` method (tray only; not in
  the dashboard's allow-list), then closes the icon.
- The core exits with code 76 (`exitQuit`). The keeper treats it as a stop code
  (`supervisor.Spec.StopCodes`): it does not restart the core and exits 0, so Task
  Scheduler's restart-on-failure does not bring it back.
- Stratus starts again at the next sign-in (logon tasks) or when Stratus is opened.
- Quitting stops every engine and run exactly as a settings save does today: a bisync run
  that is cut off recovers on the next run (`--recover`); a Cloud Files folder keeps its
  pending changes in its engine state, and its cloud-only files can't be opened until
  Stratus runs again (the same as quitting the official client).

### pCloud folder dialog
- **Choose…** opens a modal dialog with a folder tree rooted at "pCloud". Folders load
  when expanded, one listing at a time (the agent paces and caches them, so clicking around
  cannot become burst traffic). **Select** uses the highlighted folder; the root means the
  whole account.
- **Create New Folder** adds an empty folder inside the highlighted one through the new
  agent method `remote-mkdir {parent, name, confirm}`. It only creates a new folder: an
  existing folder of the same name (ignoring case), the agent's own names (`.pcs`,
  `.pcs-*`) and names Windows can't use are refused. It writes nothing else.
- The wizard no longer has a "Create the marker file" checkbox for Cloud Files folders: it
  was required, so it only added a click. Saving the new folder (after the Review step, which
  explains the marker) is the confirmation for `remote-mark`, which still needs
  `{"confirm":true}` and only ever creates the empty `.pcs-root`.

### Automatic first sync (folder pairs and the full mirror)
- A pair that has **never synced on this PC** previews by itself (read-only `rclone
  check`) and, when the preview finds nothing to decide, runs the same lossless initial
  sync as the owner's **Start first sync** (`prepareInit` + `--resync`, account lease
  held).
- "Nothing to decide" (`pairs.FirstSyncProblem`): no file differs between the two sides, no
  file failed to compare, and, for a one-way mirror, nothing exists only in pCloud (the
  mirror would delete it). Files present on one side only are just copied.
- Otherwise the pair stops in `needs-init` with the preview and the reason, exactly as
  before, and the owner previews and starts it. The reason is stored in the pair's work
  folder (`first-sync-review`), so it is not previewed again by itself (a preview of a large
  library takes hours); the owner's Start first sync clears it.
- It never runs for a pair whose sync history is damaged (that stays a manual decision),
  and `--force` (Approve) is never automatic.
- Saving the new sync in the wizard is the owner's confirmation. This narrows the earlier
  rule "only the owner's `pair init` runs `--resync`" (AGENTS.md, ADR-0004): the automatic
  run is a first sync only, with an empty history, after a clean preview.

## Alternatives considered
- *Quit by killing the keeper:* Task Scheduler would see a failure and restart it within a
  minute. Rejected.
- *Ask before quitting:* the official client doesn't; Quit loses nothing. Rejected.
- *Automatic first sync even when files differ (both versions kept):* lossless, but a
  folder full of conflict copies is a decision the owner should make. Rejected.
- *Re-preview a held first sync at every start:* hours of hashing on a large library at
  every settings save. Rejected in favour of the stored reason.

## Failure behavior and rollback
- `quit` on an agent that is already stopped fails quietly; the icon still closes.
- A preview that fails (pCloud unreachable, folder missing) is retried with the usual
  backoff; nothing is written until a preview succeeds.
- An automatic first sync that fails part-way behaves like a failed manual one: no baseline
  is recorded and the next attempt starts over with a new preview.
- Rollback: the previous version ignores `first-sync-review` and the `quit` method, and its
  tray keeps "Quit tray (syncing continues)".

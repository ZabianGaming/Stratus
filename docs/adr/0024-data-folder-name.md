# ADR-0024: The data folder is named Stratus

Status: **Accepted 2026-12-25 (owner request); released in v0.3.1.** Amends ADR-0013 (user
data stayed in `%LOCALAPPDATA%\PcloudSync`).

## Decision
Settings, the login, sync history, caches and logs live in `%LOCALAPPDATA%\Stratus`. Existing
data moves by itself. BUILD: about 200 lines in `internal/agentpath/move.go`; nothing upstream
applies.

- **When.** The keeper moves it, holding its single-instance lock, before anything opens a
  file there. `agent` is moved with one rename on one disk: all or nothing, no copying.
- **If it cannot move** (a file is open), the old folder stays in use (`agentpath.Home`) and
  the next start tries again. This is normal right after an update: Setup itself runs from
  `agent\updates`, so the move happens at the next start, typically the next sign-in.
- **Both folders hold agent data:** nothing is moved or merged; the new one is used and
  `keeper.log` says so.
- **Rollback.** While the active or previous installed version is older than 0.3.1, the old
  name stays as a hidden junction to the new folder, so that version finds its data. The
  first start without such a version removes the junction. A junction of the owner's own is
  left alone.
- **Things that depend on the path.** The Network Drive's volume serial is still computed
  from the old path (a new one would make Windows reread every file). Paths saved before the
  move (cache markers, pending removals) are mapped when read (`agentpath.Rebase`). bisync
  names the history of syncs with very long paths after `<home>\links`; those files are
  renamed.
- `PCS_HOME` instances are never moved.

## Known limits
After a rollback, a sync with a very long folder path asks for a new first sync (its history
has the new name). It fails closed; nothing is deleted.

## Evidence
2026-12-25, real binaries on a throwaway `LOCALAPPDATA`: 0.2.0 created data; 0.3.1 moved it
and kept the setting; 0.2.0 started again and read the same data through the junction; with no
older version left, 0.3.1 removed the junction. Tests: `internal/agentpath/move_test.go`,
`cmd/pcs-agent/TestSavedPathsFollowTheDataFolderMove`, `internal/install/TestHasOlderThan`.

## Rollback of this decision
`Stratus.exe rollback` keeps working through the junction. To return to the old name for good,
swap the two names in `move.go`.

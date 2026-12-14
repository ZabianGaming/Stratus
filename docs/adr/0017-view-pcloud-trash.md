# ADR-0017: View the pCloud trash (read only)

Status: **Accepted 2026-12-14 (owner request); implementation on branch `syncs-list`.**

## Context
The owner's pCloud trash holds too many files for pCloud's website to show, and the official
desktop app has no trash view, so there is currently no way to see what is in it. pCloud's API
has `trash_list` (one Trash folder with its contents; the Trash root is folder 0), plus
`trash_restorepath`, `trash_restore` and `trash_clear`. rclone (v1.76.1) only exposes
`trash_clear` (`rclone cleanup`), so it cannot list the trash.

## Decision
- **EXTEND** `internal/pcloudapi` with `TrashList` (GET `trash_list`, paced like every other
  call, token only in the Authorization header). Nothing calls restore or clear.
- Agent method `trash-list` (allow-listed for the dashboard): fetches one Trash folder in
  the background (the IPC reply limit is 30 s and pCloud has no paging for `trash_list`),
  caches it for 5 minutes, and returns it in pages of at most 200 entries, filtered by name and
  sorted by name, last modified or size. The dashboard polls while `{"loading":true}`. One
  fetch runs at a time, at least 2 s apart, so clicking cannot turn into burst traffic.
- Settings → pCloud account → **View trash** opens a dialog: totals for the folder, a name
  search, sort, folders that open in place with a breadcrumb, **Show more**, and a note that
  the view is read only. The listing shows the item's last-modified time; `trash_list` reports
  no deletion time.
- It uses the signed-in remote's token (`remote` in settings). The trash belongs to the whole
  account, so this view is not limited to any sync folder.

## Alternatives considered
- rclone: no trash listing for pCloud.
- Recursive `trash_list`: one call, but a whole huge trash at once; per-folder listing keeps
  memory and reply size down.
- Restore buttons now: writes to the account; deferred until the owner asks (below).

## Failure behavior and rollback
- Not signed in: the button is disabled; the agent answers "sign in to pCloud first".
- A pCloud error is shown in the dialog; a folder that left the trash meanwhile says so.
  Nothing is retried automatically.
- Memory: a very large Trash folder is held only while fresh (5 minutes) and dropped after.
- Rollback: remove the button and the method; nothing is stored.

## Testing
- `internal/pcloudapi`: `TestTrashListIsAReadOnlyGET` (fake server; GET only, fields parsed,
  missing folder is a not-found error).
- `cmd/pcs-agent`: `TestTrashListPagesFiltersAndCaches` (450 items: folders first, pages of
  200, filtering, one `trash_list` call for all of it, subfolders, a missing folder errors).
- Not yet run against the live account: listing the trash reads the whole account's trash,
  outside `/pCloud Sync Test`, so the first real listing is the owner's own click.

## Open
- Restore (`trash_restore`, optionally to a chosen folder) and showing each item's original
  location (`origparentfolderid`, or `trash_restorepath`). Needs an owner decision; "empty
  trash" stays out unless asked for.

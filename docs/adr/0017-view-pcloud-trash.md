# ADR-0017: View the pCloud trash, and delete from it permanently

Status: **Accepted 2026-12-14 (owner request; password sign-in chosen by the owner after the
live finding below); implementation on branch `syncs-list`.**

## Context
The owner's pCloud trash holds too many files for pCloud's website to show, and the official
desktop app has no trash view, so there is currently no way to see what is in it. pCloud's API
has `trash_list` (one Trash folder with its contents; the Trash root is folder 0), plus
`trash_restorepath`, `trash_restore` and `trash_clear`. rclone (v1.76.1) only exposes
`trash_clear` (`rclone cleanup`), so it cannot list the trash.

## Live finding (2026-12-14, owner-approved read-only calls on the real account)
- `trash_list` refuses the OAuth token Stratus syncs with: result 1000 "Log in required",
  whether the token is sent as a Bearer header or as `access_token` in a POST body. The same
  token lists folders fine. rclone documents the same limit for `cleanup` (needs a username and
  password).
- `listfolder` with `showdeleted=1` does accept the OAuth token and marks deleted items, but
  only those directly inside folders that still exist; it cannot be combined with
  `recursive=1` (1101 "Invalid request"), and a deleted folder cannot be listed (2005). So it
  cannot show the whole trash.
- pCloud reads parameters from a POST form body (checked with `listfolder`), so a session
  token never has to appear in a URL.
- `userinfo` with the OAuth token returns the account id (used for the account check below).
- The owner's first password sign-in got 1022 "Please provide 'code'" from `userinfo`: a
  verification step pCloud adds to some password sign-ins (reported since 2024 by pCloud's
  console client and rclone users after new-device or new-location logins; undocumented).
  Stratus now shows a **Verification code** field and repeats the sign-in with `code`. Where
  the code arrives is not documented; the reported workaround is one sign-in on pCloud's
  website from the same PC.

## Decision (owner choice: password sign-in)
- **EXTEND** `internal/pcloudapi`:
  - `SessionLogin` (`userinfo` with `getauth=1`, `logout=1`, email and password in a POST
    body), `TFALogin` (`tfa_login`, when pCloud answers 2297 with a login token), `Logout`,
    `UserID`, and `NewSession`, a client that sends the session as `auth` in a POST body.
  - `TrashList` (`trash_list`, one Trash folder). Nothing calls restore or clear.
- Agent methods (allow-listed for the dashboard):
  - `trash-login`: the password is used for that one request and never stored or logged. The
    password is sent once per Sign in press; a 1022 answer asks for a verification code and
    the sign-in is repeated with it; a two-factor request is answered with `{code}` within 5 minutes.
    Logins are at least 5 s apart and never retried (failed logins count against pCloud's
    limit; 4000 is reported as "try again later").
  - The new session must belong to the synced account (`userid` equal to the OAuth token's);
    otherwise it is revoked at once and not stored.
  - The session token is DPAPI-protected (CurrentUser) in the private `creds` directory
    (`trash-session`), which the diagnostics bundle skips. It is used only for `trash_list`.
  - `trash-logout` (the dialog's **Sign out of trash view**) deletes it locally first, then
    revokes it on pCloud. Stratus's own **Sign out** revokes it too, before the creds
    directory is cleared. A session that pCloud rejects (1000/2000) is deleted and the dialog
    asks to sign in again.
  - `trash-list` (superseded by "Browse by location" below for where it starts): fetches one folder in the background (an IPC call may last 30 s;
    pCloud has no paging), caches it for 5 minutes, and returns pages of at most 200
    entries, filtered by name and sorted by name, last modified or size. The dashboard polls
    while `{"loading":true}`. One fetch at a time, at least 2 s apart.
- Settings → pCloud account → **View trash**: sign-in form when needed (email, password, and
  a code field only when pCloud asks), then totals, name search, sort, folders that open in
  place with a breadcrumb, **Show more**, and a note that the view is read only. Dates are
  last-modified times; `trash_list` reports no deletion time.

## Website sign-in (owner request, 2026-12-14)
The owner has no access to the account's email, so pCloud's verification code (1022) cannot
be answered; on pCloud's website the owner passes that step with Sign in with Apple, which
pCloud's API offers no equivalent for. So the trash dialog's main option is **Sign in on
pCloud's website** (the password form stays as a fallback):
- `pcs-tray weblogin` is its own process and window with a fresh, separate WebView2 profile
  (`webview-login`, deleted at start and after closing), showing https://my.pcloud.com/. It
  has one binding, `pcsWebAuth`, and none of the dashboard's.
- pCloud's website keeps its session in the `pcauth` cookie, set by its own script (seen in
  its public `common.js`: `setcookie("pcauth", e.userinfo.auth, 365)`, and
  `userinfo {auth: rcookie("pcauth")}`), so a script on pcloud.com pages can read it. The
  window's script checks for it once a second on pcloud.com pages only and passes it on.
- Only values shaped like a session token (20–64 letters and digits) are passed on, at most
  3 per window. The agent's `trash-weblogin` checks the shape again, asks pCloud whose session
  it is (`userinfo` with `auth` in a POST body), and keeps it only for the synced account. A
  session of another account is not kept and not ended (it is the owner's website session).
- Then the window deletes the website's copy of the cookie and closes; the dialog notices the
  stored sign-in and loads the trash.
- Unofficial: this relies on how pCloud's website stores its sign-in. If pCloud changes it,
  the window simply never closes by itself; syncing is unaffected.
- Checked: the window loads pCloud's sign-in page with the Apple option (no sign-in done).
  The sign-in itself is first exercised by the owner.

## Browse by location (live finding after the first website sign-in, 2026-12-14)
- The website sign-in worked and the session was accepted.
- `trash_list` on the Trash root then failed: pCloud answered after 2 minutes with 5000
  "Internal error. Try again later." (also with `nofiles=1`). The owner's trash is too large
  for pCloud to list; pCloud's website uses the same call (seen in its `common.js`), which is
  why the website cannot show it either. The 60 s client timeout surfaced first.
- With the session, `listfolder showdeleted=1` on a live folder answers in about 0.2 s, and
  `trash_list` on a single deleted folder in about 1 s (top level: 5 deleted files and 24
  deleted folders; 3 of those folders hold 11 items, the rest are empty).
- So the view starts at the pCloud root and browses by location: each live folder shows the
  deleted items that were directly in it (tagged "deleted"), then its live subfolders to look
  further; deleted folders open through `trash_list`. Live files are not shown. A folder
  pCloud cannot list (5000 or a timeout; session client timeout 3 min) shows "pCloud could
  not list this folder (it may be too large)".
- Not covered: a single list of everything deleted. Finding every deleted item would mean
  visiting every folder of the account (one call each); left for later if wanted.

## Permanent delete (owner request, 2026-12-14)
The owner can select items marked deleted and delete them permanently (`trash_clear`).
Sandbox findings (`/pCloud Sync Test/trash-probe`, created and removed for the test):
- `trash_clear` with the `fileid` of a live file: 2009 "File not found"; with the `folderid`
  of a live folder: 2005 "Directory does not exist". Both stayed. pCloud only clears trash
  items.
- `trash_clear` of a deleted file: about 1 s. Of a deleted folder: 93 s and 92 s (a 60 s
  client timeout failed first), probably because the owner's trash is large. The owner reports
  that folders with thousands of items also take about 90 s, so the cost is per folder, not
  per file inside it. Clearing a folder's files one by one first would only add calls
  (accepted as is, 2026-12-14).
- `trash_restorepath` is gone (HTTP 404), so it cannot serve as a check.
- End to end with the agent code: a deleted file and the deleted probe folder were cleared
  and no longer listed.

Design:
- `trash-clear` (`{folder, trash, confirm:true, items:[{id, folder}]}`, up to 200 items)
  requires the confirmation, and every item must be listed as deleted, with the same id and
  kind, in the agent's listing of that folder (at most 5 minutes old). Otherwise nothing is
  sent and the request fails as a whole. Folder id 0 (which would empty the whole trash) is
  refused in `pcloudapi.TrashClear` too. pCloud's own refusal of live items is the second
  guard.
- It runs in the background (one job at a time, one request per second, 10-minute timeout per
  item); `trash-clear-status` reports progress and failures. Each item cleared is recorded in
  the journal with its name. A session pCloud rejects stops the job and asks to sign in.
- Dialog: checkboxes only on rows marked deleted, **Select all deleted shown**, **Delete
  permanently (n)** with a confirmation that names the counts and size, progress while it
  runs, failures listed, and the folder reloaded after.
- Rollback: none for the deleted items (permanent by definition); the feature itself is
  removed by dropping the two methods and the dialog controls.

### Delete queue (owner request, 2026-12-14)
A delete of several folders runs for minutes (about 90 s per folder), so the owner can keep
browsing and add more while it runs:
- While a delete runs, **Add to delete queue (n)** sends the checked items with the folder
  they are shown in. Each request passes the same check as before (listed as deleted in that
  folder's listing, at most 5 minutes old; otherwise nothing is added), so a queue can hold
  items from many folders. Items already waiting are skipped; at most 2000 wait at once.
- The agent works through the queue one item at a time (one request per second) until it is
  empty. A deleted item is removed from every cached listing at once, so it cannot be shown
  or chosen again; the dialog marks rows **deleting…**, **queued** or **removed**, without a
  checkbox.
- **Cancel waiting (n)** (`trash-clear-cancel`, no confirmation: it deletes nothing) drops the
  waiting items; the one in progress finishes, since pCloud cannot stop it part-way.
- The job lives in the agent: closing the dialog or the dashboard does not stop it, and
  reopening the dialog shows its progress again. Quitting Stratus drops what still waits.
- An expired sign-in stops the queue and reports how many waiting items were not deleted.
- Not verified live: clearing a single file inside a deleted folder (opened through the
  trash). pCloud's answer is reported per item if it refuses.

## Security trade-off
A pCloud session token has full access to the account (pCloud has no read-only or trash-only
scope) and lasts until it is signed out or expires. Mitigations: never in a URL, log, journal
or diagnostics; encrypted to this Windows user; used for one read-only method; revocable from
the dialog and by Stratus's Sign out; the password itself is never kept.

## Alternatives considered
- rclone: no trash listing for pCloud.
- Recursive `trash_list`: one call, but a whole huge trash at once; per-folder listing keeps
  memory and reply size down.
- Restore buttons now: writes to the account; deferred until the owner asks (below).
- `listfolder showdeleted=1` without a password: partial (see live finding); offered to the
  owner and declined.
- Keep the session only in memory (password every time): more prompts; offered and declined.

## Failure behavior and rollback
- Not signed in to Stratus: the button is disabled; the agent answers "sign in to pCloud first".
- Wrong password, wrong code, too many attempts: shown under the form; nothing is retried.
- A pCloud error is shown in the dialog; a folder that left the trash meanwhile says so.
  Nothing is retried automatically.
- Memory: a very large Trash folder is held only while fresh (5 minutes) and dropped after.
- Rollback: remove the button and the method; nothing is stored.

## Testing
- The fake pCloud (`pcloudfake`) mirrors the live finding: `trash_list` refuses the OAuth
  token, accepts only a session in a POST body, rejects secrets in URLs, and supports
  two-factor sign-in, expiry and logout.
- `internal/pcloudapi`: `TestTrashNeedsAPasswordSession`, `TestTwoFactorLogin` (password
  sent once).
- `cmd/pcs-agent`: `TestTrashListPagesFiltersAndCaches` (450 items: folders first, pages of
  200, filtering, one `trash_list` call, subfolders, missing folder),
  `TestTrashLoginChecksAccountAndSignsOut` (wrong password, spacing, expiry, revoke on sign
  out), `TestTrashLoginRefusesAnotherAccount`, `TestTrashTwoFactorLogin`,
  `TestTrashVerificationCodeLogin`, `TestTrashWebLogin` (malformed values never reach
  pCloud, unknown session refused, website session kept and lists),
  `TestTrashWebLoginRefusesAnotherAccount`, `TestTrashClearOnlyDeletesListedTrashItems`
  (no confirmation, folder 0, a live folder, wrong kind, an unknown item, a folder not shown:
  all refused without reaching pCloud; a file and a folder cleared; an item gone meanwhile
  reported); `cmd/pcs-tray`: `TestWebAuthShape`.
- Live: the probes above. Password sign-in itself is first exercised by the owner (Stratus
  does not hold the password); two-factor is implemented to pCloud's documented flow and
  unverified live.

## Open
- Clean up the trash sign-in (owner, 2026-12-14: acceptable for now, tidy later). Today the
  dialog offers the website sign-in and email/password boxes with verification-code and
  two-factor rows side by side; simplify to one clear flow.
- Restore (`trash_restore`, optionally to a chosen folder). Needs an owner decision.
- "Empty the whole trash" stays out unless asked for.

# Changelog

## v0.4.0 (2027-01-01)
Find any file in your pCloud, see what takes space and find duplicates, all from the dashboard.
The Network Drive also appears right away. Installed copies update from the tray or Settings →
Updates; your syncs and settings stay as they are.

**New**
- **Search your whole pCloud.** The search bar at the top finds files and folders by name
  as you type, from any page, with filters for type, size and date. Click a result to show it in Explorer. It
  answers from the list of files the Network Drive keeps on this PC, so the drive must be on;
  pCloud is not asked, and what you type is not recorded.
- **See what takes space.** The new Folder sizes page lists your pCloud folders and files,
  largest first, with each folder's total. Open folders in place to follow the big ones down,
  and show any of them in Explorer. Like search, it needs the Network Drive and does not ask
  pCloud.
- **Find duplicate files.** The new Duplicate files page lists files with identical content
  anywhere in your pCloud, whatever their names, with the extra space they take. pCloud compares
  the content, so nothing downloads, and the page never deletes anything. It needs the Network
  Drive, which lists your files once more after this update to learn their content fingerprints.

**Improved**
- **The Network Drive appears right away.** With many photos stored for quick previews, the first
  start of the day could take minutes to show the drive. They are now read after the drive is there.
- The Network Drive page says "Starting…" until the drive is really in This PC, and opening it too
  early says so, instead of calling it a folder Stratus does not know.
- **The Network Drive is no longer restarted when the PC stalls for a moment.** Stratus restarts it
  only after three health checks in a row go unanswered, so files open on it are not interrupted.
  A drive that stops on its own still comes back within seconds.
- Opening a file from the dashboard now selects it in Explorer when its name has a comma or
  a space.
- The Network Drive and the cache settings no longer need a sync to be added first: on a new
  install, signing in is enough.

## v0.3.1 (2026-12-25)
Stratus's data folder is now named after the app: `%LOCALAPPDATA%\Stratus` instead of
`PcloudSync`. Your login, settings, syncs and caches move with it; nothing downloads again.

- The move happens by itself when Stratus starts. Right after an update the folder can still
  be in use; then it moves the next time Stratus starts (usually the next sign-in).
- While the version you can go back to is older than 0.3.1, a hidden `PcloudSync` link stays
  so that going back keeps working. A later update removes it.
- If you go back to an older version, a sync with a very long folder path may ask for a new
  first sync. No files are deleted.

## v0.3.0 (2026-12-23)
The Network Drive now feels like a local folder: folders open at once, photo folders show
their dates and thumbnails straight away, and a new Cache section in Settings controls how
much space Stratus uses. Installed copies update from the tray or Settings → Updates; your
syncs and settings stay as they are.

**New**
- **Folders on the Network Drive open instantly.** Stratus keeps a list of every folder and
  file in your pCloud on this PC (names, sizes and dates, no file contents), kept current
  from pCloud's change feed, so opening a folder no longer waits for pCloud, even right
  after a restart. It is built once in the background on first start (under a minute, even
  for a large library) and deleted when you sign out.
- **Photo details stay on this PC.** Stratus keeps the small part of each photo and video
  that Explorer reads for "Date taken", dimensions and thumbnails. While you are not using
  the drive it fills this in for your whole library, gently, newest first, starting with
  the folders you browse. PNG, GIF and BMP images are kept whole (up to 16 MB each).
  Settings → Cache → Photo details shows the progress, turns it off and sets its space
  (4 GB by default; a 60,000-photo library needs about 5 GB).
- **Cache settings.** Settings → Cache sets the Network Drive's cache size (5 GB by
  default) and folder, with Clear cache. Downloaded files in Cloud Files folders now stay
  under one limit (2 GB by default): the files used longest ago are freed when it is nearly
  full. They stay in pCloud and download again when opened; files marked Always keep, open
  files and files waiting to upload are never freed.
- **A faster drive overall.** The drive keeps the same identity across restarts (Windows no
  longer rereads every file), reads ahead 1 MB instead of 16 MB, skips a pCloud checksum on
  every open, and never fills the disk below Stratus's free-space floor.

**After updating**
- The Network Drive builds its folder list once in the background; it works as before
  meanwhile. Files the drive had cached download once more.

**Known limits**
- Not code-signed: Windows SmartScreen may warn (More info → Run anyway).
- Details of Office files and PDFs are not stored ahead; they load when a folder opens.
- Remaining checks before wider use: a 7-day soak and a timing test on a large real library.

## v0.2.0 (2026-12-16)
Syncs now notice pCloud changes within seconds instead of every 5 minutes, and the dashboard
gains Syncs, Network Drive and Account pages. Installed copies update from the tray or
Settings → Updates; your syncs and settings stay as they are.

**New**
- **Changes from pCloud arrive within seconds.** Each sync listens to pCloud's change feed
  and runs only when something changed in its folder (at most once a minute), or when a file
  changes on this PC. A full check still runs every 6 hours. When the feed is unsure (an
  error, the PC waking from sleep, a lost connection) every sync checks at once and uses the
  5-minute timer until the feed answers again. Much less traffic for large libraries; each
  sync shows "Watching pCloud for changes".
- **Syncs page:** every sync in one list, with Pause/Resume, Stop and Add sync. Several full
  mirrors are allowed (for example one per person), as long as no two share files.
- **Network Drive page:** your whole pCloud as a drive in This PC (P: like the pCloud app, or
  a letter you choose). Needs WinFsp; never mounts while the pCloud app's drive is there.
- **Account page** (above Settings): the signed-in email, plan, data region and pCloud
  storage, with Sign in, Manage account on pCloud, View trash and Sign out.
- **pCloud trash:** browse it even when it is too big for pCloud's website, and delete items
  from it permanently.
- Quit in the tray closes Stratus completely; a cleaner dashboard; the Stratus logo
  throughout; a clearer Updates card.

**Safety and fixes**
- Opening Stratus while another copy is already running on the same data now says so and
  stops, instead of attaching to it.
- Approving held deletions in a Cloud Files folder now takes effect; drive letters of removed
  syncs are cleaned up; overlapping Cloud Files folders and duplicate sync names are refused.
- Diagnostics bundles also remove email addresses.
- Dependency updates (golang.org/x/sys, x/crypto, go-winio).

**Known limits**
- Not code-signed: Windows SmartScreen may warn (More info → Run anyway).
- A file moved out of a sync that pCloud's feed never reported before reaches that sync at
  the next full check (within 6 hours); the PC keeps its copy until then.
- Remaining checks before wider use: a 7-day soak and a timing test on a large real library.

## v0.1.0 (2026-12-12)
First release of Stratus, a Windows sync client for pCloud. Early version for personal use:
try it on a small or test folder first.

**What it does**
- **Full mirror:** a complete, ordinary copy of a pCloud folder on this PC, synced both ways.
  Changes on the PC upload within seconds; changes in pCloud arrive within 5 minutes.
- **Cloud Files folders (on demand / hybrid):** files show in Explorer and download when
  opened; chosen folders can stay on the PC.
- **Folder pairs:** any local folder synced with a pCloud folder (two-way, upload, download,
  backup or mirror).
- Tray icon and dashboard: status, setup wizard, conflicts, activity, diagnostics.

**Safety**
- A sync never deletes because a drive, folder or pCloud is unreachable; large deletions wait
  for your approval; conflicting edits keep both versions.
- PCs take turns writing to pCloud (a hidden `/.pcs` folder), so simultaneous edits on
  several PCs are not lost.
- Recovers on its own from crashes, network outages and files held open by other programs.
- Runs at low priority so games and other programs come first.

**Install and updates**
- `Stratus-Setup-0.1.0.exe` installs for your Windows account only, with no admin prompt.
  Windows SmartScreen may warn (the program is not code-signed): More info → Run anyway.
- New versions appear in the tray and under Support → Updates and install with one click.
  Updates are signed; if a new version does not start, the previous one comes back. If an
  update fails before it starts, syncing resumes within 10 minutes and the dashboard says why.

**Known limits**
- Not code-signed. pCloud changes reach a mirror PC on a 5-minute schedule.
- Remaining checks before wider use: a 7-day soak and a timing test on a large real library.

## 0.3.0 development — detailed changes (2026-12-16 to 2026-12-23)
- **Cache settings (ADR-0022).** Settings has a new Cache section. **Network Drive:**
  choose the cache size (5 GB by default) and its folder, see how much is used, and Clear
  cache; files stay until the space is needed. **Cloud Files folders:** downloaded files
  now stay under one size limit (2 GB by default): when it is nearly full, Stratus frees the
  files used longest ago (they stay in pCloud and download again when opened). Files marked
  Always keep, open files and files waiting to upload are never freed. Stratus checks only
  when something was downloaded, at start, when disk space runs low and once a day.
  The section opens and closes like a sync on the Syncs page; "?" buttons show the
  explanations.
- **Faster Network Drive (ADR-0023).** The drive keeps the same identity across restarts, so
  Windows no longer treats it as a new disk and rereads every file for previews and details.
  It reads ahead 1 MB instead of 16 MB, so previews of videos and photos download far less;
  it keeps its cache under the limit within 15 seconds instead of a minute, and stops
  filling the disk below Stratus's free-space floor. Its default cache is now 5 GB (like
  pCloud Drive); a size you set stays.
- **Network Drive files keep their IDs (ADR-0023 part 2, step 1).** The drive now runs on
  Stratus's own engine, whose mount gives each file and folder its pCloud ID as its Windows
  file ID, so the same photo is the same file after every restart. Without the engine the
  drive runs on the official rclone as before and the Activity log says so once.
- **Photo folders on the Network Drive open much faster.** The drive no longer asks pCloud
  for a checksum each time a file is opened; it checks cached files by size and modified
  time. Showing the details of a 118-photo folder seen before took 28 s and now takes about
  4 s. When a folder opens, the drive also fetches the start and end of its photos and
  videos in the background, four at a time, so a first visit took about 46 s instead of
  123 s. After the update, files already cached download once more.
- **Network Drive folders open instantly (ADR-0023 part 2).** The drive keeps a list of every
  folder and file in your pCloud (names, sizes and dates; no file contents) on this PC, so
  opening a folder no longer waits for pCloud, also right after a restart. The list is built
  once in the background at the first start (the drive works as before meanwhile) and kept
  up to date from pCloud's change feed: a file moved on another device leaves its old folder
  and appears in the new one within seconds. Once a day it is compared with a fresh listing.
  Signing out deletes it.
- **Photo details stay on this PC (ADR-0023).** The Network Drive keeps the start and end of
  each photo and video it has shown (what Explorer reads for "Date taken", dimensions and
  small thumbnails) in a store of its own (4 GB, about 32,000 photos), downloading only
  those parts. A photo folder opened before shows its details at once after a restart
  (118 photos: 0.5 s, was up to 5 s); a first visit downloads about 128 KB per photo
  instead of about 1 MB (60 camera photos: 26 s, was 39 s).
- **Photo details for the whole library, in the background (ADR-0023).** While you are not
  using the Network Drive, Stratus downloads the start and end of every photo and video in
  your pCloud, newest first and gently (at most 2 requests a second; it pauses while the
  drive is in use and for an hour if pCloud asks it to slow down). Afterwards a folder you
  have never opened shows its dates at once (60 photos: under 1 s, was 39 s). Settings →
  Cache → Photo details turns it off and sets its space (4 GB by default, about 32,000
  photos; about 128 KB each).
- **Photo details follow where you browse (ADR-0023).** The background fill now takes the
  part of your library you are browsing first: open a photo folder and its neighbouring
  folders (everything in its parent folder) get their details next, after a 10-second
  pause in reading instead of 2 minutes. Then the fill carries on with the rest. It
  downloads no more than before and keeps the same gentle rate.
- **Photo details take less than half the space (ADR-0023).** Photos are now kept whole only
  up to 256 KB (was 1 MB); larger ones keep just their start and end. Photos already stored
  are cut down at the next start without downloading anything. A 60,000-photo library
  fits in about 5 GB instead of filling 10 GB.
- **PNG, GIF and BMP images get their details saved too (ADR-0023).** Explorer reads these
  whole even just for details, so they were left out; they are now kept whole (up to 16 MB
  each), so folders of screenshots and graphics show details and thumbnails at once. About
  2 GB more for a library with 4,000 PNGs.
- The Network Drive's log no longer shows a false "symlinks not supported" error at every
  start, nor a cache line every 15 seconds when nothing changed.
- Fix: the cache section's Save, Choose… and Reset to default buttons did nothing.
- Docs: the first live run of the change-feed checks passed on v0.2.0 (an idle hour with
  no runs; a file deleted in pCloud reached the PC within seconds).

## 0.2.0 development — detailed changes (2026-12-13 to 2026-12-16)
- **Syncs check when something changes (ADR-0020).** Instead of comparing everything with
  pCloud every 5 minutes, each sync now listens to pCloud's change feed and runs only when a
  change lands in its folder (within seconds, at most once a minute), or when a file changes
  on this PC. A full check still runs every 6 hours, and whenever the feed is unsure (an
  error, sleep, lost connection) every sync checks at once and returns to the 5-minute timer
  until the feed answers again. Much less traffic for large libraries; the sync card shows
  "Watching pCloud for changes".
- **Account page (ADR-0021).** The pCloud account moved from Settings to its own Account
  page, at the bottom of the sidebar above Settings. It shows the signed-in email, the plan
  (with its renewal date), the data region and how much pCloud storage is used, with Sign
  in, Manage account on pCloud, View trash and Sign out. A badge appears on Account when
  pCloud needs you to sign in again. Diagnostics bundles now also remove email addresses.
- **Dependencies:** golang.org/x/sys 0.51.0, golang.org/x/crypto 0.61.0 (clears the
  govulncheck notice GO-2026-5932, which did not affect Stratus), go-winio 0.6.4 (with
  golang.org/x/sync 0.23.0). Replaces Dependabot PRs #5, #6 and #7.
- **One copy of Stratus at a time.** Opening Stratus while another copy (an installed
  version, or a development build in another folder) is already running on the same data
  now says which folder that copy runs from and stops, instead of opening a dashboard
  attached to the other copy. Copies on separate data (`PCS_HOME`) are unaffected. A copy
  older than this check records nothing, so it is not detected.
- **Checks:** `scripts/check.sh` now runs the tests under the race detector, as CI does,
  when a C compiler is present (WinLibs gcc from winget); without one it says so and runs
  them plainly. Two test-only data races that had kept CI red are fixed.
- **Network Drive (ADR-0019).** A new Network Drive page turns on your whole pCloud as a
  drive in This PC, on P: like the pCloud app (or a letter you choose). Stratus never mounts
  a second pCloud drive: while the pCloud app runs or another pCloud drive is mounted, it
  holds off and tells you why; **Try again** mounts it once nothing is in the way. Turning
  it off waits until files written to it have uploaded. Needs WinFsp (linked from the page).
- Add sync no longer picks a drive letter for you; the help explains when one is useful.
- **Several full mirrors (ADR-0018).** Add sync offers Full mirror again after the first one,
  so separate pCloud folders (for example one per person) can each have a complete copy on
  this PC. Two syncs of the same files are still refused, also a folder and a folder inside
  it, in either order; the message names the sync in the way and how to fix it. Each new
  mirror is named after its pCloud folder (`mirror-photos`); an existing `mirror` is
  unchanged. The space check also counts other mirrors on the same drive that are still
  downloading.
- Stratus logo: the tray icon is the Stratus cloud (grey when offline, not set up or
  stopped; a green, amber or red badge for syncing, recovering and needs attention), and the
  dashboard header, window, taskbar, Start menu entry, Apps & features and Setup use it too.
  Source and generator: `assets/logo/`, `scripts/make-logo.py`; executables get the icon and
  version details from `scripts/winres.sh` (build tool go-winres, pinned).
- After an update installed from the app, the dashboard opens on Support and checks for
  updates by itself, confirming the new version.
- Updates card (#8): an available update shows its size, a one-line summary, **Install
  update** and **See what's new** (opens the release on GitHub) instead of the full notes.
- **Syncs list (ADR-0014).** The dashboard's Storage and Folder pairs pages are now one
  **Syncs** page. Each sync has **Pause/Resume** and **Stop**; **Add sync** adds a sync
  instead of replacing the current one. One full mirror plus any number of Cloud Files folders
  and folder pairs, as long as no two share files on this PC or in pCloud.
- **Pause** holds a sync without losing its progress and survives restarts. A paused full
  mirror or folder pair runs nothing until resumed, then catches up with one ordinary run. A
  paused Cloud Files folder still opens files, keeps changes made on this PC waiting and
  still shows changes from pCloud. The tray shows a slate badge while anything is paused.
- **Stop** removes one sync and never deletes files. A full mirror or folder pair keeps its
  files on this PC and in pCloud; adding it again starts with a new first sync. A Cloud Files
  folder keeps the files you downloaded as ordinary files; cloud-only files leave that folder
  but stay in pCloud. Stop waits until nothing is left to upload.
- Fixed: the drive letter of a replaced or removed sync stayed on the PC until sign-out. The
  agent now removes letters it mapped that no sync uses any more (only if they still point
  at the old folder); the letter left by the last replaced sync is cleaned up on first start.
- Fixed (fork P-10): approving held deletions on a Cloud Files folder never took effect while
  PCs were taking turns writing to pCloud; the approval was used up before the deletions
  could go out.
- Two Cloud Files folders can no longer use overlapping pCloud folders, and duplicate sync
  names are refused.
- **Quit Stratus (ADR-0015).** The tray's Quit now stops syncing and closes Stratus, instead
  of closing only the icon. Stratus starts again at the next sign-in or when you open it.
- **pCloud folder dialog.** Choose… opens a "Choose pCloud folder" dialog with a folder tree
  and **Create New Folder**, instead of a list inside the wizard. The required marker-file
  checkbox is gone: saving the new Cloud Files folder creates the marker, and the Review step
  says so.
- **Cleaner dashboard (issue #2, ADR-0016).** Syncs are compact boxes like the official
  app's sync list; click one to see its details. The Overview shows each drive and your
  pCloud storage with bars, and how much space Stratus uses. Settings (account, updates,
  troubleshooting) sits at the bottom of the menu; Add sync has three steps; Activity uses
  one line per event.
- **View trash (ADR-0017).** Settings → pCloud account → **View trash** lists what is in
  your pCloud trash, even when it is too big for pCloud's website: browse your pCloud folders
  and see what was deleted from each (pCloud cannot list a very large trash in one go), open
  deleted folders, search by name, sort, and show more 200 at a time.
- **Delete queue for the trash.** While a permanent delete runs, keep browsing and add more
  items from any folder with **Add to delete queue**; they run one after another until the
  queue is empty, even with the trash window closed. **Cancel waiting** drops what has not
  started.
- **Delete from the trash permanently.** In the trash window, tick items marked deleted (files
  or whole deleted folders) and choose **Delete permanently**. Only items already in the trash
  can be ticked, and Stratus and pCloud both refuse anything else. Large folders can take a
  minute or two; progress shows while it runs. This cannot be undone.
  pCloud shows the trash only after a fresh sign-in: **Sign in on pCloud's website** opens
  pCloud's own sign-in page in a window (any sign-in pCloud offers works, including Sign in
  with Apple) and closes it once you are in; signing in with your pCloud email and password
  in the dialog also works. The password is not saved; the
  resulting sign-in is kept encrypted on this PC, only for the trash, until you choose **Sign
  out of trash view** or sign out of Stratus.
- Settings: Updates first, then the pCloud account, then Troubleshooting; the explanatory
  paragraphs and the Disk space card are gone (the 20 GB rule still applies).
- **Disk space looks after itself.** Full mirrors and folder pairs stop downloading when
  their drive has less than 20 GB free and carry on by themselves when there is room. Before
  a full mirror is added, Stratus checks that it fits.
- **First syncs start by themselves.** A new full mirror or folder pair compares both sides
  and starts its first sync on its own when that can only add files. If anything needs a
  decision (the same file differs on this PC and in pCloud, a file can't be read, or a
  one-way mirror would delete files in pCloud), it waits on the Syncs page with the reason.

## 0.1.0 development — update hardening (2026-12-12)
- Installed copies trust a second, offline backup signing key held by the owner, so losing
  the GitHub secret cannot strand them. `stratus-release pubkey` checks a saved key. The
  unused manifest `next_key` field was removed.
- An update whose Setup fails before stopping the agent no longer leaves syncs paused: after
  10 minutes they resume and the failure (with Setup's reason) shows under Updates.

## 0.1.0 development — Phase 6 packaging and updates (2026-12-12)
- The app is now **Stratus**: per-user installer `Stratus-Setup-<version>.exe` (no admin),
  Start menu entry, Apps & features entry, logon tasks "Stratus Agent"/"Stratus Tray" (old
  "PcloudSync" tasks removed). Settings and login stay in `%LOCALAPPDATA%\PcloudSync`.
- Updates from GitHub Releases: signed manifests (Ed25519), shown in the tray and
  Support → Updates, installed with one click after running syncs finish; a version that
  does not start is replaced by the previous one automatically; `Stratus.exe rollback`.
- The agent verifies its own program files at start and runs no syncs if they do not match
  the release.
- All logs rotate at 10 MB, keeping 3 old files.
- Release workflow, weekly rclone dependency canary with upgrade/rollback continuity test,
  Dependabot, pinned and checksum-verified dependencies (`packaging/dependencies.json`).
- The development launcher is now `Stratus.exe` (was `pCloud Sync.exe`).

## 0.1.0 development — Phase 5 hardening (2026-12-12)
- Project published to GitHub (`ZabianGaming/Stratus`). CI fix: the pipe and private-folder
  permission tests compare SIDs instead of SDDL text, which abbreviates the built-in
  Administrator account (the GitHub runner) as `LA`.
- Security: the dashboard runs under a per-window nonce Content-Security-Policy; IPC
  `settings-save` can no longer change `rclone`, `engine` or `lease_api_url` (edit
  `settings.json` for those) and the lease API must be https; diagnostics also redact
  refresh tokens, client secrets and OAuth query parameters.
- Cloud Files folders now take the cross-PC lock: fork P-08 write gate (`--write-gate`,
  rc `ondemand/write-gate`, status `writes_waiting`) plus an agent gate controller. Setup
  turns the lock on for every mode with the same Review notice.
- Folder pairs and the full mirror recover on their own from a killed run (stale lock
  cleared), a file held open by another program (retried instead of "needs first sync"),
  a network outage, and damaged sync history (falls back to bisync's backup listings).
- Fork P-09: Linux-only files removed (binary unchanged).
- The agent (keeper and core) runs at below-normal CPU, low I/O and low memory priority;
  every process it starts (bisync, Cloud Files engine, mounts) inherits all three, so games
  and other foreground programs always come first. The tray and dashboard stay normal.
- Fault-injection tests, live matrix scenario S7, scaling benchmark (85k files: 1.6 s
  local work per no-change check) and `scripts/soak.ps1`
  (`docs/test-results/2026-12-12-phase5.md`).

## 0.1.0 development — app launcher (2026-12-12)
- `pCloud Sync.exe` at the repository root (`cmd/pcs-launch`): double-click starts the agent,
  tray and dashboard from `app\` and exits; all three are single-instance. Built with
  `bash scripts/build-app.sh` (tray and launcher are GUI-subsystem, no console window).
  Both outputs are git-ignored.
- Fix: the dashboard opened from the launcher was invisible, then blank white when shown from
  the tray. The launcher no longer passes SW_HIDE, and the dashboard always shows itself.
- Setup → Location: **Browse…** opens the standard Windows folder picker (with New folder);
  the drive letter is optional ("No drive letter") and its help text says it is only a
  shortcut to the same folder. Picker test opens the real dialog (`PCS_UI_TEST=1`).
- Setup → Location: **Folder in pCloud** picker (breadcrumbs, one level at a time). Agent
  methods `remote-folders` (read-only `lsjson --dirs-only`, serialised, 30 s cache, ≥400 ms
  apart) and `remote-mark` (needs `{"confirm":true}`; creates only the empty `.pcs-root`
  marker, refuses a non-empty file of that name). Paths are cleaned (`..`, empty segments,
  control characters rejected). Hybrid/on-demand setups now require ticking "Create the
  marker file"; previously nothing created it, so wizard-made folders could never start.
- Fix: Setup rejected every folder on a drive with no Cloud Files folder yet
  (`CfGetSyncRootInfoByPath` returns ERROR_INVALID_FUNCTION there); now treated as "not a
  sync root". The suggested PC folder follows the storage mode until edited.
- Evidence: sandbox live test `TestLiveListDirsAndPlaceMarker` passed (list, mark, re-mark,
  refuse non-empty, missing folder); wizard driven end to end against a sandbox-only agent
  up to Review (Save not exercised: it would register a sync root on D:).
- Setup has four steps: the "Cross-PC lock" checkbox is gone. The full mirror turns the lock
  on automatically and Review says it creates the hidden `/.pcs` folder; saving is the
  approval (ADR-0008). Hybrid/on-demand no longer enable an unused lock.

## 0.1.0 development — Phase 4 UX (2026-12-11)
- `pcs-tray`: tray icon with state colours and menu; dashboard window (WebView2, own process)
  with Overview, Storage, Folder pairs, Conflicts, Activity, Setup wizard and Support;
  light/dark theme and navigation state remembered.
- Agent: health summary, conflict list/resolve via Recycle Bin, redacted diagnostics bundle,
  drive inventory, settings check/save with clean core restart, pCloud sign-in through
  `rclone authorize` and explicit sign-out; tray logon task.
- Pairs that were never initialized report `needs-init`; ADR-0012 (GUI stack).

## 0.1.0 development — Phase 3 sync (2026-12-11)
- Folder pairs (`internal/pairs`): two-way (bisync), upload, download, backup (keeps
  overwritten cloud versions), mirror (confirmed); lossless owner-driven `preview`/`init`
  (differing local files kept as conflict copies before `--resync`); `approve` for safety
  aborts; `.pcs-pair` marker with `--check-access`; fail-closed on missing or emptied folders;
  short junctions for deep paths; `--tpslimit`.
- Every cloud-writing run holds the account-wide `createfolder` lease; lease loss cancels the
  run. Pairs refuse to run until `lease_root_id` is configured.
- Agent schedules pairs (interval, change watcher, owner commands) and maps pair drive letters;
  the full mirror is a two-way pair on `pcs:` seeded by download.
- Fork P-07: content check before converging equal-size/equal-time edits.
- Live five-device matrix against the sandbox (4 bisync + 1 CFAPI device).

## 0.1.0 development — Phase 2 storage (2026-12-11)
- Forked the `ondemand` CFAPI engine into `fork/` (verbatim import + patches, assembled onto
  rclone v1.76.1 by `fork/build.sh`). Patches: P-01 OVERLAPPED memory-safety fix (the
  Phase 0 hydration error), P-02 root inspection and upstream e2e fix, P-03 fail-closed
  deletion safety (missing root, sentinel, thresholds with review/approve, `.partial`
  exclusion), P-04 15-minute full reconcile, P-05 full retry and approval wake, P-06 never
  free pinned files.
- Agent: hybrid/on-demand roots as supervised engine workers (loopback rc with per-launch
  credentials), root validation, stable drive letters, folder policies with desired-vs-actual
  report, `approve-deletes` and `policy-report` commands, optional cloud-only mount.
- Proofs: live sandbox engine run (12/12), cache safety, adoption without transfer,
  archive tools through the drive letter (Windows `tar.exe` limitation recorded).

## 0.1.0 development — Phase 1 agent core (2026-12-11)
- Added the Go agent `pcs-agent` (keeper + core): credential custody (rclone-compatible
  encrypted config, DPAPI key, backups, corruption recovery, `credhelper`), auth state
  machine that never clears tokens, supervisor with Job Objects, backoff and circuit
  breaker, bbolt recovery journal, user-only named-pipe IPC, Task Scheduler logon task,
  and the cross-device `createfolder` lease manager.
- Added `scripts/check.sh` (fmt, vet, tests, build, govulncheck, license scan), CI
  workflow, ADR-0011 (bbolt, no cgo), and Phase 1 test results including live sandbox
  runs.

## 0.1.0 development — Phase 0 live (2026-12-11)
- Owner decision: `D:\pCloud Local Backup` is production and off-limits. The full mirror is a new
  folder seeded by download or an approved read-only copy (ADR-0002, ADR-0010).
- Ran live sandbox tests (`poc/live/`): auth persistence, atomic `createfolder` lease, bisync race
  on real pCloud (lost without the lease, safe with it), mount dirty-cache recovery, CFAPI engine on
  real pCloud, and change-notification comparison with the official drive.
- Applied owner decisions: full mirror = plain NTFS + bisync; CFAPI fork for hybrid/on-demand only;
  default drive letter `L:`; no logged-out sync; personal distribution.

## Phase 0 (2026-12-11)
- Added the research audit, the ranked feature matrix and REUSE/EXTEND/FORK/BUILD dispositions.
- Added disposable local-fixture proofs: bisync across five devices, a stale-listing race,
  CFAPI hybrid (pin, hydrate, evict, offline, conflict), drive-letter alias, and deletion safety.
- Added ADR-0001…0010, ARCHITECTURE.md, ROADMAP.md, TEST_PLAN.md, AGENTS.md and the
  dependency inventory.
- Key findings: bisync silently loses edits under a cross-device stale-listing race. The
  `ondemand` fork has no fail-closed handling for a missing root and no deletion guard.
  CFAPI cannot register a drive root.

# Network Drive: stable file IDs and a saved index — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Folders on Stratus's Network Drive open instantly and Windows keeps its previews and
file details across restarts, like pCloud Drive.

**Architecture:** Additions to the fork (packages only, no tracked rclone file edited), built
into `pcs-rclone.exe`. `fork/pcsmount` (done) is a copy of rclone's `cmd/cmount` with stable
file IDs (P-12), checksum-free fingerprints and media prefetch (P-13). `fork/pcsindex` is a
backend that wraps the pCloud remote: every folder and file's metadata lives in a local bbolt
file, built once by listing the wrapped remote, then kept current from pCloud's `diff` feed
(resuming at the saved `diffid`). A feed event never edits the index by itself: it names the
folders that changed, and those folders are re-listed through the wrapped remote. Listings are
served from the index; the drive keeps them without a time limit.

**Tech Stack:** Go, rclone v1.76.1 (pinned), WinFsp via cgofuse, bbolt (`go.etcd.io/bbolt` v1.5.0, already in rclone's module).

**Spec:** `docs/adr/0023-network-drive-speed.md` (Part 2).

## Global Constraints

- Fork: add packages only. `fork/build.sh` must keep refusing a modified upstream checkout.
  Every change gets a regression test and a row in `fork/PATCHES.md` (next: P-14).
- File ID for an item with a pCloud ID: files `f<N>` → `N`; folders `d<N>` → `N | 1<<62`;
  anything else (no ID yet, e.g. written but not uploaded) → rclone's counter `| 1<<63`.
- The index never holds file contents: rclone ID (`f<N>`/`d<N>`), parent ID, name (as the
  wrapped remote lists it, i.e. already decoded), is-folder, size, modified time; meta:
  `account` (pCloud `userid`), `root` (the wrapped remote's root folder ID), `diffid`, `built`.
- Names and paths only ever come from the wrapped remote's `List`/`ListR` (its encoding
  applies), never from raw feed entries. The pCloud API rejects `listfolder folderid=0
  recursive=1`; the wrapped `ListR` already works around it.
- Index file: `<home>\index\<drive name>.db`. A different account, a feed reset or expired
  `diffid`, or an unreadable file → rebuild from a fresh listing; never serve a half-built index.
- Events are hints only: a full re-list once a day, compared with the index; only folders
  that differ are replaced and notified.
- Drive flags once the index is in: `--dir-cache-time 8760h`; all Part 1 and P-13 flags stay.
- Calls to pCloud: one long-poll `diff` at a time; re-lists of changed folders one at a time;
  errors back off 2 s → 5 min. Never burst (pCloud IP blocks).
- Never run tests against the owner's library; live checks are the owner's. The `diff` feed
  is account-wide, so even a sandbox live check reads the account's change feed: only with
  the owner's OK.

## Review Focus

- A file written through the drive and not uploaded yet has no pCloud ID: it must get a
  fallback file ID that never equals a real one, and still list (Task 1, Task 5).
- A folder renamed or moved on pCloud: the old and new parent folders both refresh, and
  everything inside shows under the new path without re-listing the subtree (Task 4).
- A folder moved *into* the drive's root from outside it (root_folder_id remotes): its
  whole subtree is listed and appears (Task 4).
- Signing out and into another account: the old account's index is never shown (Task 3, Task 6).
- The PC asleep for a week, or pCloud resetting the feed: the index catches up or rebuilds;
  it is never stale without limit (Task 4).
- The index file missing, corrupt or locked by a second Stratus: rebuild, or the drive runs
  without the index; it never fails to mount because of it (Task 3, Task 5).

---

### Task 1: `pcsmount`: stable file IDs (fork P-12) — done (94dd8fa)

### Task 2: The drive runs on `pcs-rclone.exe` — done (efea0ce); owner go/no-go measured

Go/no-go measured 2026-12-18 (`docs/test-results/2026-12-18-drive-speed.md`): IDs stable
(go). The measured bottleneck was the per-file checksum call, fixed first as fork P-13
(2d12e03: checksum-free fingerprints, media prefetch). Listings measured about 0.2 s per
folder; the index removes that wait and the 5-minute expiry.

### Task 3: `pcsindex` store and first build

**Files:** Create `fork/pcsindex/store.go`, `fork/pcsindex/build.go`, `fork/pcsindex/store_test.go`;
modify `fork/build.sh`, `fork/sync.sh` (copy to `$SRC/backend/pcsindex`; test `./backend/pcsindex/...`).

**Interfaces:**
- Produces:
  - `type Item struct { ID, Parent string; Folder bool; Name string; Size int64; Modified time.Time }`
  - `func Open(path, account string) (*Store, error)`: wrong account, corrupt or unreadable
    file → a fresh empty store (old file renamed `.bad`), never an error for those; a file
    locked by another process → error (the caller runs without the index).
  - `(*Store)`: `Ready() bool` (a build finished for this account); `Root() string`;
    `DiffID() int64`; `Children(dir string) ([]Item, bool)` (`dir` is a remote path, `""` = root;
    false = unknown folder); `Lookup(path string) (Item, bool)`; `PathOf(id string) (string, bool)`;
    `ReplaceAll(root string, items []Item, diffid int64) error`;
    `ReplaceChildren(parent string, items []Item) (gone []string, err error)` (one transaction;
    removes vanished children with their subtrees, keeps the subtree of a child folder whose
    ID is still there, returns the paths of removed folders); `Put(it Item) error`;
    `Remove(id string) error`; `SetDiffID(int64) error`; `Close() error`.
  - `type Lister interface { ListR(ctx, dir string, cb fs.ListRCallback) error; List(ctx, dir string) (fs.DirEntries, error) }` (the wrapped `fs.Fs` satisfies it)
  - `func Build(ctx, api API, src Lister, root string, st *Store) error`: `api.DiffLast`
    first, then `src.ListR("")`, then `ReplaceAll(root, …)` (one transaction). Items get their
    ID from `fs.IDer`, their parent from the parent path's ID; top-level items get `root`
    (Task 5 passes the wrapped remote's `root_folder_id` option, default `d0`).
  - `type API interface { Account(ctx) (string, error); DiffLast(ctx) (int64, error); Diff(ctx, from int64) (next int64, ev []Event, reset bool, err error) }` (consumed here only for `DiffLast`; real impl in Task 5)
  - `type Event struct { Kind string; ID, Parent string }` (`Kind` = pCloud event name)

- [ ] **Step 1: Failing tests** (fake `API`; `Lister` = rclone `memory` backend with IDs from a test wrapper):
  `TestBuildThenLookup` (3 folders, 5 files; `Lookup("a/b/c.jpg")`, `Children("a")`, `PathOf`);
  `TestOpenOtherAccountIsNotReady` (built for `"1"`, opened with `"2"` → `Ready()==false`, `Children` false);
  `TestCorruptFileRebuilds` (garbage file → `Open` gives an empty store, no error, `.bad` kept);
  `TestBuildFailureKeepsOldIndex` (`ListR` error → previous contents and `diffid` unchanged);
  `TestDiffIDRecordedBeforeListing` (`Build` stores the `DiffLast` value taken before `ListR`);
  `TestReplaceChildrenKeepsMovedSubtree` (`a/b` renamed `a/x` with same ID → `Lookup("a/x/c.jpg")` ok, `a/b/c.jpg` gone);
  `TestReplaceChildrenDropsDeletedSubtree` (`a/b` missing → its files gone, `gone==["a/b"]`).
- [ ] **Step 2: Run** `bash fork/build.sh test`. Expected: FAIL.
- [ ] **Step 3: Implement.** Buckets: `items` (ID → item), `children` (parent ID + `/` + name → ID), `meta`. Paths are derived from parent links, never stored.
- [ ] **Step 4: Run** `bash fork/build.sh test`. Expected: PASS. Commit.

### Task 4: `pcsindex` feed: resume, re-list changed folders, notify, reset, daily re-list

**Files:** Create `fork/pcsindex/feed.go`, `fork/pcsindex/feed_test.go`.

**Interfaces:**
- Consumes: Task 3's `Store`, `API`, `Event`, `Lister`, `Build`.
- Produces:
  - `func (st *Store) Affected(ev []Event) []string`: folder IDs to re-list: each event's
    `Parent` plus, for an ID already in the index, its current (old) parent; folders not in
    the index are dropped.
  - `func Refresh(ctx, src Lister, st *Store, dirs []string) (changed []string, err error)`:
    re-list each folder (`src.List`) and `ReplaceChildren`; a new child folder not in the
    index is listed with `src.ListR` and added; returns changed folder paths (old and new).
  - `func Follow(ctx, api API, src Lister, root string, st *Store, notify func(path string), daily time.Duration)`:
    long-polls `Diff(st.DiffID())`, `Refresh`es the affected folders, then `SetDiffID(next)`
    (only after the refresh succeeded); `reset` → `Build`, notify `""` (everything);
    every `daily` → a fresh listing compared folder by folder, only differing folders replaced and notified.

- [ ] **Step 1: Failing tests:**
  `TestMoveRefreshesOldAndNewParent` (file event with a new parent → both parents re-listed and notified);
  `TestFolderRenameKeepsChildren` (`modifyfolder` → parent re-listed once; child paths under the new name; no `ListR`);
  `TestFolderMovedInIsListed` (event parent in the index, child folder unknown → `ListR` of it, subtree present);
  `TestEventsOutsideIndexIgnored` (event whose parent and ID are unknown → no `List` call);
  `TestFollowResumesFromSavedDiffID` (fake records `Diff(from)` == stored diffid);
  `TestDiffIDNotAdvancedOnRefreshError` (`List` fails → diffid unchanged, retried);
  `TestFollowRebuildsOnReset` (`reset=true` → `Build` runs, `notify("")`);
  `TestDailyRelistNotifiesOnlyDifferences`.
- [ ] **Step 2: Run** `bash fork/build.sh test`. Expected: FAIL.
- [ ] **Step 3: Implement.** Errors back off 2 s → 5 min and never clear the index.
- [ ] **Step 4: Run** `bash fork/build.sh test`. Expected: PASS. Commit.

### Task 5: `pcsindex` backend and the real pCloud API (fork P-14)

**Files:** Create `fork/pcsindex/pcsindex.go`, `fork/pcsindex/api.go`,
`fork/pcsindex/pcsindex_test.go`, `fork/pcsindex/api_test.go`; modify
`fork/pcsrclone/main.go` (import), `fork/PATCHES.md` (P-14), `fork/README.md`.

**Interfaces:**
- Consumes: Tasks 3–4.
- Produces:
  - rclone backend `pcsindex`, options `remote` (wrapped pCloud remote, e.g. `pcs:`) and
    `index_path`. `NewFs` opens the wrapped remote (`cache.Get`), the API, and the store;
    if the store can't open, it logs once and every call delegates (no index).
  - `List`/`NewObject` from the store when `Ready()`; else delegate. Objects returned are the
    wrapped remote's objects for I/O: `NewObject` from the index returns a lazy object
    (size, modtime, `ID()` from the index) that resolves the wrapped object on first
    `Open`/`Update`/`Remove`.
  - `Put`, `Mkdir`, `Rmdir`, `Move`, `DirMove`, `Remove`, `Update` delegate, then update
    the store from the result (`Put` of the returned object's ID; a missing ID → no index
    entry, the next feed event lists it).
  - `ChangeNotify` starts `Follow` (daily = 24h), calling `notify(path, fs.EntryDirectory)`.
    `Features()` copies the wrapped remote's, with `SlowHash` set (P-13 still applies).
  - `func newAPI(ctx, remote string) (API, error)` in `api.go`: an oauth client on the
    wrapped remote's config section (`fs.ConfigMap`), pCloud's public rclone client ID, API
    host from its `hostname` option (default `api.pcloud.com`). Calls: `userinfo` (account =
    `userid`), `diff last=0` (DiffLast), `diff diffid=N block=1` with a 90 s timeout
    (`result != 0` or an expired diffid → `reset=true`). Never logs the token.

- [ ] **Step 1: Failing tests:**
  `TestListServedFromIndex` (counting wrapper: no `List` reaches the wrapped remote once built);
  `TestOpenReadsThroughWrapped` (content equals the memory backend's);
  `TestPutUpdatesIndex` (new file lists at once);
  `TestNotBuiltDelegates` (empty store → `List` answers from the wrapped remote);
  `TestLockedIndexRunsWithout` (store held open by another `Open` → backend works, delegating);
  `TestChangeNotifyReportsChangedFolders`;
  `TestAPIDiffRequests` (`httptest` server: `diff last=0`, then `diffid=N&block=1`; `result 2000`
  → reset; auth header present, never in logs).
- [ ] **Step 2: Run** `bash fork/build.sh test`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `bash fork/build.sh test`. Expected: PASS. Row P-14. Commit.
- [ ] **Step 5 (only with the owner's OK): sandbox live check** on `pcs-sandbox:`: build,
  `pcs-rclone lsf` served from the index, a file added in `/pCloud Sync Test` through the
  web or API appears after the feed event. Record in `docs/test-results/`.

### Task 6: The agent mounts over `pcsindex` — owner check

**Files:** Modify `cmd/pcs-agent/roots.go`, `internal/mount/mount.go` (`--dir-cache-time`
from a `Worker` field), tests beside them; sign-out path (delete `<home>\index\`);
`docs/adr/0023-network-drive-speed.md`, `ROADMAP.md`, `CHANGELOG.md`, `TEST_PLAN.md`,
`docs/test-results/2026-12-18-drive-speed.md`.

**Interfaces:**
- Consumes: Task 5's backend; Task 2's `mountBin`.
- Produces: `func indexRemote(remote, dbPath string) string` → the connection string
  `:pcsindex,remote='<remote>',index_path='<dbPath>':` (single quotes doubled inside values);
  `Worker.DirCacheTime string` (empty → `5m`).

- [ ] **Step 1: Failing tests:** `TestIndexRemoteQuotes` (path with a space and a `'`);
  the network drive's worker gets `indexRemote("pcs:", <home>\index\pcloud.db)` and
  `DirCacheTime "8760h"` only when `mountBin` returned the engine; on the official rclone
  fallback it keeps the plain remote and `5m`; signing out deletes `<home>\index\`.
- [ ] **Step 2: Run** `go test ./cmd/pcs-agent ./internal/mount`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `bash scripts/check.sh`. Expected: all checks passed. Commit, push, CI, rebuild `Stratus.exe`.
- [ ] **Step 5: Owner check on the real library:** first start builds the index (record how
  long, the index file's size, the drive's memory); after a restart, folders open with no
  wait; a file moved on pCloud's website disappears from its old folder and appears in the
  new one within seconds. Record results; then decide range-only reads (ADR-0023 step 3).

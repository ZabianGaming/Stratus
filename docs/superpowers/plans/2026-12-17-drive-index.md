# Network Drive: stable file IDs and a saved index — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Folders on Stratus's Network Drive open instantly and Windows keeps its previews and
file details across restarts, like pCloud Drive.

**Architecture:** Two additions to the fork (packages only, no tracked rclone file edited),
built into `pcs-rclone.exe`. `fork/pcsmount` is a copy of rclone's `cmd/cmount` that reports
each item's pCloud ID as its file ID. `fork/pcsindex` is a backend that wraps the pCloud
remote: the account's metadata lives in a local bbolt file, built once from a recursive
listing and kept current from pCloud's `diff` feed (resuming at the saved `diffid`). The agent
mounts the drive with `pcs-rclone.exe mount` over a `pcsindex` remote.

**Tech Stack:** Go, rclone v1.76.1 (pinned), WinFsp via cgofuse, bbolt (`go.etcd.io/bbolt`, already in rclone's module).

**Spec:** `docs/adr/0023-network-drive-speed.md` (Part 2).

## Global Constraints

- Fork: add packages only. `fork/build.sh` must keep refusing a modified upstream checkout.
  Every change gets a regression test and a row in `fork/PATCHES.md` (next: P-12).
- File ID for an item with a pCloud ID: files `f<N>` → `N`; folders `d<N>` → `N | 1<<62`;
  anything else (no ID yet, e.g. written but not uploaded) → rclone's counter `| 1<<63`.
- The index never holds file contents: id, parent id, name, is-folder, size, modified time,
  hash, plus `diffid` and the account's `userid`.
- Index file: `<home>\index\<drive name>.db`. A different `userid`, a feed reset, or an
  unreadable file → rebuild from a fresh listing; never serve a half-built index.
- Events are hints only: a full re-list once a day, applied as a diff against the index.
- Drive flags once the index is in: `--dir-cache-time 8760h`; all Part 1 flags stay.
- Never run tests against the owner's library; live checks are the owner's.

## Review Focus

- A file written through the drive and not uploaded yet has no pCloud ID: it must get a
  fallback file ID that never equals a real one, and still list (Task 1, Task 5).
- A folder renamed or moved on pCloud: the old and new parent folders both refresh, and
  everything inside shows under the new path (Task 4).
- Signing out and into another account: the old account's index is never shown (Task 3, Task 6).
- The PC asleep for a week, or pCloud resetting the feed: the index catches up or rebuilds;
  it is never stale without limit (Task 4).
- The index file missing, corrupt or locked by a second Stratus: rebuild, or the drive runs
  without the index; it never fails to mount because of it (Task 3, Task 6).

---

### Task 1: `pcsmount`: stable file IDs (fork P-12)

**Files:**
- Create: `fork/pcsmount/` — copy of `.tools/rclone-v1.76.1/cmd/cmount/*.go` (no tests);
  build constraint reduced to `//go:build windows`; package `pcsmount`; registers the
  command `mount` (as `cmount` does on Windows).
- Create: `fork/pcsmount/ino.go`, `fork/pcsmount/ino_test.go`
- Modify: `fork/build.sh`, `fork/sync.sh` (copy `fork/pcsmount` to `$SRC/cmd/pcsmount`),
  `fork/pcsrclone/main.go` (import it), `fork/PATCHES.md`, `fork/README.md`, `AGENTS.md`
  (fork rule: "add packages only; `ondemand`, `pcsmount`, `pcsindex`"), `TEST_PLAN.md`

**Interfaces:**
- Produces: `func stableIno(node vfs.Node) uint64` used by `(*FS).stat` in place of `node.Inode()`.

- [ ] **Step 1: Build spike.** Copy the package, change only the package name and build
  constraint, add the import, run `bash fork/build.sh`. Expected: `pcs-rclone.exe mount --help`
  works without cgo. If cgofuse needs cgo/WinFsp headers here, stop and report: the plan
  changes (cgo toolchain in CI) before any other step.
- [ ] **Step 2: Write the failing test** `TestStableInoFromPcloudID` in `ino_test.go`, with a
  fake `vfs.Node` whose `DirEntry()` returns an entry implementing `fs.IDer`:
  `ID()=="f12345"` → `12345`; `"d77"` → `77|1<<62`; `""` and `"x9"` → `node.Inode()|1<<63`;
  `DirEntry()==nil` → `node.Inode()|1<<63`; the root folder (`"d0"`) → `1<<62`.
- [ ] **Step 3: Run** `bash fork/build.sh test` (add `./cmd/pcsmount/...` to its test list). Expected: FAIL, `stableIno` undefined.
- [ ] **Step 4: Implement `stableIno`** and use it in `(*FS).stat`. No other change to the copy.
- [ ] **Step 5: Run** `bash fork/build.sh test`. Expected: PASS. Then real WinFsp: extend
  `internal/mount/TestMountServesAndWritesThrough` to also run with `.tools/out/pcs-rclone.exe`
  when present (local remote: fallback IDs) and check `hello.txt` reads.
- [ ] **Step 6:** Row P-12 in `fork/PATCHES.md` (what, why: ADR-0023, test). Commit.

### Task 2: The drive runs on `pcs-rclone.exe` — owner go/no-go

**Files:** Modify `cmd/pcs-agent/roots.go` (mount worker `Bin`), `cmd/pcs-agent/roots_test.go`
or the existing mount-start test, `docs/adr/0023-network-drive-speed.md`, `TEST_PLAN.md`.

**Interfaces:** Consumes Task 1's `pcs-rclone.exe mount` (same arguments as official rclone).

- [ ] **Step 1: Failing test:** the network drive's worker uses `cfg.Engine` (pcs-rclone);
  when `cfg.Engine` is missing on disk it falls back to `cfg.Rclone` and records
  `mount-engine-fallback` once.
- [ ] **Step 2: Run** `go test ./cmd/pcs-agent -run <name>`. Expected: FAIL.
- [ ] **Step 3: Implement** in the mount start in `roots.go`.
- [ ] **Step 4: Run** `bash scripts/check.sh`. Expected: all checks passed. Commit, push, CI, rebuild `Stratus.exe`.
- [ ] **Step 5: Owner check (go/no-go for Tasks 3–6):** open SEMA Photos in Details view,
  restart Stratus, open it again; `fsutil file queryfileid` on two files gives the same IDs
  both times. Go: the second open is fast. No-go: record it in
  `docs/test-results/2026-12-17-drive-speed.md` and stop; find what else Windows checks.

### Task 3: `pcsindex` store and first build

**Files:** Create `fork/pcsindex/store.go`, `fork/pcsindex/api.go`, `fork/pcsindex/store_test.go`;
modify `fork/build.sh`, `fork/sync.sh` (copy to `$SRC/backend/pcsindex`).

**Interfaces:**
- Produces:
  - `type Item struct { ID, Parent int64; Folder bool; Name string; Size int64; Modified time.Time; Hash string }`
  - `type API interface { UserID(ctx) (int64, error); DiffLast(ctx) (int64, error); ListAll(ctx) ([]Item, error); Diff(ctx, from int64) (next int64, ev []Event, reset bool, err error) }`
    (real impl: pCloud `userinfo`, `diff last=0`, `listfolder folderid=0 recursive=1`,
    `diff diffid=N block=1`; authenticated with the wrapped remote's token via `lib/oauthutil`,
    API host from its `hostname`)
  - `type Event struct { Kind string; Item Item }` (`Kind` = pCloud event name, e.g. `createfile`, `modifyfolder`, `deletefile`)
  - `func Open(path string, userID int64) (*Store, error)`; `(*Store).Ready() bool`;
    `Children(parent int64) []Item`; `Lookup(path string) (Item, bool)`; `PathOf(id int64, folder bool) (string, bool)`;
    `Replace(items []Item, diffid int64) error` (one transaction); `DiffID() int64`; `Close() error`
  - `func Build(ctx, api API, st *Store) error`: `DiffLast` first, then `ListAll`, then `Replace`.

- [ ] **Step 1: Failing tests** (fake `API`):
  `TestBuildThenLookup` (tree of 3 folders/5 files; `Lookup("a/b/c.jpg")`, `Children`, `PathOf`);
  `TestOpenOtherAccountIsNotReady` (store built for userid 1, opened with 2 → `Ready()==false`, empty);
  `TestCorruptFileRebuilds` (garbage file → `Open` returns a fresh empty store, no error);
  `TestBuildFailureKeepsOldIndex` (`ListAll` error → previous contents and `diffid` unchanged);
  `TestDiffIDRecordedBeforeListing` (`Build` stores the `DiffLast` value taken before `ListAll`).
- [ ] **Step 2: Run** `bash fork/build.sh test`. Expected: FAIL.
- [ ] **Step 3: Implement** in `store.go` (buckets `items` by id key `f<N>`/`d<N>`, `children` by parent, `meta`: `userid`, `diffid`, `built`).
- [ ] **Step 4: Run** `bash fork/build.sh test`. Expected: PASS. Commit.

### Task 4: `pcsindex` feed: resume, apply, notify, reset, daily re-list

**Files:** Create `fork/pcsindex/feed.go`, `fork/pcsindex/feed_test.go`.

**Interfaces:**
- Consumes: Task 3's `Store`, `API`, `Event`, `Build`.
- Produces: `func (st *Store) Apply(ev []Event, next int64) (changedDirs []string, err error)` (one
  transaction; returns parent paths to refresh, old and new);
  `func Follow(ctx, api API, st *Store, notify func(path string, folder bool), daily time.Duration)`.

- [ ] **Step 1: Failing tests:**
  `TestApplyMoveNotifiesOldAndNewParent` (`modifyfile` with a new parent → both parents);
  `TestApplyFolderRenameMovesChildrenPaths` (`modifyfolder` rename → `Lookup` of a child under the new path, old path gone);
  `TestApplyIsIdempotent` (same batch twice → same store);
  `TestFollowResumesFromSavedDiffID` (fake records `Diff(from)` == stored diffid);
  `TestFollowRebuildsOnReset` (`reset=true` → `Build` runs, all folders notified);
  `TestDailyRelistAppliesDifferences` (fake listing differs → only changed folders notified).
- [ ] **Step 2: Run** `bash fork/build.sh test`. Expected: FAIL.
- [ ] **Step 3: Implement.** Errors back off 2 s → 5 min and never clear the index.
- [ ] **Step 4: Run** `bash fork/build.sh test`. Expected: PASS. Commit.

### Task 5: `pcsindex` backend

**Files:** Create `fork/pcsindex/pcsindex.go`, `fork/pcsindex/pcsindex_test.go`; modify
`fork/pcsrclone/main.go` (import), `fork/PATCHES.md` (P-13).

**Interfaces:**
- Consumes: Tasks 3–4.
- Produces: rclone backend `pcsindex`, options `remote` (wrapped pCloud remote) and
  `index_path`. `List` from the store; `NewObject` from the store; objects expose `ID()`
  as `f<N>`/`d<N>`; `Open`, `Update`, `Remove`, `Put`, `Mkdir`, `Rmdir`, `Move`, `DirMove`
  delegate to the wrapped remote, then update the store from the result; `ChangeNotify`
  runs `Follow`. Until the first build finishes, `List`/`NewObject` delegate to the wrapped remote.

- [ ] **Step 1: Failing tests** (wrapped remote: rclone `memory` backend with the same tree as the fake `API`):
  `TestListServedFromIndex` (no call reaches the wrapped remote for `List`);
  `TestOpenReadsThroughWrapped` (content equals the memory backend's);
  `TestPutUpdatesIndex` (new file lists at once, with the wrapped result's ID or a fallback);
  `TestNotBuiltDelegates` (empty store → `List` answers from the wrapped remote);
  `TestChangeNotifyReportsFeedPaths`.
- [ ] **Step 2: Run** `bash fork/build.sh test`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `bash fork/build.sh test`. Expected: PASS. Commit.

### Task 6: The agent mounts over `pcsindex` — owner check

**Files:** Modify `cmd/pcs-agent/roots.go`, `internal/mount/mount.go` (`--dir-cache-time`
from a `Worker` field), tests beside them; `docs/adr/0023-network-drive-speed.md`,
`ROADMAP.md`, `CHANGELOG.md`, `TEST_PLAN.md`, `docs/test-results/2026-12-17-drive-speed.md`.

**Interfaces:**
- Consumes: Task 5's backend; Task 2's engine selection.
- Produces: `func indexRemote(remote, dbPath string) string` → the connection string
  `:pcsindex,remote='<remote>',index_path='<dbPath>':` (single quotes doubled inside values).

- [ ] **Step 1: Failing tests:** `TestIndexRemoteQuotes` (path with a space and a `'`);
  the drive's worker gets `indexRemote("pcs:", <home>\index\pcloud.db)` and
  `--dir-cache-time 8760h` only when running on pcs-rclone; with the official rclone
  fallback it keeps the plain remote and `5m`; signing out deletes `<home>\index\`.
- [ ] **Step 2: Run** `go test ./cmd/pcs-agent ./internal/mount`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `bash scripts/check.sh`. Expected: all checks passed. Commit, push, CI, rebuild.
- [ ] **Step 5: Owner check on the real library:** first start builds the index (record how
  long, the index file's size and the drive's memory); after a restart, folders open with no
  wait; a file moved on pCloud's website disappears from its old folder and appears in the
  new one within seconds. Record results; then decide adaptive read-ahead (ADR-0023 step 3).

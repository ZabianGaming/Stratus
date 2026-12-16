# Change-feed checks Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Syncs run when pCloud or the PC reports a change in them, with a full check at least every 6 hours.

**Architecture:** `internal/pcloudapi` gains `/diff` and folder-parent lookups; a new `internal/feed` package long-polls one remote and maps events to pair folder IDs; `cmd/pcs-agent/pairs.go` starts one feed per remote and wakes pair loops, which choose 6 h or the old interval from the feed's health.

**Tech Stack:** Go (repo toolchain, `. scripts/goenv.sh`), fake pCloud `internal/pcloudapi/pcloudfake`.

**Spec:** `docs/adr/0020-change-feed-checks.md`

## Global Constraints
- Full check period while the feed is healthy: **6 hours**. Unhealthy: the pair's `interval`, default **5 minutes**.
- Feed-triggered runs at most once per **1 minute** per sync.
- Long-poll client timeout **90 s**; a timeout is not an error. Error backoff **30 s → 5 min**.
- Gap of more than **10 minutes** between feed replies = unsure: wake all, unhealthy until next reply.
- Events under the lease folder (`.pcs` in `lease_root_id`) are ignored.
- Never send burst traffic: every request goes through the client's pacing.
- Copy: "Watching pCloud for changes" / "Checking every 5 min".

## Review Focus
- Feed answers immediately with an error repeatedly (revoked token 1000/2000): must back off, never spin. → Task 2 test `TestFeedBacksOffOnErrors`.
- A pair whose pCloud folder does not exist yet (created by its first sync): stays on the old interval, no crash. → Task 3 test in agent.
- Remote scoped by `root_folder_id` (sandbox): folder resolution starts there, and events above it are ignored. → Task 2 test `TestFeedWakesOnlyPairsContainingTheChange` uses a scoped root.
- Agent shutdown while a long-poll is waiting: returns promptly (context). → Task 2 test `TestFeedStopsWithContext`.
- Burst of 100 events for one pair: one wake, not 100. → Task 2 test (coalesce).

---

### Task 1: pCloud client: diff and folder parents (+ fake)

**Files:** Modify `internal/pcloudapi/client.go`, `internal/pcloudapi/pcloudfake/fake.go`; Test `internal/pcloudapi/client_test.go`.

**Interfaces — Produces:**
- `type DiffEntry struct { Event string; Meta DiffMeta }`, `type DiffMeta struct { FolderID, ParentFolderID, FileID uint64; IsFolder bool; Name string }` (JSON: `event`, `metadata{folderid,parentfolderid,fileid,isfolder,name}`)
- `func (c *Client) DiffLast(ctx) (int64, error)` — `diff?last=0`, returns `diffid`.
- `func (c *Client) Diff(ctx, from int64) (next int64, entries []DiffEntry, err error)` — `diff?diffid=from&block=1`, own HTTP timeout 90 s; a client timeout returns `(from, nil, ErrNoChange)`.
- `var ErrNoChange = errors.New(...)`
- `Folder` gains `Parent uint64 \`json:"parentfolderid"\``; `func (c *Client) Subfolders(ctx, id) (Folder, error)` — `listfolder` with `nofiles=1`.
- Fake: `func (f *Cloud) Event(kind string, meta map[string]any)` appends an event (diffid increments); `diff` with `block=1` waits up to `f.BlockFor` (default 200 ms) for an event after `diffid`, else returns no entries with the same diffid; `f.DiffError int` makes the next diff reply that result code; folder meta includes `parentfolderid`; `nofiles` accepted.

- [ ] Test `TestDiffReturnsEventsAfterPosition`: `DiffLast`=p; fake `Event("createfile", {parentfolderid: 5, fileid: 9})`; `Diff(p)` returns 1 entry with ParentFolderID 5 and next > p; `Diff(next)` returns no entries within BlockFor.
- [ ] Implement; run `go test ./internal/pcloudapi/...` → PASS. Commit.

### Task 2: `internal/feed`

**Files:** Create `internal/feed/feed.go`, `internal/feed/feed_test.go`.

**Interfaces — Consumes:** Task 1. **Produces:**
- `type API interface { DiffLast(ctx) (int64, error); Diff(ctx, int64) (int64, []pcloudapi.DiffEntry, error); Subfolders(ctx, uint64) (pcloudapi.Folder, error) }`
- `type Feed struct { API API; Root uint64 /* remote's root_folder_id */; Ignore []uint64; Wake func(names []string); Health func(ok bool); Now func() time.Time; Backoff func(n int) time.Duration }`
- `func (f *Feed) Add(name, remotePath string)` — registers a pair by its path relative to Root before `Run`.
- `func (f *Feed) Run(ctx) error` — resolves pair folders (unresolved pairs are never woken by events, only by "unsure"), takes the position, loops. Health(true) after each good reply; on error/refused position/gap>10 min: Wake(all names), Health(false), back off, retake position when refused.
- Placement: walk parent map from the event's parent (and the item's previously known parent) up to Root/0; unknown folder → `Subfolders` once, cached; stop at an ignored ID (ignore) or a pair folder (wake). Coalesce names per reply.

- [ ] Tests: `TestFeedWakesOnlyPairsContainingTheChange` (scoped root, two sibling pairs, nested folder resolved through listfolder, event above root ignored), `TestFeedMoveOutWakesTheOldPair`, `TestFeedIgnoresLeaseFolder`, `TestFeedCoalescesABurst`, `TestFeedErrorsWakeAllAndReportUnhealthy` (DiffError then recovery → Health false then true), `TestFeedBacksOffOnErrors` (Backoff called with growing n, bounded calls), `TestFeedStopsWithContext`.
- [ ] Implement; `go test -race ./internal/feed` → PASS. Commit.

### Task 3: agent wiring, status, UI, docs

**Files:** Modify `cmd/pcs-agent/pairs.go`, `cmd/pcs-tray/ui/index.html`; Test `cmd/pcs-agent/feed_test.go`; docs.

- `pairManager` gains `feedKicks map[string]chan struct{}` (buffer 1, non-blocking send), `feedOK map[string]bool`, `fullEvery time.Duration` (6 h), `feedSpacing time.Duration` (1 min). Loop: a feed kick less than `feedSpacing` after the last run end arms a timer for the remainder; after a run `next = fullEvery` if `feedOK[name]` else `interval` (backoff rules unchanged).
- `startPairs`: group runnable pairs by remote name; per remote build `feed.Feed` from `apiClient` + `root_folder_id` from the cred store; `Ignore` = lease `.pcs` folder ID when the lease remote matches (looked up with `Subfolders(lease_root_id)`); run in a goroutine. Failure to build → pairs stay on the old interval.
- `pairState` gains `Watch string` ("feed"|"interval"); UI shows the copy from Global Constraints on each sync card.
- [ ] Tests: `TestFeedWakeRunsThePairOncePerMinute`, `TestNextCheckIsSixHoursOnlyWhileTheFeedIsHealthy` (fake runner via existing e2e helpers or a stubbed Execute).
- [ ] Docs: ROADMAP (v0.2.0 built; fix stale "built on branch" lines), TEST_PLAN, CHANGELOG. `bash scripts/check.sh` → all checks passed. Commit, push, verify SHA, CI green.

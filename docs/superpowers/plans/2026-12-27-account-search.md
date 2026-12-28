# Account-wide Search Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Search every pCloud file by name, type, size and date from the dashboard.

**Architecture:** page → agent `drive-search` → rc `pcs/search` in the drive → `pcsindex` scan.

**Tech Stack:** Go, rclone v1.76.1 fork packages, bbolt, WebView2 page.

**Spec:** `docs/adr/0025-account-search.md`

## Global Constraints
- Fork: add packages only; regression test and row P-20 in `fork/PATCHES.md`.
- At most 200 results, newest first; query 2 to 200 characters; reply under 200 KB.
- Never list pCloud for a search; never log or journal the search text.
- Live test only in `/pCloud Sync Test`.

## Review Focus
- Accented name uploaded from a Mac, typed on Windows: found (Task 1).
- Long folder paths times 200 results: the reply is cut, not refused by the pipe (Task 2).
- Name with `:`, `?`, a comma or spaces: selected in Explorer (Tasks 2, 3).
- Drive restarting or index building: said so, never "no matches" (Tasks 1, 2, 3).
- Slow answer to earlier typing: never replaces a newer one (Task 3).

### Task 1: Search in the index and the drive
**Files:** create `fork/pcsindex/search.go`, `search_test.go`, `fork/pcsmount/search.go`, `search_test.go`; modify `fork/pcsmount/fs.go` (`NewFS` calls `publishSearch`), `fork/PATCHES.md`.

**Produces:** `(*Fs).Search(ctx, Query) (Result, error)`; `Query{Text, Kind, MinSize, MaxSize, After, Before, Limit}`; `Result{State, Items []Hit, Total, More, Listed}`; `Hit{Remote, Folder, Size, Modified}`; rc `pcs/search` with the same fields in JSON (`text, kind, min_size, max_size, after, before, limit`; `state, items, total, more, listed`; `remote, folder, size, modified`).

- [x] Failing tests: words/case/accents, each filter, cap with total, order, paths after a folder move, building and no index, no remote calls, canceled context, rc with and without an index.
- [x] Implement; `bash fork/build.sh test` passes; benchmark 54,000 items alone and with folder listings running.
- [x] Commit.

### Task 2: Agent
**Files:** create `cmd/pcs-agent/drivesearch.go`, `drivesearch_test.go`; modify `internal/rcproc/rcproc.go` (`StatusError`), `internal/mount/mount.go`, `mount_test.go`, `cmd/pcs-agent/core.go`.

**Produces:** `(*mount.Worker).Search(ctx, SearchQuery) (SearchResult, error)`, `mount.ErrNoSearch` (HTTP 404); `mount.DrivePath(letter, remote string) string`; agent method `drive-search` returning the result with `path` on each item.

- [x] Failing tests: input limits, unknown fields refused, each drive state, 404 → `none`, reply size, paths; a real mount serves a file whose name has `:` and `?` at `DrivePath`.
- [x] Implement; tests pass. Commit.

### Task 3: Dashboard
**Files:** modify `cmd/pcs-tray/agent.go` (allow `drive-search`; `explorerLine(path string, dir bool) string`), `cmd/pcs-tray/ui/index.html`, `tray_test.go`.

- [x] Failing test: `explorerLine` quotes only the path (`/select,"P:\a b, c.txt"`).
- [x] Page: input, three filters, table, state messages, 250 ms typing delay, sequence number to drop old answers, folder fallback when a file cannot be opened.
- [x] Check the page in a browser with a fake bridge, light and dark. Commit.

### Task 4: Docs and checks
- [x] CHANGELOG, ROADMAP, TEST_PLAN; live sandbox test (file added directly to pCloud is found); `bash scripts/check.sh`; push, verify SHA, CI.

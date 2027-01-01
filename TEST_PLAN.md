# Test plan

## Principles
- Default to fakes: local-directory remotes and generated datasets. CI never touches
  pCloud.
- Live tests are opt-in, run only against a **separate test account or a dedicated
  sandbox folder**, and need owner authorization. Credentials come through a secure
  prompt and are never stored in the repository.
- Every result records the OS build, rclone/fork version, flags, dataset, repetitions
  and the median/p95.
- No test may run against the production library or the official client's roots.

## Suites
| Suite | Scope | Where |
|---|---|---|
| Unit | Agent policy, overlap canonicalization, auth state machine, guards | CI |
| Engine regression | Fork patches: missing root, empty root, mass delete, partial files, ChangeNotify gap | CI (Windows runner, CFAPI available) |
| Integration (fixtures) | `poc/*` evolved into repeatable tests: bisync matrix, race, CFAPI hybrid, drive letter, kill/restart | CI + local |
| Fault injection | Kill GUI/agent/engine/bisync; network loss, DNS failure, 4000/5000 errors, revoked token, disk full, locked file, sleep/resume, clock skew, corrupted DB/config | Local + VM |
| Multi-device | 5-device matrix (H05): concurrent edits, delete vs edit, rename vs edit, offline reconnect, stale-listing race | VMs + sandbox |
| Performance | Idle CPU/RAM, enumeration latency, bulk ZIP, photo scan, random reads, throughput vs native NTFS and the official client | Bench PC |
| Explorer | Notification churn and scroll stability (Process Monitor/ETW) | Bench PC |
| Security | Secret redaction scan of logs and process command lines, pipe ACLs, rc auth, config ACLs | CI + local |
| Soak | 7 days, then a 30-day pilot; leaks, recovery counts | Pilot PC |
| Cache (ADR-0022) | `internal/cache` (95/90 thresholds, oldest first, ties, nothing freeable, scan skips cloud-only and counts pinned apart); `cmd/pcs-agent/TestCleaner*` (checks only when the download counter changes or goes down, start, daily, low space once; refusals tried once; triggers coalesce; Clear), `TestCache*`, `TestNetDriveCache*`, `TestValidateCacheDir`, `TestClearCacheTouchesOnlyStratusSubfolder`, `TestNetDriveMissingCacheLocationHolds`; real Cloud Files `internal/ondemand/TestOpeningADownloadedFileUpdatesLastAccess` (go/no-go), `TestStatusReportsHydratedBytes`, `TestOverLimitCleanupFreesOldestAndNeverOpenDirtyOrPinned`; fork `TestHydratedBytesCountsCompletedHydrations`; `cmd/pcs-tray/TestPageCallsOnlyDefinedFunctions` (every function the page calls is defined: a missing one made the Save button do nothing); owner: Settings page, real P: with a small limit, real Cloud Files folder over its limit | CI + local + owner |
| Network Drive speed (ADR-0023) | `internal/mount/TestMountArgsSpeedFlags` (fixed serial, `--buffer-size 1M`, 15 s poll, free-space floor; none passed when unset); real WinFsp `TestMountServesAndWritesThrough` (Windows reports the fixed volume serial); fork `pcsmount/TestStableInoFromPcloudID` (file IDs from pCloud IDs, fallback range for items without one) and real WinFsp `TestForkMountServesAndWritesThrough` (the fork's `mount` serves, writes and reports fallback IDs on a local remote); `cmd/pcs-agent/TestMountBinUsesEngineAndFallsBackOnce` (drives use pcs-rclone, official rclone with one notice when it is missing); fork `pcsmount/TestFastFingerprintsSkipTheHash` / `TestFastFingerprintsOnlyWhenAsked` (no hash in cache checks with `--vfs-fast-fingerprint`), `TestPrefetchReadsHeadAndTailOfMediaOnly` (start and end of photos and videos land in the cache, other files untouched), `TestPrefetchCapsSkipsRecentFoldersAndCanBeOff`; `internal/mount/TestMountArgsFastFingerprintAndPrefetch`, `cmd/pcs-agent/TestDrivePrefetchOnlyOnEngine`; real WinFsp fork mount accepts `--prefetch-media`; measured on the owner's library (`docs/test-results/2026-12-18-drive-speed.md`); `cmd/pcs-agent/TestDriveVolumeSerialIsStable` (same per home and name, a test home differs, path spelling ignored), `TestCacheLimitsDefaultsAndLegacy` (drive 5 GB, Cloud Files 2 GB); saved index (fork P-14): `fork/pcsindex` store, feed and backend tests (see `fork/PATCHES.md` P-14; fake pCloud API and listing, a memory remote for I/O, `httptest` for the diff API), `internal/mount/TestMountArgsIndex`, `TestIndexRemoteQuotes`, `cmd/pcs-agent/TestDriveIndexPathOnlyForNetworkDriveOnEngine`, `TestSignOutForgetsIndex`; header store (fork P-15): `fork/pcsmount/headers_test.go` (see `fork/PATCHES.md` P-15), `internal/mount/TestMountArgsHeaderStore`, `cmd/pcs-agent/TestDriveHeaderStoreOnlyForNetworkDriveOnEngine`, Explorer's reads and the sandbox timings in `docs/test-results/2026-12-18-explorer-reads.md`; background fill (fork P-16, P-17 browsed part first): `fork/pcsmount/fill_test.go` (incl. `TestFillGoesToBrowsedPartFirst`, `TestBrowsedPartNeedsOnlyAShortPause`, `TestBrowsingEndsTheRest`), header entry size and log (fork P-18): `TestMidSizeFileKeepsOnlyEnds`, `TestOldWholeEntriesTrimmed`, `TestGetRacingTrimNotServed`, `TestReadlinkWithoutLinksLogsNothing`, `TestUnchangedCacheCleanNotLogged`; PNG/GIF/BMP whole (fork P-19): `TestPNGKeptWhole`, `TestHugePNGNotStored`, `TestWholeTypeNotTrimmed`, `TestFillStoresPNGWholeSkipsHuge`; owner: after a restart the store shrinks to about 4 GB and the fill finishes, `pcsindex/TestNewestFilesOrderAndFilter`, `internal/mount/TestMountArgsHeaderStore` (`--header-fill` only with the index), `cmd/pcs-agent/TestHeaderSettingsDefaultsSaveAndRestart`, sandbox fill run; owner: the dashboard's Photo details progress over a few days, then a never-opened photo folder shows dates at once, and an old folder's neighbours open fast a few minutes after browsing it; live `fork/pcsindex/TestLiveSandbox` (`PCS_LIVE=1`, sandbox only); owner: on the real library, a folder opened before a Stratus restart opens fast after it; the index's first build time and size; a file moved on pCloud's website moves on the drive within seconds | CI + local + live + owner |
| Network drive (ADR-0019) | `cmd/pcs-agent/TestNetDrive*` (held while the pCloud app runs, another pCloud drive is mounted, the letter is in use or WinFsp is missing; Try again; boot wait; enable/disable saves only when allowed; turns on after sign-in with no sync added, `TestCacheSaveWithoutSettingsFile`); `internal/mount` (P allowed, real WinFsp mount); owner: page check and a real P: mount with the pCloud app quit | CI + owner |
| Account search (ADR-0025) | fork `pcsindex/TestSearch*` (words, case, accents, each filter, cap, order, moves and deletes, cancel; without an index it says so and never lists the remote), `BenchmarkSearch54k`, `BenchmarkListFolder` (listings while searching), `pcsmount/TestRCSearch`; `cmd/pcs-agent/TestDriveSearch*` (drive states, input limits, reply fits the pipe); real WinFsp `internal/mount/TestForkMountServesAndWritesThrough` (`DrivePath` opens a name with `:` and `?`; official rclone reports no search); `cmd/pcs-tray/TestExplorerLineQuotesOnlyThePath`; live sandbox `pcsindex/TestLiveSandbox` (a file added directly to pCloud is found); rendered page: typing in the header search bar opens the results from any page, Escape goes back; owner: search on the real library | CI + live + owner |
| Folder sizes (ADR-0026) | fork `pcsindex/TestSizes*` (nested totals, rows add up to the folder, lost items and loops left out, moves and deletes, the 200 largest and the rest, cancel; without an index it says so and never lists the remote), `BenchmarkSizes54k`, `BenchmarkListWhileSizing`, `pcsmount/TestRCSizes`; `cmd/pcs-agent/TestDriveSizes*` (drive states, folder IDs only, reply fits the pipe and still adds up); real WinFsp `internal/mount/TestForkMountServesAndWritesThrough` (no index, official rclone); live sandbox `pcsindex/TestLiveSandbox` (totals equal pCloud's own listing); rendered page: open, close, refresh, deleted folder, drive off, light, dark, narrow, and no function declared twice; owner: the real library | CI + live + owner |
| Duplicate files (ADR-0027) | fork `pcsindex/TestBuildFromAccountRootKeepsHashes`, `TestScopedRootAndRefreshListByID` (requests, names, hashes above 2^63), `TestListingFailsClosed`, `TestListingErrorsAndRetries`, `TestOldIndexIsListedOnceForHashes`, `TestDriveWriteClearsHash`, `TestDuplicates*` (checksum confirms, hash collision and same size rejected, deletes and edits, paging, no index), `TestChangedDuringScanIsNotADuplicate`, `TestScan*` (rate limit, login, offline, stop and continue), `TestShutdownStopsScan`, `TestChecksumsAreWipedWithTheAccount`, `TestAPIChecksum`, `BenchmarkDuplicates54k`; `pcsmount/TestRCDuplicates`; `cmd/pcs-agent/TestDriveDuplicates*` (drive states, input, reply fits the pipe and paging reaches every group); real WinFsp `internal/mount/TestForkMountServesAndWritesThrough` (no index, official rclone); live sandbox `pcsindex/TestLiveSandbox` (listing equals rclone's item by item, planted copies found); rendered page with made-up data: running, results, paging, fingerprints pending, drive off, light, dark, narrow; owner: the real library | CI + live + owner |
| Faster drive start (ADR-0023 amendment) | fork `pcsmount/TestMountDoesNotWaitForTheStore`, `TestStoredEntryServedWhileLoading`, `TestChangesWhileLoadingStand`, `TestWriteInProgressSurvivesLoading`, `TestBudgetAppliedAfterLoading`, `TestFillWaitsForTheStore`, `TestUnreadableStoreStoresNothing`; `cmd/pcs-agent/TestDriveIsStartingUntilItsLetterExists`, `TestUploadsAreCheckedWhileTheDriveStarts`; `cmd/pcs-tray/TestOpenSaysWhenTheDriveIsNotReady`; real WinFsp timing with 23,500 entries, old and new engine (in the ADR); owner: first start after a day | CI + local + owner |
| Missed health checks (ADR-0006 amendment) | `internal/supervisor/TestMissedChecksBelowTheLimitKeepTheWorker` (two misses, an answer, two misses: same process, each miss recorded), `TestChecksMissedInARowRestartTheWorker` (third miss in a row restarts), `TestDefaultPolicyToleratesMissedChecks`; not tested on a PC that is really stalled | CI |
| Data folder name (ADR-0024) | `internal/agentpath/move_test.go` (move, open file retried at the next start, link for older versions and its removal, both folders with data, stray folder, owner's own link, long-path history, saved paths, separate homes); `cmd/pcs-agent/TestSavedPathsFollowTheDataFolderMove` (waiting uploads, pending removals, drive identity); `internal/install/TestHasOlderThan`; real 0.2.0 → 0.3.1 → 0.2.0 → 0.3.1 run recorded in the ADR | CI + local |
| Account page (ADR-0021) | `cmd/pcs-agent/TestAccountInfo*` (userinfo fields, plan and region, 10-minute cache; a refused login retried only after 30 minutes; no login sends nothing); `internal/diag/TestRedact` (email addresses removed); owner: Account page on the installed version | CI + owner |
| Several full mirrors (ADR-0018) | `internal/pairs/TestValidateSeveralMirrors` (siblings allowed; nested or identical pCloud folders refused in either order; nested local folders refused; legacy `mirror` name); `cmd/pcs-agent/TestAgentRunsSeveralMirrors` (two mirrors converge on a fixture, parent refused by `settings-check`); wizard and sandbox run by the owner | CI + owner |
| Syncs list (ADR-0014) | Letter record and cleanup, pause persistence and enforcement, gate pause, Stop for pairs and roots, removal retry, overlap and duplicate names; real-CFAPI detach (`internal/ondemand/TestStoppedRootDetachKeepsDownloadsAndRemovesPlaceholders`) | CI + local |
| Disk space (ADR-0016) | Low space holds and stops downloading pairs, resumes when free (`cmd/pcs-agent/lowspace_test.go`); free space of a not-yet-created folder; used bytes skip cloud-only placeholders (real CFAPI); `rclone size` excludes `/.pcs` | CI + local |
| Trash view and permanent delete (ADR-0017) | `TestTrashClearOnlyDeletesListedTrashItems` (only listed deleted items; refusals never reach pCloud); `TestTrashClearQueuesItemsAddedWhileRunning` (items added while a delete runs are checked against their own folder's listing and queued, duplicates skipped, cancel drops only waiting items, deleted items leave the cached listings); sandbox: pCloud refuses live items, file and folder cleared end to end; OAuth refused and session-only `trash_list`, two-factor, expiry, revoke, other-account refusal, secrets never in URLs (`internal/pcloudapi`, `cmd/pcs-agent/trash_test.go`); paging, filter, one fetch per folder; live probes recorded in the ADR; password sign-in is the owner's | CI + owner |
| Quit and automatic first sync (ADR-0015) | Stop code ends supervision; `quit` stops keeper and core with exit 0 (`TestQuitStopsKeeperAndCore`); first sync starts by itself when nothing differs, waits with a stored reason otherwise (`internal/pairs/firstsync_test.go`, `TestAgentRunsFolderPair`); `remote-mkdir` creates only new folders | CI + local |

## Pass rules
- No silent loss: every byte-distinct version that existed before a scenario exists
  afterwards (on a device, in the cloud, as a conflict copy, or as a verified pCloud
  revision).
- No false "up to date" state, no automatic token clearing, no deletion propagated
  from an unavailable or empty root.
- Proposed targets (not guarantees): idle CPU < 1%, idle RAM < 150 MB with the GUI
  closed, local change detection 1–5 s, worker recovery < 15 s.

## Running
- `bash scripts/check.sh`: gofmt, vet, all tests, Windows build, govulncheck, license scan.
- Opt-in live gates: `PCS_LIVE=1` (pCloud sandbox via `pcs-sandbox:` only, refuses an
  unscoped remote), `PCS_LIVE_TASK=1` (registers and removes `PcloudSync AgentTest`).
- rclone-backed tests use `.poc-fixtures/bin/rclone.exe` or `PCS_RCLONE`, and skip if
  it is absent.
- Tests run under the race detector (`go test -race`, cgo) in CI and in `check.sh`. Locally
  that needs gcc: `winget install BrechtSanders.WinLibs.POSIX.UCRT`; `check.sh` finds it
  on PATH or in the winget package folder, and warns and runs without `-race` if absent.
- Fork suite: `bash fork/build.sh test`. Real-CFAPI agent tests (`internal/ondemand`,
  `internal/policy`, `cmd/pcs-agent` e2e) need `.tools/out/pcs-rclone.exe` and skip without it.
- Live engine check (sandbox only): `python -u poc/live/p2_ondemand_live.py`.
- UI: `go test ./cmd/pcs-tray` (allow-list, path limits, UI close leaves the agent running).
  Visual review: run a throwaway agent with `PCS_HOME`, then `pcs-tray window <tab>` and
  capture with PrintWindow; `PCS_ICON_PREVIEW=<png>` renders the state icons.
- Five-device matrix (sandbox only, ~20 min): `PCS_LIVE=1 go test -run TestLiveFiveDeviceMatrix
  -timeout 50m ./internal/pairs`; `PCS_MATRIX_CFAPI=0` drops the CFAPI device,
  `PCS_MATRIX_ONLY=S6` runs one scenario, `PCS_MATRIX_KEEP=1` keeps folders and logs in
  `.poc-fixtures/p3-matrix`.
- E2E tests set `PCS_HOME`, which also suffixes the pipe and mutex names, so they never
  collide with a real agent.
- One copy at a time: `go test ./cmd/pcs-launch ./internal/single ./internal/agentpath`
  (another folder on the same data is reported, this copy or any installed version of it is
  not, an older unrecorded copy is not; locks are seen without being taken).
- Change feed (ADR-0020): `go test ./internal/feed` against the fake pCloud `diff` (only syncs
  containing a change woken, nested folders through `listfolder`, a move out wakes the old
  sync, the lease folder ignored also when created later, bursts coalesced, an unplaceable
  event / error / long silence wakes everything and reports unhealthy, recovery, backoff on a
  revoked token, stop on shutdown) and `go test -run Feed ./cmd/pcs-agent` (a wake runs the
  sync at most once per spacing; next check 6 h while watched, the interval otherwise).
  Live (sandbox only, owner): upload a file to `/pCloud Sync Test` on the web; the sync runs
  within a minute. First live run passed on v0.2.0 (2026-12-16, owner's test mirror: an idle
  hour with no runs, a delete in pCloud reached the PC within seconds;
  `docs/test-results/2026-12-16-change-feed-live.md`).
- Installer: `go test ./internal/install` (verified payload, tampered/unlisted files refused,
  update keeps previous and prunes, failed update switches back and discards the broken
  version, rollback, uninstall keeps user data). Real binaries, isolated root and agent home:
  build two payloads with `scripts/build-release.sh` into `.poc-fixtures/release/`, then
  `PCS_E2E_SETUP=1 go test -run TestRealInstallLifecycle -v ./internal/install`.
- Updates: `go test -run "Update|Download" ./cmd/pcs-agent` (fake GitHub: only newer signed
  releases offered, untrusted key and tampered manifest refused, swapped setup refused);
  `go test ./internal/release`; Setup outlives the agent's jobs: `go test ./internal/jobobj`.
- Dependency continuity: `PCS_RCLONE_OLD=<a> PCS_RCLONE_NEW=<b> go test -run
  TestBaselineContinuity ./internal/pairs` (`scripts/fetch-rclone.sh <version> <out>` fetches
  and verifies any rclone release).
- Fault injection (fixtures, real rclone): `go test -run TestFault ./internal/pairs` (killed
  bisync, cloud outage via a stopped local WebDAV server, file locked by another program,
  damaged sync history). Engine write gate: `bash fork/build.sh test` (`TestWriteGate*`),
  agent side `go test -run Gate ./internal/ondemand`.
- Scaling benchmark (fixtures): `PCS_BENCH=1 go test -run TestBenchPairScaling -timeout 120m -v
  ./internal/pairs` (`PCS_BENCH_SIZES=1000,10000,85000`).
- Soak: `powershell -ExecutionPolicy Bypass -File scripts\soak.ps1 -Hours 168` samples the
  agent tree every 5 min into `%LOCALAPPDATA%\Stratus\soak\`; `-Report <csv>` summarizes
  memory, handles, restarts, states and pair outcomes.
- Live tests share `/pCloud Sync Test` with any mirror the owner points at it. The matrix
  writes `.pcs-pair` markers in its own subfolder, so such a mirror stops with
  `root-missing` (nothing changed) during the run and recovers on its next run.

## Known harness pitfalls (from Phase 0)
- Windows PowerShell 5.1: positional `Set-Content -NoNewline <path> <value>` did not
  write the intended path; it created files named after the value in the current directory. Use `[IO.File]::WriteAllText`. Quote arguments with spaces for
  `Start-Process`, and avoid a trailing `\` inside quotes.
- Python on Windows: `write_text` translates newlines. Write bytes when hashes matter.
- bisync needs short paths for its workdir and listing names.

- Task Scheduler omits the default `RunLevel` (`LeastPrivilege`) when exporting a task.
  Assert that `HighestAvailable` is absent instead.

- Windows `tar.exe` cannot read subst/DOS-device drives; use real paths or PowerShell
  archive cmdlets in harnesses.
- A test stub that embeds a nil interface (e.g. `cfapi.LocalPlatform`) panics when new
  code calls a method it doesn't override; give stubs explicit methods.

- Verify "no loss" against every device and the cloud separately: a version that exists
  only on one device is a divergence, not a pass.
- `cmd | grep` hides the command's exit status; capture `$?` before filtering output.
- The fork's `TestOndemandWorkflow` (real Cloud Files) failed once on a busy PC
  (2026-12-16, 19 s instead of 6 s): `remote path "e2e_work/dir_old" still exists` after a
  folder rename. It passed on the next two runs with no code change. Re-run once before
  treating it as a regression; a repeat failure is real.

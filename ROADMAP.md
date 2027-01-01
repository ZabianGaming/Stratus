# Roadmap and implementation backlog

Each item lists its acceptance criteria (AC). "Gate" items must pass before the next
phase starts. The specification is `cloud-client-design.md`. Decisions are in `docs/adr/`.

## Phase 0 — Discovery (this delivery)
Done: candidate audit, local-fixture proofs (bisync multi-device, CFAPI hybrid, drive
letter, deletion safety), official client baseline, ADR-0001…0010.
**Live sandbox research: done 2026-12-11** (`docs/test-results/2026-12-11-phase0-live.md`). Still open: Process Monitor traces (need an elevated session) and a throughput baseline on an idle connection.
<details><summary>Original live items</summary>

- P0-L1 (R02): Authorize a *test* pCloud account or a sandbox folder; test restart, kill
  and offline; test revoked-token error codes; test a region mismatch. AC: the token is
  kept through every non-revocation failure, and revocation is detected.
- P0-L2 (R06/R15): Test `createfolder` concurrency atomicity from 2 clients ×1000 trials;
  check that an overwrite creates a revision; measure revision and trash retention.
  AC: a documented yes/no answer for the lease and the revision safety net.
- P0-L3 (R07/R10): Measure `/diff` latency and a read-only ListR of the real tree
  (count, duration, rate-limit errors). AC: numbers recorded; no writes.
- P0-L4 (R08): Process Monitor/ETW notification trace of Explorer on `P:` (official
  client) compared with a CFAPI fixture root. AC: churn quantified.
- P0-L5 (WinFsp): Admin install in a VM; mount proof; dirty-cache kill test (R03).
</details>

## Phase 1 — Core agent
**Done 2026-12-11** (`docs/test-results/2026-12-11-phase1.md`). Deviations:
keeper crash recovery is ≥ 1 min (Task Scheduler minimum), while the core recovers in
~1 s. The race detector runs in CI only. Interactive OAuth moves to Phase 4. The
lease manager (planned P3-2) was built early and tested live.
- P1-1 Go module, CI (lint, unit tests, Windows build, `govulncheck`, license scan).
- P1-2 Credential custody (ADR-0005): encrypted config, DPAPI helper, atomic writer,
  backups. AC: corrupt-config recovery test; no secret appears in logs or the process
  list (R14 scan).
- P1-3 Auth state machine with an independent probe. AC: fault injection (DNS, TLS,
  4000, 5000, 1000/2000, 401) never clears the token; only confirmed revocation leads
  to `authorization-required`.
- P1-4 Supervisor (ADR-0006): Task Scheduler logon task, Job Object, watchdog,
  backoff, circuit breaker, SQLite recovery log. AC: kill agent/worker/GUI →
  recovery < 15 s, no orphans, no duplicate jobs.
- P1-5 Named-pipe IPC (ADR-0009). AC: another user and a remote client are rejected.

## Phase 2 — Storage (gate: H01–H04, H06 partial)
**Done 2026-12-11** (`docs/test-results/2026-12-11-phase2.md`): fork set up and patched
(P-01…P-06), hydration error fixed, safety patches proven on fixtures and live, policies,
stable path, cache safety, adoption proof, optional mount. Open: fork Linux-code removal
(Phase 5), H02 elevated/reboot/Office checks, large-scale adoption timing.
- P2-1 Fork setup: rebase the `ondemand` commit onto an rclone v1.76.x tag; Windows-only
  build; reproducible build with checksums.
- P2-2a Fix the hydration-completion error (`Overlapped I/O event is not in a signaled state`) seen during a recursive pin on real pCloud.
- P2-2 **Safety patches** (ADR-0003 items 1–6), each with a regression test that
  reproduces the Phase 0 failure. AC: S-1, S-2 and S-3 from `poc/cfapi_delete_safety.ps1`
  all keep their data and pause.
- P2-3 Policy mapping (full/hybrid/on-demand/online-only/excluded) and the
  desired-vs-actual state reporting.
- P2-4 Stable path: `subst` at logon compared with a machine-wide DOS device; test
  elevated apps, reboot, logoff, Office, ZIP tools. AC: H02 matrix passes.
- P2-5 Cache policy tests (ADR-0007): dirty, open and pinned files are never evicted;
  low-disk behavior.
- P2-6 Adoption proof (H07) on a 50 GB fixture: existing local files become in-sync
  placeholders with no download (bytes transferred measured).
- P2-7 Optional cloud-only mount mode (WinFsp), separate drive letter. *Network Drive page
  (ADR-0019, merged 2026-12-15): P: by default, held while the pCloud app or another
  pCloud drive is present.*

## Network Drive page (ADR-0019)
**Merged 2026-12-15.** Open: the owner's
check of the page and a real mount of P: (with the pCloud app quit).

## Phase 3 — Sync (gate: five-device safety, H05)
**Done 2026-12-11** (`docs/test-results/2026-12-11-phase3.md`): folder pairs in five modes,
lossless owner-driven init, account lease on every cloud-writing run, fail-closed checks,
full-mirror seeding, live five-device matrix with no loss. Found and fixed: marker rewrite
on init (all-files-changed aborts) and fork P-07 (blind converge). Open: production
`/.pcs/` approval, full-mirror timing at 85k files, CFAPI engine lease (Phase 5).
- P3-1 Folder pairs with modes (two-way, upload-only, download-only, backup, mirror),
  overlap rejection (ADR-0004), alias remotes for MAX_PATH, `*.partial` filters.
- P3-2 Cross-device `createfolder` lease (proven atomic, ADR-0008) around every full-mirror and folder-pair bisync run, including stale-lease breaking and renewal.
- P3-2b Full-mirror seeding into a new folder (ADR-0010; `D:\pCloud Local Backup` is production and off-limits): download or approved read-only copy, dry-run report, owner approval, resync with size + SHA1.
- P3-3 Five-device matrix (2 physical PCs plus 3 VMs is acceptable): full mirror, two
  hybrid profiles, on-demand, folder-pair device. AC: no silent loss in the scripted
  matrix; every race either becomes a conflict copy or is revision-recoverable and
  shown in the UI.

## Phase 4 — UX
**Done 2026-12-11** (`docs/test-results/2026-12-11-phase4.md`, ADR-0012): tray, dashboard
(overview, storage, pairs, conflicts, activity, setup wizard, support), sign-in/out,
diagnostics, conflict resolution, settings check/save. Open: policy editor UI, a11y audit,
real-account sign-in run by the owner.
Tray (connected/offline/degraded/recovering/attention), dashboard, pairs, conflicts,
previous-version recovery, migration wizard, redacted diagnostics. AC: closing the GUI
leaves jobs running; statuses are accurate under fault injection.

## Phase 5 — Hardening
Fault-injection suite, benchmarks against native NTFS and the official client
(H07/H08), 7-day soak, security review.

**In progress 2026-12-12** (`docs/test-results/2026-12-12-phase5.md`). Done: security review
(3 fixes), pair fault-injection suite (4 failure modes fixed), CFAPI engine takes the lease
(fork P-08 + gate controller, live S7), Linux code removed (P-09), local scaling benchmark,
soak harness. Open, need the owner: the 7-day soak on a real PC (`scripts/soak.ps1`),
read-only timing of the real library listing, benchmarks against the official client
(H07/H08, need real data and an elevated session for Process Monitor), sleep/resume and
disk-full checks on a VM.

## Phase 6 — Packaging and updates
**Done 2026-12-12** (ADR-0013, `docs/test-results/2026-12-12-phase6.md`). Done: name
Stratus; log rotation; per-user installer (`Stratus-Setup-<v>.exe`) with verified payload,
versioned layout, update with automatic switch-back, rollback and uninstall; Ed25519-signed
release manifests; one-click updates from GitHub Releases with drain; startup integrity
check; release workflow; pinned and verified dependencies; weekly dependency canary with
upgrade/rollback history continuity; Dependabot; offline backup signing key; failed-handover
watchdog. Release path: `v0.1.0-rc1` (pre-release, installed once by the owner) → `v0.1.0`,
which rc1 must pick up through the real GitHub update path. Open: the small-folder pilot.
Added 2026-12-15: the launcher refuses a second copy of Stratus from another folder on the
same data (ADR-0013 amendment).

## Syncs list, Pause/Resume, Stop (ADR-0014)
**Merged 2026-12-13.** One Syncs page; Add sync adds; one full mirror
plus any number of non-overlapping Cloud Files folders and folder pairs; Pause/Resume per
sync (pairs skip runs, Cloud Files folders hold uploads at the write gate); Stop without
deleting (pair history set aside; Cloud Files folder unregistered after the engine confirms
nothing waits for pCloud); stale drive-letter cleanup; fork P-10 (approval vs closed gate).
Open: the owner's hands-on check (pause, resume and stop each kind on the sandbox folder).
Follow-up from that check (ADR-0015): Quit Stratus stops syncing; pCloud folder dialog with a
tree and Create New Folder; first syncs start by themselves after a preview with nothing to
decide. Dashboard cleanup and disk-space guard (issue #2, ADR-0016).
Trash view with permanent delete of trash items (ADR-0017); restore waits for an owner
decision. Later: clean up the trash sign-in into one clear flow.
Future settings (ADR-0016): free-space limit and upload/download speed limits (issue #9).

## Cache settings and Cloud Files cleanup (ADR-0022)
**Released in v0.3.0 (2026-12-23); built 2026-12-16.** Settings → Cache: the Network Drive's cache size,
location and Clear cache; one limit for downloaded Cloud Files files, freed automatically
(oldest last access first) on downloads, start, low space and daily. Fork P-11 (download
counter). Open: the owner's look at the page, a real P: with a small limit, and a real
Cloud Files folder over its limit (watch that the 15-minute engine pass does not refresh
last-access times).
Later: optionally hold changes from pCloud in a paused Cloud Files folder too (fork change),
and a timed pause ("for 1 hour").

## Network Drive speed (ADR-0023)
**Released in v0.3.0 (2026-12-23), parts 1 and 2.** **Part 1 built 2026-12-17:** fixed volume serial, 1 MB read-ahead,
cache size checked every 15 s, free-space floor, 5 GB default. Open: the owner's check on
the real library (a folder opened before a restart opens fast after it?).
**Part 2** (`docs/superpowers/plans/2026-12-17-drive-index.md`):
built: fork `pcsmount` (P-12) with stable file IDs, and drives run on `pcs-rclone.exe`
(fallback: official rclone). Measured 2026-12-18: IDs hold across a restart; the slow part
was a checksum call per file, now gone (fork P-13, `--vfs-fast-fingerprint`), plus a
background prefetch of photo and video starts and ends: revisited folder details 28 s → 4 s,
first visits 123 s → about 46 s (bounded by pCloud's download rate). Built 2026-12-18:
the `pcsindex` saved index (fork P-14): listings from a local file kept current from
pCloud's diff feed; sandbox live check passed (sandbox folder recreated). Open: the
owner's check on the real library (build time, size, moves). Built
2026-12-18 (plan Tasks 7–9): Explorer's reads measured; header store (fork P-15) and its
background fill (P-16), with a Photo details setting; 2026-12-20: the fill goes to the browsed part of the library first (P-17); 2026-12-21: whole entries only up to 256 KB, older ones trimmed at start (P-18; the real library filled 10 GB at 31,331 of 37,196 photos; after it, all 37,196 in 4.5 GB); PNG, GIF and BMP kept whole (P-19); owner: all photos cached and browsing feels native. Later (owner: not needed now): measure Explorer's reads of Office files and PDFs in thumbnail and pane views, then decide. Open: the owner's run on the real
library (fill progress over a few days, then never-opened folders), the header store's
default size (4 GB; the whole library needs about 4.7 GB since P-18). Whole-branch review done
(fixes in, see `fork/PATCHES.md`); deferred minors: notifications while the index build
keeps failing, bbolt corruption after open, header entry removal while open on Windows,
the fill's 10-minute full rescan, size-0 and 200-reply edge cases, header store in the
free-space checks and its old folder after a cache move.

## Account-wide search (ADR-0025, issue #11)
**Released in v0.4.0 (2027-01-01); merged 2026-12-27.** Header search bar and results page, answered by the
drive's saved index (fork P-20). Sandbox live check passed. The owner confirmed it on the
real library. The owner's check found that a new install could not
turn the drive on before adding a sync; fixed on the same branch (ADR-0019). Next on the same route: folder sizes (#12).

## Folder sizes (ADR-0026, issue #12)
**Built 2026-12-27, checked by the owner on the real library and merged 2026-12-30; released in v0.4.0 (2027-01-01).**
A Folder sizes tab: a tree, largest first,
from the drive's saved index over the search route. No treemap (owner's decision).

## Duplicate files (ADR-0027, issue #13)
**Built 2026-12-31, checked by the owner on the real library (US account); released in v0.4.0 (2027-01-01).** Sandbox live check passed.
The index now lists through pCloud's `listfolder` (fork P-22) to keep content hashes.
Later, separately: clean-up through pCloud's trash.

## Faster drive start (ADR-0023 amendment, fork P-23)
**Built 2027-01-01, checked by the owner on the real library; released in v0.4.0 (2027-01-01).** The drive
appears before its stored photo details are read. Owner's first start after 14 hours: drive there 0.9 s
after its process started, with the stored details still being read when Stratus was quit 28 s later
(the time of a full background read is not measured there yet). Also: a worker is restarted after three health checks
missed in a row, not one (ADR-0006 amendment); on 2027-01-01 single misses restarted the drive three
times while the whole PC was stalled.

## Data folder name (ADR-0024)
**Released in v0.3.1 (2026-12-25).** `%LOCALAPPDATA%\PcloudSync` is now `Stratus`; moved at start,
with a hidden link while an older version can still be rolled back to.

## Several full mirrors (ADR-0018)
**Merged 2026-12-15.** Open: the owner's wizard check and a
sandbox run.
Allow more than one full mirror per PC (for example `/Drew` and `/Wife`), keeping the
no-overlap rule: a mirror of a folder and of a folder inside it is still refused, in either
order. Unique names per mirror, one sync kind on the Syncs page, disk-space fit counts every
mirror on the drive. Tests: unit, wizard, sandbox (two siblings converge, a parent refused).

## Account page (ADR-0021)
**Released in v0.2.0 (2026-12-16).** The pCloud account card moves from Settings to an Account page (sidebar, above
Settings): email, plan, region, storage, sign in/out, trash. Settings keeps room for
future toggles.

## v0.2.0 — Change-feed checks (before the 365 GB library)
**Released in v0.2.0 (2026-12-16, ADR-0020).** One pCloud `diff` listener per
remote wakes only the syncs an event concerns (at most once a minute each); a full check
every 6 hours while the feed is healthy, the old interval otherwise. First live run passed
(2026-12-16, owner: an idle hour with no runs; a file deleted in pCloud reached the PC
within seconds; `docs/test-results/2026-12-16-change-feed-live.md`). Open: the read-only
real-library timing (owner approval).
Today every check runs a full bisync, which downloads the complete remote listing: at
85k files, an estimated tens of MB per check, 288 checks a day, per PC (hundreds of GB a
month across 5 PCs, unmeasured). Plan: each PC long-polls pCloud `diff` (already used by the
Cloud Files engine) and runs bisync only when the feed reports a change inside the pair's
remote folder, or when the local watcher fires; a full reconcile still runs every 6–24 h,
and any feed error, expired position or gap falls back to a full run (events are hints
only). Every run is still a full bisync with all safety checks, so a missed event can only
delay a sync. Also gives near-instant pCloud→PC changes. Needs an ADR, fault tests (missed,
duplicate and stale events, sleep, feed outage) and the read-only real-library timing test
(owner approval) to replace the estimate with measured listing size and compression.

## Phase 6–7 — Pilot and release
Installer (per-user, pinned binaries, checksums), a small-folder pilot, then staged
migration (ADR-0010). The owner approves each stage.

## Estimated custom code
Agent about 4–6k lines of Go, fork patches about 1–2k, GUI depends on the Phase 4
choice. Rough calendar for one developer: Phase 1 at 2–3 weeks, Phase 2 at 4–6
weeks, Phase 3 at 3–4 weeks.

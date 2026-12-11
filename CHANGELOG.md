# Changelog

## Unreleased — Phase 1 agent core (2026-12-11)
- Added the Go agent `pcs-agent` (keeper + core): credential custody (rclone-compatible
  encrypted config, DPAPI key, backups, corruption recovery, `credhelper`), auth state
  machine that never clears tokens, supervisor with Job Objects, backoff and circuit
  breaker, bbolt recovery journal, user-only named-pipe IPC, Task Scheduler logon task,
  and the cross-device `createfolder` lease manager.
- Added `scripts/check.sh` (fmt, vet, tests, build, govulncheck, license scan), CI
  workflow, ADR-0011 (bbolt, no cgo), and Phase 1 test results including live sandbox
  runs.

## Unreleased — Phase 0 live (2026-12-11)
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

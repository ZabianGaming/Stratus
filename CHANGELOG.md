# Changelog

## Unreleased — Phase 0 (2026-12-11)
- Added the research audit, the ranked feature matrix and REUSE/EXTEND/FORK/BUILD dispositions.
- Added disposable local-fixture proofs: bisync across five devices, a stale-listing race,
  CFAPI hybrid (pin, hydrate, evict, offline, conflict), drive-letter alias, and deletion safety.
- Added ADR-0001…0010, ARCHITECTURE.md, ROADMAP.md, TEST_PLAN.md, AGENTS.md and the
  dependency inventory.
- Key findings: bisync silently loses edits under a cross-device stale-listing race. The
  `ondemand` fork has no fail-closed handling for a missing root and no deletion guard.
  CFAPI cannot register a drive root.

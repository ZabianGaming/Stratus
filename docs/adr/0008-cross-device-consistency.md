# ADR-0008: Cross-device consistency (4–5 PCs)

Status: Proposed — R06 sandbox validation required before pilot.

## Context
pCloud offers no hash/revision-conditional writes. Proof: rclone bisync silently lost an edit in
10/10 deterministic stale-listing races; `--backup-dir2` did not capture it. Bisync locks are
device-local.

## Decision
- Consistency model: **eventual**, conflict-preserving, no distributed locking promised.
- Narrow windows: CFAPI engine re-checks the remote fingerprint immediately before each upload
  (present in fork: `prevRev`); folder-pair runs are short, frequent and event-triggered.
- **Safety net:** rely on pCloud file revisions to retain overwritten versions — only after R06
  proves overwrite-by-upload creates a revision and measures retention. Add a "recover previous
  version" action using `listrevisions`/`revisionrestore` (Phase 4).
- **Remote lease for folder pairs written by multiple devices:** a lease folder
  `/.pcs-locks/<pair-id>` created via `createfolder` (2004 = held) with owner/expiry metadata;
  adopted only if R06 shows creation is atomic under concurrency. Otherwise restrict such pairs
  to single-writer and disclose.
- Conflict names include device name + timestamp; never newest-wins automatically.
- Documented supported workflow: concurrent editing of the same file on two PCs produces
  conflict copies (best case) or a revision-recoverable overwrite (race window); it is not a
  collaborative-editing system.

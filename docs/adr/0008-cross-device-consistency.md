# ADR-0008: Cross-device consistency (4–5 PCs)

Status: **Accepted (evidence-backed, 2026-12-11)**.

## Context
- pCloud has no hash- or revision-conditional writes.
- bisync silently lost an edit when another device synced between its listing and its
  transfer: 10/10 runs on local fixtures and **2/2 runs on real pCloud**.
  `--backup-dir2` did not help.
- **pCloud file revisions are not accessible to OAuth apps** (`listrevisions` →
  `1000 Log in required`). They can't be an automated safety net.
- `createfolder` is atomic: 25/25 trials with 4 concurrent callers had exactly one
  winner. **Wrapping bisync runs in a `createfolder` lease eliminated the loss (0/3 on
  real pCloud).**

## Decision
- **Account lease for writers that sync the same tree.** Before any bisync run on a
  full-mirror device or a folder pair, the agent acquires the lease
  `/.pcs/leases/<tree-id>` with `createfolder`. On `2004` (held) it waits with jitter.
  It deletes the folder after the run.
  - Stale leases: the holder writes a small `owner.json` (device, pid, start time,
    expiry) inside the lease folder. Another device may break the lease only after
    expiry plus a margin, by deleting the folder and re-acquiring. Expiry is
    `max(10 min, 3 × last run duration)`, and the holder renews long runs by
    rewriting `owner.json`.
  - Each bisync run is short (about 85k entries). Serializing 4–5 devices therefore
    adds seconds of latency, not minutes. Measure in Phase 3.
- The **CFAPI engine** narrows its window by re-checking the remote fingerprint before
  each upload (present in the fork). It also takes the same lease around its upload
  batches for any tree it shares with bisync devices. This is fork backlog work and
  must be proven in the H05 five-device test.
- Writers that don't take the lease (the pCloud web UI, mobile apps, the official
  client during migration) can still race. The window is small but nonzero.
  Mitigations:
  - an independent versioned backup (sync is not backup), and
  - pCloud's own history, restorable manually from the web UI (retention depends on
    the plan).
  - Tell users not to edit the same file from two places at once.
- Conflicts are preserved with device name and timestamp. Never newest-wins.

## Implementation (Phase 1, `internal/lease`)
- Layout: `<root>/.pcs/leases/<tree>`, where `<tree>` is sanitized to `[a-z0-9-]`.
- **Holder marker is a child folder** `h_<device>_<nonce>_<expiresUnix>`, not
  `owner.json`. It is read in the same listing and renewed atomically with
  `renamefolder`, so no file upload or download is needed.
- Expiry uses **pCloud's clock** (HTTP `Date`), so clock skew between PCs can't break a
  live lease. A lease without a marker expires `TTL` after its folder's creation time.
- Breaking deletes the stale lease **by folder id**, so a slow breaker can never delete
  a newer lease. A holder that loses its marker, or can't renew for one TTL, gets
  `Lost()` and must stop.
- A lost `createfolder` response is never treated as success; the orphan expires.
- Live: 4 devices × 2 rounds, max 1 holder; a crashed holder's lease was broken after
  27 s with TTL 20 s + margin 5 s.

## Consequences
The lease lives in a hidden `/.pcs/` folder at the account root, outside every user
folder and excluded from all syncs. Creating it in the production account needs owner
approval at pilot time. In Phase 0 it existed only inside the sandbox.

## Phase 3 (2026-12-11)
- **One account-wide lease** (`/.pcs/leases/account`) for every cloud-writing pair or
  full-mirror run, not one per tree: a full mirror on one device and a pair inside it on
  another could otherwise interleave. Runs are short, so serialization costs seconds.
- Live five-device matrix (4 bisync devices with the lease + 1 CFAPI engine device, sandbox):
  concurrent edits, delete vs edit, rename vs edit, offline reconnect, the four-way
  stale-listing race and a CFAPI-vs-bisync edit all ended with every version in the cloud
  (`docs/test-results/2026-12-11-phase3.md`).
- The CFAPI engine still does not take the lease. Its safety against concurrent bisync
  writers comes from revision-checked uploads/deletes and conflict copies, plus fork P-07
  (content check before converging). Taking the lease around engine upload batches remains
  backlog for Phase 5 hardening; the matrix found no loss without it.
## Setup approval (2026-12-12, owner decision)
- The Setup wizard no longer has a separate "Cross-PC lock" checkbox. Choosing the full
  mirror (or later any mode that writes through the lease) turns the lease on, and the
  Review step states that a hidden `/.pcs` folder will be created at the account root.
  Pressing **Save and apply** after that notice is the owner's approval.
- Hybrid and on-demand setups leave `lease_root_id` unchanged, since the CFAPI engine does
  not take the lease yet. When it does (Phase 5), those modes get the same automatic
  behaviour and Review notice.
- An existing `lease_root_id` is never removed by the wizard.

## Phase 5: Cloud Files engine takes the lease (2026-12-12)
- Fork P-08 adds a write gate to the CFAPI engine. When `lease_root_id` is configured, the
  agent starts every engine with `--write-gate` and runs a gate controller per root
  (`internal/ondemand/gate.go`): when the engine reports `writes_waiting`, it acquires the
  account lease, opens the gate, waits until no writes are waiting or in flight (at most
  10 minutes per turn so other PCs get theirs), closes the gate, waits for in-flight
  transfers, then releases the lease. Lease loss closes the gate at once.
- Downloads, placeholders and hydration are never gated, so opening files is not slowed by
  another PC's sync. Only uploads, remote deletes and moves wait.
- Residual window: a transfer already running when the lease is lost finishes. This matches
  bisync runs (cancelled on lease loss) and is covered by revision-checked writes and
  conflict copies.
- Without `lease_root_id` the engine writes freely as before and the agent records
  `root-gate-off`. The Setup wizard now turns the lease on for every mode (same Review
  notice), completing the "Setup approval" note above. Live evidence: matrix S6 and S7 with
  the gate on, 0 versions lost (`docs/test-results/2026-12-12-phase5.md`).

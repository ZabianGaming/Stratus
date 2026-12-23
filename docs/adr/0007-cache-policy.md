# ADR-0007: Cache and eviction policy

> **Amended by ADR-0022 (2026-12-16):** Cloud Files downloads are now freed automatically by
> the agent (oldest last access first, above 95% of a user-set limit, through
> `ondemand/free`); the rules below about what is never evicted are unchanged.

Status: **Accepted, corrected in Phase 2 (2026-12-11)**.

## Decision
- Pinned content and full-mirror roots are never evicted automatically.
- On-demand content: LRU dehydration of **clean, unpinned, closed, verified** files only, via
  the engine's `--cache-max-size` and `--cache-min-free-space`; dirty, open, conflict or
  unverified files are never dehydrated (regression tests in Phase 2).
- Space forecast before pinning/adoption: required bytes + staging (transfer buffer) + 5%
  conflict reserve; refuse pin with clear message if insufficient.
- Report pinned bytes, cached (evictable) bytes and pending-upload bytes separately.
- Engine state, temp buffers, logs and SQLite live under `%LOCALAPPDATA%\PcloudSync`, never
  inside a synced tree.
- Changing policy or freeing space never deletes remote data (proven for unpin/free).

## Phase 2 correction
- The engine has **no automatic LRU eviction on Windows**: `--cache-max-size` only bounds
  transfer buffers there (eviction exists only in the Linux FUSE platform). Space is freed
  by explicit unpin (`online-only` policy), `free`, or Windows Storage Sense (which honours
  pins). An agent-driven LRU over `rc ondemand/free` is a Phase 5 candidate.
- Proven on real CFAPI: `free` refuses dirty, open and (after fork P-06) pinned files.
- Space forecast implemented for `keep` policies: need + 5% + 256 MiB must be free.
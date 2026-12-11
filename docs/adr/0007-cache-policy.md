# ADR-0007: Cache and eviction policy

Status: Proposed.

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

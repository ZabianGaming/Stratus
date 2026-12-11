# ADR-0006: Process topology, supervision and recovery

Status: Proposed.

## Decision
- **Per-user agent** (`pcs-agent.exe`), started by a Task Scheduler logon task with
  "restart on failure" (no elevation, no Windows service in V1). CFAPI is per-user and
  interactive-session only, so a Session 0 service cannot host the main namespace.
- Agent spawns workers in a **Job Object** (`KILL_ON_JOB_CLOSE`) so no orphans survive an
  agent crash; Task Scheduler restarts the agent, which reconciles before new work:
  - one `pcs-rclone ondemand` per sync root (long-running);
  - `rclone bisync`/`copy` per folder pair (short-lived runs);
  - optional `rclone mount` (cloud-only mode).
- Watchdog checks real progress, not PIDs: engine status RPC/rc probe with timeout, a canary
  read of a pinned sentinel file, job freshness, queue movement. Restart only the affected
  worker; exponential backoff with jitter; circuit breaker after K failures/hour → `degraded`
  + notify. Persist recovery history in SQLite.
- GUI/tray is a separate process; closing it never stops workers.
- Hydrated/pinned files remain usable while any or all processes are down (proven).

## Logged-out sync
**Accepted by owner 2026-12-11:** not supported in V1 (sync runs while the user is logged in). Folder pairs could run under a service account in
a later version if the owner needs it (needs machine-scoped credential decision).

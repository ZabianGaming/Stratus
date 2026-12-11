# ADR-0006: Process topology, supervision and recovery

Status: **Accepted; implemented in Phase 1 (2026-12-11)**.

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

## Implementation (Phase 1): keeper + core
Task Scheduler's minimum restart interval is **1 minute**, too slow for the < 15 s
recovery target. So the logon task starts `pcs-agent run` (the **keeper**):
- The keeper joins its own kill-on-close Job Object and supervises one worker:
  `pcs-agent core`. It has no other logic, so it has little reason to crash. If it
  does crash, its job kills the core and all workers, and Task Scheduler restarts it
  within about 1 minute.
- The **core** joins a nested kill-on-close job (Windows 8+), so a dead core never
  leaves orphaned workers. The keeper restarts it after ~1 s with backoff, jitter and a
  circuit breaker (5 failures/hour → degraded, 15-minute cooldown). Measured: 1.01 s.
- One instance each, per user, via `Local\` named mutexes. The state store is bbolt
  (ADR-0011) rather than SQLite.
- Rollback: `pcs-agent task uninstall`, then kill `pcs-agent.exe`. Nothing else is
  registered.
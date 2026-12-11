# ADR-0005: Credential persistence and authentication states

Status: Proposed — live validation pending (R02, needs sandbox authorization).

## Decision
- Authorize once per device with rclone's pCloud OAuth flow (correct region hostname saved).
  No official-client token import.
- Store the token only in an rclone config file at `%LOCALAPPDATA%\PcloudSync\rclone.conf`
  (user-only ACL), **encrypted with rclone config encryption**. The config password is a random
  32-byte secret stored DPAPI-protected (CurrentUser scope); rclone obtains it via
  `--password-command` pointing at the agent's helper (never on command lines, env dumps or logs).
- The agent is the **only writer**: atomic replace (write temp → flush → `ReplaceFile`), keeps
  the last two encrypted backups, verifies decryptability after each write.
- **Never clear tokens automatically.** States: unconfigured, authorizing, connected, offline,
  degraded, recovering, authorization-required, logged-out. A 1000/2000-class error or 401
  triggers an independent probe (`about`) with backoff; only N consecutive confirmed auth
  failures across ≥ 10 minutes with healthy network move to `authorization-required`, which
  pauses jobs and notifies — token retained until the user re-authorizes or logs out.
- Explicit logout: drain/flag pending uploads, stop workers, then delete credentials.
- **Live findings (2026-12-11):** a wrong-region host returns the same `2094 Invalid
  'access_token'` as a revoked token, so on 2094 the agent probes the *other* region once before
  declaring `authorization-required`. rclone never rewrote or cleared the config on network or
  auth errors. Repeated invalid-token requests plus a write burst triggered a ~3-minute pCloud
  IP-level connection block on `api.pcloud.com`: auth confirmation probes are rate-limited
  (≥ 5 min apart, exponential to 1 h) and all agent API traffic shares one global budget.

## Alternatives
Windows Credential Manager for the token itself: rclone cannot read it natively; would require
patching rclone config loading — unnecessary given DPAPI-wrapped config password.

## Open
Verify rclone never rewrites the config on pCloud (no refresh token) — if it does, the agent must
own that write path (`--config` + lock).

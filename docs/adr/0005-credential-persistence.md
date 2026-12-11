# ADR-0005: Credential persistence and authentication states

Status: **Accepted; implemented in Phase 1 (2026-12-11)**. Evidence: `docs/test-results/2026-12-11-phase1.md`.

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

## Implementation (Phase 1)
- `internal/rcloneconf` implements rclone's `RCLONE_ENCRYPT_V0` format directly (SHA256 key
  derivation + NaCl secretbox, from rclone v1.76.1 `fs/config/crypt.go`). Interop with the
  real rclone binary is tested in both directions. This avoids driving rclone's
  interactive `config encryption` commands and keeps the agent the only writer.
- `internal/creds`: `%LOCALAPPDATA%\PcloudSync\agent\creds\` with a `D:P(user)(SYSTEM)`
  DACL; `config.key` = DPAPI(CurrentUser, purpose entropy) of 32 random bytes
  (base64url); `rclone.conf` + `.bak1`/`.bak2`; atomic `MoveFileEx(WRITE_THROUGH)`;
  verify after write; corrupt main copy preserved as `.corrupt` and restored from the
  newest readable backup; fail closed if no copy decrypts.
- `pcs-agent credhelper` is rclone's `--password-command`. It refuses
  `RCLONE_PASSWORD_CHANGE=1`. The child environment drops `RCLONE_CONFIG_PASS` and
  `RCLONE_PASSWORD_COMMAND`.
- Probe: `rclone lsjson <remote>: --max-depth 1` with retries off; the state machine
  (`internal/auth`) owns pacing. On a confirmed region mismatch the agent rewrites only
  the `hostname` line of the remote.
- Any process running as the same user can run `credhelper`, which is the same trust
  boundary as DPAPI CurrentUser itself. Malware running as the user is out of scope.
- Not yet: interactive first-run OAuth (Phase 4 UI). Phase 1 imports a config.
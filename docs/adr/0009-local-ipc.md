# ADR-0009: Local IPC

Status: **Accepted; implemented in Phase 1 (2026-12-11)**.

## Decision
- GUI ↔ agent: **named pipe** `\\.\pipe\pcs-agent-<user SID>` with a DACL granting only the
  current user SID and SYSTEM; reject remote clients (`PIPE_REJECT_REMOTE_CLIENTS`); verify
  client process identity (same user, signed path) via `GetNamedPipeClientProcessId`. JSON
  request/response + event stream. Library: `github.com/Microsoft/go-winio` (MIT).
- Agent ↔ rclone workers: prefer process-local control (CLI + exit codes + logs). If `--rc` is
  needed for stats, bind `127.0.0.1:0`-style random port with per-launch random
  `--rc-user/--rc-pass` passed via environment or file (not command line), never
  `--rc-no-auth`, never LAN. Evaluate rclone unix-socket rc listener on Windows in Phase 1.
- Fork's `ctl.sock` subcommands are Unix-only; on Windows use CFAPI pin attributes + rc.
- No secrets cross IPC; logs redact tokens/passwords (test R14).

## Implementation (Phase 1)
- `internal/ipc`: pipe DACL `D:P(A;;GA;;;<user>)(A;;GA;;;SY)`. go-winio v0.6.2 always sets
  `PIPE_REJECT_REMOTE_CLIENTS`. The server also checks the client process token's user
  SID via `GetNamedPipeClientProcessId`. One JSON request and one response per
  connection, 64 KiB limit, 30 s deadline.
- Methods: `status` (pid, version, auth state) and `journal` (recent recovery events).
  Client verification is by user SID; code-signing checks wait for Phase 6
  installer signing.
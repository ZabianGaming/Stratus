# ADR-0009: Local IPC

Status: Proposed.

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

# ADR-0001: Base project and toolchain

Status: Proposed (Phase 0). Date: 2026-12-11.

## Context
No existing open-source client covers pCloud + CFAPI hybrid storage + folder pairs + supervision
(see `docs/research/01-candidate-audit.md`). The only stateful CFAPI engine for rclone is a Go
fork. The design document suggested Rust/Tauri as a candidate only.

## Decision
- **REUSE** upstream rclone v1.76.x binaries (pinned, checksum-verified) for pCloud transport,
  OAuth, `bisync` folder pairs and optional `mount`.
- **FORK** the `rclone ondemand` CFAPI engine (ADR-0003) — built as our own rclone binary
  (`pcs-rclone.exe`), rebased onto upstream release tags.
- **BUILD** one thin agent in **Go** (supervisor, policy, safety guards, credential custody,
  IPC). Rationale: same toolchain and libraries as the fork (rclone `fs/config`, `obscure`,
  `lib/oauthutil`), `golang.org/x/sys/windows` for DPAPI/Job Objects/named pipes, static
  binaries, no runtime. One language for all maintained code.
- GUI/tray technology is **deferred to Phase 4** with hard constraints: tray process idle RAM
  < 30 MB, no WebView alive when the window is closed, talks only to the agent over IPC.
  Candidates: Go native tray + Wails window (MIT), Tauri (Rust), or Orbit fork (Apache-2.0).

## Alternatives rejected
- Adopt Orbit as base: young (created 2026-10-22), Linux-tested, mount-centric, no CFAPI/bisync;
  would add Rust + Node toolchains on top of the Go fork.
- Rust agent + cloud-filter-rs CFAPI engine (BUILD): duplicates ~10k lines of working engine
  logic; months of extra work; larger maintenance.
- Nextcloud/ownCloud CFAPI code: GPL-2.0 and coupled to Qt + their sync protocol.

## Consequences / rollback
We own a Go fork. Upstream rclone changes arrive via rebase on release tags. If the fork proves
unfixable, fall back to plain NTFS + bisync for full-mirror devices (ADR-0002 alternative) and
re-open the CFAPI BUILD option.

# Architecture

Status: **accepted direction** after Phase 0 (owner input and live sandbox tests,
2026-12-11). Evidence: `docs/research/00-phase0-summary.md`. Decisions: `docs/adr/`.

```mermaid
flowchart TD
  T[Task Scheduler logon task] --> K[pcs-agent run<br/>keeper, kill-on-close job]
  K -->|restart ~1 s| A
  UI[Tray / GUI process<br/>closable] -->|named pipe, user-only DACL| A[pcs-agent core<br/>Go, per-user]
  A --> DB[(bbolt state store<br/>recovery log; later pairs, policies, jobs)]
  A --> C[Credential custody<br/>rclone.conf + DPAPI]
  A --> LZ[Lease manager<br/>atomic createfolder /.pcs/leases]
  A -->|Job Object| B[rclone bisync<br/>full mirror + folder pairs]
  A -->|Job Object| O[pcs-rclone ondemand<br/>CFAPI hybrid / on-demand]
  A -.->|optional| M[rclone mount + WinFsp]
  B --> F[(Plain NTFS mirror folder<br/>alias L:)]
  O --> H[(CFAPI sync root folder<br/>alias L:)]
  B & O & M & LZ --> P[pCloud API]
```

| Layer | Component | Disposition |
|---|---|---|
| Transport, OAuth, hashes, events | rclone v1.76.x | REUSE |
| Full mirror and folder pairs | `rclone bisync`/`copy`/`sync` via `internal/pairs`, account lease, lossless init | REUSE + thin BUILD |
| Hybrid / on-demand | `pcs-rclone ondemand` (fork/ondemand on rclone v1.76.1) | FORK, patches P-01…P-06 |
| Cloud-only drive | `rclone mount` + WinFsp (`internal/mount`) | REUSE (optional) |
| Stable path, root checks, policies | `internal/drive`, `internal/cfroot`, `internal/policy` | BUILD |
| Supervisor, policy, lease, guards, IPC, credentials | `pcs-agent` (Go): `cmd/pcs-agent`, `internal/*` | BUILD (Phase 1 core done) |
| State store | bbolt (ADR-0011) | REUSE |
| GUI / tray | `pcs-tray` (systray + WebView2 dashboard, ADR-0012) | REUSE + BUILD |

Invariants (enforced by tests):
1. Each device runs one main mode. Only one engine owns a remote subtree on a device.
2. Every writer that shares a tree serializes through the atomic lease. Without the lease,
   bisync loses edits (proven).
3. A missing or empty root, or a failed listing, is never treated as a deletion. Deletions
   over the threshold pause for review.
4. Tokens are never cleared automatically. A 2094 error is cross-checked against the other
   region with slow backoff.
5. Full-mirror files are plain NTFS files and stay usable with every process stopped.
   Hydrated CFAPI files also stay usable with the provider stopped.
6. Conflicts are preserved. `*.partial` files are excluded everywhere. State, cache and
   logs live outside synced trees.

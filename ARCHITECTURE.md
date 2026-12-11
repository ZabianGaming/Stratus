# Architecture

This is the recommended architecture after Phase 0. Status: **proposed** and awaiting
owner review. Details and evidence are in `docs/adr/` and `docs/research/`.

```mermaid
flowchart TD
  UI[Tray / GUI process<br/>closable] -->|named pipe, user-only DACL| A[pcs-agent.exe<br/>Go, per-user, Task Scheduler logon task]
  A --> DB[(SQLite WAL<br/>jobs, pairs, policies, recovery log)]
  A --> C[Credential custody<br/>encrypted rclone.conf + DPAPI password]
  A -->|Job Object| O[pcs-rclone ondemand<br/>forked CFAPI engine, one per device root]
  A -->|Job Object| B[rclone bisync / copy<br/>folder pairs, short runs]
  A -.->|optional| M[rclone mount + WinFsp<br/>cloud-only mode]
  O --> R[(D:\pCloud CFAPI sync root<br/>alias P:)]
  O --> P[pCloud API]
  B --> P
  M --> P
  L[Arbitrary local folders] --- B
```

| Layer | Component | Disposition |
|---|---|---|
| Transport, OAuth, hashes, events | rclone v1.76.x pCloud backend | REUSE |
| Main namespace (full mirror / hybrid / on-demand) | `rclone ondemand` CFAPI engine | FORK + safety patches |
| Folder pairs | `rclone bisync` / `copy` | REUSE |
| Cloud-only drive | `rclone mount` + WinFsp | REUSE (optional) |
| Supervisor, policy, guards, IPC, credentials | `pcs-agent` (Go) | BUILD (thin) |
| GUI / tray | decided in Phase 4 | TBD |

Invariants (enforced by tests):
1. Only one engine owns a given remote subtree on a given device.
2. A missing or empty root, or a failed listing, is never treated as a deletion.
   Deletions over the threshold pause for review.
3. Tokens are never cleared automatically.
4. Hydrated and pinned files stay usable with every process stopped.
5. Conflicting edits are preserved, never resolved silently by newest-wins.
6. State, cache, temp files and logs live outside the synced trees.

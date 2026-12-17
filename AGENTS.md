# AGENTS.md: pCloud Sync client

Instructions for every coding agent working in this repository. They take precedence over
global instructions wherever the two differ.

## Project map
- Specification: `cloud-client-design.md`. Sections 18–19 supersede earlier storage
  sections. Original brief: `cloud-client-codex-prompt.md`.
- Architecture: `ARCHITECTURE.md`. Decisions: `docs/adr/`. Evidence: `docs/research/`,
  `docs/test-results/`.
- Plan: `ROADMAP.md`. Tests: `TEST_PLAN.md`. Dependencies: `docs/research/dependency-inventory.md`.
- Disposable proofs: `poc/`. Their fixtures go in `.poc-fixtures/` (git-ignored).
- Current phase: **Phase 6 done (installer, updates); v0.2.0 released (2026-12-16).**
  Open Phase 5 items need the owner (7-day soak, real-library timing, official-client
  benchmarks). Trusted signing keys: `internal/release/keys.go` (primary + offline backup).
- UI: `cmd/pcs-tray` (tray + `window` dashboard, `ui/index.html`). The page may only use the
  allow-listed agent methods in `cmd/pcs-tray/agent.go`; add a method there deliberately.
- Folder pairs and the full mirror never run `--force` on their own: only the owner's
  `pair <name> approve` does. `--resync` runs only through the owner's `pair <name> init`, or
  as the automatic first sync of a never-synced pair after a preview with nothing to decide
  (ADR-0015); never after an error or for damaged history. Every cloud-writing run holds the
  account lease.
- Fork: add packages only, never edit a tracked rclone file. Fork code lives in
  `fork/ondemand/`, `fork/pcsmount/` and `fork/pcsindex/` (ADR-0023). Every change gets a regression test and a row in
  `fork/PATCHES.md`. Build and test with `bash fork/build.sh test` (also run by
  `scripts/check.sh`). Never edit the pinned checkout in `.tools/` by hand.
- Code: `cmd/pcs-agent` (entry point), `internal/*` (one package per concern). Toolchain:
  `. scripts/goenv.sh`. Full check: `bash scripts/check.sh`. Runnable app:
  `bash scripts/build-app.sh` (`Stratus.exe` at the root, binaries in `app/`). Release:
  `bash scripts/build-release.sh <version>` (installer, ADR-0013); publishing is the
  `release` workflow on a `v*` tag. Dependencies are pinned in `packaging/dependencies.json`. Live tests are opt-in:
  `PCS_LIVE=1` (sandbox only), `PCS_LIVE_TASK=1` (throwaway scheduled task).
- **Live pCloud tests may only touch `/pCloud Sync Test`** (remote `pcs-sandbox:` is scoped
  by `root_folder_id`). Never touch `D:\pCloud Local Backup` (the owner's production synced copy) or any other folder without
  explicit approval. Never send invalid-token or burst traffic: it triggers pCloud IP blocks.

## Reuse first
- Before building anything, search upstream (rclone, the `ondemand` fork, existing
  libraries) and this repository. Classify each component as REUSE, EXTEND, FORK or
  BUILD, and record the decision in an ADR with evidence, license, maintenance status
  and alternatives.
- Verify a project before claiming anything about it: repository URL, commit or tag,
  license, actual source paths. Pin versions and record SHA256 checksums.
- Never copy GPL code (Nextcloud, ownCloud, Proton) into this project. Use it as a
  reference only.
- Keep fork changes confined to the fork's own packages and keep them rebasable onto rclone
  release tags.

## Data safety (non-negotiable)
- Never access, modify or mount the owner's production pCloud library, or the official
  client's roots, without explicit authorization for that specific action.
- Never treat a failed enumeration, missing or empty root, disconnected disk, revoked
  authorization or empty API response as a deletion. Fail closed.
- Never silently overwrite conflicting edits. Preserve both versions.
- Never evict dirty, open, pinned or unverified files. Never let a policy change delete
  remote data.
- Deletions above the count or percentage threshold pause for review.
- Only one engine may own a remote subtree on a device. Reject overlapping roots, aliases
  and junctions before any write.
- Never run destructive tests on real data. Use fixtures, then a sandbox, and only with
  authorization.
- Never call `--resync`, `--force` or any baseline reset automatically, except the first sync
  of a never-synced pair after a clean preview (ADR-0015).
- Exclude `*.partial` and engine temp files from every sync.

## Security
- No credentials in source, logs, command lines, screenshots or telemetry. Redact
  tokens in diagnostics.
- Never clear tokens because of a transient error. Logout is explicit and separate
  from the offline state.
- Local IPC uses user-only named pipes. rclone rc stays on loopback with random
  credentials, never `--rc-no-auth`.
- Don't run elevated by default.

## Engineering
- Language: Go for the agent and the fork (ADR-0001). The GUI stack is decided in
  Phase 4.
- Keep changes small. Every change needs tests, documented failure behavior and a
  rollback.
- Use events as hints only. Periodic full reconciliation is mandatory.
- Don't claim a capability that hasn't been tested. Record observed evidence, including
  failures, in `docs/test-results/`.
- Measure before optimizing. Keep background resource use minimal. No mandatory shell
  overlays, Explorer extensions or telemetry.
- Windows PowerShell 5.1 pitfalls are listed in `TEST_PLAN.md`.

## Documentation
- Update the relevant ADR, `ROADMAP.md`, `TEST_PLAN.md` and `CHANGELOG.md` with each
  change. Propose deviations from the specification in an ADR. Never assume them.
- Keep development status out of the UI. It belongs in these Markdown files.

## Workflow
- Git: feature branches from `main`. Never commit secrets, fixtures, binaries or logs.
  Never force-push. Escalate unresolved destructive or security-sensitive choices to
  the owner.

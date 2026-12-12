# Stratus

A lightweight Windows sync client for pCloud: a full local mirror, Cloud Files folders
(files appear in Explorer and download when opened), and two-way folder pairs, with a
tray icon and dashboard. Built on rclone. Personal project; not affiliated with pCloud.

## Install
1. Download `Stratus-Setup-<version>.exe` from
   [Releases](https://github.com/ZabianGaming/Stratus/releases/latest).
2. Run it. It installs for your Windows account only (no admin prompt) into
   `%LOCALAPPDATA%\Programs\Stratus`, starts at sign-in, and adds a Start menu entry.
   Windows SmartScreen may warn because the program is not code-signed: choose
   **More info → Run anyway**.
3. Open Stratus from the Start menu, sign in to pCloud, and use **Setup**.

Settings, the pCloud login and sync history live in `%LOCALAPPDATA%\PcloudSync` and are
kept across updates and uninstalls.

## Updates
Stratus checks this repository's releases every few hours. When a newer version exists,
the tray menu and **Support → Updates** show it; **Install update** downloads it, checks
its signature, lets running syncs finish, and restarts Stratus on the new version. If the
new version does not start properly, the previous one comes back by itself. To go back
manually: `"%LOCALAPPDATA%\Programs\Stratus\Stratus.exe" rollback`.

## Uninstall
Windows Settings → Apps → Stratus → Uninstall (or `Stratus.exe uninstall`). Synced
folders, settings and the login stay on the PC; nothing in pCloud changes.

## Development
See [AGENTS.md](AGENTS.md) (rules and project map), [ARCHITECTURE.md](ARCHITECTURE.md),
[ROADMAP.md](ROADMAP.md) and [TEST_PLAN.md](TEST_PLAN.md).

- Full check: `bash scripts/check.sh`
- Runnable development build: `bash scripts/build-app.sh` (`Stratus.exe` at the root)
- Local release build (unsigned): `bash scripts/build-release.sh 1.2.3`

### Releasing
1. On `main`, with `bash scripts/check.sh` passing, rename the changelog's
   "Unreleased" heading to `## v1.2.3 (date)`. That section becomes the release notes.
2. `git tag v1.2.3 && git push origin v1.2.3`. The `release` workflow tests, builds,
   signs (secret `STRATUS_SIGNING_KEY`) and publishes the release. A tag with a suffix
   (`v1.2.3-rc1`) becomes a pre-release, which installed copies never offer.

### Dependencies
Every external binary is pinned in `packaging/dependencies.json` (rclone) and
`fork/build.sh` (rclone source for the Cloud Files engine) and verified by checksum at
build time. The weekly `dependency-canary` workflow tests the newest rclone and reports
in an issue; Dependabot proposes Go module and workflow updates. A dependency only
reaches users inside a tested Stratus release (ADR-0013).

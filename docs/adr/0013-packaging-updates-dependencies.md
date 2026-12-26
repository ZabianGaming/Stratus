# ADR-0013: Packaging, signed updates and dependency versions

Status: accepted (Phase 6, 2026-12-12). Owner decisions: product name **Stratus**; updates
are **announced and installed with one click**; releases are **built and signed by GitHub
Actions** with the key in a repository secret; installer is **our own Go program**.

## Context
The spec (§14) asks for pinned dependencies with verified checksums, updates only within
a tested compatibility matrix, staged updates that drain jobs and keep config and cache,
binary rollback, no update during active transfers, and an uninstaller that keeps user
data. The app is per-user (ADR-0006) and must not need admin rights.

## Decision

### Install layout (per user, no elevation)
```
%LOCALAPPDATA%\Programs\Stratus\
  Stratus.exe              stable launcher + maintenance tool (never changes path)
  current                  text: the active version
  versions\<version>\      pcs-agent.exe, pcs-tray.exe, pcs-rclone.exe, rclone.exe, files.json
```
User data stays in `%LOCALAPPDATA%\PcloudSync\` (`Stratus\` since 0.3.1, ADR-0024) (unchanged, so existing settings and the
login carry over). The logon tasks start `Stratus.exe agent` / `Stratus.exe tray`, which
run the active version and wait on it, so Task Scheduler's restart-on-failure still applies.
Start-menu shortcut and an Apps & features entry (HKCU) point at `Stratus.exe`.

### Installer and updater are one code path
`Stratus-Setup-<version>.exe` embeds the payload and its per-file SHA-256 list. Fresh
install and update do the same steps: extract to `versions\<v>\` and verify every hash →
stop the running version (only processes whose image is under the install root) → write
`current` → start the agent through the logon task → health check (agent answers and the
core keeps the same PID for 15 s within 90 s) → on failure stop, restore the previous
`current`, start the old version and report. The previous version is kept for rollback
(`Stratus.exe rollback`); older ones are pruned. Uninstall stops everything, removes tasks,
shortcuts, the HKCU entry and program files, and keeps `%LOCALAPPDATA%\PcloudSync` and all
synced folders; removing them is a separate, explicit choice.

### Releases and update checks
A `v*` tag triggers `.github/workflows/release.yml`: full test suite → build with the
version stamped in → `Stratus-Setup-<v>.exe` → `manifest.json` (version, setup SHA-256 and
size, dependency versions) → Ed25519 signature `manifest.json.sig` with the key from the
`STRATUS_SIGNING_KEY` secret → GitHub Release with those assets. The public key is compiled
into the agent and the setup program (`internal/release`). The agent checks
`releases/latest` at most every 6 hours (unauthenticated GitHub API, well under its limit),
verifies the signature and offers the update only when it is newer. **Install** (dashboard,
one click, confirmed) drains first: no new sync runs start and running ones finish (up to
15 min), then the verified setup runs with `--update` and the steps above. If the agent is
still running 10 minutes after starting Setup, Setup failed before the switch: syncs resume
and the dashboard shows "update to X did not complete" with Setup's reason.

Trust: HTTPS to GitHub plus the signature. A tampered download, a compromised mirror or a
release uploaded by hand without the key is refused. Accepted risk (owner choice): anyone
who controls the GitHub repository's Actions can publish a signed release. The first
install is trusted by the owner running it. Executables are not Authenticode-signed
(SmartScreen warns on first run); revisit if a certificate is bought. Keys: installed
copies trust the keys compiled into them (`internal/release/keys.go`): the primary (GitHub
secret) and an offline backup whose private half only the owner holds (password manager),
so losing or exposing the primary does not strand installed copies. Recovery: sign the next
release with the backup and replace the lost key in that release. Planned rotation: a
release signed with a trusted key adds the new key; later releases may use it.
`stratus-release pubkey <file>` checks a saved key against the trusted list.

### Logs
Agent and pair logs rotate at 10 MB, keeping 3 old files. Engine and mount logs use rclone's
own `--log-file-max-size 10M --log-file-max-backups 3`.

### Dependency versions
| Dependency | How it is pinned | How it changes |
|---|---|---|
| Go toolchain and modules | `go.mod`/`go.sum`, CI pins the Go version | Dependabot PRs; CI (race tests, govulncheck, licenses) must pass |
| rclone source for pcs-rclone | tag + commit in `fork/build.sh` | Re-pin, re-run fork suite and live gates, new release |
| rclone official binary | version + SHA-256 in `packaging/dependencies.json`, verified at build | Same as above |
| go-winres (build tool: icon and version resources) | version in `packaging/dependencies.json`, verified by the Go checksum database | Not shipped; a broken version only affects the build |
| WebView2 runtime | OS-managed (evergreen) | Not pinned; the dashboard uses only basic features and the agent works without it |
| WinFsp (optional mounts) | user-installed | Mount refuses with a clear message if missing |
| Windows Cloud Files API | OS | Engine regression suite on each Windows update via CI runner image |

Rules: a dependency only reaches users inside a Stratus release that passed the full suite
with it; the agent only runs the binaries shipped next to it (settings cannot point
elsewhere, Phase 5) and verifies their hashes against `files.json` at start; if they do not
match it reports "installation damaged" and runs no syncs. A weekly **dependency canary**
workflow builds and tests against the newest rclone release: engine suite, pair and fault
suites, and a **baseline continuity** test (bisync history created by the pinned rclone
must be continued by the candidate without a new first sync). It opens or updates an issue
with the result, so upgrades are deliberate and pre-tested. If a released dependency causes
trouble anyway, `Stratus.exe rollback` returns to the previous version; settings and
history are compatible across adjacent versions by policy (any change that is not gets a
migration and a note in the release).

## Amendment (2026-12-15): one copy at a time
`Stratus.exe` refuses to start when another copy of Stratus is already running on the same
data from another folder (an installed version next to a development build). The keeper and
tray record their program path in the home (`running-keeper.txt`, `running-tray.txt`) right
after taking their single-instance lock; the launcher checks the locks (`single.Held`) and
compares the recorded paths with its own folder (any version under the install root counts
as the same copy). Copies on separate data (`PCS_HOME`) have their own locks and are not
affected. A copy older than this check records nothing and is not reported (the launch goes
ahead, as before). Rollback: remove the check in `cmd/pcs-launch/guard.go`.

## Alternatives
- Inno Setup / WiX / MSIX: mature, but a second code path next to the updater; MSIX
  needs code signing. Rejected for now.
- Fully automatic updates: rejected by the owner (one bad release reaches every PC).
- Signing key on the owner's PC: safer against GitHub account compromise; the owner chose
  CI convenience. Switching later only changes where `sign` runs.
- Updating dependencies independently of releases: rejected; untested combinations.

## Rollback of this decision
Installs are self-contained under one folder plus two tasks, one shortcut and one HKCU key;
`Stratus.exe uninstall` removes them all. The development `app\` layout keeps working.

# Candidate audit and ranked feature matrix

Audit date: 2026-12-11. Method: GitHub API metadata, shallow clones and source
inspection, local builds and the proofs in `poc/`. Nothing here was taken from the
design document without verification. Star counts are only a rough adoption signal.

## Verified repositories

| Candidate | Repo / ref audited | License | Activity | Verified facts |
|---|---|---|---|---|
| Rclone | `rclone/rclone` release **v1.76.1** (2026-12-09); master `ef60470c` | MIT | Very active, ~61.7k stars | pCloud backend includes `ChangeNotify` via `/diff` (since commit `c10a4d465`, 2025-12-17), `ListR`/`ListP`, SHA1+MD5 (US) or SHA1+SHA256 (EU). The official Windows binary includes `mount` and `bisync`. |
| Rclone CFAPI prototype A | `alan16742/rclone` branch `dev` @ `0f02a321` (2026-12-10) | MIT (inherited) | 1 author, 0 stars, first published 2026-11-29 | `rclone ondemand`: CFAPI on Windows, FUSE on Linux, bbolt state, pin/hydrate/free/unregister, conflict copies, ChangeNotify-driven incremental sync. About 26.7k lines in `cmd/ondemand` including tests and Linux code. The author says it was written almost entirely by AI and won't be proposed upstream. The branch also carries unrelated `baidudrive` and `chunkstore` commits. |
| Rclone CFAPI prototype B | `pl4nty/rclone` branch `claude/project-thread-6tw55l` @ `b8183b4d` | MIT (inherited) | 1 author, 74 commits behind upstream | About 2.7k lines plus generated bindings. Stateless: the author confirms it doesn't handle moves or renames. **Rejected.** |
| Rclone issue #6051 | `rclone/rclone#6051` (open) | n/a | 9 comments | Links only prototypes A and B. Maintainers have shown no plan to adopt CFAPI upstream. |
| Orbit | `quietbytehq/orbit` v1.0.1 | Apache-2.0 | Created 2026-10-22, 0 stars, 3 contributors | Tauri 2 + SvelteKit GUI that drives `rclone rcd` over loopback RC. Has supervision with backoff, a tray and WinFsp mounts. No CFAPI, no bisync workflow and no pCloud wizard (Google Drive, OneDrive, Dropbox, S3, SFTP and SMB are listed). The README says Windows tray icons were "compile-checked only". |
| Rclone UI | `rclone/rclone-ui` v4.0.0 (2026-12-10) | Apache-2.0 | Active, ~2.5k stars | General rclone remote/task GUI (Tauri). No CFAPI or hybrid storage. Useful as a UI reference only. |
| Rclone Web GUI | `rclone/rclone-webui-react` | MIT | **Archived** | Rejected. |
| Rclone Browser | `kapitainsky/RcloneBrowser` | MIT | Last push 2024-03 | Unmaintained. Rejected. |
| Rclone Tray | `rclone/rclone-tray` | n/a | **Does not exist** (HTTP 404) | The design document's reference is wrong. |
| WinFsp | `winfsp/winfsp` v2.2 (2026-11-19) | GPLv3 with FLOSS exception | Active | Redistribution is allowed only for unmodified installers and only for software under an OSI/FSF license. Needs admin rights to install. Not installed on this machine, so not tested yet. |
| Nextcloud Desktop | `nextcloud/desktop` `src/libsync/vfs/cfapi/` | GPL-2.0 | Active | `cfapiwrapper.cpp` (62 KB), `vfs_cfapi.cpp`, `hydrationjob.cpp`. Tied to Qt and the Nextcloud sync engine. Reference only: GPL-2.0 would force a GPL distribution. |
| ownCloud Desktop | `owncloud/client` | GPL-2.0 | Active | Same lineage as Nextcloud. Reference only. |
| Proton Drive Windows | `ProtonDriveApps/windows-drive` | GPL-3.0 | Active | Production CFAPI client in C#. Reference for callbacks, pin-state UX and error handling. |
| Internxt Drive | `internxt/drive-desktop`, `internxt/node-win` | MIT | Active | Production Electron CFAPI client plus a Node addon. MIT-licensed reference. |
| Microsoft CloudMirror | `microsoft/Windows-classic-samples/Samples/CloudMirror` | Microsoft samples license (GitHub reports NOASSERTION) | Sample | Callback reference only. Not a sync engine. |
| cloud-filter-rs | `ho-229/cloud-filter-rs` | MIT | 8 stars | Rust CFAPI wrapper. Only relevant if we BUILD the CFAPI engine in Rust. |
| Vanara | `dahall/Vanara` | MIT | Active | .NET `CldApi` P/Invoke. Only relevant for a .NET BUILD. |
| Syncthing | `syncthing/syncthing` | MPL-2.0 | Very active | Design reference for indexes, conflicts and versioning. Has no pCloud transport. |

## Ranked feature matrix

Scale: ✅ proven in our proof · ◐ present in source, not yet proven · ✗ absent · — not applicable.

| Requirement | rclone v1.76.1 (bisync / mount) | alan16742 `ondemand` | pl4nty `ondemand` | Orbit | Official pCloud 5.2.8 |
|---|---|---|---|---|---|
| pCloud API, OAuth, region | ✅ backend (live test pending) | ✅ uses rclone backends | ✅ | ◐ via rclone | ✅ |
| Full local mirror, plain NTFS | ✅ bisync | ✅ pinned CFAPI files | ◐ | ✗ | ✗ (virtual drive) |
| Hybrid per-folder pinning | ✗ | ✅ | ◐ | ✗ | ◐ (sync folders) |
| On-demand hydration | mount only, online-only | ✅ | ◐ | mount only | ✅ |
| Hydrated files usable with provider stopped | — | ✅ | ? | — | ✗ |
| Offline edits reconciled on restart | ✅ bisync | ✅ | ✗ | — | ? |
| Conflict preservation | ✅ (`.conflictN`) | ✅ (`name (conflict ts)`) | ✗ | — | ? |
| Mass-delete guard | ✅ `--max-delete` | ✗ **proven absent** | ✗ | — | ? |
| Missing or empty root fails closed | ✅ | ✗ **proven to wipe local** | ? | — | ? |
| Rename / move tracking | ◐ `--track-renames` | ◐ | ✗ | — | ✅ |
| Remote change events | ◐ backend only | ◐ ChangeNotify used | ✗ | ✗ | ✅ |
| Arbitrary local folder pairs | ✅ bisync | ✗ (one root per process) | ✗ | ◐ copy jobs | ◐ |
| Idle resource use | n/a (per run) | ✅ ~0.06 CPU-s/20 s, ~50 MB | ? | ? | ✗ ~34% of a core, 335 MB |
| Supervision, tray, GUI | ✗ | ✗ | ✗ | ◐ Linux-tested | ✅ |
| License fit (permissive) | ✅ MIT | ✅ MIT | ✅ MIT | ✅ Apache-2.0 | proprietary |
| Maintenance risk | Low | **High** (1 author, AI-written, 2 weeks old) | High | High (young) | vendor |

## Disposition (REUSE / EXTEND / FORK / BUILD)

| Component | Decision | Rationale |
|---|---|---|
| rclone v1.76.1 binary: pCloud backend, OAuth, transfers, `bisync`, `mount` | **REUSE** (pinned, checksum-verified) | Mature, MIT, has every transport primitive we need. |
| `rclone ondemand` (alan16742) | **FORK**, pinned at `0f02a321`, with mandatory safety patches (ADR-0003) | The only stateful CFAPI engine with pinning, offline edits and conflicts. Passed 9/9 hybrid checks. Fails two fail-closed rules, both traced to specific code. Cheaper to harden than to rebuild. |
| pl4nty `ondemand` | Reject | Stateless and loses renames. |
| WinFsp + `rclone mount` | **REUSE**, optional cloud-only mode | Needs an admin install. Test is deferred until admin approval. |
| Orbit, rclone-ui | Reference only | Neither covers CFAPI, bisync supervision or pCloud. Adopting either adds a Rust + Node stack. Orbit's supervision patterns (Apache-2.0) may be borrowed with attribution. |
| Nextcloud, ownCloud, Proton | Reference only | GPL, and tied to their own sync engines. |
| Internxt node-win, CloudMirror | Reference only | Different stacks. |
| Agent (supervisor, policy, safety guards, IPC, credential custody) | **BUILD**, thin, in Go | Nothing existing fits. Go shares the fork's toolchain (ADR-0001). |
| GUI / tray | Decide in Phase 4 | See ADR-0001. Must not keep a WebView running in the background. |

# Cloud Desktop Client — Design and Implementation Handoff

Status: proposed architecture / research-first. Target: Windows 10/11 x64, pCloud first. Audience: Codex and development agents. No production implementation or dependency audit has yet been completed.

## 1. Mission and scope
Replace the official pCloud desktop client with a lightweight, reliable, configurable client supporting a read/write virtual drive and real local folder synchronization across multiple Windows PCs. Existing library is approximately 680 GB; migration must avoid unnecessary retransfers. Current pain points: crashes, persistent logged-out state despite usable CLI credentials, silent sync stoppage, inconsistent throughput, Explorer flashing and scroll resets, and unnecessary background activity. The cause of Explorer and authentication failures is not proven. Benchmark rather than assume improvements.

V1: pCloud account setup, persistent authentication, full mirror, on-demand and selective hybrid drive modes, arbitrary two-way folder pairs, per-device storage policies, safe migration, supervision, tray/dashboard, diagnostics and installer. V2 candidates: incremental event-driven sync, advanced resource scheduling, multiple accounts/providers, centralized device management. Exclude custom filesystem drivers, custom transfer protocols, promotional features, mandatory telemetry and cloud-hosted control plane by default. Other providers are an architectural extension point, not a V1 promise.

## 2. Mandatory engineering rules (AGENTS policy)
- Reuse first: search upstream projects, libraries and existing repository code before implementing any feature. Classify each component REUSE (unmodified), EXTEND (adapter/plugin), FORK (maintained patch), or BUILD (new code). Document evidence, alternatives, license, maintenance, security, Windows compatibility, tests and rationale in an ADR. Prefer upstream contributions and thin adapters over forks; do not duplicate working functionality for stylistic reasons.
- Do not assume a project exists, is maintained, or supports a feature based on prior discussion. Verify repository URL, commit/tag, license, release artifacts and actual source paths. Pin tested versions; record dependency provenance, notices and checksums. Do not copy incompatible licensed code.
- Prefer the simplest proven architecture. Rust/Tauri is a candidate, not a mandate if an existing client meets requirements with less effort. Avoid speculative abstractions and unnecessary services. Separate failure domains where justified by tests.
- Data safety before speed: never interpret failed enumeration, disconnected disk, revoked authorization or missing root as deletion. Fail closed on ambiguous state. Never silently overwrite conflicting edits. Never run destructive tests on the real library.
- Authentication survives process failures. Never clear tokens on transient errors. No credentials in logs, command lines, screenshots, telemetry or source control. Explicit logout and confirmed revocation are distinct from offline state.
- No mandatory Shell overlays, Explorer extensions, indexing or telemetry. GUI may exit without stopping background work. Disabled features should incur negligible overhead.
- Use events where reliable, reconciliation where necessary; do not treat filesystem notifications as a durable authoritative journal. Measure before optimizing.
- Every change requires relevant tests, documented failure behavior and rollback. Keep changes small; maintain architecture and test records. Do not declare success without observed evidence. Escalate unresolved destructive or security-sensitive design choices to owner.

## 3. Existing tooling and research candidates
| Candidate | Intended use | Initial disposition / validation |
|---|---|---|
| [Rclone](https://github.com/rclone/rclone), [RC API](https://rclone.org/rc/) | Cloud adapters, OAuth, transfer, stats | REUSE pinned executable; verify RC methods and pCloud behavior |
| [Rclone pCloud backend](https://rclone.org/pcloud/) | Provider API, region, token handling | REUSE; inspect backend source, change notification support and error mapping |
| [Rclone mount](https://rclone.org/commands/rclone_mount/) | Virtual filesystem, VFS cache | REUSE; test Windows mount and crash writeback |
| [Rclone bisync](https://rclone.org/bisync/) | Two-way sync | REUSE candidate; validate multi-device behavior and recovery |
| [WinFsp](https://github.com/winfsp/winfsp) | Windows filesystem layer | REUSE; verify installer, licensing and session visibility |
| [Orbit candidate](https://github.com/quietbytehq/orbit) | Potential desktop base, supervision | Verify repository and claims first; evaluate fork vs adapter |
| [Rclone Web GUI](https://github.com/rclone/rclone-webui-react) | RC interaction and UI reference | Evaluate current maintenance and reusable pieces |
| [Rclone Browser](https://github.com/kapitainsky/RcloneBrowser) | Desktop GUI reference | Evaluate Windows support and maintenance |
| [Rclone Tray candidate](https://github.com/rclone/rclone-tray) | Tray/mount reference | Verify repository identity; search alternatives if unavailable |
| [Syncthing](https://github.com/syncthing/syncthing) | Indexing, conflicts, event handling reference | Study design; not a native pCloud sync engine |
| [pCloud Diff API](https://docs.pcloud.com/methods/general/diff.html) | Remote change cursor/long polling | Evaluate only if Rclone cannot expose adequate events |
| [Tauri](https://github.com/tauri-apps/tauri), Svelte/TypeScript | GUI and tray | Candidate if existing GUI insufficient |
| [notify](https://github.com/notify-rs/notify), Tokio, SQLite, tracing, windows-rs | Watcher, async runtime, persistence, logs, OS integration | Reuse libraries if Rust selected |
| Windows DPAPI/Credential Manager, Task Scheduler, SCM, Job Objects | Secrets, startup, supervision | Prefer native OS capabilities |
| NTFS USN Journal | Optional incremental local recovery | Research permissions, rollover and non-NTFS fallback |

Also search current Rclone GUIs and commercial clients (GoodSync, Mountain Duck) for workflow comparisons; commercial products are references, not presumed reusable code. Rsync is not the preferred pCloud backend because it targets filesystem/remote-shell transfers rather than native cloud APIs. All candidate repository claims require verification; this document is not a completed source audit.

## 4. Architecture decision workflow
1. Inventory official client behavior, folder mappings, account region, device count, dataset characteristics and baseline performance.
2. Audit existing clients against a feature matrix (mount, sync, recovery, auth, resource use, Windows integration, licensing). Select an existing base if it meets requirements; otherwise assemble thin adapters around Rclone.
3. Build disposable command-line proofs before GUI work. Pin binaries and record commands, logs and results.
4. Write ADRs for client base, process topology, authentication, sync semantics, storage, IPC, packaging and updates. Each ADR includes alternatives, evidence, tradeoffs, rollback and open questions.
5. Implement vertical slices: authenticate → stable local root → hybrid hydration/pinning → folder pairs → crash recovery → migration → UI. Validate each slice before expanding.
6. Run fault injection and performance comparisons; pilot on disposable data, then a small noncritical folder, then staged migration. Keep official client available for rollback but never let both clients write the same sync roots concurrently.

## 5. Proposed component boundaries
```mermaid
flowchart TD
 UI[Desktop GUI / tray] -->|Authenticated local IPC| A[Background agent / supervisor]
 A --> DB[(SQLite state)]
 A --> C[Credential manager]
 A --> M[Rclone mount worker + WinFsp]
 A --> S[Rclone sync worker / bisync]
 A --> E[Optional remote event adapter]
 C --> M
 C --> S
 M --> P[pCloud API]
 S --> P
 E --> P
 W[Local filesystem watcher] --> A
```
GUI: configuration, health, transfers, conflicts, logs; no ownership of long-lived jobs. Agent: scheduler, account state, recovery, transfer coordination and persistent job metadata. Mount worker: isolated VFS cache and mount lifecycle. Sync worker: independent job execution and per-pair state. Event adapter: optional remote hints. Prefer existing supervisor implementation if suitable.

Windows session boundary: drive letters mounted by a service in Session 0 may not be visible to interactive users. Test per-user agent launched by Task Scheduler, service plus user-session mount helper, and native service recovery. Sync while logged out is desirable but requires explicit credential scope and filesystem permissions; mounting while logged out is not necessarily useful. Do not run elevated by default. Use named pipes with user-specific ACLs or equivalent authenticated local IPC. Rclone RC should bind loopback only with authentication; never expose unauthenticated RC on LAN. Verify process identity and avoid orphan workers using appropriate Windows process lifecycle tools.

## 6. Authentication and autonomous recovery
Use Rclone-supported OAuth, correct pCloud region, and encrypted persisted configuration. Research whether encrypted Rclone config plus DPAPI-protected password is sufficient; avoid inventing OAuth. pCloud tokens may be long-lived but revocable; do not promise perpetual validity. Existing official-client token import is optional and only if supported and secure; otherwise authorize once separately. One component owns credential/config writes; atomic replacement, restricted ACLs, encrypted backups and recovery from corruption. Explicit logout stops jobs and handles pending writes safely before credential removal.

States: unconfigured, authorizing, connected, offline, degraded, recovering, authorization-required, explicitly logged-out. Distinguish network/DNS/TLS failures, rate limits, API errors, confirmed invalid credentials, and permission errors. Validate suspected auth failure with a lightweight independent authenticated request; do not treat every 401/403 or provider-specific error as revocation. Retain credentials and back off on ambiguous failures. Notify only when human intervention is necessary or sync freshness exceeds threshold.

Watchdog checks actual responsiveness and progress, not just PID. Use heartbeat, RC probe, mount probe with bounded timeout, job freshness and queue progress. Restart only affected worker; exponential backoff with jitter, restart budget/circuit breaker, persistent recovery history. OS startup/recovery supervises agent itself. Avoid restart loops and forced unmount while dirty writes are pending. On startup reconcile interrupted operations before new work. Verify successful recovery rather than assuming process launch equals health.

## 7. Virtual drive design
Use Rclone mount + WinFsp, configurable drive letter, read-only/read-write mode, local SSD cache location, directory cache TTL, read-ahead, writeback delay and transfer concurrency. Evaluate network vs fixed-drive mode. Separate cache directories per account/mount; never allow concurrent processes to share a writable VFS cache. Preserve dirty cache across restart and validate recovery behavior with exact pinned version. Cache size is a target, not guaranteed hard cap; reserve free disk space and alert on pressure. Distinguish local write accepted from cloud upload verified. Offline access is limited to available cached content; no promise of full offline virtual drive. Test open handles, rename, Office saves, large files, sleep/resume and forced termination. Coalesce directory refreshes where supported; no custom Shell extension in V1. Use Process Monitor/ETW and Explorer tests to identify notification churn rather than guessing.

Example disposable proof (PowerShell, configure remote separately):
```powershell
rclone mount pcloud:TestSandbox P: --network-mode --vfs-cache-mode full --vfs-cache-max-size 10G --dir-cache-time 5m --transfers 4
```
Example settings only; choose unused drive letter and sandbox, verify WinFsp and current flag behavior. Never mount production data for destructive tests.

## 8. Folder synchronization and multi-device correctness
V1 candidate: Rclone bisync with independent persistent workdir per pair/device, serialized jobs, explicit initialization, access checks, deletion threshold and conflict preservation. Verify exact supported flags (including recovery/resilience options) for pinned version. Do not automatically invoke resync after errors: baseline reset can overwrite or resurrect data. Use dry-run and explicit review for initial adoption and ambiguous recovery. Local watcher can trigger debounced runs; scheduled reconciliation catches missed events. Avoid frequent full scans on large trees; measure cost.

Modes: two-way, upload-only copy, download-only copy, backup (no automatic propagation of source deletions), optional explicit mirror (destructive, opt-in). Define semantics per mode in UI. Per-pair exclusions, scheduling, conflict policy, root identity, bandwidth and deletion safeguards. Reject overlapping local/remote roots by default, including aliases, junctions and nested paths. Mounted writes into synced remote paths are a separate concurrency hazard; document restrictions or coordinate safely.

Multi-PC: local locks do not coordinate devices. Test simultaneous changes, delete-vs-edit, rename-vs-edit, stale baselines, offline reconnection, clock skew and mounted writes. Preserve both versions by default; unique device/time conflict names, no silent newest-wins. Investigate provider revision IDs, conditional writes and atomic rename; do not assume they exist. Remote lock files without atomic acquisition are not reliable distributed locks. If safe concurrent operation cannot be established, restrict supported workflows (e.g. single writer or nonoverlapping pairs) and disclose limitation before release. Do not claim strict consistency without provider guarantees.

V2 only if measured need: durable incremental sync with local watcher/USN and remote Diff cursor, SQLite index, idempotent operation queue and three-way comparison (last common baseline, current local, current remote). Commit cursor and queued events atomically; handle duplicate/out-of-order events, cursor gaps, journal rollover and full reconciliation. Recheck preconditions before destructive writes; stage downloads then atomic local replacement where supported; verify remote transfer using available hashes/size/metadata. A missing common baseline is a conflict, not permission to overwrite. Avoid building this engine if existing tooling meets requirements.

## 9. Persistence and transfer coordination
V1 SQLite WAL candidate: accounts (credential references only), mounts, sync_pairs, jobs, sync_history, conflicts, recovery_events, settings, schema_version. Bisync owns its own listings; do not duplicate file index in V1. V2 adds file_index, change_events, remote_cursors, transfer_queue and device IDs. Use transactions, migrations, consistent backups, integrity checks and bounded retention. Store state outside synced folders. Job states: queued, running, verifying, succeeded, retry_wait, failed, blocked, cancelled, interrupted. Persist job intent before execution; reconcile uncertain outcomes before retry. Do not promise byte-level resume if backend lacks it.

Central coordinator: cap concurrent jobs, avoid overlapping roots, allocate bandwidth across processes (per-process limits are not global), prioritize interactive reads where feasible, handle rate limits, disk pressure and cancellation. Test whether RC stats provide sufficient visibility into mount writeback. Optional gaming/metered-network profiles and scheduling after core reliability. Never suspend dirty writeback without clearly showing pending state.

## 10. Migration and data protection
Inventory current pCloud mappings and local roots; verify whether supported export/import exists. Otherwise manual mapping. Pause official sync, wait for outstanding transfers, record baseline and backup critical data before switching. Compare local/remote metadata and available hashes; do not assume timestamps or hashes are equivalent across providers. Dry-run initial adoption and display proposed uploads/downloads/deletes/conflicts. Require explicit confirmation for destructive operations and large discrepancies. Test initial bisync behavior on identical and divergent datasets. Preserve existing local data; avoid unnecessary retransfers where verified possible. Rollback: stop new workers, preserve pending cache/state, reconcile changes before re-enabling official client. Never run competing clients against same roots.

Protect against missing roots, disconnected disks, changed drive letters, access denied, empty API responses, case collisions, Windows reserved names, long paths, symlinks/junctions, locked files, partial writes, ransomware-like mass changes and insufficient disk space. Root sentinel/volume identity plus successful enumeration required before deletion. Use count and percentage thresholds; pause and require review on anomalous deletion/overwrite. Verify pCloud trash/version retention and account plan limits; sync is not backup. Provide recoverable conflict/deletion history where supported, without claiming unlimited retention.

## 11. GUI and operational UX
Minimal tray icon with connected/offline/degraded/recovering/attention states. Dashboard: account status, last successful sync per pair, pending and verified transfers, speeds, mount state, cache usage, recovery count and errors. Screens: accounts, mounts, folder pairs, transfers, conflicts, logs, settings, migration wizard. Actions: pause/resume per pair, retry, safe remount, dry-run, open folder, export redacted diagnostics, resolve conflict. Distinguish paused, idle, up-to-date and unknown. Show pending cloud writes explicitly. No promotional UI, mandatory overlays or background WebView when GUI closed; lightweight tray process may remain. Accessibility, keyboard navigation, dark/light mode and clear destructive confirmations. Notifications optional; deduplicate transient failures and alert on sustained sync staleness or confirmed auth issues.

## 12. Research backlog and decision gates
| ID | Question / experiment | Required evidence |
|---|---|---|
| R01 | Which existing GUI/base is best? | Source audit, license, build on Windows, feature matrix, ADR |
| R02 | Auth survives restart, crash, offline, region mismatch? | Repeated tests; token retained; true revocation detected |
| R03 | Dirty VFS cache survives kill/reboot? | Hash-verified remote data or explicit recoverable pending state |
| R04 | Service vs user agent and logged-out sync? | Visibility and permissions tests across login/logout/reboot |
| R05 | Bisync multi-device and mounted-write races? | Four/five-device conflict matrix; no silent loss |
| R06 | Provider conditional updates/revision/atomic rename? | API docs and sandbox race experiments |
| R07 | Remote Diff cursor and Rclone notifications? | Source/API inspection, disconnect/gap replay test |
| R08 | Explorer flashes/scroll resets? | Baseline vs candidate, notification traces and reproduction |
| R09 | Adopt existing local files without retransfers? | Dry-run and transfer-byte measurements |
| R10 | Resource use and optimal concurrency? | Reproducible benchmark across file sizes/counts |
| R11 | Locked files, NTFS journal, non-NTFS fallback? | Watcher overflow, sleep, journal rollover and file-save tests |
| R12 | Safe upgrades and dependency rollback? | Version compatibility matrix, interrupted update tests |
| R13 | Shared bandwidth, RC stats, dirty cache observability? | Concurrent mount/sync measurements |
| R14 | Credential storage and local IPC security? | Threat model, ACL tests, secret redaction checks |
| R15 | Cloud trash/versioning and API rate limits? | Provider docs and safe sandbox tests |

Critical gates: R01–R06, R09, R14 before production pilot. R07/R11 incremental journal work may be deferred if scheduled reconciliation is adequate. Record unresolved questions and owner decisions in ADRs, not as assumed facts.

## 13. Test and benchmark plan
Use temporary pCloud sandbox and generated datasets: 1 GB large file, mixed files, 10k/100k small files, optional 1M metadata entries; up to five Windows VMs/PCs. Record hardware, OS, Rclone version, network, cache settings, dataset, repetitions and median/p95 results. Compare official client and candidate separately under equivalent conditions. Measure upload/download throughput, directory enumeration latency, idle CPU/RAM/disk/network, sync convergence, Explorer scroll stability and recovery time. Proposed targets (not guarantees): idle CPU <1% average, combined idle RAM <150 MB with GUI closed under representative mount, local change detection 1–5s, healthy-network worker recovery <15s, 24/7 operation, eventual capacity 1M entries. Adjust based on measured feasibility; distinguish detection from completed sync.

Fault injection: kill GUI/agent/mount/sync independently; reboot during upload/download; simulate network loss, DNS failure, rate limits, revoked token, API timeout, disk full, disconnected root, corrupted config/DB, locked file, sleep/resume, clock skew, duplicate events, simultaneous edits/deletes/renames, mass deletion and interrupted upgrade. Test read-only and writeable mounts, pending cache, offline edits and reauthorization. Verify content hashes and expected manifests before/after; no silent loss, no false up-to-date state, no unexpected token clearing. Run long-duration soak (proposed 7 days then 30 days pilot), track recovery and resource leaks. Include unit, integration, end-to-end, security and installer tests; CI uses fake backend/local fixtures, live sandbox tests opt-in with secrets protected.

## 14. Delivery roadmap and acceptance gates
| Phase | Work | Exit criteria |
|---|---|---|
| 0 Discovery | Audit projects, baseline official app, run R01–R15 prioritized proofs | ADRs and evidence; select reuse strategy; identify blockers |
| 1 Core | Account persistence, secure IPC, agent, logging, watchdog | Crash/restart/offline tests pass; no unnecessary reauth |
| 2 Storage | Full mirror, CFAPI hybrid candidate, optional WinFsp mount, cache and recovery | Stable paths, offline reads/writes, hydration and dirty-cache tests pass; Explorer behavior measured |
| 3 Sync | Folder pairs, per-device policies, reconciliation, conflicts, deletion guard | Four/five-device safety gate; no destructive defaults |
| 4 UX | Tray/dashboard, configuration, diagnostics, migration wizard | GUI exit leaves jobs running; accurate statuses |
| 5 Hardening | Fault injection, benchmarks, security, soak | Critical tests pass; known limitations documented |
| 6 Pilot | Installer, dependency checks, small-folder adoption | Verified rollback and no unexpected transfers/deletions |
| 7 Release | Staged migration, signed/checksummed releases, support docs | Owner approves production rollout; recovery procedures tested |
| 8 Evolution | Evaluate incremental sync, additional providers, resource profiles | Only implement when evidence justifies complexity |

Packaging: pin Rclone/WinFsp and other dependencies; verify signatures/checksums and licenses; prefer supported installers. Independent updates only within tested compatibility matrix; stage updates, drain jobs, preserve cache/config, rollback binaries and compatible schema. Do not update automatically during active transfers. Uninstall preserves user data and offers explicit state/cache cleanup after checking pending writes.

## 15. Repository and documentation workflow
Suggested layout (adapt to selected upstream base): `docs/adr/`, `docs/research/`, `docs/test-results/`, `agent/`, `ui/`, `adapters/`, `tests/`, `packaging/`. Keep this handoff as PROJECT.md or link from AGENTS.md. Maintain ARCHITECTURE.md, SYNC_ENGINE.md, AUTH_RECOVERY.md, TEST_PLAN.md, ROADMAP.md, dependency inventory and changelog as implementation evolves. Each task: inspect existing code → search reusable implementation → propose smallest change → implement/test → document evidence → review. CI checks formatting, lint, unit tests, Windows build, dependency audit and packaging smoke tests. No secrets or real user data in repository. Keep upstream changes isolated for easier rebasing if forked.

## 16. Owner decisions still open
Proposed defaults: pCloud first/extensible, reuse existing base when viable, configurable read/write mounts, per-folder near-real-time or scheduled sync, background sync while logged out if safe, preserve both conflicts, deletion safeguards, full dashboard + tray, independent device configuration. Confirm account region, number of devices, Windows versions, desired mount letter/cache disk, existing folder mappings, whether simultaneous editing is required, desired offline behavior, notification channel, resource limits, and acceptable sync latency. Confirm distribution scope (personal vs public), licensing and update policy. Do not block research on nonessential UI preferences; block production writes on unresolved safety semantics.

## 17. First Codex assignment
Read this document. Do not start a full implementation. Audit candidate repositories and current upstream documentation, record exact versions/licenses/source references, compare reuse options, and create a ranked feature matrix. Build a disposable Rclone/WinFsp proof for authentication persistence, mount recovery, bisync adoption and two-device conflicts followed by four/five-device validation. Capture reproducible commands and results, including failures. Produce ADRs for base project, process model, credential persistence and sync strategy; propose the smallest V1 implementation backlog with acceptance criteria. Ask owner only for decisions that materially block safe progress. Do not access or modify the production pCloud library without explicit authorization.

## 18. Architecture amendment: local-first persistent cloud drive

This amendment supersedes any earlier assumption that the primary drive must be an Rclone/WinFsp mount. Full local mirror is a V1 core requirement and preferred mode for the owner's Windows PCs. Cloud connectivity is a synchronization dependency, not a local access dependency. Keep cloud-only mounting as an alternative; selective hybrid storage is a core V1 requirement with a research-gated implementation.

### Storage modes and reuse strategy
- **Full mirror:** ordinary NTFS files on a user-selected HDD/SSD, synchronized bidirectionally to pCloud. Prefer a dedicated physical volume with a stable drive letter; evaluate native volume mount points and persistent directory-to-drive mapping for shared volumes. `subst P: D:\CloudStorage` is a prototype only: verify reboot, session, elevation, service and application compatibility. No Rclone mount, filesystem driver or live background agent should be required to read/write fully local files.
- **Cloud-only:** reuse Rclone mount + WinFsp and VFS caching; explicitly disclose offline limitations.
- **Selective hybrid:** investigate Windows Cloud Files API (CFAPI), pinned files, placeholders, hydration and eviction. Reuse existing implementations before building adapters. Study [Nextcloud Desktop](https://github.com/nextcloud/desktop) and [Microsoft CloudMirror sample](https://github.com/microsoft/Windows-classic-samples/tree/main/Samples/CloudMirror); verify source, licenses and suitability. Do not assume their provider-specific engines can be reused directly. A placeholder is not an offline copy; never advertise unavailable bytes as available.

### Architecture and invariants
Applications -> stable local drive path -> ordinary local filesystem; independent sync worker <-> pCloud. Use the physical local root as the sync endpoint, not its alias. Keep cache, staging, logs and database outside the synchronized tree. Avoid duplicate jobs for aliases, overlapping roots, and simultaneous writes through separate virtual mounts of the same tree. Never automatically switch a live drive letter between a virtual mount and physical storage: open handles, pending writes and path semantics make this unsafe. Migration requires an explicit cutover with old mount stopped and drive letter released. Preserve paths and existing local files, verify baseline before enabling writes, and retain rollback instructions.

Use existing Rclone Bisync for initial reconciliation if it passes tests. Investigate pCloud Diff events and local watchers as debounced triggers; periodic reconciliation remains mandatory. Use USN journal only if justified and supported. Persist pending state and remote cursor where applicable; distinguish locally saved, pending, uploaded and verified. Reconcile on restart even if changes happened while every client process was stopped. Preserve conflicting edits, stage downloads and verify before safe replacement, defer locked/actively written files, and never assume newest timestamp means correct version. Remote events are hints until verified. Cross-device consistency is eventual; do not promise distributed file locking or instantaneous updates. Investigate conditional writes/revisions before claiming conflict-free concurrent editing.

### Failure and capacity policies
- Authentication, network, GUI and sync worker failure must not remove the local path or prevent normal local reads/writes. A physical disk failure is outside this guarantee. Use volume identity and root markers to detect missing/replaced disks; fail closed, never create an empty substitute root and propagate deletes.
- Check available space before initial adoption/download; reserve space for staging and conflict copies. On low space pause affected downloads safely, retain local changes and alert. Full mirror must never silently evict files.
- Synchronization is not backup: propagate intentional deletions only under safety policy; maintain independent versioned backup/recovery strategy and test restore.
- Expose last successful reconciliation, pending changes, offline availability and stale remote status in GUI/tray without mandatory Explorer overlays. Do not claim cloud-current while disconnected.

### Research gates and acceptance tests
1. Compare dedicated NTFS volume, volume mount point, directory mapping and CFAPI against existing applications, elevated processes, reboot, logoff, service access, file locks and stable paths. Select simplest proven solution in ADR.
2. Adopt existing ~680 GB local copy with dry-run comparison, checksums where supported, explicit discrepancy review and no unnecessary retransfers. Test only disposable datasets first.
3. Kill GUI, Rclone and supervisor; disconnect network and revoke test token. Existing local files remain readable/writable at same path. Restart and verify offline changes reconcile without loss or duplicate jobs.
4. Benchmark bulk ZIP creation, photo enumeration, random reads and large sequential reads against direct physical disk and official pCloud mount. Full mirror should approach native disk performance; measure with background sync both idle and active. Confirm local reads do not trigger remote file fetches.
5. Test four/five PCs editing, renaming and deleting files while offline, simultaneous mounted access, interrupted transfers, missed watcher events, low disk space, physical disk removal/replacement, Windows case collisions and unsupported names. Verify conflicts preserved and no accidental mass deletions.
6. Measure remote change detection latency and reconciliation cost on large trees. If Bisync is adequate, retain it; only build incremental engine if evidence demonstrates need.
7. For candidate CFAPI mode, prove pinned file availability, placeholder behavior offline, crash/reboot recovery, safe hydration/eviction and no loss of dirty files before release.

### Roadmap changes
Phase 0: prototype local mirror and stable path first, compare existing local-first clients and CFAPI. Phase 1: persistent authentication, supervision and local root identity. Phase 2: full mirror with safe adoption, offline recovery and stable drive path; cloud-only mount remains separate optional mode. Phase 3: multi-device reconciliation and performance tests. Subsequent GUI, pilot and production phases must expose storage mode and sync health. Selective hybrid/placeholder mode is required for V1 release and remains gated by reuse audit and safety tests. Do not build a custom filesystem driver merely to unify these modes.


## 19. Unified hybrid storage and per-device folder policies (V1)

This section controls storage architecture wherever earlier sections differ. The owner has four to five Windows computers sharing one pCloud account. Some retain a full copy, others retain selected folders, and others may prefer on-demand access. All modes and arbitrary folder pairs are V1 product requirements; CFAPI is a preferred candidate, not a predetermined implementation. A release missing hybrid functionality is a prototype, not the complete V1.

### User-facing contract
- Full mirror: all selected account data stored as ordinary local files; no provider process required for access.
- Hybrid: one stable namespace containing both hydrated files and remote placeholders; folder-level policies independently configurable on each device.
- On-demand: same namespace, content fetched when opened, bounded cache; online-only policy may retain transient bytes but offers no offline guarantee.
- Independent folder pairs: arbitrary existing local paths mapped to cloud directories, with two-way, upload-only, download-only and non-destructive backup modes where supported. Never require relocation of existing folders.
- Policies: always local (recursive pin), on-demand (evictable clean content), online only (no retention guarantee), excluded (explicit scope; never implies deletion). Nearest explicit ancestor wins; document how child overrides affect parent completeness. Pinning is a local device setting, not cloud metadata that changes other PCs.
- Distinguish desired policy from actual availability: pending pin, partially hydrated, available offline, dirty, conflict, stale, unavailable and error. A pinned folder is not complete until all in-scope bytes are present and verified. New remote descendants inherit policy and queue hydration.
- Changing policy or freeing space must not delete remote files. Require explicit confirmation for destructive operations. Never evict dirty, pinned, open or unverified files; preserve recovery data on disk pressure. Forecast space including staging and conflicts; report cache and pinned bytes separately.

### Reuse audit additions
| Candidate | Research task |
|---|---|
| [Rclone issue #6051](https://github.com/rclone/rclone/issues/6051) | Identify all linked CFAPI prototypes; verify current status, commits, licenses and actual implemented behavior |
| [Experimental Rclone branch](https://github.com/alan16742/rclone/tree/dev) | Verify identity and availability; audit hydration, pinning, eviction, bidirectional sync, persistence and pCloud compatibility; do not assume production readiness |
| [Windows Cloud Files API](https://learn.microsoft.com/en-us/windows/win32/cfapi/build-a-cloud-file-sync-engine) | Validate sync root registration, callbacks, offline hydrated access, pin states, drive letter compatibility and provider lifecycle |
| [CloudMirror](https://github.com/microsoft/Windows-classic-samples/tree/main/Samples/CloudMirror) | Reference for callbacks and placeholders; sample is not a complete sync engine |
| [Nextcloud Desktop](https://github.com/nextcloud/desktop), [ownCloud Desktop](https://github.com/owncloud/client) | Audit Windows VFS and selective sync code, licensing and provider coupling; prefer reusable modules over wholesale port |
| Rclone VFS / WinFsp | Retain as cloud-only fallback; do not claim cache equals durable offline mirror |

Compare existing complete clients, thin adapters, maintained forks and new code. Record exact source paths, build results, missing features, license compatibility, upstream divergence and estimated maintenance. Prefer a single proven synchronization authority per remote subtree. Do not combine CFAPI and Bisync on the same placeholder tree without proof: ordinary scanning can hydrate placeholders or misinterpret metadata. Never treat unhydrated placeholders as empty files.

### Namespace, folder pairs and coordination
Use a stable native root where feasible; validate CFAPI support on selected volumes, drive aliases, elevated apps and service sessions. Do not promise arbitrary external folders can be transparently projected into the same root. Prefer one physical copy when supported safely; otherwise expose explicit duplicate storage or reject overlapping writable mappings. Canonicalize paths, volume IDs, case, junctions/reparse points and remote IDs before detecting overlap. Never traverse arbitrary reparse points or create recursive sync loops. Test external folder moves and disk replacement. A separate folder pair must not compete with the hybrid engine for ownership of the same remote subtree on a device. Cross-device concurrency remains a separate problem; test conditional writes and conflict preservation rather than assuming a local lock protects other PCs.

Persist device-local policy overrides, desired and observed hydration state, stable remote identity, sync baseline, pending operations and recovery state using existing engine stores where possible. Avoid a second authoritative database. Use remote events as hints, reconcile after gaps, debounce local events, and preserve both versions on ambiguous concurrent edits. Hydration requests should take priority over background transfers; enforce bounded concurrency and backoff. Offline unhydrated reads should fail clearly, not hang indefinitely or return fabricated content. Fully hydrated files must remain readable/writable with provider stopped; prove this experimentally before promising it. No custom kernel driver by default.

### Additional research gates and acceptance tests
- H01: Audit CFAPI prototypes and existing clients; select reuse/extend/fork/build with evidence. If none pass, propose smallest safe adapter and disclose schedule impact.
- H02: Prototype full mirror, hybrid and on-demand under one stable path per device; test reboot, logoff, elevation, provider kill, offline access and reconnect. Do not silently swap live drive mappings.
- H03: Pin nested folders, override descendants, create new remote files, rename/move pinned folders, unpin and evict. Verify cloud hashes and no deletion propagation from policy changes.
- H04: Test arbitrary folder pairs outside the root, overlapping paths, aliases, duplicate storage, external disk removal and root replacement. Reject unsafe configurations before writes.
- H05: Five-device scenario: full mirror, two selective hybrid profiles, on-demand device and independent folder-pair device. Concurrent edits, offline changes, renames, deletes and reconnects; verify convergence, conflict preservation and independent policies.
- H06: Kill provider during hydration, upload, eviction and policy transition; test low disk, partial files, token revocation, remote event gaps and database recovery. No dirty data loss or false offline-ready status.
- H07: Adopt existing local files into candidate root without unnecessary retransfers; verify checksums, placeholder metadata and rollback. Benchmark bulk ZIP, photo scanning and random reads against native NTFS; confirm hydrated reads do not fetch remote bytes.
- H08: Measure Explorer notification frequency, scroll resets, background resources, cache eviction and sync latency; validate optional status overlays and no mandatory shell extension beyond required native integration.

Phase 0 must run H01–H04 proofs alongside authentication and recovery research; phase 2 implements selected storage backend; phase 3 validates folder pairs and H05–H06; phase 5 completes H07–H08 and soak tests. No production pilot until critical data safety gates pass. If a feature is technically blocked, record the blocker and obtain owner approval before changing scope.

## 20. Phase 0 outcome (2026-12-11)

Phase 0 findings and proposed decisions are recorded in `docs/research/00-phase0-summary.md` and `docs/adr/0001`–`0010`; they are proposals pending owner review. Corrections to Section 3: `rclone/rclone-tray` does not exist; `rclone-webui-react` is archived; RcloneBrowser is unmaintained since 2024; Orbit exists (Apache-2.0, created 2026-10) but lacks CFAPI/bisync/pCloud workflows. Rust/Tauri is not selected for the agent: ADR-0001 proposes Go to share the toolchain of the forked `rclone ondemand` CFAPI engine (ADR-0003). Section 19's CFAPI candidate is proposed as the single per-device namespace engine (ADR-0002), with Bisync limited to independent folder pairs (ADR-0004).

# Phase 0 summary: recommended architecture, blockers and next steps

## Recommendation
Build a **thin Go agent** that supervises three components:
- **Upstream rclone** (REUSE) for pCloud transport and for `bisync` folder pairs.
- A **hardened fork of the experimental `rclone ondemand` CFAPI engine** (FORK). It owns
  a single CFAPI sync root per device. Full mirror, hybrid and on-demand are per-device
  pin policies inside that one namespace, which is exposed at a stable drive letter
  through an alias.
- An optional `rclone mount` + WinFsp mode for cloud-only access.

No existing client covers enough of the requirements to adopt as a base. The fork is the
largest reusable piece, and our proofs show it working. It needs safety patches before
it touches real data.

## Research question status

| ID | Question | Status | Evidence |
|---|---|---|---|
| R01 / H01 | Best base / CFAPI reuse | **Answered (proposed)** | Audit + matrix; ADR-0001/0003 |
| R02 | Auth persistence | Partly: source-level only; **live test blocked** | `02-pcloud…` |
| R03 | Dirty VFS cache survives kill | **Blocked** (WinFsp needs admin) | — |
| R04 | Service vs user agent | Answered: CFAPI needs a per-user interactive session | ADR-0006 |
| R05 / H05 | Multi-device races | Partly: local 5-device matrix done; **stale-listing loss found** | `04-bisync…` |
| R06 | Conditional writes / revisions | Docs: no conditional writes; **sandbox test blocked** | `02-pcloud…` |
| R07 | Diff cursor / notifications | Source: no persisted cursor, gaps exist; events are hints only | `02-pcloud…` |
| R08 | Explorer flashing | Baseline captured (CBFS removable exFAT); **trace pending** | `05-official…` |
| R09 / H07 | Adopt without retransfer | Partly: bisync adoption fine with identical mtimes; CFAPI in-place adoption **unproven** | ADR-0010 |
| R10 | Resource use | Partly: engine idle ~0.06 CPU-s/20 s, 50 MB; official client ~34–37% of a core | test results |
| R11 | Locked files / USN | Deferred (scheduled reconcile is adequate for V1) | — |
| R12 | Upgrades | Deferred to Phase 6 | — |
| R13 | Shared bandwidth / stats | Deferred to Phase 2 | — |
| R14 | Credential and IPC security | Design: ADR-0005/0009; tests in Phase 1 | — |
| R15 | Trash, versions, rate limits | **Sandbox blocked** | — |
| H02 | Stable path | Partly: drive root not allowed; alias works; reboot/elevation pending | `03-cfapi…` |
| H03 | Pin/unpin/evict | Proven on fixtures | test results |
| H04 | Folder pair overlap | Designed (ADR-0004); implementation Phase 3 | — |
| H06 | Kill during hydration and eviction | Partly: kill/restart proven; **root-loss and mass-delete safety failures found** | `03-cfapi…` |

## Critical findings
1. **`rclone ondemand` fork:** when the remote root went missing or empty, it deleted
   all local pinned files. A 40/50 local mass delete reached the cloud. Root cause is in
   `remote.go`, where ErrorDirNotFound becomes an empty listing, and the engine has no
   deletion guard. Small, testable patches fix it (ADR-0003).
2. **rclone bisync:** a stale-listing race between two devices silently lost an edit in
   10 of 10 trials. Locks are local to each device, and `--backup-dir2` doesn't help.
   pCloud revisions are the likely safety net, but that is unverified (R06).
3. **bisync:** `.partial` temp files from an interrupted transfer spread to every device.
   Its listing names break MAX_PATH on deep paths.
4. **CFAPI:** a sync root can't be a drive root. `P:\` needs an alias to a folder
   (proven working).
5. **CFAPI:** pinned files stay readable and writable with the provider killed (proven).
   Unhydrated reads fail fast instead of hanging.
6. **Official client:** uses a commercial CBFS virtual "removable exFAT" drive. Observed
   CPU was about 34–37% of one core, against about 0.3% for the CFAPI proof provider.

## Blockers needing the owner
1. **Authorization for live tests** (R02, R06, R07, R10, R15): a separate free pCloud
   test account (preferred) or a dedicated sandbox folder, plus its region. You run
   `rclone config` and authorize in the browser yourself. No production data is written.
   A read-only ListR of the real library is a separate permission.
2. **Admin approval** to install WinFsp and Process Monitor, preferably in a VM
   (R03, R08, cloud-only mode).
3. **Decisions:** (a) whether pinned CFAPI files are acceptable as the "full mirror"
   (ADR-0002); (b) whether to own the AI-written `ondemand` fork (ADR-0003); (c) whether
   it's acceptable that the main namespace has no logged-out sync in V1 (ADR-0006);
   (d) keeping `P:`; (e) personal or public distribution (affects WinFsp bundling and
   the project license).
4. **Inventory:** where the 680 GB physically lives today, the existing sync pairs per
   PC, the region, and the number and Windows versions of the PCs.

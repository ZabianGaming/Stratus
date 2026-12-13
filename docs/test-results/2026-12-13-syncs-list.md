# 2026-12-13: Syncs list, Pause/Resume, Stop, drive letters (ADR-0014)

Branch `syncs-list`. Local machine, fixtures only (temporary folders and an rclone `alias`
remote on disk); no pCloud account, sandbox or production data was touched.

## Unregistering a stopped Cloud Files folder (real CFAPI)
Question: what does Windows do with placeholders when a sync root is unregistered while its
engine is stopped? Upstream's test double claimed downloaded files become ordinary files and
cloud-only placeholders vanish; nothing in this project had verified it.

Exploratory run (engine `v1.76.1-pcs.12`), remote with `hyd.txt`, `cloud.txt`, `sub/deep.txt`;
`hyd.txt` opened (downloaded), engine stopped, then `ondemand unregister --force`:

| Item | Before (attributes) | After |
|---|---|---|
| `hyd.txt` (downloaded) | `0x20` | kept, `0x20`, content intact, no reparse point |
| `cloud.txt` (cloud only) | `0x400020` (recall on data access) | removed |
| `sub/deep.txt` (cloud only) | `0x400020` | removed |
| `sub` (folder) | `0x10` | kept |
| remote | — | unchanged |

Confirmed. The repeatable test is
`internal/ondemand/TestStoppedRootDetachKeepsDownloadsAndRemovesPlaceholders` (two
downloaded files, two cloud-only files, one nested; checks content, attributes, removal,
untouched remote and removed engine state). A planned fork `--detach` option was therefore
not needed. The agent only runs this after the live engine reported nothing pending.

## Fork P-10 found by the agent e2e test
With every root running behind the write gate, `cmd/pcs-agent/TestAgentRunsOndemandRoot`
timed out at "approved deletes applied": the closed-gate pass used the approval up and the
open-gate pass held the deletions again. Engine regression test
`TestApprovedDeletesWaitForGateAndStillApply` fails before the fix and passes after; the
agent e2e test passes with the fixed engine.

## Checks
- `bash scripts/check.sh`: see the commit that adds this file (all pass).
- Dashboard: mocked status rendered in headless Edge (light and dark): Syncs list with
  paused mirror, running and paused Cloud Files folders; Add sync with the mirror option
  disabled because one exists.

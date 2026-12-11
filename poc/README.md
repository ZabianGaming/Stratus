# Disposable proofs of concept

These scripts use local fixtures only. A local directory stands in for pCloud. They make
no network calls and need no credentials. They are not production code. Fixtures go in
`.poc-fixtures/` (git-ignored). Use short base paths, because bisync breaks on long
workdir paths.

| Script | Proves | Needs |
|---|---|---|
| `bisync_multidevice.py` | Five-device adoption, conflicts, delete vs edit, rename vs edit, simultaneous runs, mass-delete guard, missing/empty root, kill mid-transfer | rclone v1.76.1 |
| `bisync_race.py` | Repeated two-device race; `slow` forces a stale-listing interleave; `backup` adds `--backup-dir2` | rclone v1.76.1 |
| `cfapi_ondemand.ps1` | CFAPI placeholders, hydration, recursive pin, provider-dead access, offline reconcile, eviction, conflict, idle resources, unregister | fork `rclone ondemand` |
| `cfapi_offline_repro.ps1` | Focused repro of offline edits and conflicts across provider restarts | fork |
| `cfapi_driveletter.ps1` | Sync root at a `subst` drive root (fails) and folder root through a `subst` alias (works) | fork |
| `cfapi_delete_safety.ps1` | Missing or empty remote root, and local mass deletion (both currently unsafe) | fork |

Build the fork (Go 1.26+):
```bash
git clone --depth 1 -b dev https://github.com/alan16742/rclone && cd rclone
git checkout 0f02a321c44e3b2472f596207252ce6f13c269e0   # if history is available
CGO_ENABLED=0 go build -o rclone-ondemand.exe .
```
CFAPI scripts unregister their sync roots at the end. If a run is interrupted, clean up with
`rclone-ondemand.exe ondemand unregister <root> --state-dir <state> --force`.

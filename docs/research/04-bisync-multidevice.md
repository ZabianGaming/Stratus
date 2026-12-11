# rclone bisync: multi-device behavior (local fixtures)

rclone v1.76.1 (SHA256 `dd427474…c1dfa8`). One local directory acts as the cloud, and
five directories act as five PCs, each with its own `--workdir`. Flags:
`--compare size,modtime,checksum --resilient --recover --max-lock 2m
--conflict-resolve none --conflict-loser num --create-empty-src-dirs --check-access
--max-delete 50`. Scripts: `poc/bisync_multidevice.py`, `poc/bisync_race.py`.

| Scenario | Result |
|---|---|
| Adoption: 5 devices with identical copies, `--resync` | ✅ all succeed, no content changes |
| S1 same file edited on two devices, sequential runs | ✅ both kept (`.conflict1`, `.conflict2`), all 5 converge |
| S2 delete on one device vs edit on another | ✅ the edit survives everywhere |
| S3 rename vs edit | ✅ no loss. Both the renamed file and the edited original exist (duplicate, not loss) |
| S4 two devices run **simultaneously**, conflicting edits | ✗ one run lost a version (1 of 32 tracked versions) |
| Race, 20 trials, near-simultaneous start | ✅ 0/20 losses (conflicts preserved) |
| Race, **deterministic stale-listing interleave** (`slow`) | ✗ **10/10 trials silently lost an edit, with no conflict copy** |
| Race `slow` + `--backup-dir2` | ✗ 5/5 still lost. The backup dir holds the *base* version, not the overwritten edit |
| S5 ransomware-like delete of 60% | ✅ aborted: "Safety abort: too many deletes (>50%)" |
| S6 local root missing | ✅ aborted ("directory not found"), retryable |
| S6 local root present but empty | ✅ aborted ("Empty current Path1 listing") |
| S7 bisync killed mid-upload | ◐ the lock file blocks reruns until `--max-lock` (2 min) expires, then `--recover` succeeds. **But the `.partial` temp file was synced to every device and the cloud as a real file.** |

## Findings that change the design

1. **Bisync has no cross-device lock.** Lock files live in the local workdir. When
   device B uploads between device A's listing and A's transfer, A overwrites B's edit
   with no conflict. On pCloud the overwritten version *should* survive as a revision
   (unverified, R06). That makes it recoverable, but not visibly. Required mitigations:
   short, frequent runs for folder pairs; a remote lease for pairs that several devices
   write (R06: `createfolder` atomicity); and documented single-writer guidance.
2. **`.partial` temp files must be filtered** (`--exclude "*.partial"` plus a
   distinctive `--partial-suffix`). Otherwise a crash mid-transfer spreads garbage.
3. **MAX_PATH:** bisync names its listing files by concatenating both full paths.
   Deep roots failed with "The filename, directory name, or volume label syntax is
   incorrect". Mitigation: point bisync at short `alias` remotes (`pair01:`) and keep
   the workdir short. Verify in Phase 3.
4. **Adoption with differing mtimes:** identical content with different mtimes on
   two devices makes later devices abort with "all files were changed". Initial
   adoption should compare `size,checksum` (SHA1 on pCloud), not modtime.
5. Lock recovery after a crash takes up to `--max-lock`. The supervisor must not
   delete lock files itself unless it has proven that no bisync process for that pair
   is alive (a Job Object provides that proof).
6. Bisync lists both full trees on every run. That is fine for folder pairs. For the
   680 GB main namespace it costs a full ListR plus a local walk each run, which is
   one reason the CFAPI engine (event hints plus incremental passes) owns the main
   namespace (ADR-0002).

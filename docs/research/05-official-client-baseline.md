# Official pCloud client baseline (this PC)

Observed read-only on 2026-12-11. Tokens and configuration were not opened.

| Item | Observation |
|---|---|
| Version | pCloud Drive 5.2.8.0 (`C:\Program Files\pCloud Drive`) |
| Stack | .NET (WPF, `coreclr`), WebView2, Bugsnag crash reporting (`Bugsnag.dll`), log4net |
| Filesystem layer | **CBFS Connect 2020** (`cbfsconnect20.dll` 20.0.0.8348), a commercial user-mode filesystem driver from Callback Technologies |
| Drive | `P:`: label "pCloud Drive", **exFAT**, DriveType **Removable**, 2048 GB (virtual) |
| Shell integration | `ContextMenuHandler.dll` / `ContextMenuHandler64.dll` (Explorer extension) |
| Sync library | `pSyncLib.dll` 5.2.8.0 |
| CFAPI sync roots registered | none found under `HKLM\…\SyncRootManager` |
| Resources (process up 2.0 h) | 335 MB working set, 321 MB private, 59 threads, 1401 handles |
| CPU | 2709 CPU-s over 2.0 h = **~37% of one core on average**. 30 s sample: 10.3 CPU-s (~34% of one core). Whether it was syncing at the time is unknown. |
| Hardware | i7-13700F (24 logical CPUs), C: 930 GB NTFS (70 GB free), D: 1841 GB NTFS "Data" (458 GB free) |

## Hypotheses (not proven, R08)

- Explorer flashing and scroll resets may come from the CBFS virtual drive sending
  directory-change notifications for a "removable exFAT" volume while the cache
  refreshes. Explorer treats removable volumes differently (for example, AutoPlay and
  thumbnail behavior). Check with Process Monitor / ETW traces of
  `FindFirstChangeNotification` traffic on `P:` against a CFAPI root on NTFS.
- The CPU cost may come from its sync or indexing loop. Compare the idle CPU of the
  CFAPI provider (measured ~0.003 CPU-s/s) under equal dataset sizes.

## Owner inventory still needed

- Account region (US/EU), plan, trash/revision retention.
- Where the ~680 GB exists today: only in the cloud, in the official client's cache,
  or in "Sync" folder pairs on local disk? Which local paths?
- Which official sync folder pairs exist on each of the 4–5 PCs?
- Does any application or shortcut depend on `P:\…` paths?

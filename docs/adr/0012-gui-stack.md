# ADR-0012: GUI stack (tray and dashboard)

Status: **Accepted (Phase 4, 2026-12-11)**.

## Context
The UI must show accurate status (connected, syncing, offline, recovering, degraded,
attention), let the owner review deletions, first syncs and conflicts, run setup, and
never affect syncing when closed. It should be light at idle, need no C toolchain (ADR-0011),
and follow the owner's UI preferences: compact, readable, neutral/navy surfaces with a
restrained purple accent, light/dark themes, no decorative elements.

## Options
| Option | Notes |
|---|---|
| **fyne.io/systray + jchv/go-webview2, HTML/CSS/JS embedded** | Pure Go (no cgo), Apache-2.0 / MIT / ISC; WebView2 is part of Windows 10/11; one small HTML file; 6.5 MB exe. |
| Wails v2 | Same WebView2 base but adds a Node build chain and framework; more than needed. |
| Fyne widgets | Pure-Go rendering, but not native-looking and heavier at idle (OpenGL). |
| lxn/walk (Win32) | Native, but unmaintained. |

## Decision
- `pcs-tray.exe`: tray icon (systray) polls the agent every 5 s; icon colour follows
  `summary.state`; menu: status line and first reason, Open dashboard, Review what needs
  attention, Start sync agent (when down), open each drive/folder, Quit Stratus (stops
  syncing until the next sign-in or launch; ADR-0015). Registered as its own logon task by `pcs-agent task install`.
- `pcs-tray window [tab]`: dashboard in **its own process**, so closing it frees WebView2
  completely. Single instance per user (a second launch focuses the window).
- The page is one embedded HTML file. Its only bridges: `pcsCall(method, json)` limited to
  an allow-list of agent pipe methods, `pcsOpen(path)` limited to synced folders, their
  drive letters and the diagnostics folder, and `pcsOpenWeb(url)` limited to pCloud's site
  and rclone's local sign-in link. No remote content is loaded.
- Agent additions for the UI: health summary, conflicts list/resolve (Recycle Bin), redacted
  diagnostics bundle, drive inventory (P: listed but never inspected or suggested), settings
  get/check/save (save keeps `settings.json.bak` and restarts the core via a clean-restart
  exit code that never trips the breaker), sign-in (`rclone authorize pcloud` with the
  browser link handed to the dashboard; token stored encrypted, merged into the config) and
  explicit, confirmed sign-out.

## Consequences
- WebView2 costs memory only while the dashboard is open.
- Folder policies (keep / online-only / exclude) are edited in the advanced settings editor
  for now; a dedicated editor is backlog.
- Previous versions: pCloud revisions are not readable by apps (ADR-0008), so the UI offers
  conflict copies, backup-mode copies and a link to pCloud's web history and trash.

# Dependency inventory

Binaries live outside Git (see `.gitignore`). Go module hashes are pinned in `go.sum`.

## Agent (Phase 1, linked into `pcs-agent.exe`)
| Module | Version | License | Use |
|---|---|---|---|
| golang.org/x/sys | v0.51.0 | BSD-3-Clause | DPAPI, ACLs, job objects, MoveFileEx, mutex |
| golang.org/x/crypto | v0.61.0 | BSD-3-Clause | `nacl/secretbox` for the rclone config format (v0.61.0 clears advisory GO-2026-5932, which affected only the unused `openpgp` package) |
| github.com/Microsoft/go-winio | v0.6.4 | MIT | named pipes |
| go.etcd.io/bbolt | v1.5.1 | MIT | state store (ADR-0011) |
| fyne.io/systray | v1.12.2 | Apache-2.0 | tray icon (pcs-tray) |
| github.com/jchv/go-webview2 | v0.0.0-20260205173254-56598839c808 | MIT | dashboard window |
| github.com/jchv/go-winloader | v0.0.0-20250406163304-c1995be93bd1 | ISC | WebView2 loader (pure Go) |
| golang.org/x/vuln (govulncheck, tool only) | v1.10.0 | BSD-3-Clause | CI scan |
| github.com/tc-hib/go-winres (build tool only, not shipped) | v0.3.3 (`h1:DQ50qlvDVhqrDOY0svTxZFZWfKWtZtfnXXHPCw6lqh0=`, pinned in `packaging/dependencies.json`) | 0BSD | icon and version resources for `Stratus.exe`, `pcs-tray.exe` and Setup (`scripts/winres.sh`) |

## Engines (Phase 2)
| Component | Version / ref | License | Use |
|---|---|---|---|
| rclone source | tag v1.76.1, commit `90b51bb9bccc1df9ab0edb9524b30345315ab00b` (shallow clone in `.tools/`) | MIT | base for pcs-rclone |
| pcs-rclone | v1.76.1 + `fork/ondemand` (import of `alan16742/rclone@0f02a321`, patches P-01…) built by `fork/build.sh`; SHA-256 printed per build | MIT | CFAPI engine |
| rclone (official binary) | v1.76.1 (checksum below) | MIT | bisync, mount |

Release builds read these pins from `packaging/dependencies.json` (rclone URL and SHA-256,
source tag and commit, Go version) and refuse a mismatching download; see ADR-0013 for how
versions change (dependency canary, continuity test, release-only rollout).

## Phase 0 proofs and engines

| Dependency | Version / ref | Source | SHA256 | License | Use |
|---|---|---|---|---|---|
| rclone | v1.76.1 | https://downloads.rclone.org/v1.76.1/rclone-v1.76.1-windows-amd64.zip | `dd427474e0cdb8bf1461c742340c893f153ec7bede92e5c1c80659248ec1dfa8` (matches the official SHA256SUMS) | MIT | bisync, backend, mount |
| rclone fork (ondemand) | `alan16742/rclone@0f02a321c44e3b2472f596207252ce6f13c269e0` | GitHub, branch `dev` | built locally (not reproducible yet; unstripped 121 MB) | MIT | CFAPI engine proof |
| Go toolchain | go1.27.5 windows-amd64 | https://go.dev/dl/ | `d32fac0b088b92c35df5c230fd5e8a71f3b68c5196c5c53dd349cbcb989e1847` (matches go.dev JSON) | BSD-3-Clause | builds |
| WinFsp | v2.2 (2026-11-19) | github.com/winfsp/winfsp releases | not downloaded | GPLv3 + FLOSS exception | optional cloud-only mount (needs admin) |
| Python | 3.13.3 (pre-installed) | — | — | PSF | proof harness only |

Notes:
- The WinFsp FLOSS exception covers redistributing the *unmodified* installer only,
  and only by software under an OSI/FSF license. If this project ships privately or
  under a non-OSI license, have the user install WinFsp from upstream instead of
  bundling it.
- The fork branch carries unrelated commits (`baidudrive`, `chunkstore`). Our fork
  should rebase only the `ondemand` commit onto an upstream release tag.

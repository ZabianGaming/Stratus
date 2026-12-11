# pCloud API and the rclone pCloud backend

Sources: `backend/pcloud/pcloud.go` at rclone v1.76.1 / master `ef60470c`, and
docs.pcloud.com (diff, uploadfile, renamefile, copyfile, listrevisions, checksumfile,
oauth2_token, authorize, authentication, errors). Fetched 2026-12-11. **No live account
tests have been run yet.**

## Authentication and region

- OAuth2 runs through rclone's `oauthutil`. The callback's `hostname` (`api.pcloud.com`
  for US, `eapi.pcloud.com` for EU) is validated against `*.pcloud.com` and saved in
  the remote config. A config with the wrong region fails until the hostname is corrected.
- Security fixes in Sept 2026 (GHSA-hvpr-p4pv-4f46): the OAuth state is now required,
  and the callback host is restricted. **Pin ≥ v1.76.x.**
- pCloud documents no expiry or refresh token for OAuth bearer tokens. The separate
  login-token mechanism (`authexpire`, `authinactiveexpire`) does expire. Treat the
  token as long-lived but revocable (R02).
- Retry mapping (`shouldRetry`): 4xxx (rate limit) and 5xxx (internal) errors are
  retried. Error 1101 is permanent. HTTP 401 with `expired_token` is retried.
  1000 ("Log in required") and 2000 ("Log in failed") are *not* retried and surface
  as errors. The agent must check them with an independent lightweight call
  (`rclone about`) before it declares `authorization-required`. It never deletes
  the token on its own.
- Importing the official client's token: not attempted. The official client keeps its
  own session, and reusing it isn't a supported path. Plan: authorize rclone once per device.

## Change notification (`ChangeNotify`)

- Implemented as `/diff` long-poll (`block=1`, 90 s timeout).
- Limitations found in the source:
  1. **No persisted cursor.** Each process starts with `last=0`, so events that happen
     while no process is running are invisible. A full reconcile after every start is
     mandatory.
  2. An API error (`result != 0`) resets `diffid` to 0, which leaves a silent gap.
     A full reconcile must follow.
  3. Paths are resolved through `dirCache`. Changes under folders the process has not
     listed yet are dropped.
  4. pCloud has no move/rename event type. A move appears as the *new* location only.
  5. pCloud may compact diff history older than 6 months, dropping delete/create pairs.
- Conclusion: events are hints only. Periodic full reconciliation stays mandatory,
  which matches the design document.

## Hashes

- US: MD5 + SHA1. EU: SHA1 + SHA256. **SHA1 is the only hash common to both regions.**
- Adoption without retransfer (R09/H07) can compare by size + SHA1. That means reading
  the 680 GB locally once to hash it, but it downloads nothing.

## Write semantics relevant to multi-device safety (R06)

| Operation | Conditional option | Behavior |
|---|---|---|
| `uploadfile` | none (`renameifexists` only renames the *new* file) | Same-name upload overwrites. The **old content is kept as a revision**. |
| `renamefile` | none | Replaces an existing destination atomically and merges revisions. |
| `copyfile` | `noover` | Refuses to overwrite and returns 2004 "already exists". |
| `createfolder` | (by definition) | Returns 2004 if the folder exists. A candidate atomic test-and-set for a lease. **Unverified.** |
| `listrevisions` | — | Returns revision id, size, hash and created time. **Retention is not documented.** |

- There are **no hash- or revision-conditional writes**. Any engine has a
  check-then-write window. The overwritten version should survive as a pCloud
  revision. **Must be proven against a sandbox (R06/R15) before we rely on it.**
- `file_open` flags (`O_EXCL`) could not be confirmed from the docs. Open question.

## Live answers (2026-12-11, sandbox)
See `docs/test-results/2026-12-11-phase0-live.md`. Region: US. `createfolder` is atomic (25/25). `listrevisions` is refused for OAuth tokens (1000). A wrong-region host returns 2094, the same as an invalid token. `/diff` latency is 0.13 s. Abusive request patterns trigger a temporary IP block (about 3 min). Uploads stalled intermittently on this connection.

## Original open questions

1. R02: Does the token survive restarts and crashes? What do a revoked token and a
   wrong region return exactly (error codes)?
2. R06: Is `createfolder` atomic under concurrent creation from two clients? Is an
   overwritten upload recoverable from `listrevisions`, and how many revisions are kept?
3. R07: Measured `/diff` latency. Behavior of `ChangeNotify` after a disconnect.
4. R15: Trash retention for the owner's plan. Rate-limit thresholds (4000-series
   frequency) during a full ListR of the 680 GB tree.
5. R10: Throughput and ListR duration for the real tree size (read-only listing).

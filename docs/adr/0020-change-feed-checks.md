# ADR-0020: Change-feed checks: syncs run when something changed, full check every 6 hours

Status: **Accepted 2026-12-15 (owner request; owner chose 6 hours); released in v0.2.0.**
Amends ADR-0004 (pair scheduling) and the "periodic full reconciliation"
rule only in its period: reconciliation stays mandatory.

## Context
Every folder pair and full mirror runs a full `rclone bisync` (or copy/sync) every 5
minutes. Each run downloads the complete remote listing of the pair's folder. For the
owner's 365 GB library (about 85k files) that is an estimated tens of MB per check, 288
checks a day, on each of 5 PCs: hundreds of GB a month (an estimate; the read-only timing
of the real library listing is still to be run, with the owner's approval). Changes made in
pCloud also wait up to 5 minutes.

pCloud has a change feed, `/diff`: with `diffid` and `block=1` the request waits until the
account changes and returns the events after that position (measured 0.13 s after an upload,
Phase 0 R07). rclone's pCloud backend uses it for `ChangeNotify`, but resolves each event
through the folders rclone itself has listed and drops the rest
(`docs/research/02-pcloud-and-rclone-backend.md`). A pair run is a separate rclone process,
so that cache is always empty here: rclone's feed cannot be reused. Known feed limits: no
persisted cursor across processes, an error resets the position (a gap), a move is reported
only at its new location, and old history may be compacted.

## Decision
- **One feed listener per pCloud remote per PC** (`internal/feed`), started with the pairs.
  It takes the current position (`diff?last=0`) before the first runs, then long-polls
  `diff?diffid=<pos>&block=1` (client timeout 90 s; a timeout is normal, not an error).
- **Events wake only the syncs they concern.** Each pair's pCloud folder is resolved to its
  folder ID (by name from the remote's `root_folder_id`). An event's item is placed by its
  `parentfolderid`, walking up a folder→parent map. The map is filled from the events
  themselves and, for unknown folders, by `listfolder` with `nofiles=1` (one cheap call per
  unknown folder, cached). An item is also mapped to its previous parent when the map knew
  it, so a move out of a pair wakes the pair it left as well as the one it entered. Events
  under the lease folder (`/.pcs`) are ignored, so taking turns never wakes syncs on other
  PCs. Account-level events (sharing, user info) are ignored.
- **At most one feed-triggered run per sync per minute.** Events arriving during a run, or
  within a minute of the last run, cause one more run when the minute is up.
- **Full check every 6 hours** (owner's choice) while the feed is healthy: every run is a
  full sync, so the timer only needs to ensure one at least every 6 hours. The local folder
  watcher keeps triggering runs for PC-side changes, as today.
- **Doubt means "check now".** Any feed error, a non-zero `result`, a position the server
  refuses, or a gap of more than 10 minutes between replies (sleep, network loss) wakes every
  sync of that remote, and the syncs fall back to the old interval (5 minutes, or the pair's
  `interval`) until the feed answers again. A failure to resolve a pair's folder keeps that
  pair on the old interval. Never "assume nothing changed".
- **Safety unchanged.** A run is still the same full bisync with every check (lease, delete
  thresholds, conflicts, low space). The feed only decides *when* a run starts, so a missed
  event can only delay a change until the next full check, never lose one.
- **What the owner sees:** each sync shows "Watching pCloud for changes" (feed healthy) or
  "Checking every 5 min" (feed unavailable), with the last and next check as today. Nothing
  to set up.
- The position is not persisted: every agent start runs each sync once anyway (a full
  check), which covers changes made while Stratus was not running.

## Consequences
- Idle syncs list pCloud 4 times a day instead of 288 (about 70 times less listing
  traffic); pCloud changes arrive within seconds (plus the 1-minute spacing under load).
- Uploads by this PC also come back through the feed: at most one extra quick run after a
  run that uploaded.
- A file moved out of a sync, which the feed had never reported before, reaches that sync
  only at its next full check (≤ 6 h): pCloud reports only the new location. The PC keeps
  its copy until then; nothing is lost.
- One more long-lived connection per remote per PC (one request at a time, paced; errors back
  off from 30 s to 5 min, so no burst traffic). A refused token (signed out, revoked) waits
  30 minutes between attempts: invalid-token traffic gets the IP blocked.
- Cloud Files folders are unchanged (they keep rclone's own feed and periodic full polls).

## Alternatives
- **Wake every sync on any account change:** simpler, but on a busy account (camera
  uploads, other people's folders) it brings back most of today's traffic. Rejected.
- **Reuse rclone's `ChangeNotify`** (an rclone process per remote that lists everything
  first): the listing it needs is the cost we are removing. Rejected.
- **24-hour full check:** more savings, but a missed change could wait a day. The owner chose
  6 hours.
- **Persist the position across restarts:** saves one full check per start, adds stale
  position handling. Not worth it now.

## Tests
`internal/feed` against the fake pCloud (`pcloudfake` gains `diff` with blocking, events
and forced errors): only the pairs containing an event are woken; nested folders resolved
through `listfolder`; a move out wakes the old pair; `/.pcs` ignored; duplicate events
coalesce; an error, a refused position and a long gap wake everything and report unhealthy;
recovery reports healthy. Agent: a feed wake runs the pair; spacing of one minute; healthy
feed → next full check in 6 h, unhealthy → 5 min. Sandbox live check (owner): a file
created in `/pCloud Sync Test` through the web reaches the PC within a minute. First live
run (v0.2.0, 2026-12-16, owner): no runs during an idle hour; a file deleted in pCloud
reached the PC within seconds (`docs/test-results/2026-12-16-change-feed-live.md`).

## Rollback
Remove the feed start in `startPairs`: pairs return to the fixed interval. No stored state
changes.

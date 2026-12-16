# 2026-12-16: Change-feed checks, first live run (ADR-0020)

Stratus v0.2.0 (installed release), the owner's own PC and pCloud account. Run and
observed by the owner; recorded from the owner's report. Not instrumented (no timings or
traffic counts were captured).

## Setup
The owner created a new full mirror of a test folder in pCloud and added files to it, then
watched the dashboard's Activity page.

## Observed
| Check | Expected (ADR-0020) | Result |
|---|---|---|
| Idle for about an hour, nothing changed | No sync runs (the old behavior ran one every 5 minutes) | **Pass:** no activity for the whole hour |
| A file deleted directly in pCloud (web) | The sync runs within seconds and removes the file on the PC | **Pass:** picked up "almost immediately"; the PC copy was deleted and Activity showed the run |

## Not covered by this run
- A file *created* or *changed* in pCloud (the delete event uses the same path, so it is
  expected to behave the same).
- The 6-hour full check (the run was shorter than 6 hours).
- Feed errors, sleep or lost connection (the fallback to the 5-minute timer).
- A move out of a sync, several PCs, and timing or traffic measurements (the read-only
  real-library timing still needs the owner's approval).

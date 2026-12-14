# ADR-0018: Several full mirrors on one PC

Status: **Proposed 2026-12-14 (owner request); next step for the tool, not implemented yet.**

## Context
ADR-0014 allows **at most one full mirror** per PC (the pair named `mirror`). The owner keeps
separate pCloud folders per person (their own, a parent's, a spouse's) and wants a full local
copy of more than one of them. With the limit, mirroring `/Drew` blocks mirroring `/Wife`.

The limit is not a safety rule. A full mirror is an ordinary two-way `rclone bisync` pair; the
limit only follows from the fixed name `mirror` and the dashboard treating "the" full mirror
specially. What protects data is the **no-overlap rule** (ADR-0004, ADR-0014), which stays.

Verified in the code (2026-12-14): `pairs.Validate` (`internal/pairs/config.go`) compares
every pair with every other pair and every Cloud Files root, in both directions, on the PC
(canonical paths) and in pCloud (case-insensitive, same or nested). An overlap refuses the
save (`uiapi.go`), and a hand-edited overlap marks both pairs `refused` so neither runs
(`pairs.go`). Example: with `/Drew/stuff1` mirrored, adding a mirror of `/Drew` is refused,
and the other way round; `TestValidatePairs` covers a nested remote (`Documents` vs
`Documents/Music`).

## Decision (proposed)
- Allow any number of full mirrors, as long as none overlaps another sync. `/Drew` and
  `/Wife` may both be mirrored; `/Drew` and `/Drew/stuff1` may not; a mirror of the whole
  account still excludes every other sync.
- Each new mirror gets a unique name from its pCloud folder (for example `mirror-Drew`). The
  existing `mirror` pair keeps its name and keeps working unchanged (no migration).
- Wizard: **Full mirror** stays selectable after the first one; the overlap check runs before
  saving and names the sync it collides with, with the fix ("stop that sync first; nothing is
  deleted").
- Syncs page: full mirrors and folder pairs are the same engine; show them as one kind with
  the mode, instead of singling out `mirror`.
- Disk-space fit check (ADR-0016): count every mirror that downloads to the same drive, not
  only the new one.
- Unchanged: one cloud-writing run at a time per account (lease, ADR-0008), so mirrors queue
  rather than run together; automatic first sync only after a clean preview (ADR-0015); never
  `--force` on its own; deletion thresholds pause for review; drive letter optional per mirror.

## Testing (planned)
- Unit: several mirror pairs validate; sibling mirrors accepted; nested and identical
  remotes refused in both orders (parent added after child, and child after parent); local
  folders nested or aliased refused; the legacy `mirror` name loads unchanged.
- UI: the wizard offers Full mirror again after one exists and shows the overlap refusal.
- Sandbox only (`/pCloud Sync Test`): two sibling mirrors run and converge; a third mirror of
  their parent is refused; stopping one child then allows the parent.

## Failure behavior and rollback
An overlap is refused before anything is saved or synced. Rollback: restore the one-mirror
check in the wizard; existing extra mirrors keep running as ordinary pairs (or are stopped
from the Syncs page without deleting anything).

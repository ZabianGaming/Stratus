package engine

// pcs fork patch P-03: fail-closed deletion safety.
//
// Every pass's planned actions go through guardActions before anything runs:
//  1. If the pass deletes anything, both roots must exist (a disconnected
//     volume or a vanished remote folder is never a deletion). With a
//     RootSentinel configured, remote-absence deletes also require the
//     sentinel file in the remote root, so a different or recreated empty
//     folder cannot wipe local data. Failure aborts the whole pass.
//  2. Per-direction thresholds: more than MaxDelete deletions, or more than
//     MaxDeletePercent of tracked entries (above a small floor), are held for
//     review. Non-delete actions still run. Held deletions stay pending until
//     ApproveDeletes covers them, once.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/rclone/rclone/cmd/ondemand/internal/remote"
	"github.com/rclone/rclone/cmd/ondemand/internal/replica"
	"github.com/rclone/rclone/fs"
)

// ErrRootUnavailable means a sync root (local or remote) is missing, unreadable
// or lacks its sentinel; the pass is aborted without changes.
var ErrRootUnavailable = remote.ErrRootUnavailable

const (
	DefaultMaxDelete        = 100
	DefaultMaxDeletePercent = 20
	deleteFloor             = 10 // percentage rule ignores passes with this many deletes or fewer
)

// DeletesBlocked describes deletions held back for review.
type DeletesBlocked struct {
	Local  int    `json:"local"`  // local deletions (driven by remote absence)
	Remote int    `json:"remote"` // remote deletions (driven by local absence)
	Reason string `json:"reason"`
}

type deleteApproval struct {
	mu            sync.Mutex
	local, remote int
	set           bool
}

// ApproveDeletes allows the next pass to apply up to local/remote deletions,
// once. A pass that wants more than approved stays held.
func (e *Engine) ApproveDeletes(local, remote int) {
	e.approval.mu.Lock()
	e.approval.local, e.approval.remote, e.approval.set = local, remote, true
	e.approval.mu.Unlock()
	fs.Logf(nil, "ondemand: deletion approval recorded (local %d, remote %d)", local, remote)
	e.queueRemoteChange("", true) // re-plan now with a full pass
}

// fullRetryKey schedules a full pass after one was aborted because a root was
// unavailable, with the engine's exponential backoff. Without it the aborted
// changes would wait for the next periodic full reconcile.
const fullRetryKey = "__pcs_full__"

func (e *Engine) noteRootUnavailable(err error) {
	if errors.Is(err, ErrRootUnavailable) {
		e.recordActionFailure(fullRetryKey, err)
	}
}

// takeDueFullRetry consumes a due full-pass retry.
func (e *Engine) takeDueFullRetry(now time.Time) bool {
	e.retryMu.Lock()
	defer e.retryMu.Unlock()
	due, ok := e.retryAfter[fullRetryKey]
	if !ok || now.Before(due) {
		return false
	}
	delete(e.retryAfter, fullRetryKey)
	return true
}

// reservedName reports names that are never synced: rclone partial uploads,
// and the root sentinel.
func reservedName(sentinel string) func(string) bool {
	return func(rel string) bool {
		if strings.HasSuffix(strings.ToLower(path.Base(rel)), ".partial") {
			return true
		}
		return sentinel != "" && strings.EqualFold(rel, sentinel)
	}
}

func (e *Engine) checkRoots(ctx context.Context, needSentinel bool) error {
	if fi, err := os.Stat(e.cfg.LocalPath); err != nil || !fi.IsDir() {
		return fmt.Errorf("%w: local root %q is missing or not a directory", ErrRootUnavailable, e.cfg.LocalPath)
	}
	if e.cfg.RootSentinel != "" {
		// The sentinel lives in the remote root, so finding it also proves the
		// root exists, with one object lookup instead of a root listing.
		needSentinel = true
	} else {
		ok, err := e.remote.RootExists(ctx)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: remote root not found", ErrRootUnavailable)
		}
	}
	if needSentinel && e.cfg.RootSentinel != "" {
		ok, err := e.remote.FileExistsRaw(ctx, e.cfg.RootSentinel)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: remote root sentinel %q not found", ErrRootUnavailable, e.cfg.RootSentinel)
		}
	}
	return nil
}

func (e *Engine) exceeds(n, total int) bool {
	maxN, pct := e.cfg.MaxDelete, e.cfg.MaxDeletePercent
	if maxN <= 0 {
		maxN = DefaultMaxDelete
	}
	if pct <= 0 {
		pct = DefaultMaxDeletePercent
	}
	return n > maxN || (n > deleteFloor && n*100 > pct*total)
}

// guardActions returns the actions allowed to run and the held ones.
func (e *Engine) guardActions(ctx context.Context, actions []Action) (allowed, held []Action, err error) {
	return e.guardActionsGate(ctx, actions, e.writesAllowed())
}

// guardActionsGate is guardActions for a known write-gate state. pcs P-10: an
// approval is used up only by the pass that can apply it. While the gate holds
// remote writes, approved remote deletions wait at the gate instead, and the
// approval stays for the pass that runs once the gate opens. Before this, the
// closed-gate pass used the approval up and the next pass held the same
// deletions again, so an approval could never take effect.
func (e *Engine) guardActionsGate(ctx context.Context, actions []Action, gateOpen bool) (allowed, held []Action, err error) {
	var dl, dr int
	for _, a := range actions {
		if a.DeleteBase {
			continue // state-only bookkeeping
		}
		switch a.Kind {
		case ActionDeleteLocal:
			dl++
		case ActionDeleteRemote:
			dr++
		}
	}
	if dl == 0 && dr == 0 {
		return actions, nil, nil
	}
	if err := e.checkRoots(ctx, dl > 0); err != nil {
		return nil, nil, err
	}
	files, dirs, _ := e.store.Stats()
	total := files + dirs
	if !e.exceeds(dl, total) && !e.exceeds(dr, total) {
		e.status.setDeletesBlocked(nil)
		return actions, nil, nil
	}
	e.approval.mu.Lock()
	approved := e.approval.set && dl <= e.approval.local && dr <= e.approval.remote
	if approved && (dr == 0 || gateOpen) {
		e.approval.set = false
	}
	e.approval.mu.Unlock()
	if approved {
		fs.Logf(nil, "ondemand: applying approved deletions (local %d, remote %d)", dl, dr)
		e.status.setDeletesBlocked(nil)
		return actions, nil, nil
	}
	for _, a := range actions {
		if !a.DeleteBase && (a.Kind == ActionDeleteLocal || a.Kind == ActionDeleteRemote) {
			held = append(held, a)
		} else {
			allowed = append(allowed, a)
		}
	}
	reason := fmt.Sprintf("pass would delete %d local and %d remote entries of %d tracked", dl, dr, total)
	fs.Errorf(nil, "ondemand: deletions held for review: %s", reason)
	e.status.setDeletesBlocked(&DeletesBlocked{Local: dl, Remote: dr, Reason: reason})
	return allowed, held, nil
}

// streamAll lists the whole remote. A missing remote root is an error once
// anything is tracked (it must never read as "everything was deleted"). With
// an empty baseline nothing can be deleted, so a not-yet-created root (or a
// backend that reports an empty root as missing) is treated as empty.
func (e *Engine) streamAll(ctx context.Context, onConnect func(), fn func(remote.Entry) error) error {
	err := e.remote.StreamAll(ctx, onConnect, fn)
	if errors.Is(err, ErrRootUnavailable) {
		if files, dirs, serr := e.store.Stats(); serr == nil && files == 0 && dirs == 0 {
			return nil
		}
		e.noteRootUnavailable(err)
	}
	return err
}

// fullSyncInterval is the full-reconcile period used when the backend has
// change notifications (pcs P-04).
func (e *Engine) fullSyncInterval() time.Duration {
	if e.cfg.FullSyncInterval > 0 {
		return e.cfg.FullSyncInterval
	}
	return DefaultFullSyncInterval
}

// ErrPinned: freeing space never evicts pinned content (pcs P-06).
var ErrPinned = replica.ErrPinned

// pinnedOrUnderPinned reports whether rel or any ancestor folder is pinned.
// Used by user-facing "free space" paths only; explicit unpin and corrupt-data
// repair dehydrate through the platform directly.
func (e *Engine) pinnedOrUnderPinned(rel string) bool {
	return PinnedOrUnderPinned(e.platform, e.cfg.LocalPath, rel)
}

// PinnedOrUnderPinned is the platform-level form, for the offline `free` command.
func PinnedOrUnderPinned(plat replica.Platform, root, rel string) bool {
	for p := NormalizeRelPath(rel); p != "" && p != "."; p = path.Dir(p) {
		if st, err := plat.Stat(root, p); err == nil && st.Pin == replica.PinPinned {
			return true
		}
	}
	return false
}

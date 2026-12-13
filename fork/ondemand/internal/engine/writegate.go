package engine

// pcs P-08: cross-device write gate. Devices running folder pairs or the full
// mirror serialize their cloud writes with an account-wide lease (ADR-0008);
// rclone bisync must not see the cloud change between its listing and its
// writes. With Config.WriteGate the engine makes no remote change (upload,
// remote delete, remote move/mkdir) until the agent, holding that lease, opens
// the gate over rc. Local work (placeholders, hydration, local deletes) is
// never gated. Held writes are retried, never dropped, and reported in status
// as writes_waiting so the agent knows when to take the lease.

import (
	"errors"
	"fmt"
	"sync"

	"github.com/rclone/rclone/cmd/ondemand/internal/replica"
)

// ErrWritesGated means a remote write waits for the cross-device lease.
var ErrWritesGated = fmt.Errorf("%w: waiting for the cross-device lease", replica.ErrBusy)

type writeGate struct {
	mu   sync.Mutex
	open bool
}

// SetWriteGate opens or closes the gate. Opening queues a full pass so held
// writes go out at once.
func (e *Engine) SetWriteGate(open bool) error {
	if !e.cfg.WriteGate {
		return errors.New("ondemand: write gate not enabled (--write-gate)")
	}
	e.gate.mu.Lock()
	changed := e.gate.open != open
	e.gate.open = open
	e.gate.mu.Unlock()
	if e.status != nil {
		e.status.setWriteGate(gateState(open))
	}
	if open && changed {
		e.queueRemoteChange("", true)
	}
	return nil
}

func gateState(open bool) string {
	if open {
		return "open"
	}
	return "closed"
}

func (e *Engine) writesAllowed() bool {
	if !e.cfg.WriteGate {
		return true
	}
	e.gate.mu.Lock()
	defer e.gate.mu.Unlock()
	return e.gate.open
}

func writesRemote(a Action) bool {
	if a.DeleteBase {
		return false
	}
	switch a.Kind {
	case ActionUploadLocal, ActionDeleteRemote, ActionMoveRemote:
		return true
	}
	return false
}

// gateActions splits out remote writes while the gate is closed.
func (e *Engine) gateActions(actions []Action) (allowed, waiting []Action) {
	return e.splitGated(actions, e.writesAllowed())
}

// splitGated is gateActions for a gate state the caller already read, so the
// deletion guard and the gate decide on the same state (pcs P-10).
func (e *Engine) splitGated(actions []Action, open bool) (allowed, waiting []Action) {
	if open {
		if e.status != nil {
			e.status.setWritesWaiting(0)
		}
		return actions, nil
	}
	for _, a := range actions {
		if writesRemote(a) {
			waiting = append(waiting, a)
		} else {
			allowed = append(allowed, a)
		}
	}
	if e.status != nil {
		e.status.setWritesWaiting(len(waiting))
	}
	return allowed, waiting
}

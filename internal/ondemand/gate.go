package ondemand

import (
	"context"
	"fmt"
	"time"
)

// Held is a cross-device lease (internal/lease via internal/pairs).
type Held interface {
	Lost() <-chan struct{}
	Release(ctx context.Context) error
}

type gateTarget interface {
	Status(ctx context.Context) (Status, error)
	SetWriteGate(ctx context.Context, open bool) error
}

// GateController takes the account-wide lease whenever the engine has cloud
// writes waiting (fork P-08), opens the engine's write gate while holding it,
// and closes the gate before releasing it, so a Cloud Files root never writes
// the cloud while a full-mirror or folder-pair PC runs bisync (ADR-0008).
//
// Failure behavior: if the lease cannot be taken the writes simply keep
// waiting (local work and downloads continue). If the lease is lost, the gate
// is closed at once; at most the transfers already in flight finish. The gate
// is also closed after MaxHold so other PCs get their turn.
//
// Paused (ADR-0014): while it reports true the gate is never opened, and an
// open gate is closed within one poll, so the owner's changes stay on this PC.
type GateController struct {
	T            gateTarget
	Acquire      func(ctx context.Context) (Held, error)
	Paused       func() bool // optional
	Log          func(kind, detail string)
	Poll         time.Duration // default 5 s
	MaxHold      time.Duration // default 10 min
	AcquireLimit time.Duration // default 10 min per attempt
	DrainLimit   time.Duration // default 2 min: wait for in-flight transfers after closing
}

func (g *GateController) log(kind, detail string) {
	if g.Log != nil {
		g.Log(kind, detail)
	}
}

func (g *GateController) paused() bool { return g.Paused != nil && g.Paused() }

func dflt(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// Run loops until ctx ends.
func (g *GateController) Run(ctx context.Context) {
	poll := dflt(g.Poll, 5*time.Second)
	for sleep(ctx, poll) {
		st, err := g.T.Status(ctx)
		if err != nil || st.WriteGate == "" || st.WritesWaiting == 0 || g.paused() {
			continue // engine restarting, gate not enabled, nothing to write, or paused
		}
		g.turn(ctx, st.WritesWaiting)
	}
}

// turn holds the lease for one batch of writes.
func (g *GateController) turn(ctx context.Context, waiting int) {
	poll := dflt(g.Poll, 5*time.Second)
	actx, cancel := context.WithTimeout(ctx, dflt(g.AcquireLimit, 10*time.Minute))
	held, err := g.Acquire(actx)
	cancel()
	if err != nil {
		g.log("gate-lease-busy", err.Error())
		return
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := held.Release(rctx); err != nil {
			g.log("gate-release-failed", err.Error())
		}
	}()
	if err := g.T.SetWriteGate(ctx, true); err != nil {
		g.log("gate-open-failed", err.Error())
		return
	}
	g.log("gate-open", fmt.Sprintf("%d cloud write(s) waiting", waiting))
	why := g.hold(ctx, held, poll)
	// Close before releasing: no new write may start once the lease is gone.
	cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	cerr := g.T.SetWriteGate(cctx, false)
	cancel()
	if cerr != nil {
		g.log("gate-close-failed", cerr.Error()) // engine down: it restarts with the gate closed
	}
	g.drain(ctx, held, poll)
	g.log("gate-closed", why)
}

func (g *GateController) hold(ctx context.Context, held Held, poll time.Duration) string {
	deadline := time.Now().Add(dflt(g.MaxHold, 10*time.Minute))
	idle := 0
	for {
		select {
		case <-ctx.Done():
			return "agent stopping"
		case <-held.Lost():
			return "lease lost"
		case <-time.After(poll):
		}
		if time.Now().After(deadline) {
			return "turn limit reached"
		}
		if g.paused() {
			return "paused"
		}
		st, err := g.T.Status(ctx)
		if err != nil {
			return "engine not answering"
		}
		if st.WritesWaiting == 0 && st.PendingCount == 0 && len(st.Active) == 0 {
			if idle++; idle >= 2 {
				return "writes done"
			}
		} else {
			idle = 0
		}
	}
}

// drain waits for transfers that started before the gate closed.
func (g *GateController) drain(ctx context.Context, held Held, poll time.Duration) {
	deadline := time.Now().Add(dflt(g.DrainLimit, 2*time.Minute))
	for time.Now().Before(deadline) {
		st, err := g.T.Status(ctx)
		if err != nil || len(st.Active) == 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-held.Lost():
			return
		case <-time.After(poll):
		}
	}
}

// NoLease stands in for the cross-device lease when none is configured (one PC
// only): the gate then only serves Pause (ADR-0014) and opens as soon as
// writes wait.
func NoLease(context.Context) (Held, error) { return noLease{}, nil }

type noLease struct{}

func (noLease) Lost() <-chan struct{}         { return nil } // never lost
func (noLease) Release(context.Context) error { return nil }

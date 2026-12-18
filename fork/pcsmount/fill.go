//go:build windows

package pcsmount

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/rclone/rclone/backend/pcsindex"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/rc"
)

// Fork P-16 (ADR-0023): the background fill stores the start and end of every
// photo and video of the saved index in the header store, newest first, so a
// folder never opened before shows its details without downloads. It runs only
// while the drive serves no one (no read for fillIdle), at most fillRate
// requests a second, and stops when the store is full instead of evicting.

const (
	fillIdle      = 2 * time.Minute
	fillRest      = 10 * time.Minute // between passes: new photos come from the index
	fillIndexWait = 30 * time.Second // until the index is built
	fillFullPause = time.Hour
	fillRatePause = time.Hour // pCloud asked to slow down
	fillBackoff   = 2 * time.Second
	fillBackoffTo = 5 * time.Minute
)

var (
	fillOn   bool
	fillRate = 2.0 // requests per second

	// Test hooks.
	fillNow   = time.Now
	fillSleep = func(ctx context.Context, d time.Duration) bool {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		}
	}
)

// fillSource is the saved index (pcsindex.Fs).
type fillSource interface {
	NewestFiles(keep func(name string) bool) []fs.Object
}

// fillStats is the fill's progress, reported on rc pcs/headers.
type fillStats struct {
	mu sync.Mutex
	v  fillView
}

type fillView struct {
	Stored, Total int
	Bytes, Limit  int64
	Paused        string // "", "busy", "full", "rate-limited", "error"
	On            bool
}

func (s *fillStats) snapshot() fillView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.v
}

func (s *fillStats) set(f func(*fillView)) {
	s.mu.Lock()
	f(&s.v)
	s.mu.Unlock()
}

// entrySize is what an entry of a file of size takes in the store.
func entrySize(size int64) int64 {
	if size <= hdrWhole {
		return hdrMeta + size
	}
	return hdrMeta + hdrHead + hdrTail
}

func runFill(ctx context.Context, src fillSource, hs *headerStore, idle func() bool, rate float64, st *fillStats) {
	st.set(func(s *fillView) { s.On, s.Limit = true, hs.budget })
	var last time.Time
	wait := fillBackoff
	for ctx.Err() == nil {
		files := src.NewestFiles(headerType)
		if files == nil { // the index is not built yet
			if !fillSleep(ctx, fillIndexWait) {
				return
			}
			continue
		}
		stored := 0
		for _, o := range files {
			if id := idOf(o); id != "" && hs.Has(id, o.Size(), o.ModTime(ctx)) {
				stored++
			}
		}
		st.set(func(s *fillView) { s.Total, s.Stored, s.Bytes, s.Paused = len(files), stored, hs.Used(), "" })
		pause := fillRest
		for _, o := range files {
			id, size, mod := idOf(o), o.Size(), o.ModTime(ctx)
			if id == "" || hs.Has(id, size, mod) {
				continue
			}
			if hs.Used()+entrySize(size) > hs.budget-hs.budget/20 {
				st.set(func(s *fillView) { s.Paused = "full" })
				pause = fillFullPause
				break
			}
			for !idle() {
				st.set(func(s *fillView) { s.Paused = "busy" })
				if !fillSleep(ctx, 5*time.Second) {
					return
				}
			}
			reqs := 3.0 // a download link, the start and the end
			if size <= hdrWhole {
				reqs = 2
			}
			if !last.IsZero() {
				if d := last.Add(time.Duration(reqs / rate * float64(time.Second))).Sub(fillNow()); d > 0 && !fillSleep(ctx, d) {
					return
				}
			}
			last = fillNow()
			err := hs.Fill(ctx, o, id, size, mod)
			switch {
			case err == nil:
				wait = fillBackoff
				st.set(func(s *fillView) { s.Stored++; s.Bytes, s.Paused = hs.Used(), "" })
				continue
			case ctx.Err() != nil:
				return
			case errors.Is(err, pcsindex.ErrRateLimited):
				st.set(func(s *fillView) { s.Paused = "rate-limited" })
				fs.Logf(nil, "headers: pCloud asked to slow down; the background fill pauses for %v", fillRatePause)
				if !fillSleep(ctx, fillRatePause) {
					return
				}
			case errors.Is(err, pcsindex.ErrAuth):
				fs.Logf(nil, "headers: %v; the background fill stops", err)
				st.set(func(s *fillView) { s.Paused = "error" })
				return
			default:
				st.set(func(s *fillView) { s.Paused = "error" })
				fs.Debugf(o.Remote(), "headers: %v; retrying in %v", err, wait)
				if !fillSleep(ctx, wait) {
					return
				}
				wait = min(wait*2, fillBackoffTo)
			}
		}
		if !fillSleep(ctx, pause) {
			return
		}
	}
}

func idOf(o fs.Object) string {
	if ider, ok := o.(fs.IDer); ok {
		return ider.ID()
	}
	return ""
}

// startFill publishes the header store and, with --header-fill over the saved
// index, starts the background fill.
func (fsys *FS) startFill() {
	if fsys.headers == nil {
		return
	}
	currentMu.Lock()
	currentHS = fsys.headers
	currentMu.Unlock()
	src, ok := fsys.VFS.Fs().(fillSource)
	if !fillOn || !ok {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	fsys.fillStop = cancel
	st := &fillStats{}
	currentMu.Lock()
	currentFill = st
	currentMu.Unlock()
	go runFill(ctx, src, fsys.headers, fsys.idle, fillRate, st)
}

// idle reports whether no program has read from the drive for fillIdle.
func (fsys *FS) idle() bool {
	last := fsys.lastRead.Load()
	return last == 0 || time.Since(time.Unix(0, last)) >= fillIdle
}

// currentFill is the running mount's fill progress for rc pcs/headers.
var (
	currentMu   sync.Mutex
	currentFill *fillStats
	currentHS   *headerStore
)

func init() {
	rc.Add(rc.Call{
		Path:  "pcs/headers",
		Title: "Stratus: the header store and its background fill (fork P-15, P-16).",
		Fn: func(ctx context.Context, in rc.Params) (rc.Params, error) {
			currentMu.Lock()
			st, hs := currentFill, currentHS
			currentMu.Unlock()
			out := rc.Params{"on": false}
			if hs != nil {
				out["used"], out["limit"] = hs.Used(), hs.budget
			}
			if st != nil {
				s := st.snapshot()
				out["on"], out["stored"], out["total"], out["paused"] = s.On, s.Stored, s.Total, s.Paused
			}
			return out, nil
		},
	})
}

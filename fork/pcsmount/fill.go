//go:build windows

package pcsmount

import (
	"context"
	"errors"
	"path"
	"strings"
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
//
// Fork P-17: the part of the library being browsed goes first. A listed folder
// with photos or videos makes its parent folder the browsed part; the fill
// takes that part's files (newest first) after a short pause in reading
// (fillFocusIdle), then returns to the whole library. Browsing ends the rest
// between passes. The order changes, not the amount fetched or the rate.

const (
	fillIdle      = 2 * time.Minute
	fillFocusIdle = 10 * time.Second // for the browsed part (P-17)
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
	Focus         string // the browsed part being filled first (P-17)
}

// fillFocus is the part of the library being browsed (P-17): a folder path
// relative to the drive's root, "" for none. seq changes with each new part.
type fillFocus struct {
	mu  sync.Mutex
	dir string
	seq int
}

func (f *fillFocus) set(dir string) {
	if f == nil {
		return
	}
	f.mu.Lock()
	if dir != f.dir {
		f.dir = dir
		f.seq++
	}
	f.mu.Unlock()
}

func (f *fillFocus) get() (string, int) {
	if f == nil {
		return "", 0
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dir, f.seq
}

// browsedPart is the part of the library a listed folder belongs to: its
// parent, or the folder itself at the top level.
func browsedPart(dirPath string) string {
	p := strings.Trim(dirPath, "/")
	if p == "" {
		return ""
	}
	if parent := path.Dir(p); parent != "." {
		return parent
	}
	return p
}

// within is the files of dir and its subfolders (names compared ignoring case,
// as the drive does on Windows), in the given order.
func within(files []fs.Object, dir string) []fs.Object {
	if dir == "" {
		return nil
	}
	pre := strings.ToLower(dir) + "/"
	var out []fs.Object
	for _, o := range files {
		if strings.HasPrefix(strings.ToLower(o.Remote()), pre) {
			out = append(out, o)
		}
	}
	return out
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

// entrySize is what an entry of a file takes in the store.
func entrySize(name string, size int64) int64 {
	if keepWhole(name, size) {
		return hdrMeta + size
	}
	return hdrMeta + hdrHead + hdrTail
}

func runFill(ctx context.Context, src fillSource, hs *headerStore, idle func(time.Duration) bool, rate float64, st *fillStats, focus *fillFocus) {
	if !hs.waitLoaded(ctx) { // what is stored decides what to fetch
		return
	}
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
		kept := files[:0:0]
		for _, o := range files {
			if storable(o.Remote(), o.Size()) { // not PNGs over 16 MB (P-19)
				kept = append(kept, o)
			}
		}
		files = kept
		stored := func(o fs.Object) bool {
			id := idOf(o)
			return id == "" || hs.Has(id, o.Size(), o.ModTime(ctx))
		}
		n := 0
		for _, o := range files {
			if idOf(o) != "" && stored(o) {
				n++
			}
		}
		st.set(func(s *fillView) { s.Total, s.Stored, s.Bytes, s.Paused = len(files), n, hs.Used(), "" })
		pause := fillRest
		var part []fs.Object // the browsed part's files not yet tried (P-17)
		seen, i, j := -1, 0, 0
		for {
			if dir, seq := focus.get(); seq != seen {
				seen, part, j = seq, within(files, dir), 0
				st.set(func(s *fillView) { s.Focus = dir })
			}
			for j < len(part) && stored(part[j]) {
				j++
			}
			for i < len(files) && stored(files[i]) {
				i++
			}
			var o fs.Object
			need := fillIdle
			if j < len(part) {
				o, need = part[j], fillFocusIdle
			} else if i < len(files) {
				o = files[i]
			} else {
				break
			}
			id, size, mod := idOf(o), o.Size(), o.ModTime(ctx)
			if hs.Used()+entrySize(o.Remote(), size) > hs.budget-hs.budget/20 {
				st.set(func(s *fillView) { s.Paused = "full" })
				pause = fillFullPause
				break
			}
			if !idle(need) {
				st.set(func(s *fillView) { s.Paused = "busy" })
				if !fillSleep(ctx, 5*time.Second) {
					return
				}
				continue // the browsed part may have changed meanwhile
			}
			reqs := 3.0 // a download link, the start and the end
			if keepWhole(o.Remote(), size) {
				reqs = 2
			}
			if !last.IsZero() {
				if d := last.Add(time.Duration(reqs / rate * float64(time.Second))).Sub(fillNow()); d > 0 && !fillSleep(ctx, d) {
					return
				}
			}
			last = fillNow()
			err := hs.Fill(ctx, o, id, size, mod)
			if err == nil {
				wait = fillBackoff
				st.set(func(s *fillView) { s.Stored++; s.Bytes, s.Paused = hs.Used(), "" })
				continue
			}
			if j < len(part) && part[j] == o { // move on; the whole-library pass retries it
				j++
			} else {
				i++
			}
			switch {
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
		// Rest; browsing a new part ends it (P-17).
		for waited := time.Duration(0); waited < pause; waited += fillIndexWait {
			if !fillSleep(ctx, min(fillIndexWait, pause-waited)) {
				return
			}
			if _, seq := focus.get(); seq != seen {
				break
			}
		}
	}
}

func idOf(o fs.Object) string {
	if ider, ok := o.(fs.IDer); ok {
		return ider.ID()
	}
	return ""
}

// startFill publishes the header store, reads its entries in the background (fork
// P-23: the mount does not wait for it) and, with --header-fill over the saved
// index, starts the background fill.
func (fsys *FS) startFill() {
	if fsys.headers == nil {
		return
	}
	currentMu.Lock()
	currentHS = fsys.headers
	currentMu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	fsys.fillStop = cancel
	go func() {
		if err := fsys.headers.load(ctx); err != nil && ctx.Err() == nil {
			fs.Logf(nil, "header store unreadable, photo details are not stored: %v", err)
		}
	}()
	src, ok := fsys.VFS.Fs().(fillSource)
	if !fillOn || !ok {
		go fsys.headers.trimWhole(ctx) // fork P-18
		return
	}
	st := &fillStats{}
	currentMu.Lock()
	currentFill = st
	currentMu.Unlock()
	fsys.focus = &fillFocus{}
	go func() {
		fsys.headers.trimWhole(ctx) // fork P-18: frees space before filling
		runFill(ctx, src, fsys.headers, fsys.idle, fillRate, st, fsys.focus)
	}()
}

// idle reports whether no program has read from the drive for d.
func (fsys *FS) idle(d time.Duration) bool {
	last := fsys.lastRead.Load()
	return last == 0 || time.Since(time.Unix(0, last)) >= d
}

// noteFolder makes a listed folder's part of the library the fill's first
// (P-17), when the folder holds photos or videos.
func (fsys *FS) noteFolder(dirPath string, names []string) {
	if fsys.focus == nil {
		return
	}
	for _, n := range names {
		if headerType(n) {
			fsys.focus.set(browsedPart(dirPath))
			return
		}
	}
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
				select {
				case <-hs.loaded:
				default:
					out["loading"] = true // used is not complete yet
				}
			}
			if st != nil {
				s := st.snapshot()
				out["on"], out["stored"], out["total"], out["paused"], out["focus"] = s.On, s.Stored, s.Total, s.Paused, s.Focus
			}
			return out, nil
		},
	})
}

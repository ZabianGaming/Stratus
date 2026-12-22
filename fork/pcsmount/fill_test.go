//go:build windows

package pcsmount

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rclone/rclone/backend/pcsindex"
	"github.com/rclone/rclone/fs"
)

// fillObj is an indexed file: what the fill reads of it.
type fillObj struct {
	fs.Object
	remote, id string
	size       int64
}

func (o fillObj) Remote() string                    { return o.remote }
func (o fillObj) Size() int64                       { return o.size }
func (o fillObj) ModTime(context.Context) time.Time { return hdrTime }
func (o fillObj) ID() string                        { return o.id }

type fillSrc []fs.Object

func (s fillSrc) NewestFiles(keep func(string) bool) []fs.Object {
	var out []fs.Object
	for _, o := range s {
		if keep(o.Remote()) {
			out = append(out, o)
		}
	}
	return out
}

func objs(n int, size int64) fillSrc {
	var s fillSrc
	for i := 0; i < n; i++ {
		s = append(s, fillObj{remote: fmt.Sprintf("p%02d.jpg", i), id: fmt.Sprintf("f%d", 100+i), size: size})
	}
	return s
}

// fillRig runs runFill with a fake clock, a fake pCloud and an idle switch.
type fillRig struct {
	mu      sync.Mutex
	now     time.Time
	slept   []time.Duration
	fetched []string
	at      []time.Time // fake time of each fetch
	fail    func(id string) error
	busy    bool
	quiet   time.Duration // with busy: how long programs have not read (0: reading now)
	hs      *headerStore
}

func newFillRig(t *testing.T, budget int64) *fillRig {
	r := &fillRig{now: time.Unix(1_800_000_000, 0)}
	hs, err := openHeaders(filepath.Join(t.TempDir(), "h"), budget, func(ctx context.Context, o fs.Object, id string, rs [][2]int64) ([][]byte, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.fail != nil {
			if err := r.fail(id); err != nil {
				return nil, err
			}
		}
		r.fetched = append(r.fetched, id)
		r.at = append(r.at, r.now)
		out := make([][]byte, len(rs))
		for i, x := range rs {
			out[i] = make([]byte, x[1])
		}
		return out, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r.hs = hs
	oldNow, oldSleep := fillNow, fillSleep
	fillNow = func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now }
	fillSleep = func(ctx context.Context, d time.Duration) bool {
		r.mu.Lock()
		r.slept = append(r.slept, d)
		r.now = r.now.Add(d)
		r.mu.Unlock()
		time.Sleep(time.Millisecond)
		return ctx.Err() == nil
	}
	t.Cleanup(func() { fillNow, fillSleep = oldNow, oldSleep })
	return r
}

// idle is the rig's drive: idle for d when not busy, or quiet for at least d.
func (r *fillRig) idle(d time.Duration) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return !r.busy || (r.quiet > 0 && r.quiet >= d)
}

// run fills from src until stop holds (or 5 s pass).
func (r *fillRig) run(t *testing.T, src fillSource, stop func() bool) *fillStats {
	return r.runFocus(t, src, nil, stop)
}

// runFocus is run with folders browsed (focus) during the fill.
func (r *fillRig) runFocus(t *testing.T, src fillSource, focus *fillFocus, stop func() bool) *fillStats {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	st := &fillStats{}
	done := make(chan struct{})
	go func() {
		runFill(ctx, src, r.hs, r.idle, 2, st, focus)
		close(done)
	}()
	for end := time.Now().Add(5 * time.Second); !stop() && time.Now().Before(end); time.Sleep(time.Millisecond) {
	}
	cancel()
	<-done
	return st
}

func (r *fillRig) fetchedIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.fetched...)
}

func TestFillOrderAndSkipsStoredAndResumes(t *testing.T) {
	r := newFillRig(t, 100*mib)
	src := objs(5, 3*mib)
	r.run(t, src, func() bool { return len(r.fetchedIDs()) >= 2 })
	first := r.fetchedIDs()
	if len(first) < 2 || first[0] != "f100" || first[1] != "f101" {
		t.Fatalf("fill order %v, want the order given (newest first)", first)
	}
	// A restart continues after what is stored.
	r.mu.Lock()
	r.fetched = nil
	r.mu.Unlock()
	st := r.run(t, src, func() bool { return len(r.fetchedIDs()) >= 5-len(first) })
	for _, id := range r.fetchedIDs() {
		for _, f := range first {
			if id == f {
				t.Fatalf("%s fetched again after a restart", id)
			}
		}
	}
	if s := st.snapshot(); s.Total != 5 {
		t.Fatalf("stats %+v", s)
	}
}

func TestFillWaitsWhileBusy(t *testing.T) {
	r := newFillRig(t, 100*mib)
	r.busy = true
	r.run(t, objs(3, 3*mib), func() bool { r.mu.Lock(); defer r.mu.Unlock(); return len(r.slept) > 20 })
	if n := len(r.fetchedIDs()); n != 0 {
		t.Fatalf("filled %d while the drive was in use", n)
	}
}

func TestFillRespectsRate(t *testing.T) {
	r := newFillRig(t, 100*mib)
	r.run(t, objs(6, 3*mib), func() bool { return len(r.fetchedIDs()) >= 6 })
	r.mu.Lock()
	defer r.mu.Unlock()
	// 3 requests per photo (a link, start, end) at 2 requests/s: 1.5 s apart.
	for i := 1; i < len(r.at); i++ {
		if gap := r.at[i].Sub(r.at[i-1]); gap < 1500*time.Millisecond {
			t.Fatalf("photos %d and %d fetched %v apart, want at least 1.5 s at 2 requests/s", i-1, i, gap)
		}
	}
}

func TestFillStopsAtBudget(t *testing.T) {
	r := newFillRig(t, 1*mib) // about 7 entries of 128 KB
	st := r.run(t, objs(20, 3*mib), func() bool { return st0(r) })
	n := len(r.fetchedIDs())
	if n == 0 || n >= 8 {
		t.Fatalf("filled %d entries into a 1 MB store", n)
	}
	for _, id := range r.fetchedIDs() {
		if !r.hs.Has(id, 3*mib, hdrTime) {
			t.Fatalf("%s filled and then evicted", id)
		}
	}
	if s := st.snapshot(); s.Paused != "full" {
		t.Fatalf("stats %+v, want paused: full", s)
	}
}

// st0 waits until the rig has stopped fetching (budget reached).
func st0(r *fillRig) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.slept) > 0 && r.slept[len(r.slept)-1] >= time.Hour
}

func TestFillBacksOffOnErrors(t *testing.T) {
	r := newFillRig(t, 100*mib)
	calls := 0
	r.fail = func(id string) error {
		calls++
		if calls <= 3 {
			return errors.New("network")
		}
		if calls == 4 {
			return fmt.Errorf("wrapped: %w", pcsindex.ErrRateLimited)
		}
		return nil
	}
	r.run(t, objs(2, 3*mib), func() bool { return len(r.fetchedIDs()) >= 2 })
	r.mu.Lock()
	defer r.mu.Unlock()
	var backoffs []time.Duration
	for _, d := range r.slept {
		if d == 2*time.Second || d == 4*time.Second || d == 8*time.Second || d == time.Hour {
			backoffs = append(backoffs, d)
		}
	}
	if fmt.Sprint(backoffs) != fmt.Sprint([]time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, time.Hour}) {
		t.Fatalf("waits %v, want 2 s, 4 s, 8 s, then 1 h for the rate limit", backoffs)
	}
}

// The fill counts the drive idle only when no program has read from it for 2 minutes.
func TestIdleAfterTwoMinutesWithoutReads(t *testing.T) {
	fsys := &FS{}
	if !fsys.idle(fillIdle) {
		t.Fatal("a drive nothing has read from is busy")
	}
	fsys.lastRead.Store(time.Now().UnixNano())
	if fsys.idle(fillIdle) || fsys.idle(fillFocusIdle) {
		t.Fatal("idle right after a read")
	}
	fsys.lastRead.Store(time.Now().Add(-fillFocusIdle - time.Second).UnixNano())
	if !fsys.idle(fillFocusIdle) || fsys.idle(fillIdle) {
		t.Fatal("after a short pause: idle for the browsed folder's neighbours only")
	}
	fsys.lastRead.Store(time.Now().Add(-fillIdle - time.Second).UnixNano())
	if !fsys.idle(fillIdle) {
		t.Fatal("busy 2 minutes after the last read")
	}
}

// lateSrc has no files until the index is built (its third call).
type lateSrc struct {
	mu    sync.Mutex
	calls int
	files fillSrc
}

func (s *lateSrc) NewestFiles(keep func(string) bool) []fs.Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.calls < 3 {
		return nil
	}
	return s.files.NewestFiles(keep)
}

// Until the index is built the fill checks again soon, not after its 10-minute rest.
func TestFillWaitsForIndex(t *testing.T) {
	r := newFillRig(t, 100*mib)
	start := r.now
	src := &lateSrc{files: objs(2, 3*mib)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		runFill(ctx, src, r.hs, func(time.Duration) bool { return true }, 2, &fillStats{}, nil)
		close(done)
	}()
	for end := time.Now().Add(5 * time.Second); len(r.fetchedIDs()) < 2 && time.Now().Before(end); time.Sleep(time.Millisecond) {
	}
	cancel()
	<-done
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.at) < 2 {
		t.Fatal("nothing filled once the index was built")
	}
	if waited := r.at[0].Sub(start); waited >= fillRest {
		t.Fatalf("first photo filled %v after start: waited out the rest for the index", waited)
	}
}

// tree is an index with photos in several folders, newest first.
func tree(paths ...string) fillSrc {
	var s fillSrc
	for i, p := range paths {
		s = append(s, fillObj{remote: p, id: fmt.Sprintf("f%d", 100+i), size: 3 * mib})
	}
	return s
}

func (r *fillRig) fetchedNames(src fillSrc) []string {
	ids := map[string]string{}
	for _, o := range src {
		ids[idOf(o)] = o.Remote()
	}
	var out []string
	for _, id := range r.fetchedIDs() {
		out = append(out, ids[id])
	}
	return out
}

// A browsed part of the library is filled before the rest, newest first within
// it, and then the fill returns to the whole library (fork P-17).
func TestFillGoesToBrowsedPartFirst(t *testing.T) {
	r := newFillRig(t, 100*mib)
	src := tree("New/a.jpg", "New/b.jpg", "Years/2015/PCB/c.jpg", "Other/d.jpg", "years/2015/Trip/e.jpg")
	focus := &fillFocus{}
	focus.set("Years/2015")
	r.runFocus(t, src, focus, func() bool { return len(r.fetchedIDs()) >= 5 })
	got := fmt.Sprint(r.fetchedNames(src))
	want := fmt.Sprint([]string{"Years/2015/PCB/c.jpg", "years/2015/Trip/e.jpg", "New/a.jpg", "New/b.jpg", "Other/d.jpg"})
	if got != want {
		t.Fatalf("fill order %s, want %s", got, want)
	}
}

// The browsed part fills after a short pause in reading; the rest of the
// library still waits for the drive to be idle for 2 minutes.
func TestBrowsedPartNeedsOnlyAShortPause(t *testing.T) {
	r := newFillRig(t, 100*mib)
	r.busy, r.quiet = true, fillFocusIdle
	src := tree("Elsewhere/a.jpg", "Years/2015/b.jpg", "Years/2015/c.jpg")
	focus := &fillFocus{}
	focus.set("Years/2015")
	r.runFocus(t, src, focus, func() bool { r.mu.Lock(); defer r.mu.Unlock(); return len(r.slept) > 40 })
	if got := fmt.Sprint(r.fetchedNames(src)); got != fmt.Sprint([]string{"Years/2015/b.jpg", "Years/2015/c.jpg"}) {
		t.Fatalf("filled %s: want only the browsed part while the drive was in use", got)
	}
}

// growSrc is an index that gains files after the first pass.
type growSrc struct {
	mu    sync.Mutex
	calls int
	first fillSrc
	later fillSrc
}

func (s *growSrc) NewestFiles(keep func(string) bool) []fs.Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.calls == 1 {
		return s.first.NewestFiles(keep)
	}
	return s.later.NewestFiles(keep)
}

// Browsing during the fill's rest between passes ends the rest.
func TestBrowsingEndsTheRest(t *testing.T) {
	r := newFillRig(t, 100*mib)
	all := tree("Done/a.jpg", "Years/2015/b.jpg")
	src := &growSrc{first: all[:1], later: all}
	focus := &fillFocus{}
	var restStart time.Time
	go func() {
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
			r.mu.Lock()
			resting := len(r.fetched) == 1 && len(r.slept) > 0 && r.slept[len(r.slept)-1] == fillIndexWait
			if resting {
				restStart = r.at[0]
			}
			r.mu.Unlock()
			if resting {
				focus.set("Years/2015")
				return
			}
		}
	}()
	r.runFocus(t, src, focus, func() bool { return len(r.fetchedIDs()) >= 2 })
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.at) < 2 {
		t.Fatal("the browsed folder was not filled")
	}
	if waited := r.at[1].Sub(restStart); waited >= fillRest/2 { // with the rest kept: at least 10 min
		t.Fatalf("browsed folder filled %v after browsing: the rest was not cut short", waited)
	}
}

// A listed folder with photos makes its parent the browsed part (its
// neighbours are likely next); a top-level folder is its own part; a folder
// without photos or videos changes nothing.
func TestBrowsedPartOfListedFolder(t *testing.T) {
	for _, c := range []struct{ dir, want string }{
		{"/Pictures/Years/2015/PCB 2015", "Pictures/Years/2015"},
		{"/Pictures", "Pictures"},
		{"/", ""},
	} {
		if got := browsedPart(c.dir); got != c.want {
			t.Errorf("browsedPart(%q) = %q, want %q", c.dir, got, c.want)
		}
	}
	fsys := &FS{focus: &fillFocus{}}
	fsys.noteFolder("/A/B", []string{"notes.pdf"})
	if d, _ := fsys.focus.get(); d != "" {
		t.Fatalf("a folder without photos set the browsed part: %q", d)
	}
	fsys.noteFolder("/A/B", []string{"notes.pdf", "IMG_1.HEIC"})
	if d, _ := fsys.focus.get(); d != "A" {
		t.Fatalf("browsed part %q, want A", d)
	}
}

// The fill stores PNGs whole and leaves out those over 16 MB, which are not
// counted (fork P-19).
func TestFillStoresPNGWholeSkipsHuge(t *testing.T) {
	r := newFillRig(t, 100*mib)
	src := fillSrc{
		fillObj{remote: "a.png", id: "f1", size: 3 * mib},
		fillObj{remote: "huge.png", id: "f2", size: 20 * mib},
		fillObj{remote: "b.jpg", id: "f3", size: 3 * mib},
	}
	st := r.run(t, src, func() bool { return len(r.fetchedIDs()) >= 2 })
	if got := fmt.Sprint(r.fetchedIDs()); got != "[f1 f3]" {
		t.Fatalf("filled %s", got)
	}
	if !r.hs.Has("f1", 3*mib, hdrTime) {
		t.Fatal("PNG not stored")
	}
	if n, ok := r.hs.Get("f1", 3*mib, hdrTime, mib, make([]byte, 4096)); !ok || n != 4096 {
		t.Fatal("PNG not kept whole")
	}
	if s := st.snapshot(); s.Total != 2 {
		t.Fatalf("total %d, want 2 (the huge PNG not counted)", s.Total)
	}
}

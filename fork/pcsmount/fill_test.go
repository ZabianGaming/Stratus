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

// run fills from src until stop holds (or 5 s pass).
func (r *fillRig) run(t *testing.T, src fillSrc, stop func() bool) *fillStats {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	st := &fillStats{}
	done := make(chan struct{})
	go func() {
		runFill(ctx, src, r.hs, func() bool { r.mu.Lock(); defer r.mu.Unlock(); return !r.busy }, 2, st)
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
	if !fsys.idle() {
		t.Fatal("a drive nothing has read from is busy")
	}
	fsys.lastRead.Store(time.Now().UnixNano())
	if fsys.idle() {
		t.Fatal("idle right after a read")
	}
	fsys.lastRead.Store(time.Now().Add(-fillIdle - time.Second).UnixNano())
	if !fsys.idle() {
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
	go func() { runFill(ctx, src, r.hs, func() bool { return true }, 2, &fillStats{}); close(done) }()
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

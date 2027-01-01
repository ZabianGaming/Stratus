//go:build windows

package pcsmount

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rclone/rclone/cmd/mountlib"
	"github.com/rclone/rclone/fs"
)

// seedEntries writes n entries of 1 MB photos (f1…), the first used longest ago.
func seedEntries(t *testing.T, dir string, n int) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= n; i++ {
		id := fmt.Sprint("f", i)
		writeEntry(t, dir, id, mib, hdrHead, hdrTail, bytes.Repeat([]byte{byte(i)}, hdrHead+hdrTail))
		at := time.Now().Add(time.Duration(i-n-1) * time.Hour)
		if err := os.Chtimes(filepath.Join(dir, id+".hdr"), at, at); err != nil {
			t.Fatal(err)
		}
	}
}

// heldStore is a store whose loading stops before its first entry until release.
func heldStore(t *testing.T, dir string, budget int64, fetch fetchFunc) (hs *headerStore, release func()) {
	t.Helper()
	hs, err := newHeaders(dir, budget, fetch)
	if err != nil {
		t.Fatal(err)
	}
	gate, at, done := make(chan struct{}), make(chan struct{}, 100), make(chan struct{})
	beforeLoadHook = func() { at <- struct{}{}; <-gate }
	go func() { defer close(done); _ = hs.load(context.Background()) }()
	<-at
	released := false
	release = func() {
		if !released {
			released = true
			close(gate)
			<-done
		}
	}
	t.Cleanup(func() { release(); beforeLoadHook = nil })
	return hs, release
}

func zeros(ctx context.Context, o fs.Object, id string, rs [][2]int64) ([][]byte, error) {
	out := make([][]byte, len(rs))
	for i, r := range rs {
		out[i] = make([]byte, r[1])
	}
	return out, nil
}

// The mount must not wait for the store: reading every entry took minutes on the
// first start of a day with 23,000 of them.
func TestMountDoesNotWaitForTheStore(t *testing.T) {
	v, _, _ := newTestVFS(t, true, map[string]int{"a.jpg": 10})
	dir := t.TempDir()
	seedEntries(t, dir, 3)
	oldDir, oldMax := headerDir, headerMax
	headerDir, headerMax = dir, fs.SizeSuffix(100*mib)
	gate := make(chan struct{})
	beforeLoadHook = func() { <-gate }
	t.Cleanup(func() { headerDir, headerMax, beforeLoadHook = oldDir, oldMax, nil })
	made := make(chan *FS, 1)
	go func() { made <- NewFS(v, &mountlib.Options{}) }()
	var fsys *FS
	select {
	case fsys = <-made:
	case <-time.After(5 * time.Second):
		close(gate)
		t.Fatal("the drive waits for the header store")
	}
	if fsys.headers == nil || !fsys.headers.Has("f2", mib, hdrTime) {
		t.Fatal("a stored entry is not found while the store loads")
	}
	close(gate)
	if !fsys.headers.waitLoaded(context.Background()) || !fsys.headers.Has("f3", mib, hdrTime) {
		t.Fatal("the store did not load")
	}
	fsys.Destroy()
}

// While the store loads, what it holds is served from disk, not fetched again.
func TestStoredEntryServedWhileLoading(t *testing.T) {
	dir := t.TempDir()
	seedEntries(t, dir, 3)
	hs, release := heldStore(t, dir, 100*mib, func(context.Context, fs.Object, string, [][2]int64) ([][]byte, error) {
		t.Error("fetched from pCloud")
		return nil, os.ErrInvalid
	})
	p := make([]byte, 100)
	if n, ok := hs.Get("f2", mib, hdrTime, 0, p); !ok || n != 100 || p[0] != 2 {
		t.Fatalf("read %d %v, first byte %d", n, ok, p[0])
	}
	if err := hs.Fill(context.Background(), fillObj{remote: "3.jpg", id: "f3", size: mib}, "f3", mib, hdrTime); err != nil {
		t.Fatal(err)
	}
	if hs.Has("f9", mib, hdrTime) {
		t.Fatal("an entry that does not exist")
	}
	release()
	if want := int64(3 * (hdrMeta + hdrHead + hdrTail)); hs.Used() != want {
		t.Fatalf("store counts %d bytes, want %d (each entry once)", hs.Used(), want)
	}
}

// Changes made while the store loads stand: a forgotten or outdated entry does not
// come back, and a new one is neither lost nor counted twice.
func TestChangesWhileLoadingStand(t *testing.T) {
	dir := t.TempDir()
	seedEntries(t, dir, 4)
	stale := filepath.Join(dir, "f77.hdr.tmp")
	if err := os.WriteFile(stale, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	hs, release := heldStore(t, dir, 100*mib, zeros)
	hs.Forget("f2")
	later := hdrTime.Add(time.Hour)
	if hs.Has("f3", mib, later) {
		t.Fatal("outdated entry reported as stored")
	}
	for _, id := range []string{"f3", "f50"} {
		if err := hs.Fill(context.Background(), fillObj{remote: "x.jpg", id: id, size: mib}, id, mib, later); err != nil {
			t.Fatal(err)
		}
	}
	release()
	if hs.Has("f2", mib, hdrTime) {
		t.Fatal("a forgotten entry came back")
	}
	if _, err := os.Stat(filepath.Join(dir, "f2.hdr")); !os.IsNotExist(err) {
		t.Fatal("a forgotten entry's file is left")
	}
	for id, mod := range map[string]time.Time{"f1": hdrTime, "f3": later, "f4": hdrTime, "f50": later} {
		if _, ok := hs.Get(id, mib, mod, 0, make([]byte, 10)); !ok {
			t.Errorf("%s is missing", id)
		}
	}
	if want := int64(4 * (hdrMeta + hdrHead + hdrTail)); hs.Used() != want {
		t.Errorf("store counts %d bytes, want %d", hs.Used(), want)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("a temporary file of an interrupted write is left")
	}
}

// A file being written while the store loads keeps its temporary file.
func TestWriteInProgressSurvivesLoading(t *testing.T) {
	dir := t.TempDir()
	tmp := filepath.Join(dir, "f5.hdr.tmp")
	if err := os.WriteFile(tmp, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	hs, err := newHeaders(dir, mib, nil)
	if err != nil {
		t.Fatal(err)
	}
	hs.inflight["f5"] = make(chan struct{})
	if err := hs.load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tmp); err != nil {
		t.Fatal("the loader removed a file being written")
	}
}

// The budget is applied once every entry's last use is known.
func TestBudgetAppliedAfterLoading(t *testing.T) {
	dir := t.TempDir()
	seedEntries(t, dir, 4)
	one := int64(hdrMeta + hdrHead + hdrTail)
	hs, release := heldStore(t, dir, 3*one, zeros)
	for _, id := range []string{"f4", "f3", "f2"} {
		hs.Has(id, mib, hdrTime)
	}
	if err := hs.Fill(context.Background(), fillObj{remote: "n.jpg", id: "f60", size: mib}, "f60", mib, hdrTime); err != nil {
		t.Fatal(err)
	}
	if !hs.Has("f2", mib, hdrTime) {
		t.Fatal("removed an entry before the oldest was known")
	}
	release()
	if hs.Used() > 3*one || hs.Has("f1", mib, hdrTime) || !hs.Has("f60", mib, hdrTime) {
		t.Fatalf("store holds %d bytes of %d", hs.Used(), 3*one)
	}
}

// The background fill waits: it decides by what is stored and by the space used.
func TestFillWaitsForTheStore(t *testing.T) {
	r := newFillRig(t, 100*mib)
	dir := t.TempDir()
	seedEntries(t, dir, 1)
	hs, release := heldStore(t, dir, 100*mib, r.hs.fetch)
	r.hs = hs
	go func() { time.Sleep(50 * time.Millisecond); release() }()
	sawLoaded := false
	r.run(t, objs(3, mib), func() bool {
		if len(r.fetchedIDs()) > 0 && !sawLoaded {
			select {
			case <-hs.loaded:
				sawLoaded = true
			default:
				t.Error("the fill fetched before the store was loaded")
				return true
			}
		}
		return sawLoaded
	})
	if !sawLoaded {
		t.Fatal("the fill never ran")
	}
}

// A store that cannot be read stores nothing more: its size is unknown.
func TestUnreadableStoreStoresNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "h")
	hs, err := newHeaders(dir, 100*mib, zeros)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := hs.load(context.Background()); err == nil {
		t.Fatal("loaded a missing folder")
	}
	if err := hs.Fill(context.Background(), fillObj{remote: "n.jpg", id: "f6", size: mib}, "f6", mib, hdrTime); err == nil {
		t.Fatal("stored into a store it could not read")
	}
}

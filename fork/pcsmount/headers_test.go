//go:build windows

package pcsmount

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/config"
	"github.com/rclone/rclone/fs/object"
	"github.com/rclone/rclone/vfs"
	"github.com/rclone/rclone/vfs/vfscommon"
)

var hdrTime = time.Unix(1_700_000_000, 0)

func pattern(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i % 251)
	}
	return b
}

// idFs gives a memory remote's objects pCloud-style IDs and counts what is
// read from it, with the ranges asked for.
type idFs struct {
	fs.Fs
	mu     sync.Mutex
	ids    map[string]string
	opens  int
	ranges []string
}

type idObj struct {
	fs.Object
	f  *idFs
	id string
}

func (o idObj) ID() string { return o.id }

func (o idObj) Open(ctx context.Context, options ...fs.OpenOption) (io.ReadCloser, error) {
	o.f.mu.Lock()
	o.f.opens++
	for _, opt := range options {
		if r, ok := opt.(*fs.RangeOption); ok {
			o.f.ranges = append(o.f.ranges, r.String())
		}
	}
	o.f.mu.Unlock()
	return o.Object.Open(ctx, options...)
}

func (f *idFs) wrap(o fs.Object) fs.Object {
	f.mu.Lock()
	defer f.mu.Unlock()
	id, ok := f.ids[o.Remote()]
	if !ok {
		id = "f" + string(rune('1'+len(f.ids)))
		f.ids[o.Remote()] = id
	}
	return idObj{o, f, id}
}

func (f *idFs) List(ctx context.Context, dir string) (fs.DirEntries, error) {
	entries, err := f.Fs.List(ctx, dir)
	for i, e := range entries {
		if o, ok := e.(fs.Object); ok {
			entries[i] = f.wrap(o)
		}
	}
	return entries, err
}

func (f *idFs) NewObject(ctx context.Context, remote string) (fs.Object, error) {
	o, err := f.Fs.NewObject(ctx, remote)
	if err != nil {
		return nil, err
	}
	return f.wrap(o), nil
}

func (f *idFs) counts() (int, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opens, append([]string(nil), f.ranges...)
}

// newHeaderFS is a mount FS over a VFS on an ID-giving memory remote, with a
// header store of budget bytes.
func newHeaderFS(t *testing.T, budget int64, files map[string]int) (*FS, *idFs, string) {
	t.Helper()
	ctx := context.Background()
	old := config.GetCacheDir()
	if err := config.SetCacheDir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = config.SetCacheDir(old) })
	mem, err := fs.NewFs(ctx, ":memory:"+strings.ReplaceAll(t.Name(), "/", "_"))
	if err != nil {
		t.Fatal(err)
	}
	for name, size := range files {
		info := object.NewStaticObjectInfo(name, hdrTime, int64(size), true, nil, mem)
		if _, err := mem.Put(ctx, bytes.NewReader(pattern(size)), info); err != nil {
			t.Fatal(err)
		}
	}
	w := &idFs{Fs: mem, ids: map[string]string{}}
	opt := vfscommon.Opt
	opt.CacheMode = vfscommon.CacheModeFull
	opt.HandleCaching = 0
	v := vfs.New(ctx, w, &opt)
	t.Cleanup(func() { v.Shutdown(); _ = v.CleanUp() })
	dir := filepath.Join(t.TempDir(), "headers")
	hs, err := openHeaders(dir, budget, rangeFetcher(v.Fs()))
	if err != nil {
		t.Fatal(err)
	}
	hs.metaRoot = vfsMetaRoot(v)
	if hs.metaRoot == "" {
		t.Fatal("no VFS cache record folder")
	}
	return &FS{VFS: v, headers: hs}, w, dir
}

func fileNode(t *testing.T, fsys *FS, name string) *vfs.File {
	t.Helper()
	n, err := fsys.VFS.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	return n.(*vfs.File)
}

const mib = 1 << 20

func TestFillFetchesOnlyHeadAndTail(t *testing.T) {
	fsys, w, _ := newHeaderFS(t, 100*mib, map[string]int{"a.jpg": 3 * mib})
	p := make([]byte, 64<<10)
	n, ok := fsys.headers.serve(context.Background(), fileNode(t, fsys, "a.jpg"), p, 0)
	if !ok || n != len(p) || !bytes.Equal(p, pattern(3 * mib)[:len(p)]) {
		t.Fatalf("head read: n=%d ok=%v", n, ok)
	}
	_, ranges := w.counts()
	want := []string{"RangeOption(0,65535)", "RangeOption(3080192,3145727)"}
	if strings.Join(ranges, " ") != strings.Join(want, " ") {
		t.Fatalf("fetched %v, want only %v", ranges, want)
	}
}

func TestHeaderServedWithoutVFS(t *testing.T) {
	fsys, w, _ := newHeaderFS(t, 100*mib, map[string]int{"a.heic": 3 * mib})
	ctx := context.Background()
	node := fileNode(t, fsys, "a.heic")
	p := make([]byte, 64<<10)
	if _, ok := fsys.headers.serve(ctx, node, p, 0); !ok {
		t.Fatal("not filled")
	}
	before, _ := w.counts()
	// Explorer's reads: the start again, and the end (a read reaching EOF comes back short).
	tailOff := int64(3*mib - 40000)
	n, ok := fsys.headers.serve(ctx, node, p, tailOff)
	if !ok || n != 40000 || !bytes.Equal(p[:n], pattern(3 * mib)[tailOff:]) {
		t.Fatalf("tail read: n=%d ok=%v", n, ok)
	}
	if _, ok := fsys.headers.serve(ctx, node, p[:4096], 100); !ok {
		t.Fatal("small read inside the head not served")
	}
	if after, _ := w.counts(); after != before {
		t.Fatalf("remote read %d more times", after-before)
	}
}

func TestReadOutsideHeaderGoesToVFS(t *testing.T) {
	fsys, w, _ := newHeaderFS(t, 100*mib, map[string]int{"a.jpg": 3 * mib, "b.png": mib})
	ctx := context.Background()
	p := make([]byte, 64<<10)
	if _, ok := fsys.headers.serve(ctx, fileNode(t, fsys, "a.jpg"), p, mib); ok {
		t.Fatal("a read from the middle served by the header store")
	}
	if _, ok := fsys.headers.serve(ctx, fileNode(t, fsys, "b.png"), p, 0); ok {
		t.Fatal("a PNG (read whole by Explorer) served by the header store")
	}
	if opens, _ := w.counts(); opens != 0 {
		t.Fatalf("header store fetched for reads it does not serve (%d)", opens)
	}
}

func TestStaleEntryIgnored(t *testing.T) {
	fsys, _, _ := newHeaderFS(t, 100*mib, map[string]int{"a.jpg": 3 * mib})
	ctx := context.Background()
	node := fileNode(t, fsys, "a.jpg")
	p := make([]byte, 64<<10)
	fsys.headers.serve(ctx, node, p, 0)
	id := node.DirEntry().(fs.IDer).ID()
	if _, ok := fsys.headers.Get(id, 3*mib, hdrTime, 0, p); !ok {
		t.Fatal("entry missing")
	}
	if _, ok := fsys.headers.Get(id, 3*mib+1, hdrTime, 0, p); ok {
		t.Fatal("served for a different size")
	}
	if _, ok := fsys.headers.Get(id, 3*mib, hdrTime.Add(time.Second), 0, p); ok {
		t.Fatal("served for a different modified time")
	}
	if fsys.headers.Has(id, 3*mib, hdrTime) {
		t.Fatal("stale entry kept")
	}
}

// A file changed through the drive (its size or time differs from pCloud's
// listing) is never served from the store, and its entry is dropped.
func TestChangedFileForgets(t *testing.T) {
	fsys, _, _ := newHeaderFS(t, 100*mib, map[string]int{"a.jpg": 3 * mib})
	ctx := context.Background()
	node := fileNode(t, fsys, "a.jpg")
	p := make([]byte, 64<<10)
	fsys.headers.serve(ctx, node, p, 0)
	id := node.DirEntry().(fs.IDer).ID()
	h, err := node.Open(os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.WriteAt([]byte("changed"), 0); err != nil {
		t.Fatal(err)
	}
	if _, ok := fsys.headers.serve(ctx, node, p, 0); ok {
		t.Fatal("served old bytes for a file being written")
	}
	h.Close()
	if fsys.headers.Has(id, 3*mib, hdrTime) {
		t.Fatal("entry of a changed file kept")
	}
}

func TestBudgetEvictsLeastRecent(t *testing.T) {
	files := map[string]int{"a.jpg": 2 * mib, "b.jpg": 2 * mib, "c.jpg": 2 * mib}
	fsys, _, _ := newHeaderFS(t, 300<<10, files) // room for two 128 KB entries
	ctx := context.Background()
	p := make([]byte, 4096)
	for _, n := range []string{"a.jpg", "b.jpg"} {
		fsys.headers.serve(ctx, fileNode(t, fsys, n), p, 0)
		time.Sleep(10 * time.Millisecond)
	}
	fsys.headers.serve(ctx, fileNode(t, fsys, "a.jpg"), p, 0) // a used again
	time.Sleep(10 * time.Millisecond)
	fsys.headers.serve(ctx, fileNode(t, fsys, "c.jpg"), p, 0)
	id := func(n string) string { return fileNode(t, fsys, n).DirEntry().(fs.IDer).ID() }
	if !fsys.headers.Has(id("a.jpg"), 2*mib, hdrTime) || fsys.headers.Has(id("b.jpg"), 2*mib, hdrTime) || !fsys.headers.Has(id("c.jpg"), 2*mib, hdrTime) {
		t.Fatal("want b (least recently used) evicted, a and c kept")
	}
	if used := fsys.headers.Used(); used > 300<<10 {
		t.Fatalf("store holds %d bytes over its budget", used)
	}
}

// Entries survive a restart; a torn entry (a crash while writing) is dropped.
func TestEntriesSurviveRestartTornDropped(t *testing.T) {
	fsys, _, dir := newHeaderFS(t, 100*mib, map[string]int{"a.jpg": mib, "b.jpg": mib})
	ctx := context.Background()
	p := make([]byte, 4096)
	for _, n := range []string{"a.jpg", "b.jpg"} {
		fsys.headers.serve(ctx, fileNode(t, fsys, n), p, 0)
	}
	ida := fileNode(t, fsys, "a.jpg").DirEntry().(fs.IDer).ID()
	idb := fileNode(t, fsys, "b.jpg").DirEntry().(fs.IDer).ID()
	fb := filepath.Join(dir, idb+".hdr")
	st, _ := os.Stat(fb)
	if err := os.Truncate(fb, st.Size()-10); err != nil {
		t.Fatal(err)
	}
	hs, err := openHeaders(dir, 100*mib, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !hs.Has(ida, mib, hdrTime) {
		t.Fatal("entry lost over a restart")
	}
	if hs.Has(idb, mib, hdrTime) {
		t.Fatal("torn entry kept")
	}
	if _, err := os.Stat(fb); !os.IsNotExist(err) {
		t.Fatal("torn entry file left")
	}
}

// A small file is kept whole with one request: cheaper than two for its ends.
func TestSmallFileKeptWhole(t *testing.T) {
	fsys, w, _ := newHeaderFS(t, 100*mib, map[string]int{"s.jpg": 500 << 10})
	ctx := context.Background()
	node := fileNode(t, fsys, "s.jpg")
	p := make([]byte, 64<<10)
	if _, ok := fsys.headers.serve(ctx, node, p, 0); !ok {
		t.Fatal("not served")
	}
	if n, ok := fsys.headers.serve(ctx, node, p, 200<<10); !ok || n != len(p) || !bytes.Equal(p, pattern(500 << 10)[200<<10:264<<10]) {
		t.Fatalf("middle of a small file: n=%d ok=%v", n, ok)
	}
	if _, ranges := w.counts(); len(ranges) != 1 || ranges[0] != "RangeOption(0,511999)" {
		t.Fatalf("fetched %v, want the whole file once", ranges)
	}
}

// An edit through the drive that keeps the size and restores the modified time
// (exiftool -P, "preserve file dates") must never be answered with the old
// start and end (review I2).
func TestSameSizeSameTimeEditNotServed(t *testing.T) {
	fsys, _, _ := newHeaderFS(t, 100*mib, map[string]int{"a.jpg": 3 * mib})
	ctx := context.Background()
	node := fileNode(t, fsys, "a.jpg")
	p := make([]byte, 64<<10)
	if _, ok := fsys.headers.serve(ctx, node, p, 0); !ok {
		t.Fatal("not filled")
	}
	h, err := node.Open(os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.WriteAt([]byte("EDITED"), 10); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	if err := node.SetModTime(hdrTime); err != nil {
		t.Fatal(err)
	}
	if node.Size() != 3*mib || !node.ModTime().Equal(hdrTime) {
		t.Fatalf("setup: size %d time %v", node.Size(), node.ModTime())
	}
	if _, ok := fsys.headers.serve(ctx, node, p, 0); ok {
		t.Fatal("old start served for a file edited through the drive")
	}
}

// A file the drive's cache already holds is read from the cache, not fetched
// again from pCloud for the header store (review I4).
func TestCachedFileNotFetched(t *testing.T) {
	fsys, w, _ := newHeaderFS(t, 100*mib, map[string]int{"a.jpg": 3 * mib})
	ctx := context.Background()
	if _, err := fsys.VFS.ReadFile("a.jpg"); err != nil {
		t.Fatal(err)
	}
	_, before := w.counts()
	p := make([]byte, 64<<10)
	if _, ok := fsys.headers.serve(ctx, fileNode(t, fsys, "a.jpg"), p, 0); ok {
		t.Fatal("served from the header store although the cache holds it")
	}
	if _, after := w.counts(); len(after) != len(before) {
		t.Fatalf("fetched %v for a cached file", after[len(before):])
	}
}

//go:build windows

package pcsmount

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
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
	fsys, w, _ := newHeaderFS(t, 100*mib, map[string]int{"a.jpg": 3 * mib, "b.pdf": mib})
	ctx := context.Background()
	p := make([]byte, 64<<10)
	if _, ok := fsys.headers.serve(ctx, fileNode(t, fsys, "a.jpg"), p, mib); ok {
		t.Fatal("a read from the middle served by the header store")
	}
	if _, ok := fsys.headers.serve(ctx, fileNode(t, fsys, "b.pdf"), p, 0); ok {
		t.Fatal("a PDF (not a stored type) served by the header store")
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
	fsys, w, _ := newHeaderFS(t, 100*mib, map[string]int{"s.jpg": 200 << 10})
	ctx := context.Background()
	node := fileNode(t, fsys, "s.jpg")
	p := make([]byte, 64<<10)
	if _, ok := fsys.headers.serve(ctx, node, p, 0); !ok {
		t.Fatal("not served")
	}
	if n, ok := fsys.headers.serve(ctx, node, p, 100<<10); !ok || n != len(p) || !bytes.Equal(p, pattern(200 << 10)[100<<10:164<<10]) {
		t.Fatalf("middle of a small file: n=%d ok=%v", n, ok)
	}
	if _, ranges := w.counts(); len(ranges) != 1 || ranges[0] != "RangeOption(0,204799)" {
		t.Fatalf("fetched %v, want the whole file once", ranges)
	}
}

// A photo over 256 KB keeps only its start and end: whole, the 11,444 photos
// up to 1 MB of a real library took 7.7 GB of a 10 GB store (2026-12-21).
func TestMidSizeFileKeepsOnlyEnds(t *testing.T) {
	fsys, _, _ := newHeaderFS(t, 100*mib, map[string]int{"m.jpg": 700 << 10})
	ctx := context.Background()
	node := fileNode(t, fsys, "m.jpg")
	p := make([]byte, 64<<10)
	if _, ok := fsys.headers.serve(ctx, node, p, 0); !ok {
		t.Fatal("start not served")
	}
	if used := fsys.headers.Used(); used != hdrMeta+hdrHead+hdrTail {
		t.Fatalf("store holds %d bytes for a 700 KB photo, want only its ends", used)
	}
	if n, ok := fsys.headers.serve(ctx, node, p, 700<<10-64<<10); !ok || n != len(p) || !bytes.Equal(p, pattern(700 << 10)[700<<10-64<<10:]) {
		t.Fatalf("end: n=%d ok=%v", n, ok)
	}
}

// writeEntry writes an entry as an older store did: data is the whole file
// when head is size.
func writeEntry(t *testing.T, dir, id string, size int64, head, tail int64, data []byte) {
	t.Helper()
	b := make([]byte, hdrMeta)
	copy(b, hdrMagicV1)
	le := binary.LittleEndian
	le.PutUint64(b[8:], uint64(size))
	le.PutUint64(b[16:], uint64(hdrTime.Unix()))
	le.PutUint64(b[24:], uint64(head))
	le.PutUint64(b[32:], uint64(tail))
	b = append(b, data...)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".hdr"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Whole entries an older store kept for files over the new limit are cut to
// their ends from the bytes on disk, without downloading; their last use is
// kept; small whole entries stay whole.
func TestOldWholeEntriesTrimmed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "h")
	big, small := pattern(700<<10), pattern(100<<10)
	writeEntry(t, dir, "f1", int64(len(big)), int64(len(big)), 0, big)
	writeEntry(t, dir, "f2", int64(len(small)), int64(len(small)), 0, small)
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(dir, "f1.hdr"), old, old); err != nil {
		t.Fatal(err)
	}
	fetched := 0
	hs, err := openHeaders(dir, 100*mib, func(context.Context, fs.Object, string, [][2]int64) ([][]byte, error) {
		fetched++
		return nil, errors.New("no downloads")
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := hs.trimWhole(context.Background()); n != 1 {
		t.Fatalf("trimmed %d entries, want 1", n)
	}
	if st, err := os.Stat(filepath.Join(dir, "f1.hdr")); err != nil || !st.ModTime().Equal(old) || !hs.ents["f1"].used.Equal(old) {
		t.Fatalf("last use not kept by the trim (eviction order): %v", err)
	}
	if want := int64(2*hdrMeta + hdrHead + hdrTail + len(small)); hs.Used() != want {
		t.Fatalf("store holds %d bytes, want %d", hs.Used(), want)
	}
	p := make([]byte, 64<<10)
	if n, ok := hs.Get("f1", int64(len(big)), hdrTime, 0, p); !ok || n != len(p) || !bytes.Equal(p, big[:64<<10]) {
		t.Fatalf("start after trim: n=%d ok=%v", n, ok)
	}
	if n, ok := hs.Get("f1", int64(len(big)), hdrTime, int64(len(big))-64<<10, p); !ok || n != len(p) || !bytes.Equal(p, big[len(big)-64<<10:]) {
		t.Fatalf("end after trim: n=%d ok=%v", n, ok)
	}
	if _, ok := hs.Get("f1", int64(len(big)), hdrTime, 300<<10, p); ok {
		t.Fatal("middle served after trim")
	}
	if n, ok := hs.Get("f2", int64(len(small)), hdrTime, 30<<10, p); !ok || !bytes.Equal(p[:n], small[30<<10:94<<10]) {
		t.Fatal("small whole entry changed")
	}
	// A restart reads the trimmed entry.
	hs2, err := openHeaders(dir, 100*mib, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !hs2.Has("f1", int64(len(big)), hdrTime) || hs2.trimWhole(context.Background()) != 0 {
		t.Fatal("trimmed entry not kept over a restart")
	}
	if fetched != 0 {
		t.Fatalf("%d downloads while trimming", fetched)
	}
}

// A read that raced a trim of its entry is never answered with bytes of the
// new layout at the old offsets.
func TestGetRacingTrimNotServed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "h")
	big := pattern(700 << 10)
	writeEntry(t, dir, "f1", int64(len(big)), int64(len(big)), 0, big)
	hs, err := openHeaders(dir, 100*mib, nil)
	if err != nil {
		t.Fatal(err)
	}
	hs.afterLookup = func() { hs.afterLookup = nil; hs.trimWhole(context.Background()) }
	p := make([]byte, 32<<10)
	if n, ok := hs.Get("f1", int64(len(big)), hdrTime, 80<<10, p); ok && !bytes.Equal(p[:n], big[80<<10:112<<10]) {
		t.Fatal("wrong bytes served while the entry was trimmed")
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

// Explorer reads a PNG, GIF or BMP whole, even for details: up to 16 MB they
// are kept whole, every part served from the store (fork P-19).
func TestPNGKeptWhole(t *testing.T) {
	fsys, w, _ := newHeaderFS(t, 100*mib, map[string]int{"s.png": 3 * mib})
	ctx := context.Background()
	node := fileNode(t, fsys, "s.png")
	p := make([]byte, 64<<10)
	for _, off := range []int64{0, mib + 12345, 3*mib - 64<<10} {
		if n, ok := fsys.headers.serve(ctx, node, p, off); !ok || n != len(p) || !bytes.Equal(p, pattern(3 * mib)[off:off+64<<10]) {
			t.Fatalf("offset %d: n=%d ok=%v", off, n, ok)
		}
	}
	if _, ranges := w.counts(); len(ranges) != 1 || ranges[0] != "RangeOption(0,3145727)" {
		t.Fatalf("fetched %v, want the whole file once", ranges)
	}
	if used := fsys.headers.Used(); used != hdrMeta+3*mib {
		t.Fatalf("store holds %d bytes", used)
	}
}

// Over 16 MB a PNG is not stored: nothing is fetched for it.
func TestHugePNGNotStored(t *testing.T) {
	fsys, w, _ := newHeaderFS(t, 100*mib, map[string]int{"big.png": 20 * mib})
	node := fileNode(t, fsys, "big.png")
	if _, ok := fsys.headers.serve(context.Background(), node, make([]byte, 64<<10), 0); ok {
		t.Fatal("served from the store")
	}
	if _, ranges := w.counts(); len(ranges) != 0 {
		t.Fatalf("fetched %v", ranges)
	}
}

// A PNG kept whole is not cut to its ends at the next start.
func TestWholeTypeNotTrimmed(t *testing.T) {
	fsys, _, dir := newHeaderFS(t, 100*mib, map[string]int{"s.png": 3 * mib})
	ctx := context.Background()
	node := fileNode(t, fsys, "s.png")
	p := make([]byte, 64<<10)
	if _, ok := fsys.headers.serve(ctx, node, p, 0); !ok {
		t.Fatal("not served")
	}
	_, id, _ := pcloudObject(ctx, node)
	hs, err := openHeaders(dir, 100*mib, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n := hs.trimWhole(ctx); n != 0 {
		t.Fatalf("trimmed %d", n)
	}
	if _, ok := hs.Get(id, 3*mib, hdrTime, mib, p); !ok {
		t.Fatal("middle of the PNG lost after a restart")
	}
}

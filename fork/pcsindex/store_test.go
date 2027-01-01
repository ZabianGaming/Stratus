package pcsindex

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/rclone/rclone/fs"
)

var t0 = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

// fakeEntry is a listed file or folder with a pCloud-style ID.
type fakeEntry struct {
	remote, id string
	folder     bool
	size       int64
	hash       uint64
}

func (e fakeEntry) Fs() fs.Info                       { return nil }
func (e fakeEntry) String() string                    { return e.remote }
func (e fakeEntry) Remote() string                    { return e.remote }
func (e fakeEntry) ModTime(context.Context) time.Time { return t0 }
func (e fakeEntry) Size() int64                       { return e.size }
func (e fakeEntry) ID() string                        { return e.id }
func (e fakeEntry) ContentHash() uint64               { return e.hash }

// fakeDir satisfies fs.Directory so Build sees a folder.
type fakeDir struct{ fakeEntry }

func (fakeDir) Items() int64 { return -1 }

func (e fakeEntry) entry() fs.DirEntry {
	if e.folder {
		return fakeDir{e}
	}
	return e
}

// fakeLister serves a tree; onListR runs before ListR answers.
type fakeLister struct {
	entries []fakeEntry
	err     error
	onListR func()
	lists   []string
	listRs  []string
	flushes int
}

// DirCacheFlush is the wrapped remote's folder-ID cache flush.
func (l *fakeLister) DirCacheFlush() { l.flushes++ }

func (l *fakeLister) ListR(ctx context.Context, dir string, cb fs.ListRCallback) error {
	l.listRs = append(l.listRs, dir)
	if l.onListR != nil {
		l.onListR()
	}
	if l.err != nil {
		return l.err
	}
	var out fs.DirEntries
	for _, e := range l.entries {
		if dir == "" || e.remote == dir || len(e.remote) > len(dir) && e.remote[:len(dir)+1] == dir+"/" {
			if e.remote != dir {
				out = append(out, e.entry())
			}
		}
	}
	return cb(out)
}

func (l *fakeLister) List(ctx context.Context, dir string) (fs.DirEntries, error) {
	l.lists = append(l.lists, dir)
	if l.err != nil {
		return nil, l.err
	}
	if dir != "" && !slices.ContainsFunc(l.entries, func(e fakeEntry) bool { return e.folder && e.remote == dir }) {
		return nil, fs.ErrorDirNotFound
	}
	var out fs.DirEntries
	for _, e := range l.entries {
		if path.Dir(e.remote) == dir || dir == "" && path.Dir(e.remote) == "." {
			out = append(out, e.entry())
		}
	}
	return out, nil
}

// fakeAPI returns diff IDs; Diff answers from a queue.
type fakeAPI struct {
	account string
	last    int64
	diffs   []fakeDiff
	froms   []int64
	mu      sync.Mutex
}

func (a *fakeAPI) Froms() []int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]int64(nil), a.froms...)
}

type fakeDiff struct {
	next  int64
	ev    []Event
	reset bool
	err   error
}

func (a *fakeAPI) Account(context.Context) (string, error) { return a.account, nil }
func (a *fakeAPI) DiffLast(context.Context) (int64, error) { return a.last, nil }
func (a *fakeAPI) Diff(ctx context.Context, from int64) (int64, []Event, bool, error) {
	a.mu.Lock()
	a.froms = append(a.froms, from)
	if len(a.diffs) == 0 {
		a.mu.Unlock()
		<-ctx.Done()
		return 0, nil, false, ctx.Err()
	}
	d := a.diffs[0]
	a.diffs = a.diffs[1:]
	a.mu.Unlock()
	return d.next, d.ev, d.reset, d.err
}

func tree() []fakeEntry {
	return []fakeEntry{
		{remote: "a", id: "d1", folder: true},
		{remote: "a/b", id: "d2", folder: true},
		{remote: "a/b/c.jpg", id: "f10", size: 100},
		{remote: "a/b/d.jpg", id: "f11", size: 200},
		{remote: "a/e.txt", id: "f12", size: 3},
		{remote: "x", id: "d3", folder: true},
		{remote: "x/y.mp4", id: "f13", size: 5000},
		{remote: "top.txt", id: "f14", size: 1},
	}
}

func built(t *testing.T) (*Store, *fakeLister, *fakeAPI) {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "pcloud.db"), "1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	src, api := &fakeLister{entries: tree()}, &fakeAPI{account: "1", last: 7}
	if err := Build(context.Background(), api, src, "d0", st); err != nil {
		t.Fatal(err)
	}
	src.listRs = nil
	return st, src, api
}

func names(items []Item) []string {
	var n []string
	for _, it := range items {
		n = append(n, it.Name)
	}
	sort.Strings(n)
	return n
}

func TestBuildThenLookup(t *testing.T) {
	st, _, _ := built(t)
	if !st.Ready() || st.Root() != "d0" || st.DiffID() != 7 {
		t.Fatalf("ready=%v root=%q diffid=%d", st.Ready(), st.Root(), st.DiffID())
	}
	it, ok := st.Lookup("a/b/c.jpg")
	if !ok || it.ID != "f10" || it.Parent != "d2" || it.Size != 100 || it.Folder || !it.Modified.Equal(t0) {
		t.Fatalf("lookup: %+v %v", it, ok)
	}
	if kids, ok := st.Children("a"); !ok || len(kids) != 2 || names(kids)[0] != "b" || names(kids)[1] != "e.txt" {
		t.Fatalf("children of a: %v %v", names(kids), ok)
	}
	if kids, ok := st.Children(""); !ok || len(kids) != 3 {
		t.Fatalf("root children: %v", names(kids))
	}
	if _, ok := st.Children("nope"); ok {
		t.Fatal("unknown folder reported")
	}
	if p, ok := st.PathOf("f13"); !ok || p != "x/y.mp4" {
		t.Fatalf("PathOf: %q %v", p, ok)
	}
	if p, ok := st.PathOf("d0"); !ok || p != "" {
		t.Fatalf("PathOf root: %q %v", p, ok)
	}
}

func TestOpenOtherAccountIsNotReady(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "pcloud.db")
	st, _ := Open(p, "1")
	if err := Build(context.Background(), &fakeAPI{account: "1", last: 3}, &fakeLister{entries: tree()}, "d0", st); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st, err := Open(p, "2")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if st.Ready() {
		t.Fatal("another account's index is ready")
	}
	if _, ok := st.Children("a"); ok {
		t.Fatal("another account's folders listed")
	}
}

func TestCorruptFileRebuilds(t *testing.T) {
	p := filepath.Join(t.TempDir(), "pcloud.db")
	os.WriteFile(p, []byte("this is not a database, not even close to one, padded to be long enough to be read"), 0o600)
	st, err := Open(p, "1")
	if err != nil {
		t.Fatalf("corrupt file: %v", err)
	}
	defer st.Close()
	if st.Ready() {
		t.Fatal("corrupt index ready")
	}
	if _, err := os.Stat(p + ".bad"); err != nil {
		t.Fatalf("corrupt file not kept as .bad: %v", err)
	}
}

func TestBuildFailureKeepsOldIndex(t *testing.T) {
	st, src, api := built(t)
	src.err, api.last = errors.New("network"), 99
	if err := Build(context.Background(), api, src, "d0", st); err == nil {
		t.Fatal("no error")
	}
	if _, ok := st.Lookup("a/b/c.jpg"); !ok || st.DiffID() != 7 || !st.Ready() {
		t.Fatalf("old index lost: diffid=%d", st.DiffID())
	}
}

func TestDiffIDRecordedBeforeListing(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "pcloud.db"), "1")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	api := &fakeAPI{account: "1", last: 7}
	src := &fakeLister{entries: tree(), onListR: func() { api.last = 8 }}
	if err := Build(context.Background(), api, src, "d0", st); err != nil {
		t.Fatal(err)
	}
	if st.DiffID() != 7 {
		t.Fatalf("diffid %d, want the one taken before listing (7)", st.DiffID())
	}
}

func TestReplaceChildrenKeepsMovedSubtree(t *testing.T) {
	st, _, _ := built(t)
	gone, err := st.ReplaceChildren("d1", []Item{
		{ID: "d2", Parent: "d1", Folder: true, Name: "x2", Modified: t0},
		{ID: "f12", Parent: "d1", Name: "e.txt", Size: 3, Modified: t0},
	})
	if err != nil || len(gone) != 0 {
		t.Fatalf("gone=%v err=%v", gone, err)
	}
	if it, ok := st.Lookup("a/x2/c.jpg"); !ok || it.ID != "f10" {
		t.Fatalf("child not under the new name: %+v %v", it, ok)
	}
	if _, ok := st.Lookup("a/b/c.jpg"); ok {
		t.Fatal("old path still resolves")
	}
}

func TestReplaceChildrenDropsDeletedSubtree(t *testing.T) {
	st, _, _ := built(t)
	gone, err := st.ReplaceChildren("d1", []Item{{ID: "f12", Parent: "d1", Name: "e.txt", Size: 3, Modified: t0}})
	if err != nil || len(gone) != 1 || gone[0] != "a/b" {
		t.Fatalf("gone=%v err=%v", gone, err)
	}
	for _, id := range []string{"d2", "f10", "f11"} {
		if _, ok := st.PathOf(id); ok {
			t.Fatalf("%s survived its folder's deletion", id)
		}
	}
	if kids, _ := st.Children("a"); len(kids) != 1 {
		t.Fatalf("children of a: %v", names(kids))
	}
}

func TestPutAndRemove(t *testing.T) {
	st, _, _ := built(t)
	if err := st.Put(Item{ID: "f20", Parent: "d3", Name: "new.jpg", Size: 9, Modified: t0}); err != nil {
		t.Fatal(err)
	}
	if it, ok := st.Lookup("x/new.jpg"); !ok || it.Size != 9 {
		t.Fatalf("put: %+v %v", it, ok)
	}
	// Put of a known ID under a new name moves it.
	if err := st.Put(Item{ID: "f20", Parent: "d1", Name: "moved.jpg", Size: 9, Modified: t0}); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Lookup("x/new.jpg"); ok {
		t.Fatal("old entry left behind")
	}
	if err := st.Remove("d3"); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.PathOf("f13"); ok {
		t.Fatal("removed folder's file survived")
	}
	if _, ok := st.Lookup("a/moved.jpg"); !ok {
		t.Fatal("moved file lost")
	}
}

func TestLockedFileIsAnError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "pcloud.db")
	st, err := Open(p, "1")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := Open(p, "1"); err == nil {
		t.Fatal("second open of a locked index succeeded")
	}
}

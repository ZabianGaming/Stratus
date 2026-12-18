package pcsindex

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/rclone/rclone/backend/memory"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/object"
)

// idFs is a memory remote whose objects carry pCloud-style IDs, like pcloud's.
type idFs struct {
	fs.Fs
	mu   sync.Mutex
	ids  map[string]string
	next int
}

type idObj struct {
	fs.Object
	id string
}

func (o idObj) ID() string { return o.id }

func (w *idFs) idFor(remote string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if id, ok := w.ids[remote]; ok {
		return id
	}
	w.next++
	id := "f" + string(rune('0'+w.next%10)) + "00" + string(rune('0'+w.next/10))
	w.ids[remote] = id
	return id
}

func (w *idFs) NewObject(ctx context.Context, remote string) (fs.Object, error) {
	o, err := w.Fs.NewObject(ctx, remote)
	if err != nil {
		return nil, err
	}
	return idObj{o, w.idFor(remote)}, nil
}

func (w *idFs) Put(ctx context.Context, in io.Reader, src fs.ObjectInfo, options ...fs.OpenOption) (fs.Object, error) {
	o, err := w.Fs.Put(ctx, in, src, options...)
	if err != nil {
		return nil, err
	}
	return idObj{o, w.idFor(src.Remote())}, nil
}

// indexed builds an index from tree() over a memory remote holding the same files.
func indexed(t *testing.T, build bool) (*Fs, *fakeLister, *fakeAPI) {
	t.Helper()
	ctx := context.Background()
	mem, err := fs.NewFs(ctx, ":memory:"+strings.ReplaceAll(t.Name(), "/", "_"))
	if err != nil {
		t.Fatal(err)
	}
	w := &idFs{Fs: mem, ids: map[string]string{}}
	src, api := &fakeLister{entries: tree()}, &fakeAPI{account: "1", last: 7}
	for _, e := range src.entries {
		if !e.folder {
			body := strings.Repeat("x", int(e.size))
			info := object.NewStaticObjectInfo(e.remote, t0, e.size, true, nil, nil)
			if _, err := mem.Put(ctx, strings.NewReader(body), info); err != nil {
				t.Fatal(err)
			}
			w.ids[e.remote] = e.id
		}
	}
	f, err := newIndexFs(ctx, "idx", w, src, api, "d0", filepath.Join(t.TempDir(), "pcloud.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Shutdown(ctx) })
	if build {
		if err := Build(ctx, api, src, "d0", f.st); err != nil {
			t.Fatal(err)
		}
		src.listRs = nil
	}
	return f, src, api
}

func TestListServedFromIndex(t *testing.T) {
	f, src, _ := indexed(t, true)
	entries, err := f.List(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Remote())
		if ider, ok := e.(fs.IDer); !ok || ider.ID() == "" {
			t.Fatalf("%s has no ID", e.Remote())
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"a/b", "a/e.txt"}) {
		t.Fatalf("listed %v", got)
	}
	if len(src.lists) != 0 || len(src.listRs) != 0 {
		t.Fatalf("listing reached the remote: %v %v", src.lists, src.listRs)
	}
	if _, err := f.List(context.Background(), "nope"); err != fs.ErrorDirNotFound {
		t.Fatalf("unknown folder: %v", err)
	}
}

func TestOpenReadsThroughWrapped(t *testing.T) {
	f, _, _ := indexed(t, true)
	o, err := f.NewObject(context.Background(), "a/b/d.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if o.Size() != 200 || o.(fs.IDer).ID() != "f11" {
		t.Fatalf("size %d id %v", o.Size(), o.(fs.IDer).ID())
	}
	rc, err := o.Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != strings.Repeat("x", 200) {
		t.Fatalf("content %q", b)
	}
	if _, err := f.NewObject(context.Background(), "a/b"); err == nil {
		t.Fatal("folder returned as an object")
	}
}

func TestPutUpdatesIndex(t *testing.T) {
	f, src, _ := indexed(t, true)
	info := object.NewStaticObjectInfo("x/new.jpg", t0, 4, true, nil, nil)
	if _, err := f.Put(context.Background(), bytes.NewReader([]byte("abcd")), info); err != nil {
		t.Fatal(err)
	}
	entries, _ := f.List(context.Background(), "x")
	found := false
	for _, e := range entries {
		found = found || e.Remote() == "x/new.jpg"
	}
	if !found || len(src.lists) != 0 {
		t.Fatalf("new file not listed at once from the index (lists %v)", src.lists)
	}
	o, _ := f.NewObject(context.Background(), "x/new.jpg")
	if err := o.Remove(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.NewObject(context.Background(), "x/new.jpg"); err != fs.ErrorObjectNotFound {
		t.Fatalf("removed file still indexed: %v", err)
	}
}

func TestNotBuiltDelegates(t *testing.T) {
	f, _, _ := indexed(t, false)
	entries, err := f.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("delegated listing: %v", entries)
	}
}

func TestLockedIndexRunsWithout(t *testing.T) {
	f, _, _ := indexed(t, true)
	g, err := newIndexFs(context.Background(), "idx2", f.Fs, &fakeLister{entries: tree()}, &fakeAPI{account: "1"}, "d0", f.path)
	if err != nil {
		t.Fatalf("a locked index must not fail the remote: %v", err)
	}
	if g.st != nil {
		t.Fatal("second process got the index")
	}
	if entries, err := g.List(context.Background(), ""); err != nil || len(entries) != 3 {
		t.Fatalf("delegating list: %v %v", entries, err)
	}
}

func TestChangeNotifyReportsChangedFolders(t *testing.T) {
	backoffMin, backoffMax = time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { backoffMin, backoffMax = 2*time.Second, 5*time.Minute })
	f, src, api := indexed(t, true)
	moveEntry(src, "a/b/c.jpg", "x/c.jpg")
	api.diffs = []fakeDiff{{next: 8, ev: []Event{{Kind: "modifyfile", ID: "f10", Parent: "d3"}}}}
	var mu sync.Mutex
	got := map[string]fs.EntryType{}
	ch := make(chan time.Duration)
	f.ChangeNotify(context.Background(), func(p string, ty fs.EntryType) { mu.Lock(); got[p] = ty; mu.Unlock() }, ch)
	defer close(ch)
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n >= 2 {
			break
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if got["x"] != fs.EntryDirectory || got["a/b"] != fs.EntryDirectory {
		t.Fatalf("notified %v", got)
	}
}

// The backend registers with its own overview, so starting pcs-rclone logs no
// "internal error: no overview data found".
func TestRegisteredWithOverview(t *testing.T) {
	ri, err := fs.Find("pcsindex")
	if err != nil || ri.Overview == nil || ri.Overview.Backend != "pcsindex" {
		t.Fatalf("registration: %v %+v", err, ri)
	}
}

// A remote the index cannot serve (not pCloud, or with a path) is returned as is.
func TestNonPcloudRemoteIsServedDirectly(t *testing.T) {
	f, err := fs.NewFs(context.Background(), ":pcsindex,remote=':memory:',index_path='"+filepath.Join(t.TempDir(), "x.db")+"':")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := f.(*Fs); ok {
		t.Fatalf("got %T, want the memory remote itself", f)
	}
}

// countFs counts listings and lookups on the wrapped remote.
type countFs struct {
	*idFs
	mu          sync.Mutex
	lists, objs int
}

func (c *countFs) List(ctx context.Context, dir string) (fs.DirEntries, error) {
	c.mu.Lock()
	c.lists++
	c.mu.Unlock()
	entries, err := c.idFs.Fs.List(ctx, dir)
	for i, e := range entries {
		if o, ok := e.(fs.Object); ok {
			entries[i] = idObj{o, c.idFor(o.Remote())}
		}
	}
	return entries, err
}

func (c *countFs) NewObject(ctx context.Context, remote string) (fs.Object, error) {
	c.mu.Lock()
	c.objs++
	c.mu.Unlock()
	return c.idFs.NewObject(ctx, remote)
}

// Opening files listed from the index finds their pCloud objects with one
// listing per folder: pcloud's NewObject lists the whole parent folder each
// time, which would be one listing per photo opened.
func TestOpeningFilesListsEachFolderOnce(t *testing.T) {
	f, _, _ := indexed(t, true)
	c := &countFs{idFs: f.Fs.(*idFs)}
	f.Fs = c
	for _, name := range []string{"a/b/c.jpg", "a/b/d.jpg", "a/b/c.jpg"} {
		o, err := f.NewObject(context.Background(), name)
		if err != nil {
			t.Fatal(err)
		}
		rc, err := o.Open(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		rc.Close()
	}
	if c.lists != 1 || c.objs != 0 {
		t.Fatalf("wrapped listings %d, lookups %d: want one listing of a/b", c.lists, c.objs)
	}
}

// The background fill (fork P-16) takes the indexed files it keeps, newest first.
func TestNewestFilesOrderAndFilter(t *testing.T) {
	f, _, _ := indexed(t, true)
	st := f.st
	st.Put(Item{ID: "f60", Parent: "d3", Name: "new.jpg", Size: 5, Modified: t0.Add(time.Hour)})
	st.Put(Item{ID: "f61", Parent: "d2", Name: "old.jpg", Size: 5, Modified: t0.Add(-time.Hour)})
	got := f.NewestFiles(func(name string) bool { return strings.HasSuffix(name, ".jpg") })
	var names []string
	for _, o := range got {
		names = append(names, o.Remote())
		if o.(fs.IDer).ID() == "" {
			t.Fatalf("%s without ID", o.Remote())
		}
	}
	want := []string{"x/new.jpg", "a/b/c.jpg", "a/b/d.jpg", "a/b/old.jpg"}
	if !slices.Equal(names[:1], want[:1]) || names[len(names)-1] != "a/b/old.jpg" || len(names) != 4 {
		t.Fatalf("got %v, want newest first, only .jpg: %v", names, want)
	}
	g, _, _ := indexed(t, false)
	if g.NewestFiles(func(string) bool { return true }) != nil {
		t.Fatal("files before the index is built")
	}
}

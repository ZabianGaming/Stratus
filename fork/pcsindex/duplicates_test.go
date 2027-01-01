package pcsindex

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

// sumAPI answers checksums from a table; a file without one is an API error.
type sumAPI struct {
	fakeAPI
	smu    sync.Mutex
	files  map[string]Checksum
	errs   map[string]error
	asked  []string
	active int
	block  chan struct{}
	onAsk  func(id string)
}

func (a *sumAPI) Checksum(ctx context.Context, id string) (Checksum, error) {
	a.smu.Lock()
	a.asked = append(a.asked, id)
	a.active++
	if a.active > 1 {
		panic("checksums asked for in parallel")
	}
	c, ok := a.files[id]
	err := a.errs[id]
	a.smu.Unlock()
	defer func() { a.smu.Lock(); a.active--; a.smu.Unlock() }()
	if a.onAsk != nil {
		a.onAsk(id)
	}
	if a.block != nil {
		select {
		case <-a.block:
		case <-ctx.Done():
			return Checksum{}, ctx.Err()
		}
	}
	if err == nil && !ok {
		err = &refusedError{2009, "File not found."}
	}
	return c, err
}

func (a *sumAPI) Asked() []string {
	a.smu.Lock()
	defer a.smu.Unlock()
	return append([]string(nil), a.asked...)
}

func dupItems() []Item {
	return []Item{
		{ID: "d1", Parent: "d0", Folder: true, Name: "Photos", Modified: t0},
		{ID: "d2", Parent: "d1", Folder: true, Name: "Import", Modified: t0},
		// The same content three times, across folders and names.
		{ID: "f1", Parent: "d1", Name: "a.jpg", Size: 100, Hash: 7, Modified: day(2)},
		{ID: "f2", Parent: "d2", Name: "a copy.jpg", Size: 100, Hash: 7, Modified: day(1)},
		{ID: "f3", Parent: "d0", Name: "b.jpg", Size: 100, Hash: 7, Modified: day(3)},
		// Same size, other content. Same hash, other size.
		{ID: "f4", Parent: "d0", Name: "c.jpg", Size: 100, Hash: 8, Modified: t0},
		{ID: "f5", Parent: "d0", Name: "d.jpg", Size: 101, Hash: 7, Modified: t0},
		// Listing hashes that collide: the checksums differ.
		{ID: "f6", Parent: "d0", Name: "e.bin", Size: 5000, Hash: 9, Modified: t0},
		{ID: "f7", Parent: "d1", Name: "f.bin", Size: 5000, Hash: 9, Modified: t0},
		// A pair that frees more than the three photos.
		{ID: "f8", Parent: "d0", Name: "g.mp4", Size: 900, Hash: 10, Modified: t0},
		{ID: "f9", Parent: "d1", Name: "g.mp4", Size: 900, Hash: 10, Modified: t0},
		// Never duplicates: empty files, files without a hash, files outside the top.
		{ID: "f10", Parent: "d0", Name: "empty1", Hash: 11, Modified: t0},
		{ID: "f11", Parent: "d0", Name: "empty2", Hash: 11, Modified: t0},
		{ID: "f12", Parent: "d0", Name: "new1", Size: 50, Modified: t0},
		{ID: "f13", Parent: "d0", Name: "new2", Size: 50, Modified: t0},
		{ID: "f14", Parent: "d99", Name: "lost", Size: 100, Hash: 8, Modified: t0},
	}
}

func dupSums() map[string]Checksum {
	m := map[string]Checksum{}
	for _, it := range dupItems() {
		if it.Hash != 0 {
			m[it.ID] = Checksum{Sum: fmt.Sprint("sha1:", it.Hash, "-", it.Size), Hash: it.Hash, Size: it.Size}
		}
	}
	c := m["f7"]
	c.Sum = "sha1:different"
	m["f7"] = c
	return m
}

func dupFs(t *testing.T, items []Item) (*Fs, *sumAPI) {
	t.Helper()
	checksumPause = 0
	t.Cleanup(func() { checksumPause = 250 * time.Millisecond })
	api := &sumAPI{files: dupSums(), errs: map[string]error{}}
	f := &Fs{st: searchStore(t, items), api: api}
	t.Cleanup(f.stopScan)
	return f, api
}

func dups(t testing.TB, f *Fs, q DupQuery) Duplicates {
	t.Helper()
	r, err := f.Duplicates(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// scan starts a scan and waits until it is no longer running.
func scan(t *testing.T, f *Fs) Duplicates {
	t.Helper()
	dups(t, f, DupQuery{Scan: "start"})
	return scanned(t, f)
}

func scanned(t *testing.T, f *Fs) Duplicates {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if r := dups(t, f, DupQuery{}); !r.Scan.Running {
			return r
		} else if time.Now().After(end) {
			t.Fatalf("still scanning: %+v", r)
		}
	}
}

func groupPaths(r Duplicates) (out []string) {
	for _, g := range r.Groups {
		var p []string
		for _, f := range g.Files {
			p = append(p, f.Remote)
		}
		out = append(out, strings.Join(p, "|"))
	}
	return out
}

func TestDuplicatesAreConfirmedByChecksum(t *testing.T) {
	f, api := dupFs(t, dupItems())
	// Before a scan nothing is called a duplicate and pCloud is not asked.
	if r := dups(t, f, DupQuery{}); r.State != SearchReady || len(r.Groups) != 0 || r.Groups == nil || r.Unchecked != 7 || r.Unknown != 2 || r.Scan.Running {
		t.Fatalf("before: %+v", r)
	}
	if len(api.Asked()) != 0 {
		t.Fatal("reading the results asked pCloud")
	}
	r := scan(t, f)
	// Most freed first; a group's oldest copy first.
	want := []string{"Photos/g.mp4|g.mp4", "Photos/Import/a copy.jpg|Photos/a.jpg|b.jpg"}
	if got := groupPaths(r); !slices.Equal(got, want) {
		t.Fatalf("groups %q, want %q", got, want)
	}
	if r.Total != 2 || r.ExtraFiles != 3 || r.ExtraSize != 1100 || r.Groups[1].Extra != 200 || r.Groups[1].Size != 100 || r.Unchecked != 0 {
		t.Fatalf("totals %+v", r)
	}
	if r.Scan.Stopped != "" || r.Scan.Checked != 7 || r.Scan.Total != 7 || r.Scan.Skipped != 0 {
		t.Fatalf("scan %+v", r.Scan)
	}
	// Only candidates were asked about, the largest first.
	asked := api.Asked()
	slices.Sort(asked[2:4])
	if !slices.Equal(asked, []string{"f6", "f7", "f8", "f9", "f1", "f2", "f3"}) {
		t.Fatalf("asked %v", asked)
	}
	// Checksums are kept: a second scan asks nothing.
	scan(t, f)
	if n := len(api.Asked()); n != 7 {
		t.Fatalf("%d requests after a second scan", n)
	}
}

// The list follows the index: a deleted or edited copy is no longer shown.
func TestDuplicatesFollowChanges(t *testing.T) {
	f, api := dupFs(t, dupItems())
	scan(t, f)
	if err := f.st.Remove("f8"); err != nil {
		t.Fatal(err)
	}
	edited := Item{ID: "f3", Parent: "d0", Name: "b.jpg", Size: 100, Modified: day(3)} // no hash yet
	if err := f.st.Put(edited); err != nil {
		t.Fatal(err)
	}
	if got := groupPaths(dups(t, f, DupQuery{})); !slices.Equal(got, []string{"Photos/Import/a copy.jpg|Photos/a.jpg"}) {
		t.Fatalf("after a delete and an edit: %q", got)
	}
	// The edit's new hash matches the group again: its old checksum may not vouch for it
	// under another hash, and a changed hash needs a new check.
	edited.Hash = 8
	if err := f.st.Put(edited); err != nil {
		t.Fatal(err)
	}
	if r := dups(t, f, DupQuery{}); r.Unchecked != 2 || len(r.Groups) != 1 {
		t.Fatalf("after the feed: %+v", r)
	}
	api.files["f3"] = Checksum{Sum: "sha1:8-100", Hash: 8, Size: 100}
	if got := groupPaths(scan(t, f)); !slices.Equal(got, []string{"Photos/Import/a copy.jpg|Photos/a.jpg", "c.jpg|b.jpg"}) {
		t.Fatalf("after another scan: %q", got)
	}
}

// pCloud's answer is for other content than the index has: the file changed.
func TestChangedDuringScanIsNotADuplicate(t *testing.T) {
	f, api := dupFs(t, dupItems())
	c := api.files["f9"]
	c.Hash = 999
	api.files["f9"] = c
	// And one that changes in the index before its turn is not asked about.
	api.onAsk = func(id string) {
		if id == "f6" {
			f.st.Remove("f1")
		}
	}
	r := scan(t, f)
	if got := groupPaths(r); !slices.Equal(got, []string{"Photos/Import/a copy.jpg|b.jpg"}) || r.Scan.Skipped != 2 {
		t.Fatalf("%q, %+v", got, r.Scan)
	}
	if slices.Contains(api.Asked(), "f1") {
		t.Fatal("asked about a file that was gone")
	}
}

func TestScanErrors(t *testing.T) {
	for name, c := range map[string]struct {
		err     error
		stopped string
		asked   int // f6 fails; then these many requests in total
		again   int // and after another start
	}{
		"one file refused": {&refusedError{2009, "File not found."}, "", 7, 8},
		"rate limit":       {ErrRateLimited, "limited", 1, 1},
		"log-in refused":   {ErrAuth, "login", 1, 1},
	} {
		f, api := dupFs(t, dupItems())
		api.errs["f6"] = c.err
		r := scan(t, f)
		if r.Scan.Stopped != c.stopped || len(api.Asked()) != c.asked {
			t.Errorf("%s: %+v after %d requests", name, r.Scan, len(api.Asked()))
		}
		if r = scan(t, f); r.Scan.Stopped != c.stopped || len(api.Asked()) != c.again {
			t.Errorf("%s, started again: %+v after %d requests", name, r.Scan, len(api.Asked()))
		}
	}
	// pCloud out of reach: give up after a few tries instead of going through every file.
	f, api := dupFs(t, dupItems())
	for id := range api.files {
		api.errs[id] = errors.New("no route")
	}
	if r := scan(t, f); r.Scan.Stopped != "failed" || len(api.Asked()) != 3 {
		t.Errorf("offline: %+v after %d requests", r.Scan, len(api.Asked()))
	}
}

func TestScanStopsAndContinues(t *testing.T) {
	f, api := dupFs(t, dupItems())
	api.block = make(chan struct{})
	if r := dups(t, f, DupQuery{Scan: "start"}); !r.Scan.Running || r.Scan.Total != 7 {
		t.Fatalf("started: %+v", r.Scan)
	}
	dups(t, f, DupQuery{Scan: "start"}) // one scan at a time
	api.block <- struct{}{}
	api.block <- struct{}{}
	for len(api.Asked()) < 3 {
		time.Sleep(time.Millisecond)
	}
	if r := dups(t, f, DupQuery{Scan: "stop"}); r.Scan.Running || r.Scan.Stopped != "stopped" || r.Unchecked != 5 {
		t.Fatalf("stopped: %+v, %d unchecked", r.Scan, r.Unchecked)
	}
	api.block = nil
	if r := scan(t, f); len(r.Groups) != 2 || r.Scan.Total != 5 {
		t.Fatalf("continued: %+v", r)
	}
	if n := len(api.Asked()); n != 8 { // 3, then the 5 left
		t.Fatalf("%d requests", n)
	}
}

func TestDuplicatePagesAndLongGroups(t *testing.T) {
	var items []Item
	f0 := func(id int, size int64) Item {
		return Item{ID: fmt.Sprint("f", id), Parent: "d0", Name: fmt.Sprintf("n%05d", id), Size: size, Hash: uint64(size), Modified: t0}
	}
	n := 0
	for g := 1; g <= 120; g++ {
		for range 2 {
			n++
			items = append(items, f0(n, int64(g)))
		}
	}
	for range 130 {
		n++
		items = append(items, f0(n, 1000))
	}
	f, api := dupFs(t, items)
	for _, it := range items {
		api.files[it.ID] = Checksum{Sum: fmt.Sprint(it.Hash), Hash: it.Hash, Size: it.Size}
	}
	r := scan(t, f)
	if len(r.Groups) != 50 || r.Total != 121 || len(r.Groups[0].Files) != 100 || r.Groups[0].MoreFiles != 30 || r.Groups[0].Extra != 129000 {
		t.Fatalf("%d groups of %d, first %d files and %d more", len(r.Groups), r.Total, len(r.Groups[0].Files), r.Groups[0].MoreFiles)
	}
	if r := dups(t, f, DupQuery{Offset: 100}); len(r.Groups) != 21 || r.Groups[20].Size != 1 {
		t.Fatalf("last page: %d groups", len(r.Groups))
	}
	if r := dups(t, f, DupQuery{Offset: 500}); r.Groups == nil || len(r.Groups) != 0 || r.Total != 121 {
		t.Fatalf("past the end: %+v", r)
	}
	for _, q := range []DupQuery{{Offset: -1}, {Scan: "delete"}} {
		if _, err := f.Duplicates(context.Background(), q); err == nil {
			t.Errorf("accepted %+v", q)
		}
	}
}

func TestDuplicatesWithoutIndex(t *testing.T) {
	if r := dups(t, &Fs{}, DupQuery{Scan: "start"}); r.State != SearchNone {
		t.Fatalf("no index: %+v", r)
	}
	f, src, _ := indexed(t, false)
	if r := dups(t, f, DupQuery{Scan: "start"}); r.State != SearchBuilding || r.Scan.Running || len(src.listRs) != 0 {
		t.Fatalf("building: %+v", r)
	}
	// Hashes not listed yet: the answer says so and no scan starts.
	g, api := dupFs(t, dupItems())
	if err := g.st.setMeta("listed", "1"); err != nil {
		t.Fatal(err)
	}
	if r := dups(t, g, DupQuery{Scan: "start"}); !r.Hashing || r.Scan.Running || len(api.Asked()) != 0 {
		t.Fatalf("hashing: %+v", r)
	}
}

// Shutdown ends a running scan before the index closes.
func TestShutdownStopsScan(t *testing.T) {
	f, _, _ := indexed(t, true)
	api := &sumAPI{block: make(chan struct{})}
	f.api = api
	for i, p := range []string{"f10", "f11"} {
		if err := f.st.Put(Item{ID: p, Parent: "d2", Name: fmt.Sprint(i), Size: 5, Hash: 5}); err != nil {
			t.Fatal(err)
		}
	}
	if r := dups(t, f, DupQuery{Scan: "start"}); !r.Scan.Running {
		t.Fatalf("%+v", r)
	}
	done := make(chan struct{})
	go func() { f.Shutdown(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown hangs on the scan")
	}
}

// Another account's checksums go with its index.
func TestChecksumsAreWipedWithTheAccount(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.db")
	st, err := Open(p, "1")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.saveSum("f1", savedSum{Hash: 7, Size: 100, Sum: "a"}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if st, err = Open(p, "2"); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if n := st.sumCount(t); n != 0 {
		t.Fatalf("%d checksums of the other account", n)
	}
}

func (st *Store) sumCount(t *testing.T) (n int) {
	t.Helper()
	_ = st.db.View(func(tx *bolt.Tx) error { n = tx.Bucket(bSums).Stats().KeyN; return nil })
	return n
}

func TestAPIChecksum(t *testing.T) {
	meta := `"metadata":{"id":"f5","fileid":5,"name":"x","size":3,"hash":18446744073709551557}`
	body := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/checksumfile" || r.URL.Query().Get("fileid") != "5" {
			t.Errorf("request %s", r.URL)
		}
		w.Write([]byte(body))
	}))
	defer srv.Close()
	a := newRestAPI(srv.Client(), srv.URL)
	ask := func(b string) (Checksum, error) { body = b; return a.Checksum(context.Background(), "f5") }
	if c, err := ask(`{"result":0,"sha1":"aa","md5":"bb",` + meta + `}`); err != nil || c != (Checksum{"sha1:aa", 18446744073709551557, 3}) {
		t.Fatalf("US: %+v %v", c, err)
	}
	if c, err := ask(`{"result":0,"sha1":"aa","sha256":"cc",` + meta + `}`); err != nil || c.Sum != "sha256:cc" {
		t.Fatalf("Europe: %+v %v", c, err)
	}
	var refused *refusedError
	for b, bad := range map[string]func(error) bool{
		`{"result":0}`:              func(err error) bool { return err != nil },
		`{"result":0,` + meta + `}`: func(err error) bool { return err != nil }, // no checksum at all
		`{"result":0,"sha1":"aa","metadata":{"fileid":6}}`: func(err error) bool { return err != nil },
		`{"result":2009,"error":"File not found."}`:        func(err error) bool { return errors.As(err, &refused) },
		`{"result":5000,"error":"Internal error."}`:        func(err error) bool { return err != nil && !errors.As(err, &refused) },
		`{"result":4000,"error":"Too many."}`:              func(err error) bool { return errors.Is(err, ErrRateLimited) },
		`{"result":2000,"error":"Log in failed."}`:         func(err error) bool { return errors.Is(err, ErrAuth) },
	} {
		if _, err := ask(b); !bad(err) {
			t.Errorf("%s: %v", b, err)
		}
	}
	if _, err := a.Checksum(context.Background(), "d5"); err == nil {
		t.Error("a folder ID accepted")
	}
}

func BenchmarkDuplicates54k(b *testing.B) {
	items := many(54000)
	for i := range items {
		if !items[i].Folder {
			items[i].Hash, items[i].Size = uint64(i/5+1), 1000 // everything in groups of up to five
		}
	}
	f := &Fs{st: searchStore(b, items)}
	for b.Loop() {
		dups(b, f, DupQuery{})
	}
}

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

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/object"
	"github.com/rclone/rclone/lib/encoder"
)

// folderServer is pCloud's listfolder for a small account: it refuses a recursive
// listing of folder 0, as pCloud does. Requests are recorded as "id" or "id/r".
type folderServer struct {
	mu     sync.Mutex
	asked  []string
	answer map[string][]string // request → answers in turn; the last repeats
}

const listDate = `"modified":"Fri, 18 Dec 2026 10:00:00 +0000"`

func file(id int, name string, size int, hash uint64) string {
	return fmt.Sprintf(`{"id":"f%d","fileid":%d,"name":%q,"size":%d,"hash":%d,%s}`, id, id, name, size, hash, listDate)
}

func folder(id int, name string, in ...string) string {
	return fmt.Sprintf(`{"id":"d%d","folderid":%d,"isfolder":true,"name":%q,%s,"contents":[%s]}`, id, id, name, listDate, strings.Join(in, ","))
}

func listed(f string) string { return `{"result":0,"metadata":` + f + `}` }

func (s *folderServer) start(t *testing.T) *restAPI {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.Query().Get("folderid")
		if r.URL.Query().Get("recursive") == "1" {
			key += "/r"
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.asked = append(s.asked, key)
		a := s.answer[key]
		switch {
		case r.URL.Path != "/listfolder" || key == "0/r":
			w.Write([]byte(`{"result":1101,"error":"Invalid request."}`))
		case len(a) == 0:
			w.Write([]byte(`{"result":2005,"error":"Directory does not exist."}`))
		default:
			w.Write([]byte(a[0]))
			if len(a) > 1 {
				s.answer[key] = a[1:]
			}
		}
	}))
	t.Cleanup(srv.Close)
	listRetryWait = time.Millisecond
	t.Cleanup(func() { listRetryWait = time.Second })
	a := newRestAPI(srv.Client(), srv.URL)
	a.enc = encoder.Display | encoder.EncodeBackSlash | encoder.EncodeInvalidUtf8
	return a
}

func listerOver(t *testing.T, a *restAPI, root string) (*apiLister, *Store) {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "l.db"), "1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &apiLister{api: a, st: st, root: root}, st
}

// The whole account takes one request for the top and one per top folder, and
// every file keeps pCloud's content hash, including ones above 2^63.
func TestBuildFromAccountRootKeepsHashes(t *testing.T) {
	const big = uint64(18446744073709551557)
	s := &folderServer{answer: map[string][]string{
		"0":   {listed(folder(0, "/", folder(1, "a"), folder(3, "x"), file(20, "top.txt", 4, 9)))},
		"1/r": {listed(folder(1, "a", folder(2, "b", file(10, "c＼d.jpg", 100, big)), file(12, "nohash", 3, 0)))},
		"3/r": {listed(folder(3, "x"))},
	}}
	l, st := listerOver(t, s.start(t), "d0")
	if err := Build(context.Background(), &fakeAPI{last: 7}, l, "d0", st); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.asked, []string{"0", "1/r", "3/r"}) {
		t.Fatalf("asked %v", s.asked)
	}
	// Names are decoded as the wrapped remote decodes them.
	it, ok := st.Lookup(`a/b/c\d.jpg`)
	if !ok || it.Hash != big || it.ID != "f10" || it.Size != 100 || !it.Modified.Equal(t0) {
		t.Fatalf("nested file %+v %v", it, ok)
	}
	if it, _ := st.Lookup("top.txt"); it.Hash != 9 {
		t.Fatalf("top file %+v", it)
	}
	if it, ok := st.Lookup("a/nohash"); !ok || it.Hash != 0 {
		t.Fatalf("file without a hash %+v %v", it, ok)
	}
}

func TestScopedRootAndRefreshListByID(t *testing.T) {
	s := &folderServer{answer: map[string][]string{
		"5/r": {listed(folder(5, "sandbox", folder(1, "a", file(10, "c", 1, 7))))},
		"1":   {listed(folder(1, "a", file(10, "c", 1, 8), folder(6, "new")))},
		"6/r": {listed(folder(6, "new", file(11, "n", 1, 9)))},
	}}
	l, st := listerOver(t, s.start(t), "d5")
	if err := Build(context.Background(), &fakeAPI{}, l, "d5", st); err != nil {
		t.Fatal(err)
	}
	if _, err := Refresh(context.Background(), l, st, []string{"d1"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.asked, []string{"5/r", "1", "6/r"}) {
		t.Fatalf("asked %v", s.asked)
	}
	a, _ := st.Lookup("a/c")
	b, _ := st.Lookup("a/new/n")
	if a.Hash != 8 || b.Hash != 9 {
		t.Fatalf("hashes %d, %d", a.Hash, b.Hash)
	}
}

// An answer that is not the folder asked for must never read as an empty folder.
func TestListingFailsClosed(t *testing.T) {
	for name, body := range map[string]string{
		"empty answer":   `{"result":0}`,
		"another folder": listed(folder(9, "other")),
		"a file":         listed(file(5, "f", 1, 1)),
	} {
		s := &folderServer{answer: map[string][]string{"5": {body}}}
		l, _ := listerOver(t, s.start(t), "d5")
		if e, err := l.List(context.Background(), ""); err == nil {
			t.Errorf("%s: listed %d entries without an error", name, len(e))
		}
	}
	// A failure in one top folder fails the whole listing.
	s := &folderServer{answer: map[string][]string{"0": {listed(folder(0, "/", folder(1, "a")))}}}
	l, _ := listerOver(t, s.start(t), "d0")
	if err := l.ListR(context.Background(), "", func(fs.DirEntries) error { t.Error("partial listing delivered"); return nil }); err == nil {
		t.Error("a missing top folder was accepted")
	}
}

func TestListingErrorsAndRetries(t *testing.T) {
	fault := `{"result":5000,"error":"Internal error."}`
	ok := listed(folder(5, "x", file(1, "a", 1, 1)))
	for name, c := range map[string]struct {
		answers []string
		want    error
		asked   int
	}{
		"deleted folder":        {nil, fs.ErrorDirNotFound, 1},
		"log-in refused":        {[]string{`{"result":2000,"error":"Log in failed."}`}, ErrAuth, 1},
		"rate limit":            {[]string{`{"result":4000,"error":"Too many."}`}, ErrRateLimited, 1},
		"fault, then an answer": {[]string{fault, ok}, nil, 2},
		"lasting fault":         {[]string{fault}, errAny, 3},
	} {
		s := &folderServer{answer: map[string][]string{"5": c.answers}}
		l, _ := listerOver(t, s.start(t), "d5")
		_, err := l.List(context.Background(), "")
		if !errors.Is(err, c.want) && !(c.want == errAny && err != nil) || len(s.asked) != c.asked {
			t.Errorf("%s: %v after %d requests, want %v after %d", name, err, len(s.asked), c.want, c.asked)
		}
	}
}

var errAny = errors.New("any")

// An index saved before hashes were kept is listed again once, at the next start,
// and keeps serving meanwhile.
func TestOldIndexIsListedOnceForHashes(t *testing.T) {
	st, src, api := built(t)
	for i := range src.entries {
		src.entries[i].hash = uint64(i + 1)
	}
	if !st.Hashed() {
		t.Fatal("a new index must count as hashed")
	}
	// What an older version leaves behind: a full listing without the mark.
	if err := st.setMeta("listed", fmt.Sprint(time.Now().Unix()-5)); err != nil {
		t.Fatal(err)
	}
	if st.Hashed() {
		t.Fatal("an older version's listing counts as hashed")
	}
	if _, ok := st.Lookup("a/b/c.jpg"); !ok {
		t.Fatal("the old index stopped serving")
	}
	src.listRs = nil
	api.diffs = []fakeDiff{{next: 8}, {next: 9}}
	follow(t, st, src, api, func() bool { return len(api.Froms()) >= 3 })
	if len(src.listRs) != 1 || !st.Hashed() {
		t.Fatalf("listed in full %d times, hashed %v", len(src.listRs), st.Hashed())
	}
	if it, _ := st.Lookup("a/b/c.jpg"); it.Hash == 0 {
		t.Fatal("no hash after the listing")
	}
}

// A write through the drive leaves the new content's hash unknown, even with the
// same size and time: the old one must not stay.
func TestDriveWriteClearsHash(t *testing.T) {
	f, src, api := indexed(t, false)
	for i := range src.entries {
		src.entries[i].hash = 77
	}
	ctx := context.Background()
	if err := Build(ctx, api, src, "d0", f.st); err != nil {
		t.Fatal(err)
	}
	o, err := f.NewObject(ctx, "a/e.txt")
	if err != nil {
		t.Fatal(err)
	}
	if it, _ := f.st.Lookup("a/e.txt"); it.Hash != 77 {
		t.Fatalf("before: %+v", it)
	}
	if err := o.Update(ctx, strings.NewReader("new"), o); err != nil {
		t.Fatal(err)
	}
	if it, _ := f.st.Lookup("a/e.txt"); it.Hash != 0 || it.Size != 3 {
		t.Fatalf("after a same-size write: %+v", it)
	}
	// An upload over the file, whose result carries its ID.
	info := object.NewStaticObjectInfo("a/b/d.jpg", t0, 200, true, nil, nil)
	if _, err := f.Put(ctx, strings.NewReader(strings.Repeat("y", 200)), info); err != nil {
		t.Fatal(err)
	}
	if it, _ := f.st.Lookup("a/b/d.jpg"); it.Hash != 0 || it.ID != "f11" {
		t.Fatalf("after an upload: %+v", it)
	}
}

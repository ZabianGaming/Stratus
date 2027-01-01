package pcsindex

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/rclone/rclone/backend/pcloud"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/config"
	"github.com/rclone/rclone/fs/config/configfile"
	"github.com/rclone/rclone/fs/object"
	"github.com/rclone/rclone/fs/operations"
)

// TestLiveSandbox builds an index of the sandbox remote (scoped to /pCloud Sync
// Test by root_folder_id), serves a listing from it, and sees a file written
// behind its back arrive through the diff feed. PCS_LIVE=1 only; owner-approved
// 2026-12-18. The feed is account-wide: events outside the sandbox are dropped.
func TestLiveSandbox(t *testing.T) {
	if os.Getenv("PCS_LIVE") != "1" {
		t.Skip("PCS_LIVE=1 not set")
	}
	conf := filepath.Join(os.Getenv("LOCALAPPDATA"), "Stratus", "sandbox", "rclone.conf")
	if _, err := os.Stat(conf); err != nil {
		t.Skip("sandbox config not present")
	}
	if err := config.SetConfigPath(conf); err != nil {
		t.Fatal(err)
	}
	configfile.Install()
	if id, _ := config.FileGetValue("pcs-sandbox", "root_folder_id"); id == "" || id == "0" || id == "d0" {
		t.Fatal("sandbox remote is not scoped by root_folder_id; refusing")
	}
	ctx := context.Background()
	idx := filepath.Join(t.TempDir(), "sandbox.db")
	start := time.Now()
	f0, err := fs.NewFs(ctx, ":pcsindex,remote='pcs-sandbox:',index_path='"+idx+"':")
	if err != nil {
		t.Fatal(err)
	}
	f := f0.(*Fs)
	defer f.Shutdown(ctx)

	var mu sync.Mutex
	notified := map[string]bool{}
	ch := make(chan time.Duration)
	defer close(ch)
	f.ChangeNotify(ctx, func(p string, _ fs.EntryType) { mu.Lock(); notified[p] = true; mu.Unlock() }, ch)
	waitFor(t, 2*time.Minute, "index built", func() bool { return f.st.Ready() })
	t.Logf("built in %v", time.Since(start).Round(time.Millisecond))

	// The index lists the sandbox root like the remote does.
	want, err := f.Fs.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.List(ctx, "")
	if err != nil || len(got) != len(want) {
		t.Fatalf("index lists %d entries, remote %d (%v)", len(got), len(want), err)
	}

	// A file written straight to pCloud (not through the index) arrives by the feed.
	dir := "pcsindex-live-" + time.Now().Format("150405")
	if err := f.Fs.Mkdir(ctx, dir); err != nil {
		t.Fatal(err)
	}
	defer operations.Purge(ctx, f.Fs, dir)
	waitFor(t, 2*time.Minute, "new folder via the feed", func() bool { _, ok := f.st.Lookup(dir); return ok })
	info := object.NewStaticObjectInfo(dir+"/hello.txt", time.Now(), 5, true, nil, nil)
	if _, err := f.Fs.Put(ctx, strings.NewReader("hello"), info); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Minute, "new file via the feed", func() bool { _, ok := f.st.Lookup(dir + "/hello.txt"); return ok })
	// It is searchable at once (ADR-0025).
	r, err := f.Search(ctx, Query{Text: "HELLO txt", After: time.Now().Add(-time.Hour)})
	if err != nil || r.State != SearchReady || len(r.Items) == 0 || r.Items[0].Remote != dir+"/hello.txt" {
		t.Fatalf("search for the new file: %+v %v", r, err)
	}
	// Folder sizes match what pCloud itself lists (ADR-0026).
	var bytes int64
	files, folders := 0, 0
	if err := f.Fs.(fs.ListRer).ListR(ctx, "", func(es fs.DirEntries) error {
		for _, e := range es {
			if _, dir := e.(fs.Directory); dir {
				folders++
			} else {
				files, bytes = files+1, bytes+e.Size()
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	z, err := f.Sizes(ctx, "")
	if err != nil || z.State != SearchReady || z.Total.Size != bytes || z.Total.Files != files || z.Total.Folders != folders {
		t.Fatalf("sizes %+v %v; pCloud lists %d bytes, %d files, %d folders", z.Total, err, bytes, files, folders)
	}
	t.Logf("sizes match: %d bytes, %d files, %d folders", bytes, files, folders)
	// The index's own listing equals rclone's, item by item (ADR-0027).
	own, theirs := listing(t, f.src, f.root), listing(t, f.Fs.(Lister), f.root)
	if len(own) == 0 || !slices.Equal(own, theirs) {
		t.Fatalf("the index lists %d items, rclone %d, or they differ", len(own), len(theirs))
	}
	liveDuplicates(t, f, dir)
	mu.Lock()
	ok := notified[dir]
	mu.Unlock()
	if !ok {
		t.Fatalf("folder %q not notified (%v)", dir, notified)
	}
}

// listing is everything l lists, without hashes, sorted.
func listing(t *testing.T, l Lister, root string) (out []string) {
	t.Helper()
	start := time.Now()
	var all fs.DirEntries
	if err := l.ListR(context.Background(), "", func(e fs.DirEntries) error { all = append(all, e...); return nil }); err != nil {
		t.Fatal(err)
	}
	t.Logf("%T listed %d items in %v", l, len(all), time.Since(start).Round(time.Millisecond))
	for _, it := range itemsOf(context.Background(), "", root, all) {
		out = append(out, fmt.Sprintf("%s|%s|%s|%v|%d|%d", it.ID, it.Parent, it.Name, it.Folder, it.Size, it.Modified.Unix()))
	}
	slices.Sort(out)
	return out
}

// liveDuplicates plants copies and a same-size file under dir; only the copies
// may be reported, and only after a scan.
func liveDuplicates(t *testing.T, f *Fs, dir string) {
	ctx := context.Background()
	if err := f.Fs.Mkdir(ctx, dir+"/sub"); err != nil {
		t.Fatal(err)
	}
	body := "copy " + dir // new to the account, so other sandbox files cannot match
	for name, b := range map[string]string{"one.txt": body, "sub/two.bin": body, "other.txt": strings.ToUpper(body)} {
		info := object.NewStaticObjectInfo(dir+"/"+name, time.Now(), int64(len(b)), true, nil, nil)
		if _, err := f.Fs.Put(ctx, strings.NewReader(b), info); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, 2*time.Minute, "planted files with hashes", func() bool {
		for _, n := range []string{"one.txt", "sub/two.bin", "other.txt"} {
			if it, ok := f.st.Lookup(dir + "/" + n); !ok || it.Hash == 0 {
				return false
			}
		}
		return true
	})
	if r, err := f.Duplicates(ctx, DupQuery{Scan: "start"}); err != nil || !r.Scan.Running {
		t.Fatalf("scan: %+v %v", r, err)
	}
	var r Duplicates
	waitFor(t, 5*time.Minute, "the scan", func() bool {
		var err error
		if r, err = f.Duplicates(ctx, DupQuery{}); err != nil {
			t.Fatal(err)
		}
		return !r.Scan.Running
	})
	t.Logf("scan %+v, %d groups, %d without a hash", r.Scan, r.Total, r.Unknown)
	found := false
	for _, g := range r.Groups {
		var names []string
		for _, c := range g.Files {
			if strings.HasPrefix(c.Remote, dir+"/") {
				names = append(names, strings.TrimPrefix(c.Remote, dir+"/"))
			}
		}
		slices.Sort(names)
		if len(names) > 0 && !slices.Equal(names, []string{"one.txt", "sub/two.bin"}) {
			t.Fatalf("group %v", names)
		}
		found = found || len(names) == 2
	}
	if !found || r.Scan.Stopped != "" {
		t.Fatalf("the planted copies were not found: %+v", r.Scan)
	}
}

func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(d); !cond(); time.Sleep(500 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}
